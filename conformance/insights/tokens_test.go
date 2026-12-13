package insights

import (
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
)

// API token cases of the insights routes.

func token(c *harness.Client, scopes []string, resources any) *harness.Client {
	secret := c.Post("/api/api-tokens", map[string]any{"name": "CI", "scopes": scopes, "expires_in_days": nil, "resources": resources}).
		Expect(201).Str("token")
	return c.S.Anon().WithBearer(secret)
}

func only(project string) map[string]any {
	return map[string]any{"projects": []string{project}, "error_apps": []string{}}
}

func ids(t *testing.T, r *harness.Response) []string {
	t.Helper()
	r.Expect(200)
	out := []string{}
	for i := 0; i < r.Len(""); i++ {
		out = append(out, r.Str(itoa(i)+".id"))
	}
	return out
}

func wantIDs(t *testing.T, r *harness.Response, want ...string) {
	t.Helper()
	if got := ids(t, r); !harness.JSONEqual(got, want) {
		t.Fatalf("GET %s ids = %v, want %v", r.Path, got, want)
	}
}

func TestALimitedTokenReachesOnlyTheSitesAndLinksOfItsProjects(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	blog := editor.Post("/api/projects", map[string]any{"name": "Blog"}).Expect(201).Str("id")
	shopSite := createSite(editor, "coolify.io").Str("id")
	blogSite := editor.Post("/api/sites", map[string]any{"project_id": blog, "name": "Blog", "domain": "blog.example"}).Expect(201).Str("id")
	shopLink := createLink(editor, "go.shop.test", "shop").Str("id")
	shopHost := editor.Post("/api/link-hosts", map[string]any{"hostname": "l.coolify.io", "site_id": shopSite}).Expect(201).Str("id")
	blogHost := editor.Post("/api/link-hosts", map[string]any{"hostname": "go.blog.test", "site_id": blogSite}).Expect(201)
	markVerified(s, blogHost)
	blogLink := editor.Post("/api/links", map[string]any{
		"project_id": blog, "host_id": blogHost.Str("id"), "slug": "blog", "destination": "https://example.org",
	}).Expect(201).Str("id")

	limited := token(editor, []string{"insights:read", "insights:write", "insights:delete"}, only(editor.Project))
	wantIDs(t, limited.Get("/api/sites"), shopSite)
	wantIDs(t, limited.Get("/api/links"), shopLink)
	// The host without a site is workspace-wide, so the limit hides it too.
	wantIDs(t, limited.Get("/api/link-hosts"), shopHost)
	limited.Get("/api/sites?project=" + blog).Expect(404)

	limited.Get("/api/sites/" + shopSite).Expect(200)
	for _, path := range []string{"/api/sites/" + blogSite, "/api/sites/" + blogSite + "/overview", "/api/links/" + blogLink} {
		limited.Get(path).Expect(404)
	}
	limited.Put("/api/link-hosts/"+blogHost.Str("id"), map[string]any{"hostname": "go.blog.test", "site_id": blogSite}).Expect(404)

	limited.Post("/api/sites", map[string]any{"project_id": blog, "name": "Blog", "domain": "blog2.example"}).
		Problem(403, "resource_not_allowed")
	limited.Post("/api/link-hosts", map[string]any{"hostname": "go.new.example"}).Problem(403, "resource_not_allowed")
	limited.Post("/api/sites", map[string]any{"project_id": editor.Project, "name": "Shop", "domain": "shop.example"}).Expect(201)
}

func TestInsightsTokensNeedTheScope(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	site := createSite(editor, "coolify.io").Str("id")
	read := token(editor, []string{"insights:read"}, nil)

	read.Get("/api/sites/" + site).Expect(200)
	read.Put("/api/sites/"+site, map[string]any{"name": "Docs", "domain": "coolify.io"}).Problem(403, "missing_scope")
	for _, check := range [][3]string{
		{"GET", "/api/domains", "domains:read"},
		{"DELETE", "/api/sites/" + site + "/analytics", "insights:admin"},
	} {
		read.Do(check[0], check[1], nil).Expect(403).Eq("detail", "This token needs the "+check[2]+" scope.")
	}

	editor.Put("/api/sites/"+site+"/public", map[string]any{"enabled": true, "slug": "open-stats", "threshold": 0, "sections": []string{}}).
		Expect(200)
	read.Get("/api/public/sites/open-stats/overview").Expect(200)
}

// The domain of a site is its origin allow-list, and the PostHog links let
// the site's public token send into an error app or a log source, so they
// change who can send data and need admin access.
func TestChangingWhoCanSendToASiteNeedsAdminAccess(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	site := createSite(editor, "coolify.io").Str("id")
	write := token(editor, []string{"insights:read", "insights:write"}, nil)
	admin := token(editor, []string{"insights:read", "insights:write", "insights:admin"}, nil)
	needsAdmin := "This token needs the insights:admin scope."

	write.Put("/api/sites/"+site, map[string]any{"name": "Docs", "domain": "coolify.io"}).Expect(200)
	write.Put("/api/sites/"+site, map[string]any{"name": "Docs", "domain": "attacker.example"}).
		Expect(403).Eq("code", "missing_scope").Eq("detail", needsAdmin)
	for _, path := range []string{"/posthog-errors", "/posthog-logs"} {
		body := map[string]any{"posthog_error_app_id": nil}
		if path == "/posthog-logs" {
			body = map[string]any{"posthog_log_source_id": nil}
		}
		write.Put("/api/sites/"+site+path, body).Expect(403).Eq("code", "missing_scope").Eq("detail", needsAdmin)
		admin.Put("/api/sites/"+site+path, body).Expect(200)
	}
	admin.Put("/api/sites/"+site, map[string]any{"name": "Docs", "domain": "docs.coolify.io"}).Expect(200)
	editor.Put("/api/sites/"+site, map[string]any{"name": "Docs", "domain": "coolify.io"}).Expect(200)
}

