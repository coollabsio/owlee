package privacy

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/coollabsio/owlee/conformance/harness"
)

const (
	browser = "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_5) AppleWebKit/537.36 Chrome/128.0.0.0 Safari/537.36"
	// The user keys of ada@example.com and 203.0.113.9 under the development app key.
	adaKey = "957c08a814973a92f58c6fde7b473f56"
	ipKey  = "3175967edba216098b979bd5862a67fb"
)

func failure(id string, user map[string]any) map[string]any {
	return map[string]any{
		"event_id":  id,
		"level":     "error",
		"platform":  "javascript",
		"exception": map[string]any{"values": []any{map[string]any{"type": "Error", "value": "card declined"}}},
		"user":      user,
		"request": map[string]any{
			"url":     "https://shop.example/pay",
			"headers": []any{[]any{"Authorization", "Bearer live"}, []any{"Accept", "text/html"}},
			"cookies": map[string]any{"sid": "abc"},
			"data":    map[string]any{"password": "hunter2", "amount": 5},
		},
	}
}

func createApp(c *harness.Client, name string) (id, key string) {
	r := c.Post("/api/error-apps", map[string]any{"name": name, "platform": "javascript", "project_id": c.Project}).Expect(200)
	return r.Str("id"), r.Str("publicKey")
}

func storeEvent(s *harness.Server, app, key string, event any) {
	data, err := json.Marshal(event)
	if err != nil {
		panic(err)
	}
	s.Anon().Send(harness.Req{
		Method: "POST",
		Path:   "/api/" + app + "/store/",
		Body:   string(data),
		Header: map[string]string{
			"Content-Type":  "application/json",
			"X-Sentry-Auth": "Sentry sentry_key=" + key + ", sentry_version=7",
		},
	}).Expect(200)
}

// hook: sql the stored user key and scrubbed payload are not served as they are kept
func stored(t *testing.T, s *harness.Server, id string) (string, map[string]any) {
	t.Helper()
	var userKey, payload string
	if err := s.DB().QueryRow("SELECT user_key, payload FROM events WHERE id = $1", id).Scan(&userKey, &payload); err != nil {
		t.Fatalf("event %s: %v", id, err)
	}
	var v map[string]any
	if err := json.Unmarshal([]byte(payload), &v); err != nil {
		t.Fatal(err)
	}
	return userKey, v
}

func wantJSON(t *testing.T, what string, got, want any) {
	t.Helper()
	if !harness.JSONEqual(got, want) {
		t.Fatalf("%s = %s, want %s", what, harness.Show(got), harness.Show(want))
	}
}

func TestErrorEventsAreScrubbedHashedExportedAndErased(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	admin := s.Editor()
	member := s.Member(admin)
	app, key := createApp(admin, "Shop")

	ada := strings.Repeat("a", 32)
	anonymous := strings.Repeat("b", 32)
	storeEvent(s, app, key, failure(ada, map[string]any{"email": "ada@example.com", "ip_address": "203.0.113.9"}))
	storeEvent(s, app, key, failure(anonymous, map[string]any{"ip_address": "203.0.113.9"}))

	userKey, payload := stored(t, s, ada)
	wantJSON(t, "user_key", userKey, adaKey)
	wantJSON(t, "payload.user", payload["user"], map[string]any{"email": "ada@example.com"})
	wantJSON(t, "payload.request", payload["request"], map[string]any{
		"url":     "https://shop.example/pay",
		"headers": []any{[]any{"Authorization", "[Filtered]"}, []any{"Accept", "text/html"}},
		"data":    map[string]any{"password": "[Filtered]", "amount": 5},
	})
	if k, _ := stored(t, s, anonymous); k != ipKey {
		t.Fatalf("anonymous user_key = %s, want %s", k, ipKey)
	}

	export := "/api/privacy/errors?user=ada%40example.com"
	s.Anon().Get(export).Expect(401)
	member.Get(export).Expect(403)
	member.Delete(export).Expect(403)
	admin.Get("/api/privacy/errors?user=%20").Expect(422)

	admin.Get(export).Expect(200).
		Eq("user", "ada@example.com").
		Eq("events.0.id", ada).
		Eq("events.0.appId", app).
		Eq("events.0.appName", "Shop").
		Eq("events.0.title", "Error: card declined").
		Eq("events.0.payload.user.email", "ada@example.com")
	if n := admin.Get(export).Len("events"); n != 1 {
		t.Fatalf("exported %d events", n)
	}

	admin.Delete(export).Expect(200).Eq("", map[string]any{"deleted": 1})
	admin.Get(export).Expect(200).Eq("events", []any{})
	admin.Get("/api/privacy/errors?user=203.0.113.9").Expect(200).Eq("events.0.id", anonymous)

	// The user key is the id, but the email still finds the event, in any case.
	carol := strings.Repeat("c", 32)
	storeEvent(s, app, key, failure(carol, map[string]any{"id": "7", "email": "carol@example.com"}))
	byEmail := "/api/privacy/errors?user=Carol%40Example.com"
	admin.Get(byEmail).Expect(200).Eq("events.0.id", carol)
	admin.Delete(byEmail).Expect(200).Eq("", map[string]any{"deleted": 1})
	admin.Get("/api/privacy/errors?user=7").Expect(200).Eq("events", []any{})

	// hook: sql recreate a row from before the privacy migration: plain key cleared, raw payload
	raw, _ := json.Marshal(failure(anonymous, map[string]any{"ip_address": "203.0.113.9"}))
	s.Exec("UPDATE events SET user_key = NULL, payload = $1 WHERE id = $2", string(raw), anonymous)
	s.Exec("DELETE FROM event_users WHERE event_id = $1", anonymous)
	s.Stop()
	s.Restart()
	userKey, payload = stored(t, s, anonymous)
	wantJSON(t, "migrated user_key", userKey, ipKey)
	wantJSON(t, "migrated payload.user", payload["user"], map[string]any{})
	wantJSON(t, "migrated password", harness.At(payload, "request.data.password"), "[Filtered]")
	if harness.Exists(payload, "request.cookies") {
		t.Fatalf("migrated payload kept cookies: %s", harness.Show(payload["request"]))
	}
	admin.Get("/api/privacy/errors?user=203.0.113.9").Expect(200).Eq("events.0.id", anonymous)
}

