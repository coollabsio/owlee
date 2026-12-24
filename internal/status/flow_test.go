package status_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coollabsio/owlee/internal/apptest"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/status"
)

type obj = map[string]any

func call(t *testing.T, env *apptest.Env, who *apptest.Session, method, path string, body any) (int, any) {
	t.Helper()
	text := ""
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		text = string(data)
	}
	code, response, _ := env.Do(t, who, method, path, text)
	return code, decode(response)
}

func decode(text string) any {
	var value any
	if json.Unmarshal([]byte(text), &value) != nil {
		return nil
	}
	return value
}

// at walks string keys and int indexes, -1 being the last element. A missing
// step gives nil.
func at(value any, path ...any) any {
	for _, step := range path {
		switch key := step.(type) {
		case string:
			fields, _ := value.(map[string]any)
			value = fields[key]
		case int:
			elements, _ := value.([]any)
			if key < 0 {
				key += len(elements)
			}
			if key < 0 || key >= len(elements) {
				return nil
			}
			value = elements[key]
		}
	}
	return value
}

func str(value any, path ...any) string {
	text, _ := at(value, path...).(string)
	return text
}

func elements(value any, path ...any) []any {
	list, _ := at(value, path...).([]any)
	return list
}

func pluck(list []any, key string) []string {
	values := []string{}
	for _, element := range list {
		values = append(values, str(element, key))
	}
	return values
}

