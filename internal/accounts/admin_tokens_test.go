package accounts_test

import (
	"net/http"
	"testing"

	"github.com/coollabsio/owlee/internal/apptest"
)

// These tests change the instance's root user, so they run on their own
// SQLite file only, as the Rust tests do.

func adminCreateToken(t *testing.T, env *apptest.Env, session apptest.Session, scopes ...string) tokReply {
	t.Helper()
	return tokCall(t, env, "POST", "/api/api-tokens",
		`{"name":"Admin","scopes":`+tokEncode(t, scopes)+`,"expires_in_days":null}`, tokCookie(session)...)
}

func adminToken(t *testing.T, env *apptest.Env, session apptest.Session, scopes ...string) []tokHeader {
	t.Helper()
	reply := adminCreateToken(t, env, session, scopes...)
	tokStatus(t, "create admin token", reply, http.StatusCreated)
	return tokBearer(tokString(t, reply.body, "token"))
}

func adminMakeRoot(t *testing.T, env *apptest.Env, session apptest.Session) {
	t.Helper()
	tokExec(t, env, "UPDATE installation_state SET root_user_id = $1 WHERE id = 1", session.UserID.String())
}

func TestAdminARootTokenWithAdminWriteOpensRegistration(t *testing.T) {
	env := apptest.New(t)
	root := env.EditorSession(t)
	adminMakeRoot(t, env, root)
	admin := adminToken(t, env, root, "admin:write")

	reply := tokCall(t, env, "PUT", "/api/admin/settings/smtp",
		`{"host":"smtp.example.com","port":587,"from":"owlee@example.com"}`, admin...)
	tokStatus(t, "save SMTP", reply, http.StatusOK)
	reply = tokCall(t, env, "PUT", "/api/admin/settings/registration", `{"open":true}`, admin...)
	tokStatus(t, "open registration", reply, http.StatusOK)
	tokExpect(t, "registration open", tokGet(reply.body, "registration_open"), `true`)

	reply = tokCall(t, env, "GET", "/api/admin/settings", "", admin...)
	tokStatus(t, "read settings without admin:read", reply, http.StatusForbidden)
	tokExpect(t, "read settings code", tokGet(reply.body, "code"), `"missing_scope"`)

	other := adminToken(t, env, root, "errors:read")
	reply = tokCall(t, env, "GET", "/api/admin/users", "", other...)
	tokStatus(t, "errors token lists users", reply, http.StatusForbidden)
	tokExpect(t, "errors token code", tokGet(reply.body, "code"), `"missing_scope"`)
}

func TestAdminOnlyAnInstallationAdminCanCreateAnAdminToken(t *testing.T) {
	env := apptest.New(t)
	owner := env.EditorSession(t)

	reply := adminCreateToken(t, env, owner, "admin:read")
	tokStatus(t, "owner asks for admin:read", reply, http.StatusUnprocessableEntity)
	tokString(t, reply.body, "fields", "scopes")
}

func TestAdminAnInstallationAdminTokenStaysOffRootOnlyRoutes(t *testing.T) {
	env := apptest.New(t)
	root := env.EditorSession(t)
	adminMakeRoot(t, env, root)
	admin := env.EditorSession(t)
	tokExec(t, env, "UPDATE users SET installation_admin = $1 WHERE id = $2", 1, admin.UserID.String())
	token := adminToken(t, env, admin, "admin:read", "admin:write")

	reply := tokCall(t, env, "GET", "/api/admin/users", "", token...)
	tokStatus(t, "list users", reply, http.StatusOK)
	reply = tokCall(t, env, "GET", "/api/admin/settings", "", token...)
	tokStatus(t, "read root settings", reply, http.StatusForbidden)
	if tokGet(reply.body, "code") == "missing_scope" {
		t.Fatalf("root settings refuse the admin, not the scope: %s", reply.raw)
	}
	reply = tokCall(t, env, "PUT", "/api/admin/users/"+admin.UserID.String()+"/admin", `{"admin":true}`, token...)
	tokStatus(t, "change own admin flag", reply, http.StatusForbidden)
}
