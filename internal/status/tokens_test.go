package status_test

// Personal API tokens on the status, agent, and notification routes: the
// resource limit, the role, and monitor URL secrets.

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"testing"

	"github.com/coollabsio/owlee/internal/apptest"
)

var statusScopes = []string{
	"status:read", "status:write", "status:delete",
	"notifications:read", "notifications:write", "notifications:delete",
}

var agentScopes = []string{"agents:read", "agents:write", "agents:delete", "agents:admin"}

func newToken(t *testing.T, env *apptest.Env, who *apptest.Session, scopes []string, resources any) string {
	t.Helper()
	code, created := call(t, env, who, "POST", "/api/api-tokens", obj{"name": "CI", "scopes": scopes, "expires_in_days": nil, "resources": resources})
	if code != 201 {
		t.Fatalf("creating a token: %d %s", code, show(created))
	}
	return str(created, "token")
}

func limitTo(projects ...string) obj { return obj{"projects": projects, "error_apps": []string{}} }

// bearer sends a request with the token only: no cookie, no workspace header, no origin.
func bearer(t *testing.T, env *apptest.Env, token, method, path string, body any) (int, any) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(data)
	}
	request, err := http.NewRequest(method, env.URL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, decode(string(data))
}

func tokenMonitorBody(project, url string) obj {
	return obj{
		"name": "API", "job_type": "http", "url": url, "interval_seconds": 60, "timeout_ms": 3000,
		"failure_threshold": 1, "active": false, "project_id": project,
	}
}

func TestTokensLimitedTokensStayInTheirProjects(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		shop := editor.ProjectID.String()
		billing := create(t, env, &editor, "/api/projects", obj{"name": "Billing"})
		hidden := create(t, env, &editor, "/api/monitors", tokenMonitorBody(shop, "https://example.com/shop"))
		seen := create(t, env, &editor, "/api/monitors", tokenMonitorBody(billing, "https://example.com/billing"))
		token := newToken(t, env, &editor, statusScopes[:3], limitTo(billing))

		code, body := bearer(t, env, token, "GET", "/api/monitors/"+seen, nil)
		wantCode(t, code, 200, body, "a monitor inside the limit")
		for _, request := range []struct {
			method, path string
			body         any
		}{
			{"GET", "/api/monitors/" + hidden, nil},
			{"POST", "/api/monitors/" + hidden + "/active", obj{"active": false}},
			{"DELETE", "/api/monitors/" + hidden, nil},
		} {
			code, problem := bearer(t, env, token, request.method, request.path, request.body)
			wantCode(t, code, 404, problem, request.method+" "+request.path)
		}

		code, problem := bearer(t, env, token, "POST", "/api/monitors", tokenMonitorBody(shop, "https://example.com/new"))
		wantCode(t, code, 403, problem, "a create in a project outside the limit")
		is(t, at(problem, "code"), "resource_not_allowed", "problem code")

		incident := func(monitorID string) obj {
			return obj{"project_id": billing, "title": "Down", "status": "investigating", "impact": "minor", "message": "Looking", "monitor_id": monitorID}
		}
		code, problem = bearer(t, env, token, "POST", "/api/incidents", incident(hidden))
		wantCode(t, code, 422, problem, "linking a hidden monitor")
		is(t, at(problem, "fields", "monitor_id"), "Choose a monitor.", "the hidden monitor reads as unknown")
		code, created := bearer(t, env, token, "POST", "/api/incidents", incident(seen))
		wantCode(t, code, 201, created, "linking a monitor inside the limit")
	})
}