func keys(value any) []string {
	fields, _ := value.(map[string]any)
	names := []string{}
	for name := range fields {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func show(value any) string {
	data, _ := json.Marshal(value)
	return string(data)
}

func normal(t *testing.T, value any) any {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return decode(string(data))
}

func is(t *testing.T, got, want any, label string) {
	t.Helper()
	if !reflect.DeepEqual(normal(t, got), normal(t, want)) {
		t.Errorf("%s: got %s, want %s", label, show(got), show(want))
	}
}

func isnt(t *testing.T, got, unwanted any, label string) {
	t.Helper()
	if reflect.DeepEqual(normal(t, got), normal(t, unwanted)) {
		t.Errorf("%s: got %s", label, show(got))
	}
}

func wantCode(t *testing.T, got, want int, body any, label string) {
	t.Helper()
	if got != want {
		t.Errorf("%s: status %d, want %d: %s", label, got, want, show(body))
	}
}

func contains(t *testing.T, text, part, label string) {
	t.Helper()
	if !strings.Contains(text, part) {
		t.Errorf("%s: %q does not contain %q", label, text, part)
	}
}

func lacks(t *testing.T, text, part, label string) {
	t.Helper()
	if strings.Contains(text, part) {
		t.Errorf("%s: %q contains %q", label, text, part)
	}
}

func create(t *testing.T, env *apptest.Env, who *apptest.Session, path string, body any) string {
	t.Helper()
	code, created := call(t, env, who, "POST", path, body)
	id := str(created, "id")
	if code < 200 || code > 299 || id == "" {
		t.Fatalf("POST %s: %d %s", path, code, show(created))
	}
	return id
}

func exec(t *testing.T, env *apptest.Env, query string, args ...any) {
	t.Helper()
	if _, err := env.App.DB.ExecContext(context.Background(), query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func scalar(t *testing.T, env *apptest.Env, query string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := env.App.DB.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

// checkResults counts every row on a fresh SQLite file, and the workspace's
// rows on the shared Postgres database.
func checkResults(t *testing.T, env *apptest.Env, workspace platform.ID) int64 {
	t.Helper()
	if env.App.Config.DatabaseURL == "" {
		return scalar(t, env, "SELECT COUNT(*) FROM check_results")
	}
	return scalar(t, env, "SELECT COUNT(*) FROM check_results c JOIN monitors m ON m.id = c.monitor_id "+
		"JOIN projects p ON p.id = m.project_id WHERE p.workspace_id = $1", workspace)
}

func monitorCount(t *testing.T, env *apptest.Env, workspace platform.ID) int64 {
	t.Helper()
	if env.App.Config.DatabaseURL == "" {
		return scalar(t, env, "SELECT COUNT(*) FROM monitors")
	}
	return scalar(t, env, "SELECT COUNT(*) FROM monitors m JOIN projects p ON p.id = m.project_id WHERE p.workspace_id = $1", workspace)
}

// slug keeps status page slugs apart on a reused Postgres database.
func slug(prefix string) string {
	id := strings.ReplaceAll(platform.NewID().String(), "-", "")
	return prefix + "-" + id[len(id)-12:]
}

func isInteger(value any) bool {
	number, ok := value.(float64)
	return ok && number == math.Trunc(number)
}

func healthServer(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(server.Close)
	return server.URL
}

type hookCall struct{ signature, body string }

func hookServer(t *testing.T, path string) (string, chan hookCall) {
	t.Helper()
	calls := make(chan hookCall, 16)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != path {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		select {
		case calls <- hookCall{r.Header.Get("X-Owlee-Signature"), string(body)}:
		default:
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(server.Close)
	return server.URL, calls
}

func receive[T any](t *testing.T, from chan T, label string) T {
	t.Helper()
	select {
	case value := <-from:
		return value
	case <-time.After(5 * time.Second):
		t.Fatalf("%s: nothing arrived in 5 s", label)
	}
	var zero T
	return zero
}

func hook(name string) obj {
	return obj{"name": name, "provider": "webhook", "monitor_ids": []string{}, "config": obj{"url": "http://127.0.0.1:9/hook"}}
}

func agentCall(t *testing.T, env *apptest.Env, path string, body any, token string) (int, any) {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(http.MethodPost, env.URL+path, strings.NewReader(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	text, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, decode(string(text))
}

func agentChecks(names ...string) obj {
	checks := []obj{}
	for _, name := range names {
		checks = append(checks, obj{
			"name": name, "check_type": "postgres", "target": "10.0.0.5:5432",
			"interval_seconds": 30, "timeout_ms": 10000, "failure_threshold": 1,
		})
	}
	return obj{"checks": checks}
}

func agentWithChecks(t *testing.T, env *apptest.Env, who *apptest.Session, name string, checks ...string) (string, string, []string) {
	t.Helper()
	code, agent := call(t, env, who, "POST", "/api/agents", obj{"project_id": who.ProjectID, "name": name})
	if code != 201 {
		t.Fatalf("agent: %d %s", code, show(agent))
	}
	token := str(agent, "token")
	code, registered := agentCall(t, env, "/api/agent/checks", agentChecks(checks...), token)
	if code != 200 {
		t.Fatalf("register: %d %s", code, show(registered))
	}
	return str(agent, "id"), token, pluck(elements(registered, "checks"), "monitor_id")
}

func agentSuccess(t *testing.T, env *apptest.Env, token, monitorID string) {
	t.Helper()
	code, body := agentCall(t, env, "/api/agent/results", obj{
		"monitor_id": monitorID, "status": "success", "status_code": nil, "latency_ms": 4, "error": nil,
	}, token)
	wantCode(t, code, 204, body, "agent result")
}

func failingMonitor(t *testing.T, env *apptest.Env, who *apptest.Session, name string) string {
	t.Helper()
	code, monitor := call(t, env, who, "POST", "/api/monitors", obj{
		"project_id": who.ProjectID, "name": name, "job_type": "http",
		"url": "http://127.0.0.1:9/health", "timeout_ms": 2000, "failure_threshold": 1,
	})
	if code != 201 {
		t.Fatalf("failing monitor: %d %s", code, show(monitor))
	}
	is(t, at(monitor, "state"), "down", "failing monitor state")
	return str(monitor, "id")
}

func incidentItems(t *testing.T, env *apptest.Env, who *apptest.Session) []any {
	t.Helper()
	code, listed := call(t, env, who, "GET", "/api/incidents", nil)
	wantCode(t, code, 200, listed, "incident list")
	return elements(listed, "items")
}

func deliveryEvents(channel any) []string {
	return pluck(elements(channel, "deliveries"), "event")
}

func TestFlowChecksIncidentsMaintenanceAndThePublicPage(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		ada := env.EditorSession(t)
		health := healthServer(t)

		code, monitor := call(t, env, &ada, "POST", "/api/monitors", obj{
			"project_id": ada.ProjectID, "name": "API", "job_type": "http", "url": health + "/health",
			"interval_seconds": 30, "timeout_ms": 3000, "failure_threshold": 2,
			"assertions": []obj{{"type": "body", "compare": "contains", "target": "ok"}},
		})
		wantCode(t, code, 201, monitor, "create API")
		apiID := str(monitor, "id")

		code, checked := call(t, env, &ada, "POST", "/api/monitors/"+apiID+"/checks", nil)
		wantCode(t, code, 200, checked, "check API")
		is(t, at(checked, "state"), "up", "API state")
		if uptime, _ := at(checked, "uptime_24h").(float64); !(uptime > 0.99) {
			t.Errorf("uptime_24h %v", at(checked, "uptime_24h"))
		}
		is(t, at(checked, "recent", 0, "status"), "success", "API recent")

		code, down := call(t, env, &ada, "POST", "/api/monitors", obj{
			"project_id": ada.ProjectID, "name": "Worker", "job_type": "http", "url": "http://127.0.0.1:9/health",
			"timeout_ms": 1500, "interval_seconds": 30, "failure_threshold": 1,
		})
		wantCode(t, code, 201, down, "create Worker")
		workerID := str(down, "id")
		code, checked = call(t, env, &ada, "POST", "/api/monitors/"+workerID+"/checks", nil)
		wantCode(t, code, 200, checked, "check Worker")
		is(t, at(checked, "state"), "down", "Worker state")

		incidents := incidentItems(t, env, &ada)
		is(t, len(incidents), 1, "incident count")
		is(t, at(incidents, 0, "status"), "investigating", "incident status")
		is(t, at(incidents, 0, "auto"), true, "incident auto")
		incidentID := str(incidents, 0, "id")

		code, updated := call(t, env, &ada, "POST", "/api/incidents/"+incidentID+"/updates", obj{
			"status": "identified", "message": "The worker process is gone.",
		})
		wantCode(t, code, 200, updated, "add update")
		is(t, len(elements(updated, "updates")), 2, "updates after add")

		code, edited := call(t, env, &ada, "PUT", "/api/incidents/"+incidentID, obj{"title": "Worker offline", "impact": "minor"})
		wantCode(t, code, 200, edited, "edit incident")
		is(t, at(edited, "title"), "Worker offline", "edited title")
		is(t, at(edited, "impact"), "minor", "edited impact")
		is(t, at(edited, "status"), "identified", "edited status")
		firstUpdate := str(updated, "updates", 1, "id")
		code, edited = call(t, env, &ada, "PUT", "/api/incidents/"+incidentID+"/updates/"+firstUpdate, obj{"message": "The worker process exited."})
		wantCode(t, code, 200, edited, "edit update")
		is(t, at(edited, "updates", 1, "message"), "The worker process exited.", "edited update message")
		is(t, at(edited, "updates", 1, "status"), "identified", "edited update status")
		is(t, len(elements(edited, "updates")), 2, "updates after edit")

		pageSlug := slug("coollabs")
		code, page := call(t, env, &ada, "POST", "/api/pages", obj{
			"project_id": ada.ProjectID, "title": "coolLabs", "slug": pageSlug, "description": "Platform status",
			"published": true, "monitor_ids": []string{apiID, workerID},
		})
		wantCode(t, code, 201, page, "create page")

		code, public := call(t, env, nil, "GET", "/api/public/"+pageSlug, nil)
		wantCode(t, code, 200, public, "public page")
		is(t, at(public, "banner"), "partial_outage", "banner")
		is(t, len(elements(public, "components")), 2, "components")
		if len(elements(public, "incidents")) == 0 {
			t.Errorf("public incidents are empty: %s", show(public))
		}

		starts := platform.Now()
		ends := platform.FromMillis(starts.Millis() + 3_600_000)
		code, maintenance := call(t, env, &ada, "POST", "/api/maintenances", obj{
			"project_id": ada.ProjectID, "title": "API restart", "message": "Rolling the API.",
			"page_id": at(page, "id"), "monitor_ids": []string{apiID}, "starts_at": starts, "ends_at": ends,
		})
		wantCode(t, code, 201, maintenance, "create maintenance")
		code, edited = call(t, env, &ada, "PUT", "/api/maintenances/"+str(maintenance, "id"), obj{
			"title": "API restart, part 2", "message": "Rolling the API again.",
			"page_id": at(page, "id"), "monitor_ids": []string{apiID}, "starts_at": starts, "ends_at": ends,
		})
		wantCode(t, code, 200, edited, "edit maintenance")
		is(t, at(edited, "title"), "API restart, part 2", "maintenance title")
		is(t, at(edited, "project_id"), at(maintenance, "project_id"), "maintenance project")
		is(t, at(edited, "monitor_ids"), []string{apiID}, "maintenance monitors")
		code, checked = call(t, env, &ada, "POST", "/api/monitors/"+apiID+"/checks", nil)
		wantCode(t, code, 200, checked, "check in maintenance")
		is(t, at(checked, "recent", 0, "status"), "maintenance", "recent in maintenance")
		is(t, at(checked, "state"), "up", "state in maintenance")

		hookURL, calls := hookServer(t, "/hook")
		code, channel := call(t, env, &ada, "POST", "/api/notifications", obj{
			"name": "Hooks", "provider": "webhook",
			"config":      obj{"url": hookURL + "/hook", "secret": "topsecret"},
			"monitor_ids": []string{},
		})
		wantCode(t, code, 201, channel, "create channel")
		code, tested := call(t, env, &ada, "POST", "/api/notifications/"+str(channel, "id")+"/test", nil)
		wantCode(t, code, 200, tested, "test channel")
		contains(t, receive(t, calls, "test delivery").body, "notification.test", "test body")
		is(t, at(tested, "deliveries", 0, "status"), "sent", "test delivery status")
	})
}

func TestFlowWebhooksRefusePrivateAddressesUnlessAllowed(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		env.App.Config.AllowPrivateWebhooks = false
		ada := env.EditorSession(t)

		code, problem := call(t, env, &ada, "POST", "/api/notifications", obj{
			"name": "Metadata", "provider": "webhook", "monitor_ids": []string{},
			"config": obj{"url": "http://169.254.169.254/latest/meta-data"},
		})
		wantCode(t, code, 422, problem, "metadata webhook")
		contains(t, str(problem, "fields", "config"), "OWLEE_ALLOW_PRIVATE_WEBHOOKS", "fields.config")

		id := create(t, env, &ada, "/api/notifications", obj{
			"name": "Local", "provider": "slack", "monitor_ids": []string{},
			"config": obj{"url": "http://localhost:9/hook"},
		})
		code, tested := call(t, env, &ada, "POST", "/api/notifications/"+id+"/test", nil)
		wantCode(t, code, 200, tested, "test localhost")
		is(t, at(tested, "deliveries", 0, "status"), "failed", "localhost delivery")
		contains(t, str(tested, "deliveries", 0, "error"), "OWLEE_ALLOW_PRIVATE_WEBHOOKS", "the resolver refused localhost")
	})
}

func TestFlowPrivateWebhooksStillRefuseMetadataAddresses(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		env.App.Config.AllowPrivateWebhooks = true
		ada := env.EditorSession(t)

		for _, target := range []string{
			"http://169.254.169.254/latest/meta-data",
			"http://[fd00:ec2::254]/latest/meta-data",
			"http://100.100.100.200/latest/meta-data",
			"http://[::ffff:169.254.169.254]/latest/meta-data",
		} {
			id := create(t, env, &ada, "/api/notifications", obj{
				"name": "Metadata", "provider": "webhook", "monitor_ids": []string{},
				"config": obj{"url": target},
			})
			code, tested := call(t, env, &ada, "POST", "/api/notifications/"+id+"/test", nil)
			wantCode(t, code, 200, tested, "test "+target)
			is(t, at(tested, "deliveries", 0, "status"), "failed", target+" delivery")
			contains(t, str(tested, "deliveries", 0, "error"), "is not allowed for webhooks", target+" refused")
		}

		hookURL, calls := hookServer(t, "/hook")
		id := create(t, env, &ada, "/api/notifications", obj{
			"name": "Loopback", "provider": "webhook", "monitor_ids": []string{},
			"config": obj{"url": hookURL + "/hook"},
		})
		code, tested := call(t, env, &ada, "POST", "/api/notifications/"+id+"/test", nil)
		wantCode(t, code, 200, tested, "test loopback")
		receive(t, calls, "loopback delivery")
		is(t, at(tested, "deliveries", 0, "status"), "sent", "loopback delivery")
	})
}

func TestFlowTestThenCreateRunsTheFirstCheckAndListsConnections(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		ada := env.EditorSession(t)
		health := healthServer(t)
		body := obj{"project_id": ada.ProjectID, "name": "API", "job_type": "http", "url": health + "/health", "timeout_ms": 2000}

		code, tested := call(t, env, &ada, "POST", "/api/monitors/test", body)
		wantCode(t, code, 200, tested, "test")
		is(t, at(tested, "status"), "success", "test status")

		code, api := call(t, env, &ada, "POST", "/api/monitors", body)
		wantCode(t, code, 201, api, "create")
		apiID := str(api, "id")
		is(t, at(api, "recent", 0, "status"), "success", "first check")
		pageSlug := "pg-" + apiID[len(apiID)-12:]
		pageID := create(t, env, &ada, "/api/pages", obj{"project_id": ada.ProjectID, "title": "PG status", "slug": pageSlug, "monitor_ids": []string{apiID}})
		_, detail := call(t, env, &ada, "GET", "/api/monitors/"+apiID, nil)
		is(t, at(detail, "status_pages"), []obj{{"id": pageID, "title": "PG status", "slug": pageSlug}}, "status_pages")
		is(t, at(detail, "alert_channels"), []obj{}, "alert_channels")
		is(t, at(detail, "open_incident_id"), nil, "open_incident_id")
	})
}

func TestFlowFailedCheckIsNotCountedWhenTheHostHasNoNetwork(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		env.App.Config.ConnectivityTargets = []string{"127.0.0.1:9"}
		ada := env.EditorSession(t)
		code, monitor := call(t, env, &ada, "POST", "/api/monitors", obj{
			"project_id": ada.ProjectID, "name": "Worker", "job_type": "tcp", "url": "127.0.0.1:9",
			"timeout_ms": 1000, "interval_seconds": 30, "failure_threshold": 1,
		})
		wantCode(t, code, 201, monitor, "create")
		id := str(monitor, "id")

		code, problem := call(t, env, &ada, "POST", "/api/monitors/"+id+"/checks", nil)
		wantCode(t, code, 503, problem, "run check offline")
		is(t, at(problem, "code"), "host_offline", "problem code")

		_, monitor = call(t, env, &ada, "GET", "/api/monitors/"+id, nil)
		is(t, at(monitor, "state"), "pending", "state")
		is(t, len(incidentItems(t, env, &ada)), 0, "incidents")
	})
}

