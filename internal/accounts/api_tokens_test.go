package accounts_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/apptest"
	"github.com/coollabsio/owlee/internal/platform"
)

const tokDayMillis = 86_400_000

const tokEventOne = "11111111111111111111111111111111"

type tokReply struct {
	status int
	raw    string
	body   any
}

type tokHeader [2]string

func tokCall(t *testing.T, env *apptest.Env, method, path, body string, headers ...tokHeader) tokReply {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	request, err := http.NewRequest(method, env.URL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	for _, header := range headers {
		request.Header.Add(header[0], header[1])
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	reply := tokReply{status: response.StatusCode, raw: string(data)}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &reply.body); err != nil {
			t.Fatalf("%s %s: body is not JSON: %s", method, path, data)
		}
	}
	return reply
}

func tokCookie(session apptest.Session) []tokHeader {
	return []tokHeader{{"Cookie", session.Cookie}, {app.WorkspaceHeader, session.WorkspaceID.String()}}
}

func tokBearer(token string) []tokHeader {
	return []tokHeader{{"Authorization", "Bearer " + token}}
}

func tokJoin(groups ...[]tokHeader) []tokHeader {
	var out []tokHeader
	for _, group := range groups {
		out = append(out, group...)
	}
	return out
}

func tokJSON(t *testing.T, text string) any {
	t.Helper()
	var value any
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		t.Fatalf("bad expected JSON %s: %v", text, err)
	}
	return value
}

func tokGet(value any, path ...any) any {
	for _, step := range path {
		switch key := step.(type) {
		case string:
			object, _ := value.(map[string]any)
			value = object[key]
		case int:
			list, _ := value.([]any)
			if key < 0 || key >= len(list) {
				return nil
			}
			value = list[key]
		}
	}
	return value
}

func tokString(t *testing.T, value any, path ...any) string {
	t.Helper()
	text, ok := tokGet(value, path...).(string)
	if !ok {
		t.Fatalf("%v is not a string in %v", path, value)
	}
	return text
}

func tokExpect(t *testing.T, step string, got any, want string) {
	t.Helper()
	if !reflect.DeepEqual(got, tokJSON(t, want)) {
		encoded, _ := json.Marshal(got)
		t.Fatalf("%s: got %s, want %s", step, encoded, want)
	}
}

func tokStatus(t *testing.T, step string, reply tokReply, want int) {
	t.Helper()
	if reply.status != want {
		t.Fatalf("%s: status %d, want %d: %s", step, reply.status, want, reply.raw)
	}
}

func tokEncode(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func tokMillis(t *testing.T, value any, field string) int64 {
	t.Helper()
	at, err := time.Parse(time.RFC3339Nano, tokString(t, value, field))
	if err != nil {
		t.Fatal(err)
	}
	return at.UnixMilli()
}

func tokIDs(t *testing.T, list any) []string {
	t.Helper()
	items, ok := list.([]any)
	if !ok {
		t.Fatalf("%v is not a list", list)
	}
	ids := []string{}
	for index := range items {
		ids = append(ids, tokString(t, items, index, "id"))
	}
	return ids
}

func tokExpectIDs(t *testing.T, step string, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("%s: ids %q, want %q", step, got, want)
	}
}

func tokCreate(t *testing.T, env *apptest.Env, session apptest.Session, scopes ...string) any {
	t.Helper()
	reply := tokCall(t, env, "POST", "/api/api-tokens",
		`{"name":"CI","scopes":`+tokEncode(t, scopes)+`,"expires_in_days":null}`, tokCookie(session)...)
	tokStatus(t, "create token", reply, http.StatusCreated)
	return reply.body
}

func tokCreateLimited(t *testing.T, env *apptest.Env, session apptest.Session, scopes []string, resources string) tokReply {
	t.Helper()
	return tokCall(t, env, "POST", "/api/api-tokens",
		`{"name":"Limited","scopes":`+tokEncode(t, scopes)+`,"expires_in_days":null,"resources":`+resources+`}`, tokCookie(session)...)
}

// tokSeedIssue makes an error app with one ingested event, so the app has one issue.
func tokSeedIssue(t *testing.T, env *apptest.Env, editor apptest.Session, projectID, name, eventID string) (errorApp, issue any) {
	t.Helper()
	created := tokCall(t, env, "POST", "/api/error-apps",
		`{"name":`+tokEncode(t, name)+`,"platform":"php","project_id":`+tokEncode(t, projectID)+`}`, tokCookie(editor)...)
	if created.status == http.StatusNotFound {
		t.Skip("needs errortrack port")
	}
	tokStatus(t, "create error app", created, http.StatusOK)
	id := tokString(t, created.body, "id")
	key := tokString(t, created.body, "publicKey")
	event := `{"event_id":"` + eventID + `","level":"error","platform":"php","environment":"production",` +
		`"exception":{"values":[{"type":"RuntimeException","value":"disk full"}]}}`
	stored := tokCall(t, env, "POST", "/api/"+id+"/store/", event,
		tokHeader{"X-Sentry-Auth", "Sentry sentry_key=" + key + ", sentry_version=7"})
	tokStatus(t, "ingest event", stored, http.StatusOK)
	feed := tokCall(t, env, "GET", "/api/error-issues?app_id="+id, "", tokCookie(editor)...)
	tokStatus(t, "issue feed", feed, http.StatusOK)
	return created.body, tokGet(feed.body, "issues", 0)
}

func tokExec(t *testing.T, env *apptest.Env, query string, args ...any) {
	t.Helper()
	if _, err := env.App.DB.ExecContext(context.Background(), query, args...); err != nil {
		t.Fatal(err)
	}
}

func tokRPC(t *testing.T, env *apptest.Env, token, message string) tokReply {
	t.Helper()
	return tokCall(t, env, "POST", "/api/mcp", message, tokBearer(token)...)
}

