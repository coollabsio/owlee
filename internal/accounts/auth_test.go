package accounts_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/coollabsio/owlee/internal/accounts"
	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/apptest"
	"github.com/coollabsio/owlee/internal/platform"
)

const (
	authPassword = "correct-horse-battery"
	authOrigin   = "http://127.0.0.1"
	authNewPass  = "a-brand-new-passphrase"
)

type authHit struct {
	status int
	raw    string
	body   any
	// The `name=value` of the session cookie the response set, or "".
	cookie    string
	setCookie []string
}

type authInstall struct {
	root      string
	workspace string
	project   string
}

// authDo sends a request with no Origin unless headers name one.
func authDo(env *apptest.Env, method, path string, body any, cookie string, headers ...string) (authHit, error) {
	var reader io.Reader
	switch value := body.(type) {
	case nil:
	case string:
		reader = strings.NewReader(value)
	default:
		data, err := json.Marshal(value)
		if err != nil {
			return authHit{}, err
		}
		reader = strings.NewReader(string(data))
	}
	request, err := http.NewRequest(method, env.URL+path, reader)
	if err != nil {
		return authHit{}, err
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if cookie != "" {
		request.Header.Set("Cookie", cookie)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		request.Header.Set(headers[i], headers[i+1])
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		return authHit{}, err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		return authHit{}, err
	}
	hit := authHit{status: response.StatusCode, raw: string(data), setCookie: response.Header.Values("Set-Cookie")}
	_ = json.Unmarshal(data, &hit.body)
	prefix := env.App.CookieName() + "="
	for _, value := range hit.setCookie {
		pair, _, _ := strings.Cut(value, ";")
		if strings.HasPrefix(pair, prefix) && len(pair) > len(prefix) {
			hit.cookie = pair
			break
		}
	}
	return hit, nil
}

func authCall(t *testing.T, env *apptest.Env, method, path string, body any, cookie string, headers ...string) authHit {
	t.Helper()
	hit, err := authDo(env, method, path, body, cookie, headers...)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	return hit
}

// authAt walks a decoded JSON value by object keys and array indexes.
func authAt(value any, path ...any) any {
	for _, step := range path {
		switch key := step.(type) {
		case string:
			object, _ := value.(map[string]any)
			value = object[key]
		case int:
			array, _ := value.([]any)
			if key >= len(array) {
				return nil
			}
			value = array[key]
		}
	}
	return value
}

func authString(t *testing.T, value any) string {
	t.Helper()
	text, ok := value.(string)
	if !ok {
		t.Fatalf("want a string, got %#v", value)
	}
	return text
}

func authJSON(t *testing.T, text string) any {
	t.Helper()
	var value any
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func authEqual(t *testing.T, got, want any, context string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s: got %#v, want %#v", context, got, want)
	}
}

func authStatus(t *testing.T, hit authHit, want int, context string) {
	t.Helper()
	if hit.status != want {
		t.Fatalf("%s: status %d, want %d: %s", context, hit.status, want, hit.raw)
	}
}

func authEmail(label string) string {
	return label + "-" + strings.ToLower(platform.NewID().String()) + "@coollabs.io"
}

func authExec(t *testing.T, env *apptest.Env, query string, args ...any) {
	t.Helper()
	if _, err := env.App.DB.ExecContext(context.Background(), query, args...); err != nil {
		t.Fatal(err)
	}
}

func authCount(t *testing.T, env *apptest.Env, query string, args ...any) int {
	t.Helper()
	var n int
	if err := env.App.DB.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// authSetup finishes setup on a fresh install and opens registration.
func authSetup(t *testing.T, env *apptest.Env) authInstall {
	t.Helper()
	ctx := context.Background()
	token, issued, err := accounts.InitializeSetupToken(ctx, env.App.DB, platform.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !issued {
		if token, err = accounts.RotateSetupToken(ctx, env.App.DB, platform.Now()); err != nil {
			t.Fatal(err)
		}
	}
	hit := authCall(t, env, "POST", "/api/setup/complete", map[string]any{
		"token": token, "email": "root@coollabs.io", "password": authPassword, "display_name": "Root",
	}, "")
	authStatus(t, hit, http.StatusCreated, "setup completes")
	if hit.cookie == "" {
		t.Fatal("setup sets the root session")
	}
	if err := accounts.PermitSignup(ctx, env.App.DB); err != nil {
		t.Fatal(err)
	}
	install := authInstall{root: hit.cookie, workspace: authString(t, authAt(hit.body, "workspaces", 0, "id"))}
	projects := authCall(t, env, "GET", "/api/projects", nil, install.root, app.WorkspaceHeader, install.workspace)
	install.project = authString(t, authAt(projects.body, 0, "id"))
	return install
}

// authOpen opens registration on a fresh install or a reused database.
func authOpen(t *testing.T, env *apptest.Env) {
	t.Helper()
	complete, err := accounts.SetupComplete(context.Background(), env.App.DB)
	if err != nil {
		t.Fatal(err)
	}
	if !complete {
		authSetup(t, env)
		return
	}
	if err := accounts.PermitSignup(context.Background(), env.App.DB); err != nil {
		t.Fatal(err)
	}
}

// authAdmin signs in a new installation admin that is not root.
func authAdmin(t *testing.T, env *apptest.Env) string {
	t.Helper()
	session := env.EditorSession(t)
	authExec(t, env, "UPDATE users SET installation_admin = 1 WHERE id = $1", session.UserID)
	return session.Cookie
}

func authLastMail(t *testing.T, env *apptest.Env) app.SentMail {
	t.Helper()
	mails := env.Outbox.Mails()
	if len(mails) == 0 {
		t.Fatal("no mail was sent")
	}
	return mails[len(mails)-1]
}

func authLinkToken(t *testing.T, text string) string {
	t.Helper()
	_, rest, ok := strings.Cut(text, "token=")
	fields := strings.Fields(rest)
	if !ok || len(fields) == 0 {
		t.Fatalf("no link in mail: %s", text)
	}
	return fields[0]
}

func authRegister(t *testing.T, env *apptest.Env, email string) (any, string) {
	t.Helper()
	asked := authCall(t, env, "POST", "/api/auth/register", map[string]any{"email": email}, "")
	authStatus(t, asked, http.StatusAccepted, "register asks for a link")
	done := authCall(t, env, "POST", "/api/auth/register/complete", map[string]any{
		"token": authLinkToken(t, authLastMail(t, env).Text), "password": authPassword, "display_name": "Member",
	}, "")
	authStatus(t, done, http.StatusCreated, "register completes")
	if done.cookie == "" {
		t.Fatal("register signs in")
	}
	return done.body, done.cookie
}

func authLogin(t *testing.T, env *apptest.Env, email, password string) authHit {
	t.Helper()
	return authCall(t, env, "POST", "/api/auth/login", map[string]any{"email": email, "password": password}, "")
}

func authMe(t *testing.T, env *apptest.Env, cookie string) authHit {
	t.Helper()
	return authCall(t, env, "GET", "/api/auth/me", nil, cookie)
}

func authCreateUser(t *testing.T, env *apptest.Env, by, email string) authHit {
	t.Helper()
	return authCall(t, env, "POST", "/api/admin/users",
		map[string]any{"email": email, "password": authPassword, "display_name": "Made"}, by)
}

func TestAuthMembersGet403OnEveryMutatingRouteAndStillRead(t *testing.T) {
	env := apptest.New(t)
	install := authSetup(t, env)
	member := env.MemberSession(t, authID(t, install.workspace)).Cookie
	scope := []string{app.WorkspaceHeader, install.workspace}
	id := platform.NewID().String()
	project := install.project
	monitor := map[string]any{"project_id": project, "name": "API", "job_type": "http", "url": "https://example.com"}
	page := map[string]any{"project_id": project, "title": "Status", "slug": "status", "monitor_ids": []any{}}
	incident := map[string]any{"project_id": project, "title": "Down", "status": "investigating", "impact": "minor", "message": "Looking"}
	update := map[string]any{"status": "resolved", "message": "Fixed"}
	maintenance := map[string]any{
		"project_id": project, "title": "Upgrade", "message": "Short", "page_id": id, "monitor_ids": []any{},
		"starts_at": "2026-12-01T00:00:00.000Z", "ends_at": "2026-12-01T01:00:00.000Z",
	}
	channel := map[string]any{"name": "Ops", "provider": "webhook", "config": map[string]any{}, "monitor_ids": []any{}}
	public := map[string]any{"enabled": true, "slug": "share", "threshold": 0, "sections": []any{}}
	host := map[string]any{"hostname": "go.example.com"}
	link := map[string]any{"project_id": project, "host_id": id, "slug": "x", "destination": "https://example.com"}
	quota := map[string]any{"daily_quota": 10}
	routes := []struct {
		method, path string
		body         any
	}{
		{"POST", "/api/monitors", monitor},
		{"PUT", "/api/monitors/" + id, monitor},
		{"DELETE", "/api/monitors/" + id, nil},
		{"POST", "/api/monitors/" + id + "/checks", nil},
		{"POST", "/api/monitors/" + id + "/active", map[string]any{"active": false}},
		{"POST", "/api/agents", map[string]any{"project_id": project, "name": "edge"}},
		{"DELETE", "/api/agents/" + id, nil},
		{"POST", "/api/agents/" + id + "/token", nil},
		{"POST", "/api/pages", page},
		{"PUT", "/api/pages/" + id, page},
		{"DELETE", "/api/pages/" + id, nil},
		{"POST", "/api/incidents", incident},
		{"DELETE", "/api/incidents/" + id, nil},
		{"PUT", "/api/incidents/" + id, map[string]any{"title": "Down", "impact": "minor"}},
		{"PUT", "/api/incidents/" + id + "/updates/" + id, map[string]any{"message": "Looking"}},
		{"POST", "/api/incidents/" + id + "/updates", update},
		{"POST", "/api/maintenances", maintenance},
		{"PUT", "/api/maintenances/" + id, maintenance},
		{"DELETE", "/api/maintenances/" + id, nil},
		{"POST", "/api/notifications", channel},
		{"PUT", "/api/notifications/" + id, channel},
		{"DELETE", "/api/notifications/" + id, nil},
		{"POST", "/api/notifications/" + id + "/test", nil},
		{"POST", "/api/sites", map[string]any{"project_id": project, "name": "Site", "domain": "example.com"}},
		{"PUT", "/api/sites/" + id, map[string]any{"name": "Site", "domain": "example.com"}},
		{"DELETE", "/api/sites/" + id, nil},
		{"PUT", "/api/sites/" + id + "/quota", quota},
		{"DELETE", "/api/sites/" + id + "/analytics", nil},
		{"PUT", "/api/sites/" + id + "/public", public},
		{"POST", "/api/domains", map[string]any{"domain": "example.com"}},
		{"POST", "/api/domains/" + id + "/verify", nil},
		{"DELETE", "/api/domains/" + id, nil},
		{"POST", "/api/link-hosts", host},
		{"PUT", "/api/link-hosts/" + id, host},
		{"DELETE", "/api/link-hosts/" + id, nil},
		{"POST", "/api/links", link},
		{"PUT", "/api/links/" + id, link},
		{"DELETE", "/api/links/" + id, nil},
		{"PUT", "/api/links/" + id + "/public", public},
		{"POST", "/api/error-apps", map[string]any{"project_id": project, "name": "App", "platform": "php"}},
		{"DELETE", "/api/error-apps/" + id, nil},
		{"PUT", "/api/error-apps/" + id + "/quota", quota},
		{"POST", "/api/error-issues/bulk", map[string]any{"ids": []any{id}, "status": "resolved"}},
		{"PATCH", "/api/error-issues/" + id, map[string]any{"status": "resolved"}},
		{"PUT", "/api/admin/settings/registration", map[string]any{"open": false}},
		{"PUT", "/api/admin/settings/quotas", map[string]any{"error_daily": 1, "analytics_daily": 1}},
		{"PUT", "/api/admin/settings/smtp", map[string]any{"host": "smtp.example.com", "from": "a@example.com"}},
		{"DELETE", "/api/admin/settings/smtp", nil},
		{"PUT", "/api/admin/users/" + id + "/admin", map[string]any{"admin": true}},
		{"GET", "/api/notifications", nil},
		{"GET", "/api/admin/users", nil},
	}
	var allowed []string
	for _, route := range routes {
		hit := authCall(t, env, route.method, route.path, route.body, member, scope...)
		if hit.status != http.StatusForbidden {
			allowed = append(allowed, fmt.Sprintf("%s %s -> %d %s", route.method, route.path, hit.status, hit.raw))
		}
	}
	if len(allowed) > 0 {
		t.Fatalf("members reached:\n%s", strings.Join(allowed, "\n"))
	}

	agent := map[string]any{"project_id": project, "name": "edge"}
	denied := authCall(t, env, "POST", "/api/agents", agent, member, scope...)
	authEqual(t, authAt(denied.body, "detail"), "Only a workspace admin can change this.", "member agent create detail")
	unread := authCall(t, env, "GET", "/api/notifications", nil, member, scope...)
	authStatus(t, unread, http.StatusForbidden, "member reads notifications")
	authEqual(t, authAt(unread.body, "detail"), "Only a workspace admin can see this.", "member notifications detail")
	for _, path := range []string{
		"/api/monitors", "/api/overview", "/api/agents", "/api/pages", "/api/incidents",
		"/api/maintenances", "/api/sites", "/api/error-apps", "/api/auth/sessions",
	} {
		authStatus(t, authCall(t, env, "GET", path, nil, member, scope...), http.StatusOK, "member reads "+path)
	}
	created := authCall(t, env, "POST", "/api/agents", agent, install.root, scope...)
	authStatus(t, created, http.StatusCreated, "root creates an agent")
}

func TestAuthMembersReadMonitorsWithoutRequestHeadersOrBody(t *testing.T) {
	env := apptest.New(t)
	install := authSetup(t, env)
	member := env.MemberSession(t, authID(t, install.workspace)).Cookie
	scope := []string{app.WorkspaceHeader, install.workspace}
	created := authCall(t, env, "POST", "/api/monitors", map[string]any{
		"project_id": install.project,
		"name":       "API", "job_type": "http", "url": "https://example.com/health?api_key=abc", "method": "POST",
		"headers": []any{map[string]any{"name": "Authorization", "value": "Bearer secret"}},
		"body":    `{"token":"secret"}`,
	}, install.root, scope...)
	authStatus(t, created, http.StatusCreated, "root creates a monitor")
	detail := "/api/monitors/" + authString(t, authAt(created.body, "id"))

	admin := authCall(t, env, "GET", detail, nil, install.root, scope...)
	authEqual(t, authAt(admin.body, "headers"), authJSON(t, `[{"name":"Authorization","has_value":true}]`), "admin headers")
	authEqual(t, authAt(admin.body, "has_body"), true, "admin has_body")
	authEqual(t, authAt(admin.body, "url"), "https://example.com/health?api_key=abc", "admin url")

	seen := authCall(t, env, "GET", detail, nil, member, scope...)
	authStatus(t, seen, http.StatusOK, "member reads the monitor")
	authEqual(t, authAt(seen.body, "headers"), []any{}, "member headers")
	authEqual(t, authAt(seen.body, "has_body"), false, "member has_body")
	authEqual(t, authAt(seen.body, "url"), "https://example.com/health", "member url")
	list := authCall(t, env, "GET", "/api/monitors", nil, member, scope...)
	authEqual(t, authAt(list.body, 0, "headers"), []any{}, "member list headers")
	authEqual(t, authAt(list.body, 0, "has_body"), false, "member list has_body")
	authEqual(t, authAt(list.body, 0, "url"), "https://example.com/health", "member list url")
	overview := authCall(t, env, "GET", "/api/overview", nil, member, scope...)
	authEqual(t, authAt(overview.body, "monitors", 0, "headers"), []any{}, "member overview headers")
	authEqual(t, authAt(overview.body, "monitors", 0, "has_body"), false, "member overview has_body")
}

func TestAuthRegisterSendsASingleUseLinkAndAnswersTheSameForTakenEmails(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		authOpen(t, env)
		email := authEmail("new")
		local, _, _ := strings.Cut(email, "@")
		asked := authCall(t, env, "POST", "/api/auth/register",
			map[string]any{"email": " " + strings.ToUpper(local[:1]) + local[1:] + "@Coollabs.io "}, "")
		authStatus(t, asked, http.StatusAccepted, "register answers")
		authEqual(t, asked.raw, "{}", "register body")
		authEqual(t, asked.cookie, "", "register sets no session")
		mail := authLastMail(t, env)
		authEqual(t, mail.To, email, "mail goes to the normalized address")
		authEqual(t, mail.Subject, "Finish creating your Owlee account", "register subject")
		if !strings.Contains(mail.Text, "http://127.0.0.1/register/complete?token=") {
			t.Fatalf("register mail has no link: %s", mail.Text)
		}
		token := authLinkToken(t, mail.Text)
		authEqual(t, authCount(t, env, "SELECT COUNT(*) FROM email_tokens WHERE token_hash = $1", token), 0,
			"the raw token is not stored")

		weak := authCall(t, env, "POST", "/api/auth/register/complete", map[string]any{"token": token, "password": "short"}, "")
		authStatus(t, weak, http.StatusUnprocessableEntity, "a short password is refused")
		authString(t, authAt(weak.body, "fields", "password"))

		done := authCall(t, env, "POST", "/api/auth/register/complete", map[string]any{"token": token, "password": authPassword}, "")
		authStatus(t, done, http.StatusCreated, "register completes")
		authEqual(t, authAt(done.body, "email"), email, "account email")
		authEqual(t, authAt(done.body, "display_name"), local, "display name is the local part")
		authEqual(t, authAt(done.body, "workspaces"), []any{}, "register makes no workspace")
		authEqual(t, authAt(done.body, "installation_admin"), false, "not an admin")
		index := slices.IndexFunc(done.setCookie, func(value string) bool { return strings.HasPrefix(value, "owlee_session=") })
		if index < 0 || !strings.Contains(done.setCookie[index], "Max-Age=7776000") {
			t.Fatalf("session cookie lasts 90 days: %q", done.setCookie)
		}

		again := authCall(t, env, "POST", "/api/auth/register/complete", map[string]any{"token": token, "password": authPassword}, "")
		authStatus(t, again, http.StatusUnprocessableEntity, "the link works once")
		authEqual(t, authAt(again.body, "fields", "token"), "This link is invalid or has expired. Ask for a new one.", "used link")

		taken := authCall(t, env, "POST", "/api/auth/register", map[string]any{"email": email}, "")
		authEqual(t, taken.status, asked.status, "taken email status")
		authEqual(t, taken.raw, asked.raw, "taken email body")
		mail = authLastMail(t, env)
		authEqual(t, mail.Subject, "You already have an Owlee account", "taken subject")
		if strings.Contains(mail.Text, "token=") || !strings.Contains(mail.Text, "http://127.0.0.1/forgot-password") {
			t.Fatalf("taken mail links to recovery, not to a token: %s", mail.Text)
		}

		oldShape := authCall(t, env, "POST", "/api/auth/register",
			map[string]any{"email": authEmail("x"), "password": authPassword}, "")
		authStatus(t, oldShape, http.StatusAccepted, "register ignores a password")
		authEqual(t, oldShape.cookie, "", "one-step registration is gone")
	})
}

func TestAuthRegisterMailsStopAfterThreeAnHourPerAddress(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		authOpen(t, env)
		email := authEmail("flood")
		for range 4 {
			hit := authCall(t, env, "POST", "/api/auth/register", map[string]any{"email": email}, "")
			authStatus(t, hit, http.StatusAccepted, "register answers")
		}
		authEqual(t, len(env.Outbox.Mails()), 3, "mails sent")
	})
}

