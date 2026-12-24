package flow

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
)

func keys(t *testing.T, v any) []string {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("%s is not an object", harness.Show(v))
	}
	out := []string{}
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestPublicIncidentsCarryNoInternalIDsOrMonitorNames(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	ada := s.Owner()
	id := failingMonitor(t, ada, "billing-db-primary")
	page := create(t, ada, "/api/pages", map[string]any{
		"project_id": ada.Project, "title": "Billing", "slug": "billing", "published": true,
		"monitor_ids": []string{id},
	})
	starts := nowMS()
	create(t, ada, "/api/maintenances", map[string]any{
		"project_id": ada.Project, "title": "Disk swap", "message": "New disks.", "page_id": page,
		"monitor_ids": []string{id}, "starts_at": iso(starts), "ends_at": iso(starts + 3_600_000),
	})
	// hook: sql renames the page component; the API names it after the monitor.
	s.Exec("UPDATE page_components SET name = $1", "Payments")
	added := ada.Get("/api/incidents").Expect(200).Eq("items.0.title", "billing-db-primary is down")
	create(t, ada, "/api/incidents/"+added.Str("items.0.id")+"/updates", map[string]any{
		"status": "identified", "message": "A disk is full.",
	})

	public := s.Anon().Get("/api/public/billing").Expect(200)
	eqStrings(t, "public incident keys", keys(t, public.At("incidents.0")),
		[]string{"auto", "id", "impact", "resolved_at", "started_at", "status", "title", "updates"})
	public.Eq("incidents.0.title", "Payments is down")
	eqStrings(t, "public update messages", strs(t, public, "incidents.0.updates", "message"),
		[]string{"Automatic checks for Payments are failing.", "A disk is full."})
	if text := harness.Show(public.At("incidents")); strings.Contains(text, "billing-db-primary") {
		t.Fatalf("monitor name leaked: %s", text)
	}
	eqStrings(t, "public maintenance keys", keys(t, public.At("maintenances.0")),
		[]string{"active", "ends_at", "id", "message", "repeat", "starts_at", "title"})
}

func TestPublicPageCountsOnlyItsMonitorsAndLimitsEachAddress(t *testing.T) {
	t.Parallel()
	// hook: env one trusted proxy hop lets X-Forwarded-For stand in for distinct client addresses.
	s := harness.Start(t, harness.Env("OWLEE_PROXY_HOPS", "1"))
	ada := s.Owner()
	address := healthServer(t)
	healthy := create(t, ada, "/api/monitors", map[string]any{
		"project_id": ada.Project, "name": "API", "job_type": "http",
		"url": "http://" + address + "/health", "timeout_ms": 3000,
	})
	failingMonitor(t, ada, "Not on the page")
	create(t, ada, "/api/pages", map[string]any{
		"project_id": ada.Project, "title": "Status", "slug": "status", "published": true,
		"monitor_ids": []string{healthy},
	})
	from := func(ip string) *harness.Response {
		return s.Anon().Send(harness.Req{Method: "GET", Path: "/api/public/status", Header: map[string]string{"X-Forwarded-For": ip}})
	}

	public := from("203.0.113.1").Expect(200).
		Eq("components.0.name", "API").Eq("components.0.uptime_90d", 1.0).
		Eq("components.0.bars.89.total", 1).Eq("banner", "operational").Eq("incidents", []any{})
	if n := public.Len("components"); n != 1 {
		t.Fatalf("%d components", n)
	}

	// The bucket refills while the loop runs, so count the requests that pass.
	passed := 1
	var limited *harness.Response
	for {
		r := from("203.0.113.1")
		if r.Status == 429 {
			limited = r
			break
		}
		r.Expect(200)
		passed++
		if passed > 400 {
			t.Fatal("the limit never answered 429")
		}
	}
	if passed < 200 {
		t.Fatalf("only %d requests passed", passed)
	}
	if got := limited.Header.Get("Retry-After"); got != "1" {
		t.Fatalf("Retry-After = %q", got)
	}
	from("203.0.113.2").Expect(200)
}

