package errortrack_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/apptest"
	"github.com/coollabsio/owlee/internal/platform"
)

// each runs the test on SQLite and on Postgres with ingest buckets wide
// enough that a test never meets a rate limit it did not ask for.
func each(t *testing.T, test func(t *testing.T, env *apptest.Env)) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		env.App.Limits.ErrorIP = app.PerMinute(60, 100_000)
		env.App.Limits.ErrorProject = app.PerMinute(120, 100_000)
		test(t, env)
	})
}

type reply struct {
	status int
	body   string
	header http.Header
}

// json is the body as a decoded value. Numbers are float64.
func (r reply) json(t *testing.T) any {
	t.Helper()
	var value any
	if err := json.Unmarshal([]byte(r.body), &value); err != nil {
		t.Fatalf("status %d, body is not JSON: %q", r.status, r.body)
	}
	return value
}

// at walks a decoded value by object keys and array indexes.
func at(value any, path ...any) any {
	for _, step := range path {
		switch step := step.(type) {
		case string:
			object, _ := value.(map[string]any)
			value = object[step]
		case int:
			list, _ := value.([]any)
			if step >= len(list) {
				return nil
			}
			value = list[step]
		}
	}
	return value
}

func text(value any, path ...any) string {
	found, _ := at(value, path...).(string)
	return found
}

// same compares JSON values, so `1` and `1.0` and key order do not matter.
func same(t *testing.T, got any, want string) {
	t.Helper()
	var expected any
	if err := json.Unmarshal([]byte(want), &expected); err != nil {
		t.Fatalf("bad expectation %s: %v", want, err)
	}
	gotText, _ := json.Marshal(got)
	wantText, _ := json.Marshal(expected)
	if string(gotText) != string(wantText) {
		t.Fatalf("got  %s\nwant %s", gotText, wantText)
	}
}

func equal[T comparable](t *testing.T, got, want T) {
	t.Helper()
	if got != want {
		t.Fatalf("got %v, want %v", got, want)
	}
}

