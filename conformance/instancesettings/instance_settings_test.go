package instancesettings

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
)

// register asks for the registration link and follows it. The link goes out
// by mail, which a test cannot read (see mailSink), so the test swaps the
// stored token hash for one of a token it knows.
func register(t *testing.T, s *harness.Server, email string) *harness.Response {
	t.Helper()
	r := s.Anon().Post("/api/auth/register", map[string]any{"email": email})
	if r.Status != 202 {
		return r
	}
	token := "conformance-" + harness.RandomHex(16)
	sum := sha256.Sum256([]byte(token))
	// hook: sql the register token only travels in the mail
	s.Exec("UPDATE email_tokens SET token_hash = $1 WHERE email = $2 AND purpose = 'register'",
		hex.EncodeToString(sum[:]), strings.ToLower(email))
	return s.Anon().Post("/api/auth/register/complete", map[string]any{
		"token": token, "password": harness.Password, "display_name": "Member",
	})
}

func TestRootOpensRegistrationOnlyAfterSmtpAndMembersCannot(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	root := s.Owner().As("", "")
	sink := newMailSink(t)

	s.Anon().Get("/api/admin/settings").Expect(401)

	settings := root.Get("/api/admin/settings").Expect(200)
	settings.Eq("registration_open", false).Eq("smtp_ready", false).Eq("initialized", true).
		Eq("root_user.email", harness.OwnerEmail).Eq("root_user.display_name", "Ada").Eq("smtp", nil)

	root.Put("/api/admin/settings/registration", map[string]any{"open": true}).Problem(409, "email_not_configured")
	register(t, s, "second@coollabs.io").Problem(403, "registration_closed")

	saved := root.Put("/api/admin/settings/smtp", map[string]any{
		"host":     sink.Host,
		"port":     sink.Port,
		"username": "mailer",
		"password": "secret-pass",
		"from":     "status@example.com",
	}).Expect(200)
	saved.Eq("smtp.source", "saved").Eq("smtp.has_password", true).Eq("smtp_ready", true)
	if strings.Contains(saved.Text(), "secret-pass") {
		t.Fatalf("settings leak the SMTP password\n%s", saved.Text())
	}

	root.Put("/api/admin/settings/registration", map[string]any{"open": true}).Expect(200).Eq("registration_open", true)
	s.Anon().Get("/api/meta").Expect(200).Eq("signup_open", true)

	member := register(t, s, "second@coollabs.io").Expect(201)
	member.Eq("workspaces", []any{}).Eq("root", false).Eq("installation_admin", false)
	sink.waitFor(t, 1)
	memberC := s.Anon()
	memberC.Cookie = member.Cookie("owlee_session")
	if memberC.Cookie == "" {
		t.Fatal("register complete did not sign in")
	}

	memberC.Get("/api/admin/settings").Expect(403)
	memberC.Put("/api/admin/settings/registration", map[string]any{"open": false}).Expect(403)
	memberC.Get("/api/admin/users").Expect(403)

	memberID := member.Str("id")
	memberC.Put("/api/admin/users/"+memberID+"/admin", map[string]any{"admin": true}).Expect(403)
	root.Put("/api/admin/users/"+memberID+"/admin", map[string]any{"admin": true}).Expect(200).
		Eq("installation_admin", true).Eq("root", false)
	memberC.Get("/api/auth/me").Expect(200).Eq("installation_admin", true).Eq("root", false)

	users := memberC.Get("/api/admin/users").Expect(200)
	found := false
	for i := 0; i < users.Len(""); i++ {
		if users.At(itoa(i)+".root") == true && users.At(itoa(i)+".email") == harness.OwnerEmail {
			found = true
		}
	}
	if !found {
		t.Fatalf("admin users list lacks the root user\n%s", users.Text())
	}
	// Signed in, so active; registered without a workspace.
	listed := -1
	for i := 0; i < users.Len(""); i++ {
		if users.At(itoa(i)+".id") == memberID {
			listed = i
		}
	}
	if listed < 0 {
		t.Fatalf("admin users list lacks the member\n%s", users.Text())
	}
	users.Eq(itoa(listed)+".workspace_count", 0)
	if _, active := users.At(itoa(listed) + ".last_active_at").(string); !active {
		t.Fatalf("the member has no last activity\n%s", users.Text())
	}
	memberC.Put("/api/admin/settings/registration", map[string]any{"open": false}).Expect(403)

	rootID := settings.Str("root_user.id")
	root.Put("/api/admin/users/"+rootID+"/admin", map[string]any{"admin": false}).Expect(409).
		Eq("detail", "The root user stays an installation admin.")
	root.Put("/api/admin/users/"+memberID+"/admin", map[string]any{"admin": false}).Expect(200).
		Eq("installation_admin", false)

	root.Delete("/api/admin/settings/smtp").Expect(200).
		Eq("registration_open", false).Eq("smtp_ready", false).Eq("smtp", nil)
	s.Anon().Get("/api/meta").Expect(200).Eq("signup_open", false)
	register(t, s, "third@coollabs.io").Problem(403, "registration_closed")
	root.Put("/api/admin/settings/registration", map[string]any{"open": true}).Problem(409, "email_not_configured")
}

func TestEnvironmentSmtpCanOpenRegistrationAndClearingStillClosesIt(t *testing.T) {
	t.Parallel()
	// hook: env SMTP from the environment counts as a mail server
	s := harness.Start(t,
		harness.Env("OWLEE_SMTP_HOST", "smtp.env.example"),
		harness.Env("OWLEE_SMTP_PORT", "2525"),
		harness.Env("OWLEE_SMTP_USERNAME", "env-user"),
		harness.Env("OWLEE_SMTP_PASSWORD", "env-secret"),
		harness.Env("OWLEE_SMTP_FROM", "env@example.com"),
	)
	root := s.Owner().As("", "")

	settings := root.Get("/api/admin/settings").Expect(200)
	settings.Eq("smtp_ready", true).Eq("smtp.source", "environment").Eq("smtp.host", "smtp.env.example")
	if strings.Contains(settings.Text(), "env-secret") {
		t.Fatalf("settings leak the SMTP password\n%s", settings.Text())
	}

	root.Put("/api/admin/settings/registration", map[string]any{"open": true}).Expect(200).Eq("registration_open", true)
	register(t, s, "env@coollabs.io").Expect(201)

	root.Delete("/api/admin/settings/smtp").Expect(200).
		Eq("registration_open", false).Eq("smtp.source", "environment").Eq("smtp_ready", true)
	register(t, s, "later@coollabs.io").Problem(403, "registration_closed")
}

func TestOnlyAnAdminReadsTheUpdateStatus(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	root := s.Owner().As("", "")

	s.Anon().Get("/api/admin/update").Expect(401)

	version := s.CLI("", "--version")
	current := strings.TrimPrefix(strings.TrimSpace(version.Stdout), "owlee ")
	if version.Code != 0 || current == "" {
		t.Fatalf("owlee --version: %d %q %q", version.Code, version.Stdout, version.Stderr)
	}
	// The harness turns the check off, so no release is newer.
	root.Get("/api/admin/update").Expect(200).
		Eq("current_version", current).Eq("latest_version", nil).Eq("release_url", nil)
}