func TestAuthRecoverySetsThePasswordAndSignsOutEverySession(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		authOpen(t, env)
		email := authEmail("member")
		_, first := authRegister(t, env, email)
		second := authLogin(t, env, email, authPassword).cookie

		unknown := authCall(t, env, "POST", "/api/auth/recovery", map[string]any{"email": authEmail("nobody")}, "")
		authStatus(t, unknown, http.StatusAccepted, "recovery for an unknown address")
		authEqual(t, unknown.raw, "{}", "recovery body")
		before := len(env.Outbox.Mails())
		known := authCall(t, env, "POST", "/api/auth/recovery", map[string]any{"email": email}, "")
		authEqual(t, known.status, unknown.status, "known address status")
		authEqual(t, known.raw, unknown.raw, "known address body")
		authEqual(t, len(env.Outbox.Mails()), before+1, "only the known address gets mail")
		mail := authLastMail(t, env)
		authEqual(t, mail.Subject, "Reset your Owlee password", "recovery subject")
		if !strings.Contains(mail.Text, "http://127.0.0.1/reset-password?token=") {
			t.Fatalf("recovery mail has no link: %s", mail.Text)
		}

		reset := authCall(t, env, "POST", "/api/auth/recovery/complete",
			map[string]any{"token": authLinkToken(t, mail.Text), "password": authNewPass}, "")
		authStatus(t, reset, http.StatusOK, "recovery completes")
		authEqual(t, authAt(reset.body, "email"), email, "recovered account")
		if reset.cookie == "" {
			t.Fatal("recovery signs in")
		}

		for _, old := range []string{first, second} {
			authStatus(t, authMe(t, env, old), http.StatusUnauthorized, "an old session ends")
		}
		authStatus(t, authMe(t, env, reset.cookie), http.StatusOK, "the new session works")
		authStatus(t, authLogin(t, env, email, authPassword), http.StatusUnauthorized, "the old password fails")
		authStatus(t, authLogin(t, env, email, authNewPass), http.StatusOK, "the new password works")

		reused := authCall(t, env, "POST", "/api/auth/recovery/complete",
			map[string]any{"token": authLinkToken(t, mail.Text), "password": "another-new-passphrase"}, "")
		authStatus(t, reused, http.StatusUnprocessableEntity, "the link works once")
		authString(t, authAt(reused.body, "fields", "token"))
	})
}