// A cookie editor can link records of different projects. A limited token
// sees only the links inside its limit, and no workspace-wide channels.
func TestTokensLimitedTokensSeeOnlyLinksInTheirLimit(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		shop := editor.ProjectID.String()
		billing := create(t, env, &editor, "/api/projects", obj{"name": "Billing"})
		shopMonitor := create(t, env, &editor, "/api/monitors", tokenMonitorBody(shop, "https://example.com/shop"))
		billingMonitor := create(t, env, &editor, "/api/monitors", tokenMonitorBody(billing, "https://example.com/billing"))
		both := []string{shopMonitor, billingMonitor}
		page := func(project, prefix string) obj {
			name := slug(prefix)
			return obj{"project_id": project, "title": name, "slug": name, "monitor_ids": both}
		}
		shopPage := create(t, env, &editor, "/api/pages", page(shop, "shop"))
		billingPage := create(t, env, &editor, "/api/pages", page(billing, "billing"))
		incident := func(project, title, monitor, page string) obj {
			return obj{
				"project_id": project, "title": title, "status": "investigating", "impact": "minor",
				"message": "Looking", "monitor_id": monitor, "page_id": page,
			}
		}
		create(t, env, &editor, "/api/incidents", incident(shop, "Shop down", billingMonitor, shopPage))
		billingIncident := create(t, env, &editor, "/api/incidents", incident(billing, "Billing down", shopMonitor, shopPage))
		create(t, env, &editor, "/api/maintenances", obj{
			"project_id": billing, "title": "Upgrade", "message": "Short", "page_id": shopPage,
			"monitor_ids": both, "starts_at": "2030-01-01T00:00:00.000Z", "ends_at": "2030-01-01T01:00:00.000Z",
		})
		create(t, env, &editor, "/api/notifications", obj{
			"name": "Ops", "provider": "webhook", "config": obj{"url": "https://example.com/hook"}, "monitor_ids": []string{billingMonitor},
		})
		token := newToken(t, env, &editor, []string{"status:read"}, limitTo(billing))

		code, monitor := bearer(t, env, token, "GET", "/api/monitors/"+billingMonitor, nil)
		wantCode(t, code, 200, monitor, "the monitor")
		is(t, pluck(elements(monitor, "status_pages"), "id"), []string{billingPage}, "linked pages inside the limit")
		is(t, at(monitor, "incidents"), []any{}, "linked incidents inside the limit")
		is(t, at(monitor, "open_incident_id"), nil, "open incident inside the limit")
		is(t, at(monitor, "alert_channels"), []any{}, "workspace-wide channels")
		is(t, at(monitor, "alert_channel_count"), 1, "the channel count stays")

		_, pageView := bearer(t, env, token, "GET", "/api/pages/"+billingPage, nil)
		is(t, pluck(elements(pageView, "components"), "monitor_id"), []string{billingMonitor}, "page components")
		_, pages := bearer(t, env, token, "GET", "/api/pages", nil)
		is(t, pluck(elements(pages, 0, "components"), "monitor_id"), []string{billingMonitor}, "listed page components")

		_, view := bearer(t, env, token, "GET", "/api/incidents/"+billingIncident, nil)
		is(t, at(view, "monitor_id"), nil, "incident monitor")
		is(t, at(view, "page_id"), nil, "incident page")
		_, incidents := bearer(t, env, token, "GET", "/api/incidents", nil)
		is(t, pluck(elements(incidents, "items"), "id"), []string{billingIncident}, "incidents inside the limit")
		is(t, at(incidents, "items", 0, "monitor_id"), nil, "listed incident monitor")

		_, maintenances := bearer(t, env, token, "GET", "/api/maintenances", nil)
		is(t, at(maintenances, 0, "page_id"), nil, "maintenance page")
		is(t, at(maintenances, 0, "monitor_ids"), []string{billingMonitor}, "maintenance monitors")

		// The cookie editor still sees every link.
		_, full := call(t, env, &editor, "GET", "/api/incidents/"+billingIncident, nil)
		is(t, at(full, "monitor_id"), shopMonitor, "the editor's incident monitor")
		is(t, at(full, "page_id"), shopPage, "the editor's incident page")
	})
}

