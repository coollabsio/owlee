package flow

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coollabsio/owlee/conformance/harness"
)

const agentGrace = 120 * time.Second

func TestAgentRegistersItsOwnChecksAndReportsOutcomes(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	ada := s.Owner()
	agent := ada.Post("/api/agents", map[string]any{"project_id": ada.Project, "name": "vpc-eu"}).
		Expect(201).Eq("online", false)
	token, agentID := agent.Str("token"), agent.Str("id")
	as := ada.WithBearer

	as("wrong").Post("/api/agent/checks", agentChecks("Main DB")).Expect(401)
	registered := as(token).Post("/api/agent/checks", agentChecks("Main DB", "Replica")).Expect(200)
	id, replica := registered.Str("checks.0.monitor_id"), registered.Str("checks.1.monitor_id")
	as(token).Post("/api/agent/checks", agentChecks("Main DB")).Expect(200).
		Eq("checks", []any{map[string]any{"name": "Main DB", "monitor_id": id}})

	monitors := ada.Get("/api/monitors").Expect(200)
	if n := monitors.Len(""); n != 2 {
		t.Fatalf("%d monitors", n)
	}
	byID := map[string]any{}
	for _, m := range monitors.At("").([]any) {
		byID[harness.At(m, "id").(string)] = m
	}
	if harness.At(byID[id], "check_type") != "postgres" || harness.At(byID[id], "agent_id") != agentID {
		t.Fatalf("main: %s", harness.Show(byID[id]))
	}
	if harness.At(byID[replica], "active") != false {
		t.Fatalf("a check removed from the config is paused: %s", harness.Show(byID[replica]))
	}

	outcome := map[string]any{
		"monitor_id": id, "status": "failure", "status_code": nil, "latency_ms": 12,
		"error": "password authentication failed",
	}
	as(token).Post("/api/agent/results", outcome).Expect(204)
	ada.Get("/api/monitors/"+id).Expect(200).Eq("state", "down").
		Eq("recent.0.error", "password authentication failed").Eq("recent.0.region", "vpc-eu")
	if n := ada.Get("/api/incidents").Expect(200).Len("items"); n != 1 {
		t.Fatalf("%d incidents", n)
	}

	ada.Post("/api/monitors/"+id+"/checks", nil).Expect(409)
	ada.Put("/api/monitors/"+id, map[string]any{"name": "x", "job_type": "tcp", "url": "evil.internal:22"}).Expect(409)

	other := ada.Post("/api/agents", map[string]any{"project_id": ada.Project, "name": "vpc-us"}).Expect(201)
	as(other.Str("token")).Post("/api/agent/results", outcome).Expect(403)

	ada.Get("/api/agents").Expect(200).
		Eq("0.name", "vpc-eu").Eq("0.online", true).Eq("0.monitor_count", 2).Missing("0.token")

	fresh := ada.Post("/api/agents/"+agentID+"/token", nil).Expect(200).Str("token")
	if fresh == token {
		t.Fatal("the rotated token is the old one")
	}
	as(token).Post("/api/agent/checks", agentChecks("Main DB")).Expect(401)
	as(fresh).Post("/api/agent/checks", agentChecks("Main DB", "Replica")).Expect(200)
	ada.Delete("/api/agents/" + agentID).Expect(409)
}

func TestAgentErrorsAreCutTo1KiBAndAgentCallsAreCapped(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	ada := s.Owner()
	token := ada.Post("/api/agents", map[string]any{"project_id": ada.Project, "name": "vpc-eu"}).Expect(201).Str("token")
	agent := ada.WithBearer(token)
	many := make([]string, 101)
	for i := range many {
		many[i] = fmt.Sprintf("db-%d", i)
	}
	agent.Post("/api/agent/checks", agentChecks(many...)).Expect(422).Eq("fields.checks", "Send at most 100 checks.")
	id := agent.Post("/api/agent/checks", agentChecks("db-0")).Expect(200).Str("checks.0.monitor_id")

	agent.Post("/api/agent/results", map[string]any{
		"monitor_id": id, "status": "failure", "status_code": nil, "latency_ms": 12,
		"error": "a" + strings.Repeat("é", 1000),
	}).Expect(204)
	stored := ada.Get("/api/monitors/" + id).Expect(200).Str("recent.0.error")
	if want := "a" + strings.Repeat("é", 511); stored != want || len(stored) != 1023 {
		t.Fatalf("the cut must not split the last é: %d bytes", len(stored))
	}

	agent.Post("/api/agent/checks", agentChecks("db-0")).Expect(200)
	agent.Post("/api/agent/checks", agentChecks("db-0")).Problem(429, "too_many_requests")
}

