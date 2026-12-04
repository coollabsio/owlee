package auth

import (
	"strings"
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
)

func cli(t *testing.T, s *harness.Server, stdin string, args ...string) harness.CLIResult {
	t.Helper()
	// hook: cli account commands; SQLite is locked while the server runs, so they run between Stop and Restart
	s.Stop()
	defer s.Restart()
	return s.CLI(stdin, args...)
}

// lastLine is the command's answer; log lines come before it on stdout.
func lastLine(out string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	return lines[len(lines)-1]
}

func TestCliUserCreateReadsThePasswordFromStdin(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	s.Owner()
	out := cli(t, s, harness.Password+"\n", "user", "create", "--email", " Made@Coollabs.io ", "--password-stdin")
	if out.Code != 0 || lastLine(out.Stdout) != "created Made@Coollabs.io" {
		t.Fatalf("create: %+v", out)
	}
	made := s.SignIn("made@coollabs.io", harness.Password)
	made.Get("/api/auth/me").Expect(200).
		Eq("email", "Made@Coollabs.io").
		Eq("display_name", "made").
		Eq("installation_admin", false).
		Eq("workspaces", []any{})

	again := cli(t, s, harness.Password+"\n", "user", "create", "--email", "made@coollabs.io", "--password-stdin")
	if again.Code == 0 || !strings.Contains(again.Stderr, "An account with this email already exists.") {
		t.Fatalf("duplicate create: %+v", again)
	}
	weak := cli(t, s, "short\n", "user", "create", "--email", "weak@coollabs.io", "--password-stdin")
	if weak.Code == 0 {
		t.Fatalf("weak password accepted: %+v", weak)
	}
	login(s, "weak@coollabs.io", "short").Expect(401)
	noTerminal := cli(t, s, harness.Password+"\n", "user", "create", "--email", "tty@coollabs.io")
	if noTerminal.Code == 0 || !strings.Contains(noTerminal.Stderr, "no terminal to ask for the password; pass --password-stdin") {
		t.Fatalf("create without a terminal: %+v", noTerminal)
	}
}

func TestCliUserDisableEndsSessionsAndEnableRestoresSignIn(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Owner()
	createUser(owner, "made@coollabs.io").Expect(201)
	cookie := s.SignIn("made@coollabs.io", harness.Password).Cookie

	out := cli(t, s, "", "user", "disable", "--email", "made@coollabs.io")
	if out.Code != 0 || lastLine(out.Stdout) != "disabled made@coollabs.io" {
		t.Fatalf("disable: %+v", out)
	}
	session(s, cookie).Get("/api/auth/me").Expect(401)
	login(s, "made@coollabs.io", harness.Password).Expect(403).
		Eq("detail", "This account is disabled. Ask an admin to enable it.")

	out = cli(t, s, "", "user", "enable", "--email", "made@coollabs.io")
	if out.Code != 0 || lastLine(out.Stdout) != "enabled made@coollabs.io" {
		t.Fatalf("enable: %+v", out)
	}
	s.SignIn("made@coollabs.io", harness.Password).Get("/api/auth/me").Expect(200)

	root := cli(t, s, "", "user", "disable", "--email", harness.OwnerEmail)
	if root.Code == 0 || !strings.Contains(root.Stderr, "the root account cannot be disabled") {
		t.Fatalf("disable root: %+v", root)
	}
	login(s, harness.OwnerEmail, harness.Password).Expect(200)
	missing := cli(t, s, "", "user", "enable", "--email", "nobody@coollabs.io")
	if missing.Code == 0 || !strings.Contains(missing.Stderr, "no account for nobody@coollabs.io") {
		t.Fatalf("enable unknown: %+v", missing)
	}
}

func TestCliUserSetPasswordEndsEverySessionAndWorksForRoot(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Owner()
	createUser(owner, "made@coollabs.io").Expect(201)
	first := s.SignIn("made@coollabs.io", harness.Password).Cookie
	second := s.SignIn("made@coollabs.io", harness.Password).Cookie

	out := cli(t, s, newPassword+"\n", "user", "set-password", "--email", "made@coollabs.io", "--password-stdin")
	if out.Code != 0 || lastLine(out.Stdout) != "set the password of made@coollabs.io" {
		t.Fatalf("set-password: %+v", out)
	}
	session(s, first).Get("/api/auth/me").Expect(401)
	session(s, second).Get("/api/auth/me").Expect(401)
	login(s, "made@coollabs.io", harness.Password).Expect(401)
	login(s, "made@coollabs.io", newPassword).Expect(200)

	rootCookie := owner.Cookie
	out = cli(t, s, newPassword+"\n", "user", "set-password", "--email", harness.OwnerEmail, "--password-stdin")
	if out.Code != 0 {
		t.Fatalf("set-password root: %+v", out)
	}
	session(s, rootCookie).Get("/api/auth/me").Expect(401)
	login(s, harness.OwnerEmail, newPassword).Expect(200)

	weak := cli(t, s, "short\n", "user", "set-password", "--email", "made@coollabs.io", "--password-stdin")
	if weak.Code == 0 {
		t.Fatalf("weak password accepted: %+v", weak)
	}
	login(s, "made@coollabs.io", newPassword).Expect(200)
}
