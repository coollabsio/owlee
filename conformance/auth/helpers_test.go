package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"net"
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
)

const newPassword = "a-brand-new-passphrase"

const invalidLink = "This link is invalid or has expired. Ask for a new one."

// openSignup saves a mail server and opens public registration, as Rust's
// permit_signup does. The mail server is a closed local port: the Rust
// binary sends over implicit TLS checked against webpki roots, so no test
// SMTP sink can receive the mail, and tests read the link tokens from the
// database instead.
func openSignup(t *testing.T, s *harness.Server) {
	t.Helper()
	owner := s.Owner()
	owner.Put("/api/admin/settings/smtp", map[string]any{
		"host": "127.0.0.1", "port": closedPort(t), "from": "status@example.com",
	}).Expect(200)
	owner.Put("/api/admin/settings/registration", map[string]any{"open": true}).Expect(200)
}

func closedPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// linkToken stands in for the link in the newest unused mail of purpose to
// email. Only the token's hash is stored, so the test swaps in the hash of a
// token it knows.
func linkToken(t *testing.T, s *harness.Server, purpose, email string) string {
	t.Helper()
	token := harness.RandomHex(32)
	sum := sha256.Sum256([]byte(token))
	var old string
	// hook: sql the link token reaches the user only by mail, which no test sink can receive
	err := s.DB().QueryRow(
		"SELECT token_hash FROM email_tokens WHERE purpose = $1 AND email = $2 AND used_at IS NULL ORDER BY created_at DESC LIMIT 1",
		purpose, email,
	).Scan(&old)
	if err != nil {
		t.Fatalf("no %s token for %s: %v", purpose, email, err)
	}
	s.Exec("UPDATE email_tokens SET token_hash = $1 WHERE token_hash = $2", hex.EncodeToString(sum[:]), old)
	return token
}

// mails counts the link mails of purpose that were issued for email.
func mails(t *testing.T, s *harness.Server, purpose, email string) int {
	t.Helper()
	var n int
	// hook: sql each register or recovery mail stores one link token; the mail itself is unobservable
	if err := s.DB().QueryRow("SELECT COUNT(*) FROM email_tokens WHERE purpose = $1 AND email = $2", purpose, email).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// register signs up email through the public flow and returns its session.
func register(t *testing.T, s *harness.Server, email string) *harness.Client {
	t.Helper()
	s.Anon().Post("/api/auth/register", map[string]any{"email": email}).Expect(202)
	r := s.Anon().Post("/api/auth/register/complete", map[string]any{
		"token":        linkToken(t, s, "register", email),
		"password":     harness.Password,
		"display_name": "Member",
	}).Expect(201)
	return session(s, r.Cookie("owlee_session"))
}

func session(s *harness.Server, cookie string) *harness.Client {
	c := s.Anon()
	c.Cookie = cookie
	return c
}

func login(s *harness.Server, email, password string) *harness.Response {
	return s.Anon().Post("/api/auth/login", map[string]any{"email": email, "password": password})
}

func createUser(by *harness.Client, email string) *harness.Response {
	return by.Post("/api/admin/users", map[string]any{"email": email, "password": harness.Password, "display_name": "Made"})
}
