package status_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/internal/apptest"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/status"
)

func createHeartbeat(t *testing.T, env *apptest.Env, session *apptest.Session, name string) map[string]any {
	t.Helper()
	return post(t, env, session, "POST", "/api/monitors", fmt.Sprintf(
		`{"project_id":"%s","name":"%s","job_type":"heartbeat","url":"","interval_seconds":15,"grace_seconds":0}`,
		session.ProjectID, name), 201)
}

func ping(t *testing.T, env *apptest.Env, pingURL, query string) int {
	t.Helper()
	path := pingURL
	if i := strings.Index(pingURL, "/api/"); i >= 0 {
		path = pingURL[i:]
	}
	if query != "" {
		path += "?" + query
	}
	code, _, _ := env.Do(t, nil, "GET", path, "")
	return code
}

func TestAHeartbeatPingSucceedsGoesLateAndRecovers(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		created := createHeartbeat(t, env, &session, "Nightly backup")
		id, err := platform.ParseID(created["id"].(string))
		if err != nil {
			t.Fatal(err)
		}
		pingURL, _ := created["ping_url"].(string)
		if pingURL == "" || created["state"] != "pending" || created["slug"] != "nightly-backup" {
			t.Fatalf("created heartbeat: %v", created)
		}

		if code := ping(t, env, pingURL, ""); code != http.StatusNoContent {
			t.Fatalf("success ping: %d", code)
		}
		got := detail(t, env, &session, id)
		if got["state"] != "up" || got["open_incident_id"] != nil {
			t.Fatalf("after a good ping: %v", got)
		}

		start := platform.Now()
		scheduler := status.NewScheduler(start)
		late := platform.FromMillis(start.Millis() + 16_000)
		if err := scheduler.Tick(context.Background(), env.App, late); err != nil {
			t.Fatal(err)
		}
		got = detail(t, env, &session, id)
		incidentID, _ := got["open_incident_id"].(string)
		if got["state"] != "down" || incidentID == "" {
			t.Fatalf("late ping: %v", got)
		}
		incident := post(t, env, &session, "GET", "/api/incidents/"+incidentID, "", 200)
		if incident["status"] != "investigating" || incident["auto"] != true {
			t.Fatalf("incident = %v", incident)
		}

		if code := ping(t, env, pingURL, ""); code != http.StatusNoContent {
			t.Fatalf("recovery ping: %d", code)
		}
		got = detail(t, env, &session, id)
		if got["state"] != "up" || got["open_incident_id"] != nil {
			t.Fatalf("after recovery: %v", got)
		}
		incident = post(t, env, &session, "GET", "/api/incidents/"+incidentID, "", 200)
		if incident["status"] != "resolved" {
			t.Fatalf("resolved incident = %v", incident)
		}
	})
}

func TestAFailedHeartbeatPingOpensAnIncident(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		created := createHeartbeat(t, env, &session, "Failing job")
		id, err := platform.ParseID(created["id"].(string))
		if err != nil {
			t.Fatal(err)
		}
		if code := ping(t, env, created["ping_url"].(string), "status=fail"); code != http.StatusNoContent {
			t.Fatalf("fail ping: %d", code)
		}
		got := detail(t, env, &session, id)
		if got["state"] != "down" || got["open_incident_id"] == nil {
			t.Fatalf("failed ping: %v", got)
		}
	})
}