func TestFlowAgentRegistersItsOwnChecksAndReportsOutcomes(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		ada := env.EditorSession(t)
		code, agent := call(t, env, &ada, "POST", "/api/agents", obj{"project_id": ada.ProjectID, "name": "vpc-eu"})
		wantCode(t, code, 201, agent, "create agent")
		token := str(agent, "token")
		agentID := str(agent, "id")
		is(t, at(agent, "online"), false, "new agent online")

		code, _ = agentCall(t, env, "/api/agent/checks", agentChecks("Main DB"), "wrong")
		wantCode(t, code, 401, nil, "wrong token")
		code, registered := agentCall(t, env, "/api/agent/checks", agentChecks("Main DB", "Replica"), token)
		wantCode(t, code, 200, registered, "register")
		id := str(registered, "checks", 0, "monitor_id")
		replica := str(registered, "checks", 1, "monitor_id")

		_, again := agentCall(t, env, "/api/agent/checks", agentChecks("Main DB"), token)
		is(t, at(again, "checks", 0, "monitor_id"), id, "same name, same monitor")
		_, listed := call(t, env, &ada, "GET", "/api/monitors", nil)
		monitors := elements(listed)
		is(t, len(monitors), 2, "monitor count")
		byID := map[string]any{}
		for _, monitor := range monitors {
			byID[str(monitor, "id")] = monitor
		}
		is(t, at(byID[id], "check_type"), "postgres", "check_type")
		is(t, at(byID[id], "agent_id"), agentID, "agent_id")
		is(t, at(byID[replica], "active"), false, "a check removed from the config is paused")

		outcome := obj{"monitor_id": id, "status": "failure", "status_code": nil, "latency_ms": 12, "error": "password authentication failed"}
		code, body := agentCall(t, env, "/api/agent/results", outcome, token)
		wantCode(t, code, 204, body, "result")
		_, monitor := call(t, env, &ada, "GET", "/api/monitors/"+id, nil)
		is(t, at(monitor, "state"), "down", "state")
		is(t, at(monitor, "recent", 0, "error"), "password authentication failed", "recent error")
		is(t, at(monitor, "recent", 0, "region"), "vpc-eu", "recent region")
		is(t, len(incidentItems(t, env, &ada)), 1, "incidents")

		code, body = call(t, env, &ada, "POST", "/api/monitors/"+id+"/checks", nil)
		wantCode(t, code, 409, body, "the server does not run agent checks")
		code, body = call(t, env, &ada, "PUT", "/api/monitors/"+id, obj{"name": "x", "job_type": "tcp", "url": "evil.internal:22"})
		wantCode(t, code, 409, body, "the dashboard cannot change an agent target")

		_, other := call(t, env, &ada, "POST", "/api/agents", obj{"project_id": ada.ProjectID, "name": "vpc-us"})
		code, body = agentCall(t, env, "/api/agent/results", outcome, str(other, "token"))
		wantCode(t, code, 403, body, "another agent's monitor")

		_, agents := call(t, env, &ada, "GET", "/api/agents", nil)
		first := at(agents, 0)
		is(t, at(first, "name"), "vpc-eu", "first agent")
		is(t, at(first, "online"), true, "online")
		is(t, at(first, "monitor_count"), 2, "monitor_count")
		if _, ok := first.(map[string]any)["token"]; ok {
			t.Errorf("the list shows a token: %s", show(first))
		}

		code, rotated := call(t, env, &ada, "POST", "/api/agents/"+agentID+"/token", nil)
		wantCode(t, code, 200, rotated, "rotate")
		fresh := str(rotated, "token")
		if fresh == "" || fresh == token {
			t.Errorf("rotated token %q, old %q", fresh, token)
		}
		code, _ = agentCall(t, env, "/api/agent/checks", agentChecks("Main DB"), token)
		wantCode(t, code, 401, nil, "the old token stops working")
		code, body = agentCall(t, env, "/api/agent/checks", agentChecks("Main DB", "Replica"), fresh)
		wantCode(t, code, 200, body, "fresh token")

		code, problem := call(t, env, &ada, "DELETE", "/api/agents/"+agentID, nil)
		wantCode(t, code, 409, problem, "delete an agent with monitors")
	})
}

func TestFlowAnotherWorkspaceCannotReadChangeOrLinkRecords(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		ada := env.EditorSession(t)
		eve := env.EditorSession(t)
		adaChannel := create(t, env, &ada, "/api/notifications", hook("Ada hooks"))
		eveChannel := create(t, env, &eve, "/api/notifications", hook("Eve hooks"))

		monitor := obj{"project_id": ada.ProjectID, "name": "Worker", "job_type": "tcp", "url": "127.0.0.1:9", "timeout_ms": 1000, "failure_threshold": 1}
		monitorID := create(t, env, &ada, "/api/monitors", monitor)
		pageID := create(t, env, &ada, "/api/pages", obj{"project_id": ada.ProjectID, "title": "Ada", "slug": slug("ada"), "monitor_ids": []string{monitorID}})
		incidentID := create(t, env, &ada, "/api/incidents", obj{
			"project_id": ada.ProjectID, "title": "Slow", "status": "investigating",
			"impact": "minor", "message": "Looking", "page_id": pageID, "monitor_id": monitorID,
		})
		starts := platform.Now()
		window := obj{
			"project_id": ada.ProjectID, "title": "Drill", "message": "Failover", "page_id": pageID,
			"monitor_ids": []string{}, "starts_at": starts, "ends_at": platform.FromMillis(starts.Millis() + 3_600_000),
		}
		maintenanceID := create(t, env, &ada, "/api/maintenances", window)

		page := obj{"title": "Mine", "slug": "mine", "monitor_ids": []string{}}
		foreign := []struct {
			method, path string
			body         any
		}{
			{"PUT", "/api/maintenances/" + maintenanceID, window},
			{"GET", "/api/monitors/" + monitorID, nil},
			{"PUT", "/api/monitors/" + monitorID, monitor},
			{"POST", "/api/monitors/" + monitorID + "/checks", nil},
			{"POST", "/api/monitors/" + monitorID + "/active", obj{"active": false}},
			{"DELETE", "/api/monitors/" + monitorID, nil},
			{"GET", "/api/pages/" + pageID, nil},
			{"PUT", "/api/pages/" + pageID, page},
			{"DELETE", "/api/pages/" + pageID, nil},
			{"GET", "/api/incidents/" + incidentID, nil},
			{"POST", "/api/incidents/" + incidentID + "/updates", obj{"status": "resolved", "message": "Mine now"}},
			{"DELETE", "/api/incidents/" + incidentID, nil},
			{"PUT", "/api/incidents/" + incidentID, obj{"title": "Mine", "impact": "none"}},
			{"PUT", "/api/incidents/" + incidentID + "/updates/" + incidentID, obj{"message": "Mine"}},
			{"PUT", "/api/notifications/" + adaChannel, hook("Taken")},
			{"POST", "/api/notifications/" + adaChannel + "/test", nil},
			{"DELETE", "/api/notifications/" + adaChannel, nil},
			{"POST", "/api/monitors", obj{"project_id": ada.ProjectID, "name": "x", "job_type": "tcp", "url": "127.0.0.1:9"}},
			{"GET", "/api/monitors?project=" + ada.ProjectID.String(), nil},
		}
		for _, request := range foreign {
			code, problem := call(t, env, &eve, request.method, request.path, request.body)
			wantCode(t, code, 404, problem, request.method+" "+request.path)
		}

		code, problem := call(t, env, &eve, "POST", "/api/pages", obj{"project_id": eve.ProjectID, "title": "Eve", "slug": slug("eve"), "monitor_ids": []string{monitorID}})
		wantCode(t, code, 422, problem, "page with Ada's monitor")
		if _, ok := at(problem, "fields", "monitor_ids").(string); !ok {
			t.Errorf("fields.monitor_ids: %s", show(problem))
		}
		code, problem = call(t, env, &eve, "POST", "/api/incidents", obj{
			"project_id": eve.ProjectID, "title": "Eve", "status": "investigating",
			"impact": "minor", "message": "x", "page_id": pageID,
		})
		wantCode(t, code, 422, problem, "incident on Ada's page")
		if _, ok := at(problem, "fields", "page_id").(string); !ok {
			t.Errorf("fields.page_id: %s", show(problem))
		}
		code, problem = call(t, env, &eve, "POST", "/api/notifications", obj{
			"name": "Spy", "provider": "webhook", "monitor_ids": []string{monitorID},
			"config": obj{"url": "http://127.0.0.1:9/hook"},
		})
		wantCode(t, code, 422, problem, "channel on Ada's monitor")

		outsider := apptest.Session{Cookie: eve.Cookie, UserID: eve.UserID, WorkspaceID: ada.WorkspaceID}
		code, problem = call(t, env, &outsider, "GET", "/api/monitors", nil)
		wantCode(t, code, 404, problem, "a header naming another workspace")

		for _, path := range []string{"/api/monitors", "/api/pages", "/api/incidents", "/api/overview"} {
			code, listed := call(t, env, &eve, "GET", path, nil)
			wantCode(t, code, 200, listed, path)
			records := listed
			if fields, ok := listed.(map[string]any); ok {
				if value, ok := fields["monitors"]; ok {
					records = value
				} else if value, ok := fields["items"]; ok {
					records = value
				}
			}
			is(t, records, []any{}, path)
		}
		_, overview := call(t, env, &eve, "GET", "/api/overview", nil)
		is(t, pluck(elements(overview, "activity"), "action"), []string{"notification.created"}, "only Eve's own audit trail")

		code, checked := call(t, env, &ada, "POST", "/api/monitors/"+monitorID+"/checks", nil)
		wantCode(t, code, 200, checked, "Ada's check")
		is(t, at(checked, "state"), "down", "Ada's monitor state")
		_, adaChannels := call(t, env, &ada, "GET", "/api/notifications", nil)
		is(t, at(adaChannels, 0, "id"), adaChannel, "Ada's channel")
		is(t, deliveryEvents(at(adaChannels, 0)), []string{"incident.updated", "monitor.down"}, "Ada's deliveries")
		_, eveChannels := call(t, env, &eve, "GET", "/api/notifications", nil)
		is(t, at(eveChannels, 0, "id"), eveChannel, "Eve's channel")
		is(t, at(eveChannels, 0, "deliveries"), []any{}, "Ada's outage never reaches Eve's channel")
	})
}

