// Package statustokens checks personal API tokens on the status, agent, and notification routes. The resource
// limit, the role, monitor URL secrets, and that every route taking an id is
// 404 for another workspace's record and for one in a hidden project.
package statustokens

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strconv"
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
)

var statusScopes = []string{
	"status:read", "status:write", "status:delete",
	"notifications:read", "notifications:write", "notifications:delete",
}

var agentScopes = []string{"agents:read", "agents:write", "agents:delete", "agents:admin"}

const (
	windowStart = "2030-01-01T00:00:00.000Z"
	windowEnd   = "2030-01-01T01:00:00.000Z"
)

type request struct {
	method, path string
	body         any
}

func token(t *testing.T, c *harness.Client, scopes []string, resources any) string {
	t.Helper()
	return c.Post("/api/api-tokens", map[string]any{
		"name": "CI", "scopes": scopes, "expires_in_days": nil, "resources": resources,
	}).Expect(201).Str("token")
}

func limitTo(projects ...string) map[string]any {
	return map[string]any{"projects": projects, "error_apps": []string{}}
}

func monitorBody(project, url string) map[string]any {
	return map[string]any{
		"name": "API", "job_type": "http", "url": url, "interval_seconds": 60, "timeout_ms": 3000,
		"failure_threshold": 1, "active": false, "project_id": project,
	}
}

func created(c *harness.Client, path string, body any) string {
	return c.Post(path, body).Expect(201).Str("id")
}

func webhook(name string, monitorIDs ...string) map[string]any {
	return map[string]any{
		"name": name, "provider": "webhook", "config": map[string]any{"url": "https://example.com/hook"},
		"monitor_ids": append([]string{}, monitorIDs...),
	}
}

