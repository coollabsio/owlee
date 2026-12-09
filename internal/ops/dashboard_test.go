package ops_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/coollabsio/owlee/internal/apptest"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/quota"
)

const emptyDashboard = `{"monitors":{"up":0,"down":0,"degraded":0,"pending":0,"paused":0,"uptime_today":null,"avg_latency_ms":null,"failing":[]},` +
	`"incidents":{"open":0,"items":[]},"pages":[],` +
	`"errors":{"apps":0,"unresolved":0,"new_24h":0,"events_24h":[0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0],"issues":[]},` +
	`"analytics":{"sites":0,"links":0,"days":7,"visitors":0,"pageviews":0,"previous_visitors":0,"previous_pageviews":0,"clicks":0,"previous_clicks":0,"top_sites":[]},` +
	`"quota_hits":[]}`

func TestDashboardOfAnEmptyWorkspace(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		if status, body, _ := env.Do(t, nil, "GET", "/api/dashboard", ""); status != 401 {
			t.Fatalf("no session: %d %s", status, body)
		}
		editor := env.EditorSession(t)
		status, body, _ := env.Do(t, &editor, "GET", "/api/dashboard", "")
		if status != 200 || body != emptyDashboard {
			t.Fatalf("%d %s", status, body)
		}
		token := createToken(t, env, editor, "errors:read")
		got := send(t, env, "GET", "/api/dashboard", "", "Authorization", "Bearer "+token)
		if got.status != 403 || decode(t, got.body)["code"] != "token_not_allowed" {
			t.Fatalf("token: %d %s", got.status, got.body)
		}
	})
}

type fixture struct {
	t   *testing.T
	env *apptest.Env
	now int64
}

func (f fixture) monitor(projectID platform.ID, name, url, state string, active bool) string {
	id := platform.NewID().String()
	exec(f.t, f.env, "INSERT INTO monitors (id, project_id, name, job_type, url, timeout_ms, interval_seconds, active, state, next_check_at, created_at, updated_at) "+
		"VALUES ($1, $2, $3, 'http', $4, 1000, 30, $5, $6, $7, $7, $7)",
		id, projectID, name, url, platform.Bit(active), state, f.now)
	return id
}

func (f fixture) dayStats(monitorID string, day, success, degraded, failure, latencySum, latencyCount int64) {
	exec(f.t, f.env, "INSERT INTO monitor_daily_stats (monitor_id, day, success, degraded, failure, latency_sum, latency_count) VALUES ($1, $2, $3, $4, $5, $6, $7)",
		monitorID, day, success, degraded, failure, latencySum, latencyCount)
}

func (f fixture) check(monitorID, status string, at int64) {
	exec(f.t, f.env, "INSERT INTO check_results (id, monitor_id, status, latency_ms, region, checked_at) VALUES ($1, $2, $3, 10, 'local', $4)",
		platform.NewID(), monitorID, status, at)
}

func (f fixture) incident(projectID platform.ID, pageID, monitorID any, title, status, impact string, auto bool, startedAt int64) string {
	id := platform.NewID().String()
	exec(f.t, f.env, "INSERT INTO incidents (id, project_id, page_id, monitor_id, title, status, impact, auto, started_at, created_at, updated_at) "+
		"VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $9, $9)",
		id, projectID, pageID, monitorID, title, status, impact, platform.Bit(auto), startedAt)
	return id
}

func (f fixture) page(projectID platform.ID, title string, published bool, monitorIDs ...string) string {
	id := platform.NewID().String()
	exec(f.t, f.env, "INSERT INTO status_pages (id, project_id, title, slug, published, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6, $6)",
		id, projectID, title, "page-"+unique(), platform.Bit(published), f.now)
	for position, monitorID := range monitorIDs {
		exec(f.t, f.env, "INSERT INTO page_components (id, page_id, monitor_id, name, position, created_at) VALUES ($1, $2, $3, 'c', $4, $5)",
			platform.NewID(), id, monitorID, int64(position), f.now)
	}
	return id
}

