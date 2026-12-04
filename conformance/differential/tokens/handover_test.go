// Handover of API tokens between the Rust binary (OWLEE_RUST_BIN) and the Go
// binary (OWLEE_GO_BIN) on one database: tokens one binary created answer
// every probe the same in the other, by status, problem code, and, for the
// stable answers, the body. It skips unless both are set.
package tokens

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
)

func TestMain(m *testing.M) {
	// harness.Start reads OWLEE_BIN; each test picks its binary itself.
	if os.Getenv("OWLEE_BIN") == "" {
		os.Setenv("OWLEE_BIN", os.Getenv("OWLEE_RUST_BIN"))
	}
	os.Exit(m.Run())
}

func TestRustTokensWorkInGo(t *testing.T) { handover(t, "OWLEE_RUST_BIN", "OWLEE_GO_BIN") }

func TestGoTokensWorkInRust(t *testing.T) { handover(t, "OWLEE_GO_BIN", "OWLEE_RUST_BIN") }

type probe struct {
	token, method, path string
	body                any
	// The body is the same on both binaries, not only the status.
	stable bool
}

type answer struct {
	status int
	code   string
	body   string
}

func handover(t *testing.T, first, second string) {
	t.Parallel()
	creator, user := os.Getenv(first), os.Getenv(second)
	if creator == "" || user == "" {
		t.Skip("set OWLEE_RUST_BIN and OWLEE_GO_BIN")
	}
	s := harness.Start(t)
	use(s, creator)
	root := s.Owner()
	member := s.Member(root)
	hidden := root.Post("/api/projects", map[string]any{"name": "Hidden"}).Expect(201).Str("id")
	shownApp := root.Post("/api/error-apps", map[string]any{"name": "Shop", "platform": "php", "project_id": root.Project}).Expect(200).Str("id")
	hiddenApp := root.Post("/api/error-apps", map[string]any{"name": "Vault", "platform": "php", "project_id": hidden}).Expect(200).Str("id")
	hiddenSource := root.Post("/api/telemetry-sources", map[string]any{"project_id": hidden, "name": "vault"}).Expect(200).Str("id")

	allScopes := []string{"errors:read", "errors:write", "errors:delete", "replays:read", "sourcemaps:write",
		"projects:read", "projects:write", "projects:delete", "status:read", "status:write", "status:delete",
		"agents:read", "agents:write", "agents:delete", "notifications:read", "notifications:write", "notifications:delete",
		"insights:read", "insights:write", "insights:delete", "domains:read", "domains:write", "domains:delete",
		"telemetry:read", "sources:read", "sources:write", "sources:delete", "workspace:read", "workspace:write",
		"workspace:delete", "members:read", "members:write", "members:delete", "audit:read", "privacy:read",
		"privacy:delete", "admin:read", "admin:write", "admin:delete"}
	// Out of order and repeated: stored in canonical order.
	shuffled := append([]string{"admin:delete", "errors:read"}, allScopes...)
	tokens := map[string]string{
		"full": root.Post("/api/api-tokens", map[string]any{"name": "full", "scopes": shuffled, "expires_in_days": nil}).Expect(201).Str("token"),
		"limited": root.Post("/api/api-tokens", map[string]any{
			"name": "limited", "expires_in_days": nil,
			"scopes":    []string{"telemetry:read", "errors:read", "status:read", "status:write", "insights:read", "projects:read", "projects:write", "sources:read"},
			"resources": map[string]any{"projects": []string{root.Project}, "error_apps": []string{}},
		}).Expect(201).Str("token"),
		"member": member.Post("/api/api-tokens", map[string]any{
			"name": "member", "expires_in_days": nil,
			"scopes": []string{"errors:read", "projects:read", "members:read", "workspace:read", "status:read"},
		}).Expect(201).Str("token"),
	}
	stored := tokenList(root)

	probes := []probe{}
	reads := []string{"/api/projects", "/api/error-apps", "/api/error-apps/" + shownApp, "/api/error-apps/" + hiddenApp,
		"/api/telemetry-sources", "/api/telemetry-sources?project=" + hidden, "/api/monitors", "/api/monitors?project=" + hidden,
		"/api/pages", "/api/incidents", "/api/maintenances", "/api/sites", "/api/links", "/api/link-hosts", "/api/workspace",
		"/api/members", "/api/invitations", "/api/audit", "/api/domains", "/api/notifications", "/api/agents", "/api/logs",
		"/api/traces", "/api/error-issues", "/api/error-replays", "/api/privacy/errors?user=ada%40example.com",
		"/api/admin/settings", "/api/admin/users", "/api/admin/update", "/api/api-tokens", "/api/workspaces",
		"/api/overview", "/api/dashboard", "/api/auth/me", "/api/public/nope"}
	stableReads := map[string]bool{"/api/projects": true, "/api/workspace": true,
		"/api/members": true, "/api/admin/settings": true, "/api/telemetry-sources?project=" + hidden: true}
	for _, name := range []string{"full", "limited", "member"} {
		for _, path := range reads {
			probes = append(probes, probe{token: name, method: "GET", path: path, stable: stableReads[path]})
		}
		probes = append(probes,
			// Writes that leave the database as it was, or are refused.
			probe{token: name, method: "PUT", path: "/api/projects/" + hidden, body: map[string]any{"name": "Hidden"}},
			probe{token: name, method: "PATCH", path: "/api/telemetry-sources/" + hiddenSource, body: map[string]any{"name": "vault"}},
			probe{token: name, method: "POST", path: "/api/projects", body: map[string]any{"name": ""}},
			probe{token: name, method: "PUT", path: "/api/workspace", body: map[string]any{"name": ""}},
			probe{token: name, method: "PUT", path: "/api/admin/settings/registration", body: map[string]any{"open": false}},
			probe{token: name, method: "DELETE", path: "/api/members/" + "00000000000000000000000000000000"},
			probe{token: name, method: "DELETE", path: "/api/error-issues/bulk", body: map[string]any{"ids": []string{}}},
			probe{token: name, method: "POST", path: "/api/mcp", body: map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}, stable: true},
		)
	}

	ask := func(c *harness.Client, p probe) answer {
		r := c.WithBearer(tokens[p.token]).Do(p.method, p.path, p.body)
		got := answer{status: r.Status}
		if code, ok := harness.At(r.JSON, "code").(string); ok {
			got.code = code
		}
		if p.stable || r.Status >= 400 {
			got.body = r.Text()
		}
		return got
	}
	before := make([]answer, len(probes))
	for index, p := range probes {
		before[index] = ask(root, p)
	}

	use(s, user)
	if got := tokenList(root); got != stored {
		t.Errorf("the token list differs after the handover:\n%s\n%s", stored, got)
	}
	var failures []string
	for index, p := range probes {
		after := ask(root, p)
		if after != before[index] {
			failures = append(failures, fmt.Sprintf("%s %s %s: %d %s %.300s, then %d %s %.300s",
				p.token, p.method, p.path, before[index].status, before[index].code, before[index].body,
				after.status, after.code, after.body))
		}
	}
	if len(failures) > 0 {
		t.Fatalf("%d of %d probes differ:\n%s", len(failures), len(probes), strings.Join(failures, "\n"))
	}
	counts := map[string]int{}
	for _, got := range before {
		counts[fmt.Sprintf("%d %s", got.status, got.code)]++
	}
	t.Logf("%d probes answer the same on both binaries: %v", len(probes), counts)
}

// tokenList is the token list without last_used_at, which the probes move.
func tokenList(c *harness.Client) string {
	list := c.Get("/api/api-tokens").Expect(200).JSON.([]any)
	for _, token := range list {
		delete(token.(map[string]any), "last_used_at")
	}
	return harness.Show(list)
}

// use restarts the server with bin on the same database.
func use(s *harness.Server, bin string) {
	s.Stop()
	s.Bin = bin
	s.Restart()
}
