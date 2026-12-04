package ops

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/coollabsio/owlee/apps/server/openapi"
	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// MCP is a remote MCP server over Streamable HTTP. Every reply is one JSON
// body, with no sessions and no SSE. A tool call is a request to a product
// route with the caller's token, so MCP can never do more than the REST API
// allows. Each operation of the OpenAPI document is a tool.

// Newest first. An unknown requested version gets the newest.
var protocolVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26"}

const mcpInstructions = "Owlee: error tracking, uptime monitors and status pages, product analytics, " +
	"logs and traces, and workspace settings. tools/list holds only the tools the token's scopes " +
	"allow, so a client with a tool limit takes a token with fewer scopes. " +
	"Common setups: create_project first, since most things belong to a project. " +
	"Error tracking: create_error_app, whose answer holds the DSN for the SDK. " +
	"Analytics: create_site adds its domain to the workspace unverified; list_domains shows the " +
	"TXT record (verify_name, verify_value) to publish, then verify_domain checks it. get_site " +
	"shows the tracker values and whether a verified domain covers the site. " +
	"Uptime: test_monitor tries a check without saving it, then create_monitor, " +
	"create_notification_channel with the monitor ids, " +
	"test_notification_channel, then create_status_page with the monitor ids. " +
	"Logs and traces: create_telemetry_source answers with the ingest token once. " +
	"Issue ids also accept short ids such as APP-12. The same token works with the REST API, " +
	"described by the OpenAPI document at /api/v1/openapi.json, where each tool is the operation " +
	"with the same operationId."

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

type toolArgument struct {
	name string
	at   argumentIn
}

type tool struct {
	name   string
	method string
	// `{name}` segments take the path arguments.
	path  string
	scope app.Scope
	// Every argument the tool takes, and where the request carries it.
	arguments    []toolArgument
	required     []string
	bodyRequired bool
	// The tool's entry in `tools/list`.
	listing map[string]any
}

// documentTools is every operation of the embedded document as a tool.
func documentTools() []tool {
	document, err := decodeValue(openapi.V1)
	if err != nil {
		panic("openapi/v1.json is not valid JSON")
	}
	return buildTools(document)
}

// buildTools makes a tool of every operation of the document, sorted by
// name. A document that does not make valid tools is a build bug, so it
// panics.
func buildTools(document any) []tool {
	paths, ok := field(document, "paths").(map[string]any)
	if !ok {
		panic("the document has no paths")
	}
	var tools []tool
	for _, path := range sortedKeys(paths) {
		item, ok := paths[path].(map[string]any)
		if !ok {
			panic(path + ": a path item is not an object")
		}
		for _, method := range sortedKeys(item) {
			switch method {
			case "get", "put", "post", "patch", "delete":
				tools = append(tools, buildTool(document, path, item, method, item[method]))
			}
		}
	}
	slices.SortStableFunc(tools, func(a, b tool) int { return strings.Compare(a.name, b.name) })
	return tools
}

// buildTool gives the input schema one property per path and query
// parameter, plus one per property of the JSON body. The body must be an
// object whose property names differ from the parameters'. Every `$ref` is
// inlined, so the schema stands alone for MCP clients.
func buildTool(document any, path string, item map[string]any, method string, operation any) tool {
	name, ok := field(operation, "operationId").(string)
	if !ok {
		panic(fmt.Sprintf("%s %s has no operationId", method, path))
	}
	scopeText, _ := field(operation, "x-required-scope").(string)
	scope, ok := app.ParseScope(scopeText)
	if !ok {
		panic(name + " has no valid x-required-scope")
	}
	t := tool{name: name, method: strings.ToUpper(method), path: path, scope: scope, required: []string{}}

	properties := map[string]any{}
	// Path item parameters first, so an operation parameter of the same name replaces them.
	for _, list := range []any{item["parameters"], field(operation, "parameters")} {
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
			t.arguments = slices.DeleteFunc(t.arguments, func(a toolArgument) bool { return a.name == key })
			t.required = slices.DeleteFunc(t.required, func(r string) bool { return r == key })
			if field(parameter, "required") == true {
				t.required = append(t.required, key)
			}
			properties[key] = schema
			t.arguments = append(t.arguments, toolArgument{key, at})
		}
	}

	if raw, present := lookup(operation, "requestBody"); present {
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
			t.arguments = append(t.arguments, toolArgument{key, inBody})
		}
		t.bodyRequired = field(body, "required") == true
		if t.bodyRequired {
			names, _ := field(schema, "required").([]any)
			for _, required := range names {
				if required, ok := required.(string); ok {
					t.required = append(t.required, required)
				}
			}
		}
	}

	summary, _ := field(operation, "summary").(string)
	description := summary
	if text, ok := field(operation, "description").(string); ok {
		description = summary + ". " + text
	}
	t.listing = map[string]any{
		"name":        name,
		"title":       summary,
		"description": description,
		"inputSchema": map[string]any{
			"type":                 "object",
			"properties":           properties,
			"required":             t.required,
			"additionalProperties": false,
		},
		"annotations": annotations(t.method, summary),
	}
	return t
}