func TestTokensNeverSeeMonitorURLSecrets(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		project := editor.ProjectID.String()
		secret := "https://example.com/health?key=hunter2"
		id := create(t, env, &editor, "/api/monitors", tokenMonitorBody(project, secret))
		token := newToken(t, env, &editor, statusScopes, nil)

		code, monitor := bearer(t, env, token, "GET", "/api/monitors/"+id, nil)
		wantCode(t, code, 200, monitor, "the monitor")
		is(t, at(monitor, "url"), "https://example.com/health", "detail URL")
		_, list := bearer(t, env, token, "GET", "/api/monitors", nil)
		is(t, at(list, 0, "url"), "https://example.com/health", "listed URL")

		// Sending the redacted URL back keeps the saved query string.
		body := tokenMonitorBody(project, "https://example.com/health")
		body["name"] = "Renamed"
		code, updated := bearer(t, env, token, "PUT", "/api/monitors/"+id, body)
		wantCode(t, code, 200, updated, "the update")
		is(t, at(updated, "url"), "https://example.com/health", "updated URL")
		_, seen := call(t, env, &editor, "GET", "/api/monitors/"+id, nil)
		is(t, at(seen, "url"), secret, "the saved URL")
		is(t, at(seen, "name"), "Renamed", "the saved name")

		// Another URL replaces the saved one.
		body["url"] = "https://example.com/other"
		bearer(t, env, token, "PUT", "/api/monitors/"+id, body)
		_, seen = call(t, env, &editor, "GET", "/api/monitors/"+id, nil)
		is(t, at(seen, "url"), "https://example.com/other", "a new URL")
	})
}

func TestTokensMemberTokensCannotWrite(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		member := env.MemberSession(t, editor.WorkspaceID)
		role := func(role string) {
			exec(t, env, "UPDATE memberships SET role = $1 WHERE workspace_id = $2 AND user_id = $3", role, editor.WorkspaceID.String(), member.UserID.String())
		}
		// Write scopes need an admin at creation. The token keeps them after a demotion.
		role("admin")
		token := newToken(t, env, &member, statusScopes, nil)
		role("member")

		code, problem := bearer(t, env, token, "POST", "/api/monitors", tokenMonitorBody(editor.ProjectID.String(), "https://example.com"))
		wantCode(t, code, 403, problem, "a member's write")
		is(t, at(problem, "code"), "forbidden", "problem code")

		// The role check comes before the resource limit on the workspace-wide channels.
		exec(t, env, "UPDATE api_tokens SET resources_json = $1 WHERE user_id = $2", `{"projects":[],"error_apps":[]}`, member.UserID.String())
		for method, body := range map[string]any{"GET": nil, "POST": obj{"name": "Ops", "provider": "webhook", "config": obj{}, "monitor_ids": []string{}}} {
			code, problem := bearer(t, env, token, method, "/api/notifications", body)
			wantCode(t, code, 403, problem, method+" /api/notifications")
			is(t, at(problem, "code"), "forbidden", method+" problem code")
		}
	})
}