// sessionID is owlee_insights::session_id: the first 16 bytes of
// sha256(salt, "<year>-<month>", site id, client ip, user agent), as hex.
func sessionID(salt, siteID, ip, ua string, ts int64) string {
	t := time.Unix(ts, 0).UTC()
	h := sha256.New()
	fmt.Fprintf(h, "%s%d-%d%s%s%s", salt, t.Year(), int(t.Month()), siteID, ip, ua)
	return hex.EncodeToString(h.Sum(nil)[:16])
}

func TestAnalyticsSaltRotatesMonthlyAndDropsOlderSalts(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	admin := s.Editor()
	// hook: sql a legacy secret and an old month's salt, as an older install left them before boot
	s.Stop()
	for k, v := range map[string]string{"secret": "legacy", "salt:2000-01": "old"} {
		s.Exec("INSERT INTO insight_settings (key, value) VALUES ($1, $2)", k, v)
	}
	s.Restart()
	host := "docs.example"
	site := admin.Post("/api/sites", map[string]any{"name": "Docs", "domain": host, "project_id": admin.Project}).Expect(201)
	s.Anon().Send(harness.Req{
		Method: "POST",
		Path:   "/api/receive",
		Body:   fmt.Sprintf(`{"site":%q,"type":"pageview","url":"https://%s/"}`, site.Str("public_id"), host),
		Header: map[string]string{"Content-Type": "application/json", "Origin": "https://" + host, "User-Agent": browser},
	}).Expect(202)

	// hook: sql the salt and the visitor hash are never served
	rows, err := s.DB().Query("SELECT key, value FROM insight_settings ORDER BY key")
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	var salt string
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			t.Fatal(err)
		}
		keys, salt = append(keys, k), v
	}
	rows.Close()
	month := time.Now().UTC().Format("salt:2006-01")
	wantJSON(t, "insight_settings keys", keys, []string{month})

	var session string
	var ts int64
	if err := s.DB().QueryRow("SELECT session_id, timestamp FROM insight_events").Scan(&session, &ts); err != nil {
		t.Fatal(err)
	}
	// The harness client connects from 127.0.0.1 with no proxy hops.
	if want := sessionID(salt, site.Str("id"), "127.0.0.1", browser, ts); session != want {
		t.Fatalf("session_id = %s, want %s", session, want)
	}
}

// A request in one workspace finds and erases only that workspace's events,
// even when the same person appears in another.
func TestPrivacyRequestsStayInsideTheWorkspace(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	first := s.Editor()
	second := s.Editor()
	firstApp, firstKey := createApp(first, "Shop")
	secondApp, secondKey := createApp(second, "Blog")
	inFirst := strings.Repeat("d", 32)
	inSecond := strings.Repeat("e", 32)
	ada := map[string]any{"email": "ada@example.com"}
	storeEvent(s, firstApp, firstKey, failure(inFirst, ada))
	storeEvent(s, secondApp, secondKey, failure(inSecond, ada))

	export := "/api/privacy/errors?user=ada%40example.com"
	r := second.Get(export).Expect(200).Eq("events.0.id", inSecond).Eq("events.0.appName", "Blog")
	if n := r.Len("events"); n != 1 {
		t.Fatalf("second workspace exported %d events", n)
	}
	second.Delete(export).Expect(200).Eq("", map[string]any{"deleted": 1})
	if k, _ := stored(t, s, inFirst); k != adaKey {
		t.Fatalf("first workspace's event user_key = %s", k)
	}
	r = first.Get(export).Expect(200).Eq("events.0.id", inFirst)
	if n := r.Len("events"); n != 1 {
		t.Fatalf("first workspace exported %d events", n)
	}
}

func TestATokenWithoutAResourceLimitServesPrivacyRequests(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	app, key := createApp(editor, "Shop")
	event := strings.Repeat("f", 32)
	storeEvent(s, app, key, failure(event, map[string]any{"email": "ada@example.com"}))
	token := func(resources any) *harness.Response {
		return editor.Post("/api/api-tokens", map[string]any{
			"name": "DSR", "scopes": []string{"privacy:read", "privacy:delete"}, "expires_in_days": nil, "resources": resources,
		})
	}
	// Privacy requests cover the whole workspace, so a resource limit cannot hold them.
	token(map[string]any{"projects": []string{editor.Project}, "error_apps": []string{}}).Expect(422)
	created := token(nil).Expect(201)
	unlimited := s.Anon().WithBearer(created.Str("token"))

	export := "/api/privacy/errors?user=ada%40example.com"
	unlimited.Get(export).Expect(200).Eq("events.0.id", event)

	// hook: sql the API refuses to create a limited privacy token, so the limit is set on a stored one
	s.Exec("UPDATE api_tokens SET resources_json = $1 WHERE id = $2",
		`{"projects":["`+editor.Project+`"],"error_apps":[]}`, created.Str("id"))
	unlimited.Get(export).Problem(403, "resource_not_allowed")
	unlimited.Delete(export).Problem(403, "resource_not_allowed")
	s.Exec("UPDATE api_tokens SET resources_json = NULL WHERE id = $1", created.Str("id"))

	unlimited.Delete(export).Expect(200).Eq("", map[string]any{"deleted": 1})
}
