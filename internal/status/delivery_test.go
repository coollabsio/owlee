package status_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coollabsio/owlee/internal/apptest"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/status"
)

type hit struct {
	Body      string
	Signature string
}

// receiver answers each POST with the next status, then 204, and keeps what it got.
func receiver(t *testing.T, statuses ...int) (string, chan hit) {
	t.Helper()
	var mu sync.Mutex
	hits := make(chan hit, 16)
	listener := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		hits <- hit{Body: string(body), Signature: r.Header.Get("X-Owlee-Signature")}
		mu.Lock()
		next := http.StatusNoContent
		if len(statuses) > 0 {
			next, statuses = statuses[0], statuses[1:]
		}
		mu.Unlock()
		w.WriteHeader(next)
	}))
	t.Cleanup(listener.Close)
	return listener.URL + "/hook", hits
}

func received(t *testing.T, hits chan hit) hit {
	t.Helper()
	select {
	case got := <-hits:
		return got
	case <-time.After(5 * time.Second):
		t.Fatal("the webhook was not called")
		return hit{}
	}
}

func silent(t *testing.T, hits chan hit, why string) {
	t.Helper()
	select {
	case got := <-hits:
		t.Fatalf("%s, but the webhook got %s", why, got.Body)
	case <-time.After(150 * time.Millisecond):
	}
}

func mustJSON(t *testing.T, text string, target any) {
	t.Helper()
	if err := json.Unmarshal([]byte(text), target); err != nil {
		t.Fatalf("%v in %s", err, text)
	}
}

func post(t *testing.T, env *apptest.Env, session *apptest.Session, method, path, body string, want int) map[string]any {
	t.Helper()
	status, text, _ := env.Do(t, session, method, path, body)
	if status != want {
		t.Fatalf("%s %s: status %d, want %d: %s", method, path, status, want, text)
	}
	var out map[string]any
	if text != "" && strings.HasPrefix(text, "{") {
		mustJSON(t, text, &out)
	}
	return out
}

func addChannel(t *testing.T, env *apptest.Env, session *apptest.Session, url, secret string) string {
	t.Helper()
	channel := post(t, env, session, "POST", "/api/notifications",
		`{"name":"Hooks","provider":"webhook","monitor_ids":[],"config":{"url":"`+url+`","secret":"`+secret+`"}}`, 201)
	if channel["error_issues"] != true || channel["enabled"] != true {
		t.Fatalf("channel = %v", channel)
	}
	return channel["id"].(string)
}

type delivery struct {
	Event         string  `json:"event"`
	Status        string  `json:"status"`
	Error         *string `json:"error"`
	Attempts      int64   `json:"attempts"`
	NextAttemptAt *string `json:"next_attempt_at"`
}

// deliveries are the channel's deliveries, newest first, once none is mid-attempt.
func deliveries(t *testing.T, env *apptest.Env, session *apptest.Session, count int) []delivery {
	t.Helper()
	for range 250 {
		status, text, _ := env.Do(t, session, "GET", "/api/notifications", "")
		if status != 200 {
			t.Fatalf("GET /api/notifications: %d %s", status, text)
		}
		var channels []struct {
			Deliveries []delivery `json:"deliveries"`
		}
		mustJSON(t, text, &channels)
		list := channels[0].Deliveries
		inFlight := false
		for _, item := range list {
			inFlight = inFlight || item.Status == "pending" && item.Error == nil
		}
		if len(list) >= count && !inFlight {
			return list
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("deliveries did not settle")
	return nil
}

func openIncident(t *testing.T, env *apptest.Env, session *apptest.Session) string {
	t.Helper()
	incident := post(t, env, session, "POST", "/api/incidents",
		`{"project_id":"`+session.ProjectID.String()+`","title":"API errors","status":"investigating","impact":"minor","message":"We are looking."}`, 201)
	return incident["id"].(string)
}

// retry runs the scheduler's delivery retry at a chosen time. A shared
// Postgres holds other tests' deliveries, so only SQLite has an exact count.
func retry(t *testing.T, env *apptest.Env, at int64, want int) {
	t.Helper()
	sent, err := status.RetryDue(context.Background(), env.App, platform.FromMillis(at))
	if err != nil {
		t.Fatal(err)
	}
	if env.App.DB.Backend() == platform.SQLite && sent != want {
		t.Fatalf("retry sent %d deliveries, want %d", sent, want)
	}
}

func text(value *string) string {
	if value == nil {
		return "<null>"
	}
	return *value
}

func TestAFailingEndpointIsRetriedWithBackoffUntilItAnswers(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		url, hits := receiver(t, 500, 503)
		addChannel(t, env, &session, url, "")
		start := platform.Now().Millis()
		openIncident(t, env, &session)

		first := received(t, hits)
		var payload map[string]any
		mustJSON(t, first.Body, &payload)
		if payload["event"] != "incident.updated" || payload["message"] != "We are looking." || first.Signature != "" {
			t.Fatalf("first attempt = %+v", first)
		}
		list := deliveries(t, env, &session, 1)
		if list[0].Status != "pending" || list[0].Attempts != 1 || text(list[0].Error) != "webhook returned HTTP 500 Internal Server Error" || list[0].NextAttemptAt == nil {
			t.Fatalf("after the first attempt: %+v", list[0])
		}

		retry(t, env, start+30_000, 0)
		silent(t, hits, "the first wait is one minute")
		retry(t, env, start+61_000, 1)
		if second := received(t, hits); second.Body != first.Body {
			t.Fatalf("the retry sent another body: %s", second.Body)
		}
		list = deliveries(t, env, &session, 1)
		if list[0].Status != "pending" || list[0].Attempts != 2 || text(list[0].Error) != "webhook returned HTTP 503 Service Unavailable" {
			t.Fatalf("after the second attempt: %+v", list[0])
		}

		retry(t, env, start+61_000+240_000, 0)
		silent(t, hits, "the second wait is five minutes")
		retry(t, env, start+61_000+300_000+1_000, 1)
		received(t, hits)
		list = deliveries(t, env, &session, 1)
		if len(list) != 1 || list[0].Status != "sent" || list[0].Attempts != 3 || list[0].NextAttemptAt != nil || list[0].Error != nil {
			t.Fatalf("after the third attempt: %+v", list)
		}

		retry(t, env, start+86_400_000, 0)
		silent(t, hits, "a sent delivery is final")
	})
}