func TestEditorRenamesAnAgentInsideTheWorkspace(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	ada := s.Owner()
	eve := s.Editor()
	agentID, token, monitors := agentWithChecks(t, ada, "vpc-eu", "Main DB")
	agentWithChecks(t, ada, "vpc-us")
	path := "/api/agents/" + agentID
	rename := func(name string) map[string]any { return map[string]any{"name": name} }

	eve.Put(path, rename("stolen")).Expect(404)
	ada.Put(path, rename("VPC-US")).Expect(422)
	ada.Put(path, rename("  ")).Expect(422)
	ada.Put(path, rename(" VPC-EU ")).Expect(200).Eq("name", "VPC-EU")
	ada.Put(path, rename("frankfurt")).Expect(200).Eq("monitor_count", 1)
	eqStrings(t, "agent names", strs(t, ada.Get("/api/agents").Expect(200), "", "name"), []string{"frankfurt", "vpc-us"})

	agentSuccess(ada, token, monitors[0])
	ada.Get("/api/monitors/"+monitors[0]).Expect(200).Eq("recent.0.region", "frankfurt")
	s.Member(ada).Put(path, rename("mine")).Expect(403)
}

func TestSilentAgentTakesItsMonitorsDownAfterTheGraceAndRecovers(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("waits for the server to watch agents for the 120 s grace time")
	}
	started := time.Now()
	s := harness.Start(t)
	ada := s.Owner()
	create(t, ada, "/api/notifications", hook("Hooks", "http://127.0.0.1:9/hook"))
	_, token, monitors := agentWithChecks(t, ada, "vpc-eu", "Main DB", "Cache", "Replica")
	main, cache, replica := monitors[0], monitors[1], monitors[2]
	for _, m := range monitors {
		agentSuccess(ada, token, m)
	}
	ada.Post("/api/monitors/"+cache+"/active", map[string]any{"active": false}).Expect(200)
	pageID := create(t, ada, "/api/pages", map[string]any{
		"project_id": ada.Project, "title": "Data", "slug": "data", "published": true,
		"monitor_ids": []string{main, replica},
	})
	stopped := nowMS()
	create(t, ada, "/api/maintenances", map[string]any{
		"project_id": ada.Project, "title": "Replica move", "message": "Moving.", "page_id": pageID,
		"monitor_ids": []string{replica}, "starts_at": iso(stopped), "ends_at": iso(stopped + 3_600_000),
	})

	states := func() string {
		var out []string
		for _, m := range []string{main, cache, replica} {
			d := ada.Get("/api/monitors/" + m).Expect(200)
			out = append(out, fmt.Sprintf("%s/%v", d.Str("state"), d.At("agent_offline")))
		}
		return strings.Join(out, " ")
	}
	incidents := func() string {
		r := ada.Get("/api/incidents").Expect(200)
		titles, statuses := strs(t, r, "items", "title"), strs(t, r, "items", "status")
		var out []string
		for i := range titles {
			out = append(out, titles[i]+"="+statuses[i])
		}
		return strings.Join(out, "; ")
	}
	events := func() string {
		return strings.Join(strs(t, ada.Get("/api/notifications").Expect(200), "0.deliveries", "event"), " ")
	}
	expect := func(what, got, want string) {
		t.Helper()
		if got != want {
			t.Fatalf("%s: got %q, want %q", what, got, want)
		}
	}
	const allUp = "up/false up/false up/false"

	// hook: sql backdates the agent's last contact; hook: wait for scheduler ticks.
	s.Exec("UPDATE agents SET last_seen_at = 0")
	time.Sleep(2500 * time.Millisecond)
	expect("a server that just started has not watched the agent for the grace time", states(), allUp)
	expect("incidents", incidents(), "")
	expect("events", events(), "")

	// hook: wait until the server process has watched agents for the whole grace time.
	time.Sleep(time.Until(started.Add(agentGrace)))
	eventually(t, 10*time.Second, "the silent agent's monitor goes down", func() bool {
		return strings.HasPrefix(states(), "down/true")
	})
	time.Sleep(2500 * time.Millisecond)
	expect("the paused monitor and the monitor in maintenance stay", states(), "down/true up/false up/false")
	offline := "Main DB is not checked: agent vpc-eu is offline"
	expect("a second tick opens no second incident", incidents(), offline+"=investigating")
	expect("events", events(), "monitor.down")
	public := s.Anon().Get("/api/public/data").Expect(200).Eq("banner", "partial_outage").
		Eq("incidents.0.title", "Main DB is not being checked")
	if strings.Contains(public.Text(), "vpc-eu") {
		t.Fatalf("the agent name leaked: %s", public.Text())
	}

	agentSuccess(ada, token, main)
	expect("a result ends the offline state", states(), allUp)
	expect("incidents", incidents(), offline+"=resolved")
	expect("events", events(), "monitor.recovered monitor.down")

	// hook: sql silences the agent again.
	s.Exec("UPDATE agents SET last_seen_at = $1", stopped)
	eventually(t, 10*time.Second, "silent again", func() bool { return strings.HasPrefix(states(), "down/true") })
	ada.WithBearer(token).Send(harness.Req{Method: "POST", Path: "/api/agent/heartbeat"}).Expect(204)
	eventually(t, 10*time.Second, "a heartbeat ends the offline state before the next result", func() bool {
		return strings.HasPrefix(states(), "pending/false")
	})
	expect("incidents", incidents(), offline+"=resolved; "+offline+"=resolved")
}

