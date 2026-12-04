package apitokens

import (
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
)

// mcpToolNames are the names of a tools/list reply, in its order.
func mcpToolNames(r *harness.Response) []string {
	out := []string{}
	for i := 0; i < r.Len("result.tools"); i++ {
		out = append(out, r.Str("result.tools."+itoa(i)+".name"))
	}
	return out
}

// mcpInputSchema is the inputSchema of the named tool in a tools/list reply.
func mcpInputSchema(t *testing.T, r *harness.Response, name string) any {
	t.Helper()
	for i := 0; i < r.Len("result.tools"); i++ {
		if r.Str("result.tools."+itoa(i)+".name") == name {
			return r.At("result.tools." + itoa(i) + ".inputSchema")
		}
	}
	t.Fatalf("no tool %s in\n%s", name, r.Text())
	return nil
}

func TestMcpCallsTheErrorsAPI(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	_, issue := seedIssue(t, editor, editor.Project, "Checkout", eventOne)
	read := s.Anon().WithBearer(createToken(t, editor, "errors:read").Str("token"))
	write := s.Anon().WithBearer(createToken(t, editor, "errors:read", "errors:write").Str("token"))
	version := s.Anon().Get("/api/meta").Expect(200).Str("version")

	reply := rpc(read, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{
		"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "test", "version": "1"},
	}}).Expect(200)
	reply.Eq("jsonrpc", "2.0").Eq("id", 1).Eq("result.protocolVersion", "2025-06-18").
		Eq("result.capabilities", map[string]any{"tools": map[string]any{"listChanged": false}}).
		Eq("result.serverInfo", map[string]any{"name": "owlee", "version": version})
	rpc(read, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "initialize", "params": map[string]any{"protocolVersion": "1999-01-01"}}).
		Expect(200).Eq("result.protocolVersion", "2025-11-25")

	note := rpc(read, map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}).Expect(202)
	if len(note.Body) != 0 {
		t.Fatalf("notification answered with a body: %s", note.Text())
	}
	rpc(read, map[string]any{"jsonrpc": "2.0", "id": "p", "method": "ping"}).Expect(200).
		Eq("", map[string]any{"jsonrpc": "2.0", "id": "p", "result": map[string]any{}})
	discover := rpc(read, map[string]any{"jsonrpc": "2.0", "id": 3, "method": "server/discover"}).Expect(200).
		Eq("result.resultType", "complete").
		Eq("result.supportedVersions", []string{"2025-11-25", "2025-06-18", "2025-03-26"})
	// The meta key contains dots, so it is read by hand.
	meta, _ := discover.At("result._meta").(map[string]any)
	info, _ := meta["io.modelcontextprotocol/serverInfo"].(map[string]any)
	if info["name"] != "owlee" {
		t.Fatalf("discover serverInfo = %v\n%s", info, discover.Text())
	}

	list := map[string]any{"jsonrpc": "2.0", "id": 4, "method": "tools/list"}
	tools := rpc(read, list).Expect(200)
	eqStrings(t, "read tools", mcpToolNames(tools),
		"get_error_app", "get_event", "get_event_neighbors", "get_issue", "get_replay",
		"list_error_apps", "list_issue_events", "list_issues", "list_replays", "list_sourcemap_bundles")
	listIssues := mcpInputSchema(t, tools, "list_issues")
	if got := harness.At(listIssues, "properties.status.enum"); !harness.JSONEqual(got, []string{"unresolved", "resolved", "ignored", "all"}) {
		t.Fatalf("list_issues status enum = %v", got)
	}
	if got := harness.At(listIssues, "properties.limit.type"); got != "integer" {
		t.Fatalf("list_issues limit type = %v", got)
	}
	tools = rpc(write, list).Expect(200)
	if got := mcpToolNames(tools); got[len(got)-1] != "update_issue_status" {
		t.Fatalf("write tools = %q", got)
	}
	update := mcpInputSchema(t, tools, "update_issue_status")
	if got := harness.At(update, "required"); !harness.JSONEqual(got, []string{"id", "status"}) {
		t.Fatalf("update_issue_status required = %v", got)
	}
	// The body's $ref is inlined.
	if got := harness.At(update, "properties.status.enum"); !harness.JSONEqual(got, []string{"unresolved", "resolved", "ignored"}) {
		t.Fatalf("update_issue_status status enum = %v", got)
	}

	result := tool(t, read, "list_issues", map[string]any{"status": "unresolved"})
	result.Eq("result.isError", false).Eq("result.structuredContent.issues.0.id", issue["id"])
	text := result.Str("result.content.0.text")
	if !harness.JSONEqual(decodeJSON(t, text), result.At("result.structuredContent")) {
		t.Fatalf("text content %s is not the structured content", text)
	}

	tool(t, read, "get_issue", map[string]any{"id": issue["shortId"]}).Eq("result.structuredContent.id", issue["id"])

	result = tool(t, read, "update_issue_status", map[string]any{"id": issue["id"], "status": "resolved"})
	result.Eq("result.isError", true).Missing("result.structuredContent")
	problem := decodeJSON(t, result.Str("result.content.0.text"))
	if detail := harness.At(problem, "detail"); detail != "This token needs the errors:write scope." {
		t.Fatalf("problem detail = %v\n%s", detail, result.Text())
	}
	tool(t, write, "update_issue_status", map[string]any{"id": issue["id"], "status": "ignored"}).
		Eq("result.structuredContent.status", "ignored")
	tool(t, read, "get_issue", map[string]any{"id": "../error-apps"}).Eq("result.isError", true)

	// A number argument reaches the query string with its value.
	seedIssue(t, editor, editor.Project, "Billing", "22222222222222222222222222222222")
	result = tool(t, read, "list_issues", map[string]any{"limit": 1})
	result.Eq("result.isError", false)
	if n := result.Len("result.structuredContent.issues"); n != 1 {
		t.Fatalf("limit 1 listed %d issues\n%s", n, result.Text())
	}
	if _, ok := result.At("result.structuredContent.nextCursor").(string); !ok {
		t.Fatalf("no nextCursor\n%s", result.Text())
	}
	rpc(read, map[string]any{"jsonrpc": "2.0", "id": 11, "method": "tools/call", "params": map[string]any{
		"name": "list_issues", "arguments": map[string]any{"limit": []any{1}},
	}}).Expect(200).Eq("error.code", -32602)

	// A 204 answer is a short text, not an error.
	projects := s.Anon().WithBearer(createToken(t, editor, "projects:write", "projects:delete").Str("token"))
	created := tool(t, projects, "create_project", map[string]any{"name": "Scratch"})
	created.Eq("result.isError", false)
	tool(t, projects, "delete_project", map[string]any{"id": created.Str("result.structuredContent.id")}).
		Eq("result", map[string]any{"content": []any{map[string]any{"type": "text", "text": "Done."}}, "isError": false})

	rpc(read, map[string]any{"jsonrpc": "2.0", "id": 5, "method": "tools/call", "params": map[string]any{"name": "drop_tables"}}).
		Eq("error.code", -32602)
	rpc(read, map[string]any{"jsonrpc": "2.0", "id": 6, "method": "tools/call", "params": map[string]any{"name": "get_issue", "arguments": map[string]any{}}}).
		Eq("error.code", -32602)
	rpc(read, map[string]any{"jsonrpc": "2.0", "id": 8, "method": "resources/list"}).Eq("error.code", -32601)
	rpc(read, []any{map[string]any{"jsonrpc": "2.0", "id": 9, "method": "ping"}}).Expect(400).Eq("error.code", -32600)

	ping := map[string]any{"jsonrpc": "2.0", "id": 10, "method": "ping"}
	read.Send(harness.Req{Method: "POST", Path: "/api/mcp", Body: ping, Header: map[string]string{"Origin": "https://evil.example"}}).Expect(403)
	read.Send(harness.Req{Method: "POST", Path: "/api/mcp", Body: ping, Header: map[string]string{"Origin": s.EnvValue("OWLEE_PUBLIC_ORIGIN")}}).Expect(200)
	editor.Post("/api/mcp", ping).Expect(401)
	s.Anon().WithBearer("owl_unknown").Post("/api/mcp", ping).Expect(401)
	for _, method := range []string{"GET", "DELETE"} {
		read.Do(method, "/api/mcp", nil).Expect(405)
	}
}