func TestARejectedDeliveryIsNotRetried(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		url, hits := receiver(t, 400)
		addChannel(t, env, &session, url, "")
		openIncident(t, env, &session)
		received(t, hits)
		list := deliveries(t, env, &session, 1)
		if list[0].Status != "failed" || list[0].Attempts != 1 || list[0].NextAttemptAt != nil || text(list[0].Error) != "webhook returned HTTP 400 Bad Request" {
			t.Fatalf("delivery = %+v", list[0])
		}
		retry(t, env, platform.Now().Millis()+86_400_000, 0)
		silent(t, hits, "a rejected delivery is final")
	})
}

func TestADeliveryGetsFourAttemptsThenFails(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		url, hits := receiver(t, 500, 429, 408, 502)
		addChannel(t, env, &session, url, "")
		at := platform.Now().Millis()
		openIncident(t, env, &session)
		received(t, hits)
		deliveries(t, env, &session, 1)
		for attempt, wait := range status.RetryDelaysMs {
			at += wait + 1_000
			retry(t, env, at, 1)
			received(t, hits)
			list := deliveries(t, env, &session, 1)
			if attempt < 2 && (list[0].Status != "pending" || list[0].Attempts != int64(attempt)+2) {
				t.Fatalf("after attempt %d: %+v", attempt+2, list[0])
			}
		}
		list := deliveries(t, env, &session, 1)
		if list[0].Status != "failed" || list[0].Attempts != 4 || list[0].NextAttemptAt != nil || text(list[0].Error) != "webhook returned HTTP 502 Bad Gateway" {
			t.Fatalf("after the last attempt: %+v", list[0])
		}
		retry(t, env, at+86_400_000, 0)
		silent(t, hits, "the fourth attempt is the last")
	})
}

func TestADeliveryLeftByACrashIsSentAfterItsLease(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		url, hits := receiver(t)
		channelID := addChannel(t, env, &session, url, "s3cret")
		now := platform.Now().Millis()
		body := `{"event":"incident.updated","sent_at":"2026-01-02T03:04:05.006Z","message":"left mid-send"}`
		_, err := env.App.DB.ExecContext(context.Background(),
			"INSERT INTO notification_deliveries (id, notification_id, event, status, created_at, attempts, next_attempt_at, payload_json) "+
				"VALUES ($1, $2, 'incident.updated', 'pending', $3, 1, $4, $5)",
			platform.NewID().String(), channelID, now, now+status.LeaseMs, body)
		if err != nil {
			t.Fatal(err)
		}

		retry(t, env, now+status.LeaseMs-1, 0)
		silent(t, hits, "the first attempt still holds its lease")
		retry(t, env, now+status.LeaseMs, 1)
		got := received(t, hits)
		if got.Body != body || got.Signature != "sha256="+status.SignBody("s3cret", []byte(body)) {
			t.Fatalf("retry sent %+v", got)
		}
		list := deliveries(t, env, &session, 1)
		if list[0].Status != "sent" || list[0].Attempts != 2 {
			t.Fatalf("delivery = %+v", list[0])
		}
		var payload *string
		if err := env.App.DB.QueryRowContext(context.Background(),
			"SELECT payload_json FROM notification_deliveries WHERE notification_id = $1", channelID).Scan(&payload); err != nil || payload != nil {
			t.Fatalf("a final delivery keeps its payload: %v %v", payload, err)
		}
	})
}