func TestFlowEveryWorkspaceRouteHidesAnotherWorkspace(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		ada := env.EditorSession(t)
		eve := env.EditorSession(t)
		agentID, _, _ := agentWithChecks(t, env, &ada, "vpc-eu", "Main DB")
		pageID := create(t, env, &ada, "/api/pages", obj{"project_id": ada.ProjectID, "title": "Ada", "slug": slug("ada"), "monitor_ids": []string{}})
		incidentID := create(t, env, &ada, "/api/incidents", obj{
			"project_id": ada.ProjectID, "title": "Slow", "status": "investigating", "impact": "minor", "message": "Looking",
		})
		_, incident := call(t, env, &ada, "GET", "/api/incidents/"+incidentID, nil)
		updateID := str(incident, "updates", 0, "id")
		if updateID == "" {
			t.Fatalf("incident has no update: %s", show(incident))
		}
		starts := platform.Now()
		window := obj{
			"project_id": ada.ProjectID, "title": "Drill", "message": "Failover", "page_id": pageID,
			"monitor_ids": []string{}, "starts_at": starts, "ends_at": platform.FromMillis(starts.Millis() + 3_600_000),
		}
		maintenanceID := create(t, env, &ada, "/api/maintenances", window)
		project := ada.ProjectID.String()

		foreign := []struct {
			method, path string
			body         any
		}{
			{"POST", "/api/monitors/test", obj{"project_id": ada.ProjectID, "name": "x", "job_type": "tcp", "url": "127.0.0.1:9"}},
			{"POST", "/api/agents", obj{"project_id": ada.ProjectID, "name": "stolen"}},
			{"PUT", "/api/agents/" + agentID, obj{"name": "stolen"}},
			{"POST", "/api/agents/" + agentID + "/token", nil},
			{"DELETE", "/api/agents/" + agentID, nil},
			{"POST", "/api/pages", obj{"project_id": ada.ProjectID, "title": "Eve", "slug": slug("eve"), "monitor_ids": []string{}}},
			{"POST", "/api/incidents", obj{"project_id": ada.ProjectID, "title": "Eve", "status": "investigating", "impact": "minor", "message": "x"}},
			{"PUT", "/api/incidents/" + incidentID + "/updates/" + updateID, obj{"message": "Mine"}},
			{"POST", "/api/maintenances", window},
			{"DELETE", "/api/maintenances/" + maintenanceID, nil},
			{"GET", "/api/agents?project=" + project, nil},
			{"GET", "/api/pages?project=" + project, nil},
			{"GET", "/api/incidents?project=" + project, nil},
			{"GET", "/api/maintenances?project=" + project, nil},
		}
		for _, request := range foreign {
			code, problem := call(t, env, &eve, request.method, request.path, request.body)
			wantCode(t, code, 404, problem, request.method+" "+request.path)
		}
		for _, path := range []string{"/api/agents", "/api/maintenances", "/api/notifications"} {
			code, listed := call(t, env, &eve, "GET", path, nil)
			wantCode(t, code, 200, listed, path)
			is(t, listed, []any{}, path)
		}

		_, agents := call(t, env, &ada, "GET", "/api/agents", nil)
		is(t, pluck(elements(agents), "name"), []string{"vpc-eu"}, "Ada's agent is untouched")
		_, maintenances := call(t, env, &ada, "GET", "/api/maintenances", nil)
		is(t, pluck(elements(maintenances), "id"), []string{maintenanceID}, "Ada's maintenance is untouched")
		_, incident = call(t, env, &ada, "GET", "/api/incidents/"+incidentID, nil)
		is(t, at(incident, "updates", 0, "message"), "Looking", "Ada's update is untouched")
	})
}

func TestFlowProjectFilterListsOneProjectAndMembersCannotCreate(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		ada := env.EditorSession(t)
		api := create(t, env, &ada, "/api/projects", obj{"name": "API", "color": "#0ea5e9"})
		monitor := func(project any, name string) obj {
			return obj{"project_id": project, "name": name, "job_type": "tcp", "url": "127.0.0.1:9"}
		}
		websiteMonitor := create(t, env, &ada, "/api/monitors", monitor(ada.ProjectID, "Site"))
		apiMonitor := create(t, env, &ada, "/api/monitors", monitor(api, "Gateway"))

		_, listed := call(t, env, &ada, "GET", "/api/monitors?project="+api, nil)
		is(t, pluck(elements(listed), "id"), []string{apiMonitor}, "filtered list")
		is(t, at(listed, 0, "project_id"), api, "filtered project")
		_, listed = call(t, env, &ada, "GET", "/api/monitors", nil)
		is(t, pluck(elements(listed), "id"), []string{apiMonitor, websiteMonitor}, "full list")
		code, body := call(t, env, &ada, "GET", "/api/monitors?project=nope", nil)
		wantCode(t, code, 404, body, "unknown project")

		code, problem := call(t, env, &ada, "POST", "/api/monitors", obj{"name": "No project", "job_type": "tcp", "url": "127.0.0.1:9"})
		wantCode(t, code, 422, problem, "no project")
		if _, ok := at(problem, "fields", "project_id").(string); !ok {
			t.Errorf("fields.project_id: %s", show(problem))
		}

		member := env.MemberSession(t, ada.WorkspaceID)
		code, problem = call(t, env, &member, "POST", "/api/monitors", monitor(ada.ProjectID, "Member"))
		wantCode(t, code, 403, problem, "member create")
		code, listed = call(t, env, &member, "GET", "/api/monitors", nil)
		wantCode(t, code, 200, listed, "member list")
		is(t, len(elements(listed)), 2, "member list length")
	})
}

func TestFlowMonitorTestRunsOneCheckAndStoresNothing(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		ada := env.EditorSession(t)
		health := healthServer(t)
		test := func(jobType, url string) obj {
			return obj{"project_id": ada.ProjectID, "name": "Try", "job_type": jobType, "url": url, "timeout_ms": 2000}
		}

		code, up := call(t, env, &ada, "POST", "/api/monitors/test", test("http", health+"/health"))
		wantCode(t, code, 200, up, "test up")
		is(t, at(up, "status"), "success", "up status")
		is(t, at(up, "status_code"), 200, "up status_code")
		is(t, at(up, "error"), nil, "up error")
		if !isInteger(at(up, "latency_ms")) {
			t.Errorf("latency_ms: %s", show(up))
		}

		code, down := call(t, env, &ada, "POST", "/api/monitors/test", test("tcp", "127.0.0.1:9"))
		wantCode(t, code, 200, down, "test down")
		is(t, at(down, "status"), "failure", "down status")
		is(t, at(down, "status_code"), nil, "down status_code")
		is(t, at(down, "error"), "Connection refused (os error 111)", "down error")

		is(t, checkResults(t, env, ada.WorkspaceID), int64(0), "check_results")
		is(t, monitorCount(t, env, ada.WorkspaceID), int64(0), "monitors")

		statuses := []int{}
		for range 14 {
			code, _ := call(t, env, &ada, "POST", "/api/monitors/test", test("tcp", "127.0.0.1:9"))
			statuses = append(statuses, code)
		}
		is(t, statuses, []int{200, 200, 200, 200, 200, 200, 200, 200, 200, 200, 200, 200, 200, 429}, "a burst of 15 checks per user, shared with Run check")

		code, problem := call(t, env, &ada, "POST", "/api/monitors/test", test("tcp", "no port"))
		wantCode(t, code, 422, problem, "no port")
		if _, ok := at(problem, "fields", "url").(string); !ok {
			t.Errorf("fields.url: %s", show(problem))
		}

		member := env.MemberSession(t, ada.WorkspaceID)
		code, problem = call(t, env, &member, "POST", "/api/monitors/test", test("tcp", "127.0.0.1:9"))
		wantCode(t, code, 403, problem, "member test")
	})
}

func TestFlowCreateRunsTheFirstCheckAndDetailListsConnections(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		ada := env.EditorSession(t)
		eve := env.EditorSession(t)
		health := healthServer(t)
		adaChannel := create(t, env, &ada, "/api/notifications", hook("Ops hooks"))
		create(t, env, &eve, "/api/notifications", hook("Eve hooks"))

		code, api := call(t, env, &ada, "POST", "/api/monitors", obj{
			"project_id": ada.ProjectID, "name": "API", "job_type": "http", "url": health + "/health", "timeout_ms": 2000,
		})
		wantCode(t, code, 201, api, "create API")
		is(t, at(api, "state"), "up", "state")
		is(t, len(elements(api, "recent")), 1, "recent length")
		is(t, at(api, "recent", 0, "status"), "success", "recent status")
		is(t, at(api, "open_incident_id"), nil, "open_incident_id")
		apiID := str(api, "id")

		adaSlug := slug("ada")
		pageID := create(t, env, &ada, "/api/pages", obj{"project_id": ada.ProjectID, "title": "Ada status", "slug": adaSlug, "monitor_ids": []string{apiID}})
		evePage := create(t, env, &eve, "/api/pages", obj{"project_id": eve.ProjectID, "title": "Eve status", "slug": slug("eve"), "monitor_ids": []string{}})
		exec(t, env, "INSERT INTO page_components (id, page_id, monitor_id, name, created_at) VALUES ($1, $2, $3, 'API', 0)",
			platform.NewID().String(), evePage, apiID)

		code, detail := call(t, env, &ada, "GET", "/api/monitors/"+apiID, nil)
		wantCode(t, code, 200, detail, "detail")
		is(t, at(detail, "alert_channels"), []obj{{"id": adaChannel, "name": "Ops hooks", "provider": "webhook"}}, "alert_channels")
		is(t, at(detail, "alert_channel_count"), 1, "alert_channel_count")
		is(t, at(detail, "status_pages"), []obj{{"id": pageID, "title": "Ada status", "slug": adaSlug}}, "Eve's page is in another workspace")
		is(t, at(detail, "open_incident_id"), nil, "detail open_incident_id")

		member := env.MemberSession(t, ada.WorkspaceID)
		_, seen := call(t, env, &member, "GET", "/api/monitors/"+apiID, nil)
		is(t, at(seen, "alert_channels"), []any{}, "members cannot read channels")
		is(t, at(seen, "alert_channel_count"), 1, "member alert_channel_count")
		is(t, at(seen, "status_pages"), at(detail, "status_pages"), "member status_pages")

		code, worker := call(t, env, &ada, "POST", "/api/monitors", obj{
			"project_id": ada.ProjectID, "name": "Worker", "job_type": "tcp", "url": "127.0.0.1:9", "timeout_ms": 1000, "failure_threshold": 1,
		})
		wantCode(t, code, 201, worker, "create Worker")
		is(t, at(worker, "state"), "down", "Worker state")
		incidents := incidentItems(t, env, &ada)
		is(t, len(incidents), 1, "incidents")
		is(t, at(worker, "open_incident_id"), at(incidents, 0, "id"), "Worker open_incident_id")
		is(t, checkResults(t, env, ada.WorkspaceID), int64(2), "check_results")
	})
}