func ids(r *harness.Response, path, field string) []string {
	out := []string{}
	prefix := ""
	if path != "" {
		prefix = path + "."
	}
	for i := 0; i < r.Len(path); i++ {
		out = append(out, r.Str(prefix+strconv.Itoa(i)+"."+field))
	}
	return out
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func send(c *harness.Client, r request) *harness.Response {
	return c.Do(r.method, r.path, r.body)
}

func TestLimitedTokensStayInTheirProjects(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	shop := editor.Project
	billing := created(editor, "/api/projects", map[string]any{"name": "Billing"})
	hidden := created(editor, "/api/monitors", monitorBody(shop, "https://example.com/shop"))
	seen := created(editor, "/api/monitors", monitorBody(billing, "https://example.com/billing"))
	auth := editor.WithBearer(token(t, editor, statusScopes[:3], limitTo(billing)))

	auth.Get("/api/monitors/" + seen).Expect(200)
	for _, r := range []request{
		{"GET", "/api/monitors/" + hidden, nil},
		{"POST", "/api/monitors/" + hidden + "/active", map[string]any{"active": false}},
		{"DELETE", "/api/monitors/" + hidden, nil},
	} {
		send(auth, r).Expect(404)
	}

	auth.Post("/api/monitors", monitorBody(shop, "https://example.com/new")).Problem(403, "resource_not_allowed")

	incident := func(monitorID string) map[string]any {
		return map[string]any{
			"project_id": billing, "title": "Down", "status": "investigating", "impact": "minor",
			"message": "Looking", "monitor_id": monitorID,
		}
	}
	auth.Post("/api/incidents", incident(hidden)).Expect(422).Eq("fields.monitor_id", "Choose a monitor.")
	auth.Post("/api/incidents", incident(seen)).Expect(201)
}

// A cookie editor can link records of different projects. A limited token
// sees only the links inside its limit, and no workspace-wide channels.
func TestLimitedTokensSeeOnlyLinksInTheirLimit(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	shop := editor.Project
	billing := created(editor, "/api/projects", map[string]any{"name": "Billing"})
	shopMonitor := created(editor, "/api/monitors", monitorBody(shop, "https://example.com/shop"))
	billingMonitor := created(editor, "/api/monitors", monitorBody(billing, "https://example.com/billing"))
	both := []string{shopMonitor, billingMonitor}
	page := func(project, slug string) map[string]any {
		return map[string]any{"project_id": project, "title": slug, "slug": slug, "monitor_ids": both}
	}
	shopPage := created(editor, "/api/pages", page(shop, "shop-status"))
	billingPage := created(editor, "/api/pages", page(billing, "billing-status"))
	incident := func(project, title, monitor, page string) map[string]any {
		return map[string]any{
			"project_id": project, "title": title, "status": "investigating", "impact": "minor",
			"message": "Looking", "monitor_id": monitor, "page_id": page,
		}
	}
	created(editor, "/api/incidents", incident(shop, "Shop down", billingMonitor, shopPage))
	billingIncident := created(editor, "/api/incidents", incident(billing, "Billing down", shopMonitor, shopPage))
	created(editor, "/api/maintenances", map[string]any{
		"project_id": billing, "title": "Upgrade", "message": "Short", "page_id": shopPage,
		"monitor_ids": both, "starts_at": windowStart, "ends_at": windowEnd,
	})
	created(editor, "/api/notifications", webhook("Ops", billingMonitor))
	auth := editor.WithBearer(token(t, editor, []string{"status:read"}, limitTo(billing)))

	monitor := auth.Get("/api/monitors/" + billingMonitor).Expect(200)
	monitor.Eq("status_pages.0.id", billingPage).Eq("incidents", []any{}).
		Eq("open_incident_id", nil).Eq("alert_channels", []any{}).Eq("alert_channel_count", 1)
	if got := monitor.Len("status_pages"); got != 1 {
		t.Fatalf("status_pages has %d entries, want 1\n%s", got, monitor.Text())
	}

	pageView := auth.Get("/api/pages/" + billingPage).Expect(200)
	if got := ids(pageView, "components", "monitor_id"); !slices.Equal(got, []string{billingMonitor}) {
		t.Fatalf("page components = %q, want %q", got, billingMonitor)
	}
	pages := auth.Get("/api/pages").Expect(200)
	if got := ids(pages, "0.components", "monitor_id"); pages.Len("") != 1 || !slices.Equal(got, []string{billingMonitor}) {
		t.Fatalf("listed pages\n%s", pages.Text())
	}

	auth.Get("/api/incidents/"+billingIncident).Expect(200).Eq("monitor_id", nil).Eq("page_id", nil)
	incidents := auth.Get("/api/incidents").Expect(200).Eq("items.0.monitor_id", nil)
	if got := ids(incidents, "items", "id"); !slices.Equal(got, []string{billingIncident}) {
		t.Fatalf("incidents = %q, want %q", got, billingIncident)
	}

	auth.Get("/api/maintenances").Expect(200).Eq("0.page_id", nil).Eq("0.monitor_ids", []string{billingMonitor})

	// The cookie editor still sees every link.
	editor.Get("/api/incidents/"+billingIncident).Expect(200).Eq("monitor_id", shopMonitor).Eq("page_id", shopPage)
}

func TestTokensNeverSeeMonitorURLSecrets(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	secret := "https://example.com/health?key=hunter2"
	id := created(editor, "/api/monitors", monitorBody(editor.Project, secret))
	auth := editor.WithBearer(token(t, editor, statusScopes, nil))

	auth.Get("/api/monitors/"+id).Expect(200).Eq("url", "https://example.com/health")
	auth.Get("/api/monitors").Expect(200).Eq("0.url", "https://example.com/health")

	// Sending the redacted URL back keeps the saved query string.
	body := monitorBody(editor.Project, "https://example.com/health")
	body["name"] = "Renamed"
	auth.Put("/api/monitors/"+id, body).Expect(200).Eq("url", "https://example.com/health")
	editor.Get("/api/monitors/"+id).Expect(200).Eq("url", secret).Eq("name", "Renamed")

	// Another URL replaces the saved one.
	body["url"] = "https://example.com/other"
	auth.Put("/api/monitors/"+id, body).Expect(200)
	editor.Get("/api/monitors/"+id).Expect(200).Eq("url", "https://example.com/other")
}

func TestMemberTokensCannotWrite(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	// Write scopes need an admin at creation. The token keeps them after a demotion.
	admin := s.Join(editor, "admin", "admin")
	write := token(t, admin, statusScopes, nil)
	members := editor.Get("/api/members").Expect(200)
	for i := 0; i < members.Len(""); i++ {
		if members.Str(strconv.Itoa(i)+".user_id") == admin.UserID {
			editor.Put("/api/members/"+members.Str(strconv.Itoa(i)+".id"), map[string]any{"role": "member"}).Expect(200)
		}
	}
	auth := admin.WithBearer(write)

	auth.Post("/api/monitors", monitorBody(editor.Project, "https://example.com")).Problem(403, "forbidden")

	// The role check comes before the resource limit on the workspace-wide channels.
	// hook: sql a limit added after creation, which no HTTP path sets on a notifications token
	s.Exec("UPDATE api_tokens SET resources_json = $1 WHERE token_hash = $2", `{"projects":[],"error_apps":[]}`, sha256Hex(write))
	auth.Get("/api/notifications").Problem(403, "forbidden")
	auth.Post("/api/notifications", webhook("Ops")).Problem(403, "forbidden")
}

// Agents have their own product: their create and rotate return the agent's secret.
func TestAgentTokensCreateAgents(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	shop := editor.Project
	billing := created(editor, "/api/projects", map[string]any{"name": "Billing"})
	body := func(project string) map[string]any { return map[string]any{"project_id": project, "name": "Rack 1"} }

	statusToken := editor.WithBearer(token(t, editor, statusScopes, nil))
	statusToken.Post("/api/agents", body(shop)).Problem(403, "missing_scope").
		Eq("detail", "This token needs the agents:write scope.")

	auth := editor.WithBearer(token(t, editor, []string{"agents:read", "agents:write", "agents:admin"}, limitTo(billing)))
	auth.Post("/api/agents", body(shop)).Problem(403, "resource_not_allowed")
	agent := auth.Post("/api/agents", body(billing)).Expect(201)
	secret := agent.Str("token")
	id := agent.Str("id")
	if rotated := auth.Post("/api/agents/"+id+"/token", nil).Expect(200).Str("token"); rotated == secret {
		t.Fatal("rotating kept the agent token")
	}
	if got := ids(auth.Get("/api/agents").Expect(200), "", "id"); !slices.Equal(got, []string{id}) {
		t.Fatalf("agents = %q, want %q", got, id)
	}
}

// Every status route that takes an id is 404 for a record of another
// workspace and for one in a project the token's limit hides, and leaves the
// record as it was.
func TestEveryIDRouteHidesOtherWorkspacesAndHiddenProjects(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	ada := s.Editor()
	shop := ada.Project
	billing := created(ada, "/api/projects", map[string]any{"name": "Billing"})
	monitor := created(ada, "/api/monitors", monitorBody(shop, "https://example.com/shop"))
	agent := created(ada, "/api/agents", map[string]any{"project_id": shop, "name": "Rack 1"})
	page := created(ada, "/api/pages", map[string]any{"project_id": shop, "title": "Shop", "slug": "shop-" + harness.RandomHex(4), "monitor_ids": []string{}})
	incident := created(ada, "/api/incidents", map[string]any{
		"project_id": shop, "title": "Slow", "status": "investigating", "impact": "minor", "message": "Looking",
	})
	update := ada.Get("/api/incidents/" + incident).Expect(200).Str("updates.0.id")
	maintenance := created(ada, "/api/maintenances", map[string]any{
		"project_id": shop, "title": "Drill", "message": "Failover", "page_id": page, "monitor_ids": []string{},
		"starts_at": windowStart, "ends_at": windowEnd,
	})
	channel := created(ada, "/api/notifications", webhook("Ops"))

	eve := s.Editor()
	foreign := eve.WithBearer(token(t, eve, slices.Concat(statusScopes, agentScopes), nil))
	limited := ada.WithBearer(token(t, ada, slices.Concat(statusScopes[:3], agentScopes), limitTo(billing)))
	// project is the project of a body that creates nothing, inside the caller's reach.
	routes := func(project string) []request {
		return []request{
			{"GET", "/api/monitors/" + monitor, nil},
			{"PUT", "/api/monitors/" + monitor, monitorBody(project, "https://example.com/x")},
			{"DELETE", "/api/monitors/" + monitor, nil},
			{"POST", "/api/monitors/" + monitor + "/checks", nil},
			{"POST", "/api/monitors/" + monitor + "/active", map[string]any{"active": true}},
			{"POST", "/api/monitors/test", map[string]any{"project_id": project, "monitor_id": monitor, "name": "x", "job_type": "tcp", "url": "127.0.0.1:9"}},
			{"PUT", "/api/agents/" + agent, map[string]any{"name": "Stolen"}},
			{"POST", "/api/agents/" + agent + "/token", nil},
			{"DELETE", "/api/agents/" + agent, nil},
			{"GET", "/api/pages/" + page, nil},
			{"PUT", "/api/pages/" + page, map[string]any{"title": "Stolen", "slug": "stolen-" + harness.RandomHex(4), "monitor_ids": []string{}}},
			{"DELETE", "/api/pages/" + page, nil},
			{"GET", "/api/incidents/" + incident, nil},
			{"PUT", "/api/incidents/" + incident, map[string]any{"title": "Stolen", "impact": "major"}},
			{"DELETE", "/api/incidents/" + incident, nil},
			{"POST", "/api/incidents/" + incident + "/updates", map[string]any{"status": "resolved", "message": "Stolen"}},
			{"PUT", "/api/incidents/" + incident + "/updates/" + update, map[string]any{"message": "Stolen"}},
			{"PUT", "/api/maintenances/" + maintenance, map[string]any{
				"title": "Stolen", "message": "x", "page_id": page, "monitor_ids": []string{},
				"starts_at": windowStart, "ends_at": windowEnd,
			}},
			{"DELETE", "/api/maintenances/" + maintenance, nil},
			{"GET", "/api/monitors?project=" + shop, nil},
			{"GET", "/api/agents?project=" + shop, nil},
			{"GET", "/api/pages?project=" + shop, nil},
			{"GET", "/api/incidents?project=" + shop, nil},
			{"GET", "/api/maintenances?project=" + shop, nil},
		}
	}
	for _, r := range routes(eve.Project) {
		send(foreign, r).Expect(404)
	}
	for _, r := range routes(billing) {
		send(limited, r).Expect(404)
	}
	for _, r := range []request{
		{"PUT", "/api/notifications/" + channel, map[string]any{"name": "Stolen", "provider": "webhook", "config": map[string]any{}, "monitor_ids": []string{}}},
		{"POST", "/api/notifications/" + channel + "/test", nil},
		{"DELETE", "/api/notifications/" + channel, nil},
	} {
		send(foreign, r).Expect(404)
	}

	ada.Get("/api/monitors/"+monitor).Expect(200).Eq("url", "https://example.com/shop").Eq("active", false)
	ada.Get("/api/agents").Expect(200).Eq("0.name", "Rack 1")
	ada.Get("/api/pages/"+page).Expect(200).Eq("title", "Shop")
	ada.Get("/api/incidents/"+incident).Expect(200).Eq("title", "Slow").Eq("updates.0.message", "Looking")
	ada.Get("/api/maintenances").Expect(200).Eq("0.title", "Drill")
	ada.Get("/api/notifications").Expect(200).Eq("0.name", "Ops")
}

// Channels are workspace-wide: a token with a resource limit gets 403 on
// every channel route.
func TestLimitedTokensCannotReachChannels(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	channel := created(editor, "/api/notifications", webhook("Ops"))
	editor.Post("/api/api-tokens", map[string]any{
		"name": "CI", "scopes": []string{"notifications:read"}, "expires_in_days": nil, "resources": limitTo(editor.Project),
	}).Expect(422)
	write := token(t, editor, statusScopes, nil)
	// hook: sql a limit added after creation, which no HTTP path sets on a notifications token
	s.Exec("UPDATE api_tokens SET resources_json = $1 WHERE token_hash = $2",
		`{"projects":["`+editor.Project+`"],"error_apps":[]}`, sha256Hex(write))
	auth := editor.WithBearer(write)
	for _, r := range []request{
		{"GET", "/api/notifications", nil},
		{"POST", "/api/notifications", webhook("Ops")},
		{"PUT", "/api/notifications/" + channel, webhook("Ops")},
		{"POST", "/api/notifications/" + channel + "/test", nil},
		{"DELETE", "/api/notifications/" + channel, nil},
	} {
		send(auth, r).Problem(403, "resource_not_allowed")
	}
}

// The overview stays with the session. The public page takes no auth, so a
// bearer header changes nothing.
func TestOverviewIsCookieOnlyAndPublicPagesIgnoreTokens(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	write := token(t, editor, statusScopes, nil)
	editor.WithBearer(write).Get("/api/overview").Problem(403, "token_not_allowed")

	slug := "open-" + harness.RandomHex(4)
	created(editor, "/api/pages", map[string]any{"project_id": editor.Project, "title": "Open", "slug": slug, "monitor_ids": []string{}})
	for _, credential := range []string{write, "owl_unknown"} {
		editor.WithBearer(credential).Get("/api/public/"+slug).Expect(200).Eq("title", "Open")
		editor.WithBearer(credential).Get("/api/public/" + slug + "/incidents").Expect(200)
	}
}

// Pause, resume, and a channel edit leave audit rows.
func TestPauseResumeAndChannelEditsAreAudited(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	monitor := created(editor, "/api/monitors", monitorBody(editor.Project, "https://example.com"))
	channel := created(editor, "/api/notifications", webhook("Ops"))
	editor.Post("/api/monitors/"+monitor+"/active", map[string]any{"active": true}).Expect(200)
	editor.Post("/api/monitors/"+monitor+"/active", map[string]any{"active": false}).Expect(200)
	editor.Put("/api/notifications/"+channel, webhook("Ops 2")).Expect(200)
	for _, row := range []struct{ action, resource string }{
		{"monitor.resumed", monitor}, {"monitor.paused", monitor}, {"notification.updated", channel},
	} {
		var n int
		// hook: sql the audit log route is another area's port; read the rows directly
		err := s.DB().QueryRow("SELECT CAST(COUNT(*) AS BIGINT) FROM audit_events WHERE workspace_id = $1 AND action = $2 AND resource_id = $3",
			editor.Workspace, row.action, row.resource).Scan(&n)
		if err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Fatalf("%d audit rows for %s, want 1", n, row.action)
		}
	}
}

