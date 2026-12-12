package ops

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/openapi"
)

// MCP is a remote MCP server over Streamable HTTP. Every reply is one JSON
// body, with no sessions and no SSE. It lists three tools over the operations
// of the OpenAPI document: search_operations finds operations, and
// read_operation and write_operation run one. A run is a request to a product
// route with the caller's token, so MCP can never do more than the REST API
// allows.

// Newest first. An unknown requested version gets the newest.
var protocolVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26"}

const mcpInstructions = "Owlee: error tracking, uptime monitors and status pages, product analytics, " +
	"logs and traces, and workspace settings. The tools run the operations of the Owlee API. " +
	"First call search_operations with words for the task. It gives the matching operations with " +
	"their input schemas. Then call read_operation for an operation of kind read, or write_operation " +
	"for an operation of kind write, with the operation name and its arguments. search_operations " +
	"without a query lists every operation that the token's scopes allow. " +
	"Common setups, as operation names: create_project first, since most things belong to a project. " +
	"Error tracking: create_error_app, whose answer holds the DSN for the SDK. " +
	"Analytics: create_site adds its domain to the workspace unverified; list_domains shows the " +
	"TXT record (verify_name, verify_value) to publish, then verify_domain checks it. get_site " +
	"shows the tracker values and whether a verified domain covers the site. " +
	"Uptime: test_monitor tries a check without saving it, then create_monitor, " +
	"create_notification_channel with the monitor ids, " +
	"test_notification_channel, then create_status_page with the monitor ids. " +
	"Logs and traces: create_telemetry_source answers with the ingest token once. " +
	"Issue ids also accept short ids such as APP-12. The operation names are the operationIds of " +
	"the OpenAPI document at /api/v1/openapi.json, and the same token works with that REST API."

const (
	rpcParseError     = -32700
	rpcInvalidRequest = -32600
	rpcMethodNotFound = -32601
	rpcInvalidParams  = -32602
)

// maxInflated is the most a compressed answer, such as a replay segment,
// inflates to.
const maxInflated = 16 * 1024 * 1024

type argumentIn int

const (
	inPath argumentIn = iota
	inQuery
	inBody
)

type operationArgument struct {
	name string
	at   argumentIn
}

// operation is one operation of the OpenAPI document, which read_operation
// or write_operation runs.
type operation struct {
	name   string
	method string
	// `{name}` segments take the path arguments.
	path  string
	scope app.Scope
	// Every argument the operation takes, and where the request carries it.
	arguments    []operationArgument
	required     []string
	bodyRequired bool
	// The operation's entry in a search_operations answer.
	entry map[string]any
	// The lowercase text that a search query matches.
	haystack string
}

// documentOperations is every operation of the embedded document.
func documentOperations() []operation {
	document, err := decodeValue(openapi.V1)
	if err != nil {
		panic("openapi/v1.json is not valid JSON")
	}
	return buildOperations(document)
}

// buildOperations makes an operation of every operation of the document,
// sorted by name. A document that does not make valid operations is a build
// bug, so it panics.
func buildOperations(document any) []operation {
	paths, ok := field(document, "paths").(map[string]any)
	if !ok {
		panic("the document has no paths")
	}
	var operations []operation
	for _, path := range sortedKeys(paths) {
		item, ok := paths[path].(map[string]any)
		if !ok {
			panic(path + ": a path item is not an object")
		}
		for _, method := range sortedKeys(item) {
			switch method {
			case "get", "put", "post", "patch", "delete":
				operations = append(operations, buildOperation(document, path, item, method, item[method]))
			}
		}
	}
	slices.SortStableFunc(operations, func(a, b operation) int { return strings.Compare(a.name, b.name) })
	return operations
}

