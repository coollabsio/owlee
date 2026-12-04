package dashboard

import (
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
)

func itoa(i int) string { return strconv.Itoa(i) }

var zeroHours = []int{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}

func TestDashboardAggregatesMonitorsErrorsAndTraffic(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	s.Anon().Get("/api/dashboard").Problem(401, "unauthorized")

	c := s.Editor()
	c.Get("/api/dashboard").Expect(200).Eq("", map[string]any{
		"monitors": map[string]any{
			"up": 0, "down": 0, "degraded": 0, "pending": 0, "paused": 0,
			"uptime_today": nil, "avg_latency_ms": nil, "failing": []any{},
		},
		"incidents": map[string]any{"open": 0, "items": []any{}},
		"pages":     []any{},
		"errors": map[string]any{
			"apps": 0, "unresolved": 0, "new_24h": 0, "events_24h": zeroHours, "issues": []any{},
		},
		"analytics": map[string]any{
			"sites": 0, "links": 0, "days": 7, "visitors": 0, "pageviews": 0,
			"previous_visitors": 0, "previous_pageviews": 0, "clicks": 0, "previous_clicks": 0,
			"top_sites": []any{},
		},
		"quota_hits": []any{},
	})

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer target.Close()

	api := c.Post("/api/monitors", map[string]any{
		"name": "API", "job_type": "http", "url": target.URL + "/health",
		"interval_seconds": 30, "timeout_ms": 3000, "failure_threshold": 1, "project_id": c.Project,
	}).Expect(201)
	runCheck(t, c, api.Str("id")).Eq("state", "up")
	worker := c.Post("/api/monitors", map[string]any{
		"name": "Worker", "job_type": "http", "url": "http://127.0.0.1:9/health",
		"timeout_ms": 1000, "interval_seconds": 30, "failure_threshold": 1, "project_id": c.Project,
	}).Expect(201)
	runCheck(t, c, worker.Str("id")).Eq("state", "down")

	page := c.Post("/api/pages", map[string]any{
		"title": "coolLabs", "slug": "coollabs", "published": true,
		"monitor_ids": []string{api.Str("id"), worker.Str("id")}, "project_id": c.Project,
	}).Expect(201)

	errorAppWithEvent(t, c, c.Project, "Checkout")

	site := c.Post("/api/sites", map[string]any{"name": "Docs", "domain": "coolify.io", "project_id": c.Project}).Expect(201)
	s.Anon().Send(harness.Req{
		Method: "POST", Path: "/api/receive",
		Body:   map[string]any{"site": site.At("public_id"), "type": "pageview", "url": "https://coolify.io/docs", "title": "Docs"},
		Header: map[string]string{"user-agent": browser, "origin": "https://coolify.io"},
	}).Expect(202)

	host := c.Post("/api/link-hosts", map[string]any{"hostname": "go.owlee.test", "enabled": true}).Expect(201)
	// hook: sql the TXT lookup uses the system resolver, which a test cannot answer
	s.Exec("UPDATE domains SET verified = 1 WHERE domain = $1", "go.owlee.test")
	c.Post("/api/links", map[string]any{
		"host_id": host.At("id"), "slug": "coolify", "destination": "https://coolify.io",
		"redirect_type": "temporary", "project_id": c.Project,
	}).Expect(201)
	redirect := s.Anon().Send(harness.Req{Method: "GET", Path: "/go/coolify", Header: map[string]string{"user-agent": browser}}).Expect(307)
	if got := redirect.Header.Get("location"); got != "https://coolify.io" {
		t.Fatalf("location = %q, want https://coolify.io", got)
	}

	body, upChecks, downChecks := settledDashboard(t, c, api.Str("id"), worker.Str("id"))
	body.Eq("monitors.up", 1).Eq("monitors.down", 1).Eq("monitors.degraded", 0).
		Eq("monitors.pending", 0).Eq("monitors.paused", 0)
	if got, want := body.Num("monitors.uptime_today"), upChecks/(upChecks+downChecks); math.Abs(got-want) > 1e-9 {
		t.Fatalf("uptime_today = %v, want %v (%v up checks, %v down checks)", got, want, upChecks, downChecks)
	}
	if latency := body.Num("monitors.avg_latency_ms"); latency < 0 || latency != math.Trunc(latency) {
		t.Fatalf("avg_latency_ms = %v, want a non-negative integer", latency)
	}
	if n := body.Len("monitors.failing"); n != 1 {
		t.Fatalf("failing has %d monitors\n%s", n, body.Text())
	}
	body.Eq("monitors.failing.0.id", worker.Str("id")).
		Eq("monitors.failing.0.name", "Worker").
		Eq("monitors.failing.0.url", "http://127.0.0.1:9/health").
		Eq("monitors.failing.0.state", "down").
		Eq("monitors.failing.0.uptime_today", 0).
		Missing("monitors.failing.0.bars")
	body.Eq("incidents.open", 1).
		Eq("incidents.items.0.title", "Worker is down").
		Eq("incidents.items.0.status", "investigating").
		Eq("incidents.items.0.impact", "major").
		Eq("monitors.failing.0.since", body.Str("incidents.items.0.started_at"))
	body.Eq("pages", []any{map[string]any{
		"id": page.Str("id"), "title": "coolLabs", "slug": "coollabs", "published": true, "banner": "partial_outage",
	}})
	body.Eq("errors.apps", 1).Eq("errors.unresolved", 1).Eq("errors.new_24h", 1)
	if n := body.Len("errors.events_24h"); n != 24 {
		t.Fatalf("events_24h has %d buckets", n)
	}
	if got := sum(t, body, "errors.events_24h"); got != 1 {
		t.Fatalf("events_24h sums to %v, want 1", got)
	}
	body.Eq("errors.issues.0.short_id", "CHECKOUT-1").
		Eq("errors.issues.0.title", "RuntimeException: disk full in Checkout").
		Eq("errors.issues.0.app_name", "Checkout").
		Eq("errors.issues.0.level", "error").
		Eq("errors.issues.0.event_count", 1)
	body.Eq("analytics", map[string]any{
		"sites": 1, "links": 1, "days": 7, "visitors": 1, "pageviews": 1,
		"previous_visitors": 0, "previous_pageviews": 0, "clicks": 1, "previous_clicks": 0,
		"top_sites": []any{map[string]any{
			"id": site.Str("id"), "name": "Docs", "domain": "coolify.io", "visitors": 1, "pageviews": 1,
		}},
	})
	body.Eq("quota_hits", []any{})
}

