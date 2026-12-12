// Package openapi checks that the served OpenAPI document agrees with the router, the scope checks, and the MCP tools.
package openapi

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coollabsio/owlee/conformance/harness"
)

// grantable is every scope a token can hold. The table is private to the server, so a new scope must be added here too.
var grantable = []string{
	"errors:read", "errors:write", "errors:delete", "errors:admin",
	"replays:read",
	"sourcemaps:write",
	"projects:read", "projects:write", "projects:delete",
	"status:read", "status:write", "status:delete",
	"agents:read", "agents:write", "agents:delete", "agents:admin",
	"notifications:read", "notifications:write", "notifications:delete",
	"insights:read", "insights:write", "insights:delete", "insights:admin",
	"flags:read", "flags:write", "flags:delete",
	"domains:read", "domains:write", "domains:delete",
	"telemetry:read",
	"sources:read", "sources:write", "sources:delete", "sources:admin",
	"workspace:read", "workspace:write", "workspace:delete",
	"members:read", "members:write", "members:delete",
	"audit:read",
	"privacy:read", "privacy:delete",
	"admin:read", "admin:write", "admin:delete",
}

// undocumentedScopes are for sentry-cli uploads, outside this document.
var undocumentedScopes = []string{"sourcemaps:write"}

// environmental maps an operation to the documented status it answers in a
// black-box run instead of its 2xx, because the test cannot stub what the
// server reaches outside itself.
var environmental = map[string]int{
	// The server looks up the TXT record of _owlee-verify.contract.example for
	// real, finds no record, and answers 400 bad_request, which the document lists for this operation.
	"verify_domain": 400,
}

type operation struct {
	id, method, path, scope string
	parameters              []map[string]any
	requestSchema           any
	status                  int
	schema                  any // nil for a success with no body, such as 204
	responses               map[string]any
}

func resolve(t *testing.T, document map[string]any, item any) map[string]any {
	t.Helper()
	m, _ := item.(map[string]any)
	ref, ok := m["$ref"].(string)
	if !ok {
		return m
	}
	var node any = document
	for _, part := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
		object, _ := node.(map[string]any)
		node = object[part]
	}
	if node == nil {
		t.Fatalf("dangling $ref %s", ref)
	}
	return node.(map[string]any)
}

func jsonSchema(holder map[string]any) any {
	content, _ := holder["content"].(map[string]any)
	media, _ := content["application/json"].(map[string]any)
	return media["schema"]
}

// operations walks the document in sorted key order.
func operations(t *testing.T, document map[string]any) []operation {
	t.Helper()
	paths := document["paths"].(map[string]any)
	var found []operation
	for _, path := range sortedKeys(paths) {
		item := paths[path].(map[string]any)
		shared, _ := item["parameters"].([]any)
		for _, method := range sortedKeys(item) {
			if method == "parameters" {
				continue
			}
			op := item[method].(map[string]any)
			own, _ := op["parameters"].([]any)
			var params []map[string]any
			for _, p := range append(append([]any{}, shared...), own...) {
				param := resolve(t, document, p)
				// Only a repeat of the previous parameter goes.
				if n := len(params); n > 0 && params[n-1]["name"] == param["name"] && params[n-1]["in"] == param["in"] {
					continue
				}
				params = append(params, param)
			}
			var requestSchema any
			if body, ok := op["requestBody"].(map[string]any); ok {
				requestSchema = jsonSchema(body)
			}
			responses := op["responses"].(map[string]any)
			code := ""
			for _, c := range sortedKeys(responses) {
				if strings.HasPrefix(c, "2") {
					code = c
					break
				}
			}
			if code == "" {
				t.Fatalf("%s %s documents no 2xx", method, path)
			}
			schema := jsonSchema(resolve(t, document, responses[code]))
			if schema == nil && code != "204" {
				t.Fatalf("%s %s %s has no JSON schema", method, path, code)
			}
			scope, ok := op["x-required-scope"].(string)
			if !ok {
				t.Fatalf("%s %s has no x-required-scope", method, path)
			}
			status, _ := strconv.Atoi(code)
			found = append(found, operation{
				id: op["operationId"].(string), method: strings.ToUpper(method), path: path, scope: scope,
				parameters: params, requestSchema: requestSchema, status: status, schema: schema,
				responses: responses,
			})
		}
	}
	return found
}