func TestTwoRetryRunsSendADueDeliveryOnce(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		url, hits := receiver(t, 500)
		addChannel(t, env, &session, url, "")
		start := platform.Now().Millis()
		openIncident(t, env, &session)
		received(t, hits)
		deliveries(t, env, &session, 1)

		var wait sync.WaitGroup
		for range 4 {
			wait.Go(func() {
				if _, err := status.RetryDue(context.Background(), env.App, platform.FromMillis(start+61_000)); err != nil {
					t.Error(err)
				}
			})
		}
		wait.Wait()
		received(t, hits)
		silent(t, hits, "one claim wins")
		if list := deliveries(t, env, &session, 1); list[0].Status != "sent" || list[0].Attempts != 2 {
			t.Fatalf("delivery = %+v", list[0])
		}
	})
}

func TestARetryIsSkippedWhenTheChannelIsTurnedOff(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		url, hits := receiver(t, 503)
		channelID := addChannel(t, env, &session, url, "")
		start := platform.Now().Millis()
		openIncident(t, env, &session)
		received(t, hits)
		deliveries(t, env, &session, 1)
		post(t, env, &session, "PUT", "/api/notifications/"+channelID,
			`{"name":"Hooks","provider":"webhook","monitor_ids":[],"enabled":false,"config":{}}`, 200)

		retry(t, env, start+61_000, 0)
		silent(t, hits, "the channel is off")
		list := deliveries(t, env, &session, 1)
		if list[0].Status != "skipped" || text(list[0].Error) != "the channel was turned off before the retry" || list[0].NextAttemptAt != nil {
			t.Fatalf("delivery = %+v", list[0])
		}
	})
}

func TestATestNotificationIsNeverRetried(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		url, hits := receiver(t, 503)
		channelID := addChannel(t, env, &session, url, "")
		post(t, env, &session, "POST", "/api/notifications/"+channelID+"/test", "", 200)
		var payload map[string]any
		mustJSON(t, received(t, hits).Body, &payload)
		if payload["event"] != "notification.test" || payload["message"] != "This is a test notification from Owlee." || len(payload) != 3 {
			t.Fatalf("payload = %v", payload)
		}
		list := deliveries(t, env, &session, 1)
		if list[0].Status != "failed" || list[0].NextAttemptAt != nil || text(list[0].Error) != "webhook returned HTTP 503 Service Unavailable" {
			t.Fatalf("delivery = %+v", list[0])
		}
	})
}

func TestAnUnreachableEndpointIsRetriedAndItsURLStaysOutOfTheError(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		listener := httptest.NewServer(http.NotFoundHandler())
		url := listener.URL + "/services/T0/SECRETPATH"
		listener.Close()
		addChannel(t, env, &session, url, "")
		openIncident(t, env, &session)
		list := deliveries(t, env, &session, 1)
		want := "error sending request: client error (Connect): tcp connect error: Connection refused (os error 111)"
		if list[0].Status != "pending" || text(list[0].Error) != want || list[0].NextAttemptAt == nil {
			t.Fatalf("delivery = %+v", list[0])
		}
	})
}

// The deliveries of an alert commit with its incident, before any send, so a
// process that stops during a send still has every channel's alert to send.
func TestAnAlertRecordsADeliveryForEveryChannelBeforeItSends(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		arrived := make(chan struct{}, 4)
		release := make(chan struct{})
		listener := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			arrived <- struct{}{}
			<-release
			w.WriteHeader(http.StatusNoContent)
		}))
		t.Cleanup(listener.Close)
		var once sync.Once
		open := func() { once.Do(func() { close(release) }) }
		t.Cleanup(open)
		addChannel(t, env, &session, listener.URL+"/a", "")
		addChannel(t, env, &session, listener.URL+"/b", "")
		api := newTarget(t, 503)
		id := createMonitor(t, env, &session, "API", api.URL, 2)

		done := make(chan error, 1)
		go func() { done <- status.Execute(context.Background(), env.App, id) }()
		select {
		case <-arrived:
		case <-time.After(5 * time.Second):
			t.Fatal("no alert was sent")
		}
		count := func(state string) int64 {
			var n int64
			if err := env.App.DB.QueryRowContext(context.Background(),
				"SELECT CAST(COUNT(*) AS BIGINT) FROM notification_deliveries d JOIN incidents i ON i.id = d.incident_id "+
					"WHERE i.monitor_id = $1 AND d.event = 'monitor.down' AND d.status = $2", id.String(), state).Scan(&n); err != nil {
				t.Fatal(err)
			}
			return n
		}
		if got := count("pending"); got != 2 {
			t.Fatalf("during the first send %d channels have a delivery, want 2", got)
		}
		open()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		waitFor(t, "both alerts were not sent", func() bool { return count("sent") == 2 })
	})
}

