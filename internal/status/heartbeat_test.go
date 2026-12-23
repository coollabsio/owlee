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

func pingPath(pingURL string) string {
	return pingURL[strings.Index(pingURL, "/api/"):]
}

func TestEditingAMonitorIntoAHeartbeatAndBackKeepsThePingURLRight(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		created := post(t, env, &session, "POST", "/api/monitors", fmt.Sprintf(
			`{"project_id":"%s","name":"Queue","job_type":"tcp","url":"127.0.0.1:1","active":false}`, session.ProjectID), 201)
		id := created["id"].(string)

		heartbeat := post(t, env, &session, "PUT", "/api/monitors/"+id,
			`{"name":"Queue","job_type":"heartbeat","url":"","interval_seconds":60,"active":true}`, 200)
		pingURL, _ := heartbeat["ping_url"].(string)
		if pingURL == "" || heartbeat["check_type"] != "heartbeat" {
			t.Fatalf("heartbeat after edit: %v", heartbeat)
		}
		if code := ping(t, env, pingURL, ""); code != http.StatusNoContent {
			t.Fatalf("ping after edit: %d", code)
		}

		back := post(t, env, &session, "PUT", "/api/monitors/"+id,
			`{"name":"Queue","job_type":"tcp","url":"127.0.0.1:1","active":false}`, 200)
		if back["check_type"] != "tcp" || back["ping_url"] != nil {
			t.Fatalf("tcp after edit: %v", back)
		}
		if code := ping(t, env, pingURL, ""); code != http.StatusNotFound {
			t.Fatalf("old ping URL on a tcp monitor: %d", code)
		}
	})
}

func TestAPingWithAPlainTextBodySucceeds(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		created := createHeartbeat(t, env, &session, "Log upload")
		response, err := http.Post(env.URL+pingPath(created["ping_url"].(string)), "text/plain", strings.NewReader("backup done\n"))
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusNoContent {
			t.Fatalf("plain text ping: %d", response.StatusCode)
		}
	})
}
