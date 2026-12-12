package ops_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/internal/apptest"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/openapi"
)

func rpc(t *testing.T, env *apptest.Env, token, message string) reply {
	t.Helper()
	return send(t, env, "POST", "/api/mcp", message, "Authorization", "Bearer "+token)
}

const instructions = "Owlee: error tracking, uptime monitors and status pages, product analytics, " +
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

// grantable is every scope a token can hold, as app.Products lists them.
var grantable = []string{
	"errors:read", "errors:write", "errors:delete", "errors:admin", "replays:read", "sourcemaps:write",
	"projects:read", "projects:write", "projects:delete", "status:read", "status:write", "status:delete",
	"agents:read", "agents:write", "agents:delete", "agents:admin", "notifications:read", "notifications:write", "notifications:delete",
	"insights:read", "insights:write", "insights:delete", "insights:admin", "flags:read", "flags:write", "flags:delete", "domains:read", "domains:write", "domains:delete",
	"telemetry:read", "sources:read", "sources:write", "sources:delete", "sources:admin",
	"workspace:read", "workspace:write", "workspace:delete", "members:read", "members:write", "members:delete",
	"audit:read", "privacy:read", "privacy:delete", "admin:read", "admin:write", "admin:delete",
}

// documentedOperation is an operation of the embedded document.
type documentedOperation struct {
	id, method, path, scope string
	requiredQuery           []string
	hasBody                 bool
}

// documented is every operation of the embedded document.
func documented(t *testing.T) []documentedOperation {
	t.Helper()
	type parameter struct {
		Ref      string `json:"$ref"`
		Name     string `json:"name"`
		In       string `json:"in"`
		Required bool   `json:"required"`
	}
	var document struct {
		Paths      map[string]map[string]json.RawMessage `json:"paths"`
		Components struct {
			Parameters map[string]parameter `json:"parameters"`
		} `json:"components"`
	}
	if err := json.Unmarshal(openapi.V1, &document); err != nil {
		t.Fatal(err)
	}
	type operationFields struct {
		ID          string          `json:"operationId"`
		Scope       string          `json:"x-required-scope"`
		Parameters  []parameter     `json:"parameters"`
		RequestBody json.RawMessage `json:"requestBody"`
	}
	var operations []documentedOperation
	for path, item := range document.Paths {
		var shared []parameter
		if raw, ok := item["parameters"]; ok {
			if err := json.Unmarshal(raw, &shared); err != nil {
				t.Fatal(err)
			}
		}
		for method, raw := range item {
			if method == "parameters" {
				continue
			}
			var operation operationFields
			if err := json.Unmarshal(raw, &operation); err != nil {
				t.Fatal(err)
			}
			found := documentedOperation{id: operation.ID, method: strings.ToUpper(method), path: path,
				scope: operation.Scope, hasBody: operation.RequestBody != nil}
			for _, given := range append(slices.Clone(shared), operation.Parameters...) {
				if name, ok := strings.CutPrefix(given.Ref, "#/components/parameters/"); ok {
					given = document.Components.Parameters[name]
				}
				if given.In == "query" && given.Required {
					found.requiredQuery = append(found.requiredQuery, given.Name)
				}
			}
			operations = append(operations, found)
		}
	}
	return operations
}

func toolNames(t *testing.T, body string) []string {
	t.Helper()
	names := []string{}
	for _, tool := range decode(t, body)["result"].(map[string]any)["tools"].([]any) {
		names = append(names, tool.(map[string]any)["name"].(string))
	}
	return names
}

func listedTool(t *testing.T, body, name string) map[string]any {
	t.Helper()
	for _, tool := range decode(t, body)["result"].(map[string]any)["tools"].([]any) {
		if tool.(map[string]any)["name"] == name {
			return tool.(map[string]any)
		}
	}
	t.Fatalf("no tool %s in %s", name, body)
	return nil
}

