package flow

import (
	"fmt"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
)

func newID() string {
	h := harness.RandomHex(16)
	return h[:8] + "-" + h[8:12] + "-7" + h[13:16] + "-8" + h[17:20] + "-" + h[20:]
}

func TestMonitorTestRunsOneCheckAndStoresNothing(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	ada := s.Owner()
	address := healthServer(t)
	try := func(jobType, url string) map[string]any {
		return map[string]any{"project_id": ada.Project, "name": "Try", "job_type": jobType, "url": url, "timeout_ms": 2000}
	}

	up := ada.Post("/api/monitors/test", try("http", "http://"+address+"/health")).Expect(200).
		Eq("status", "success").Eq("status_code", 200).Eq("error", nil)
	up.Num("latency_ms")
	ada.Post("/api/monitors/test", try("tcp", "127.0.0.1:9")).Expect(200).
		Eq("status", "failure").Eq("status_code", nil).Eq("error", "Connection refused (os error 111)")

	// hook: sql proves nothing was stored.
	if a, b := count(t, s, "check_results"), count(t, s, "monitors"); a != 0 || b != 0 {
		t.Fatalf("check_results=%d monitors=%d", a, b)
	}

	var statuses []int
	for range 14 {
		statuses = append(statuses, ada.Post("/api/monitors/test", try("tcp", "127.0.0.1:9")).Status)
	}
	want := fmt.Sprint(append([]int{200, 200, 200, 200, 200, 200, 200, 200, 200, 200, 200, 200, 200}, 429))
	if fmt.Sprint(statuses) != want {
		t.Fatalf("a burst of 15 checks per user: %v, want %v", statuses, want)
	}

	ada.Post("/api/monitors/test", try("tcp", "no port")).Expect(422).Str("fields.url")
	s.Member(ada).Post("/api/monitors/test", try("tcp", "127.0.0.1:9")).Expect(403)
}

func TestCreateRunsTheFirstCheckAndDetailListsConnections(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	ada := s.Owner()
	eve := s.Editor()
	address := healthServer(t)
	adaChannel := create(t, ada, "/api/notifications", hook("Ops hooks", "http://127.0.0.1:9/hook"))
	create(t, eve, "/api/notifications", hook("Eve hooks", "http://127.0.0.1:9/hook"))

	api := ada.Post("/api/monitors", map[string]any{
		"project_id": ada.Project, "name": "API", "job_type": "http",
		"url": "http://" + address + "/health", "timeout_ms": 2000,
	}).Expect(201).Eq("state", "up").Eq("recent.0.status", "success").Eq("open_incident_id", nil)
	if n := api.Len("recent"); n != 1 {
		t.Fatalf("%d recent", n)
	}
	apiID := api.Str("id")

	pageID := create(t, ada, "/api/pages", map[string]any{
		"project_id": ada.Project, "title": "Ada status", "slug": "ada", "monitor_ids": []string{apiID},
	})
	evePage := create(t, eve, "/api/pages", map[string]any{
		"project_id": eve.Project, "title": "Eve status", "slug": "eve", "monitor_ids": []any{},
	})
	// hook: sql links Ada's monitor into Eve's page, which the API refuses to do.
	s.Exec("INSERT INTO page_components (id, page_id, monitor_id, name, created_at) VALUES ($1, $2, $3, 'API', 0)",
		newID(), evePage, apiID)

	pages := []any{map[string]any{"id": pageID, "title": "Ada status", "slug": "ada"}}
	ada.Get("/api/monitors/"+apiID).Expect(200).
		Eq("alert_channels", []any{map[string]any{"id": adaChannel, "name": "Ops hooks", "provider": "webhook"}}).
		Eq("alert_channel_count", 1).
		Eq("status_pages", pages).
		Eq("open_incident_id", nil)
	s.Member(ada).Get("/api/monitors/"+apiID).Expect(200).
		Eq("alert_channels", []any{}).Eq("alert_channel_count", 1).Eq("status_pages", pages)

	worker := ada.Post("/api/monitors", map[string]any{
		"project_id": ada.Project, "name": "Worker", "job_type": "tcp", "url": "127.0.0.1:9",
		"timeout_ms": 1000, "failure_threshold": 1,
	}).Expect(201).Eq("state", "down")
	incidents := ada.Get("/api/incidents").Expect(200)
	if n := incidents.Len("items"); n != 1 {
		t.Fatalf("%d incidents", n)
	}
	worker.Eq("open_incident_id", incidents.Str("items.0.id"))
	if n := count(t, s, "check_results"); n != 2 {
		t.Fatalf("%d check results", n)
	}
}