func walk(t *testing.T, c *harness.Client, path, cursor string) []string {
	t.Helper()
	var ids []string
	for {
		page := c.Get(path + "&cursor=" + cursor).Expect(200)
		items := strs(t, page, "items", "id")
		ids = append(ids, items...)
		next, ok := page.At("next_cursor").(string)
		if !ok {
			return ids
		}
		if len(items) == 0 {
			t.Fatalf("%s: an empty page with a next cursor", path)
		}
		cursor = next
	}
}

func TestIncidentListsPageByCursor(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	ada := s.Editor()
	stranger := s.Editor()
	slug := "paging-" + harness.RandomHex(4)
	pageID := create(t, ada, "/api/pages", map[string]any{
		"project_id": ada.Project, "title": "Paging", "slug": slug, "published": true, "monitor_ids": []any{},
	})
	for i := range 22 {
		title, status, impact := "API slow", "investigating", "minor"
		if i%2 == 0 {
			title = "DB outage"
		}
		if i%4 == 0 && i > 0 {
			status = "resolved"
		}
		if i == 0 {
			impact = "major"
		}
		create(t, ada, "/api/incidents", map[string]any{
			"project_id": ada.Project, "title": fmt.Sprintf("%s %d", title, i), "status": status,
			"impact": impact, "message": "Looking", "page_id": pageID,
		})
	}
	// hook: sql makes the only major incident open and older than the first page of history.
	s.Exec("UPDATE incidents SET started_at = 1 WHERE title = $1", "DB outage 0")
	create(t, stranger, "/api/incidents", map[string]any{
		"project_id": stranger.Project, "title": "DB outage elsewhere", "status": "investigating",
		"impact": "minor", "message": "Theirs",
	})

	// hook: sql reads the expected order straight from the table.
	incidentIDs := func(filter string) []string {
		rows, err := s.DB().Query("SELECT id FROM incidents WHERE project_id = $1 "+filter+" ORDER BY started_at DESC, id DESC", ada.Project)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, id)
		}
		return ids
	}
	all := incidentIDs("")
	if len(all) != 22 {
		t.Fatalf("%d incidents", len(all))
	}
	eqStrings(t, "all", walk(t, ada, "/api/incidents?limit=5", ""), all)
	db := incidentIDs("AND title LIKE 'DB%'")
	if len(db) != 11 {
		t.Fatalf("%d DB incidents", len(db))
	}
	eqStrings(t, "q=db", walk(t, ada, "/api/incidents?q=db&limit=4", ""), db)
	resolved := incidentIDs("AND status = 'resolved'")
	if len(resolved) != 5 {
		t.Fatalf("%d resolved", len(resolved))
	}
	eqStrings(t, "resolved outages", walk(t, ada, "/api/incidents?status=resolved&q=outage&limit=2", ""), resolved)

	anon := s.Anon()
	public := anon.Get("/api/public/"+slug).Expect(200).Eq("banner", "partial_outage")
	if n := public.Len("open_incidents"); n != 17 {
		t.Fatalf("%d open incidents", n)
	}
	public.Eq(fmt.Sprintf("open_incidents.%d.id", 16), all[len(all)-1])
	history := strs(t, public, "incidents", "id")
	if len(history) != 20 {
		t.Fatalf("%d incidents in the history", len(history))
	}
	history = append(history, walk(t, anon, "/api/public/"+slug+"/incidents?limit=1", public.Str("incidents_next_cursor"))...)
	eqStrings(t, "older incidents continue where the page stopped", history, all)

	for _, bad := range []struct {
		c    *harness.Client
		path string
	}{
		{ada, "/api/incidents?cursor=bm9wZQ"},
		{ada, "/api/incidents?cursor=%27%20OR%201%3D1"},
		{ada, "/api/incidents?limit=many"},
		{anon, "/api/public/" + slug + "/incidents?cursor=e30"},
	} {
		bad.c.Get(bad.path).Expect(400)
	}
}