// callTool calls a tool and returns its result.
func callTool(t *testing.T, env *apptest.Env, token, name, arguments string) map[string]any {
	t.Helper()
	got := rpc(t, env, token, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"`+name+`","arguments":`+arguments+`}}`)
	body := decode(t, got.body)
	if got.status != 200 || body["id"] != float64(7) || body["result"] == nil {
		t.Fatalf("%s %s: %d %s", name, arguments, got.status, got.body)
	}
	return body["result"].(map[string]any)
}

// search calls search_operations and returns the operations it found.
func search(t *testing.T, env *apptest.Env, token, arguments string) []map[string]any {
	t.Helper()
	result := callTool(t, env, token, "search_operations", arguments)
	operations := []map[string]any{}
	for _, entry := range result["structuredContent"].(map[string]any)["operations"].([]any) {
		operations = append(operations, entry.(map[string]any))
	}
	return operations
}

func names(operations []map[string]any) []string {
	out := []string{}
	for _, operation := range operations {
		out = append(out, operation["name"].(string))
	}
	return out
}

func TestMCPProtocol(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		read := createToken(t, env, editor, "errors:read")

		got := rpc(t, env, read, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`)
		want := `{"id":1,"jsonrpc":"2.0","result":{"capabilities":{"tools":{"listChanged":false}},"instructions":"` + instructions +
			`","protocolVersion":"2025-06-18","serverInfo":{"name":"owlee","version":"` + platform.Version + `"}}}`
		if got.status != 200 || got.body != want || got.header.Get("Content-Type") != "application/json" {
			t.Fatalf("initialize: %d %s", got.status, got.body)
		}
		got = rpc(t, env, read, `{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`)
		if decode(t, got.body)["result"].(map[string]any)["protocolVersion"] != "2025-11-25" {
			t.Fatalf("unknown version: %s", got.body)
		}

		got = rpc(t, env, read, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
		if got.status != 202 || got.body != "" {
			t.Fatalf("notification: %d %q", got.status, got.body)
		}
		got = rpc(t, env, read, `{"jsonrpc":"2.0","id":"p","method":"ping"}`)
		if got.status != 200 || got.body != `{"id":"p","jsonrpc":"2.0","result":{}}` {
			t.Fatalf("ping: %d %s", got.status, got.body)
		}
		got = rpc(t, env, read, `{"jsonrpc":"2.0","id":3,"method":"server/discover"}`)
		want = `{"id":3,"jsonrpc":"2.0","result":{"_meta":{"io.modelcontextprotocol/serverInfo":{"name":"owlee","version":"` + platform.Version +
			`"}},"capabilities":{"tools":{}},"instructions":"` + instructions +
			`","resultType":"complete","supportedVersions":["2025-11-25","2025-06-18","2025-03-26"]}}`
		if got.body != want {
			t.Fatalf("discover: %s", got.body)
		}

		for _, test := range []struct {
			name, message string
			status        int
			want          string
		}{
			{"unknown method", `{"jsonrpc":"2.0","id":8,"method":"resources/list"}`, 200,
				`{"error":{"code":-32601,"message":"Unknown method resources/list."},"id":8,"jsonrpc":"2.0"}`},
			{"unknown tool", `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"drop_tables"}}`, 200,
				`{"error":{"code":-32602,"message":"Unknown tool drop_tables."},"id":5,"jsonrpc":"2.0"}`},
			{"no tool name", `{"jsonrpc":"2.0","id":5,"method":"tools/call"}`, 200,
				`{"error":{"code":-32602,"message":"Name the tool to call."},"id":5,"jsonrpc":"2.0"}`},
			{"batch", `[{"jsonrpc":"2.0","id":9,"method":"ping"}]`, 400,
				`{"error":{"code":-32600,"message":"Send one JSON-RPC message, not a batch."},"id":null,"jsonrpc":"2.0"}`},
			{"not JSON", `{"jsonrpc":`, 400,
				`{"error":{"code":-32700,"message":"The body is not JSON."},"id":null,"jsonrpc":"2.0"}`},
			{"trailing text", `{"jsonrpc":"2.0","id":1,"method":"ping"}]`, 400,
				`{"error":{"code":-32700,"message":"The body is not JSON."},"id":null,"jsonrpc":"2.0"}`},
			{"number out of range", `{"jsonrpc":"2.0","id":1e400,"method":"ping"}`, 400,
				`{"error":{"code":-32700,"message":"The body is not JSON."},"id":null,"jsonrpc":"2.0"}`},
			{"null id is a request", `{"jsonrpc":"2.0","id":null,"method":"ping"}`, 200,
				`{"id":null,"jsonrpc":"2.0","result":{}}`},
			// The id prints as the shortest f64 of the number it parsed.
			{"float id", `{"jsonrpc":"2.0","id":1.50,"method":"ping"}`, 200, `{"id":1.5,"jsonrpc":"2.0","result":{}}`},
			{"exponent id", `{"jsonrpc":"2.0","id":1e20,"method":"ping"}`, 200, `{"id":1e+20,"jsonrpc":"2.0","result":{}}`},
			{"negative zero id", `{"jsonrpc":"2.0","id":-0,"method":"ping"}`, 200, `{"id":-0.0,"jsonrpc":"2.0","result":{}}`},
			{"long integer id", `{"jsonrpc":"2.0","id":123456789012345678901234,"method":"ping"}`, 200,
				`{"id":1.2345678901234567e+23,"jsonrpc":"2.0","result":{}}`},
		} {
			got := rpc(t, env, read, test.message)
			if got.status != test.status || got.body != test.want {
				t.Errorf("%s: %d %s", test.name, got.status, got.body)
			}
		}

		// A problem with the arguments is a tool result that the model can read.
		for _, test := range []struct{ name, tool, arguments, want string }{
			{"missing argument", "read_operation", `{"operation":"get_issue","arguments":{}}`, "get_issue needs id."},
			{"no arguments", "read_operation", `{"operation":"get_issue"}`, "get_issue needs id."},
			{"null argument", "read_operation", `{"operation":"get_issue","arguments":{"id":null}}`, "get_issue needs id."},
			{"unknown argument", "read_operation", `{"operation":"list_issues","arguments":{"zeta":"1","alpha":"2"}}`,
				"list_issues has no argument alpha."},
			{"object argument", "read_operation", `{"operation":"get_issue","arguments":{"id":{"a":1}}}`,
				"id must be a string, number, or boolean."},
			{"array query argument", "read_operation", `{"operation":"list_issues","arguments":{"limit":[1]}}`,
				"limit must be a string, number, or boolean."},
			{"operation arguments not an object", "read_operation", `{"operation":"get_issue","arguments":[]}`, "arguments must be an object."},
			{"arguments not an object", "read_operation", `[]`, "arguments must be an object."},
			{"no operation", "write_operation", `{}`, "write_operation needs operation, the operation name."},
			{"unknown operation", "read_operation", `{"operation":"drop_tables"}`,
				"Unknown operation drop_tables. Find it with search_operations."},
			{"arguments next to the operation", "read_operation", `{"operation":"get_issue","id":"APP-1"}`,
				"read_operation has no argument id. Put the arguments of the operation in arguments."},
			{"read a write operation", "read_operation", `{"operation":"update_issue_status","arguments":{"id":"x","status":"resolved"}}`,
				"update_issue_status changes data. Call it with write_operation."},
			{"write a read operation", "write_operation", `{"operation":"get_issue","arguments":{"id":"x"}}`,
				"get_issue only reads. Call it with read_operation."},
			{"search arguments not an object", "search_operations", `"issues"`, "arguments must be an object."},
		} {
			want := `{"content":[{"text":"` + test.want + `","type":"text"}],"isError":true}`
			if got := canonicalValue(t, callTool(t, env, read, test.tool, test.arguments)); got != want {
				t.Errorf("%s: %s", test.name, got)
			}
		}
	})
}