// lastDeletes must run after the other deletes, in this order: deleting a
// link host deletes its links, deleting a site unlinks its hosts, the privacy
// delete removes the seeded event and replay, deleting the app deletes its
// issues, and deleting the workspace deletes everything, so it is the very
// last operation.
var lastDeletes = []string{
	"delete_link_host",
	"delete_site",
	"delete_privacy_errors",
	"delete_error_app",
	"delete_workspace",
}

// sortOperations puts reads first and deletes last, so every operation finds
// the seeded rows. Deeper paths go first, so a replay is deleted before its app.
func sortOperations(ops []operation) {
	key := func(o operation) [3]int {
		method := 1
		switch o.method {
		case "GET", "HEAD":
			method = 0
		case "DELETE":
			method = 2
		}
		return [3]int{method, slices.Index(lastDeletes, o.id) + 1, -strings.Count(o.path, "/")}
	}
	sort.SliceStable(ops, func(i, j int) bool {
		a, b := key(ops[i]), key(ops[j])
		return slices.Compare(a[:], b[:]) < 0
	})
}

func servedDocument(t *testing.T, s *harness.Server) map[string]any {
	t.Helper()
	return s.Anon().Get("/api/v1/openapi.json").Expect(200).JSON.(map[string]any)
}

// token is a token of the workspace owner with no resource limit, which the
// workspace-wide routes require.
func token(t *testing.T, editor *harness.Client, name string, scopes []string) string {
	t.Helper()
	return editor.Post("/api/api-tokens", map[string]any{
		"name": name, "scopes": scopes, "expires_in_days": nil,
	}).Expect(201).Str("token")
}

// start is sqlite_app: the server and the workspace owner, made root so a
// token can hold the admin scopes. It also returns a member of the owner's
// workspace, made first because the harness invites through the old root.
func start(t *testing.T) (*harness.Server, *harness.Client, *harness.Client) {
	t.Helper()
	s := harness.Start(t)
	editor := s.Editor()
	member := s.Member(editor)
	// hook: sql no route hands the root role to another account
	s.Exec("UPDATE installation_state SET root_user_id = $1 WHERE id = 1", editor.UserID)
	return s, editor, member
}

func label(op operation) string { return fmt.Sprintf("%s %s (%s)", op.method, op.path, op.id) }

func report(t *testing.T, message string, failures map[string][]string) {
	t.Helper()
	if len(failures) == 0 {
		return
	}
	var lines []string
	for _, key := range slices.Sorted(maps.Keys(failures)) {
		lines = append(lines, key+":\n    "+strings.Join(failures[key], "\n    "))
	}
	t.Fatalf("%s (%d operations):\n%s", message, len(failures), strings.Join(lines, "\n"))
}

func TestEveryDocumentedOperationMatchesTheRouter(t *testing.T) {
	t.Parallel()
	s, editor, member := start(t)
	seeded := seed(t, s, editor, member)
	api := editor.WithBearer(token(t, editor, "Contract", grantable))
	document := servedDocument(t, s)
	contract := newContract(document)

	ops := operations(t, document)
	sortOperations(ops)
	if len(ops) != 141 {
		t.Fatalf("the walk found %d operations, want 141", len(ops))
	}

	failures := map[string][]string{}
	for _, op := range ops {
		uri, body := seeded.request(t, op)
		if op.requestSchema != nil {
			if v := contract.violations(op.requestSchema, normalize(body)); len(v) > 0 {
				t.Fatalf("%s request body: %v", op.id, v)
			}
		}
		r := api.Send(harness.Req{Method: op.method, Path: uri, Body: body})
		// The server's scheduler checks the seeded monitor too, and a manual
		// check during its run answers 409. Its check of the local target
		// takes milliseconds, so try again.
		for try := 0; op.id == "run_monitor_check" && r.Status == http.StatusConflict && try < 50; try++ {
			time.Sleep(20 * time.Millisecond)
			r = api.Send(harness.Req{Method: op.method, Path: uri, Body: body})
		}
		expected, schema := op.status, op.schema
		if status, ok := environmental[op.id]; ok {
			expected = status
			schema = jsonSchema(resolve(t, document, op.responses[strconv.Itoa(status)]))
		}
		var problems []string
		switch {
		case r.Status != expected:
			problems = append(problems, fmt.Sprintf("status %d, documented %d: %s", r.Status, expected, r.Text()))
		case schema != nil:
			if r.JSON == nil {
				problems = append(problems, "documented a JSON body, got "+r.Text())
			} else {
				problems = append(problems, contract.violations(schema, r.JSON)...)
			}
		case len(r.Body) != 0:
			problems = append(problems, "documented no body, got "+r.Text())
		}
		if len(problems) > 0 {
			failures[label(op)] = problems
		}
	}
	report(t, "the router disagrees with openapi/v1.json", failures)
}

