package flow

import (
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
)

func TestAnotherWorkspaceCannotReadChangeOrLinkRecords(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	ada := s.Owner()
	eve := s.Editor()
	// The channels come before the monitor, so its first check at create reaches them.
	adaChannel := create(t, ada, "/api/notifications", hook("Ada hooks", "http://127.0.0.1:9/hook"))
	eveChannel := create(t, eve, "/api/notifications", hook("Eve hooks", "http://127.0.0.1:9/hook"))

	monitor := map[string]any{
		"project_id": ada.Project, "name": "Worker", "job_type": "tcp", "url": "127.0.0.1:9",
		"timeout_ms": 1000, "failure_threshold": 1,
	}
	monitorID := create(t, ada, "/api/monitors", monitor)
	pageID := create(t, ada, "/api/pages", map[string]any{
		"project_id": ada.Project, "title": "Ada", "slug": "ada", "monitor_ids": []string{monitorID},
	})
	incidentID := create(t, ada, "/api/incidents", map[string]any{
		"project_id": ada.Project, "title": "Slow", "status": "investigating", "impact": "minor",
		"message": "Looking", "page_id": pageID, "monitor_id": monitorID,
	})
	starts := nowMS()
	window := map[string]any{
		"project_id": ada.Project, "title": "Drill", "message": "Failover", "page_id": pageID,
		"monitor_ids": []any{}, "starts_at": iso(starts), "ends_at": iso(starts + 3_600_000),
	}
	maintenanceID := create(t, ada, "/api/maintenances", window)

	page := map[string]any{"title": "Mine", "slug": "mine", "monitor_ids": []any{}}
	foreign := []struct {
		method, path string
		body         any
	}{
		{"PUT", "/api/maintenances/" + maintenanceID, window},
		{"GET", "/api/monitors/" + monitorID, nil},
		{"PUT", "/api/monitors/" + monitorID, monitor},
		{"POST", "/api/monitors/" + monitorID + "/checks", nil},
		{"POST", "/api/monitors/" + monitorID + "/active", map[string]any{"active": false}},
		{"DELETE", "/api/monitors/" + monitorID, nil},
		{"GET", "/api/pages/" + pageID, nil},
		{"PUT", "/api/pages/" + pageID, page},
		{"DELETE", "/api/pages/" + pageID, nil},
		{"GET", "/api/incidents/" + incidentID, nil},
		{"POST", "/api/incidents/" + incidentID + "/updates", map[string]any{"status": "resolved", "message": "Mine now"}},
		{"DELETE", "/api/incidents/" + incidentID, nil},
		{"PUT", "/api/incidents/" + incidentID, map[string]any{"title": "Mine", "impact": "none"}},
		{"PUT", "/api/incidents/" + incidentID + "/updates/" + incidentID, map[string]any{"message": "Mine"}},
		{"PUT", "/api/notifications/" + adaChannel, hook("Taken", "http://127.0.0.1:9/hook")},
		{"POST", "/api/notifications/" + adaChannel + "/test", nil},
		{"DELETE", "/api/notifications/" + adaChannel, nil},
		{"POST", "/api/monitors", map[string]any{"project_id": ada.Project, "name": "x", "job_type": "tcp", "url": "127.0.0.1:9"}},
		{"GET", "/api/monitors?project=" + ada.Project, nil},
	}
	for _, f := range foreign {
		eve.Do(f.method, f.path, f.body).Expect(404)
	}

	eve.Post("/api/pages", map[string]any{
		"project_id": eve.Project, "title": "Eve", "slug": "eve", "monitor_ids": []string{monitorID},
	}).Expect(422).Str("fields.monitor_ids")
	eve.Post("/api/incidents", map[string]any{
		"project_id": eve.Project, "title": "Eve", "status": "investigating", "impact": "minor",
		"message": "x", "page_id": pageID,
	}).Expect(422).Str("fields.page_id")
	eve.Post("/api/notifications", map[string]any{
		"name": "Spy", "provider": "webhook", "monitor_ids": []string{monitorID},
		"config": map[string]any{"url": "http://127.0.0.1:9/hook"},
	}).Expect(422)

	eve.As(ada.Workspace, "").Get("/api/monitors").Expect(404)

	eve.Get("/api/monitors").Expect(200).Eq("", []any{})
	eve.Get("/api/pages").Expect(200).Eq("", []any{})
	eve.Get("/api/incidents").Expect(200).Eq("items", []any{})
	overview := eve.Get("/api/overview").Expect(200).Eq("monitors", []any{})
	eqStrings(t, "Eve's own audit trail", strs(t, overview, "activity", "action"), []string{"notification.created", "workspace.created"})

	ada.Post("/api/monitors/"+monitorID+"/checks", nil).Expect(200).Eq("state", "down")
	adaChannels := ada.Get("/api/notifications").Expect(200).Eq("0.id", adaChannel)
	eqStrings(t, "Ada's deliveries", strs(t, adaChannels, "0.deliveries", "event"), []string{"incident.updated", "monitor.down"})
	eve.Get("/api/notifications").Expect(200).Eq("0.id", eveChannel).Eq("0.deliveries", []any{})
}

func TestProjectFilterListsOneProjectAndMembersCannotCreate(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	ada := s.Owner()
	api := create(t, ada, "/api/projects", map[string]any{"name": "API", "color": "#0ea5e9"})
	monitor := func(project, name string) map[string]any {
		return map[string]any{"project_id": project, "name": name, "job_type": "tcp", "url": "127.0.0.1:9"}
	}
	website := create(t, ada, "/api/monitors", monitor(ada.Project, "Site"))
	gateway := create(t, ada, "/api/monitors", monitor(api, "Gateway"))

	listed := ada.Get("/api/monitors?project="+api).Expect(200).Eq("0.project_id", api)
	eqStrings(t, "API project", strs(t, listed, "", "id"), []string{gateway})
	eqStrings(t, "all projects", strs(t, ada.Get("/api/monitors").Expect(200), "", "id"), []string{gateway, website})
	ada.Get("/api/monitors?project=nope").Expect(404)

	ada.Post("/api/monitors", map[string]any{"name": "No project", "job_type": "tcp", "url": "127.0.0.1:9"}).
		Expect(422).Str("fields.project_id")

	member := s.Member(ada)
	member.Post("/api/monitors", monitor(ada.Project, "Member")).Expect(403)
	if n := member.Get("/api/monitors").Expect(200).Len(""); n != 2 {
		t.Fatalf("member sees %d monitors", n)
	}
}
