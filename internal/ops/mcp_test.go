package ops_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/apps/server/openapi"
	"github.com/coollabsio/owlee/internal/apptest"
	"github.com/coollabsio/owlee/internal/platform"
)

func rpc(t *testing.T, env *apptest.Env, token, message string) reply {
	t.Helper()
	return send(t, env, "POST", "/api/mcp", message, "Authorization", "Bearer "+token)
}

const instructions = "Owlee: error tracking, uptime monitors and status pages, product analytics, " +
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

// grantable is every scope a token can hold, as app.Products lists them.
var grantable = []string{
	"errors:read", "errors:write", "errors:delete", "replays:read", "sourcemaps:write",
	"projects:read", "projects:write", "projects:delete", "status:read", "status:write", "status:delete",
	"agents:read", "agents:write", "agents:delete", "notifications:read", "notifications:write", "notifications:delete",
	"insights:read", "insights:write", "insights:delete", "domains:read", "domains:write", "domains:delete",
	"telemetry:read", "sources:read", "sources:write", "sources:delete",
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
			{"missing argument", `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"get_issue","arguments":{}}}`, 200,
				`{"error":{"code":-32602,"message":"get_issue needs id."},"id":6,"jsonrpc":"2.0"}`},
			{"null argument", `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"get_issue","arguments":{"id":null}}}`, 200,
				`{"error":{"code":-32602,"message":"get_issue needs id."},"id":6,"jsonrpc":"2.0"}`},
			{"unknown argument", `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"list_issues","arguments":{"zeta":"1","alpha":"2"}}}`, 200,
				`{"error":{"code":-32602,"message":"list_issues has no argument alpha."},"id":6,"jsonrpc":"2.0"}`},
			{"object argument", `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"get_issue","arguments":{"id":{"a":1}}}}`, 200,
				`{"error":{"code":-32602,"message":"id must be a string, number, or boolean."},"id":6,"jsonrpc":"2.0"}`},
			{"array query argument", `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"list_issues","arguments":{"limit":[1]}}}`, 200,
				`{"error":{"code":-32602,"message":"limit must be a string, number, or boolean."},"id":6,"jsonrpc":"2.0"}`},
			{"arguments not an object", `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"get_issue","arguments":[]}}`, 200,
				`{"error":{"code":-32602,"message":"arguments must be an object."},"id":6,"jsonrpc":"2.0"}`},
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
			// The id prints as serde_json prints the number it parsed.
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
	})
}

func TestMCPToolsFollowTokenScopes(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		read := createToken(t, env, editor, "errors:read")
		write := createToken(t, env, editor, "errors:read", "errors:write")
		uploads := createToken(t, env, editor, "sourcemaps:write")
		list := `{"jsonrpc":"2.0","id":4,"method":"tools/list"}`

		got := rpc(t, env, read, list).body
		if names := fmt.Sprint(toolNames(t, got)); names != "[get_error_app get_event get_event_neighbors get_issue get_replay "+
			"list_error_apps list_issue_events list_issues list_replays list_sourcemap_bundles]" {
			t.Fatalf("read tools: %s", names)
		}
		// The listings are the Rust server's, byte for byte.
		if apps := canonicalValue(t, listedTool(t, got, "list_error_apps")); apps != `{"annotations":{"destructiveHint":false,"idempotentHint":true,`+
			`"openWorldHint":false,"readOnlyHint":true,"title":"List error apps"},"description":"List error apps. The error tracking apps in the workspace `+
			`that the token can see, with issue and event counts.","inputSchema":{"additionalProperties":false,"properties":{"project":`+
			`{"description":"Only resources of this project. An unknown id is 404.","format":"uuid","type":"string"}},"required":[],"type":"object"},`+
			`"name":"list_error_apps","title":"List error apps"}` {
			t.Fatalf("list_error_apps: %s", apps)
		}

		got = rpc(t, env, write, list).body
		var want []string
		for _, operation := range documented(t) {
			if operation.scope == "errors:read" || operation.scope == "errors:write" {
				want = append(want, operation.id)
			}
		}
		slices.Sort(want)
		if names := toolNames(t, got); !slices.Equal(names, want) || names[len(names)-1] != "update_issue_status" {
			t.Fatalf("write tools: %v, want %v", names, want)
		}
		if update := canonicalValue(t, listedTool(t, got, "update_issue_status")); update != `{"annotations":{"destructiveHint":false,`+
			`"idempotentHint":false,"openWorldHint":false,"readOnlyHint":false,"title":"Set an issue's status"},"description":"Set an issue's status. `+
			"Resolve, ignore, or reopen an issue. `unresolved` reopens it.\",\"inputSchema\":{\"additionalProperties\":false,\"properties\":{\"id\":"+
			"{\"description\":\"The issue id, or a short id such as `APP-12`.\",\"type\":\"string\"},\"status\":{\"enum\":[\"unresolved\",\"resolved\","+
			`"ignored"],"type":"string"}},"required":["id","status"],"type":"object"},"name":"update_issue_status","title":"Set an issue's status"}` {
			t.Fatalf("update_issue_status: %s", update)
		}

		// Source map uploads are outside the document, so the scope lists no tool.
		if got := rpc(t, env, uploads, list).body; got != `{"id":4,"jsonrpc":"2.0","result":{"tools":[]}}` {
			t.Fatalf("sourcemaps tools: %s", got)
		}
	})
}