// A limited token sends only the monitors it sees, so an update keeps the
// links to the monitors outside its limit.
func TestLimitedTokenUpdatesKeepHiddenLinks(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	shop := editor.Project
	billing := created(editor, "/api/projects", map[string]any{"name": "Billing"})
	hidden := created(editor, "/api/monitors", monitorBody(shop, "https://example.com/shop"))
	seen := created(editor, "/api/monitors", monitorBody(billing, "https://example.com/billing"))
	added := created(editor, "/api/monitors", monitorBody(billing, "https://example.com/invoices"))
	page := func(monitorIDs ...string) map[string]any {
		return map[string]any{"project_id": billing, "title": "Billing", "slug": "billing-status", "monitor_ids": monitorIDs}
	}
	pageID := created(editor, "/api/pages", page(hidden, seen))
	window := func(monitorIDs ...string) map[string]any {
		return map[string]any{
			"project_id": billing, "title": "Upgrade", "message": "Short", "page_id": pageID,
			"monitor_ids": monitorIDs, "starts_at": windowStart, "ends_at": windowEnd,
		}
	}
	maintenanceID := created(editor, "/api/maintenances", window(hidden, seen))
	auth := editor.WithBearer(token(t, editor, statusScopes[:3], limitTo(billing)))

	updated := auth.Put("/api/pages/"+pageID, page(added, seen)).Expect(200)
	if got := ids(updated, "components", "monitor_id"); !slices.Equal(got, []string{added, seen}) {
		t.Fatalf("the token's view of the page = %q\n%s", got, updated.Text())
	}
	saved := editor.Get("/api/pages/" + pageID).Expect(200)
	if got := ids(saved, "components", "monitor_id"); !slices.Equal(got, []string{hidden, added, seen}) {
		t.Fatalf("page components = %q, want the hidden monitor kept in its place", got)
	}

	auth.Put("/api/maintenances/"+maintenanceID, window(added)).Expect(200).Eq("monitor_ids", []string{added})
	maintenances := editor.Get("/api/maintenances").Expect(200)
	got := []string{}
	for i := 0; i < maintenances.Len("0.monitor_ids"); i++ {
		got = append(got, maintenances.Str("0.monitor_ids."+strconv.Itoa(i)))
	}
	slices.Sort(got)
	want := []string{hidden, added}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("maintenance monitors = %q, want %q", got, want)
	}
}