func (f fixture) site(projectID platform.ID, name string) string {
	id := platform.NewID().String()
	exec(f.t, f.env, "INSERT INTO insight_sites (id, project_id, public_id, name, domain, public_slug, public_sections, created_at) VALUES ($1, $2, $3, $4, $5, $6, '[]', $7)",
		id, projectID, unique(), name, unique()+".example", unique(), f.now/1000)
	return id
}

func (f fixture) siteDay(siteID string, day, pageviews, visitors int64) {
	exec(f.t, f.env, "INSERT INTO insight_daily (site_id, day, pageviews, visitors) VALUES ($1, $2, $3, $4)", siteID, day, pageviews, visitors)
}

func (f fixture) link(projectID, workspaceID platform.ID) string {
	hostID, id := platform.NewID().String(), platform.NewID().String()
	exec(f.t, f.env, "INSERT INTO insight_link_hosts (id, workspace_id, hostname, created_at) VALUES ($1, $2, $3, $4)",
		hostID, workspaceID, unique()+".example", f.now/1000)
	exec(f.t, f.env, "INSERT INTO insight_links (id, project_id, host_id, slug, destination, public_slug, public_sections, created_at) "+
		"VALUES ($1, $2, $3, $4, 'https://coolify.io', $5, '[]', $6)",
		id, projectID, hostID, unique(), unique(), f.now/1000)
	return id
}

func (f fixture) linkDay(linkID string, day, clicks int64) {
	exec(f.t, f.env, "INSERT INTO insight_link_daily (link_id, day, clicks) VALUES ($1, $2, $3)", linkID, day, clicks)
}