// tokTool runs an operation with read_operation or write_operation.
func tokTool(t *testing.T, env *apptest.Env, token, tool, operation, arguments string) any {
	t.Helper()
	reply := tokRPC(t, env, token, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"`+tool+
		`","arguments":{"operation":"`+operation+`","arguments":`+arguments+`}}}`)
	tokStatus(t, "tools/call "+tool+" "+operation, reply, http.StatusOK)
	tokExpect(t, "tools/call id", tokGet(reply.body, "id"), `7`)
	return tokGet(reply.body, "result")
}

func TestTokTokensFollowTheirOwner(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)

		reply := tokCall(t, env, "POST", "/api/api-tokens",
			`{"name":"  Claude  ","scopes":["errors:read","errors:read"],"expires_in_days":30}`, tokCookie(editor)...)
		tokStatus(t, "create read token", reply, http.StatusCreated)
		created := reply.body
		read := tokString(t, created, "token")
		if !strings.HasPrefix(read, "owl_") || len(read) != 47 {
			t.Fatalf("token %q is not owl_ and 43 characters", read)
		}
		tokExpect(t, "prefix", tokGet(created, "prefix"), tokEncode(t, read[:12]))
		tokExpect(t, "trimmed name", tokGet(created, "name"), `"Claude"`)
		tokExpect(t, "deduplicated scopes", tokGet(created, "scopes"), `["errors:read"]`)
		tokExpect(t, "never used", tokGet(created, "last_used_at"), `null`)
		if got := tokMillis(t, created, "expires_at") - tokMillis(t, created, "created_at"); got != 30*tokDayMillis {
			t.Fatalf("expires 30 days after creation, got %d ms", got)
		}

		list := tokCall(t, env, "GET", "/api/api-tokens", "", tokCookie(editor)...)
		tokStatus(t, "list tokens", list, http.StatusOK)
		listed := map[string]any{}
		for key, value := range created.(map[string]any) {
			if key != "token" {
				listed[key] = value
			}
		}
		tokExpect(t, "list holds the token without its secret", list.body, tokEncode(t, []any{listed}))

		reply = tokCall(t, env, "POST", "/api/api-tokens", `{"name":" ","scopes":["root"],"expires_in_days":14}`, tokCookie(editor)...)
		tokStatus(t, "invalid token", reply, http.StatusUnprocessableEntity)
		tokExpect(t, "invalid token fields", tokGet(reply.body, "fields"),
			`{"name":"Use 1 to 100 characters.","scopes":"Choose known scopes only.","expires_in_days":"Choose 7, 30, 90, or 365 days, or no expiry."}`)
		reply = tokCall(t, env, "POST", "/api/api-tokens",
			`{"name":"`+strings.Repeat("x", 101)+`","scopes":[],"expires_in_days":null}`, tokCookie(editor)...)
		tokStatus(t, "long name, no scopes", reply, http.StatusUnprocessableEntity)
		tokExpect(t, "long name, no scopes fields", tokGet(reply.body, "fields"),
			`{"name":"Use 1 to 100 characters.","scopes":"Choose at least one scope."}`)

		member := env.MemberSession(t, editor.WorkspaceID)
		reply = tokCall(t, env, "POST", "/api/api-tokens",
			`{"name":"Mine","scopes":["errors:read","errors:write"],"expires_in_days":null}`, tokCookie(member)...)
		tokStatus(t, "member asks for write scope", reply, http.StatusUnprocessableEntity)
		tokExpect(t, "member write scope fields", tokGet(reply.body, "fields"),
			`{"scopes":"A workspace member can choose read scopes only."}`)

		_, issue := tokSeedIssue(t, env, editor, editor.ProjectID.String(), "Checkout", tokEventOne)
		issueID := tokString(t, issue, "id")

		feed := tokCall(t, env, "GET", "/api/error-issues", "", tokBearer(read)...)
		tokStatus(t, "read token lists issues", feed, http.StatusOK)
		tokExpect(t, "feed issue id", tokGet(feed.body, "issues", 0, "id"), tokEncode(t, issueID))
		tokExpect(t, "feed issue title", tokGet(feed.body, "issues", 0, "title"), tokEncode(t, tokGet(issue, "title")))
		list = tokCall(t, env, "GET", "/api/api-tokens", "", tokCookie(editor)...)
		if _, ok := tokGet(list.body, 0, "last_used_at").(string); !ok {
			t.Fatalf("a used token has last_used_at: %s", list.raw)
		}

		reply = tokCall(t, env, "PATCH", "/api/error-issues/"+issueID, `{"status":"resolved"}`, tokBearer(read)...)
		tokStatus(t, "read token resolves", reply, http.StatusForbidden)
		tokExpect(t, "missing scope code", tokGet(reply.body, "code"), `"missing_scope"`)
		tokExpect(t, "missing scope detail", tokGet(reply.body, "detail"), `"This token needs the errors:write scope."`)

		for _, route := range [][2]string{
			{"GET", "/api/dashboard"},
			{"GET", "/api/api-tokens"},
			{"POST", "/api/api-tokens"},
			{"GET", "/api/auth/me"},
			{"GET", "/api/workspaces"},
		} {
			reply := tokCall(t, env, route[0], route[1], "", tokJoin(tokBearer(read), tokCookie(editor))...)
			tokStatus(t, route[0]+" "+route[1], reply, http.StatusForbidden)
			tokExpect(t, route[1]+" code", tokGet(reply.body, "code"), `"token_not_allowed"`)
		}

		other := env.EditorSession(t)
		reply = tokCall(t, env, "GET", "/api/error-issues", "",
			tokJoin(tokBearer(read), []tokHeader{{app.WorkspaceHeader, other.WorkspaceID.String()}})...)
		tokStatus(t, "token with a foreign workspace header", reply, http.StatusNotFound)
		tokExpect(t, "foreign workspace code", tokGet(reply.body, "code"), `"workspace_not_found"`)
		reply = tokCall(t, env, "GET", "/api/error-issues", "",
			tokJoin(tokBearer(read), []tokHeader{{app.WorkspaceHeader, editor.WorkspaceID.String()}})...)
		tokStatus(t, "token with its own workspace header", reply, http.StatusOK)

		write := tokString(t, tokCreate(t, env, editor, "errors:read", "errors:write"), "token")
		reply = tokCall(t, env, "PATCH", "/api/error-issues/"+issueID, `{"status":"resolved"}`,
			tokJoin(tokBearer(write), []tokHeader{{"Origin", "https://elsewhere.example"}})...)
		tokStatus(t, "token ignores the origin check", reply, http.StatusOK)
		tokExpect(t, "resolved", tokGet(reply.body, "status"), `"resolved"`)

		memberToken := tokString(t, tokCreate(t, env, member, "errors:read"), "token")
		feed = tokCall(t, env, "GET", "/api/error-issues", "", tokBearer(memberToken)...)
		tokStatus(t, "member token lists issues", feed, http.StatusOK)
		tokExpect(t, "member feed issue id", tokGet(feed.body, "issues", 0, "id"), tokEncode(t, issueID))

		memberList := tokCall(t, env, "GET", "/api/api-tokens", "", tokCookie(member)...)
		if got := len(memberList.body.([]any)); got != 1 {
			t.Fatalf("member lists only their own token, got %d: %s", got, memberList.raw)
		}
		readID := tokString(t, created, "id")
		tokStatus(t, "member revokes the editor's token",
			tokCall(t, env, "DELETE", "/api/api-tokens/"+readID, "", tokCookie(member)...), http.StatusNotFound)
		tokStatus(t, "editor revokes own token",
			tokCall(t, env, "DELETE", "/api/api-tokens/"+readID, "", tokCookie(editor)...), http.StatusNoContent)
		reply = tokCall(t, env, "GET", "/api/error-issues", "", tokBearer(read)...)
		tokStatus(t, "revoked token", reply, http.StatusUnauthorized)
		tokExpect(t, "revoked token code", tokGet(reply.body, "code"), `"unauthorized"`)
		list = tokCall(t, env, "GET", "/api/api-tokens", "", tokCookie(editor)...)
		if got := len(list.body.([]any)); got != 1 {
			t.Fatalf("editor keeps one token after revoking, got %d: %s", got, list.raw)
		}
		tokExpect(t, "remaining token scopes", tokGet(list.body, 0, "scopes"), `["errors:read","errors:write"]`)

		var audited int64
		if err := env.App.DB.QueryRowContext(context.Background(),
			"SELECT COUNT(*) FROM audit_events WHERE workspace_id = $1 AND action IN ('api_token.created', 'api_token.revoked')",
			editor.WorkspaceID.String()).Scan(&audited); err != nil {
			t.Fatal(err)
		}
		if audited != 4 {
			t.Fatalf("audited token events = %d, want 4", audited)
		}

		tokExec(t, env, "UPDATE api_tokens SET expires_at = 1 WHERE token_hash = $1", platform.HashToken(write))
		tokStatus(t, "expired token", tokCall(t, env, "GET", "/api/error-issues", "", tokBearer(write)...), http.StatusUnauthorized)

		tokExec(t, env, "UPDATE users SET disabled_at = 1 WHERE id = $1", member.UserID.String())
		tokStatus(t, "disabled user's token", tokCall(t, env, "GET", "/api/error-issues", "", tokBearer(memberToken)...), http.StatusUnauthorized)

		tokStatus(t, "unknown token", tokCall(t, env, "GET", "/api/error-issues", "", tokBearer("owl_unknown")...), http.StatusUnauthorized)
	})
}

