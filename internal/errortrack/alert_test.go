package errortrack_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coollabsio/owlee/internal/apptest"
)

// webhook is a receiver for notification deliveries.
func webhook(t *testing.T) (url string, received chan string) {
	received = make(chan string, 64)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		received <- string(body)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(server.Close)
	return server.URL + "/hook", received
}

func nextAlert(t *testing.T, received chan string) string {
	t.Helper()
	select {
	case body := <-received:
		return body
	case <-time.After(5 * time.Second):
		t.Fatal("the webhook was not called")
		return ""
	}
}

func noAlert(t *testing.T, received chan string) {
	t.Helper()
	select {
	case body := <-received:
		t.Fatalf("an alert was not expected: %s", body)
	case <-time.After(300 * time.Millisecond):
	}
}

func addChannel(t *testing.T, env *apptest.Env, session *apptest.Session, url string) {
	t.Helper()
	created := sendJSON(t, env, session, "POST", "/api/notifications",
		fmt.Sprintf(`{"name":"Hooks","provider":"webhook","monitor_ids":[],"config":{"url":%q,"secret":""}}`, url))
	if created.status != 201 {
		t.Fatalf("channel: %d %s", created.status, created.body)
	}
}

func sendError(t *testing.T, env *apptest.Env, target errorApp, kind string) {
	t.Helper()
	event := sample(map[string]any{
		"event_id": hexID(),
		"user":     map[string]any{"id": "9", "email": "ada@example.com"},
		"request":  map[string]any{"method": "POST", "url": "http://app/pay?card=4242"},
	})
	event["exception"].(map[string]any)["values"].([]any)[0].(map[string]any)["type"] = kind
	store(t, env, target, event)
}

func TestNewAndRegressedIssuesAlertOnceEach(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		url, received := webhook(t)
		addChannel(t, env, &session, url)
		target := createApp(t, env, &session, "Checkout")

		sendError(t, env, target, "RuntimeException")
		body := nextAlert(t, received)
		var alert map[string]any
		json.Unmarshal([]byte(body), &alert)
		issueID := text(alert, "issue", "id")
		// The webhook signs these bytes, so the field order is part of the contract.
		equal(t, body, `{"event":"issue.new","sent_at":"`+text(alert, "sent_at")+`","issue":{"id":"`+issueID+
			`","short_id":"`+shortPrefix(target)+`-1","title":"RuntimeException: disk full on volume 3","culprit":"save","project":"Default",`+
			`"url":"http://127.0.0.1/errors/`+issueID+`?workspace=`+session.WorkspaceID.String()+`"}}`)
		equal(t, issueID, text(firstIssue(t, env, &session, target.id), "id"))

		sendError(t, env, target, "RuntimeException")
		noAlert(t, received)
		equal(t, sendJSON(t, env, &session, "PATCH", "/api/error-issues/"+issueID, `{"status":"resolved"}`).status, 200)
		sendError(t, env, target, "RuntimeException")
		json.Unmarshal([]byte(nextAlert(t, received)), &alert)
		equal(t, text(alert, "event"), "issue.regressed")
		equal(t, text(alert, "issue", "id"), issueID)
		sendError(t, env, target, "RuntimeException")
		noAlert(t, received)
	})
}

func TestIssueAlertsAreCappedPerProject(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		url, received := webhook(t)
		addChannel(t, env, &session, url)
		target := createApp(t, env, &session, "Checkout")
		for n := range 12 {
			sendError(t, env, target, fmt.Sprintf("Error%d", n+1))
		}
		var shortIDs []string
		for range 10 {
			var alert map[string]any
			json.Unmarshal([]byte(nextAlert(t, received)), &alert)
			shortIDs = append(shortIDs, text(alert, "issue", "short_id"))
		}
		var expected []string
		for n := range 10 {
			expected = append(expected, fmt.Sprintf("%s-%d", shortPrefix(target), n+1))
		}
		slices.Sort(expected)
		slices.Sort(shortIDs)
		equal(t, strings.Join(shortIDs, ","), strings.Join(expected, ","))
		// The cap is checked inside the ingest request, so the last two never started.
		noAlert(t, received)

		// Another project has its own allowance.
		other := env.EditorSession(t)
		otherURL, otherReceived := webhook(t)
		addChannel(t, env, &other, otherURL)
		sendError(t, env, createApp(t, env, &other, "Elsewhere"), "RuntimeException")
		nextAlert(t, otherReceived)
	})
}
