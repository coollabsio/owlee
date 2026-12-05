package errortrack_test

import (
	"context"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/internal/apptest"
	"github.com/coollabsio/owlee/internal/errortrack"
)

// The keyed hashes stored for these two identities under the development
// app key. A change here would orphan the rows of a live database.
const (
	adaKey = "957c08a814973a92f58c6fde7b473f56"
	ipKey  = "3175967edba216098b979bd5862a67fb"
)

func declined(id string, user map[string]any) map[string]any {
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

func storedRow(t *testing.T, env *apptest.Env, id string) (userKey, payload string) {
	t.Helper()
	if err := env.App.DB.QueryRowContext(context.Background(), "SELECT user_key, payload FROM events WHERE id = $1", id).Scan(&userKey, &payload); err != nil {
		t.Fatal(err)
	}
	return userKey, payload
}

func TestErrorEventsAreScrubbedHashedExportedAndErased(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		admin := env.EditorSession(t)
		member := env.MemberSession(t, admin.WorkspaceID)
		target := createApp(t, env, &admin, "Shop")
		ada, anonymous := hexID(), hexID()
		store(t, env, target, declined(ada, map[string]any{"email": "ada@example.com", "ip_address": "203.0.113.9"}))
		store(t, env, target, declined(anonymous, map[string]any{"ip_address": "203.0.113.9"}))

		userKey, payload := storedRow(t, env, ada)
		equal(t, userKey, adaKey)
		equal(t, payload, `{"event_id":"`+ada+`","exception":{"values":[{"type":"Error","value":"card declined"}]},"level":"error","platform":"javascript",`+
			`"request":{"data":{"amount":5,"password":"[Filtered]"},"headers":[["Authorization","[Filtered]"],["Accept","text/html"]],"url":"https://shop.example/pay"},`+
			`"user":{"email":"ada@example.com"}}`)
		userKey, _ = storedRow(t, env, anonymous)
		equal(t, userKey, ipKey)

		export := "/api/privacy/errors?user=ada%40example.com"
		problem(t, get(t, env, nil, export), 401, "unauthorized")
		problem(t, get(t, env, &member, export), 403, "forbidden")
		problem(t, send(t, env, &member, "DELETE", export, nil), 403, "forbidden")
		blank := get(t, env, &admin, "/api/privacy/errors?user=%20")
		equal(t, blank.status, 422)
		same(t, at(blank.json(t), "fields"), `{"user":"Enter a user id, email, username, or IP address."}`)
		equal(t, get(t, env, &admin, "/api/privacy/errors").status, 422)

		found := get(t, env, &admin, export)
		equal(t, found.status, 200)
		equal(t, found.body, `{"events":[{"appId":"`+target.id+`","appName":"Shop","id":"`+ada+`","payload":`+payload+
			`,"timestamp":"`+text(found.json(t), "events", 0, "timestamp")+`","title":"Error: card declined"}],"replays":[],"user":"ada@example.com"}`)

		erased := send(t, env, &admin, "DELETE", export, nil)
		equal(t, erased.status, 200)
		equal(t, erased.body, `{"deleted":1}`)
		same(t, at(get(t, env, &admin, export).json(t), "events"), `[]`)
		equal(t, text(get(t, env, &admin, "/api/privacy/errors?user=203.0.113.9").json(t), "events", 0, "id"), anonymous)

		// The user key is the id, but the email still finds the event, in any case.
		carol := hexID()
		store(t, env, target, declined(carol, map[string]any{"id": "7", "email": "carol@example.com"}))
		byEmail := "/api/privacy/errors?user=Carol%40Example.com"
		equal(t, text(get(t, env, &admin, byEmail).json(t), "events", 0, "id"), carol)
		equal(t, send(t, env, &admin, "DELETE", byEmail, nil).body, `{"deleted":1}`)
		same(t, at(get(t, env, &admin, "/api/privacy/errors?user=7").json(t), "events"), `[]`)

		// A row from before the privacy migration: plain key cleared, raw payload.
		exec(t, env, "UPDATE events SET user_key = NULL, payload = $1 WHERE id = $2",
			string(encode(declined(anonymous, map[string]any{"ip_address": "203.0.113.9"}))), anonymous)
		exec(t, env, "DELETE FROM event_users WHERE event_id = $1", anonymous)
		if err := errortrack.Boot(context.Background(), env.App); err != nil {
			t.Fatal(err)
		}
		userKey, payload = storedRow(t, env, anonymous)
		equal(t, userKey, ipKey)
		equal(t, payload, `{"event_id":"`+anonymous+`","exception":{"values":[{"type":"Error","value":"card declined"}]},"level":"error","platform":"javascript",`+
			`"request":{"data":{"amount":5,"password":"[Filtered]"},"headers":[["Authorization","[Filtered]"],["Accept","text/html"]],"url":"https://shop.example/pay"},`+
			`"user":{}}`)
		equal(t, text(get(t, env, &admin, "/api/privacy/errors?user=203.0.113.9").json(t), "events", 0, "id"), anonymous)
		// Only this app's events: on Postgres, other packages' tests share the database.
		equal(t, count(t, env, "SELECT CAST(COUNT(*) AS BIGINT) FROM events WHERE user_key IS NULL AND app_id = $1", target.id), 0)
	})
}

