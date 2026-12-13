package workspaces

import (
	"strings"
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
)

// API token cases of the workspace routes.

func newToken(c *harness.Client, scopes []string, resources any) *harness.Client {
	created := c.Post("/api/api-tokens", map[string]any{
		"name": "CI", "scopes": scopes, "expires_in_days": nil, "resources": resources,
	}).Expect(201)
	return c.WithBearer(created.Str("token"))
}

var settingsScopes = []string{
	"projects:read",
	"projects:write",
	"projects:delete",
	"workspace:read",
	"workspace:write",
	"members:read",
	"members:delete",
	"audit:read",
}

func TestALimitedTokenSeesItsProjectsAndNoWorkspaceSettings(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Editor()
	shop := owner.Project
	billing := owner.Post("/api/projects", map[string]any{"name": "Billing"}).Expect(201).Str("id")
	limit := map[string]any{"projects": []string{billing}, "error_apps": []string{}}
	// Workspace-wide scopes cannot go with a resource limit.
	owner.Post("/api/api-tokens", map[string]any{
		"name": "CI", "scopes": settingsScopes, "expires_in_days": nil, "resources": limit,
	}).Expect(422)
	limited := newToken(owner, settingsScopes[:4], limit)

	eqStrings(t, "projects", names(t, limited.Get("/api/projects").Expect(200)), "Billing")
	limited.Put("/api/projects/"+shop, map[string]any{"name": "Shop"}).Expect(404)
	limited.Delete("/api/projects/" + shop).Expect(404)
	limited.Put("/api/projects/"+billing, map[string]any{"name": "Invoices"}).Expect(200)

	limited.Get("/api/workspace").Expect(200).Eq("id", owner.Workspace).Eq("role", "owner")

	limited.Post("/api/projects", map[string]any{"name": "API"}).Problem(403, "resource_not_allowed")
}

func TestTheAuditLogPagesNewestFirstForEditors(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Editor()
	member := s.Member(owner)
	token := newToken(owner, settingsScopes, nil)
	for _, name := range []string{"API", "Web"} {
		token.Post("/api/projects", map[string]any{"name": name}).Expect(201)
	}
	token.Put("/api/workspace", map[string]any{"name": "Renamed"}).Expect(200)
	token.Get("/api/workspace").Expect(200).Eq("name", "Renamed")

	// The member's invitation.accepted row has the member as its actor.
	ours := []string{}
	uri := "/api/audit?limit=2"
	for {
		page := token.Get(uri).Expect(200)
		for i := 0; i < page.Len("items"); i++ {
			action := page.Str("items." + itoa(i) + ".action")
			if strings.HasPrefix(action, "project.") || strings.HasPrefix(action, "workspace.") {
				page.Eq("items."+itoa(i)+".actor.id", owner.UserID)
				ours = append(ours, action)
			}
		}
		cursor, ok := page.At("next_cursor").(string)
		if !ok {
			break
		}
		uri = "/api/audit?limit=2&cursor=" + cursor
	}
	eqStrings(t, "audit", ours, "workspace.renamed", "project.created", "project.created", "workspace.created")

	owner.Get("/api/audit").Expect(200)
	member.Get("/api/audit").Expect(403)
}

func TestAnAdminTokenInvitesAndChangesRolesButOnlyTheOwnerDeletesTheWorkspace(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Editor()
	admin := s.Member(owner)
	member := s.Member(owner)
	adminURI := membershipURI(t, owner, admin.UserID)
	memberURI := membershipURI(t, owner, member.UserID)
	owner.Put(adminURI, map[string]any{"role": "admin"}).Expect(200)
	token := newToken(admin, []string{"members:read", "members:write"}, nil)

	token.Post("/api/invitations", map[string]any{"email": "new@example.com", "role": "member"}).Expect(201)
	owner.Get("/api/invitations").Expect(200).Eq("0.email", "new@example.com")

	token.Put(memberURI, map[string]any{"role": "owner"}).Expect(422)
	token.Put(memberURI, map[string]any{"role": "admin"}).Expect(200).Eq("role", "admin")

	// An admin cannot choose `workspace:delete` (see api_tokens), and the route
	// itself refuses anyone but the owner.
	admin.Delete("/api/workspace").Problem(403, "forbidden")
	newToken(owner, []string{"workspace:delete"}, nil).Delete("/api/workspace").Expect(204)
	owner.Get("/api/workspace").Expect(404)
}

func TestAnAdminTokenThatRemovesItsOwnMemberStopsWorking(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Editor()
	admin := s.Member(owner)
	uri := membershipURI(t, owner, admin.UserID)
	owner.Put(uri, map[string]any{"role": "admin"}).Expect(200)
	token := newToken(admin, []string{"members:read", "members:delete", "workspace:read"}, nil)

	token.Delete(uri).Expect(204)
	token.Get("/api/workspace").Expect(401)
}