func TestAuthANewPasswordEndsEveryEarlierRecoveryLink(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		authOpen(t, env)
		email := authEmail("member")
		_, cookie := authRegister(t, env, email)
		recoveryLink := func() string {
			authStatus(t, authCall(t, env, "POST", "/api/auth/recovery", map[string]any{"email": email}, ""),
				http.StatusAccepted, "ask for a recovery link")
			return authLinkToken(t, authLastMail(t, env).Text)
		}

		first, second := recoveryLink(), recoveryLink()
		reset := authCall(t, env, "POST", "/api/auth/recovery/complete",
			map[string]any{"token": second, "password": authNewPass}, "")
		authStatus(t, reset, http.StatusOK, "the second link resets the password")
		earlier := authCall(t, env, "POST", "/api/auth/recovery/complete",
			map[string]any{"token": first, "password": "another-new-passphrase"}, "")
		authStatus(t, earlier, http.StatusUnprocessableEntity, "the first link ends with the reset")
		authString(t, authAt(earlier.body, "fields", "token"))

		cookie = reset.cookie
		beforeChange := recoveryLink()
		changed := authCall(t, env, "POST", "/api/auth/password",
			map[string]any{"current_password": authNewPass, "new_password": "another-new-passphrase"}, cookie)
		authStatus(t, changed, http.StatusNoContent, "the password changes")
		stale := authCall(t, env, "POST", "/api/auth/recovery/complete",
			map[string]any{"token": beforeChange, "password": "a-third-new-passphrase"}, "")
		authStatus(t, stale, http.StatusUnprocessableEntity, "a link from before the change ends with it")
		authStatus(t, authLogin(t, env, email, "another-new-passphrase"), http.StatusOK, "the changed password stays")
	})
}