func TestMCPToolsFollowTokenScopes(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		read := createToken(t, env, editor, "errors:read")
		write := createToken(t, env, editor, "errors:read", "errors:write")
		deletes := createToken(t, env, editor, "projects:delete")
		uploads := createToken(t, env, editor, "sourcemaps:write")
		list := `{"jsonrpc":"2.0","id":4,"method":"tools/list"}`

		// read_operation needs a GET operation in the scopes, and write_operation another one.
		for token, want := range map[string]string{
			read:    "[search_operations read_operation]",
			write:   "[search_operations read_operation write_operation]",
			deletes: "[search_operations write_operation]",
			// Source map uploads are outside the document.
			uploads: "[search_operations]",
		} {
			if got := fmt.Sprint(toolNames(t, rpc(t, env, token, list).body)); got != want {
				t.Errorf("tools %s, want %s", got, want)
			}
		}
		// The listing is fixed byte for byte.
		if got := rpc(t, env, write, list).body; got != wantTools {
			t.Fatalf("tools/list: %s", got)
		}

		// Without a query, search_operations lists the operations of the scopes, short.
		var want []string
		for _, operation := range documented(t) {
			if operation.scope == "errors:read" {
				want = append(want, operation.id)
			}
		}
		slices.Sort(want)
		listed := search(t, env, read, `{}`)
		if got := names(listed); !slices.Equal(got, want) {
			t.Fatalf("read listing: %v, want %v", got, want)
		}
		if got := canonicalValue(t, listed[0]); got != `{"kind":"read","name":"get_error_app","title":"Get an error app"}` {
			t.Fatalf("listing entry: %s", got)
		}
		if got := names(search(t, env, read, `{"query":"update issue status"}`)); slices.Contains(got, "update_issue_status") {
			t.Fatalf("a read token found update_issue_status: %v", got)
		}

		// A query gives the best matches, with their input schemas. For equal scores, the shorter name comes first.
		if got := names(search(t, env, write, `{"query":"update issue status"}`)); len(got) < 2 ||
			got[0] != "update_issue_status" || got[1] != "bulk_update_issue_status" {
			t.Fatalf("update issue status: %v", got)
		}
		// The operation name scores 100 more.
		found := search(t, env, write, `{"query":"update_issue_status"}`)
		if got := canonicalValue(t, found[0]); got != `{"description":"Set an issue's status. `+
			"Resolve, ignore, or reopen an issue. `unresolved` reopens it.\",\"inputSchema\":{\"additionalProperties\":false,\"properties\":{\"id\":"+
			"{\"description\":\"The issue id, or a short id such as `APP-12`.\",\"type\":\"string\"},\"status\":{\"enum\":[\"unresolved\",\"resolved\","+
			`"ignored"],"type":"string"}},"required":["id","status"],"type":"object"},"kind":"write","name":"update_issue_status","title":"Set an issue's status"}` {
			t.Fatalf("update_issue_status: %s", got)
		}
		result := callTool(t, env, write, "search_operations", `{"query":"zebra"}`)
		if got := canonicalValue(t, result); got != `{"content":[{"text":"No operation matches the query. `+
			`Call search_operations without a query to get the list of all operations.","type":"text"}],"isError":false,"structuredContent":{"operations":[]}}` {
			t.Fatalf("no match: %s", got)
		}
	})
}