func TestALimitedTokenResetsOnlyTheAnalyticsOfSitesItSees(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	blog := editor.Post("/api/projects", map[string]any{"name": "Blog"}).Expect(201).Str("id")
	shopSite := createSite(editor, "coolify.io").Str("id")
	blogSite := editor.Post("/api/sites", map[string]any{"project_id": blog, "name": "Blog", "domain": "blog.example"}).Expect(201).Str("id")
	limited := token(editor, []string{"insights:admin"}, only(editor.Project))

	limited.Delete("/api/sites/" + blogSite + "/analytics").Expect(404)
	limited.Delete("/api/sites/" + shopSite + "/analytics").Expect(204)
}

func TestALimitedTokenCannotPutALinkOnAHiddenHost(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	blog := editor.Post("/api/projects", map[string]any{"name": "Blog"}).Expect(201).Str("id")
	shopSite := createSite(editor, "coolify.io").Str("id")
	blogSite := editor.Post("/api/sites", map[string]any{"project_id": blog, "name": "Blog", "domain": "blog.example"}).Expect(201).Str("id")
	shopHost := editor.Post("/api/link-hosts", map[string]any{"hostname": "l.coolify.io", "site_id": shopSite}).Expect(201).Str("id")
	blogHost := editor.Post("/api/link-hosts", map[string]any{"hostname": "go.blog.test", "site_id": blogSite}).Expect(201).Str("id")
	// hook: sql the TXT lookup uses the system resolver, which a test cannot answer
	s.Exec("UPDATE domains SET verified = 1")
	limited := token(editor, []string{"insights:read", "insights:write"}, only(editor.Project))
	link := func(host, slug string) map[string]any {
		return map[string]any{"project_id": editor.Project, "host_id": host, "slug": slug, "destination": "https://example.org"}
	}

	limited.Post("/api/links", link(blogHost, "a")).Expect(404)
	created := limited.Post("/api/links", link(shopHost, "b")).Expect(201).Str("id")
	limited.Put("/api/links/"+created, link(blogHost, "b")).Expect(404)
	limited.Get("/api/links/"+created).Expect(200).Eq("host_id", shopHost)
}

// A host can carry links of projects other than its site's, and they go with
// the host, so a limited token cannot change or delete a host with a hidden link.
func TestALimitedTokenCannotDeleteTheLinksOfHiddenProjectsWithTheirHost(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	blog := editor.Post("/api/projects", map[string]any{"name": "Blog"}).Expect(201).Str("id")
	shopSite := createSite(editor, "coolify.io").Str("id")
	host := editor.Post("/api/link-hosts", map[string]any{"hostname": "l.coolify.io", "site_id": shopSite}).Expect(201)
	// hook: sql the TXT lookup uses the system resolver, which a test cannot answer
	s.Exec("UPDATE domains SET verified = 1")
	blogLink := editor.Post("/api/links", map[string]any{
		"project_id": blog, "host_id": host.Str("id"), "slug": "blog", "destination": "https://example.org",
	}).Expect(201).Str("id")
	limited := token(editor, []string{"insights:read", "insights:write", "insights:delete"}, only(editor.Project))
	wantIDs(t, limited.Get("/api/link-hosts"), host.Str("id"))

	limited.Put("/api/link-hosts/"+host.Str("id"), map[string]any{"hostname": "l.coolify.io", "site_id": shopSite, "enabled": false}).
		Problem(403, "resource_not_allowed")
	limited.Delete("/api/link-hosts/"+host.Str("id")).Problem(403, "resource_not_allowed")
	editor.Get("/api/links/"+blogLink).Expect(200).Eq("host_id", host.Str("id"))
	editor.Get("/api/link-hosts").Expect(200).Eq("0.id", host.Str("id")).Eq("0.enabled", true)

	editor.Delete("/api/links/" + blogLink).Expect(204)
	limited.Delete("/api/link-hosts/" + host.Str("id")).Expect(204)
}

// Domains gate ingest for the whole workspace, so a limited token gets 403.
func TestALimitedTokenCannotReachDomains(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	domain := editor.Post("/api/domains", map[string]any{"domain": "gate.example"}).Expect(201).Str("id")
	scopes := []string{"domains:read", "domains:write", "domains:delete"}
	editor.Post("/api/api-tokens", map[string]any{"name": "CI", "scopes": scopes, "expires_in_days": nil, "resources": only(editor.Project)}).
		Expect(422)
	created := editor.Post("/api/api-tokens", map[string]any{"name": "CI", "scopes": scopes, "expires_in_days": nil}).Expect(201)
	bearer := s.Anon().WithBearer(created.Str("token"))
	wantIDs(t, bearer.Get("/api/domains"), domain)

	// hook: sql the API refuses to create a limited domains token, so the limit is set on a stored one
	s.Exec("UPDATE api_tokens SET resources_json = $1 WHERE id = $2", `{"projects":["`+editor.Project+`"],"error_apps":[]}`, created.Str("id"))
	bearer.Get("/api/domains").Problem(403, "resource_not_allowed")
	bearer.Post("/api/domains", map[string]any{"domain": "more.example"}).Problem(403, "resource_not_allowed")
	bearer.Post("/api/domains/"+domain+"/verify", nil).Problem(403, "resource_not_allowed")
	bearer.Delete("/api/domains/"+domain).Problem(403, "resource_not_allowed")
	s.Exec("UPDATE api_tokens SET resources_json = NULL WHERE id = $1", created.Str("id"))
	bearer.Delete("/api/domains/" + domain).Expect(204)
}