func TestFlowDetailReportsStateAgeLatencyAndIncidents(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		ada := env.EditorSession(t)
		eve := env.EditorSession(t)
		pin := func(id string, at int64) {
			exec(t, env, "UPDATE monitors SET state_changed_at = $1 WHERE id = $2", at, id)
		}
		stateChangedAt := func(id string) any {
			code, detail := call(t, env, &ada, "GET", "/api/monitors/"+id, nil)
			wantCode(t, code, 200, detail, "detail")
			return at(detail, "state_changed_at")
		}

		code, worker := call(t, env, &ada, "POST", "/api/monitors", obj{
			"project_id": ada.ProjectID, "name": "Worker", "job_type": "tcp", "url": "127.0.0.1:9", "timeout_ms": 1000, "failure_threshold": 2,
		})
		wantCode(t, code, 201, worker, "create Worker")
		is(t, at(worker, "state"), "pending", "one failure is under the threshold")
		is(t, at(worker, "state_changed_at"), at(worker, "created_at"), "state_changed_at at create")
		workerID := str(worker, "id")
		run := "/api/monitors/" + workerID + "/checks"
		active := "/api/monitors/" + workerID + "/active"

		pin(workerID, 1000)
		_, down := call(t, env, &ada, "POST", run, nil)
		is(t, at(down, "state"), "down", "state after second failure")
		isnt(t, at(down, "state_changed_at"), "1970-01-01T00:00:01.000Z", "pending to down moves it")
		is(t, at(down, "consecutive_failures"), 2, "consecutive_failures")
		is(t, at(down, "last_error", "error"), "Connection refused (os error 111)", "last_error")
		is(t, at(down, "latency_24h"), nil, "failures have no answered latency")

		pin(workerID, 2000)
		_, still := call(t, env, &ada, "POST", run, nil)
		is(t, at(still, "state"), "down", "still down")
		is(t, at(still, "state_changed_at"), "1970-01-01T00:00:02.000Z", "down to down keeps it")

		_, paused := call(t, env, &ada, "POST", active, obj{"active": false})
		is(t, at(paused, "active"), false, "paused")
		isnt(t, at(paused, "state_changed_at"), "1970-01-01T00:00:02.000Z", "pausing moves it")
		pin(workerID, 3000)
		call(t, env, &ada, "POST", active, obj{"active": false})
		is(t, stateChangedAt(workerID), "1970-01-01T00:00:03.000Z", "pausing twice keeps it")
		call(t, env, &ada, "POST", active, obj{"active": true})
		isnt(t, stateChangedAt(workerID), "1970-01-01T00:00:03.000Z", "resuming moves it")

		code, api := call(t, env, &ada, "POST", "/api/monitors", obj{
			"project_id": ada.ProjectID, "name": "API", "job_type": "http", "url": "http://127.0.0.1:9/", "active": false,
		})
		wantCode(t, code, 201, api, "create API")
		is(t, at(api, "recent"), nil, "a paused monitor runs no first check")
		is(t, at(api, "latency_24h"), nil, "latency_24h")
		is(t, at(api, "last_error"), nil, "last_error")
		is(t, at(api, "incidents"), []any{}, "incidents")
		apiID := str(api, "id")

		now := platform.Now().Millis()
		type row struct {
			status  string
			latency int64
			error   any
			at      int64
		}
		rows := []row{}
		for n := int64(1); n <= 20; n++ {
			rows = append(rows, row{"success", n * 10, nil, now - n*60_000})
		}
		rows = append(rows,
			row{"degraded", 500, "latency 500ms is above the degraded threshold of 400ms", now - 30*60_000},
			row{"failure", 9_000, "timed out", now - 40*60_000},
			row{"maintenance", 0, nil, now - 50*60_000},
			row{"success", 7_000, nil, now - 25*3_600_000},
		)
		for _, r := range rows {
			exec(t, env, "INSERT INTO check_results (id, monitor_id, status, status_code, latency_ms, error, region, checked_at) "+
				"VALUES ($1, $2, $3, NULL, $4, $5, 'local', $6)",
				platform.NewID().String(), apiID, r.status, r.latency, r.error, r.at)
		}

		insertIncident := func(project platform.ID, n int64) string {
			id := platform.NewID().String()
			status, resolved := "resolved", any(n*1000+500)
			if n == 12 {
				status, resolved = "investigating", nil
			}
			exec(t, env, "INSERT INTO incidents (id, project_id, monitor_id, title, status, impact, auto, started_at, resolved_at, created_at, updated_at) "+
				"VALUES ($1, $2, $3, $4, $5, 'major', 1, $6, $7, $6, $6)",
				id, project.String(), apiID, "Incident "+strconv.FormatInt(n, 10), status, n*1000, resolved)
			return id
		}
		newest := ""
		for n := int64(1); n <= 12; n++ {
			id := insertIncident(ada.ProjectID, n)
			if n == 12 {
				newest = id
			}
		}
		insertIncident(eve.ProjectID, 99)

		code, detail := call(t, env, &ada, "GET", "/api/monitors/"+apiID, nil)
		wantCode(t, code, 200, detail, "API detail")
		is(t, at(detail, "latency_24h"), obj{"p50": 110, "p95": 200, "max": 500},
			"20 successes of 10..200 ms and one degraded 500 ms; the failure, maintenance and 25 h old rows are left out")
		is(t, at(detail, "last_error", "error"), "latency 500ms is above the degraded threshold of 400ms", "last_error")
		is(t, pluck(elements(detail, "incidents"), "title"), []string{
			"Incident 12", "Incident 11", "Incident 10", "Incident 9", "Incident 8",
			"Incident 7", "Incident 6", "Incident 5", "Incident 4", "Incident 3",
		}, "newest 10, and not the incident in Eve's workspace that names the same monitor")
		is(t, at(detail, "incidents", 0), obj{"id": newest, "title": "Incident 12", "status": "investigating", "started_at": "1970-01-01T00:00:12.000Z", "resolved_at": nil}, "newest incident")
		is(t, at(detail, "incidents", 1, "resolved_at"), "1970-01-01T00:00:11.500Z", "resolved_at")

		_, listed := call(t, env, &ada, "GET", "/api/monitors", nil)
		is(t, at(listed, 0, "name"), "API", "first listed")
		is(t, at(listed, 0, "state_changed_at"), at(api, "state_changed_at"), "listed state_changed_at")
		is(t, at(listed, 0, "latency_24h"), nil, "the list stays lean")
	})
}

func TestFlowMonitorURLSecretsStayOutOfIncidentsErrorsDashboardAndAlerts(t *testing.T) {
	const secretURL = "http://127.0.0.1:9/health?token=LEAK2"
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		ada := env.EditorSession(t)
		member := env.MemberSession(t, ada.WorkspaceID)
		hookURL, calls := hookServer(t, "/hook")
		for _, provider := range []string{"webhook", "slack"} {
			create(t, env, &ada, "/api/notifications", obj{
				"name": provider, "provider": provider, "monitor_ids": []string{},
				"config": obj{"url": hookURL + "/hook"},
			})
		}

		code, monitor := call(t, env, &ada, "POST", "/api/monitors", obj{
			"project_id": ada.ProjectID, "name": "Billing API", "job_type": "http",
			"url": secretURL, "timeout_ms": 2000, "failure_threshold": 1,
		})
		wantCode(t, code, 201, monitor, "create")
		is(t, at(monitor, "state"), "down", "state")
		id := str(monitor, "id")
		incidentID := str(monitor, "open_incident_id")
		pageSlug := slug("billing")
		create(t, env, &ada, "/api/pages", obj{"project_id": ada.ProjectID, "title": "Billing", "slug": pageSlug, "published": true, "monitor_ids": []string{id}})

		type surface struct{ name, text string }
		surfaces := []surface{}
		for range 2 {
			body := receive(t, calls, "both channels are notified").body
			kind := "slack text"
			if strings.Contains(body, `"event"`) {
				kind = "webhook payload"
			}
			surfaces = append(surfaces, surface{kind, body})
		}

		detail := "/api/monitors/" + id
		code, editorView := call(t, env, &ada, "GET", detail, nil)
		wantCode(t, code, 200, editorView, "editor detail")
		is(t, at(editorView, "url"), secretURL, "editors keep the full URL")
		surfaces = append(surfaces,
			surface{"editor monitor last_error", show(at(editorView, "last_error"))},
			surface{"editor monitor recent", show(at(editorView, "recent"))})

		code, public := call(t, env, nil, "GET", "/api/public/"+pageSlug, nil)
		wantCode(t, code, 200, public, "public page")
		is(t, len(elements(public, "incidents")), 1, "public incidents")
		surfaces = append(surfaces, surface{"public status page", show(public)})

		for _, view := range []struct {
			name string
			who  *apptest.Session
			uri  string
		}{
			{"member monitor", &member, detail},
			{"member monitor list", &member, "/api/monitors"},
			{"member incident", &member, "/api/incidents/" + incidentID},
			{"member incident list", &member, "/api/incidents"},
			{"member dashboard", &member, "/api/dashboard"},
			{"editor dashboard", &ada, "/api/dashboard"},
			{"editor incident", &ada, "/api/incidents/" + incidentID},
		} {
			code, body := call(t, env, view.who, "GET", view.uri, nil)
			wantCode(t, code, 200, body, view.name)
			surfaces = append(surfaces, surface{view.name, show(body)})
		}

		rows, err := env.App.DB.QueryContext(context.Background(), "SELECT error FROM check_results WHERE monitor_id = $1", id)
		if err != nil {
			t.Fatal(err)
		}
		errors := 0
		for rows.Next() {
			var stored *string
			if err := rows.Scan(&stored); err != nil {
				t.Fatal(err)
			}
			if stored == nil {
				t.Fatal("the failed check stores an error")
			}
			errors++
			surfaces = append(surfaces, surface{"check_results.error", *stored})
		}
		rows.Close()
		is(t, errors, 1, "check_results rows")

		leaks := []string{}
		for _, s := range surfaces {
			if strings.Contains(s.text, "LEAK2") {
				leaks = append(leaks, s.name+": LEAK2")
			}
		}
		is(t, leaks, []string{}, "monitor URL secrets leaked")

		for _, s := range surfaces[:2] {
			if !strings.Contains(s.text, "Billing API") || !strings.Contains(s.text, "http://127.0.0.1:9/health") {
				t.Errorf("%s: %s", s.name, s.text)
			}
		}
		is(t, at(public, "incidents", 0, "updates", 0, "message"), "Automatic checks for Billing API are failing.", "public update")
		_, dashboard := call(t, env, &ada, "GET", "/api/dashboard", nil)
		is(t, at(dashboard, "monitors", "failing", 0, "url"), "http://127.0.0.1:9/health", "dashboard failing url")
	})
}