// wantTools is the tools/list answer for a token that can read and write.
const wantTools = `{"id":4,"jsonrpc":"2.0","result":{"tools":[{"annotations":{"destructiveHint":false,"idempotentHint":true,"openWorldHint":false,"readOnlyHint":true,"title":"Search operations"},"description":"Find the Owlee API operations for a task. With query words, it gives the best matches with their input schemas. Without a query, it gives the name, title and kind of every operation that the token can use.","inputSchema":{"additionalProperties":false,"properties":{"query":{"description":"Words for the task, such as \"list issues\" or \"create monitor\", or an operation name.","type":"string"}},"type":"object"},"name":"search_operations","title":"Search operations"}` +
	`,{"annotations":{"destructiveHint":false,"idempotentHint":true,"openWorldHint":false,"readOnlyHint":true,"title":"Run a read operation"},"description":"Run an Owlee API operation of kind read. It only reads data. Get the operation name and its input schema from search_operations.","inputSchema":{"additionalProperties":false,"properties":{"arguments":{"description":"The arguments of the operation, as the inputSchema of its search_operations entry gives them.","type":"object"},"operation":{"description":"The operation name, as search_operations gives it.","type":"string"}},"required":["operation"],"type":"object"},"name":"read_operation","title":"Run a read operation"}` +
	`,{"annotations":{"destructiveHint":true,"idempotentHint":false,"openWorldHint":false,"readOnlyHint":false,"title":"Run a write operation"},"description":"Run an Owlee API operation of kind write. It creates, changes or deletes data. Get the operation name and its input schema from search_operations.","inputSchema":{"additionalProperties":false,"properties":{"arguments":{"description":"The arguments of the operation, as the inputSchema of its search_operations entry gives them.","type":"object"},"operation":{"description":"The operation name, as search_operations gives it.","type":"string"}},"required":["operation"],"type":"object"},"name":"write_operation","title":"Run a write operation"}]}}`