func stamp(t *testing.T, millis int64) string {
	t.Helper()
	text, err := json.Marshal(platform.FromMillis(millis))
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func TestDashboardAggregatesMonitorsErrorsAndTraffic(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		now := platform.Now()
		f := fixture{t, env, now.Millis()}
		project := editor.ProjectID
		today := now.UnixDay()

		api := f.monitor(project, "API", "https://api.example.com/health", "up", true)
		worker := f.monitor(project, "Worker", "https://ops:hunter2@worker.example.com/health?key=abc", "down", true)
		queue := f.monitor(project, "Queue", "https://queue.example.com/", "degraded", true)
		f.monitor(project, "Paused", "https://paused.example.com/", "down", false)
		f.monitor(project, "New", "https://new.example.com/", "pending", true)
		f.dayStats(api, today, 9, 1, 0, 100, 10)
		f.dayStats(worker, today, 0, 0, 10, 50, 10)
		f.dayStats(api, today-1, 0, 0, 99, 0, 0)

		// The degraded streak starts at the first unhealthy check after the last success.
		f.check(queue, "failure", f.now-50_000)
		f.check(queue, "success", f.now-40_000)
		f.check(queue, "failure", f.now-30_000)
		f.check(queue, "degraded", f.now-20_000)

		page := f.page(project, "coolLabs", true, api, worker)
		f.page(project, "Alpha", false)
		workerStarted := f.now - 600_000
		incident := f.incident(project, page, worker, "Worker is down", "investigating", "major", true, workerStarted)
		f.incident(project, page, api, "Old outage", "resolved", "critical", false, f.now-86_400_000)

		errorApp := insertErrorApp(t, env, project)
		eventAt := platform.Now().Time().Format("2006-01-02T15:04:05.000Z")
		issue := insertIssue(t, env, errorApp, "RuntimeException: disk full", eventAt, eventAt)
		countHour(t, env, errorApp)
		exec(t, env, "UPDATE issues SET short_id = $1 WHERE id = $2", "CHK-"+unique()[24:], issue)
		var shortID string
		if err := env.App.DB.QueryRowContext(t.Context(), "SELECT short_id FROM issues WHERE id = $1", issue).Scan(&shortID); err != nil {
			t.Fatal(err)
		}
		resolved := insertIssue(t, env, errorApp, "Resolved", eventAt)
		exec(t, env, "UPDATE issues SET status = 'resolved' WHERE id = $1", resolved)
		exec(t, env, "UPDATE error_apps SET daily_quota = 5 WHERE id = $1", errorApp)
		exec(t, env, "INSERT INTO ingest_usage (kind, subject_id, day, count) VALUES ('error', $1, $2, 7)", errorApp, quota.Today())

		unixToday := time.Now().Unix() / 86_400 * 86_400
		docs := f.site(project, "Docs")
		blog := f.site(project, "Blog")
		f.siteDay(docs, unixToday, 5, 3)
		f.siteDay(docs, unixToday-8*86_400, 2, 1)
		f.siteDay(docs, unixToday-20*86_400, 100, 100)
		link := f.link(project, editor.WorkspaceID)
		f.linkDay(link, unixToday, 4)
		f.linkDay(link, unixToday-10*86_400, 1)

		status, body, _ := env.Do(t, &editor, "GET", "/api/dashboard", "")
		if status != 200 {
			t.Fatalf("%d %s", status, body)
		}
		events := strings.Repeat("0,", 23) + "1"
		want := fmt.Sprintf(`{"monitors":{"up":1,"down":1,"degraded":1,"pending":1,"paused":1,"uptime_today":0.5,"avg_latency_ms":7,"failing":[`+
			`{"id":"%s","name":"Worker","url":"https://worker.example.com/health","state":"down","since":%s,"uptime_today":0.0,"avg_latency_ms":5},`+
			`{"id":"%s","name":"Queue","url":"https://queue.example.com/","state":"degraded","since":%s,"uptime_today":null,"avg_latency_ms":null}]},`+
			`"incidents":{"open":1,"items":[{"id":"%s","title":"Worker is down","status":"investigating","impact":"major","started_at":%s}]},`+
			`"pages":[{"id":"%s","title":"Alpha","slug":"%s","published":false,"banner":"operational"},`+
			`{"id":"%s","title":"coolLabs","slug":"%s","published":true,"banner":"partial_outage"}],`+
			`"errors":{"apps":1,"unresolved":1,"new_24h":1,"events_24h":[%s],"issues":[`+
			`{"id":"%s","short_id":"%s","title":"RuntimeException: disk full","app_name":"Checkout","level":"error","event_count":1,"last_seen":"%s"}]},`+
			`"analytics":{"sites":2,"links":1,"days":7,"visitors":3,"pageviews":5,"previous_visitors":1,"previous_pageviews":2,"clicks":4,"previous_clicks":1,"top_sites":[`+
			`{"id":"%s","name":"Docs","domain":"%s","visitors":3,"pageviews":5},{"id":"%s","name":"Blog","domain":"%s","visitors":0,"pageviews":0}]},`+
			`"quota_hits":[{"kind":"error","id":"%s","name":"Checkout","used":7,"quota":5,"resets_at":"%s"}]}`,
			worker, stamp(t, workerStarted), queue, stamp(t, f.now-30_000),
			incident, stamp(t, workerStarted),
			pageIDByTitle(t, env, project, "Alpha"), slugOf(t, env, pageIDByTitle(t, env, project, "Alpha")), page, slugOf(t, env, page),
			events, issue, shortID, eventAt,
			docs, domainOf(t, env, docs), blog, domainOf(t, env, blog),
			errorApp, quota.ResetsAt())
		if body != want {
			t.Fatalf("got  %s\nwant %s", body, want)
		}
	})
}

// countHour counts one stored event in the current hour, as ingest does.
func countHour(t *testing.T, env *apptest.Env, appID string) {
	t.Helper()
	exec(t, env, "INSERT INTO error_hourly_usage (app_id, hour, count) VALUES ($1, $2, 1)", appID, quota.CurrentHour())
}

func pageIDByTitle(t *testing.T, env *apptest.Env, projectID platform.ID, title string) string {
	return scalar(t, env, "SELECT id FROM status_pages WHERE project_id = $1 AND title = $2", projectID, title)
}

