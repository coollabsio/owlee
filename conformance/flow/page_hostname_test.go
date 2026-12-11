package flow

import (
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
)

// A hostname is saved before its domain is verified. A workspace whose
// verified domain covers it takes it from a workspace that has no such domain.
func TestVerifiedWorkspaceTakesOverASquattedStatusHostname(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	ada := s.Owner()
	eve := s.Editor()
	mallory := s.Editor()
	const host = "status.victim.test"
	page := func(c *harness.Client, slug string) map[string]any {
		return map[string]any{"project_id": c.Project, "title": slug, "slug": slug, "hostname": host, "monitor_ids": []any{}}
	}

	squat := create(t, eve, "/api/pages", page(eve, "eve-status"))
	adaPage := create(t, ada, "/api/pages", map[string]any{"project_id": ada.Project, "title": "Ada", "slug": "ada-status", "monitor_ids": []any{}})
	update := page(ada, "ada-status")

	// Without a verified domain, the hostname stays taken.
	ada.Post("/api/domains", map[string]any{"domain": "victim.test"}).Expect(201)
	ada.Put("/api/pages/"+adaPage, update).Problem(409, "conflict")

	// hook: sql the TXT lookup uses the system resolver, which a test cannot answer
	s.Exec("UPDATE domains SET verified = 1 WHERE domain = $1 AND workspace_id = $2", "victim.test", ada.Workspace)
	ada.Put("/api/pages/"+adaPage, update).Expect(200).Eq("hostname", host)
	eve.Get("/api/pages/"+squat).Expect(200).Eq("hostname", nil)

	// The holder now proves the hostname, so nobody without proof takes it back.
	eve.Put("/api/pages/"+squat, page(eve, "eve-status")).Problem(409, "conflict")
	mallory.Post("/api/pages", page(mallory, "mallory-status")).Problem(409, "conflict")
	ada.Get("/api/pages/"+adaPage).Expect(200).Eq("hostname", host)
}