func TestMCPSearchesTheDocumentedOperations(t *testing.T) {
	env := apptest.New(t)
	editor := env.EditorSession(t)
	exec(t, env, "UPDATE installation_state SET root_user_id = $1 WHERE id = 1", editor.UserID)
	token := createToken(t, env, editor, grantable...)
	// A token with every scope lists each documented operation once, sorted, with its kind.
	listed := search(t, env, token, `{}`)
	want := map[string]string{}
	for _, operation := range documented(t) {
		want[operation.id] = "write"
		if operation.method == "GET" {
			want[operation.id] = "read"
		}
	}
	got := map[string]string{}
	for _, operation := range listed {
		got[operation["name"].(string)] = operation["kind"].(string)
	}
	if !slices.IsSorted(names(listed)) || len(got) != len(listed) || fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("listing %v, want %v", got, want)
	}
	// A broad query gives at most 8 operations.
	if found := search(t, env, token, `{"query":"list"}`); len(found) != 8 {
		t.Fatalf("list found %d operations", len(found))
	}
	// Only DELETE operations are destructive.
	for _, test := range []struct {
		query       string
		destructive any
	}{{"delete_monitor", true}, {"create_monitor", nil}, {"list_monitors", nil}} {
		if found := search(t, env, token, `{"query":"`+test.query+`"}`); found[0]["name"] != test.query || found[0]["destructive"] != test.destructive {
			t.Errorf("%s: %v", test.query, found[0])
		}
	}
}

func TestMCPAuthentication(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		read := createToken(t, env, editor, "errors:read")
		ping := `{"jsonrpc":"2.0","id":10,"method":"ping"}`

		got := send(t, env, "POST", "/api/mcp", ping, "Authorization", "Bearer "+read, "Origin", "https://evil.example")
		if got.status != 403 || decode(t, got.body)["code"] != "forbidden" {
			t.Fatalf("foreign origin: %d %s", got.status, got.body)
		}
		got = send(t, env, "POST", "/api/mcp", ping, "Authorization", "Bearer "+read, "Origin", env.App.Config.PublicOrigin)
		if got.status != 200 {
			t.Fatalf("own origin: %d %s", got.status, got.body)
		}
		got = send(t, env, "POST", "/api/mcp", ping, "Cookie", editor.Cookie, "X-Owlee-Workspace", editor.WorkspaceID.String())
		if got.status != 401 || decode(t, got.body)["code"] != "unauthorized" {
			t.Fatalf("cookie: %d %s", got.status, got.body)
		}
		if got = rpc(t, env, "owl_unknown", ping); got.status != 401 {
			t.Fatalf("unknown token: %d %s", got.status, got.body)
		}
		exec(t, env, "UPDATE api_tokens SET paused_at = $1 WHERE token_hash = $2", platform.Now(), platform.HashToken(read))
		if got = rpc(t, env, read, ping); got.status != 401 {
			t.Fatalf("paused token: %d %s", got.status, got.body)
		}
		exec(t, env, "UPDATE api_tokens SET paused_at = NULL, expires_at = $1 WHERE token_hash = $2", platform.Now(), platform.HashToken(read))
		if got = rpc(t, env, read, ping); got.status != 401 {
			t.Fatalf("expired token: %d %s", got.status, got.body)
		}
		for _, method := range []string{"GET", "DELETE"} {
			if got := send(t, env, method, "/api/mcp", "", "Authorization", "Bearer "+read); got.status != 405 {
				t.Errorf("%s: %d", method, got.status)
			}
		}
	})
}