// buildOperation gives the input schema one property per path and query
// parameter, plus one per property of the JSON body. The body must be an
// object whose property names differ from the parameters'. Every `$ref` is
// inlined, so the schema stands alone for MCP clients.
func buildOperation(document any, path string, item map[string]any, method string, spec any) operation {
	name, ok := field(spec, "operationId").(string)
	if !ok {
		panic(fmt.Sprintf("%s %s has no operationId", method, path))
	}
	scopeText, _ := field(spec, "x-required-scope").(string)
	scope, ok := app.ParseScope(scopeText)
	if !ok {
		panic(name + " has no valid x-required-scope")
	}
	op := operation{name: name, method: strings.ToUpper(method), path: path, scope: scope, required: []string{}}

	properties := map[string]any{}
	// Path item parameters first, so an operation parameter of the same name replaces them.
	for _, list := range []any{item["parameters"], field(spec, "parameters")} {
		parameters, _ := list.([]any)
		for _, raw := range parameters {
			parameter := inline(document, raw, nil)
			key, ok := field(parameter, "name").(string)
			if !ok {
				panic(name + " has a parameter without a name")
			}
			var at argumentIn
			switch field(parameter, "in") {
			case "path":
				at = inPath
			case "query":
				at = inQuery
			default:
				panic(fmt.Sprintf("%s: parameter %s is in %v, not path or query", name, key, field(parameter, "in")))
			}
			var schema any = map[string]any{}
			if given, present := lookup(parameter, "schema"); present {
				schema = given
			}
			if description, present := lookup(parameter, "description"); present {
				switch given := schema.(type) {
				case map[string]any:
					given["description"] = description
				case nil:
					schema = map[string]any{"description": description}
				default:
					panic(fmt.Sprintf("%s: the schema of parameter %s is not an object", name, key))
				}
			}
			op.arguments = slices.DeleteFunc(op.arguments, func(a operationArgument) bool { return a.name == key })
			op.required = slices.DeleteFunc(op.required, func(r string) bool { return r == key })
			if field(parameter, "required") == true {
				op.required = append(op.required, key)
			}
			properties[key] = schema
			op.arguments = append(op.arguments, operationArgument{key, at})
		}
	}

	if raw, present := lookup(spec, "requestBody"); present {
		body := inline(document, raw, nil)
		schema := field(field(field(body, "content"), "application/json"), "schema")
		fields, ok := field(schema, "properties").(map[string]any)
		if !ok {
			panic(name + ": the JSON body is not an object with properties")
		}
		for _, key := range sortedKeys(fields) {
			if _, taken := properties[key]; taken {
				panic(fmt.Sprintf("%s: body property %s has the name of a parameter", name, key))
			}
			properties[key] = fields[key]
			op.arguments = append(op.arguments, operationArgument{key, inBody})
		}
		op.bodyRequired = field(body, "required") == true
		if op.bodyRequired {
			names, _ := field(schema, "required").([]any)
			for _, required := range names {
				if required, ok := required.(string); ok {
					op.required = append(op.required, required)
				}
			}
		}
	}

	summary, _ := field(spec, "summary").(string)
	description := summary
	if text, ok := field(spec, "description").(string); ok {
		description = summary + ". " + text
	}
	kind := "write"
	if op.method == http.MethodGet {
		kind = "read"
	}
	op.entry = map[string]any{
		"name":        name,
		"title":       summary,
		"description": description,
		"kind":        kind,
		"inputSchema": map[string]any{
			"type":                 "object",
			"properties":           properties,
			"required":             op.required,
			"additionalProperties": false,
		},
	}
	if op.method == http.MethodDelete {
		op.entry["destructive"] = true
	}
	op.haystack = strings.ToLower(strings.Join([]string{
		strings.ReplaceAll(name, "_", " "), summary, description, op.method, path,
	}, " "))
	return op
}

// inline is value with every `$ref` replaced by its target. Keys next to a
// `$ref`, such as a `description`, override the target's. It always returns
// a copy, so the caller may change it.
func inline(document, value any, seen []string) any {
	switch value := value.(type) {
	case map[string]any:
		pointer, ok := value["$ref"].(string)
		if !ok {
			out := make(map[string]any, len(value))
			for key, item := range value {
				out[key] = inline(document, item, seen)
			}
			return out
		}
		if slices.Contains(seen, pointer) {
			panic(pointer + " refers to itself")
		}
		target, found := resolvePointer(document, pointer)
		if !found {
			panic(pointer + " is not in the document")
		}
		inlined := inline(document, target, append(slices.Clip(seen), pointer))
		if object, ok := inlined.(map[string]any); ok {
			for key, item := range value {
				if key != "$ref" {
					object[key] = inline(document, item, seen)
				}
			}
		}
		return inlined
	case []any:
		out := make([]any, len(value))
		for index, item := range value {
			out[index] = inline(document, item, seen)
		}
		return out
	}
	return value
}