// TestMCPToolsAreDocumentedOperations ports tests/it/openapi.rs
// mcp_tools_are_documented_operations.
func TestMCPToolsAreDocumentedOperations(t *testing.T) {
	env := apptest.New(t)
	editor := env.EditorSession(t)
	exec(t, env, "UPDATE installation_state SET root_user_id = $1 WHERE id = 1", editor.UserID)
	token := createToken(t, env, editor, grantable...)
	got := rpc(t, env, token, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if got.status != 200 {
		t.Fatalf("tools/list: %d %s", got.status, got.body)
	}
	tools := toolNames(t, got.body)
	// Clients call tools by name, so these names never change.
	for _, name := range []string{
		"add_incident_update", "create_error_app", "create_incident", "create_link", "create_maintenance",
		"create_monitor", "create_notification_channel", "create_project", "create_site", "create_status_page",
		"create_telemetry_source", "get_event", "get_event_properties", "get_incident", "get_issue",
		"get_link_overview", "get_log", "get_log_facets", "get_monitor", "get_service", "get_site",
		"get_site_breakdown", "get_site_overview", "get_site_realtime", "get_site_vitals", "get_status_page",
		"get_trace", "get_workspace", "list_audit_events", "list_domains", "list_error_apps", "list_incidents",
		"list_invitations", "list_issue_events", "list_issues", "list_links", "list_maintenances", "list_members",
		"list_monitors", "list_projects", "list_replays", "list_services", "list_site_events", "list_sites",
		"list_status_pages", "list_telemetry_sources", "list_traces", "rename_error_app", "rename_workspace",
		"run_monitor_check", "search_logs", "set_monitor_active", "test_monitor", "test_notification_channel",
		"update_issue_status", "update_link", "update_monitor", "update_project", "update_site",
		"update_telemetry_source", "verify_domain",
	} {
		if !slices.Contains(tools, name) {
			t.Errorf("%s is missing from %v", name, tools)
		}
	}
	// A token with every scope sees each documented operation as exactly one tool.
	var ids []string
	for _, operation := range documented(t) {
		ids = append(ids, operation.id)
	}
	slices.Sort(ids)
	if sorted := slices.Sorted(slices.Values(tools)); !slices.Equal(sorted, ids) || !slices.Equal(tools, sorted) {
		t.Fatalf("tools %v, want the operations %v, sorted", tools, ids)
	}

	annotations := func(name string) string { return canonicalValue(t, listedTool(t, got.body, name)["annotations"]) }
	for name, want := range map[string]string{
		"list_monitors":  `{"destructiveHint":false,"idempotentHint":true,"openWorldHint":false,"readOnlyHint":true,"title":"List monitors"}`,
		"delete_monitor": `{"destructiveHint":true,"idempotentHint":true,"openWorldHint":false,"readOnlyHint":false,"title":"Delete a monitor"}`,
		"create_monitor": `{"destructiveHint":false,"idempotentHint":false,"openWorldHint":false,"readOnlyHint":false,"title":"Create a monitor"}`,
		"update_monitor": `{"destructiveHint":false,"idempotentHint":true,"openWorldHint":false,"readOnlyHint":false,"title":"Update a monitor"}`,
	} {
		if got := annotations(name); got != want {
			t.Errorf("%s annotations: %s", name, got)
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
		call := func(token, name, arguments string) map[string]any {
			t.Helper()
			got := rpc(t, env, token, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"`+name+`","arguments":`+arguments+`}}`)
			body := decode(t, got.body)
			if got.status != 200 || body["id"] != float64(7) || body["result"] == nil {
				t.Fatalf("%s: %d %s", name, got.status, got.body)
			}
			return body["result"].(map[string]any)
		}
		text := func(result map[string]any) string {
			return result["content"].([]any)[0].(map[string]any)["text"].(string)
		}

		result := call(read, "list_issues", `{"status":"unresolved","app_id":"`+appID+`"}`)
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

		if result := call(read, "get_issue", `{"id":"`+shortID+`"}`); result["structuredContent"].(map[string]any)["id"] != issueID {
			t.Fatalf("get_issue by short id: %v", result)
		}
		// The route checks the scope, and its problem stays the text.
		result = call(read, "update_issue_status", `{"id":"`+issueID+`","status":"resolved"}`)
		if result["isError"] != true || result["structuredContent"] != nil || decode(t, text(result))["detail"] != "This token needs the errors:write scope." {
			t.Fatalf("read token updates: %v", result)
		}
		result = call(write, "update_issue_status", `{"id":"`+issueID+`","status":"ignored"}`)
		if result["structuredContent"].(map[string]any)["status"] != "ignored" {
			t.Fatalf("update: %v", result)
		}
		if result := call(read, "get_issue", `{"id":"../error-apps"}`); result["isError"] != true {
			t.Fatalf("path traversal reached another route: %v", result)
		}
		// A number argument reaches the query string with its value.
		seedIssue(t, env, editor)
		result = call(read, "list_issues", `{"limit":1,"status":"all"}`)
		page := result["structuredContent"].(map[string]any)
		if _, more := page["nextCursor"].(string); len(page["issues"].([]any)) != 1 || !more {
			t.Fatalf("limit: %v", result)
		}

		// A 204 answer is a short text, not an error.
		projects := createToken(t, env, editor, "projects:write", "projects:delete")
		created := call(projects, "create_project", `{"name":"Scratch"}`)
		id, _ := created["structuredContent"].(map[string]any)["id"].(string)
		if got := canonicalValue(t, call(projects, "delete_project", `{"id":"`+id+`"}`)); got != `{"content":[{"text":"Done.","type":"text"}],"isError":false}` {
			t.Fatalf("delete_project: %s", got)
		}

		outsider := env.EditorSession(t)
		foreign := createToken(t, env, outsider, "errors:read")
		if result := call(foreign, "get_issue", `{"id":"`+issueID+`"}`); result["isError"] != true {
			t.Fatalf("another workspace read the issue: %v", result)
		}
	})
}

// seedIssue creates an error app through the API and stores one event in it
// through Sentry ingest, as tests/api_tokens.rs does.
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