// agentRequest sends body with exactly the headers of an agent request.
func agentRequest(c *harness.Client, token, path, body string) *harness.Response {
	header := map[string]string{
		"Authorization": "Bearer " + token,
		"Accept":        "*/*",
		"User-Agent":    "Owlee-Agent/0.1.0",
	}
	if body != "" {
		header["Content-Type"] = "application/json"
	}
	r := harness.Req{Method: "POST", Path: path, Header: header, NoAuth: true}
	if body != "" {
		r.Body = body
	}
	return c.Send(r)
}

func TestAgentProtocolAcceptsTheExactAgentRequests(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	ada := s.Owner()
	agent := ada.Post("/api/agents", map[string]any{"project_id": ada.Project, "name": "vpc-eu"}).Expect(201)
	token := agent.Str("token")
	anon := s.Anon()

	unauthorized := map[string]any{
		"type": "https://owlee.io/problems/unauthorized", "title": "Unauthorized", "status": 401,
		"code": "unauthorized", "detail": "Sign in to continue.",
	}
	register := `{"checks":[{"check_type":"http","failure_threshold":3,"interval_seconds":60,"name":"API","target":"http://127.0.0.1:18777/health","timeout_ms":10000},{"check_type":"tcp","failure_threshold":1,"interval_seconds":30,"name":"Main DB","target":"127.0.0.1:9","timeout_ms":10000}]}`
	agentRequest(anon, "wrong", "/api/agent/checks", register).Expect(401).Eq("", unauthorized)
	agentRequest(anon, "wrong", "/api/agent/heartbeat", "").Expect(401).Eq("", unauthorized)
	anon.Post("/api/agent/heartbeat", nil).Expect(401).Eq("", unauthorized)

	registered := agentRequest(anon, token, "/api/agent/checks", register).Expect(200)
	if ct := registered.Header.Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type %q", ct)
	}
	apiID, dbID := registered.Str("checks.0.monitor_id"), registered.Str("checks.1.monitor_id")
	registered.Eq("", map[string]any{"checks": []any{
		map[string]any{"monitor_id": apiID, "name": "API"},
		map[string]any{"monitor_id": dbID, "name": "Main DB"},
	}})
	ada.Get("/api/monitors/"+apiID).Expect(200).Eq("name", "API").Eq("job_type", "http").Eq("check_type", "http").
		Eq("url", "http://127.0.0.1:18777/health").Eq("interval_seconds", 60).Eq("timeout_ms", 10000).
		Eq("failure_threshold", 3).Eq("agent_id", agent.Str("id")).Eq("state", "pending")
	ada.Get("/api/monitors/"+dbID).Expect(200).Eq("name", "Main DB").Eq("job_type", "tcp").Eq("check_type", "tcp").
		Eq("url", "127.0.0.1:9").Eq("interval_seconds", 30).Eq("failure_threshold", 1)

	beat := agentRequest(anon, token, "/api/agent/heartbeat", "").Expect(204)
	if len(beat.Body) != 0 {
		t.Fatalf("heartbeat body %q", beat.Body)
	}

	failure := `{"error":"Connection refused (os error 111)","latency_ms":0,"monitor_id":"` + dbID + `","status":"failure","status_code":null}`
	success := `{"error":null,"latency_ms":2,"monitor_id":"` + apiID + `","status":"success","status_code":200}`
	for _, body := range []string{failure, success} {
		if r := agentRequest(anon, token, "/api/agent/results", body).Expect(204); len(r.Body) != 0 {
			t.Fatalf("results body %q", r.Body)
		}
	}
	ada.Get("/api/monitors/"+apiID).Expect(200).Eq("state", "up").
		Eq("recent.0.status", "success").Eq("recent.0.status_code", 200).Eq("recent.0.latency_ms", 2).
		Eq("recent.0.error", nil).Eq("recent.0.region", "vpc-eu")
	ada.Get("/api/monitors/"+dbID).Expect(200).Eq("state", "down").
		Eq("recent.0.status", "failure").Eq("recent.0.error", "Connection refused (os error 111)").
		Eq("recent.0.region", "vpc-eu")
	ada.Get("/api/agents").Expect(200).Eq("0.online", true).Eq("0.monitor_count", 2)

	other := ada.Post("/api/agents", map[string]any{"project_id": ada.Project, "name": "vpc-us"}).Expect(201).Str("token")
	agentRequest(anon, other, "/api/agent/results", success).Expect(403).Eq("", map[string]any{
		"type": "https://owlee.io/problems/forbidden", "title": "Forbidden", "status": 403,
		"code": "forbidden", "detail": "This monitor does not belong to this agent.",
	})
	agentRequest(anon, token, "/api/agent/results", strings.Replace(success, apiID, newID(), 1)).Expect(404).Eq("", map[string]any{
		"type": "https://owlee.io/problems/not-found", "title": "Not found", "status": 404,
		"code": "not_found", "detail": "That resource does not exist.",
	})
	agentRequest(anon, token, "/api/agent/checks",
		`{"checks":[{"check_type":"tcp","failure_threshold":1,"interval_seconds":30,"name":"a","target":"a:1","timeout_ms":10000},{"check_type":"tcp","failure_threshold":1,"interval_seconds":30,"name":"a","target":"a:1","timeout_ms":10000}]}`).
		Expect(422).Eq("", map[string]any{
		"type": "https://owlee.io/problems/validation-failed", "title": "Validation failed", "status": 422,
		"code": "validation_failed", "detail": "One or more fields are invalid.",
		"fields": map[string]any{"checks": `Check "a" is listed twice.`},
	})
	agentRequest(anon, token, "/api/agent/checks", register).Expect(200)
	limited := agentRequest(anon, token, "/api/agent/checks", register).Expect(429).Eq("", map[string]any{
		"type": "https://owlee.io/problems/too-many-requests", "title": "Too many requests", "status": 429,
		"code": "too_many_requests", "detail": "Slow down and try again.",
	})
	// The bucket refills while the earlier calls run, so a slow run waits less.
	if got, err := strconv.Atoi(limited.Header.Get("Retry-After")); err != nil || got < 1 || got > 10 {
		t.Fatalf("Retry-After %q, want 1 to 10", limited.Header.Get("Retry-After"))
	}
}