// resolvePointer resolves a `#/…` reference as an RFC 6901 JSON pointer:
// `~1` and `~0` unescape, and an array index has no leading zero.
func resolvePointer(document any, reference string) (any, bool) {
	pointer, ok := strings.CutPrefix(reference, "#")
	if !ok || (pointer != "" && !strings.HasPrefix(pointer, "/")) {
		return nil, false
	}
	target := document
	if pointer == "" {
		return target, true
	}
	for _, token := range strings.Split(pointer[1:], "/") {
		token = strings.ReplaceAll(strings.ReplaceAll(token, "~1", "/"), "~0", "~")
		switch node := target.(type) {
		case map[string]any:
			next, ok := node[token]
			if !ok {
				return nil, false
			}
			target = next
		case []any:
			index, err := strconv.ParseUint(token, 10, 64)
			if err != nil || (len(token) > 1 && token[0] == '0') || index >= uint64(len(node)) {
				return nil, false
			}
			target = node[index]
		default:
			return nil, false
		}
	}
	return target, true
}

type rpcError struct {
	code    int
	message string
}

// object is a JSON object. app.MarshalJSON prints its keys sorted.
type object = map[string]any

func serveMCP(a *app.App, routes *app.Routes, operations []operation) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		body, err := app.ReadBody(r)
		if err != nil {
			return err
		}
		expected := strings.TrimRight(a.Config.PublicOrigin, "/")
		if origins := r.Header.Values("Origin"); len(origins) > 0 && origins[0] != expected {
			received := strings.ToValidUTF8(origins[0], "�")
			return app.CrossOrigin(expected, &received)
		}
		token, ok := app.Bearer(r.Header)
		if !ok {
			return app.Unauthorized()
		}
		_, scopes, err := a.AuthenticateToken(r.Context(), token, platform.Now())
		if err != nil {
			return err
		}
		parsed, err := decodeValue(body)
		if err != nil {
			return writeFailure(w, http.StatusBadRequest, nil, rpcError{rpcParseError, "The body is not JSON."})
		}
		message, isObject := parsed.(map[string]any)
		if !isObject {
			return writeFailure(w, http.StatusBadRequest, nil, rpcError{rpcInvalidRequest, "Send one JSON-RPC message, not a batch."})
		}
		// Notifications and client responses carry no id and get no reply.
		method, hasMethod := message["method"].(string)
		id, hasID := message["id"]
		if !hasMethod || !hasID {
			w.WriteHeader(http.StatusAccepted)
			return nil
		}
		params := message["params"]
		var result any
		var failure *rpcError
		switch method {
		case "initialize":
			result = initialize(params)
		case "ping":
			result = object{}
		case "server/discover":
			result = discover()
		case "tools/list":
			result = object{"tools": listTools(operations, scopes)}
		case "tools/call":
			result, failure = callTool(r, routes, operations, scopes, params)
		default:
			failure = &rpcError{rpcMethodNotFound, fmt.Sprintf("Unknown method %s.", method)}
		}
		if failure != nil {
			return writeFailure(w, http.StatusOK, id, *failure)
		}
		return writeValue(w, http.StatusOK, object{"jsonrpc": "2.0", "id": id, "result": result})
	}
}

func writeFailure(w http.ResponseWriter, status int, id any, failure rpcError) error {
	return writeValue(w, status, object{
		"jsonrpc": "2.0",
		"id":      id,
		"error":   object{"code": failure.code, "message": failure.message},
	})
}

func writeValue(w http.ResponseWriter, status int, value any) error {
	body, err := app.MarshalJSON(value)
	if err != nil {
		return err
	}
	app.WriteJSON(w, status, body)
	return nil
}

func serverInfo() object { return object{"name": "owlee", "version": platform.Version} }

func initialize(params any) object {
	version := protocolVersions[0]
	if requested, ok := field(params, "protocolVersion").(string); ok && slices.Contains(protocolVersions, requested) {
		version = requested
	}
	return object{
		"protocolVersion": version,
		"capabilities":    object{"tools": object{"listChanged": false}},
		"serverInfo":      serverInfo(),
		"instructions":    mcpInstructions,
	}
}

func discover() object {
	return object{
		"resultType":        "complete",
		"supportedVersions": protocolVersions,
		"capabilities":      object{"tools": object{}},
		"instructions":      mcpInstructions,
		"_meta":             object{"io.modelcontextprotocol/serverInfo": serverInfo()},
	}
}

const (
	searchTool = "search_operations"
	readTool   = "read_operation"
	writeTool  = "write_operation"
)

// maxFound is the most operations that a search_operations query gives.
const maxFound = 8