func TestTestNotificationsAreLimitedPerChannelAndPerUser(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		url, _ := hookServer(t, "/hook")
		test := func(channelID string, want int) {
			t.Helper()
			post(t, env, &session, "POST", "/api/notifications/"+channelID+"/test", "", want)
		}
		first := addChannel(t, env, &session, url+"/hook", "")
		for range 5 {
			test(first, 200)
		}
		test(first, 429)
		for range 4 {
			test(addChannel(t, env, &session, url+"/hook", ""), 200)
		}
		test(addChannel(t, env, &session, url+"/hook", ""), 429)
	})
}

// An ntfy channel publishes JSON to the server root with the access token as a
// bearer header. The token is never returned, and a new server URL drops it.
func TestNtfyPublishesJSONWithTheTokenAndKeepsItOnlyForTheSameServer(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		type publish struct {
			Path, Authorization string
			Body                map[string]any
		}
		got := make(chan publish, 4)
		listener := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			got <- publish{Path: r.URL.Path, Authorization: r.Header.Get("Authorization"), Body: body}
			if r.Header.Get("Authorization") == "" {
				w.WriteHeader(http.StatusForbidden)
			}
		}))
		t.Cleanup(listener.Close)
		next := func() publish {
			t.Helper()
			select {
			case one := <-got:
				return one
			case <-time.After(5 * time.Second):
				t.Fatal("ntfy was not called")
				return publish{}
			}
		}

		channel := post(t, env, &session, "POST", "/api/notifications",
			`{"name":"Push","provider":"ntfy","monitor_ids":[],"config":{"server_url":"`+listener.URL+`/","topic":"owlee-alerts","token":"tk_abc123"}}`, 201)
		id := channel["id"].(string)
		config := channel["config"].(map[string]any)
		if config["server_url"] != listener.URL || config["topic"] != "owlee-alerts" || config["has_token"] != true || config["token"] != nil {
			t.Fatalf("config = %v", config)
		}
		post(t, env, &session, "POST", "/api/notifications/"+id+"/test", "", 200)
		one := next()
		if one.Path != "/" || one.Authorization != "Bearer tk_abc123" || one.Body["topic"] != "owlee-alerts" ||
			one.Body["title"] != "[Owlee] Test notification for Owlee" || one.Body["priority"] != 3.0 {
			t.Fatalf("publish = %+v", one)
		}

		// A blank token keeps the saved one for the same server.
		update := `{"name":"Push","provider":"ntfy","monitor_ids":[],"config":{"server_url":"%s","topic":"owlee-alerts","token":""}}`
		post(t, env, &session, "PUT", "/api/notifications/"+id, strings.Replace(update, "%s", listener.URL, 1), 200)
		post(t, env, &session, "POST", "/api/notifications/"+id+"/test", "", 200)
		if one := next(); one.Authorization != "Bearer tk_abc123" {
			t.Fatalf("same server: authorization %q", one.Authorization)
		}

		// Another server URL for the same host still drops it.
		changed := post(t, env, &session, "PUT", "/api/notifications/"+id, strings.Replace(update, "%s", listener.URL+"/ntfy", 1), 200)
		if changed["config"].(map[string]any)["has_token"] != false {
			t.Fatalf("new server kept the token: %v", changed["config"])
		}
		post(t, env, &session, "POST", "/api/notifications/"+id+"/test", "", 200)
		if one := next(); one.Path != "/ntfy/" || one.Authorization != "" {
			t.Fatalf("new server: %+v", one)
		}
		list := deliveries(t, env, &session, 3)
		if want := "ntfy returned HTTP 403 Forbidden. Check the access token and the access rules of the topic."; text(list[0].Error) != want {
			t.Fatalf("delivery = %+v", list[0])
		}
	})
}