// Agents have their own product: their create and rotate return the agent's secret.
func TestTokensAgentTokensCreateAgents(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		shop := editor.ProjectID.String()
		billing := create(t, env, &editor, "/api/projects", obj{"name": "Billing"})
		body := func(project string) obj { return obj{"project_id": project, "name": "Rack 1"} }

		statusToken := newToken(t, env, &editor, statusScopes, nil)
		code, problem := bearer(t, env, statusToken, "POST", "/api/agents", body(shop))
		wantCode(t, code, 403, problem, "a status token")
		is(t, at(problem, "code"), "missing_scope", "problem code")
		is(t, at(problem, "detail"), "This token needs the agents:write scope.", "problem detail")

		token := newToken(t, env, &editor, []string{"agents:read", "agents:write"}, limitTo(billing))
		code, problem = bearer(t, env, token, "POST", "/api/agents", body(shop))
		wantCode(t, code, 403, problem, "an agent outside the limit")
		is(t, at(problem, "code"), "resource_not_allowed", "problem code")
		code, agent := bearer(t, env, token, "POST", "/api/agents", body(billing))
		wantCode(t, code, 201, agent, "an agent inside the limit")
		secret := str(agent, "token")
		if secret == "" {
			t.Fatalf("no agent token: %s", show(agent))
		}
		id := str(agent, "id")
		code, problem = bearer(t, env, token, "POST", "/api/agents/"+id+"/token", nil)
		wantCode(t, code, 403, problem, "rotate with agents:write")
		is(t, at(problem, "detail"), "This token needs the agents:admin scope.", "problem detail")
		admin := newToken(t, env, &editor, []string{"agents:admin"}, limitTo(billing))
		code, rotated := bearer(t, env, admin, "POST", "/api/agents/"+id+"/token", nil)
		wantCode(t, code, 200, rotated, "rotate")
		isnt(t, at(rotated, "token"), secret, "the rotated token")
		code, agents := bearer(t, env, token, "GET", "/api/agents", nil)
		wantCode(t, code, 200, agents, "list")
		is(t, pluck(elements(agents), "id"), []string{id}, "agents inside the limit")
	})
}