// listTools is the tools/list answer. search_operations is always there,
// read_operation only when the token's scopes allow an operation of kind
// read, and write_operation only when they allow one of kind write.
func listTools(operations []operation, scopes []app.Scope) []any {
	reads, writes := false, false
	for index := range operations {
		if slices.Contains(scopes, operations[index].scope) {
			if operations[index].method == http.MethodGet {
				reads = true
			} else {
				writes = true
			}
		}
	}
	runInput := object{
		"type": "object",
		"properties": object{
			"operation": object{"type": "string", "description": "The operation name, as search_operations gives it."},
			"arguments": object{"type": "object",
				"description": "The arguments of the operation, as the inputSchema of its search_operations entry gives them."},
		},
		"required":             []any{"operation"},
		"additionalProperties": false,
	}
	tools := []any{toolListing(searchTool, "Search operations",
		"Find the Owlee API operations for a task. With query words, it gives the best matches with their "+
			"input schemas. Without a query, it gives the name, title and kind of every operation that the token can use.",
		object{
			"type": "object",
			"properties": object{"query": object{"type": "string",
				"description": "Words for the task, such as \"list issues\" or \"create monitor\", or an operation name."}},
			"additionalProperties": false,
		}, true)}
	if reads {
		tools = append(tools, toolListing(readTool, "Run a read operation",
			"Run an Owlee API operation of kind read. It only reads data. Get the operation name and its "+
				"input schema from search_operations.", runInput, true))
	}
	if writes {
		tools = append(tools, toolListing(writeTool, "Run a write operation",
			"Run an Owlee API operation of kind write. It creates, changes or deletes data. Get the operation "+
				"name and its input schema from search_operations.", runInput, false))
	}
	return tools
}

// toolListing is the tools/list entry of a tool. A tool that only reads is
// idempotent, and a tool that writes can destroy data. The tools act on the
// workspace, not on an open world.
func toolListing(name, title, description string, input object, readOnly bool) object {
	return object{
		"name":        name,
		"title":       title,
		"description": description,
		"inputSchema": input,
		"annotations": object{
			"title":           title,
			"readOnlyHint":    readOnly,
			"destructiveHint": !readOnly,
			"idempotentHint":  readOnly,
			"openWorldHint":   false,
		},
	}
}

// callTool answers tools/call. An unknown tool is a JSON-RPC error. A
// problem with the arguments is a tool result with isError, which the model
// can read and correct.
func callTool(r *http.Request, routes *app.Routes, operations []operation, scopes []app.Scope, params any) (any, *rpcError) {
	name, ok := field(params, "name").(string)
	if !ok {
		return nil, &rpcError{rpcInvalidParams, "Name the tool to call."}
	}
	if name != searchTool && name != readTool && name != writeTool {
		return nil, &rpcError{rpcInvalidParams, fmt.Sprintf("Unknown tool %s.", name)}
	}
	arguments, isObject := field(params, "arguments").(map[string]any)
	if !isObject && field(params, "arguments") != nil {
		return errorResult("arguments must be an object."), nil
	}
	if name == searchTool {
		return searchOperations(operations, scopes, arguments), nil
	}
	return runOperation(r, routes, operations, name, arguments), nil
}

// searchOperations gives only the operations that the token's scopes allow.
// Without a query it lists all of them, short. With a query, an operation
// scores two for each query word in its name, one for each word only in its
// other text, and 100 more when the query is its name. The best maxFound
// operations come with their input schemas.
func searchOperations(operations []operation, scopes []app.Scope, arguments map[string]any) object {
	if message := unknownArgument(searchTool, arguments, "query"); message != "" {
		return errorResult(message)
	}
	query, ok := arguments["query"].(string)
	if !ok && arguments["query"] != nil {
		return errorResult("query must be a string.")
	}
	query = strings.ToLower(strings.TrimSpace(query))
	found := []any{}
	if query == "" {
		for index := range operations {
			if op := &operations[index]; slices.Contains(scopes, op.scope) {
				found = append(found, object{"name": op.name, "title": op.entry["title"], "kind": op.entry["kind"]})
			}
		}
		return foundResult(found)
	}
	words := strings.FieldsFunc(query, func(c rune) bool { return !unicode.IsLetter(c) && !unicode.IsDigit(c) })
	slices.Sort(words)
	words = slices.Compact(words)
	type match struct {
		score int
		op    *operation
	}
	var matches []match
	for index := range operations {
		op := &operations[index]
		if !slices.Contains(scopes, op.scope) {
			continue
		}
		score := 0
		nameText := strings.ReplaceAll(op.name, "_", " ")
		for _, word := range words {
			stem, plural := strings.CutSuffix(word, "s")
			contains := func(text string) bool {
				return strings.Contains(text, word) || (plural && len(word) > 3 && strings.Contains(text, stem))
			}
			switch {
			case contains(nameText):
				score += 2
			case contains(op.haystack):
				score++
			}
		}
		if query == op.name {
			score += 100
		}
		if score > 0 {
			matches = append(matches, match{score, op})
		}
	}
	// For equal scores, the shorter name is the closer match. The operations are
	// sorted by name, so a stable sort keeps that order after it.
	slices.SortStableFunc(matches, func(a, b match) int {
		return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(len(a.op.name), len(b.op.name)))
	})
	for _, m := range matches[:min(len(matches), maxFound)] {
		found = append(found, m.op.entry)
	}
	if len(found) == 0 {
		return object{
			"content": []any{object{"type": "text", "text": "No operation matches the query. " +
				"Call search_operations without a query to get the list of all operations."}},
			"isError":           false,
			"structuredContent": object{"operations": found},
		}
	}
	return foundResult(found)
}