func TestFlowPublicIncidentsCarryNoInternalIDsOrMonitorNames(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		ada := env.EditorSession(t)
		id := failingMonitor(t, env, &ada, "billing-db-primary")
		pageSlug := slug("billing")
		page := create(t, env, &ada, "/api/pages", obj{"project_id": ada.ProjectID, "title": "Billing", "slug": pageSlug, "published": true, "monitor_ids": []string{id}})
		starts := platform.Now()
		ends := platform.FromMillis(starts.Millis() + 3_600_000)
		create(t, env, &ada, "/api/maintenances", obj{
			"project_id": ada.ProjectID, "title": "Disk swap", "message": "New disks.", "page_id": page,
			"monitor_ids": []string{id}, "starts_at": starts, "ends_at": ends,
		})
		exec(t, env, "UPDATE page_components SET name = $1 WHERE page_id = $2", "Payments", page)
		added := incidentItems(t, env, &ada)
		incidentID := str(added, 0, "id")
		is(t, at(added, 0, "title"), "billing-db-primary is down", "incident title")
		create(t, env, &ada, "/api/incidents/"+incidentID+"/updates", obj{"status": "identified", "message": "A disk is full."})

		code, public := call(t, env, nil, "GET", "/api/public/"+pageSlug, nil)
		wantCode(t, code, 200, public, "public page")
		incident := at(public, "incidents", 0)
		is(t, keys(incident), []string{"auto", "id", "impact", "resolved_at", "started_at", "status", "title", "updates"}, "public incident keys")
		is(t, at(incident, "title"), "Payments is down", "public title")
		is(t, pluck(elements(incident, "updates"), "message"), []string{
			"Automatic checks for Payments are failing.", "A disk is full.",
		}, "public messages")
		lacks(t, show(at(public, "incidents")), "billing-db-primary", "public incidents")
		is(t, keys(at(public, "maintenances", 0)), []string{"active", "ends_at", "id", "message", "repeat", "starts_at", "title"}, "public maintenance keys")
	})
}

func TestFlowRenamedMonitorRenamesItsStatusPageComponent(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		ada := env.EditorSession(t)
		id := failingMonitor(t, env, &ada, "billing.internal.example.com")
		pageSlug := slug("billing")
		create(t, env, &ada, "/api/pages", obj{"project_id": ada.ProjectID, "title": "Billing", "slug": pageSlug, "published": true, "monitor_ids": []string{id}})

		code, body := call(t, env, &ada, "PUT", "/api/monitors/"+id, obj{
			"name": "Billing API", "job_type": "http", "url": "http://127.0.0.1:9/health", "timeout_ms": 2000, "failure_threshold": 1,
		})
		wantCode(t, code, 200, body, "rename monitor")

		code, public := call(t, env, nil, "GET", "/api/public/"+pageSlug, nil)
		wantCode(t, code, 200, public, "public page")
		is(t, at(public, "components", 0, "name"), "Billing API", "component name")
		is(t, at(public, "open_incidents", 0, "title"), "Billing API is down", "open incident title")
		lacks(t, show(public), "billing.internal.example.com", "public page")
	})
}

func publicGet(t *testing.T, env *apptest.Env, uri, peer string) (int, string, any) {
	t.Helper()
	request, err := http.NewRequest(http.MethodGet, env.URL+uri, nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("X-Forwarded-For", peer)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, response.Header.Get("Retry-After"), decode(string(body))
}

func TestFlowPublicPageCountsOnlyItsMonitorsAndLimitsEachAddress(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		env.App.Config.ProxyHops = 1
		ada := env.EditorSession(t)
		health := healthServer(t)
		code, healthy := call(t, env, &ada, "POST", "/api/monitors", obj{
			"project_id": ada.ProjectID, "name": "API", "job_type": "http", "url": health + "/health", "timeout_ms": 3000,
		})
		wantCode(t, code, 201, healthy, "create API")
		failingMonitor(t, env, &ada, "Not on the page")
		pageSlug := slug("status")
		create(t, env, &ada, "/api/pages", obj{"project_id": ada.ProjectID, "title": "Status", "slug": pageSlug, "published": true, "monitor_ids": []any{at(healthy, "id")}})
		uri := "/api/public/" + pageSlug

		code, _, public := publicGet(t, env, uri, "203.0.113.1")
		wantCode(t, code, 200, public, "public page")
		is(t, len(elements(public, "components")), 1, "components")
		is(t, at(public, "components", 0, "name"), "API", "component name")
		is(t, at(public, "components", 0, "uptime_90d"), 1.0, "uptime_90d")
		is(t, at(public, "components", 0, "bars", 89, "total"), 1, "today's bar")
		is(t, at(public, "banner"), "operational", "banner")
		is(t, at(public, "incidents"), []any{}, "incidents")

		passed := 1
		retryAfter := ""
		for {
			code, retry, _ := publicGet(t, env, uri, "203.0.113.1")
			if code == 429 {
				retryAfter = retry
				break
			}
			if code != 200 {
				t.Fatalf("status %d", code)
			}
			passed++
			if passed > 400 {
				t.Fatal("the limit never answered 429")
			}
		}
		if passed < 200 {
			t.Errorf("only %d requests passed", passed)
		}
		is(t, retryAfter, "1", "Retry-After")
		code, _, _ = publicGet(t, env, uri, "203.0.113.2")
		wantCode(t, code, 200, nil, "another address has its own bucket")
	})
}

func TestFlowAgentErrorsAreCutTo1KiBAndAgentCallsAreCapped(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		ada := env.EditorSession(t)
		_, agent := call(t, env, &ada, "POST", "/api/agents", obj{"project_id": ada.ProjectID, "name": "vpc-eu"})
		token := str(agent, "token")
		names := func(count int) []string {
			list := []string{}
			for index := range count {
				list = append(list, "db-"+strconv.Itoa(index))
			}
			return list
		}

		code, problem := agentCall(t, env, "/api/agent/checks", agentChecks(names(101)...), token)
		wantCode(t, code, 422, problem, "101 checks")
		is(t, at(problem, "fields", "checks"), "Send at most 100 checks.", "fields.checks")
		code, registered := agentCall(t, env, "/api/agent/checks", agentChecks(names(1)...), token)
		wantCode(t, code, 200, registered, "1 check")
		id := str(registered, "checks", 0, "monitor_id")

		code, body := agentCall(t, env, "/api/agent/results", obj{
			"monitor_id": id, "status": "failure", "status_code": nil, "latency_ms": 12,
			"error": "a" + strings.Repeat("é", 1000),
		}, token)
		wantCode(t, code, 204, body, "result")
		_, monitor := call(t, env, &ada, "GET", "/api/monitors/"+id, nil)
		stored := str(monitor, "recent", 0, "error")
		is(t, len(stored), 1023, "the cut does not split the last é")
		is(t, stored, "a"+strings.Repeat("é", 511), "stored error")

		code, body = agentCall(t, env, "/api/agent/checks", agentChecks(names(1)...), token)
		wantCode(t, code, 200, body, "third call")
		code, body = agentCall(t, env, "/api/agent/checks", agentChecks(names(1)...), token)
		wantCode(t, code, 429, body, "3 a minute at once")
	})
}

func TestFlowChannelURLsAndSecretsAreSealedMaskedAndKeptOnEdit(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		ada := env.EditorSession(t)
		hookURL, calls := hookServer(t, "/hook/T0-PATH-TOKEN")
		masked := obj{"url_preview": hookURL + "/…", "has_secret": true}

		code, created := call(t, env, &ada, "POST", "/api/notifications", obj{
			"name": "Hooks", "provider": "webhook", "monitor_ids": []string{},
			"config": obj{"url": hookURL + "/hook/T0-PATH-TOKEN", "secret": "topsecret"},
		})
		wantCode(t, code, 201, created, "create")
		is(t, at(created, "config"), masked, "created config")
		id := str(created, "id")

		var stored string
		if err := env.App.DB.QueryRowContext(context.Background(), "SELECT config_json FROM notifications WHERE id = $1", id).Scan(&stored); err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(stored, "v1:") {
			t.Errorf("stored config %q", stored)
		}
		lacks(t, stored, "topsecret", "stored config")
		lacks(t, stored, "T0-PATH-TOKEN", "stored config")

		code, edited := call(t, env, &ada, "PUT", "/api/notifications/"+id, obj{
			"name": "Renamed", "provider": "webhook", "monitor_ids": []string{}, "config": obj{"url": "", "secret": ""},
		})
		wantCode(t, code, 200, edited, "edit")
		is(t, at(edited, "config"), masked, "blank fields keep the saved ones")

		_, listed := call(t, env, &ada, "GET", "/api/notifications", nil)
		is(t, at(listed, 0, "config"), masked, "listed config")
		for _, response := range []any{created, listed, edited} {
			text := show(response)
			lacks(t, text, "topsecret", "response")
			lacks(t, text, "T0-PATH-TOKEN", "response")
		}

		code, tested := call(t, env, &ada, "POST", "/api/notifications/"+id+"/test", nil)
		wantCode(t, code, 200, tested, "test")
		is(t, at(tested, "deliveries", 0, "status"), "sent", "test delivery")
		delivered := receive(t, calls, "signed delivery")
		mac := hmac.New(sha256.New, []byte("topsecret"))
		mac.Write([]byte(delivered.body))
		is(t, delivered.signature, "sha256="+hex.EncodeToString(mac.Sum(nil)), "the kept secret still signs")

		plaintext := `{"url":"` + hookURL + `/hook/T0-PATH-TOKEN","secret":"topsecret"}`
		exec(t, env, "UPDATE notifications SET config_json = $1 WHERE id = $2", plaintext, id)
		_, listed = call(t, env, &ada, "GET", "/api/notifications", nil)
		is(t, at(listed, 0, "config"), obj{"unreadable": true}, "unreadable config")
		_, tested = call(t, env, &ada, "POST", "/api/notifications/"+id+"/test", nil)
		is(t, at(tested, "deliveries", 0, "status"), "failed", "unreadable delivery")
		contains(t, str(tested, "deliveries", 0, "error"), "OWLEE_APP_KEY", "unreadable delivery error")
		code, problem := call(t, env, &ada, "PUT", "/api/notifications/"+id, obj{
			"name": "Hooks", "provider": "webhook", "monitor_ids": []string{}, "config": obj{},
		})
		wantCode(t, code, 422, problem, "nothing to keep")

		refused := create(t, env, &ada, "/api/notifications", obj{
			"name": "Slack", "provider": "slack", "monitor_ids": []string{},
			"config": obj{"url": "http://127.0.0.1:9/services/T9-SLACK-TOKEN"},
		})
		_, tested = call(t, env, &ada, "POST", "/api/notifications/"+refused+"/test", nil)
		is(t, at(tested, "deliveries", 0, "status"), "failed", "refused delivery")
		lacks(t, show(tested), "T9-SLACK-TOKEN", "refused delivery")
	})
}

