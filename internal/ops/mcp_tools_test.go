package ops

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/internal/app"
)

func document(t *testing.T, text string) any {
	t.Helper()
	value, err := decodeValue([]byte(text))
	if err != nil {
		t.Fatalf("not JSON: %s", text)
	}
	return value
}

func printed(t *testing.T, value any) string {
	t.Helper()
	out, err := app.MarshalJSON(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

const things = `{"paths":{"/things/{id}":{
	"summary":"Not an operation.",
	"parameters":[{"$ref":"#/components/parameters/Id"},{"name":"q","in":"query","required":true,"schema":{"type":"string"}}],
	"put":{"operationId":"put_thing","summary":"Put a thing","description":"Replaces it.","x-required-scope":"projects:write",
		"parameters":[{"name":"q","in":"query","description":"Overrides.","schema":{"type":"integer"}}],
		"requestBody":{"required":true,"content":{"application/json":{"schema":{"$ref":"#/components/schemas/Thing"}}}}},
	"get":{"operationId":"get_thing","summary":"Get a thing","x-required-scope":"projects:read"},
	"delete":{"operationId":"delete_thing","summary":"Delete a thing","x-required-scope":"projects:delete",
		"requestBody":{"content":{"application/json":{"schema":{"type":"object","required":["why"],"properties":{"why":{"type":"string"}}}}}}}
}},"components":{
	"parameters":{"Id":{"name":"id","in":"path","required":true,"description":"The id.","schema":{"type":"string"}}},
	"schemas":{
		"Thing":{"type":"object","required":["name","quota"],"properties":{
			"name":{"$ref":"#/components/schemas/Name","description":"The sibling wins."},
			"quota":{"type":["integer","null"]}}},
		"Name":{"type":"string","description":"From the target.","minLength":1}}}}`

func TestOperationsAreTheDocumentOperations(t *testing.T) {
	operations := buildOperations(document(t, things))
	var names []string
	for _, op := range operations {
		names = append(names, op.name)
	}
	if strings.Join(names, " ") != "delete_thing get_thing put_thing" {
		t.Fatalf("operations %v", names)
	}
	for _, test := range []struct {
		index int
		want  string
	}{
		{1, `{"description":"Get a thing","inputSchema":{"additionalProperties":false,"properties":{"id":{"description":"The id.","type":"string"},` +
			`"q":{"type":"string"}},"required":["id","q"],"type":"object"},"kind":"read","name":"get_thing","title":"Get a thing"}`},
		// The operation's q replaces the path item's, which was required. The
		// body's $ref is inlined, and the key next to a $ref wins.
		{2, `{"description":"Put a thing. Replaces it.","inputSchema":{"additionalProperties":false,"properties":{"id":{"description":"The id.","type":"string"},` +
			`"name":{"description":"The sibling wins.","minLength":1,"type":"string"},"q":{"description":"Overrides.","type":"integer"},` +
			`"quota":{"type":["integer","null"]}},"required":["id","name","quota"],"type":"object"},"kind":"write","name":"put_thing","title":"Put a thing"}`},
		// An optional body adds no required properties.
		{0, `{"description":"Delete a thing","destructive":true,"inputSchema":{"additionalProperties":false,"properties":{"id":{"description":"The id.","type":"string"},` +
			`"q":{"type":"string"},"why":{"type":"string"}},"required":["id","q"],"type":"object"},"kind":"write","name":"delete_thing","title":"Delete a thing"}`},
	} {
		if got := printed(t, operations[test.index].entry); got != test.want {
			t.Errorf("%s:\n%s\nwant\n%s", operations[test.index].name, got, test.want)
		}
	}
	if got := operations[2].scope.String(); got != "projects:write" {
		t.Errorf("put_thing scope %s", got)
	}
}

func TestSearchOperations(t *testing.T) {
	operations := buildOperations(document(t, things))
	every := []app.Scope{}
	for _, text := range []string{"projects:read", "projects:write", "projects:delete"} {
		scope, _ := app.ParseScope(text)
		every = append(every, scope)
	}
	search := func(scopes []app.Scope, arguments string) object {
		t.Helper()
		return searchOperations(operations, scopes, document(t, arguments).(map[string]any))
	}
	found := func(result object) string {
		t.Helper()
		var names []string
		for _, entry := range result["structuredContent"].(object)["operations"].([]any) {
			names = append(names, entry.(map[string]any)["name"].(string))
		}
		return strings.Join(names, " ")
	}

	// Without a query, every allowed operation, short and sorted by name.
	listing := search(every, `{"query":"  "}`)
	if got := printed(t, listing["structuredContent"]); got != `{"operations":[{"kind":"write","name":"delete_thing","title":"Delete a thing"},`+
		`{"kind":"read","name":"get_thing","title":"Get a thing"},{"kind":"write","name":"put_thing","title":"Put a thing"}]}` || listing["isError"] != false {
		t.Fatalf("listing: %s", printed(t, listing))
	}
	if got := found(search(every[:1], `{}`)); got != "get_thing" {
		t.Errorf("listing for projects:read: %s", got)
	}

	for _, test := range []struct {
		scopes      []app.Scope
		query, want string
	}{
		// "things" also matches without the s. For equal scores, the shorter name comes first, then the name order.
		{every, "things", "get_thing put_thing delete_thing"},
		// The name scores 100 more. Underscores split words.
		{every, "put_thing", "put_thing get_thing delete_thing"},
		{every, "DELETE", "delete_thing"},
		// The description and the path are in the text.
		{every, "replaces", "put_thing"},
		{every, "{id}", "get_thing put_thing delete_thing"},
		// Each word scores once, and a word in the name scores more.
		{every, "get get thing", "get_thing put_thing delete_thing"},
		// Only the operations of the token's scopes.
		{every[1:], "get", ""},
	} {
		if got := found(search(test.scopes, printed(t, object{"query": test.query}))); got != test.want {
			t.Errorf("%q: %s, want %s", test.query, got, test.want)
		}
	}
	// The matches carry their input schemas.
	if entry := search(every, `{"query":"get_thing"}`)["structuredContent"].(object)["operations"].([]any)[0]; printed(t, entry) != printed(t, operations[1].entry) {
		t.Errorf("entry %s", printed(t, entry))
	}

	for arguments, want := range map[string]string{
		`{"query":"zebra"}`: `{"content":[{"text":"No operation matches the query. Call search_operations without a query to get the list of all operations.",` +
			`"type":"text"}],"isError":false,"structuredContent":{"operations":[]}}`,
		`{"query":1}`:    `{"content":[{"text":"query must be a string.","type":"text"}],"isError":true}`,
		`{"search":"x"}`: `{"content":[{"text":"search_operations has no argument search.","type":"text"}],"isError":true}`,
	} {
		if got := printed(t, search(every, arguments)); got != want {
			t.Errorf("%s: %s", arguments, got)
		}
	}
}

func TestInvalidDocumentsPanic(t *testing.T) {
	operation := func(fields string) string {
		return `{"paths":{"/x/{id}":{"post":{"operationId":"x",` + fields + `}}},"components":{"schemas":{` +
			`"A":{"type":"object","properties":{"b":{"$ref":"#/components/schemas/B"}}},` +
			`"B":{"type":"object","properties":{"a":{"$ref":"#/components/schemas/A"}}}}}}`
	}
	for name, text := range map[string]string{
		"no operationId":       `{"paths":{"/x":{"get":{"x-required-scope":"errors:read"}}}}`,
		"no scope":             operation(`"summary":"X"`),
		"unknown scope":        operation(`"x-required-scope":"errors:manage"`),
		"scope no token holds": operation(`"x-required-scope":"sourcemaps:read"`),
		"header parameter":     operation(`"x-required-scope":"errors:write","parameters":[{"name":"h","in":"header"}]`),
		"unnamed parameter":    operation(`"x-required-scope":"errors:write","parameters":[{"in":"query"}]`),
		"dangling ref":         operation(`"x-required-scope":"errors:write","parameters":[{"$ref":"#/components/parameters/Nope"}]`),
		"cycle": operation(`"x-required-scope":"errors:write","requestBody":{"content":{"application/json":` +
			`{"schema":{"$ref":"#/components/schemas/A"}}}}`),
		"body is not an object": operation(`"x-required-scope":"errors:write","requestBody":{"content":{"application/json":` +
			`{"schema":{"type":"string"}}}}`),
		"body shadows a parameter": operation(`"x-required-scope":"errors:write","parameters":[{"name":"id","in":"path"}],` +
			`"requestBody":{"content":{"application/json":{"schema":{"type":"object","properties":{"id":{}}}}}}`),
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("no panic")
				}
			}()
			buildOperations(document(t, text))
		})
	}
}

