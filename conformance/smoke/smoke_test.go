package smoke

import (
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
)

func TestHarnessUsers(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	s.Anon().Get("/api/health/ready").Expect(200).Eq("status", "ok").Eq("database", s.Backend())
	owner := s.Owner()
	owner.Get("/api/auth/me").Expect(200).Eq("email", harness.OwnerEmail).Eq("root", true)
	editor := s.Editor()
	editor.Get("/api/workspaces").Expect(200).Eq("0.name", "Test workspace").Eq("0.role", "owner")
	if n := editor.Get("/api/workspaces").Len(""); n != 1 {
		t.Fatalf("editor has %d workspaces", n)
	}
	member := s.Member(editor)
	member.Get("/api/workspaces").Expect(200).Eq("0.id", editor.Workspace).Eq("0.role", "member")
	var n int
	if err := s.DB().QueryRow("SELECT COUNT(*) FROM users WHERE email LIKE $1", "%@example.com").Scan(&n); err != nil || n != 2 {
		t.Fatalf("direct sql: n=%d err=%v", n, err)
	}
}