func foundResult(found []any) object {
	structured := object{"operations": found}
	return object{
		"content":           []any{object{"type": "text", "text": marshalPretty(structured)}},
		"isError":           false,
		"structuredContent": structured,
	}
}

// runOperation runs one operation for read_operation or write_operation. Each
// tool refuses the operations of the other kind.
func runOperation(r *http.Request, routes *app.Routes, operations []operation, tool string, arguments map[string]any) object {
	if message := unknownArgument(tool, arguments, "operation", "arguments"); message != "" {
		return errorResult(message + " Put the arguments of the operation in arguments.")
	}
	name, ok := arguments["operation"].(string)
	if !ok {
		return errorResult(tool + " needs operation, the operation name.")
	}
	index := slices.IndexFunc(operations, func(op operation) bool { return op.name == name })
	if index < 0 {
		return errorResult(fmt.Sprintf("Unknown operation %s. Find it with search_operations.", name))
	}
	op := &operations[index]
	if reads := op.method == http.MethodGet; tool == readTool && !reads {
		return errorResult(fmt.Sprintf("%s changes data. Call it with write_operation.", name))
	} else if tool == writeTool && reads {
		return errorResult(fmt.Sprintf("%s only reads. Call it with read_operation.", name))
	}
	given := map[string]any{}
	switch value := arguments["arguments"].(type) {
	case nil:
	case map[string]any:
		given = value
	default:
		return errorResult("arguments must be an object.")
	}
	request, err := buildRequest(r, op, given)
	if err != nil {
		return errorResult(err.Error())
	}
	// The route runs its own token, scope, and limit checks, as for a REST call.
	recorder := httptest.NewRecorder()
	if !routes.ServeProduct(recorder, request) {
		recorder.WriteHeader(http.StatusNotFound)
	}
	response := recorder.Result()
	body, _ := io.ReadAll(response.Body)
	return toolResult(response, body)
}

// unknownArgument names the first argument, in sorted order, that the tool
// does not take, or is empty.
func unknownArgument(tool string, arguments map[string]any, known ...string) string {
	for _, key := range sortedKeys(arguments) {
		if !slices.Contains(known, key) {
			return fmt.Sprintf("%s has no argument %s.", tool, key)
		}
	}
	return ""
}

func errorResult(text string) object {
	return object{"content": []any{object{"type": "text", "text": text}}, "isError": true}
}

// toolResult shows a JSON answer as pretty text, and an object also as
// `structuredContent`. An error keeps the problem JSON as its text. An empty
// answer, such as a 204, says "Done.", and bytes that are not UTF-8 are
// described, not sent.
func toolResult(response *http.Response, raw []byte) object {
	isError := response.StatusCode < 200 || response.StatusCode > 299
	decoded, readable := raw, true
	if encodings := response.Header.Values("Content-Encoding"); len(encodings) > 0 {
		var err error
		decoded, err = app.DecodeBody(encodings[0], raw, maxInflated)
		readable = err == nil
	}
	var value any
	isJSON := false
	if readable {
		parsed, err := decodeValue(decoded)
		value, isJSON = parsed, err == nil
	}
	var text string
	switch {
	case isJSON:
		text = marshalPretty(value)
	case readable && len(decoded) == 0 && isError:
		text = statusLine(response.StatusCode)
	case readable && len(decoded) == 0:
		text = "Done."
	case readable && utf8.Valid(decoded):
		text = string(decoded)
	default:
		contentType := "application/octet-stream"
		if types := response.Header.Values("Content-Type"); len(types) > 0 {
			contentType = types[0]
		}
		text = fmt.Sprintf("The answer is %d bytes of %s, which a tool result does not show. "+
			"Fetch it from the REST API.", len(raw), contentType)
	}
	result := object{
		"content": []any{object{"type": "text", "text": text}},
		"isError": isError,
	}
	if _, isObject := value.(map[string]any); !isError && isJSON && isObject {
		result["structuredContent"] = value
	}
	return result
}