func TestTokMCPCallsTheErrorsAPI(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		read := tokString(t, tokCreate(t, env, editor, "errors:read"), "token")
		write := tokString(t, tokCreate(t, env, editor, "errors:read", "errors:write"), "token")

		reply := tokRPC(t, env, read, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{`+
			`"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`)
		tokStatus(t, "initialize", reply, http.StatusOK)
		tokExpect(t, "jsonrpc", tokGet(reply.body, "jsonrpc"), `"2.0"`)
		tokExpect(t, "initialize id", tokGet(reply.body, "id"), `1`)
		tokExpect(t, "negotiated version", tokGet(reply.body, "result", "protocolVersion"), `"2025-06-18"`)
		tokExpect(t, "capabilities", tokGet(reply.body, "result", "capabilities"), `{"tools":{"listChanged":false}}`)
		tokExpect(t, "server info", tokGet(reply.body, "result", "serverInfo"), `{"name":"owlee","version":"`+platform.Version+`"}`)
		reply = tokRPC(t, env, read, `{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`)
		tokExpect(t, "unknown version falls back to latest", tokGet(reply.body, "result", "protocolVersion"), `"2025-11-25"`)

		reply = tokRPC(t, env, read, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
		if reply.status != http.StatusAccepted || reply.raw != "" {
			t.Fatalf("notification: status %d body %q, want 202 and no body", reply.status, reply.raw)
		}
		reply = tokRPC(t, env, read, `{"jsonrpc":"2.0","id":"p","method":"ping"}`)
		tokExpect(t, "ping", reply.body, `{"jsonrpc":"2.0","id":"p","result":{}}`)
		reply = tokRPC(t, env, read, `{"jsonrpc":"2.0","id":3,"method":"server/discover"}`)
		tokExpect(t, "discover result type", tokGet(reply.body, "result", "resultType"), `"complete"`)
		tokExpect(t, "discover versions", tokGet(reply.body, "result", "supportedVersions"), `["2025-11-25","2025-06-18","2025-03-26"]`)
		tokExpect(t, "discover server name", tokGet(reply.body, "result", "_meta", "io.modelcontextprotocol/serverInfo", "name"), `"owlee"`)

		names := func(reply tokReply) []string {
			tools, _ := tokGet(reply.body, "result", "tools").([]any)
			out := []string{}
			for index := range tools {
				out = append(out, tokString(t, tools, index, "name"))
			}
			return out
		}
		list := `{"jsonrpc":"2.0","id":4,"method":"tools/list"}`
		tokExpectIDs(t, "read token tools", names(tokRPC(t, env, read, list)), "search_operations", "read_operation")
		tokExpectIDs(t, "write token tools", names(tokRPC(t, env, write, list)), "search_operations", "read_operation", "write_operation")

		search := func(token, query string) any {
			reply := tokRPC(t, env, token, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"search_operations",`+
				`"arguments":{"query":`+tokEncode(t, query)+`}}}`)
			tokStatus(t, "search_operations", reply, http.StatusOK)
			return tokGet(reply.body, "result", "structuredContent", "operations", 0)
		}
		listIssues := search(read, "list_issues")
		tokExpect(t, "list_issues status enum", tokGet(listIssues, "inputSchema", "properties", "status", "enum"),
			`["unresolved","resolved","ignored","all"]`)
		tokExpect(t, "list_issues limit type", tokGet(listIssues, "inputSchema", "properties", "limit", "type"), `"integer"`)
		update := search(write, "update_issue_status")
		tokExpect(t, "update_issue_status kind", tokGet(update, "kind"), `"write"`)
		tokExpect(t, "update_issue_status required", tokGet(update, "inputSchema", "required"), `["id","status"]`)
		tokExpect(t, "the body's $ref is inlined", tokGet(update, "inputSchema", "properties", "status", "enum"),
			`["unresolved","resolved","ignored"]`)

		reply = tokRPC(t, env, read, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"drop_tables"}}`)
		tokExpect(t, "unknown tool", tokGet(reply.body, "error", "code"), `-32602`)
		result := tokTool(t, env, read, "read_operation", "get_issue", `{}`)
		tokExpect(t, "get_issue without id", result, `{"content":[{"type":"text","text":"get_issue needs id."}],"isError":true}`)
		reply = tokRPC(t, env, read, `{"jsonrpc":"2.0","id":8,"method":"resources/list"}`)
		tokExpect(t, "unknown method", tokGet(reply.body, "error", "code"), `-32601`)
		reply = tokRPC(t, env, read, `[{"jsonrpc":"2.0","id":9,"method":"ping"}]`)
		tokStatus(t, "batch", reply, http.StatusBadRequest)
		tokExpect(t, "batch code", tokGet(reply.body, "error", "code"), `-32600`)

		ping := `{"jsonrpc":"2.0","id":10,"method":"ping"}`
		tokStatus(t, "foreign origin", tokCall(t, env, "POST", "/api/mcp", ping,
			tokJoin(tokBearer(read), []tokHeader{{"Origin", "https://evil.example"}})...), http.StatusForbidden)
		tokStatus(t, "public origin", tokCall(t, env, "POST", "/api/mcp", ping,
			tokJoin(tokBearer(read), []tokHeader{{"Origin", "http://127.0.0.1"}})...), http.StatusOK)
		tokStatus(t, "cookie only", tokCall(t, env, "POST", "/api/mcp", ping, tokCookie(editor)...), http.StatusUnauthorized)
		tokStatus(t, "unknown token", tokCall(t, env, "POST", "/api/mcp", ping, tokBearer("owl_unknown")...), http.StatusUnauthorized)
		for _, method := range []string{"GET", "DELETE"} {
			tokStatus(t, method+" /api/mcp", tokCall(t, env, method, "/api/mcp", "", tokBearer(read)...), http.StatusMethodNotAllowed)
		}

		_, issue := tokSeedIssue(t, env, editor, editor.ProjectID.String(), "Checkout", tokEventOne)
		issueID := tokEncode(t, tokGet(issue, "id"))

		result = tokTool(t, env, read, "read_operation", "list_issues", `{"status":"unresolved"}`)
		tokExpect(t, "list_issues is not an error", tokGet(result, "isError"), `false`)
		tokExpect(t, "list_issues first issue", tokGet(result, "structuredContent", "issues", 0, "id"), issueID)
		tokExpect(t, "text mirrors structured content", tokJSON(t, tokString(t, result, "content", 0, "text")),
			tokEncode(t, tokGet(result, "structuredContent")))

		shortID := tokString(t, issue, "shortId")
		result = tokTool(t, env, read, "read_operation", "get_issue", `{"id":`+tokEncode(t, shortID)+`}`)
		tokExpect(t, "get_issue by short id", tokGet(result, "structuredContent", "id"), issueID)

		result = tokTool(t, env, read, "write_operation", "update_issue_status", `{"id":`+issueID+`,"status":"resolved"}`)
		tokExpect(t, "read token cannot update", tokGet(result, "isError"), `true`)
		tokExpect(t, "missing scope problem", tokGet(tokJSON(t, tokString(t, result, "content", 0, "text")), "detail"),
			`"This token needs the errors:write scope."`)
		if _, ok := result.(map[string]any)["structuredContent"]; ok {
			t.Fatalf("an error result has no structured content: %v", result)
		}
		result = tokTool(t, env, write, "write_operation", "update_issue_status", `{"id":`+issueID+`,"status":"ignored"}`)
		tokExpect(t, "write token ignores", tokGet(result, "structuredContent", "status"), `"ignored"`)
		result = tokTool(t, env, read, "read_operation", "get_issue", `{"id":"../error-apps"}`)
		tokExpect(t, "path traversal id", tokGet(result, "isError"), `true`)

		// A number argument reaches the query string with its value.
		tokSeedIssue(t, env, editor, editor.ProjectID.String(), "Billing", "22222222222222222222222222222222")
		result = tokTool(t, env, read, "read_operation", "list_issues", `{"limit":1}`)
		tokExpect(t, "list_issues limit is not an error", tokGet(result, "isError"), `false`)
		if issues, _ := tokGet(result, "structuredContent", "issues").([]any); len(issues) != 1 {
			t.Fatalf("list_issues limit 1 returned %d issues", len(issues))
		}
		if _, ok := tokGet(result, "structuredContent", "nextCursor").(string); !ok {
			t.Fatalf("list_issues limit 1 has no next cursor: %v", result)
		}
		result = tokTool(t, env, read, "read_operation", "list_issues", `{"limit":[1]}`)
		tokExpect(t, "array limit", tokGet(result, "isError"), `true`)

		// A 204 answer is a short text, not an error.
		projects := tokString(t, tokCreate(t, env, editor, "projects:write", "projects:delete"), "token")
		created := tokTool(t, env, projects, "write_operation", "create_project", `{"name":"Scratch"}`)
		tokExpect(t, "create_project is not an error", tokGet(created, "isError"), `false`)
		id := tokEncode(t, tokGet(created, "structuredContent", "id"))
		deleted := tokTool(t, env, projects, "write_operation", "delete_project", `{"id":`+id+`}`)
		tokExpect(t, "delete_project", deleted, `{"content":[{"type":"text","text":"Done."}],"isError":false}`)
	})
}