// For each operation, a token without its x-required-scope gets 403
// missing_scope, and a token with only that scope gets past the scope check.
// The scope check runs before the handler, so the call without the scope
// changes nothing. The call with it runs for real, in the contract order, so
// each delete still finds its row.
func TestEachOperationNeedsItsDocumentedScope(t *testing.T) {
	t.Parallel()
	s, editor, member := start(t)
	seeded := seed(t, s, editor, member)
	document := servedDocument(t, s)
	ops := operations(t, document)
	sortOperations(ops)

	documented := map[string]bool{}
	for _, op := range ops {
		documented[op.scope] = true
	}
	var want []string
	for _, scope := range grantable {
		if !slices.Contains(undocumentedScopes, scope) {
			want = append(want, scope)
		}
	}
	sort.Strings(want)
	if got := slices.Sorted(maps.Keys(documented)); !slices.Equal(got, want) {
		t.Fatalf("every grantable scope reaches a documented operation, and only those:\ngot  %v\nwant %v", got, want)
	}

	only, without := map[string]*harness.Client{}, map[string]*harness.Client{}
	for scope := range documented {
		var others []string
		for _, s := range grantable {
			if s != scope {
				others = append(others, s)
			}
		}
		only[scope] = editor.WithBearer(token(t, editor, "Only "+scope, []string{scope}))
		without[scope] = editor.WithBearer(token(t, editor, "Without "+scope, others))
	}

	failures := map[string][]string{}
	for _, op := range ops {
		uri, body := seeded.request(t, op)
		req := harness.Req{Method: op.method, Path: uri, Body: body}
		var problems []string
		r := without[op.scope].Send(req)
		if r.Status != 403 || r.At("code") != "missing_scope" {
			problems = append(problems, fmt.Sprintf("without %s: %d %s", op.scope, r.Status, r.Text()))
		}
		r = only[op.scope].Send(req)
		if r.Status == 401 || r.Status == 403 {
			problems = append(problems, fmt.Sprintf("with only %s: %d %s", op.scope, r.Status, r.Text()))
		}
		if len(problems) > 0 {
			failures[label(op)] = problems
		}
	}
	report(t, "x-required-scope is wrong", failures)
}