// buildRequest puts path and query arguments in the URL as percent-encoded
// text, and leaves a null one out. Body arguments keep their JSON types, null
// included, since a body null can mean "use the default".
func buildRequest(r *http.Request, op *operation, arguments map[string]any) (*http.Request, error) {
	for _, key := range sortedKeys(arguments) {
		if !slices.ContainsFunc(op.arguments, func(a operationArgument) bool { return a.name == key }) {
			return nil, fmt.Errorf("%s has no argument %s.", op.name, key)
		}
	}
	// A required body property may be null, such as a quota that inherits
	// the instance cap.
	for _, argument := range op.arguments {
		value, present := arguments[argument.name]
		if slices.Contains(op.required, argument.name) && (!present || (value == nil && argument.at != inBody)) {
			return nil, fmt.Errorf("%s needs %s.", op.name, argument.name)
		}
	}
	path := "/api" + op.path
	var query []string
	body := map[string]any{}
	for _, argument := range op.arguments {
		value, present := arguments[argument.name]
		switch {
		case !present:
		case argument.at == inBody:
			body[argument.name] = value
		case value == nil:
		default:
			encoded, err := encodeArgument(argument.name, value)
			if err != nil {
				return nil, err
			}
			if argument.at == inPath {
				path = strings.ReplaceAll(path, "{"+argument.name+"}", encoded)
			} else {
				query = append(query, argument.name+"="+encoded)
			}
		}
	}
	if len(query) > 0 {
		path += "?" + strings.Join(query, "&")
	}
	var payload io.Reader = http.NoBody
	sendBody := len(body) > 0 || op.bodyRequired
	if sendBody {
		encoded, err := app.MarshalJSON(body)
		if err != nil {
			return nil, errors.New("The arguments do not form a valid request.")
		}
		payload = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(r.Context(), op.method, path, payload)
	if err != nil {
		return nil, errors.New("The arguments do not form a valid request.")
	}
	if authorization := r.Header.Values("Authorization"); len(authorization) > 0 {
		request.Header.Set("Authorization", authorization[0])
	}
	if sendBody {
		request.Header.Set("Content-Type", "application/json")
	}
	return request, nil
}

func encodeArgument(name string, value any) (string, error) {
	switch value := value.(type) {
	case string:
		return percentEncode(value), nil
	case json.Number:
		return percentEncode(string(value)), nil
	case bool:
		return strconv.FormatBool(value), nil
	}
	return "", fmt.Errorf("%s must be a string, number, or boolean.", name)
}

// sortedKeys is the sorted key order that the error for several unknown
// arguments follows.
func sortedKeys(values map[string]any) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// percentEncode escapes every byte except ASCII letters and digits as %XX
// with uppercase hex.
func percentEncode(value string) string {
	const hex = "0123456789ABCDEF"
	var out strings.Builder
	for index := 0; index < len(value); index++ {
		c := value[index]
		if 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' {
			out.WriteByte(c)
			continue
		}
		out.WriteByte('%')
		out.WriteByte(hex[c>>4])
		out.WriteByte(hex[c&15])
	}
	return out.String()
}

// statusLine is the status code and its reason phrase. A few reason phrases
// differ from net/http.
func statusLine(status int) string {
	reason := http.StatusText(status)
	switch status {
	case http.StatusNonAuthoritativeInfo:
		reason = "Non Authoritative Information"
	case http.StatusRequestEntityTooLarge:
		reason = "Payload Too Large"
	case http.StatusRequestURITooLong:
		reason = "URI Too Long"
	case http.StatusRequestedRangeNotSatisfiable:
		reason = "Range Not Satisfiable"
	}
	if reason == "" {
		reason = "<unknown status code>"
	}
	return strconv.Itoa(status) + " " + reason
}
