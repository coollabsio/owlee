package apitokens

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coollabsio/owlee/conformance/harness"
)

const eventOne = "11111111111111111111111111111111"

func createToken(t *testing.T, c *harness.Client, scopes ...string) *harness.Response {
	t.Helper()
	return c.Post("/api/api-tokens", map[string]any{"name": "CI", "scopes": scopes, "expires_in_days": nil}).Expect(201)
}

func createLimited(c *harness.Client, scopes []string, resources any) *harness.Response {
	return c.Post("/api/api-tokens", map[string]any{
		"name": "Limited", "scopes": scopes, "expires_in_days": nil, "resources": resources,
	})
}

// seedIssue creates an error app in project and ingests one event, so the app
// has one issue. It returns the app and the issue as listed in the feed.
func seedIssue(t *testing.T, editor *harness.Client, project, name, eventID string) (app *harness.Response, issue map[string]any) {
	t.Helper()
	app = editor.Post("/api/error-apps", map[string]any{"name": name, "platform": "php", "project_id": project}).Expect(200)
	id, key := app.Str("id"), app.Str("publicKey")
	editor.S.Anon().Send(harness.Req{
		Method: "POST",
		Path:   "/api/" + id + "/store/",
		Body: map[string]any{
			"event_id":    eventID,
			"level":       "error",
			"platform":    "php",
			"environment": "production",
			"exception":   map[string]any{"values": []any{map[string]any{"type": "RuntimeException", "value": "disk full"}}},
		},
		Header: map[string]string{"x-sentry-auth": "Sentry sentry_key=" + key + ", sentry_version=7"},
	}).Expect(200)
	deadline := time.Now().Add(10 * time.Second)
	for {
		feed := editor.Get("/api/error-issues?app_id=" + id).Expect(200)
		if feed.Len("issues") > 0 {
			return app, feed.At("issues.0").(map[string]any)
		}
		if time.Now().After(deadline) {
			t.Fatalf("no issue for app %s\n%s", id, feed.Text())
		}
		// hook: wait ingest may land after the store response
		time.Sleep(25 * time.Millisecond)
	}
}

// withBearer keeps c's cookie and workspace and adds a bearer token.
func withBearer(c *harness.Client, token string) *harness.Client {
	cp := *c
	cp.Bearer = token
	return &cp
}

func ids(t *testing.T, r *harness.Response, path string) []string {
	t.Helper()
	out := []string{}
	prefix := ""
	if path != "" {
		prefix = path + "."
	}
	for i := 0; i < r.Len(path); i++ {
		out = append(out, r.Str(prefix+strconv.Itoa(i)+".id"))
	}
	return out
}

func eqStrings(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if len(got) != len(want) || strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("%s = %q, want %q", what, got, want)
	}
}

func rpc(c *harness.Client, message any) *harness.Response {
	return c.Post("/api/mcp", message)
}

// tool runs an operation with read_operation or write_operation.
func tool(t *testing.T, c *harness.Client, name, operation string, arguments any) *harness.Response {
	t.Helper()
	reply := rpc(c, map[string]any{
		"jsonrpc": "2.0", "id": 7, "method": "tools/call",
		"params": map[string]any{"name": name, "arguments": map[string]any{"operation": operation, "arguments": arguments}},
	}).Expect(200).Eq("id", 7)
	return reply
}

func auditCount(t *testing.T, s *harness.Server, query string, args ...any) int {
	t.Helper()
	var n int
	if err := s.DB().QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func itoa(i int) string { return strconv.Itoa(i) }

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func decodeJSON(t *testing.T, text string) any {
	t.Helper()
	var v any
	dec := json.NewDecoder(bytes.NewReader([]byte(text)))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, text)
	}
	return v
}