func TestFlowSilentAgentTakesItsMonitorsDownAfterTheGraceAndRecovers(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		ctx := context.Background()
		ada := env.EditorSession(t)
		create(t, env, &ada, "/api/notifications", hook("Hooks"))
		agentID, token, monitors := agentWithChecks(t, env, &ada, "vpc-eu", "Main DB", "Cache", "Replica")
		if len(monitors) != 3 {
			t.Fatalf("three monitors: %v", monitors)
		}
		main, cache, replica := monitors[0], monitors[1], monitors[2]
		for _, monitor := range monitors {
			agentSuccess(t, env, token, monitor)
		}
		code, body := call(t, env, &ada, "POST", "/api/monitors/"+cache+"/active", obj{"active": false})
		wantCode(t, code, 200, body, "pause Cache")
		pageSlug := slug("data")
		pageID := create(t, env, &ada, "/api/pages", obj{
			"project_id": ada.ProjectID, "title": "Data", "slug": pageSlug, "published": true,
			"monitor_ids": []string{main, replica},
		})
		stopped := platform.Now()
		after := func(ms int64) platform.TimestampMillis { return platform.FromMillis(stopped.Millis() + ms) }
		create(t, env, &ada, "/api/maintenances", obj{
			"project_id": ada.ProjectID, "title": "Replica move", "message": "Moving.",
			"page_id": pageID, "monitor_ids": []string{replica},
			"starts_at": stopped, "ends_at": after(3_600_000),
		})

		longAgo := platform.FromMillis(0)
		reconcile := func(now, watchingSince platform.TimestampMillis) {
			t.Helper()
			if err := status.ReconcileAgents(ctx, env.App, now, watchingSince); err != nil {
				t.Fatal(err)
			}
		}
		states := func() []any {
			list := []any{}
			for _, monitor := range monitors {
				_, detail := call(t, env, &ada, "GET", "/api/monitors/"+monitor, nil)
				list = append(list, []any{at(detail, "state"), at(detail, "agent_offline")})
			}
			return list
		}
		incidents := func() []any {
			list := []any{}
			for _, incident := range incidentItems(t, env, &ada) {
				list = append(list, []any{at(incident, "title"), at(incident, "status")})
			}
			return list
		}
		events := func() []string {
			_, channels := call(t, env, &ada, "GET", "/api/notifications", nil)
			return deliveryEvents(at(channels, 0))
		}
		allUp := []any{[]any{"up", false}, []any{"up", false}, []any{"up", false}}

		reconcile(after(20_000), longAgo)
		is(t, states(), allUp, "one missed heartbeat changes nothing")
		is(t, incidents(), []any{}, "no incidents")
		is(t, events(), []string{}, "no deliveries")

		afterGrace := after(status.AgentGraceMs + 1_000)
		reconcile(afterGrace, afterGrace)
		is(t, states(), allUp, "a server that just started has not watched the agent for the grace time")

		reconcile(afterGrace, longAgo)
		reconcile(afterGrace, longAgo)
		is(t, states(), []any{[]any{"down", true}, []any{"up", false}, []any{"up", false}}, "the paused monitor and the monitor in maintenance stay")
		offline := "Main DB is not checked: agent vpc-eu is offline"
		is(t, incidents(), []any{[]any{offline, "investigating"}}, "a second tick opens no second incident")
		is(t, events(), []string{"monitor.down"}, "down event")
		_, public := call(t, env, nil, "GET", "/api/public/"+pageSlug, nil)
		is(t, at(public, "banner"), "partial_outage", "banner")
		is(t, at(public, "incidents", 0, "title"), "Main DB is not being checked", "public title")
		lacks(t, show(public), "vpc-eu", "public page")

		agentSuccess(t, env, token, main)
		is(t, states(), allUp, "a result ends the offline state")
		is(t, incidents(), []any{[]any{offline, "resolved"}}, "resolved by a result")
		is(t, events(), []string{"monitor.recovered", "monitor.down"}, "recovered event")

		exec(t, env, "UPDATE agents SET last_seen_at = $1 WHERE id = $2", stopped.Millis(), agentID)
		reconcile(afterGrace, longAgo)
		is(t, states()[0], []any{"down", true}, "silent again")
		code, body = agentCall(t, env, "/api/agent/heartbeat", nil, token)
		wantCode(t, code, 204, body, "heartbeat")
		reconcile(platform.Now(), longAgo)
		is(t, states()[0], []any{"pending", false}, "a heartbeat ends the offline state before the next result")
		is(t, incidents(), []any{[]any{offline, "resolved"}, []any{offline, "resolved"}}, "both resolved")
	})
}

func TestFlowEditorRenamesAnAgentInsideTheWorkspace(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		ada := env.EditorSession(t)
		eve := env.EditorSession(t)
		agentID, token, monitors := agentWithChecks(t, env, &ada, "vpc-eu", "Main DB")
		agentWithChecks(t, env, &ada, "vpc-us")
		uri := "/api/agents/" + agentID
		rename := func(name string) obj { return obj{"name": name} }

		code, body := call(t, env, &eve, "PUT", uri, rename("stolen"))
		wantCode(t, code, 404, body, "another workspace")
		code, problem := call(t, env, &ada, "PUT", uri, rename("VPC-US"))
		wantCode(t, code, 422, problem, "a name in use")
		code, problem = call(t, env, &ada, "PUT", uri, rename("  "))
		wantCode(t, code, 422, problem, "a blank name")

		code, renamed := call(t, env, &ada, "PUT", uri, rename(" VPC-EU "))
		wantCode(t, code, 200, renamed, "case change")
		is(t, at(renamed, "name"), "VPC-EU", "a change of case is allowed")
		code, renamed = call(t, env, &ada, "PUT", uri, rename("frankfurt"))
		wantCode(t, code, 200, renamed, "rename")
		is(t, at(renamed, "monitor_count"), 1, "monitor_count")
		_, agents := call(t, env, &ada, "GET", "/api/agents", nil)
		is(t, pluck(elements(agents), "name"), []string{"frankfurt", "vpc-us"}, "names")

		agentSuccess(t, env, token, monitors[0])
		_, monitor := call(t, env, &ada, "GET", "/api/monitors/"+monitors[0], nil)
		is(t, at(monitor, "recent", 0, "region"), "frankfurt", "the token still works")

		member := env.MemberSession(t, ada.WorkspaceID)
		code, body = call(t, env, &member, "PUT", uri, rename("mine"))
		wantCode(t, code, 403, body, "member rename")
	})
}

type echoCall struct{ authorization, trace, body string }