func TestOperationRunsBecomeRequests(t *testing.T) {
	operations := buildOperations(document(t, things))
	put, del := &operations[2], &operations[0]
	outer, _ := http.NewRequest("POST", "/api/mcp", nil)
	outer.Header.Set("Authorization", "Bearer owl_secret")
	outer.Header.Set("Cookie", "owlee_session=x")
	request := func(t *testing.T, op *operation, arguments string) (*http.Request, string) {
		t.Helper()
		built, err := buildRequest(outer, op, document(t, arguments).(map[string]any))
		if err != nil {
			t.Fatalf("%s: %s", arguments, err)
		}
		body, _ := io.ReadAll(built.Body)
		return built, string(body)
	}

	// A required body property may be null, and body values keep their JSON types.
	built, body := request(t, put, `{"id":"a/b é","q":1.50,"name":"N","quota":null}`)
	if built.Method != "PUT" || built.URL.String() != "/api/things/a%2Fb%20%C3%A9?q=1%2E5" || body != `{"name":"N","quota":null}` ||
		built.Header.Get("Content-Type") != "application/json" || built.Header.Get("Authorization") != "Bearer owl_secret" ||
		built.Header.Get("Cookie") != "" {
		t.Fatalf("put: %s %s %q %v", built.Method, built.URL, body, built.Header)
	}
	// A null query argument is left out.
	built, body = request(t, put, `{"id":"7","q":null,"name":"N","quota":1}`)
	if built.URL.String() != "/api/things/7" || body != `{"name":"N","quota":1}` {
		t.Fatalf("put without q: %s %q", built.URL, body)
	}
	// An absent optional body is empty, and a required query argument may not be null.
	built, body = request(t, del, `{"id":"7","q":"z"}`)
	if built.URL.String() != "/api/things/7?q=z" || body != "" || built.Header.Get("Content-Type") != "" {
		t.Fatalf("delete: %s %q %v", built.URL, body, built.Header)
	}
	if _, failure := buildRequest(outer, del, document(t, `{"id":"7","q":null}`).(map[string]any)); failure == nil || failure.Error() != "delete_thing needs q." {
		t.Errorf("null required query argument: %v", failure)
	}
	built, body = request(t, del, `{"id":true,"q":false,"why":{"b":[1e2]}}`)
	if built.URL.String() != "/api/things/true?q=false" || body != `{"why":{"b":[100.0]}}` {
		t.Fatalf("delete with a body: %s %q", built.URL, body)
	}

	for arguments, want := range map[string]string{
		`{"id":"a","q":"b","name":"N"}`:            "put_thing needs quota.",
		`{"id":null,"q":"b","name":"N","quota":1}`: "put_thing needs id.",
		`{"id":"a","q":[],"name":"N","quota":1}`:   "q must be a string, number, or boolean.",
		`{"zz":1,"id":"a","yy":2}`:                 "put_thing has no argument yy.",
	} {
		if _, failure := buildRequest(outer, put, document(t, arguments).(map[string]any)); failure == nil || failure.Error() != want {
			t.Errorf("%s: %v, want %s", arguments, failure, want)
		}
	}
	// A missing name is refused, a null one is sent.
	if _, failure := buildRequest(outer, put, document(t, `{"id":"a","name":null,"quota":1}`).(map[string]any)); failure != nil {
		t.Errorf("null body property: %s", failure)
	}
}