func TestPrivacyRequestsStayInsideTheWorkspace(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		first, second := env.EditorSession(t), env.EditorSession(t)
		firstApp := createApp(t, env, &first, "Shop")
		secondApp := createApp(t, env, &second, "Blog")
		inFirst, inSecond := hexID(), hexID()
		ada := map[string]any{"email": "ada@example.com"}
		store(t, env, firstApp, declined(inFirst, ada))
		store(t, env, secondApp, declined(inSecond, ada))

		export := "/api/privacy/errors?user=ada%40example.com"
		events := at(get(t, env, &second, export).json(t), "events").([]any)
		equal(t, len(events), 1)
		equal(t, text(events[0], "id"), inSecond)
		equal(t, text(events[0], "appName"), "Blog")

		equal(t, send(t, env, &second, "DELETE", export, nil).body, `{"deleted":1}`)
		userKey, _ := storedRow(t, env, inFirst)
		equal(t, userKey, adaKey)
		kept := at(get(t, env, &first, export).json(t), "events").([]any)
		equal(t, len(kept), 1)
		equal(t, text(kept[0], "id"), inFirst)
	})
}

// Privacy requests cover the whole workspace, so a resource limit cannot hold them.
func TestATokenWithoutAResourceLimitServesPrivacyRequests(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		target := createApp(t, env, &session, "Shop")
		event := strings.Repeat("f", 32)
		store(t, env, target, declined(event, map[string]any{"email": "ada@example.com"}))
		export := "/api/privacy/errors?user=ada%40example.com"
		bearer := func(method, secret string) reply {
			return send(t, env, nil, method, export, nil, "Authorization", "Bearer "+secret)
		}

		limited := token(t, env, &session, `["privacy:read","privacy:delete"]`, `{"projects":["`+session.ProjectID.String()+`"],"error_apps":[]}`)
		problem(t, bearer("GET", limited), 403, "resource_not_allowed")
		problem(t, bearer("DELETE", limited), 403, "resource_not_allowed")
		problem(t, bearer("GET", token(t, env, &session, `["errors:read"]`, "")), 403, "missing_scope")

		unlimited := token(t, env, &session, `["privacy:read","privacy:delete"]`, "")
		exported := bearer("GET", unlimited)
		equal(t, exported.status, 200)
		equal(t, text(exported.json(t), "events", 0, "id"), event)
		deleted := bearer("DELETE", unlimited)
		equal(t, deleted.status, 200)
		equal(t, deleted.body, `{"deleted":1}`)
	})
}