func TestTokResourceLimitsHideOtherResources(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		shop := editor.ProjectID.String()
		reply := tokCall(t, env, "POST", "/api/projects", `{"name":"Billing"}`, tokCookie(editor)...)
		tokStatus(t, "create Billing project", reply, http.StatusCreated)
		billing := tokString(t, reply.body, "id")
		checkoutApp, shopIssue := tokSeedIssue(t, env, editor, shop, "Checkout", tokEventOne)
		invoicesApp, billingIssue := tokSeedIssue(t, env, editor, billing, "Invoices", "22222222222222222222222222222222")
		checkout := tokString(t, checkoutApp, "id")
		invoices := tokString(t, invoicesApp, "id")
		shopIssueID := tokString(t, shopIssue, "id")
		billingIssueID := tokString(t, billingIssue, "id")
		detail := tokCall(t, env, "GET", "/api/error-issues/"+billingIssueID, "", tokCookie(editor)...)
		billingEvent := tokString(t, detail.body, "latestEventId")
		detail = tokCall(t, env, "GET", "/api/error-issues/"+shopIssueID, "", tokCookie(editor)...)
		shopEvent := tokString(t, detail.body, "latestEventId")

		reply = tokCreateLimited(t, env, editor, []string{"errors:read", "errors:write", "errors:delete", "errors:admin"},
			`{"projects":["`+shop+`","`+shop+`"],"error_apps":[]}`)
		tokStatus(t, "create project-limited token", reply, http.StatusCreated)
		tokExpect(t, "deduplicated project limit", tokGet(reply.body, "resources"), `{"projects":["`+shop+`"],"error_apps":[]}`)
		byProject := tokBearer(tokString(t, reply.body, "token"))
		reply = tokCreateLimited(t, env, editor, []string{"errors:read"}, `{"projects":[],"error_apps":["`+checkout+`"]}`)
		tokStatus(t, "create app-limited token", reply, http.StatusCreated)
		byAppToken := tokString(t, reply.body, "token")
		byApp := tokBearer(byAppToken)
		list := tokCall(t, env, "GET", "/api/api-tokens", "", tokCookie(editor)...)
		tokExpect(t, "newest token limit", tokGet(list.body, 0, "resources"), `{"projects":[],"error_apps":["`+checkout+`"]}`)
		tokExpect(t, "older token limit", tokGet(list.body, 1, "resources"), `{"projects":["`+shop+`"],"error_apps":[]}`)

		apps := tokCall(t, env, "GET", "/api/error-apps", "", byProject...)
		tokStatus(t, "project token lists apps", apps, http.StatusOK)
		tokExpectIDs(t, "project token apps", tokIDs(t, apps.body), checkout)
		feed := tokCall(t, env, "GET", "/api/error-issues", "", byProject...)
		tokExpectIDs(t, "project token issues", tokIDs(t, tokGet(feed.body, "issues")), shopIssueID)
		tokExpect(t, "project token counts", tokGet(feed.body, "counts"), `{"unresolved":1,"resolved":0,"ignored":0}`)
		feed = tokCall(t, env, "GET", "/api/error-issues?app_id="+invoices, "", byProject...)
		tokExpect(t, "foreign app issues", tokGet(feed.body, "issues"), `[]`)
		tokExpect(t, "foreign app environments", tokGet(feed.body, "environments"), `[]`)
		tokStatus(t, "own event", tokCall(t, env, "GET", "/api/error-events/"+shopEvent, "", byProject...), http.StatusOK)

		shortID := tokString(t, billingIssue, "shortId")
		for _, request := range [][3]string{
			{"GET", "/api/error-apps/" + invoices, ""},
			{"PUT", "/api/error-apps/" + invoices + "/quota", `{"daily_quota":5}`},
			{"PUT", "/api/error-apps/" + invoices + "/protection", `{"allowedDomains":[],"inboundFilters":[],"spikeProtection":false}`},
			{"DELETE", "/api/error-apps/" + invoices, ""},
			{"GET", "/api/error-issues/" + billingIssueID, ""},
			{"GET", "/api/error-issues/" + shortID, ""},
			{"GET", "/api/error-issues/" + billingIssueID + "/events", ""},
			{"GET", "/api/error-issues/" + billingIssueID + "/events/" + billingEvent + "/neighbors", ""},
			{"PATCH", "/api/error-issues/" + billingIssueID, `{"status":"resolved"}`},
			{"GET", "/api/error-events/" + billingEvent, ""},
		} {
			reply := tokCall(t, env, request[0], request[1], request[2], byProject...)
			tokStatus(t, request[0]+" "+request[1], reply, http.StatusNotFound)
			tokExpect(t, request[0]+" "+request[1]+" code", tokGet(reply.body, "code"), `"not_found"`)
		}
		reply = tokCall(t, env, "POST", "/api/error-issues/bulk",
			`{"ids":["`+shopIssueID+`","`+billingIssueID+`","`+shortID+`"],"status":"resolved"}`, byProject...)
		tokStatus(t, "bulk resolve", reply, http.StatusOK)
		tokExpect(t, "bulk touches only reachable issues", reply.body, `{"updated":1}`)
		untouched := tokCall(t, env, "GET", "/api/error-issues/"+billingIssueID, "", tokCookie(editor)...)
		tokExpect(t, "billing issue untouched", tokGet(untouched.body, "status"), `"unresolved"`)
		untouched = tokCall(t, env, "GET", "/api/error-apps/"+invoices, "", tokCookie(editor)...)
		tokExpect(t, "invoices quota untouched", tokGet(untouched.body, "quotaOverride"), `null`)
		tokExpect(t, "invoices protection untouched", tokGet(untouched.body, "spikeProtection"), `true`)

		reply = tokCall(t, env, "POST", "/api/error-apps", `{"name":"Payroll","platform":"php","project_id":"`+billing+`"}`, byProject...)
		tokStatus(t, "app in a foreign project", reply, http.StatusForbidden)
		tokExpect(t, "resource not allowed code", tokGet(reply.body, "code"), `"resource_not_allowed"`)
		tokExpect(t, "resource not allowed detail", tokGet(reply.body, "detail"), `"This token cannot use this project."`)
		reply = tokCall(t, env, "POST", "/api/error-apps", `{"name":"Storefront","platform":"php","project_id":"`+shop+`"}`, byProject...)
		tokStatus(t, "app in the token's project", reply, http.StatusOK)
		storefront := tokString(t, reply.body, "id")

		apps = tokCall(t, env, "GET", "/api/error-apps", "", byProject...)
		tokExpectIDs(t, "project token sees new app", tokIDs(t, apps.body), checkout, storefront)
		apps = tokCall(t, env, "GET", "/api/error-apps", "", byApp...)
		tokExpectIDs(t, "app token apps", tokIDs(t, apps.body), checkout)
		tokStatus(t, "app token reads another app", tokCall(t, env, "GET", "/api/error-apps/"+storefront, "", byApp...), http.StatusNotFound)
		apps = tokCall(t, env, "GET", "/api/error-apps", "", tokCookie(editor)...)
		tokExpectIDs(t, "cookie sees every app", tokIDs(t, apps.body), checkout, invoices, storefront)

		result := tokTool(t, env, byAppToken, "read_operation", "list_issues", `{"status":"all"}`)
		tokExpectIDs(t, "app token MCP issues", tokIDs(t, tokGet(result, "structuredContent", "issues")), shopIssueID)
		result = tokTool(t, env, byAppToken, "read_operation", "get_issue", `{"id":"`+billingIssueID+`"}`)
		tokExpect(t, "app token MCP foreign issue is an error", tokGet(result, "isError"), `true`)
		problem := tokJSON(t, tokString(t, result, "content", 0, "text"))
		tokExpect(t, "app token MCP foreign issue detail", tokGet(problem, "detail"), `"That resource does not exist."`)

		other := env.EditorSession(t)
		foreignApp, _ := tokSeedIssue(t, env, other, other.ProjectID.String(), "Elsewhere", "33333333333333333333333333333333")
		for _, resources := range []string{
			`{"projects":[],"error_apps":[]}`,
			`{"projects":["` + other.ProjectID.String() + `"],"error_apps":[]}`,
			`{"projects":[],"error_apps":["` + tokString(t, foreignApp, "id") + `"]}`,
			`{"projects":[],"error_apps":["999999"]}`,
			`{"projects":["not-an-id"],"error_apps":["` + checkout + `"]}`,
		} {
			reply := tokCreateLimited(t, env, editor, []string{"errors:read"}, resources)
			tokStatus(t, resources, reply, http.StatusUnprocessableEntity)
			message := "Choose projects and apps in this workspace."
			if resources == `{"projects":[],"error_apps":[]}` {
				message = "Choose at least one project or app."
			}
			tokExpect(t, resources+" fields", tokGet(reply.body, "fields"), `{"resources":"`+message+`"}`)
		}
		reply = tokCreateLimited(t, env, editor, []string{"errors:read"}, `null`)
		tokStatus(t, "unlimited token", reply, http.StatusCreated)
		tokExpect(t, "unlimited resources", tokGet(reply.body, "resources"), `null`)
		apps = tokCall(t, env, "GET", "/api/error-apps", "", tokBearer(tokString(t, reply.body, "token"))...)
		if got := len(apps.body.([]any)); got != 3 {
			t.Fatalf("unlimited token sees 3 apps, got %d: %s", got, apps.raw)
		}
	})
}