func TestMCPCallsTheErrorsAPI(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		appID, issueID, shortID := seedIssue(t, env, editor)
		read := createToken(t, env, editor, "errors:read")
		write := createToken(t, env, editor, "errors:read", "errors:write")
		call := func(token, tool, operation, arguments string) map[string]any {
			t.Helper()
			return callTool(t, env, token, tool, `{"operation":"`+operation+`","arguments":`+arguments+`}`)
		}
		text := func(result map[string]any) string {
			return result["content"].([]any)[0].(map[string]any)["text"].(string)
		}

		result := call(read, "read_operation", "list_issues", `{"status":"unresolved","app_id":"`+appID+`"}`)
		structured, _ := result["structuredContent"].(map[string]any)
		if result["isError"] != false || structured == nil {
			t.Fatalf("list_issues: %v", result)
		}
		if first := structured["issues"].([]any)[0].(map[string]any); first["id"] != issueID {
			t.Fatalf("list_issues found %v", first["id"])
		}
		if !strings.Contains(text(result), "\n  \"issues\": [\n") || canonical(t, text(result)) != canonicalValue(t, structured) {
			t.Fatalf("the text is not the pretty structured content: %s", text(result))
		}

		if result := call(read, "read_operation", "get_issue", `{"id":"`+shortID+`"}`); result["structuredContent"].(map[string]any)["id"] != issueID {
			t.Fatalf("get_issue by short id: %v", result)
		}
		// The route checks the scope, and its problem stays the text.
		result = call(read, "write_operation", "update_issue_status", `{"id":"`+issueID+`","status":"resolved"}`)
		if result["isError"] != true || result["structuredContent"] != nil || decode(t, text(result))["detail"] != "This token needs the errors:write scope." {
			t.Fatalf("read token updates: %v", result)
		}
		result = call(write, "write_operation", "update_issue_status", `{"id":"`+issueID+`","status":"ignored"}`)
		if result["structuredContent"].(map[string]any)["status"] != "ignored" {
			t.Fatalf("update: %v", result)
		}
		if result := call(read, "read_operation", "get_issue", `{"id":"../error-apps"}`); result["isError"] != true {
			t.Fatalf("path traversal reached another route: %v", result)
		}
		// A number argument reaches the query string with its value.
		seedIssue(t, env, editor)
		result = call(read, "read_operation", "list_issues", `{"limit":1,"status":"all"}`)
		page := result["structuredContent"].(map[string]any)
		if _, more := page["nextCursor"].(string); len(page["issues"].([]any)) != 1 || !more {
			t.Fatalf("limit: %v", result)
		}

		// A 204 answer is a short text, not an error.
		projects := createToken(t, env, editor, "projects:write", "projects:delete")
		created := call(projects, "write_operation", "create_project", `{"name":"Scratch"}`)
		id, _ := created["structuredContent"].(map[string]any)["id"].(string)
		if got := canonicalValue(t, call(projects, "write_operation", "delete_project", `{"id":"`+id+`"}`)); got != `{"content":[{"text":"Done.","type":"text"}],"isError":false}` {
			t.Fatalf("delete_project: %s", got)
		}

		outsider := env.EditorSession(t)
		foreign := createToken(t, env, outsider, "errors:read")
		if result := call(foreign, "read_operation", "get_issue", `{"id":"`+issueID+`"}`); result["isError"] != true {
			t.Fatalf("another workspace read the issue: %v", result)
		}
	})
}

// seedIssue creates an error app through the API and stores one event in it
// through Sentry ingest.
func seedIssue(t *testing.T, env *apptest.Env, session apptest.Session) (appID, issueID, shortID string) {
	t.Helper()
	status, body, _ := env.Do(t, &session, "POST", "/api/error-apps",
		`{"name":"Checkout","platform":"javascript","project_id":"`+session.ProjectID.String()+`"}`)
	created := decode(t, body)
	if status != 200 {
		t.Fatalf("create error app: %d %s", status, body)
	}
	appID = created["id"].(string)
	event := `{"event_id":"` + unique() + `","level":"error","platform":"javascript",` +
		`"exception":{"values":[{"type":"TypeError","value":"cart is undefined"}]}}`
	got := send(t, env, "POST", "/api/"+appID+"/store/", event,
		"X-Sentry-Auth", "Sentry sentry_key="+created["publicKey"].(string)+", sentry_version=7")
	if got.status != 200 {
		t.Fatalf("store event: %d %s", got.status, got.body)
	}
	status, body, _ = env.Do(t, &session, "GET", "/api/error-issues?app_id="+appID, "")
	if status != 200 {
		t.Fatalf("issue feed: %d %s", status, body)
	}
	issue := decode(t, body)["issues"].([]any)[0].(map[string]any)
	return appID, issue["id"].(string), issue["shortId"].(string)
}
