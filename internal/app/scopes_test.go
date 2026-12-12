package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/internal/platform"
)

// The scope names are stored in api_tokens.scopes_json, so stored tokens need
// them unchanged. The test also pins their canonical order.
func TestGrantableScopesKeepTheirStoredNames(t *testing.T) {
	want := "errors:read errors:write errors:delete errors:admin replays:read sourcemaps:write " +
		"projects:read projects:write projects:delete status:read status:write status:delete " +
		"agents:read agents:write agents:delete agents:admin notifications:read notifications:write notifications:delete " +
		"insights:read insights:write insights:delete insights:admin flags:read flags:write flags:delete domains:read domains:write domains:delete " +
		"telemetry:read sources:read sources:write sources:delete sources:admin workspace:read workspace:write workspace:delete " +
		"members:read members:write members:delete audit:read privacy:read privacy:delete " +
		"admin:read admin:write admin:delete"
	var got []string
	for _, scope := range GrantableScopes {
		got = append(got, scope.String())
	}
	if strings.Join(got, " ") != want {
		t.Fatalf("scopes:\n%s", strings.Join(got, " "))
	}
	for _, text := range []string{"replays:write", "status:admin", "admin:admin", "telemetry:write", "audit:delete", "privacy:write", "sourcemaps:read", "Errors:read", ""} {
		if _, ok := ParseScope(text); ok {
			t.Errorf("%q parsed", text)
		}
	}
}

func TestScopeFlagsFollowTheProductTable(t *testing.T) {
	scope := func(text string) Scope {
		parsed, ok := ParseScope(text)
		if !ok {
			t.Fatalf("%s does not parse", text)
		}
		return parsed
	}
	for text, want := range map[string][3]bool{
		// editor only, workspace wide, owner only
		"errors:read":         {false, false, false},
		"notifications:read":  {true, true, false},
		"domains:write":       {false, true, false},
		"workspace:read":      {false, false, false},
		"workspace:write":     {false, true, false},
		"workspace:delete":    {false, true, true},
		"members:read":        {false, true, false},
		"audit:read":          {true, true, false},
		"privacy:delete":      {true, true, false},
		"admin:read":          {false, true, false},
		"status:delete":       {false, false, false},
		"projects:write":      {false, false, false},
		"sources:write":       {false, false, false},
		"telemetry:read":      {false, false, false},
		"insights:delete":     {false, false, false},
		"flags:read":          {false, false, false},
		"agents:write":        {false, false, false},
		"replays:read":        {false, false, false},
		"sourcemaps:write":    {false, false, false},
		"notifications:write": {true, true, false},
	} {
		s := scope(text)
		if got := [3]bool{s.EditorOnly(), s.WorkspaceWide(), s.OwnerOnly()}; got != want {
			t.Errorf("%s: %v, want %v", text, got, want)
		}
	}
}

func TestProjectsSQL(t *testing.T) {
	a, b := platform.NewID(), platform.NewID()
	for _, test := range []struct {
		projects Projects
		sql      string
		params   int
	}{
		{AllProjects, "", 0},
		{OnlyProjects(), " AND 1 = 0", 0},
		{Projects{}, " AND 1 = 0", 0},
		{OnlyProjects(a), " AND p.id IN ($3)", 1},
		{OnlyProjects(a, b), " AND p.id IN ($3, $4)", 2},
	} {
		if got := test.projects.SQL("p.id", 3); got != test.sql {
			t.Errorf("SQL %q, want %q", got, test.sql)
		}
		if test.projects.Params() != test.params || len(test.projects.Args()) != test.params {
			t.Errorf("params %d args %d, want %d", test.projects.Params(), len(test.projects.Args()), test.params)
		}
	}
	limited := Member{Limit: &ResourceLimit{Projects: []platform.ID{a}}}
	if limited.RequireVisible(a) != nil || limited.RequireVisible(b) == nil || limited.RequireUnlimited() == nil {
		t.Fatal("limited member")
	}
	if !limited.VisibleProjects().Contains(a) || limited.VisibleProjects().Contains(b) {
		t.Fatal("visible projects")
	}
	// A stored limit with null projects reaches no project.
	nullLimit := Member{Limit: &ResourceLimit{}}
	if nullLimit.RequireVisible(a) == nil || nullLimit.VisibleProjects().Contains(a) {
		t.Fatal("null projects")
	}
	open := Member{}
	if open.RequireVisible(b) != nil || open.RequireUnlimited() != nil || !open.VisibleProjects().All() {
		t.Fatal("unlimited member")
	}
}

// MCP reaches the product routes only.
func TestServeProductSkipsOtherRoutes(t *testing.T) {
	routes := NewRoutes(&App{Config: &platform.Config{}})
	ok := func(w http.ResponseWriter, _ *http.Request) error {
		w.WriteHeader(http.StatusTeapot)
		return nil
	}
	routes.Product(ProductErrors, "GET /error-apps", ok)
	routes.Cookie("GET /api-tokens", ok)
	routes.Open("POST /mcp", ok)
	routes.Cookie("GET /invitations/{id}", ok)
	routes.Product(ProductMembers, "DELETE /invitations/{id}", ok)
	for _, test := range []struct {
		method, path string
		served       bool
	}{
		{"GET", "/api/error-apps", true},
		{"GET", "/api/api-tokens", false},
		{"POST", "/api/mcp", false},
		{"GET", "/api/invitations/x", false},
		{"DELETE", "/api/invitations/x", true},
		{"GET", "/api/nothing", false},
	} {
		recorder := httptest.NewRecorder()
		served := routes.ServeProduct(recorder, httptest.NewRequest(test.method, test.path, nil))
		if served != test.served || served && recorder.Code != http.StatusTeapot {
			t.Errorf("%s %s: served %v, status %d", test.method, test.path, served, recorder.Code)
		}
	}
}