// annotations follow the HTTP method: GET reads, PUT and DELETE give the same
// state when repeated, and only DELETE destroys. The tools act on the
// workspace, not on an open world.
func annotations(method, title string) map[string]any {
	readOnly := method == http.MethodGet
	destructive := method == http.MethodDelete
	return map[string]any{
		"title":           title,
		"readOnlyHint":    readOnly,
		"destructiveHint": destructive,
		"idempotentHint":  readOnly || method == http.MethodPut || destructive,
		"openWorldHint":   false,
	}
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

// resolvePointer is serde_json's Value::pointer of a `#/…` reference.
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

// object is a JSON object as serde_json::Value prints it: keys sorted.
type object = map[string]any

func serveMCP(a *app.App, routes *app.Routes, tools []tool) app.Handler {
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
			listed := []any{}
			for index := range tools {
				if slices.Contains(scopes, tools[index].scope) {
					listed = append(listed, tools[index].listing)
				}
			}
			result = object{"tools": listed}
		case "tools/call":
			result, failure = callTool(r, routes, tools, params)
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

func callTool(r *http.Request, routes *app.Routes, tools []tool, params any) (any, *rpcError) {
	name, ok := field(params, "name").(string)
	if !ok {
		return nil, &rpcError{rpcInvalidParams, "Name the tool to call."}
	}
	index := slices.IndexFunc(tools, func(t tool) bool { return t.name == name })
	if index < 0 {
		return nil, &rpcError{rpcInvalidParams, fmt.Sprintf("Unknown tool %s.", name)}
	}
	arguments := map[string]any{}
	switch given := field(params, "arguments").(type) {
	case nil:
	case map[string]any:
		arguments = given
	default:
		return nil, &rpcError{rpcInvalidParams, "arguments must be an object."}
	}
	request, failure := buildRequest(r, &tools[index], arguments)
	if failure != nil {
		return nil, failure
	}
	// The route runs its own token, scope, and limit checks, as for a REST call.
	recorder := httptest.NewRecorder()
	if !routes.ServeProduct(recorder, request) {
		recorder.WriteHeader(http.StatusNotFound)
	}
	response := recorder.Result()
	body, _ := io.ReadAll(response.Body)
	return toolResult(response, body), nil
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
func buildRequest(r *http.Request, t *tool, arguments map[string]any) (*http.Request, *rpcError) {
	for _, key := range sortedKeys(arguments) {
		if !slices.ContainsFunc(t.arguments, func(a toolArgument) bool { return a.name == key }) {
			return nil, &rpcError{rpcInvalidParams, fmt.Sprintf("%s has no argument %s.", t.name, key)}
		}
	}
	// A required body property may be null, such as a quota that inherits
	// the instance cap.
	for _, argument := range t.arguments {
		value, present := arguments[argument.name]
		if slices.Contains(t.required, argument.name) && (!present || (value == nil && argument.at != inBody)) {
			return nil, &rpcError{rpcInvalidParams, fmt.Sprintf("%s needs %s.", t.name, argument.name)}
		}
	}
	path := "/api" + t.path
	var query []string
	body := map[string]any{}
	for _, argument := range t.arguments {
		value, present := arguments[argument.name]
		switch {
		case !present:
		case argument.at == inBody:
			body[argument.name] = value
		case value == nil:
		default:
			encoded, failure := encodeArgument(argument.name, value)
			if failure != nil {
				return nil, failure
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
	sendBody := len(body) > 0 || t.bodyRequired
	if sendBody {
		encoded, err := app.MarshalJSON(body)
		if err != nil {
			return nil, &rpcError{rpcInvalidParams, "The arguments do not form a valid request."}
		}
		payload = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(r.Context(), t.method, path, payload)
	if err != nil {
		return nil, &rpcError{rpcInvalidParams, "The arguments do not form a valid request."}
	}
	if authorization := r.Header.Values("Authorization"); len(authorization) > 0 {
		request.Header.Set("Authorization", authorization[0])
	}
	if sendBody {
		request.Header.Set("Content-Type", "application/json")
	}
	return request, nil
}

func encodeArgument(name string, value any) (string, *rpcError) {
	switch value := value.(type) {
	case string:
		return percentEncode(value), nil
	case json.Number:
		return percentEncode(string(value)), nil
	case bool:
		return strconv.FormatBool(value), nil
	}
	return "", &rpcError{rpcInvalidParams, fmt.Sprintf("%s must be a string, number, or boolean.", name)}
}

// sortedKeys is the key order of a serde_json Map, which the error for
// several unknown arguments follows.
func sortedKeys(values map[string]any) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// percentEncode escapes every byte except ASCII letters and digits, as the
// percent_encoding crate's NON_ALPHANUMERIC set does.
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

// statusLine is the Display of the Rust http crate's StatusCode, whose
// reason phrases differ from net/http for a few statuses.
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
