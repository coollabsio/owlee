package errortrack_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/internal/apptest"
)

func checkInEnvelope(payload string) []byte {
	return []byte(fmt.Sprintf("{}\n{\"type\":\"check_in\",\"length\":%d}\n%s\n", len(payload), payload))
}

func TestASentryCheckInFeedsAHeartbeatMonitor(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		created := sendJSON(t, env, &session, "POST", "/api/monitors", fmt.Sprintf(
			`{"project_id":"%s","name":"Data sync","job_type":"heartbeat","url":"","slug":"data-sync","interval_seconds":60,"grace_seconds":30}`,
			session.ProjectID))
		if created.status != 201 {
			t.Fatalf("create monitor: %d %s", created.status, created.body)
		}
		id := text(created.json(t), "id")
		app := createApp(t, env, &session, "Jobs")
		envelope := func(payload string) {
			t.Helper()
			hit := send(t, env, nil, "POST", "/api/"+app.id+"/envelope/?sentry_key="+app.key, checkInEnvelope(payload),
				"Content-Type", "application/x-sentry-envelope")
			if hit.status != 200 {
				t.Fatalf("check-in: %d %s", hit.status, hit.body)
			}
		}
		state := func() string { return text(get(t, env, &session, "/api/monitors/"+id).json(t), "state") }

		// The DSN key is public, so an app takes no check-ins until an editor turns them on.
		envelope(`{"monitor_slug":"data-sync","status":"error"}`)
		envelope(`{"monitor_slug":"unknown","status":"ok","monitor_config":{"schedule":{"type":"crontab","value":"@daily"}}}`)
		if body := get(t, env, &session, "/api/monitors").body; state() != "pending" || strings.Contains(string(body), `"unknown"`) {
			t.Fatalf("check-ins are taken before they are turned on: %s", body)
		}
		turnedOn := sendJSON(t, env, &session, "PUT", "/api/error-apps/"+app.id+"/protection",
			`{"allowedDomains":[],"inboundFilters":[],"spikeProtection":true,"acceptCheckIns":true}`)
		if turnedOn.status != 200 {
			t.Fatalf("turn on check-ins: %d %s", turnedOn.status, turnedOn.body)
		}

		okPayload := `{"check_in_id":"83a7c03ed0a04e1b97e2e3b18d38f244","monitor_slug":"data-sync","status":"ok","duration":1.5}`
		hit := send(t, env, nil, "POST", "/api/"+app.id+"/envelope/?sentry_key="+app.key, checkInEnvelope(okPayload),
			"Content-Type", "application/x-sentry-envelope")
		if hit.status != 200 {
			t.Fatalf("ok check-in: %d %s", hit.status, hit.body)
		}
		got := get(t, env, &session, "/api/monitors/"+id)
		if text(got.json(t), "state") != "up" {
			t.Fatalf("after ok check-in: %s", got.body)
		}

		errorPayload := `{"check_in_id":"83a7c03ed0a04e1b97e2e3b18d38f244","monitor_slug":"data-sync","status":"error"}`
		hit = send(t, env, nil, "POST", "/api/"+app.id+"/envelope/?sentry_key="+app.key, checkInEnvelope(errorPayload),
			"Content-Type", "application/x-sentry-envelope")
		if hit.status != 200 {
			t.Fatalf("error check-in: %d %s", hit.status, hit.body)
		}
		got = get(t, env, &session, "/api/monitors/"+id)
		if text(got.json(t), "state") != "down" || text(got.json(t), "open_incident_id") == "" {
			t.Fatalf("after error check-in: %s", got.body)
		}

		inProgress := `{"check_in_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","monitor_slug":"nightly-report","status":"in_progress","monitor_config":{"schedule":{"type":"crontab","value":"0 2 * * *"},"checkin_margin":10,"max_runtime":60,"timezone":"UTC"}}`
		hit = send(t, env, nil, "POST", "/api/"+app.id+"/envelope/?sentry_key="+app.key, checkInEnvelope(inProgress),
			"Content-Type", "application/x-sentry-envelope")
		if hit.status != 200 {
			t.Fatalf("upsert check-in: %d %s", hit.status, hit.body)
		}
		listed := get(t, env, &session, "/api/monitors")
		found := false
		for _, item := range listed.json(t).([]any) {
			if text(item, "slug") == "nightly-report" && text(item, "crontab") == "0 2 * * *" {
				found = true
			}
		}
		if !found {
			t.Fatalf("upserted monitor missing: %s", listed.body)
		}

		// Sentry slugs may use capitals and underscores.
		underscored := `{"monitor_slug":"Data_Sync","status":"ok"}`
		hit = send(t, env, nil, "POST", "/api/"+app.id+"/envelope/?sentry_key="+app.key, checkInEnvelope(underscored),
			"Content-Type", "application/x-sentry-envelope")
		if hit.status != 200 {
			t.Fatalf("underscored check-in: %d %s", hit.status, hit.body)
		}
		got = get(t, env, &session, "/api/monitors/"+id)
		if text(got.json(t), "state") != "up" {
			t.Fatalf("after underscored check-in: %s", got.body)
		}

		// Another environment is another monitor, so a good run in staging hides nothing in production.
		envelope(`{"monitor_slug":"data-sync","status":"error"}`)
		envelope(`{"monitor_slug":"data-sync","environment":"staging","status":"ok","monitor_config":{"schedule":{"type":"interval","value":1,"unit":"hour"}}}`)
		if state() != "down" {
			t.Fatalf("staging changed production to %s", state())
		}
		if body := get(t, env, &session, "/api/monitors").body; !strings.Contains(string(body), `"data-sync (staging)"`) {
			t.Fatalf("no staging monitor: %s", body)
		}

		for index := range 110 {
			envelope(fmt.Sprintf(`{"monitor_slug":"flood-%d","status":"ok","monitor_config":{"schedule":{"type":"crontab","value":"@daily"}}}`, index))
		}
		if count := len(get(t, env, &session, "/api/monitors").json(t).([]any)); count != 100 {
			t.Fatalf("check-ins made %d monitors", count)
		}
	})
}