// send makes a request without the Origin header that env.Do adds, because
// the ingest routes read it. Headers are name and value pairs.
func send(t *testing.T, env *apptest.Env, session *apptest.Session, method, path string, body []byte, headers ...string) reply {
	t.Helper()
	request, err := http.NewRequest(method, env.URL+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if session != nil {
		request.Header.Set("Cookie", session.Cookie)
		request.Header.Set(app.WorkspaceHeader, session.WorkspaceID.String())
	}
	for i := 0; i+1 < len(headers); i += 2 {
		request.Header.Set(headers[i], headers[i+1])
	}
	response, err := http.DefaultTransport.RoundTrip(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return reply{response.StatusCode, string(data), response.Header}
}

func get(t *testing.T, env *apptest.Env, session *apptest.Session, path string) reply {
	t.Helper()
	return send(t, env, session, "GET", path, nil)
}

func sendJSON(t *testing.T, env *apptest.Env, session *apptest.Session, method, path, body string) reply {
	t.Helper()
	return send(t, env, session, method, path, []byte(body), "Content-Type", "application/json")
}

type errorApp struct {
	id, key string
	view    any
}

func (a errorApp) auth() string {
	return "Sentry sentry_key=" + a.key + ", sentry_version=7"
}

// createApp makes an error app in the session's first project.
func createApp(t *testing.T, env *apptest.Env, session *apptest.Session, name string) errorApp {
	t.Helper()
	created := sendJSON(t, env, session, "POST", "/api/error-apps",
		fmt.Sprintf(`{"name":%q,"platform":"php","project_id":%q}`, name, session.ProjectID))
	if created.status != 200 {
		t.Fatalf("create app: %d %s", created.status, created.body)
	}
	view := created.json(t)
	return errorApp{id: text(view, "id"), key: text(view, "publicKey"), view: view}
}

func hexID() string {
	return strings.ReplaceAll(platform.NewID().String(), "-", "")
}

// sample is the event of the Rust tests, with the given fields replaced.
func sample(changes map[string]any) map[string]any {
	var event map[string]any
	json.Unmarshal([]byte(`{
		"event_id": "11111111111111111111111111111111",
		"level": "error",
		"platform": "php",
		"environment": "production",
		"release": "php@1",
		"sdk": {"name": "sentry.php", "version": "4.10.0"},
		"exception": {
			"values": [{
				"type": "RuntimeException",
				"value": "disk full on volume 3",
				"stacktrace": {
					"frames": [{
						"filename": "/app/src/Store.php",
						"function": "save",
						"lineno": 42,
						"in_app": true,
						"context_line": "throw new RuntimeException('disk full');",
						"pre_context": ["$ok = true;"],
						"post_context": ["}"]
					}]
				}
			}]
		},
		"tags": {"runtime": "php"},
		"contexts": {"runtime": {"name": "php", "version": "8.3"}},
		"user": {"id": "9"},
		"request": {"method": "POST", "url": "http://app/pay"}
	}`), &event)
	for key, value := range changes {
		if key == "value" {
			event["exception"].(map[string]any)["values"].([]any)[0].(map[string]any)["value"] = value
			continue
		}
		event[key] = value
	}
	return event
}

func encode(value any) []byte {
	data, _ := json.Marshal(value)
	return data
}

// store posts one event to the legacy store route and returns its stored id.
func store(t *testing.T, env *apptest.Env, target errorApp, event map[string]any) string {
	t.Helper()
	stored := send(t, env, nil, "POST", "/api/"+target.id+"/store/", encode(event),
		"Content-Type", "application/json", "X-Sentry-Auth", target.auth())
	if stored.status != 200 {
		t.Fatalf("store: %d %s", stored.status, stored.body)
	}
	return text(stored.json(t), "id")
}

// envelope wraps an event the way an SDK does, with two items Owlee ignores.
func envelope(event []byte) []byte {
	return []byte(fmt.Sprintf("{}\n{\"type\":\"event\",\"length\":%d}\n%s\n", len(event), event) +
		"{\"type\":\"session\"}\n{\"sid\":\"s1\",\"status\":\"ok\"}\n" +
		"{\"type\":\"client_report\",\"length\":2}\n{}\n")
}

func firstIssue(t *testing.T, env *apptest.Env, session *apptest.Session, appID string) any {
	t.Helper()
	feed := get(t, env, session, "/api/error-issues?app_id="+appID)
	if feed.status != 200 {
		t.Fatalf("feed: %d %s", feed.status, feed.body)
	}
	return at(feed.json(t), "issues", 0)
}

// walk follows `nextCursor` from the first page to the last and returns the ids.
func walk(t *testing.T, env *apptest.Env, session *apptest.Session, uri, list string) []string {
	t.Helper()
	var ids []string
	cursor := ""
	for {
		page := get(t, env, session, uri+"&cursor="+cursor)
		if page.status != 200 {
			t.Fatalf("%s: %d %s", uri, page.status, page.body)
		}
		value := page.json(t)
		items, _ := at(value, list).([]any)
		for _, item := range items {
			ids = append(ids, text(item, "id"))
		}
		next, more := at(value, "nextCursor").(string)
		if !more {
			return ids
		}
		if len(items) == 0 {
			t.Fatalf("%s: an empty page names a next page", uri)
		}
		cursor = next
	}
}

func count(t *testing.T, env *apptest.Env, query string, args ...any) int64 {
	t.Helper()
	var total int64
	if err := env.App.DB.QueryRowContext(context.Background(), query, args...).Scan(&total); err != nil {
		t.Fatal(err)
	}
	return total
}

func exec(t *testing.T, env *apptest.Env, query string, args ...any) {
	t.Helper()
	if _, err := env.App.DB.ExecContext(context.Background(), query, args...); err != nil {
		t.Fatal(err)
	}
}

// token stores an API token of the session's user and returns its secret.
// resources is the JSON resource limit, or "" for none.
func token(t *testing.T, env *apptest.Env, session *apptest.Session, scopes, resources string) string {
	t.Helper()
	secret := app.TokenPrefix + platform.GenerateToken()
	var limit any
	if resources != "" {
		limit = resources
	}
	exec(t, env, "INSERT INTO api_tokens (id, workspace_id, user_id, name, token_prefix, token_hash, scopes_json, resources_json, created_at) "+
		"VALUES ($1, $2, $3, 'Test', $4, $5, $6, $7, $8)",
		platform.NewID().String(), session.WorkspaceID.String(), session.UserID.String(), secret[:12],
		platform.HashToken(secret), scopes, limit, platform.Now().Millis())
	return secret
}

// project adds a second project to the session's workspace.
func project(t *testing.T, env *apptest.Env, session *apptest.Session, name string) platform.ID {
	t.Helper()
	id := platform.NewID()
	now := platform.Now().Millis()
	exec(t, env, "INSERT INTO projects (id, workspace_id, name, color, created_at, updated_at) VALUES ($1, $2, $3, '#4f46e5', $4, $4)",
		id.String(), session.WorkspaceID.String(), name, now)
	return id
}

// postEvent sends an envelope with the key in the header and in the query.
func postEvent(t *testing.T, env *apptest.Env, target errorApp, body []byte, headers ...string) reply {
	t.Helper()
	headers = append([]string{"Content-Type", "application/x-sentry-envelope", "X-Sentry-Auth", target.auth()}, headers...)
	return send(t, env, nil, "POST", "/api/"+target.id+"/envelope/?sentry_key="+target.key, body, headers...)
}

// failure is a small JavaScript event, as the ingest guard tests of the Rust server send.
func failure(id, message string) map[string]any {
	return map[string]any{
		"event_id": id,
		"level":    "error",
		"platform": "javascript",
		"exception": map[string]any{"values": []any{map[string]any{
			"type":       "Error",
			"value":      message,
			"stacktrace": map[string]any{"frames": []any{map[string]any{"filename": "app.js", "function": "main", "in_app": true}}},
		}}},
	}
}

func intake(t *testing.T, env *apptest.Env, session *apptest.Session, appID string) any {
	t.Helper()
	return at(get(t, env, session, "/api/error-apps/"+appID).json(t), "intake")
}

func storedEvents(t *testing.T, env *apptest.Env, appID string) int64 {
	t.Helper()
	return count(t, env, "SELECT CAST(COUNT(*) AS BIGINT) FROM events WHERE app_id = $1", appID)
}

func usedToday(t *testing.T, env *apptest.Env, appID string) int64 {
	t.Helper()
	return count(t, env, "SELECT CAST(COALESCE(SUM(count), 0) AS BIGINT) FROM ingest_usage WHERE kind = 'error' AND subject_id = $1", appID)
}

func problem(t *testing.T, r reply, status int, code string) {
	t.Helper()
	if r.status != status || text(r.json(t), "code") != code {
		t.Fatalf("got %d %s, want %d %s", r.status, r.body, status, code)
	}
}

// refusal checks the Sentry error shape: `{"detail"}` and `X-Sentry-Error`.
func refusal(t *testing.T, r reply, status int, detail string) {
	t.Helper()
	want := fmt.Sprintf(`{"detail":%q}`, detail)
	if r.status != status || r.body != want || r.header.Get("X-Sentry-Error") != detail {
		t.Fatalf("got %d %s (X-Sentry-Error %q), want %d %s", r.status, r.body, r.header.Get("X-Sentry-Error"), status, want)
	}
	equal(t, r.header.Get("Content-Type"), "application/json")
	equal(t, r.header.Get("Access-Control-Allow-Origin"), "*")
}

// derivedID is the UUIDv5 of the OID namespace as 32 hex characters.
func derivedID(name string) string {
	id := uuid.NewSHA1(uuid.NameSpaceOID, []byte(name))
	return hex.EncodeToString(id[:])
}

// shortPrefix is the prefix of the app's short issue ids: the slug's letters
// and digits in upper case. A reused database adds a number to the slug.
func shortPrefix(target errorApp) string {
	return strings.ToUpper(strings.ReplaceAll(text(target.view, "slug"), "-", ""))
}