func TestAuthChangingThePasswordKeepsThisSessionAndEndsTheOthers(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		authOpen(t, env)
		email := authEmail("member")
		_, current := authRegister(t, env, email)
		other := authLogin(t, env, email, authPassword).cookie

		wrong := authCall(t, env, "POST", "/api/auth/password",
			map[string]any{"current_password": "not-my-password", "new_password": authNewPass}, current)
		authStatus(t, wrong, http.StatusUnprocessableEntity, "a wrong current password")
		authEqual(t, authAt(wrong.body, "fields", "current_password"), "The current password is wrong.", "wrong password field")

		common := authCall(t, env, "POST", "/api/auth/password",
			map[string]any{"current_password": authPassword, "new_password": "ChangeMe1234"}, current)
		authStatus(t, common, http.StatusUnprocessableEntity, "a common new password")
		authEqual(t, authAt(common.body, "fields", "new_password"), "password is too common", "common password field")

		changed := authCall(t, env, "POST", "/api/auth/password",
			map[string]any{"current_password": authPassword, "new_password": authNewPass}, current)
		authStatus(t, changed, http.StatusNoContent, "the password changes")
		authStatus(t, authMe(t, env, current), http.StatusOK, "this session stays")
		authStatus(t, authMe(t, env, other), http.StatusUnauthorized, "the other session ends")
		authStatus(t, authLogin(t, env, email, authNewPass), http.StatusOK, "the new password works")
	})
}