func TestTokRotateAndPauseKeepTheToken(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		member := env.MemberSession(t, editor.WorkspaceID)
		errorApp, _ := tokSeedIssue(t, env, editor, editor.ProjectID.String(), "Billing", tokEventOne)
		reply := tokCreateLimited(t, env, editor, []string{"errors:read"},
			`{"projects":[],"error_apps":["`+tokString(t, errorApp, "id")+`"]}`)
		tokStatus(t, "create token", reply, http.StatusCreated)
		created := reply.body
		id := tokString(t, created, "id")
		old := tokString(t, created, "token")

		reply = tokCall(t, env, "POST", "/api/api-tokens/"+id+"/rotate", "", tokCookie(editor)...)
		tokStatus(t, "rotate", reply, http.StatusOK)
		rotated := reply.body
		fresh := tokString(t, rotated, "token")
		if !strings.HasPrefix(fresh, "owl_") {
			t.Fatalf("rotated token %q starts with owl_", fresh)
		}
		tokExpect(t, "rotated prefix", tokGet(rotated, "prefix"), tokEncode(t, fresh[:12]))
		if reflect.DeepEqual(tokGet(rotated, "prefix"), tokGet(created, "prefix")) {
			t.Fatal("rotate changes the prefix")
		}
		for _, field := range []string{"id", "name", "scopes", "resources", "created_at", "expires_at"} {
			tokExpect(t, "rotate keeps "+field, tokGet(rotated, field), tokEncode(t, tokGet(created, field)))
		}
		tokExpect(t, "rotated token not paused", tokGet(rotated, "paused_at"), `null`)
		tokStatus(t, "old token after rotate", tokCall(t, env, "GET", "/api/error-issues", "", tokBearer(old)...), http.StatusUnauthorized)
		tokStatus(t, "new token after rotate", tokCall(t, env, "GET", "/api/error-issues", "", tokBearer(fresh)...), http.StatusOK)
		list := tokCall(t, env, "GET", "/api/api-tokens", "", tokCookie(editor)...)
		if _, has := tokGet(list.body, 0).(map[string]any)["token"]; has {
			t.Fatalf("list hides the token: %s", list.raw)
		}
		tokExpect(t, "list shows rotated prefix", tokGet(list.body, 0, "prefix"), tokEncode(t, tokGet(rotated, "prefix")))

		ping := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
		reply = tokCall(t, env, "POST", "/api/api-tokens/"+id+"/pause", "", tokCookie(editor)...)
		tokStatus(t, "pause", reply, http.StatusOK)
		pausedAt := tokGet(reply.body, "paused_at")
		if _, ok := pausedAt.(string); !ok {
			t.Fatalf("paused token has paused_at: %s", reply.raw)
		}
		reply = tokCall(t, env, "POST", "/api/api-tokens/"+id+"/pause", "", tokCookie(editor)...)
		tokStatus(t, "pause again", reply, http.StatusOK)
		tokExpect(t, "pause again keeps the first time", tokGet(reply.body, "paused_at"), tokEncode(t, pausedAt))
		list = tokCall(t, env, "GET", "/api/api-tokens", "", tokCookie(editor)...)
		tokExpect(t, "list shows paused_at", tokGet(list.body, 0, "paused_at"), tokEncode(t, pausedAt))
		tokStatus(t, "paused token", tokCall(t, env, "GET", "/api/error-issues", "", tokBearer(fresh)...), http.StatusUnauthorized)
		tokStatus(t, "paused token MCP", tokRPC(t, env, fresh, ping), http.StatusUnauthorized)

		reply = tokCall(t, env, "POST", "/api/api-tokens/"+id+"/rotate", "", tokCookie(editor)...)
		tokStatus(t, "rotate paused", reply, http.StatusOK)
		tokExpect(t, "rotate keeps the pause", tokGet(reply.body, "paused_at"), tokEncode(t, pausedAt))
		fresh = tokString(t, reply.body, "token")
		tokStatus(t, "rotated paused token", tokCall(t, env, "GET", "/api/error-issues", "", tokBearer(fresh)...), http.StatusUnauthorized)

		reply = tokCall(t, env, "POST", "/api/api-tokens/"+id+"/resume", "", tokCookie(editor)...)
		tokStatus(t, "resume", reply, http.StatusOK)
		tokExpect(t, "resumed paused_at", tokGet(reply.body, "paused_at"), `null`)
		tokStatus(t, "resumed token", tokCall(t, env, "GET", "/api/error-issues", "", tokBearer(fresh)...), http.StatusOK)
		tokStatus(t, "resumed token MCP", tokRPC(t, env, fresh, ping), http.StatusOK)

		for _, action := range []string{"rotate", "pause", "resume"} {
			path := "/api/api-tokens/" + id + "/" + action
			tokStatus(t, "member "+action, tokCall(t, env, "POST", path, "", tokCookie(member)...), http.StatusNotFound)
			reply := tokCall(t, env, "POST", path, "", tokBearer(fresh)...)
			tokStatus(t, "token "+action, reply, http.StatusForbidden)
			tokExpect(t, "token "+action+" code", tokGet(reply.body, "code"), `"token_not_allowed"`)
		}
		tokStatus(t, "token still works", tokCall(t, env, "GET", "/api/error-issues", "", tokBearer(fresh)...), http.StatusOK)

		tokStatus(t, "revoke", tokCall(t, env, "DELETE", "/api/api-tokens/"+id, "", tokCookie(editor)...), http.StatusNoContent)
		tokStatus(t, "rotate revoked", tokCall(t, env, "POST", "/api/api-tokens/"+id+"/rotate", "", tokCookie(editor)...), http.StatusNotFound)

		rows, err := env.App.DB.QueryContext(context.Background(),
			"SELECT action FROM audit_events WHERE workspace_id = $1 AND resource_id = $2", editor.WorkspaceID.String(), id)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		audited := []string{}
		for rows.Next() {
			var action string
			if err := rows.Scan(&action); err != nil {
				t.Fatal(err)
			}
			audited = append(audited, action)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		slices.Sort(audited)
		tokExpectIDs(t, "audited actions", audited, "api_token.created", "api_token.paused", "api_token.paused",
			"api_token.resumed", "api_token.revoked", "api_token.rotated", "api_token.rotated")
	})
}

