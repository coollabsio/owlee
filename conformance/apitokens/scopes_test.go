package apitokens

import (
	"slices"
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
)

// allScopes is every grantable scope, in canonical order. The names are the API contract.
var allScopes = []string{
	"errors:read",
	"errors:write",
	"errors:delete",
	"replays:read",
	"sourcemaps:write",
	"projects:read",
	"projects:write",
	"projects:delete",
	"status:read",
	"status:write",
	"status:delete",
	"agents:read",
	"agents:write",
	"agents:delete",
	"notifications:read",
	"notifications:write",
	"notifications:delete",
	"insights:read",
	"insights:write",
	"insights:delete",
	"flags:read",
	"flags:write",
	"flags:delete",
	"domains:read",
	"domains:write",
	"domains:delete",
	"telemetry:read",
	"sources:read",
	"sources:write",
	"sources:delete",
	"workspace:read",
	"workspace:write",
	"workspace:delete",
	"members:read",
	"members:write",
	"members:delete",
	"audit:read",
	"privacy:read",
	"privacy:delete",
}

func createMonitor(editor *harness.Client, projectID, name string) string {
	return editor.Post("/api/monitors", map[string]any{
		"name":              name,
		"job_type":          "http",
		"url":               "https://example.com/health",
		"interval_seconds":  60,
		"timeout_ms":        3000,
		"failure_threshold": 1,
		"project_id":        projectID,
	}).Expect(201).Str("id")
}

func TestEveryScopeRoundTrips(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	reversed := slices.Clone(allScopes)
	slices.Reverse(reversed)
	createToken(t, editor, reversed...).Eq("scopes", allScopes)
	editor.Get("/api/api-tokens").Expect(200).Eq("0.scopes", allScopes)
	createLimited(editor, []string{"telemetry:write"}, nil).Expect(422)
}

func TestStatusTokensReachStatusRoutesOnly(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	monitor := createMonitor(editor, editor.Project, "API")
	token := s.Anon().WithBearer(createToken(t, editor, "status:read").Str("token"))

	eqStrings(t, "monitors", ids(t, token.Get("/api/monitors").Expect(200), ""), monitor)
	token.Post("/api/monitors", map[string]any{}).Expect(403).
		Eq("detail", "This token needs the status:write scope.")
	token.Post("/api/monitors/test", map[string]any{}).Expect(403).
		Eq("detail", "This token needs the status:write scope.")
	token.Get("/api/dashboard").Problem(403, "token_not_allowed")
}

func TestProjectLimitsNarrowStatusLists(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	shop := editor.Project
	billing := editor.Post("/api/projects", map[string]any{"name": "Billing"}).Expect(201).Str("id")
	createMonitor(editor, shop, "Shop")
	billingMonitor := createMonitor(editor, billing, "Billing")
	created := createLimited(editor, []string{"status:read"},
		map[string]any{"projects": []string{billing}, "error_apps": []string{}}).Expect(201)
	token := s.Anon().WithBearer(created.Str("token"))

	for _, uri := range []string{"/api/monitors", "/api/monitors?project=" + billing} {
		eqStrings(t, uri, ids(t, token.Get(uri).Expect(200), ""), billingMonitor)
	}
	token.Get("/api/monitors?project=" + shop).Expect(404)
}

// A workspace member cannot choose a product whose routes answer 403 to
// members even for read.
func TestMembersCannotChooseAdminOnlyProducts(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	member := s.Member(editor)
	for _, scope := range []string{"notifications:read", "audit:read", "privacy:read"} {
		createLimited(member, []string{scope}, nil).Expect(422).Eq("fields", map[string]any{
			"scopes": "Only a workspace owner or admin can choose notifications, audit, or privacy scopes.",
		})
		createLimited(editor, []string{scope}, nil).Expect(201)
	}
	createLimited(member, []string{"members:read", "workspace:read"}, nil).Expect(201)
}

// A token limited to projects or apps cannot hold a scope on workspace-wide data.
func TestLimitedTokensCannotHoldWorkspaceWideScopes(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	limit := map[string]any{"projects": []string{editor.Project}, "error_apps": []string{}}
	for _, scope := range []string{
		"notifications:read",
		"domains:read",
		"workspace:write",
		"workspace:delete",
		"members:read",
		"members:write",
		"audit:read",
		"privacy:delete",
	} {
		createLimited(editor, []string{"errors:read", scope}, limit).Expect(422).Eq("fields", map[string]any{
			"scopes": "A token limited to projects or apps cannot hold workspace-wide scopes.",
		})
		createLimited(editor, []string{scope}, nil).Expect(201)
	}
	createLimited(editor, []string{"errors:read", "workspace:read"}, limit).Expect(201)
}

// Only the workspace owner can delete the workspace, so only the owner can
// choose `workspace:delete`. A workspace admin gets 422 instead of a token
// that always answers 403.
func TestOnlyTheOwnerCanChooseWorkspaceDelete(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Editor()
	admin := s.Join(owner, "admin", "admin")
	createLimited(admin, []string{"workspace:delete"}, nil).Expect(422).Eq("fields", map[string]any{
		"scopes": "Only the workspace owner can choose the workspace delete scope.",
	})
	createLimited(admin, []string{"workspace:write", "members:write"}, nil).Expect(201)
	createLimited(owner, []string{"workspace:delete"}, nil).Expect(201)
}
