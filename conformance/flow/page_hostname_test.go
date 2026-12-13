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

// The takeover works across features: a status page takes a hostname from an
// unverified short-link host of another workspace. That host keeps its id but
// gets a placeholder hostname and is disabled, as when a link host takes it.
func TestAStatusPageTakesAHostnameFromAnUnverifiedLinkHost(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	ada := s.Owner()
	eve := s.Editor()
	const host = "status.victim.test"

	squat := create(t, eve, "/api/link-hosts", map[string]any{"hostname": host})
	adaPage := create(t, ada, "/api/pages", map[string]any{"project_id": ada.Project, "title": "Ada", "slug": "ada-status", "monitor_ids": []any{}})
	update := map[string]any{"project_id": ada.Project, "title": "Ada", "slug": "ada-status", "hostname": host, "monitor_ids": []any{}}

	// Without a verified domain, the hostname stays taken.
	ada.Post("/api/domains", map[string]any{"domain": "victim.test"}).Expect(201)
	ada.Put("/api/pages/"+adaPage, update).Problem(409, "conflict")

	// hook: sql the TXT lookup uses the system resolver, which a test cannot answer
	s.Exec("UPDATE domains SET verified = 1 WHERE domain = $1 AND workspace_id = $2", "victim.test", ada.Workspace)
	ada.Put("/api/pages/"+adaPage, update).Expect(200).Eq("hostname", host)
	eve.Get("/api/link-hosts").Expect(200).Eq("0.id", squat).Eq("0.hostname", squat+".released.invalid").Eq("0.enabled", false)

	// A holder that proves the hostname keeps it.
	// hook: sql the squatter verifies victim.test too
	s.Exec("UPDATE domains SET verified = 1")
	eve.Put("/api/link-hosts/"+squat, map[string]any{"hostname": host}).Problem(409, "conflict")
	ada.Get("/api/pages/"+adaPage).Expect(200).Eq("hostname", host)
}

// A short-link host takes a hostname from an unverified status page of another
// workspace. That page loses its hostname, as when a status page takes it.
func TestALinkHostTakesAHostnameFromAnUnverifiedStatusPage(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	ada := s.Owner()
	eve := s.Editor()
	const host = "go.victim.test"
	evePage := map[string]any{"project_id": eve.Project, "title": "Eve", "slug": "eve-status", "hostname": host, "monitor_ids": []any{}}

	squat := create(t, eve, "/api/pages", evePage)

	// Without a verified domain, the hostname stays taken.
	ada.Post("/api/domains", map[string]any{"domain": "victim.test"}).Expect(201)
	ada.Post("/api/link-hosts", map[string]any{"hostname": host}).Problem(409, "conflict")

	// hook: sql the TXT lookup uses the system resolver, which a test cannot answer
	s.Exec("UPDATE domains SET verified = 1 WHERE domain = $1 AND workspace_id = $2", "victim.test", ada.Workspace)
	ada.Post("/api/link-hosts", map[string]any{"hostname": host}).Expect(201).Eq("hostname", host)
	eve.Get("/api/pages/"+squat).Expect(200).Eq("hostname", nil)

	// A holder that proves the hostname keeps it.
	// hook: sql the squatter verifies victim.test too
	s.Exec("UPDATE domains SET verified = 1")
	eve.Put("/api/pages/"+squat, evePage).Problem(409, "conflict")
	ada.Get("/api/link-hosts").Expect(200).Eq("0.hostname", host)
}