func TestAuthSessionsListAndRevokeOnlyTheCallersOwn(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		authOpen(t, env)
		email := authEmail("member")
		_, member := authRegister(t, env, email)
		other := authLogin(t, env, email, authPassword).cookie
		_, stranger := authRegister(t, env, authEmail("stranger"))

		listed := authCall(t, env, "GET", "/api/auth/sessions", nil, member)
		authStatus(t, listed, http.StatusOK, "list sessions")
		sessions, _ := listed.body.([]any)
		authEqual(t, len(sessions), 2, "sessions listed")
		var currentID, otherID string
		for _, session := range sessions {
			if authAt(session, "current") == true {
				currentID = authString(t, authAt(session, "id"))
			} else {
				otherID = authString(t, authAt(session, "id"))
			}
		}
		if currentID == "" || otherID == "" {
			t.Fatalf("one session is current: %s", listed.raw)
		}

		strangerSessions := authCall(t, env, "GET", "/api/auth/sessions", nil, stranger)
		strangerID := authString(t, authAt(strangerSessions.body, 0, "id"))
		stolen := authCall(t, env, "DELETE", "/api/auth/sessions/"+strangerID, nil, member)
		authStatus(t, stolen, http.StatusNotFound, "another user's session")
		authStatus(t, authMe(t, env, stranger), http.StatusOK, "the other user stays signed in")

		revoked := authCall(t, env, "DELETE", "/api/auth/sessions/"+otherID, nil, member)
		authStatus(t, revoked, http.StatusNoContent, "revoke the other session")
		authEqual(t, len(revoked.setCookie), 0, "revoking another session keeps the cookie")
		authStatus(t, authMe(t, env, other), http.StatusUnauthorized, "the revoked session ends")

		own := authCall(t, env, "DELETE", "/api/auth/sessions/"+currentID, nil, member)
		authStatus(t, own, http.StatusNoContent, "revoke this session")
		if !slices.ContainsFunc(own.setCookie, func(value string) bool { return strings.HasPrefix(value, "owlee_session=;") }) {
			t.Fatalf("revoking this session clears the cookie: %q", own.setCookie)
		}
		authStatus(t, authMe(t, env, member), http.StatusUnauthorized, "this session ends")
	})
}