// tokAllScopes is every grantable scope, in canonical order. The names are the API contract.
var tokAllScopes = []string{
	"errors:read",
	"errors:write",
	"errors:delete",
	"replays:read",
	"sourcemaps:write",
	"projects:read",
	"projects:write",
	"projects:delete",
	"status:read",
	"status:write",
	"status:delete",
	"agents:read",
	"agents:write",
	"agents:delete",
	"notifications:read",
	"notifications:write",
	"notifications:delete",
	"insights:read",
	"insights:write",
	"insights:delete",
	"flags:read",
	"flags:write",
	"flags:delete",
	"domains:read",
	"domains:write",
	"domains:delete",
	"telemetry:read",
	"sources:read",
	"sources:write",
	"sources:delete",
	"workspace:read",
	"workspace:write",
	"workspace:delete",
	"members:read",
	"members:write",
	"members:delete",
	"audit:read",
	"privacy:read",
	"privacy:delete",
}

func tokMonitor(t *testing.T, env *apptest.Env, editor apptest.Session, projectID, name string) string {
	t.Helper()
	reply := tokCall(t, env, "POST", "/api/monitors",
		`{"name":`+tokEncode(t, name)+`,"job_type":"http","url":"https://example.com/health","interval_seconds":60,`+
			`"timeout_ms":3000,"failure_threshold":1,"project_id":`+tokEncode(t, projectID)+`}`, tokCookie(editor)...)
	tokStatus(t, "create monitor "+name, reply, http.StatusCreated)
	return tokString(t, reply.body, "id")
}