// Every status route that takes an id is 404 for a record of another
// workspace and for one in a project the token's limit hides, and leaves the
// record as it was.
func TestTokensEveryIDRouteHidesOtherWorkspacesAndHiddenProjects(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		ada := env.EditorSession(t)
		shop := ada.ProjectID.String()
		billing := create(t, env, &ada, "/api/projects", obj{"name": "Billing"})
		monitor := create(t, env, &ada, "/api/monitors", tokenMonitorBody(shop, "https://example.com/shop"))
		agent := create(t, env, &ada, "/api/agents", obj{"project_id": shop, "name": "Rack 1"})
		page := create(t, env, &ada, "/api/pages", obj{"project_id": shop, "title": "Shop", "slug": slug("shop"), "monitor_ids": []string{}})
		incident := create(t, env, &ada, "/api/incidents", obj{
			"project_id": shop, "title": "Slow", "status": "investigating", "impact": "minor", "message": "Looking",
		})
		_, view := call(t, env, &ada, "GET", "/api/incidents/"+incident, nil)
		update := str(view, "updates", 0, "id")
		maintenance := create(t, env, &ada, "/api/maintenances", obj{
			"project_id": shop, "title": "Drill", "message": "Failover", "page_id": page, "monitor_ids": []string{},
			"starts_at": "2030-01-01T00:00:00.000Z", "ends_at": "2030-01-01T01:00:00.000Z",
		})
		channel := create(t, env, &ada, "/api/notifications", obj{
			"name": "Ops", "provider": "webhook", "config": obj{"url": "https://example.com/hook"}, "monitor_ids": []string{},
		})

		eve := env.EditorSession(t)
		foreign := newToken(t, env, &eve, slices.Concat(statusScopes, agentScopes), nil)
		limited := newToken(t, env, &ada, slices.Concat(statusScopes[:3], agentScopes), limitTo(billing))
		type request struct {
			method, path string
			body         any
		}
		// project is the project of a body that creates nothing, inside the caller's reach.
		routes := func(project string) []request {
			return []request{
				{"GET", "/api/monitors/" + monitor, nil},
				{"PUT", "/api/monitors/" + monitor, tokenMonitorBody(project, "https://example.com/x")},
				{"DELETE", "/api/monitors/" + monitor, nil},
				{"POST", "/api/monitors/" + monitor + "/checks", nil},
				{"POST", "/api/monitors/" + monitor + "/active", obj{"active": true}},
				{"POST", "/api/monitors/test", obj{"project_id": project, "monitor_id": monitor, "name": "x", "job_type": "tcp", "url": "127.0.0.1:9"}},
				{"PUT", "/api/agents/" + agent, obj{"name": "Stolen"}},
				{"POST", "/api/agents/" + agent + "/token", nil},
				{"DELETE", "/api/agents/" + agent, nil},
				{"GET", "/api/pages/" + page, nil},
				{"PUT", "/api/pages/" + page, obj{"title": "Stolen", "slug": slug("stolen"), "monitor_ids": []string{}}},
				{"DELETE", "/api/pages/" + page, nil},
				{"GET", "/api/incidents/" + incident, nil},
				{"PUT", "/api/incidents/" + incident, obj{"title": "Stolen", "impact": "major"}},
				{"DELETE", "/api/incidents/" + incident, nil},
				{"POST", "/api/incidents/" + incident + "/updates", obj{"status": "resolved", "message": "Stolen"}},
				{"PUT", "/api/incidents/" + incident + "/updates/" + update, obj{"message": "Stolen"}},
				{"PUT", "/api/maintenances/" + maintenance, obj{
					"title": "Stolen", "message": "x", "page_id": page, "monitor_ids": []string{},
					"starts_at": "2030-01-01T00:00:00.000Z", "ends_at": "2030-01-01T01:00:00.000Z",
				}},
				{"DELETE", "/api/maintenances/" + maintenance, nil},
				{"GET", "/api/monitors?project=" + shop, nil},
				{"GET", "/api/agents?project=" + shop, nil},
				{"GET", "/api/pages?project=" + shop, nil},
				{"GET", "/api/incidents?project=" + shop, nil},
				{"GET", "/api/maintenances?project=" + shop, nil},
			}
		}
		for _, route := range routes(eve.ProjectID.String()) {
			code, problem := bearer(t, env, foreign, route.method, route.path, route.body)
			wantCode(t, code, 404, problem, "another workspace: "+route.method+" "+route.path)
		}
		for _, route := range routes(billing) {
			code, problem := bearer(t, env, limited, route.method, route.path, route.body)
			wantCode(t, code, 404, problem, "a hidden project: "+route.method+" "+route.path)
		}
		channelBody := obj{"name": "Stolen", "provider": "webhook", "config": obj{}, "monitor_ids": []string{}}
		for _, route := range []request{
			{"PUT", "/api/notifications/" + channel, channelBody},
			{"POST", "/api/notifications/" + channel + "/test", nil},
			{"DELETE", "/api/notifications/" + channel, nil},
		} {
			code, problem := bearer(t, env, foreign, route.method, route.path, route.body)
			wantCode(t, code, 404, problem, "another workspace: "+route.method+" "+route.path)
		}

		_, detail := call(t, env, &ada, "GET", "/api/monitors/"+monitor, nil)
		is(t, at(detail, "url"), "https://example.com/shop", "the monitor is untouched")
		is(t, at(detail, "active"), false, "the monitor stays paused")
		_, agents := call(t, env, &ada, "GET", "/api/agents", nil)
		is(t, pluck(elements(agents), "name"), []string{"Rack 1"}, "the agent is untouched")
		_, pageView := call(t, env, &ada, "GET", "/api/pages/"+page, nil)
		is(t, at(pageView, "title"), "Shop", "the page is untouched")
		_, view = call(t, env, &ada, "GET", "/api/incidents/"+incident, nil)
		is(t, at(view, "title"), "Slow", "the incident is untouched")
		is(t, at(view, "updates", 0, "message"), "Looking", "the update is untouched")
		_, maintenances := call(t, env, &ada, "GET", "/api/maintenances", nil)
		is(t, at(maintenances, 0, "title"), "Drill", "the maintenance is untouched")
		_, channels := call(t, env, &ada, "GET", "/api/notifications", nil)
		is(t, at(channels, 0, "name"), "Ops", "the channel is untouched")
	})
}