func TestAuthCookieRoutesRefuseOtherOriginsAndIngestDoesNot(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		scope := []string{app.WorkspaceHeader, session.WorkspaceID.String()}
		project := map[string]any{"name": "Edge " + platform.NewID().String()}
		foreign := authCall(t, env, "POST", "/api/projects", project, session.Cookie,
			append(scope, "Origin", "https://evil.example")...)
		authStatus(t, foreign, http.StatusForbidden, "another origin")
		authEqual(t, authAt(foreign.body, "detail"),
			"This request came from the origin https://evil.example, but Owlee accepts changes only from "+authOrigin+". "+
				"Open Owlee at "+authOrigin+", or set OWLEE_PUBLIC_ORIGIN to the address in the browser.", "origin detail")
		cross := authCall(t, env, "POST", "/api/projects", project, session.Cookie,
			append(scope, "Sec-Fetch-Site", "cross-site")...)
		authStatus(t, cross, http.StatusForbidden, "a cross-site fetch")
		authEqual(t, authAt(cross.body, "detail"),
			"This request came from another site (Sec-Fetch-Site: cross-site), but Owlee accepts changes only from "+authOrigin+". "+
				"Open Owlee at "+authOrigin+", or set OWLEE_PUBLIC_ORIGIN to the address in the browser.", "cross-site detail")
		elsewhere := authCall(t, env, "POST", "/api/auth/login",
			map[string]any{"email": "root@coollabs.io", "password": authPassword}, "", "Origin", "https://evil.example")
		authStatus(t, elsewhere, http.StatusForbidden, "login from another origin")
		same := authCall(t, env, "POST", "/api/projects", project, session.Cookie,
			append(scope, "Origin", authOrigin, "Sec-Fetch-Site", "same-origin")...)
		authStatus(t, same, http.StatusCreated, "the public origin")
		read := authCall(t, env, "GET", "/api/projects", nil, session.Cookie, append(scope, "Origin", "https://evil.example")...)
		authStatus(t, read, http.StatusOK, "a read from another origin")

		errorApp := authCall(t, env, "POST", "/api/error-apps",
			map[string]any{"project_id": session.ProjectID.String(), "name": "App", "platform": "php"}, session.Cookie, scope...)
		authStatus(t, errorApp, http.StatusOK, "create an error app")
		id := authString(t, authAt(errorApp.body, "id"))
		key := authString(t, authAt(errorApp.body, "publicKey"))
		ingest := authCall(t, env, "POST", "/api/"+id+"/store/",
			map[string]any{"event_id": "0123456789abcdef0123456789abcdef", "message": "boom", "platform": "php"}, "",
			"Origin", "https://shop.example", "Sec-Fetch-Site", "cross-site",
			"Authorization", "Sentry sentry_key="+key+", sentry_version=7")
		authStatus(t, ingest, http.StatusOK, "ingest from another site")
	})
}

func TestAuthSMTPPasswordIsSealedInTheDatabase(t *testing.T) {
	env := apptest.New(t)
	install := authSetup(t, env)
	saved := authCall(t, env, "PUT", "/api/admin/settings/smtp",
		map[string]any{"host": "smtp.example.com", "password": "secret-pass", "from": "status@example.com"}, install.root)
	authStatus(t, saved, http.StatusOK, "save the mail server")
	authEqual(t, authAt(saved.body, "smtp", "has_password"), true, "saved has_password")
	var stored string
	if err := env.App.DB.QueryRowContext(context.Background(),
		"SELECT smtp_password FROM instance_settings WHERE id = 1").Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(stored, "v1:") || strings.Contains(stored, "secret-pass") {
		t.Fatalf("the password is sealed: %s", stored)
	}

	authExec(t, env, "UPDATE instance_settings SET smtp_password = 'old-plaintext' WHERE id = 1")
	settings := authCall(t, env, "GET", "/api/admin/settings", nil, install.root)
	authEqual(t, authAt(settings.body, "smtp", "has_password"), false, "plaintext is not used")
}

func TestAuthAWrongLinkTokenCostsNoPasswordHash(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		authOpen(t, env)
		email := authEmail("member")
		_, _ = authRegister(t, env, email)
		authCall(t, env, "POST", "/api/auth/recovery", map[string]any{"email": email}, "")
		token := authLinkToken(t, authLastMail(t, env).Text)
		working := env.App.Passwords
		// A zero PasswordService panics in Hash, so a request that reaches the hash gets no response.
		env.App.Passwords = platform.PasswordService{}

		for _, uri := range []string{"/api/auth/register/complete", "/api/auth/recovery/complete"} {
			wrong := authCall(t, env, "POST", uri, map[string]any{"token": "not-a-token", "password": authPassword}, "")
			authStatus(t, wrong, http.StatusUnprocessableEntity, uri)
			authEqual(t, authAt(wrong.body, "fields"),
				authJSON(t, `{"token":"This link is invalid or has expired. Ask for a new one."}`), uri+" fields")
		}

		if _, err := authDo(env, "POST", "/api/auth/recovery/complete",
			map[string]any{"token": token, "password": authPassword}, ""); err == nil {
			t.Fatal("a recovery with a live token reaches the hash")
		}
		authEqual(t, authCount(t, env,
			"SELECT COUNT(*) FROM email_tokens WHERE purpose = 'recovery' AND used_at IS NULL AND email = $1", email), 1,
			"a hash that fails leaves the link working")
		env.App.Passwords = working
		retried := authCall(t, env, "POST", "/api/auth/recovery/complete",
			map[string]any{"token": token, "password": authNewPass}, "")
		authStatus(t, retried, http.StatusOK, "the link still works")
	})
}