func TestDashboardIsScopedToWorkspaceAndProject(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Editor()
	mobile := owner.Post("/api/projects", map[string]any{"name": "Mobile"}).Expect(201).Str("id")
	errorAppWithEvent(t, owner, owner.Project, "Web")
	errorAppWithEvent(t, owner, mobile, "iOS")
	owner.Post("/api/monitors", map[string]any{
		"name": "Paused API", "job_type": "http", "url": "http://127.0.0.1:9/health",
		"interval_seconds": 30, "timeout_ms": 1000, "active": false, "project_id": owner.Project,
	}).Expect(201)

	all := owner.Get("/api/dashboard").Expect(200)
	all.Eq("errors.apps", 2).Eq("errors.unresolved", 2).Eq("monitors.paused", 1)
	if got := monitorTotal(t, all); got != 1 {
		t.Fatalf("monitor total = %v, want 1\n%s", got, all.Text())
	}

	narrowed := owner.Get("/api/dashboard?project=" + mobile).Expect(200)
	narrowed.Eq("errors.apps", 1).Eq("errors.unresolved", 1).Eq("errors.new_24h", 1)
	if got := sum(t, narrowed, "errors.events_24h"); got != 1 {
		t.Fatalf("events_24h sums to %v, want 1", got)
	}
	if n := narrowed.Len("errors.issues"); n != 1 {
		t.Fatalf("narrowed issues: %d\n%s", n, narrowed.Text())
	}
	narrowed.Eq("errors.issues.0.app_name", "iOS")
	if got := monitorTotal(t, narrowed); got != 0 {
		t.Fatalf("narrowed monitor total = %v, want 0", got)
	}

	outsider := s.Editor()
	theirs := outsider.Get("/api/dashboard").Expect(200)
	theirs.Eq("errors.apps", 0).Eq("errors.unresolved", 0).Eq("errors.issues", []any{})
	if got := monitorTotal(t, theirs); got != 0 {
		t.Fatalf("outsider monitor total = %v, want 0", got)
	}
	outsider.Get("/api/dashboard?project="+mobile).Problem(404, "not_found")
}