func TestToolResults(t *testing.T) {
	gzipped := func(data []byte) []byte {
		var buffer bytes.Buffer
		writer := gzip.NewWriter(&buffer)
		writer.Write(data)
		writer.Close()
		return buffer.Bytes()
	}
	response := func(status int, headers ...string) *http.Response {
		header := http.Header{}
		for index := 0; index+1 < len(headers); index += 2 {
			header.Set(headers[index], headers[index+1])
		}
		return &http.Response{StatusCode: status, Header: header}
	}
	bomb, plain := gzipped(make([]byte, maxInflated+1)), gzipped([]byte(`{}`))
	described := func(raw []byte, contentType string) string {
		return `{"content":[{"text":"The answer is ` + strconv.Itoa(len(raw)) + ` bytes of ` + contentType +
			`, which a tool result does not show. Fetch it from the REST API.","type":"text"}],"isError":false}`
	}
	for _, test := range []struct {
		name     string
		response *http.Response
		body     []byte
		want     string
	}{
		{"object", response(200), []byte(`{"b":[],"a":{"c":1.50}}`),
			`{"content":[{"text":"{\n  \"a\": {\n    \"c\": 1.5\n  },\n  \"b\": []\n}","type":"text"}],"isError":false,"structuredContent":{"a":{"c":1.5},"b":[]}}`},
		{"array", response(200), []byte(`[1,"x"]`),
			`{"content":[{"text":"[\n  1,\n  \"x\"\n]","type":"text"}],"isError":false}`},
		{"problem", response(403), []byte(`{"code":"missing_scope","detail":"This token needs the errors:write scope."}`),
			`{"content":[{"text":"{\n  \"code\": \"missing_scope\",\n  \"detail\": \"This token needs the errors:write scope.\"\n}","type":"text"}],"isError":true}`},
		{"no content", response(204), nil, `{"content":[{"text":"Done.","type":"text"}],"isError":false}`},
		{"empty error", response(404), nil, `{"content":[{"text":"404 Not Found","type":"text"}],"isError":true}`},
		{"reason unlike net/http", response(413), nil, `{"content":[{"text":"413 Payload Too Large","type":"text"}],"isError":true}`},
		{"unknown status", response(599), nil, `{"content":[{"text":"599 <unknown status code>","type":"text"}],"isError":true}`},
		{"text", response(422), []byte("Failed to deserialize"), `{"content":[{"text":"Failed to deserialize","type":"text"}],"isError":true}`},
		{"gzip", response(200, "Content-Encoding", "gzip"), gzipped([]byte(`{"ok":true}`)),
			`{"content":[{"text":"{\n  \"ok\": true\n}","type":"text"}],"isError":false,"structuredContent":{"ok":true}}`},
		{"unknown encoding", response(200, "Content-Encoding", "br", "Content-Type", "application/json"), []byte(`{"ok":true}`),
			`{"content":[{"text":"The answer is 11 bytes of application/json, which a tool result does not show. Fetch it from the REST API.","type":"text"}],"isError":false}`},
		{"over 16 MiB inflated", response(200, "Content-Encoding", "gzip"), bomb, described(bomb, "application/octet-stream")},
		{"binary", response(200, "Content-Type", "image/png"), []byte{0x89, 'P', 'N', 'G', 0xff},
			`{"content":[{"text":"The answer is 5 bytes of image/png, which a tool result does not show. Fetch it from the REST API.","type":"text"}],"isError":false}`},
		// Without Content-Encoding the bytes are not sniffed for gzip.
		{"gzip without the header", response(200), plain, described(plain, "application/octet-stream")},
	} {
		if got := printed(t, toolResult(test.response, test.body)); got != test.want {
			t.Errorf("%s:\n%s\nwant\n%s", test.name, got, test.want)
		}
	}
}