func TestAuthWrongPasswordsLockOneAddressAndNotTheAccount(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		authOpen(t, env)
		email := authEmail("owner")
		_, _ = authRegister(t, env, email)
		env.App.Config.ProxyHops = 1
		loginFrom := func(peer, password string) int {
			hit, err := authDo(env, "POST", "/api/auth/login",
				map[string]any{"email": email, "password": password}, "", "X-Forwarded-For", peer)
			if err != nil {
				return 0
			}
			return hit.status
		}
		attacker := "203.0.113.1"
		statuses := make([]int, 8)
		var wait sync.WaitGroup
		for i := range statuses {
			wait.Go(func() { statuses[i] = loginFrom(attacker, "wrong-password-1") })
		}
		wait.Wait()
		slices.Sort(statuses)
		authEqual(t, statuses, []int{401, 401, 401, 401, 401, 429, 429, 429}, "concurrent wrong passwords")
		authEqual(t, loginFrom(attacker, authPassword), http.StatusTooManyRequests, "the address that guessed stays locked")
		authEqual(t, loginFrom("203.0.113.2", authPassword), http.StatusOK, "the owner signs in from another address")
	})
}

func TestAuthAJSONBodyOver512KiBIsRefused(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		post := func(uri string, bytes int) authHit {
			return authCall(t, env, "POST", uri,
				map[string]any{"email": "root@coollabs.io", "password": strings.Repeat("p", bytes)}, "")
		}
		authStatus(t, post("/api/auth/login", 512*1024), http.StatusRequestEntityTooLarge, "login over the limit")
		authStatus(t, post("/api/auth/login", 400*1024), http.StatusUnauthorized, "login under the limit")
		agent := post("/api/agent/results", 512*1024)
		authStatus(t, agent, http.StatusRequestEntityTooLarge, "agent results over the limit")
	})
}

func TestAuthADisabledAccountCannotSignInAndItsSessionsStopWorking(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		admin := authAdmin(t, env)
		session := env.EditorSession(t)
		scope := []string{app.WorkspaceHeader, session.WorkspaceID.String()}
		email := authEmail("made")
		created := authCreateUser(t, env, admin, email)
		authStatus(t, created, http.StatusCreated, "create an account")
		authEqual(t, authAt(created.body, "email"), email, "created email")
		authEqual(t, authAt(created.body, "installation_admin"), false, "created installation_admin")
		authEqual(t, authAt(created.body, "disabled"), false, "created disabled")
		again := authCreateUser(t, env, admin, strings.ToUpper(email))
		authStatus(t, again, http.StatusUnprocessableEntity, "the email is taken")
		authEqual(t, authAt(again.body, "fields", "email"), "An account with this email already exists.", "taken email field")
		id := authString(t, authAt(created.body, "id"))
		signedIn := authLogin(t, env, email, authPassword).cookie
		authStatus(t, authMe(t, env, signedIn), http.StatusOK, "the account signs in")

		disabled := authCall(t, env, "PUT", "/api/admin/users/"+id+"/disabled", map[string]any{"disabled": true}, admin)
		authStatus(t, disabled, http.StatusOK, "disable the account")
		authEqual(t, authAt(disabled.body, "disabled"), true, "disabled flag")
		authStatus(t, authMe(t, env, signedIn), http.StatusUnauthorized, "the session stops working")
		refused := authLogin(t, env, email, authPassword)
		authStatus(t, refused, http.StatusForbidden, "a disabled account signs in")
		authEqual(t, authAt(refused.body, "detail"), "This account is disabled. Ask an admin to enable it.", "disabled detail")
		authEqual(t, refused.cookie, "", "no session for a disabled account")

		enabled := authCall(t, env, "PUT", "/api/admin/users/"+id+"/disabled", map[string]any{"disabled": false}, admin)
		authEqual(t, authAt(enabled.body, "disabled"), false, "enabled flag")
		signedIn = authLogin(t, env, email, authPassword).cookie
		authStatus(t, authMe(t, env, signedIn), http.StatusOK, "the enabled account signs in")

		authExec(t, env, "UPDATE users SET disabled_at = 1 WHERE id = $1", id)
		authStatus(t, authMe(t, env, signedIn), http.StatusUnauthorized, "a session that outlived the disable")
		authStatus(t, authCall(t, env, "GET", "/api/projects", nil, signedIn, scope...), http.StatusUnauthorized,
			"a workspace route with a session that outlived the disable")
	})
}