func TestTokEveryScopeRoundTrips(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		reversed := slices.Clone(tokAllScopes)
		slices.Reverse(reversed)
		created := tokCreate(t, env, editor, reversed...)
		tokExpect(t, "canonical scopes", tokGet(created, "scopes"), tokEncode(t, tokAllScopes))
		list := tokCall(t, env, "GET", "/api/api-tokens", "", tokCookie(editor)...)
		tokExpect(t, "listed scopes", tokGet(list.body, 0, "scopes"), tokEncode(t, tokAllScopes))
		tokStatus(t, "telemetry:write", tokCreateLimited(t, env, editor, []string{"telemetry:write"}, `null`),
			http.StatusUnprocessableEntity)
	})
}

func TestTokStatusTokensReachStatusRoutesOnly(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		monitor := tokMonitor(t, env, editor, editor.ProjectID.String(), "API")
		token := tokBearer(tokString(t, tokCreate(t, env, editor, "status:read"), "token"))

		monitors := tokCall(t, env, "GET", "/api/monitors", "", token...)
		tokStatus(t, "list monitors", monitors, http.StatusOK)
		tokExpectIDs(t, "monitors", tokIDs(t, monitors.body), monitor)
		for _, path := range []string{"/api/monitors", "/api/monitors/test"} {
			reply := tokCall(t, env, "POST", path, `{}`, token...)
			tokStatus(t, "POST "+path, reply, http.StatusForbidden)
			tokExpect(t, "POST "+path+" detail", tokGet(reply.body, "detail"), `"This token needs the status:write scope."`)
		}
		reply := tokCall(t, env, "GET", "/api/dashboard", "", token...)
		tokStatus(t, "dashboard", reply, http.StatusForbidden)
		tokExpect(t, "dashboard code", tokGet(reply.body, "code"), `"token_not_allowed"`)
	})
}