func TestDetailReportsStateAgeLatencyAndIncidents(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	ada := s.Editor()
	eve := s.Editor()
	// hook: sql pins state_changed_at so the test can see whether a step moves it.
	pin := func(id string, at int64) {
		s.Exec("UPDATE monitors SET state_changed_at = $1 WHERE id = $2", at, id)
	}
	stateChangedAt := func(id string) any {
		return ada.Get("/api/monitors/" + id).Expect(200).At("state_changed_at")
	}

	worker := ada.Post("/api/monitors", map[string]any{
		"project_id": ada.Project, "name": "Worker", "job_type": "tcp", "url": "127.0.0.1:9",
		"timeout_ms": 1000, "failure_threshold": 2,
	}).Expect(201).Eq("state", "pending")
	worker.Eq("state_changed_at", worker.Str("created_at"))
	workerID := worker.Str("id")
	run := "/api/monitors/" + workerID + "/checks"
	active := "/api/monitors/" + workerID + "/active"

	pin(workerID, 1000)
	down := ada.Post(run, nil).Expect(200).Eq("state", "down").Eq("consecutive_failures", 2).
		Eq("last_error.error", "Connection refused (os error 111)").Eq("latency_24h", nil)
	if down.At("state_changed_at") == "1970-01-01T00:00:01.000Z" {
		t.Fatal("pending to down moves state_changed_at")
	}
	pin(workerID, 2000)
	ada.Post(run, nil).Expect(200).Eq("state", "down").Eq("state_changed_at", "1970-01-01T00:00:02.000Z")

	paused := ada.Post(active, map[string]any{"active": false}).Expect(200).Eq("active", false)
	if paused.At("state_changed_at") == "1970-01-01T00:00:02.000Z" {
		t.Fatal("pausing moves state_changed_at")
	}
	pin(workerID, 3000)
	ada.Post(active, map[string]any{"active": false}).Expect(200)
	if got := stateChangedAt(workerID); got != "1970-01-01T00:00:03.000Z" {
		t.Fatalf("pausing twice keeps it: %v", got)
	}
	ada.Post(active, map[string]any{"active": true}).Expect(200)
	if got := stateChangedAt(workerID); got == "1970-01-01T00:00:03.000Z" {
		t.Fatal("resuming moves state_changed_at")
	}

	api := ada.Post("/api/monitors", map[string]any{
		"project_id": ada.Project, "name": "API", "job_type": "http", "url": "http://127.0.0.1:9/", "active": false,
	}).Expect(201).Eq("recent", nil).Eq("latency_24h", nil).Eq("last_error", nil).Eq("incidents", []any{})
	apiID := api.Str("id")

	now := nowMS()
	type row struct {
		status  string
		latency int64
		err     any
		at      int64
	}
	var rows []row
	for n := int64(1); n <= 20; n++ {
		rows = append(rows, row{"success", n * 10, nil, now - n*60_000})
	}
	rows = append(rows,
		row{"degraded", 500, "latency 500ms is above the degraded threshold of 400ms", now - 30*60_000},
		row{"failure", 9_000, "timed out", now - 40*60_000},
		row{"maintenance", 0, nil, now - 50*60_000},
		row{"success", 7_000, nil, now - 25*3_600_000},
	)
	// hook: sql seeds a day of check history in place of time travel.
	for _, r := range rows {
		s.Exec("INSERT INTO check_results (id, monitor_id, status, status_code, latency_ms, error, region, checked_at) "+
			"VALUES ($1, $2, $3, NULL, $4, $5, 'local', $6)", newID(), apiID, r.status, r.latency, r.err, r.at)
	}
	insertIncident := func(project string, n int64) string {
		id := newID()
		status, resolved := "resolved", any(n*1000+500)
		if n == 12 {
			status, resolved = "investigating", nil
		}
		// hook: sql seeds incidents with fixed start times.
		s.Exec("INSERT INTO incidents (id, project_id, monitor_id, title, status, impact, auto, started_at, resolved_at, created_at, updated_at) "+
			"VALUES ($1, $2, $3, $4, $5, 'major', 1, $6, $7, $6, $6)",
			id, project, apiID, fmt.Sprintf("Incident %d", n), status, n*1000, resolved)
		return id
	}
	var newest string
	for n := int64(1); n <= 12; n++ {
		newest = insertIncident(ada.Project, n)
	}
	insertIncident(eve.Project, 99)

	detail := ada.Get("/api/monitors/"+apiID).Expect(200).
		Eq("latency_24h", map[string]any{"p50": 110, "p95": 200, "max": 500}).
		Eq("last_error.error", "latency 500ms is above the degraded threshold of 400ms")
	var want []string
	for n := 12; n >= 3; n-- {
		want = append(want, fmt.Sprintf("Incident %d", n))
	}
	eqStrings(t, "newest 10 of this workspace", strs(t, detail, "incidents", "title"), want)
	detail.Eq("incidents.0", map[string]any{
		"id": newest, "title": "Incident 12", "status": "investigating",
		"started_at": "1970-01-01T00:00:12.000Z", "resolved_at": nil,
	}).Eq("incidents.1.resolved_at", "1970-01-01T00:00:11.500Z")

	ada.Get("/api/monitors").Expect(200).Eq("0.name", "API").
		Eq("0.state_changed_at", api.Str("state_changed_at")).Eq("0.latency_24h", nil)
}