func TestMcpToolsAreDocumentedOperations(t *testing.T) {
	t.Parallel()
	s, editor, _ := start(t)
	api := editor.WithBearer(token(t, editor, "Contract", grantable))
	document := servedDocument(t, s)
	search := func(arguments map[string]any) []any {
		t.Helper()
		reply := api.Post("/api/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": "search_operations", "arguments": arguments}}).Expect(200)
		reply.Eq("result.isError", false)
		found, _ := reply.At("result.structuredContent.operations").([]any)
		return found
	}
	tools := api.Post("/api/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}).Expect(200)
	var names []string
	for i := 0; i < tools.Len("result.tools"); i++ {
		names = append(names, tools.Str("result.tools."+strconv.Itoa(i)+".name"))
	}
	if !slices.Equal(names, []string{"search_operations", "read_operation", "write_operation"}) {
		t.Fatalf("tools = %v", names)
	}

	// The server builds every operation, and parses its x-required-scope,
	// before it answers, so an unknown scope fails the search. A token with
	// every scope lists each documented operation once, with the kind of its
	// method.
	want := map[string]string{}
	paths := document["paths"].(map[string]any)
	for _, path := range sortedKeys(paths) {
		item, _ := paths[path].(map[string]any)
		for method, value := range item {
			if id, ok := harness.At(value, "operationId").(string); ok {
				want[id] = "write"
				if method == "get" {
					want[id] = "read"
				}
			}
		}
	}
	listed := search(map[string]any{})
	got := map[string]string{}
	var ids []string
	for _, entry := range listed {
		id, _ := harness.At(entry, "name").(string)
		kind, _ := harness.At(entry, "kind").(string)
		got[id] = kind
		ids = append(ids, id)
	}
	if len(ids) != len(want) || !harness.JSONEqual(got, want) || !slices.IsSorted(ids) {
		t.Fatalf("search_operations lists %v\nwant the operationIds %v, sorted", ids, want)
	}
	// Clients call operations by name, so these names never change.
	for _, name := range []string{
		"add_incident_update", "create_error_app", "create_incident", "create_link",
		"create_maintenance", "create_monitor", "create_notification_channel", "create_project",
		"create_site", "create_status_page", "create_telemetry_source", "get_event",
		"get_event_properties", "get_incident", "get_issue", "get_link_overview", "get_log",
		"get_log_facets", "get_monitor", "get_service", "get_site", "get_site_breakdown",
		"get_site_overview", "get_site_realtime", "get_site_vitals", "get_status_page", "get_trace",
		"get_workspace", "list_audit_events", "list_domains", "list_error_apps", "list_incidents",
		"list_invitations", "list_issue_events", "list_issues", "list_links", "list_maintenances",
		"list_members", "list_monitors", "list_projects", "list_replays", "list_services",
		"list_site_events", "list_sites", "list_status_pages", "list_telemetry_sources",
		"list_traces", "rename_error_app", "rename_workspace", "run_monitor_check", "search_logs",
		"set_monitor_active", "test_monitor", "test_notification_channel", "update_issue_status",
		"update_link", "update_monitor", "update_project", "update_site", "update_telemetry_source",
		"verify_domain",
	} {
		if _, ok := want[name]; !ok {
			t.Fatalf("%s is missing from %v", name, ids)
		}
	}
	// Each operation name, as the query, finds that operation first, with its input schema.
	for _, id := range ids {
		found := search(map[string]any{"query": id})
		if len(found) == 0 || harness.At(found[0], "name") != id || harness.At(found[0], "inputSchema.type") != "object" {
			t.Errorf("search_operations %s found %s", id, harness.Show(found))
		}
	}
	if found := search(map[string]any{"query": "delete_monitor"}); harness.At(found[0], "destructive") != true {
		t.Fatalf("delete_monitor is not destructive: %s", harness.Show(found[0]))
	}
}

func TestTheDocumentIsPublicAndNamesThisInstance(t *testing.T) {
	t.Parallel()
	s, editor, _ := start(t)
	tok := token(t, editor, "Contract", grantable)
	for _, uri := range []string{"/api/v1/openapi.json", "/api/openapi.json"} {
		for _, caller := range []*harness.Client{s.Anon(), editor.WithBearer(tok)} {
			r := caller.Get(uri).Expect(200)
			r.Eq("openapi", "3.1.0").
				Eq("info.version", "1.7.0").
				// The instance's public origin, which the harness serves on.
				Eq("servers", []any{map[string]any{"url": s.URL + "/api"}})
			for name, want := range map[string]string{
				"access-control-allow-origin": "*",
				"cache-control":               "public, max-age=300",
				"content-type":                "application/json",
			} {
				if got := r.Header.Values(name); len(got) != 1 || got[0] != want {
					t.Fatalf("%s: %s = %q, want %q", uri, name, got, want)
				}
			}
		}
	}
}