func slugOf(t *testing.T, env *apptest.Env, pageID string) string {
	return scalar(t, env, "SELECT slug FROM status_pages WHERE id = $1", pageID)
}

func domainOf(t *testing.T, env *apptest.Env, siteID string) string {
	return scalar(t, env, "SELECT domain FROM insight_sites WHERE id = $1", siteID)
}

func scalar(t *testing.T, env *apptest.Env, query string, args ...any) string {
	t.Helper()
	var value string
	if err := env.App.DB.QueryRowContext(t.Context(), query, args...).Scan(&value); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return value
}

func TestDashboardIsScopedToWorkspaceAndProject(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		owner := env.EditorSession(t)
		f := fixture{t, env, platform.Now().Millis()}
		mobile := platform.NewID()
		exec(t, env, "INSERT INTO projects (id, workspace_id, name, color, created_at, updated_at) VALUES ($1, $2, 'Mobile', '#4f46e5', $3, $3)",
			mobile, owner.WorkspaceID, f.now)
		eventAt := platform.Now().Time().Format("2006-01-02T15:04:05.000Z")
		webApp := insertErrorApp(t, env, owner.ProjectID)
		insertIssue(t, env, webApp, "Web failure", eventAt, eventAt)
		countHour(t, env, webApp)
		iosApp := insertErrorApp(t, env, mobile)
		exec(t, env, "UPDATE error_apps SET name = 'iOS' WHERE id = $1", iosApp)
		insertIssue(t, env, iosApp, "iOS failure", eventAt, eventAt)
		countHour(t, env, iosApp)
		f.monitor(owner.ProjectID, "Paused API", "http://127.0.0.1:9/health", "pending", false)

		dashboard := func(session apptest.Session, query string) map[string]any {
			t.Helper()
			status, body, _ := env.Do(t, &session, "GET", "/api/dashboard"+query, "")
			if status != 200 {
				t.Fatalf("%s: %d %s", query, status, body)
			}
			return decode(t, body)
		}
		summary := func(body map[string]any) string {
			errors, monitors := body["errors"].(map[string]any), body["monitors"].(map[string]any)
			var names []string
			for _, issue := range errors["issues"].([]any) {
				names = append(names, issue.(map[string]any)["app_name"].(string))
			}
			var events float64
			for _, n := range errors["events_24h"].([]any) {
				events += n.(float64)
			}
			return fmt.Sprintf("apps=%v unresolved=%v new=%v events=%v issues=%v paused=%v",
				errors["apps"], errors["unresolved"], errors["new_24h"], events, names, monitors["paused"])
		}

		if got := summary(dashboard(owner, "")); got != "apps=2 unresolved=2 new=2 events=2 issues=[Checkout iOS] paused=1" &&
			got != "apps=2 unresolved=2 new=2 events=2 issues=[iOS Checkout] paused=1" {
			t.Fatalf("all: %s", got)
		}
		if got := summary(dashboard(owner, "?project="+mobile.String())); got != "apps=1 unresolved=1 new=1 events=1 issues=[iOS] paused=0" {
			t.Fatalf("mobile: %s", got)
		}
		outsider := env.EditorSession(t)
		if got := summary(dashboard(outsider, "")); got != "apps=0 unresolved=0 new=0 events=0 issues=[] paused=0" {
			t.Fatalf("outsider: %s", got)
		}
		if status, body, _ := env.Do(t, &outsider, "GET", "/api/dashboard?project="+mobile.String(), ""); status != 404 {
			t.Fatalf("outsider with a foreign project: %d %s", status, body)
		}
		member := env.MemberSession(t, owner.WorkspaceID)
		if got := summary(dashboard(member, "?project="+mobile.String())); got != "apps=1 unresolved=1 new=1 events=1 issues=[iOS] paused=0" {
			t.Fatalf("member: %s", got)
		}
	})
}