func TestTokProjectLimitsNarrowStatusLists(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		shop := editor.ProjectID.String()
		reply := tokCall(t, env, "POST", "/api/projects", `{"name":"Billing"}`, tokCookie(editor)...)
		tokStatus(t, "create Billing project", reply, http.StatusCreated)
		billing := tokString(t, reply.body, "id")
		tokMonitor(t, env, editor, shop, "Shop")
		billingMonitor := tokMonitor(t, env, editor, billing, "Billing")
		reply = tokCreateLimited(t, env, editor, []string{"status:read"}, `{"projects":["`+billing+`"],"error_apps":[]}`)
		tokStatus(t, "create project-limited token", reply, http.StatusCreated)
		token := tokBearer(tokString(t, reply.body, "token"))

		for _, path := range []string{"/api/monitors", "/api/monitors?project=" + billing} {
			monitors := tokCall(t, env, "GET", path, "", token...)
			tokStatus(t, path, monitors, http.StatusOK)
			tokExpectIDs(t, path, tokIDs(t, monitors.body), billingMonitor)
		}
		tokStatus(t, "foreign project monitors",
			tokCall(t, env, "GET", "/api/monitors?project="+shop, "", token...), http.StatusNotFound)
	})
}

// A workspace member cannot choose a product whose routes answer 403 to
// members even for read.
func TestTokMembersCannotChooseAdminOnlyProducts(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		member := env.MemberSession(t, editor.WorkspaceID)
		for _, scope := range []string{"notifications:read", "audit:read", "privacy:read"} {
			reply := tokCreateLimited(t, env, member, []string{scope}, `null`)
			tokStatus(t, "member "+scope, reply, http.StatusUnprocessableEntity)
			tokString(t, reply.body, "fields", "scopes")
			tokStatus(t, "editor "+scope, tokCreateLimited(t, env, editor, []string{scope}, `null`), http.StatusCreated)
		}
		tokStatus(t, "member reads members and workspace",
			tokCreateLimited(t, env, member, []string{"members:read", "workspace:read"}, `null`), http.StatusCreated)
	})
}

// A token limited to projects or apps cannot hold a scope on workspace-wide data.
func TestTokLimitedTokensCannotHoldWorkspaceWideScopes(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		limit := `{"projects":["` + editor.ProjectID.String() + `"],"error_apps":[]}`
		for _, scope := range []string{
			"notifications:read",
			"domains:read",
			"workspace:write",
			"workspace:delete",
			"members:read",
			"members:write",
			"audit:read",
			"privacy:delete",
		} {
			reply := tokCreateLimited(t, env, editor, []string{"errors:read", scope}, limit)
			tokStatus(t, "limited "+scope, reply, http.StatusUnprocessableEntity)
			tokString(t, reply.body, "fields", "scopes")
			tokStatus(t, "unlimited "+scope, tokCreateLimited(t, env, editor, []string{scope}, `null`), http.StatusCreated)
		}
		tokStatus(t, "limited workspace:read",
			tokCreateLimited(t, env, editor, []string{"errors:read", "workspace:read"}, limit), http.StatusCreated)
	})
}

// Only the workspace owner can delete the workspace, so only the owner can
// choose workspace:delete. A workspace admin gets 422 instead of a token
// that always answers 403.
func TestTokOnlyTheOwnerCanChooseWorkspaceDelete(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		owner := env.EditorSession(t)
		admin := env.MemberSession(t, owner.WorkspaceID)
		tokExec(t, env, "UPDATE memberships SET role = $1 WHERE workspace_id = $2 AND user_id = $3",
			"admin", owner.WorkspaceID.String(), admin.UserID.String())
		reply := tokCreateLimited(t, env, admin, []string{"workspace:delete"}, `null`)
		tokStatus(t, "admin workspace:delete", reply, http.StatusUnprocessableEntity)
		tokString(t, reply.body, "fields", "scopes")
		tokStatus(t, "admin workspace:write and members:write",
			tokCreateLimited(t, env, admin, []string{"workspace:write", "members:write"}, `null`), http.StatusCreated)
		tokStatus(t, "owner workspace:delete",
			tokCreateLimited(t, env, owner, []string{"workspace:delete"}, `null`), http.StatusCreated)
	})
}
