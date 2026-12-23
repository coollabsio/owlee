package errortrack_test

import (
	"fmt"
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

		missed := `{"monitor_slug":"data-sync","status":"missed"}`
		hit = send(t, env, nil, "POST", "/api/"+app.id+"/envelope/?sentry_key="+app.key, checkInEnvelope(missed),
			"Content-Type", "application/x-sentry-envelope")
		if hit.status != 200 {
			t.Fatalf("missed check-in: %d %s", hit.status, hit.body)
		}
	})
}