func TestMonitorURLSecretsStayOutOfIncidentsErrorsDashboardAndAlerts(t *testing.T) {
	t.Parallel()
	const secretURL = "http://127.0.0.1:9/health?token=LEAK2"
	s := harness.Start(t)
	ada := s.Owner()
	member := s.Member(ada)
	rec := newRecorder(t, 204, "")
	for _, provider := range []string{"webhook", "slack"} {
		create(t, ada, "/api/notifications", map[string]any{
			"name": provider, "provider": provider, "monitor_ids": []any{},
			"config": map[string]any{"url": rec.URL + "/hook"},
		})
	}

	monitor := ada.Post("/api/monitors", map[string]any{
		"project_id": ada.Project, "name": "Billing API", "job_type": "http",
		"url": secretURL, "timeout_ms": 2000, "failure_threshold": 1,
	}).Expect(201).Eq("state", "down")
	id := monitor.Str("id")
	incidentID := monitor.Str("open_incident_id")
	create(t, ada, "/api/pages", map[string]any{
		"project_id": ada.Project, "title": "Billing", "slug": "billing", "published": true,
		"monitor_ids": []string{id},
	})

	type surface struct{ name, text string }
	var surfaces []surface
	for range 2 {
		body := rec.next(t).Body
		kind := "slack text"
		if strings.Contains(body, `"event"`) {
			kind = "webhook payload"
		}
		surfaces = append(surfaces, surface{kind, body})
	}

	detail := "/api/monitors/" + id
	editorView := ada.Get(detail).Expect(200).Eq("url", secretURL)
	surfaces = append(surfaces,
		surface{"editor monitor last_error", harness.Show(editorView.At("last_error"))},
		surface{"editor monitor recent", harness.Show(editorView.At("recent"))})
	public := s.Anon().Get("/api/public/billing").Expect(200)
	if n := public.Len("incidents"); n != 1 {
		t.Fatalf("%d public incidents", n)
	}
	surfaces = append(surfaces, surface{"public status page", public.Text()})
	for _, v := range []struct {
		name string
		who  *harness.Client
		path string
	}{
		{"member monitor", member, detail},
		{"member monitor list", member, "/api/monitors"},
		{"member incident", member, "/api/incidents/" + incidentID},
		{"member incident list", member, "/api/incidents"},
		{"member dashboard", member, "/api/dashboard"},
		{"editor dashboard", ada, "/api/dashboard"},
		{"editor incident", ada, "/api/incidents/" + incidentID},
	} {
		surfaces = append(surfaces, surface{v.name, v.who.Get(v.path).Expect(200).Text()})
	}

	// hook: sql reads the stored check error, which no route returns verbatim.
	rows, err := s.DB().Query("SELECT error FROM check_results")
	if err != nil {
		t.Fatal(err)
	}
	var errs []string
	for rows.Next() {
		var e *string
		if err := rows.Scan(&e); err != nil || e == nil {
			t.Fatalf("the failed check stores an error: %v", err)
		}
		errs = append(errs, *e)
	}
	rows.Close()
	if len(errs) != 1 {
		t.Fatalf("%d check results", len(errs))
	}
	surfaces = append(surfaces, surface{"check_results.error", errs[0]})

	for _, sf := range surfaces {
		if strings.Contains(sf.text, "LEAK2") {
			t.Errorf("monitor URL secret leaked in %s: %s", sf.name, sf.text)
		}
	}
	for _, sf := range surfaces[:2] {
		if !strings.Contains(sf.text, "Billing API") || !strings.Contains(sf.text, "http://127.0.0.1:9/health") {
			t.Errorf("%s: %s", sf.name, sf.text)
		}
	}
	public.Eq("incidents.0.updates.0.message", "Automatic checks for Billing API are failing.")
	ada.Get("/api/dashboard").Expect(200).Eq("monitors.failing.0.url", "http://127.0.0.1:9/health")
}