func TestAuthAnAdminPasswordResetSignsOutEverySession(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		authOpen(t, env)
		admin := authAdmin(t, env)
		email := authEmail("made")
		created := authCreateUser(t, env, admin, email)
		authStatus(t, created, http.StatusCreated, "create an account")
		uri := "/api/admin/users/" + authString(t, authAt(created.body, "id")) + "/password"
		first := authLogin(t, env, email, authPassword).cookie
		second := authLogin(t, env, email, authPassword).cookie
		authStatus(t, authCall(t, env, "POST", "/api/auth/recovery", map[string]any{"email": email}, ""),
			http.StatusAccepted, "ask for a recovery link")
		link := authLinkToken(t, authLastMail(t, env).Text)

		weak := authCall(t, env, "PUT", uri, map[string]any{"password": "short"}, admin)
		authStatus(t, weak, http.StatusUnprocessableEntity, "a short password")
		authString(t, authAt(weak.body, "fields", "password"))
		authStatus(t, authMe(t, env, first), http.StatusOK, "a refused reset keeps the sessions")

		set := authCall(t, env, "PUT", uri, map[string]any{"password": authNewPass}, admin)
		authStatus(t, set, http.StatusNoContent, "reset the password")
		authStatus(t, authMe(t, env, first), http.StatusUnauthorized, "the first session ends")
		authStatus(t, authMe(t, env, second), http.StatusUnauthorized, "the second session ends")
		authStatus(t, authLogin(t, env, email, authPassword), http.StatusUnauthorized, "the old password fails")
		authStatus(t, authLogin(t, env, email, authNewPass), http.StatusOK, "the new password works")
		stale := authCall(t, env, "POST", "/api/auth/recovery/complete",
			map[string]any{"token": link, "password": "another-new-passphrase"}, "")
		authStatus(t, stale, http.StatusUnprocessableEntity, "a recovery link from before the reset ends with it")
	})
}

func TestAuthOnlyAdminsManageAccountsAndOnlyRootManagesAdmins(t *testing.T) {
	env := apptest.New(t)
	install := authSetup(t, env)
	member := env.MemberSession(t, authID(t, install.workspace))
	memberID := member.UserID.String()
	rootID := authString(t, authAt(authMe(t, env, install.root).body, "id"))
	adminID := authString(t, authAt(authCreateUser(t, env, install.root, "admin@coollabs.io").body, "id"))
	promoted := authCall(t, env, "PUT", "/api/admin/users/"+adminID+"/admin", map[string]any{"admin": true}, install.root)
	authStatus(t, promoted, http.StatusOK, "root promotes an admin")
	admin := authLogin(t, env, "admin@coollabs.io", authPassword).cookie

	type action struct {
		method, uri string
		body        any
	}
	actions := func(id string) []action {
		return []action{
			{"PUT", "/api/admin/users/" + id + "/disabled", map[string]any{"disabled": true}},
			{"PUT", "/api/admin/users/" + id + "/password", map[string]any{"password": authNewPass}},
			{"DELETE", "/api/admin/users/" + id, nil},
		}
	}
	authStatus(t, authCreateUser(t, env, member.Cookie, "x@coollabs.io"), http.StatusForbidden, "a member creates an account")
	for _, a := range actions(adminID) {
		authStatus(t, authCall(t, env, a.method, a.uri, a.body, member.Cookie), http.StatusForbidden, "member "+a.method+" "+a.uri)
	}
	otherID := authString(t, authAt(authCreateUser(t, env, install.root, "other@coollabs.io").body, "id"))
	for _, a := range actions(otherID) {
		authStatus(t, authCall(t, env, a.method, a.uri, a.body, member.Cookie), http.StatusForbidden, "member "+a.method+" "+a.uri)
	}

	for _, a := range actions(rootID) {
		hit := authCall(t, env, a.method, a.uri, a.body, install.root)
		authStatus(t, hit, http.StatusConflict, "root "+a.method+" "+a.uri)
		authEqual(t, authAt(hit.body, "detail"), "The root account cannot be changed.", "root detail")
	}

	secondAdmin := authCreateUser(t, env, admin, "second@coollabs.io")
	authStatus(t, secondAdmin, http.StatusCreated, "an admin creates an account")
	peerID := authString(t, authAt(secondAdmin.body, "id"))
	authCall(t, env, "PUT", "/api/admin/users/"+peerID+"/admin", map[string]any{"admin": true}, install.root)
	for _, a := range actions(peerID) {
		hit := authCall(t, env, a.method, a.uri, a.body, admin)
		authStatus(t, hit, http.StatusForbidden, "admin on admin "+a.method+" "+a.uri)
		authEqual(t, authAt(hit.body, "detail"), "Only the root user can change an installation admin.", "admin on admin detail")
	}

	disabled := authCall(t, env, "PUT", "/api/admin/users/"+memberID+"/disabled", map[string]any{"disabled": true}, admin)
	authStatus(t, disabled, http.StatusOK, "an admin disables a member")

	owner := env.EditorSession(t)
	refused := authCall(t, env, "DELETE", "/api/admin/users/"+owner.UserID.String(), nil, admin)
	authStatus(t, refused, http.StatusConflict, "delete a workspace owner")
	authEqual(t, authAt(refused.body, "detail"),
		"This account owns a workspace: Test workspace. Only the owner can delete a workspace, so disable the account instead.",
		"owner detail")

	deleted := authCall(t, env, "DELETE", "/api/admin/users/"+memberID, nil, admin)
	authStatus(t, deleted, http.StatusNoContent, "an admin deletes a member")
	list := authCall(t, env, "GET", "/api/admin/users", nil, admin)
	users, _ := list.body.([]any)
	var emails []string
	for _, user := range users {
		emails = append(emails, authString(t, authAt(user, "email")))
	}
	authEqual(t, len(emails), 5, fmt.Sprintf("accounts left %q", emails))
	if slices.ContainsFunc(emails, func(email string) bool { return strings.HasPrefix(email, "member-") }) {
		t.Fatalf("the deleted member is gone: %q", emails)
	}
}

func authID(t *testing.T, value string) platform.ID {
	t.Helper()
	id, err := platform.ParseID(value)
	if err != nil {
		t.Fatal(err)
	}
	return id
}
