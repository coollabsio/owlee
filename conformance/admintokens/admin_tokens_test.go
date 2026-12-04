// Package admintokens ports apps/server/tests/it/admin_tokens.rs: API tokens
// with the admin scope reach the instance-wide /admin routes with their
// user's own root or installation-admin standing.
package admintokens

import (
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
)

func createToken(c *harness.Client, scopes ...string) *harness.Response {
	return c.Post("/api/api-tokens", map[string]any{"name": "Admin", "scopes": scopes, "expires_in_days": nil})
}

func token(c *harness.Client, scopes ...string) *harness.Client {
	return c.WithBearer(createToken(c, scopes...).Expect(201).Str("token"))
}

func TestARootTokenWithAdminWriteOpensRegistration(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	root := s.Owner()
	admin := token(root, "admin:write")

	admin.Put("/api/admin/settings/smtp", map[string]any{
		"host": "smtp.example.com", "port": 587, "from": "owlee@example.com",
	}).Expect(200)
	admin.Put("/api/admin/settings/registration", map[string]any{"open": true}).Expect(200).
		Eq("registration_open", true)

	admin.Get("/api/admin/settings").Problem(403, "missing_scope")
	token(root, "errors:read").Get("/api/admin/users").Problem(403, "missing_scope")
}

func TestOnlyAnInstallationAdminCanCreateAnAdminToken(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Editor()
	createToken(owner, "admin:read").Expect(422).Eq("fields", map[string]any{
		"scopes": "Only an installation admin can choose admin scopes.",
	})
}

func TestAnInstallationAdminTokenStaysOffRootOnlyRoutes(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	admin := s.Editor()
	s.Owner().Put("/api/admin/users/"+admin.UserID+"/admin", map[string]any{"admin": true}).Expect(200)
	adminToken := token(admin, "admin:read", "admin:write")

	adminToken.Get("/api/admin/users").Expect(200)
	adminToken.Get("/api/admin/settings").Problem(403, "forbidden").
		Eq("detail", "Only the root user can change instance settings.")
	adminToken.Put("/api/admin/users/"+admin.UserID+"/admin", map[string]any{"admin": true}).Problem(403, "forbidden")
}