// Channels are workspace-wide: a token with a resource limit gets 403 on
// every channel route, after the editor check.
func TestTokensLimitedTokensCannotReachChannels(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		channel := create(t, env, &editor, "/api/notifications", obj{
			"name": "Ops", "provider": "webhook", "config": obj{"url": "https://example.com/hook"}, "monitor_ids": []string{},
		})
		code, problem := call(t, env, &editor, "POST", "/api/api-tokens", obj{
			"name": "CI", "scopes": []string{"notifications:read"}, "expires_in_days": nil, "resources": limitTo(editor.ProjectID.String()),
		})
		wantCode(t, code, 422, problem, "a limited token with a workspace-wide scope")
		// A limit set after creation still holds.
		token := newToken(t, env, &editor, statusScopes, nil)
		exec(t, env, "UPDATE api_tokens SET resources_json = $1 WHERE user_id = $2",
			`{"projects":["`+editor.ProjectID.String()+`"],"error_apps":[]}`, editor.UserID.String())
		body := obj{"name": "Ops", "provider": "webhook", "config": obj{"url": "https://example.com/hook"}, "monitor_ids": []string{}}
		for _, route := range []struct {
			method, path string
			body         any
		}{
			{"GET", "/api/notifications", nil},
			{"POST", "/api/notifications", body},
			{"PUT", "/api/notifications/" + channel, body},
			{"POST", "/api/notifications/" + channel + "/test", nil},
			{"DELETE", "/api/notifications/" + channel, nil},
		} {
			code, problem := bearer(t, env, token, route.method, route.path, route.body)
			wantCode(t, code, 403, problem, route.method+" "+route.path)
			is(t, at(problem, "code"), "resource_not_allowed", route.method+" "+route.path+" problem code")
		}
	})
}

// The overview stays with the session. The public page takes no auth, so a
// bearer header changes nothing.
func TestTokensOverviewIsCookieOnlyAndPublicPagesIgnoreTokens(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		token := newToken(t, env, &editor, statusScopes, nil)
		code, problem := bearer(t, env, token, "GET", "/api/overview", nil)
		wantCode(t, code, 403, problem, "the overview")
		is(t, at(problem, "code"), "token_not_allowed", "problem code")

		name := slug("open")
		create(t, env, &editor, "/api/pages", obj{"project_id": editor.ProjectID, "title": "Open", "slug": name, "monitor_ids": []string{}})
		for _, credential := range []string{token, "owl_unknown"} {
			for _, path := range []string{"/api/public/" + name, "/api/public/" + name + "/incidents"} {
				code, body := bearer(t, env, credential, "GET", path, nil)
				wantCode(t, code, 200, body, path)
			}
		}
	})
}

// Pause, resume, and a channel edit leave audit rows.
func TestTokensPauseResumeAndChannelEditsAreAudited(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		monitor := create(t, env, &editor, "/api/monitors", tokenMonitorBody(editor.ProjectID.String(), "https://example.com"))
		channel := create(t, env, &editor, "/api/notifications", obj{
			"name": "Ops", "provider": "webhook", "config": obj{"url": "https://example.com/hook"}, "monitor_ids": []string{},
		})
		call(t, env, &editor, "POST", "/api/monitors/"+monitor+"/active", obj{"active": true})
		call(t, env, &editor, "POST", "/api/monitors/"+monitor+"/active", obj{"active": false})
		code, body := call(t, env, &editor, "PUT", "/api/notifications/"+channel, obj{"name": "Ops 2", "provider": "webhook", "config": obj{}, "monitor_ids": []string{}})
		wantCode(t, code, 200, body, "the channel edit")
		for _, row := range []struct{ action, resource string }{
			{"monitor.resumed", monitor}, {"monitor.paused", monitor}, {"notification.updated", channel},
		} {
			count := scalar(t, env, "SELECT CAST(COUNT(*) AS BIGINT) FROM audit_events WHERE workspace_id = $1 AND action = $2 AND resource_id = $3",
				editor.WorkspaceID.String(), row.action, row.resource)
			is(t, count, 1, row.action)
		}
	})
}