// agentEnv is the environment of an `owlee agent` process.
func agentEnv(server, token string, checks ...map[string]string) []string {
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"OWLEE_AGENT_SERVER=" + server,
		"OWLEE_AGENT_TOKEN=" + token,
		"OWLEE_CONNECTIVITY_TARGETS=off",
		"OWLEE_LOG=warn",
	}
	for i, check := range checks {
		for k, v := range check {
			env = append(env, fmt.Sprintf("OWLEE_AGENT_CHECK_%d_%s=%s", i+1, k, v))
		}
	}
	return env
}

func TestAgentCLIRegistersItsChecksAndReportsResults(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	ada := s.Owner()
	agent := ada.Post("/api/agents", map[string]any{"project_id": ada.Project, "name": "vpc-eu"}).Expect(201)
	target := newRecorder(t, 200, "ok")

	// hook: cli `owlee agent` runs until interrupted, so the test starts and stops it itself.
	cmd := exec.Command(harness.Bin(t), "agent")
	cmd.Env = agentEnv(s.URL, agent.Str("token"),
		map[string]string{"NAME": "API", "TYPE": "http", "TARGET": target.URL + "/health", "BODY_CONTAINS": "ok"},
		map[string]string{"NAME": "Main DB", "TYPE": "tcp", "TARGET": "127.0.0.1:9", "FAILURE_THRESHOLD": "1", "INTERVAL": "30"},
	)
	cmd.Dir = t.TempDir()
	var output strings.Builder
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	stopped := false
	t.Cleanup(func() {
		if !stopped {
			_ = cmd.Process.Kill()
			<-done
		}
	})

	probe := target.next(t)
	if probe.Path != "/health" || !strings.HasPrefix(probe.Header.Get("User-Agent"), "Owlee/") {
		t.Fatalf("probe %+v", probe)
	}
	var api, db string
	eventually(t, 10*time.Second, "both checks report", func() bool {
		list := ada.Get("/api/monitors").Expect(200)
		names, ids := strs(t, list, "", "name"), strs(t, list, "", "id")
		for i := range names {
			switch names[i] {
			case "API":
				api = ids[i]
			case "Main DB":
				db = ids[i]
			}
		}
		if api == "" || db == "" {
			return false
		}
		return ada.Get("/api/monitors/"+api).At("state") == "up" && ada.Get("/api/monitors/"+db).At("state") == "down"
	})
	ada.Get("/api/monitors/"+api).Expect(200).Eq("agent_id", agent.Str("id")).Eq("check_type", "http").
		Eq("url", target.URL+"/health").Eq("interval_seconds", 60).Eq("timeout_ms", 10000).Eq("failure_threshold", 3).
		Eq("recent.0.status", "success").Eq("recent.0.status_code", 200).Eq("recent.0.region", "vpc-eu")
	ada.Get("/api/monitors/"+db).Expect(200).Eq("check_type", "tcp").Eq("interval_seconds", 30).
		Eq("recent.0.status", "failure").Eq("recent.0.error", "Connection refused (os error 111)").Eq("recent.0.region", "vpc-eu")
	ada.Get("/api/agents").Expect(200).Eq("0.online", true).Eq("0.monitor_count", 2)

	_ = cmd.Process.Signal(os.Interrupt)
	select {
	case err := <-done:
		stopped = true
		if err != nil {
			t.Fatalf("the agent did not exit cleanly on interrupt: %v\n%s", err, output.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("the agent ignored the interrupt\n%s", output.String())
	}
}

func TestAgentCLIStopsWhenTheServerRejectsItsToken(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	// hook: cli a rejected token ends `owlee agent` without retrying.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, harness.Bin(t), "agent")
	cmd.Env = agentEnv(s.URL, "wrong", map[string]string{"NAME": "API", "TYPE": "tcp", "TARGET": "127.0.0.1:9"})
	cmd.Dir = t.TempDir()
	out, err := cmd.CombinedOutput()
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() == 0 {
		t.Fatalf("exit: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "the server rejected the agent token; regenerate it in the dashboard") {
		t.Fatalf("output:\n%s", out)
	}
}