func TestFlowMonitorHeadersAndBodyAreSealedMaskedAndKeptOnEdit(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		ada := env.EditorSession(t)
		calls := make(chan echoCall, 8)
		echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/echo" {
				http.NotFound(w, r)
				return
			}
			body, _ := io.ReadAll(r.Body)
			select {
			case calls <- echoCall{r.Header.Get("Authorization"), r.Header.Get("X-Trace"), string(body)}:
			default:
			}
			_, _ = w.Write([]byte("ok"))
		}))
		t.Cleanup(echo.Close)
		url := echo.URL + "/echo"
		received := func(label string) echoCall {
			t.Helper()
			return receive(t, calls, label)
		}
		monitor := func(extra obj) obj {
			body := obj{
				"project_id": ada.ProjectID, "name": "Billing", "job_type": "http", "url": url,
				"method": "POST", "timeout_ms": 2000, "failure_threshold": 1,
			}
			for key, value := range extra {
				body[key] = value
			}
			return body
		}
		saved := echoCall{"Bearer TOKEN-A", "", "BODY-SECRET"}

		code, created := call(t, env, &ada, "POST", "/api/monitors", monitor(obj{
			"headers": []obj{{"name": "Authorization", "value": "Bearer TOKEN-A"}, {"name": "X-Trace", "value": "trace-1"}},
			"body":    "BODY-SECRET",
		}))
		wantCode(t, code, 201, created, "create")
		is(t, received("first check"), echoCall{"Bearer TOKEN-A", "trace-1", "BODY-SECRET"}, "first check request")
		id := str(created, "id")
		is(t, at(created, "headers"), []obj{{"name": "Authorization", "has_value": true}, {"name": "X-Trace", "has_value": true}}, "created headers")
		is(t, at(created, "has_body"), true, "has_body")
		is(t, at(created, "request_unreadable"), false, "request_unreadable")

		var headersJSON, storedBody string
		if err := env.App.DB.QueryRowContext(context.Background(), "SELECT headers_json, body FROM monitors WHERE id = $1", id).Scan(&headersJSON, &storedBody); err != nil {
			t.Fatal(err)
		}
		for column, stored := range map[string]string{"headers_json": headersJSON, "body": storedBody} {
			if !strings.HasPrefix(stored, "v1:") {
				t.Errorf("%s: %q", column, stored)
			}
			lacks(t, stored, "TOKEN-A", column)
			lacks(t, stored, "BODY-SECRET", column)
		}

		detail := "/api/monitors/" + id
		code, edited := call(t, env, &ada, "PUT", detail, monitor(obj{"headers": []obj{{"name": "authorization"}}, "body": ""}))
		wantCode(t, code, 200, edited, "edit")
		is(t, at(edited, "headers"), []obj{{"name": "authorization", "has_value": true}}, "X-Trace was removed, Authorization kept its value")
		is(t, at(edited, "has_body"), true, "a blank body keeps the saved one")
		_, listed := call(t, env, &ada, "GET", "/api/monitors", nil)
		for _, response := range []any{created, edited, listed} {
			text := show(response)
			lacks(t, text, "TOKEN-A", "response")
			lacks(t, text, "BODY-SECRET", "response")
		}

		code, ran := call(t, env, &ada, "POST", detail+"/checks", nil)
		wantCode(t, code, 200, ran, "run")
		is(t, received("run"), saved, "run request")

		code, tested := call(t, env, &ada, "POST", "/api/monitors/test", monitor(obj{
			"monitor_id": id, "headers": []obj{{"name": "Authorization", "value": ""}},
		}))
		wantCode(t, code, 200, tested, "test")
		is(t, at(tested, "status"), "success", "test status")
		is(t, received("test"), saved, "an unsaved test of an existing monitor uses its saved values")

		elsewhere := "http://collector.example/steal"
		code, problem := call(t, env, &ada, "POST", "/api/monitors/test", monitor(obj{
			"monitor_id": id, "url": elsewhere, "headers": []obj{{"name": "Authorization", "value": ""}},
		}))
		wantCode(t, code, 422, problem, "test elsewhere")
		is(t, at(problem, "fields", "headers"), "Enter a value for the Authorization header.", "saved values never go to another origin")
		code, problem = call(t, env, &ada, "PUT", detail, monitor(obj{"url": elsewhere, "headers": []obj{{"name": "Authorization"}}, "body": ""}))
		wantCode(t, code, 422, problem, "edit elsewhere")
		is(t, at(problem, "fields", "headers"), "Enter a value for the Authorization header.", "edit elsewhere headers")
		code, problem = call(t, env, &ada, "PUT", detail, monitor(obj{
			"url": elsewhere, "headers": []obj{{"name": "Authorization", "value": "Bearer NEW"}}, "body": "",
		}))
		wantCode(t, code, 422, problem, "edit elsewhere with a new header")
		is(t, at(problem, "fields", "body"), "Enter the body again, or remove it. The URL now points to another site.", "edit elsewhere body")
		code, problem = call(t, env, &ada, "POST", "/api/monitors/test", monitor(obj{"headers": []obj{{"name": "Authorization"}}}))
		wantCode(t, code, 422, problem, "test without a saved monitor")
		is(t, at(problem, "fields", "headers"), "Enter a value for the Authorization header.", "test without a saved monitor headers")

		code, cleared := call(t, env, &ada, "PUT", detail, monitor(obj{"headers": []obj{}, "clear_body": true}))
		wantCode(t, code, 200, cleared, "clear")
		is(t, at(cleared, "headers"), []any{}, "cleared headers")
		is(t, at(cleared, "has_body"), false, "cleared body")
		call(t, env, &ada, "POST", detail+"/checks", nil)
		is(t, received("run after clear"), echoCall{}, "run after clear request")

		code, problem = call(t, env, &ada, "POST", "/api/monitors", monitor(obj{"url": "https://ops:hunter2@example.com/health"}))
		wantCode(t, code, 422, problem, "credentials in the URL")
		is(t, at(problem, "fields", "url"), "Remove the user name and password from the URL. Send them in an Authorization header instead.", "fields.url")

		exec(t, env, "UPDATE monitors SET headers_json = $1 WHERE id = $2", `[{"name":"Authorization","value":"Bearer TOKEN-A"}]`, id)
		code, broken := call(t, env, &ada, "POST", detail+"/checks", nil)
		wantCode(t, code, 200, broken, "run unreadable")
		is(t, at(broken, "request_unreadable"), true, "request_unreadable")
		is(t, at(broken, "headers"), []any{}, "unreadable headers")
		is(t, at(broken, "state"), "down", "unreadable state")
		contains(t, str(broken, "recent", 0, "error"), "OWLEE_APP_KEY", "unreadable error")
		select {
		case sent := <-calls:
			t.Errorf("an unreadable request is never sent: %+v", sent)
		default:
		}
	})
}

func walk(t *testing.T, env *apptest.Env, who *apptest.Session, uri, cursor string) []string {
	t.Helper()
	ids := []string{}
	for range 100 {
		code, page := call(t, env, who, "GET", uri+"&cursor="+cursor, nil)
		if code != 200 {
			t.Fatalf("%s: %d %s", uri, code, show(page))
		}
		list := elements(page, "items")
		ids = append(ids, pluck(list, "id")...)
		next, ok := at(page, "next_cursor").(string)
		if !ok {
			return ids
		}
		if len(list) == 0 {
			t.Fatalf("%s: an empty page with a cursor", uri)
		}
		cursor = next
	}
	t.Fatalf("%s: more than 100 pages", uri)
	return nil
}

func incidentIDs(t *testing.T, env *apptest.Env, project platform.ID, filter string) []string {
	t.Helper()
	rows, err := env.App.DB.QueryContext(context.Background(),
		"SELECT id FROM incidents WHERE project_id = $1 "+filter+" ORDER BY started_at DESC, id DESC", project.String())
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return ids
}

func TestFlowIncidentListsPageByCursor(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		ada := env.EditorSession(t)
		stranger := env.EditorSession(t)
		pageSlug := "paging-" + platform.NewID().String()
		pageID := create(t, env, &ada, "/api/pages", obj{"project_id": ada.ProjectID, "title": "Paging", "slug": pageSlug, "published": true, "monitor_ids": []string{}})
		for index := range 22 {
			title := "API slow"
			if index%2 == 0 {
				title = "DB outage"
			}
			state := "investigating"
			if index%4 == 0 && index > 0 {
				state = "resolved"
			}
			impact := "minor"
			if index == 0 {
				impact = "major"
			}
			create(t, env, &ada, "/api/incidents", obj{
				"project_id": ada.ProjectID, "title": title + " " + strconv.Itoa(index),
				"status": state, "impact": impact, "message": "Looking", "page_id": pageID,
			})
		}
		exec(t, env, "UPDATE incidents SET started_at = 1 WHERE title = $1 AND project_id = $2", "DB outage 0", ada.ProjectID.String())
		create(t, env, &stranger, "/api/incidents", obj{
			"project_id": stranger.ProjectID, "title": "DB outage elsewhere", "status": "investigating", "impact": "minor", "message": "Theirs",
		})

		all := incidentIDs(t, env, ada.ProjectID, "")
		is(t, len(all), 22, "all")
		is(t, walk(t, env, &ada, "/api/incidents?limit=5", ""), all, "walk all")
		db := incidentIDs(t, env, ada.ProjectID, "AND title LIKE 'DB%'")
		is(t, len(db), 11, "db")
		is(t, walk(t, env, &ada, "/api/incidents?q=db&limit=4", ""), db, "walk q=db")
		resolved := incidentIDs(t, env, ada.ProjectID, "AND status = 'resolved'")
		is(t, len(resolved), 5, "resolved")
		is(t, walk(t, env, &ada, "/api/incidents?status=resolved&q=outage&limit=2", ""), resolved, "walk resolved outage")

		code, public := call(t, env, nil, "GET", "/api/public/"+pageSlug, nil)
		wantCode(t, code, 200, public, "public page")
		is(t, at(public, "banner"), "partial_outage", "banner")
		open := elements(public, "open_incidents")
		is(t, len(open), 17, "open incidents")
		if len(all) > 0 {
			is(t, at(open, -1, "id"), all[len(all)-1], "the oldest open incident is last")
		}
		history := pluck(elements(public, "incidents"), "id")
		is(t, len(history), 20, "history")
		cursor := str(public, "incidents_next_cursor")
		if cursor == "" {
			t.Fatalf("no incidents_next_cursor: %s", show(public))
		}
		history = append(history, walk(t, env, nil, "/api/public/"+pageSlug+"/incidents?limit=1", cursor)...)
		is(t, history, all, "Older incidents continue where the page stopped")

		for _, request := range []struct {
			uri string
			who *apptest.Session
		}{
			{"/api/incidents?cursor=bm9wZQ", &ada},
			{"/api/incidents?cursor=%27%20OR%201%3D1", &ada},
			{"/api/incidents?limit=many", &ada},
			{"/api/public/" + pageSlug + "/incidents?cursor=e30", nil},
		} {
			code, body := call(t, env, request.who, "GET", request.uri, nil)
			wantCode(t, code, 400, body, request.uri)
		}
	})
}

func TestFlowMonitorTestRefusesTheCloudMetadataAddress(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		ada := env.EditorSession(t)
		for jobType, url := range map[string]string{"tcp": "169.254.169.254:80", "http": "http://169.254.169.254/latest/meta-data/"} {
			code, tested := call(t, env, &ada, "POST", "/api/monitors/test", obj{"project_id": ada.ProjectID, "name": "Try", "job_type": jobType, "url": url, "timeout_ms": 2000})
			wantCode(t, code, 200, tested, jobType)
			is(t, at(tested, "status"), "failure", jobType+" status")
			message, _ := at(tested, "error").(string)
			if !strings.HasSuffix(message, "the address 169.254.169.254 is not allowed for monitors") {
				t.Errorf("%s error: %s", jobType, show(tested))
			}
		}
	})
}