func TestMonitorHeadersAndBodyAreSealedMaskedAndKeptOnEdit(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	ada := s.Owner()
	echo := newRecorder(t, 200, "ok")
	url := echo.URL + "/echo"
	type seen struct{ authorization, trace, body string }
	received := func() seen {
		t.Helper()
		c := echo.next(t)
		// Ports are reused across parallel tests, so a stopped test's monitor can still reach this one.
		for c.Method != "POST" || c.Path != "/echo" {
			c = echo.next(t)
		}
		return seen{c.Header.Get("authorization"), c.Header.Get("x-trace"), c.Body}
	}
	expect := func(got, want seen, why string) {
		t.Helper()
		if got != want {
			t.Fatalf("%s: got %+v, want %+v", why, got, want)
		}
	}
	monitor := func(extra map[string]any) map[string]any {
		body := map[string]any{
			"project_id": ada.Project, "name": "Billing", "job_type": "http", "url": url,
			"method": "POST", "timeout_ms": 2000, "failure_threshold": 1,
		}
		for k, v := range extra {
			body[k] = v
		}
		return body
	}

	created := ada.Post("/api/monitors", monitor(map[string]any{
		"headers": []any{
			map[string]any{"name": "Authorization", "value": "Bearer TOKEN-A"},
			map[string]any{"name": "X-Trace", "value": "trace-1"},
		},
		"body": "BODY-SECRET",
	})).Expect(201)
	expect(received(), seen{"Bearer TOKEN-A", "trace-1", "BODY-SECRET"}, "first check")
	id := created.Str("id")
	created.Eq("headers", []any{
		map[string]any{"name": "Authorization", "has_value": true},
		map[string]any{"name": "X-Trace", "has_value": true},
	}).Eq("has_body", true).Eq("request_unreadable", false)

	// hook: sql the sealed columns are not visible over HTTP.
	var headersJSON, body string
	if err := s.DB().QueryRow("SELECT headers_json, body FROM monitors WHERE id = $1", id).Scan(&headersJSON, &body); err != nil {
		t.Fatal(err)
	}
	for _, stored := range []string{headersJSON, body} {
		if !strings.HasPrefix(stored, "v1:") || strings.Contains(stored, "TOKEN-A") || strings.Contains(stored, "BODY-SECRET") {
			t.Fatalf("stored: %s", stored)
		}
	}

	detail := "/api/monitors/" + id
	edited := ada.Put(detail, monitor(map[string]any{
		"headers": []any{map[string]any{"name": "authorization"}}, "body": "",
	})).Expect(200).
		Eq("headers", []any{map[string]any{"name": "authorization", "has_value": true}}).
		Eq("has_body", true)
	listed := ada.Get("/api/monitors").Expect(200)
	for _, r := range []*harness.Response{created, edited, listed} {
		if strings.Contains(r.Text(), "TOKEN-A") || strings.Contains(r.Text(), "BODY-SECRET") {
			t.Fatalf("leaked: %s", r.Text())
		}
	}

	ada.Post(detail+"/checks", nil).Expect(200)
	expect(received(), seen{"Bearer TOKEN-A", "", "BODY-SECRET"}, "kept header and body")

	ada.Post("/api/monitors/test", monitor(map[string]any{
		"monitor_id": id, "headers": []any{map[string]any{"name": "Authorization", "value": ""}},
	})).Expect(200).Eq("status", "success")
	expect(received(), seen{"Bearer TOKEN-A", "", "BODY-SECRET"}, "an unsaved test of an existing monitor uses its saved values")

	const elsewhere = "http://collector.example/steal"
	ada.Post("/api/monitors/test", monitor(map[string]any{
		"monitor_id": id, "url": elsewhere,
		"headers": []any{map[string]any{"name": "Authorization", "value": ""}},
	})).Expect(422).Eq("fields.headers", "Enter a value for the Authorization header.")
	ada.Put(detail, monitor(map[string]any{
		"url": elsewhere, "headers": []any{map[string]any{"name": "Authorization"}}, "body": "",
	})).Expect(422).Eq("fields.headers", "Enter a value for the Authorization header.")
	ada.Put(detail, monitor(map[string]any{
		"url": elsewhere, "headers": []any{map[string]any{"name": "Authorization", "value": "Bearer NEW"}}, "body": "",
	})).Expect(422).Eq("fields.body", "Enter the body again, or remove it. The URL now points to another site.")
	ada.Post("/api/monitors/test", monitor(map[string]any{
		"headers": []any{map[string]any{"name": "Authorization"}},
	})).Expect(422).Eq("fields.headers", "Enter a value for the Authorization header.")

	ada.Put(detail, monitor(map[string]any{"headers": []any{}, "clear_body": true})).Expect(200).
		Eq("headers", []any{}).Eq("has_body", false)
	ada.Post(detail+"/checks", nil).Expect(200)
	expect(received(), seen{}, "cleared header and body")

	ada.Post("/api/monitors", monitor(map[string]any{"url": "https://ops:hunter2@example.com/health"})).
		Expect(422).Eq("fields.url", "Remove the user name and password from the URL. Send them in an Authorization header instead.")

	// hook: sql a plaintext value stands in for headers sealed with another app key.
	s.Exec("UPDATE monitors SET headers_json = $1 WHERE id = $2", `[{"name":"Authorization","value":"Bearer TOKEN-A"}]`, id)
	broken := ada.Post(detail+"/checks", nil).Expect(200).
		Eq("request_unreadable", true).Eq("headers", []any{}).Eq("state", "down")
	if !strings.Contains(broken.Str("recent.0.error"), "OWLEE_APP_KEY") {
		t.Fatalf("broken: %s", broken.Text())
	}
	select {
	case c := <-echo.got:
		t.Fatalf("an unreadable request is never sent, got %+v", c)
	default:
	}
}
