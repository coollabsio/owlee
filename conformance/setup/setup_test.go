package setup

import (
	"net/url"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
)

func ownerBody(token string) map[string]any {
	return map[string]any{
		"token":        token,
		"email":        "owner@coollabs.io",
		"password":     harness.Password,
		"display_name": "Owner",
	}
}

func registerBody(email string) map[string]any {
	return map[string]any{"email": email, "password": harness.Password, "display_name": "Second"}
}

// cli runs a setup-token command. SQLite is locked while the server runs.
func cli(t *testing.T, s *harness.Server, args ...string) harness.CLIResult {
	t.Helper()
	// hook: cli setup-token init and rotate exist only on the command line
	s.Stop()
	defer s.Restart()
	return s.CLI("", append([]string{"setup-token"}, args...)...)
}

// lastLine is the command's answer; log lines come before it on stdout.
func lastLine(out string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	return lines[len(lines)-1]
}

func tokenOf(t *testing.T, setupURL, origin string) string {
	t.Helper()
	if !strings.HasPrefix(setupURL, origin+"/setup?token=") {
		t.Fatalf("setup URL %q does not start with %s/setup?token=", setupURL, origin)
	}
	u, err := url.Parse(setupURL)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get("token")
}

func TestSetupSucceedsOnceAndPublicSignupStaysClosed(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	anon := s.Anon()
	anon.Get("/api/meta").Expect(200).Eq("signup_open", false).Eq("setup_complete", false).Eq("demo", nil)
	anon.Get("/api/setup/status").Expect(200).Eq("complete", false)
	anon.Post("/api/auth/register", map[string]any{"email": "ada@coollabs.io", "password": harness.Password, "display_name": "Ada"}).
		Problem(403, "registration_closed")

	wrong := anon.Post("/api/setup/complete", ownerBody("not-the-token")).Problem(401, "invalid_setup_token")
	if len(wrong.Header.Values("Set-Cookie")) != 0 {
		t.Fatalf("a wrong token set cookies: %v", wrong.Header.Values("Set-Cookie"))
	}

	done := anon.Post("/api/setup/complete", ownerBody(s.SetupToken())).Expect(201).
		Missing("role").
		Eq("workspaces.0.name", "My workspace").
		Eq("workspaces.0.role", "owner").
		Eq("root", true).
		Eq("installation_admin", true).
		Eq("email", "owner@coollabs.io")
	owner := s.Anon()
	owner.Cookie = done.Cookie("owlee_session")
	owner.Get("/api/auth/me").Expect(200).Eq("email", "owner@coollabs.io").Eq("root", true)

	anon.Post("/api/setup/complete", ownerBody(s.SetupToken())).Problem(409, "setup_unavailable")
	anon.Post("/api/auth/register", registerBody("second@coollabs.io")).Problem(403, "registration_closed")
	anon.Get("/api/meta").Expect(200).Eq("setup_complete", true).Eq("signup_open", false)
	anon.Get("/api/setup/status").Expect(200).Eq("complete", true)
}

func TestEnvOpenSignupDoesNotOpenRegistration(t *testing.T) {
	t.Parallel()
	// hook: env OWLEE_OPEN_SIGNUP is accepted but must not open registration
	s := harness.Start(t, harness.Env("OWLEE_OPEN_SIGNUP", "true"))
	anon := s.Anon()
	anon.Post("/api/auth/register", map[string]any{"email": "ada@coollabs.io", "password": harness.Password}).
		Problem(403, "registration_closed")
	anon.Post("/api/setup/complete", ownerBody(s.SetupToken())).Expect(201)
	anon.Post("/api/auth/register", registerBody("second@coollabs.io")).Problem(403, "registration_closed")
	anon.Get("/api/meta").Expect(200).Eq("signup_open", false)
}

func TestRotateIssuesANewUnusedTokenAndRefusesAfterSetup(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	first := s.SetupToken()
	if first == "" {
		t.Fatalf("no setup URL on stderr\n%s", s.Logs())
	}

	repeated := cli(t, s, "init")
	if repeated.Code != 0 || lastLine(repeated.Stdout) != "setup token already exists or setup is complete" {
		t.Fatalf("init with a live token: %+v", repeated)
	}
	origin := s.EnvValue("OWLEE_PUBLIC_ORIGIN")
	rotated := cli(t, s, "rotate")
	if rotated.Code != 0 {
		t.Fatalf("rotate: %+v", rotated)
	}
	token := tokenOf(t, lastLine(rotated.Stdout), origin)
	if token == first {
		t.Fatal("rotate returned the same token")
	}
	if n := strings.Count(s.Logs(), "Initial setup URL"); n != 1 {
		t.Fatalf("a restart printed a setup URL while a rotated token is live\n%s", s.Logs())
	}

	s.Anon().Post("/api/setup/complete", ownerBody(first)).Problem(401, "invalid_setup_token")
	done := s.Anon().Post("/api/setup/complete", ownerBody(token)).Expect(201).Eq("root", true)
	if done.Cookie("owlee_session") == "" {
		t.Fatal("setup set no session cookie")
	}

	refused := cli(t, s, "rotate")
	if refused.Code == 0 || !strings.Contains(refused.Stderr, "setup is already complete and cannot run again") {
		t.Fatalf("rotate after setup: %+v", refused)
	}
	after := cli(t, s, "init")
	if after.Code != 0 || lastLine(after.Stdout) != "setup token already exists or setup is complete" {
		t.Fatalf("init after setup: %+v", after)
	}
}

func TestSetupTokenCommandsUseTheGivenOrigin(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	rotated := cli(t, s, "rotate", "--origin", "https://status.example.com")
	if rotated.Code != 0 {
		t.Fatalf("rotate: %+v", rotated)
	}
	token := tokenOf(t, lastLine(rotated.Stdout), "https://status.example.com")

	// hook: sql drop the unused token so init has one to issue
	s.Exec("DELETE FROM setup_tokens")
	issued := cli(t, s, "init", "--origin", "https://status.example.com")
	if issued.Code != 0 {
		t.Fatalf("init: %+v", issued)
	}
	fresh := tokenOf(t, lastLine(issued.Stdout), "https://status.example.com")
	if fresh == token {
		t.Fatal("init returned the deleted token")
	}
	s.Anon().Post("/api/setup/complete", ownerBody(token)).Problem(401, "invalid_setup_token")
	s.Anon().Post("/api/setup/complete", ownerBody(fresh)).Expect(201)
}

func TestSessionCookieAuthenticates(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	done := s.Anon().Post("/api/setup/complete", ownerBody(s.SetupToken())).Expect(201)
	cookie := done.Cookie("owlee_session")
	if !strings.HasPrefix(cookie, "owlee_session=") || cookie == "owlee_session=" {
		t.Fatalf("session cookie %q", cookie)
	}
	c := s.Anon()
	c.Cookie = cookie
	c.Get("/api/auth/me").Expect(200)
}
