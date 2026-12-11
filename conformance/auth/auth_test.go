package auth

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
)

func TestMembersGet403OnEveryMutatingRouteAndStillRead(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Owner()
	member := s.Member(owner)
	id := "0192f4a0-7c1e-7000-8000-000000000001"
	project := owner.Project
	monitor := map[string]any{"project_id": project, "name": "API", "job_type": "http", "url": "https://example.com"}
	page := map[string]any{"project_id": project, "title": "Status", "slug": "status", "monitor_ids": []any{}}
	incident := map[string]any{"project_id": project, "title": "Down", "status": "investigating", "impact": "minor", "message": "Looking"}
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
		{"POST", "/api/incidents/" + id + "/updates", map[string]any{"status": "resolved", "message": "Fixed"}},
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
		{"POST", "/api/error-issues/bulk", map[string]any{"ids": []string{id}, "status": "resolved"}},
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
		r := member.Do(route.method, route.path, route.body)
		if r.Status != http.StatusForbidden {
			allowed = append(allowed, fmt.Sprintf("%s %s -> %d %s", route.method, route.path, r.Status, r.Text()))
		}
	}
	if len(allowed) > 0 {
		t.Fatalf("members reached:\n%s", strings.Join(allowed, "\n"))
	}

	agent := map[string]any{"project_id": project, "name": "edge"}
	member.Post("/api/agents", agent).Expect(403).Eq("detail", "Only a workspace admin can change this.")
	member.Get("/api/notifications").Expect(403).Eq("detail", "Only a workspace admin can see this.")
	for _, path := range []string{
		"/api/monitors", "/api/overview", "/api/agents", "/api/pages", "/api/incidents",
		"/api/maintenances", "/api/sites", "/api/error-apps", "/api/auth/sessions",
	} {
		member.Get(path).Expect(200)
	}
	owner.Post("/api/agents", agent).Expect(201)
}

func TestMembersReadMonitorsWithoutRequestHeadersOrBody(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Owner()
	member := s.Member(owner)
	created := owner.Post("/api/monitors", map[string]any{
		"project_id": owner.Project,
		"name":       "API", "job_type": "http", "url": "https://example.com/health?api_key=abc", "method": "POST",
		"headers": []any{map[string]any{"name": "Authorization", "value": "Bearer secret"}},
		"body":    `{"token":"secret"}`,
	}).Expect(201)
	detail := "/api/monitors/" + created.Str("id")

	owner.Get(detail).Expect(200).
		Eq("headers", []any{map[string]any{"name": "Authorization", "has_value": true}}).
		Eq("has_body", true).
		Eq("url", "https://example.com/health?api_key=abc")
	member.Get(detail).Expect(200).
		Eq("headers", []any{}).
		Eq("has_body", false).
		Eq("url", "https://example.com/health")
	member.Get("/api/monitors").Expect(200).
		Eq("0.headers", []any{}).
		Eq("0.has_body", false).
		Eq("0.url", "https://example.com/health")
	member.Get("/api/overview").Expect(200).
		Eq("monitors.0.headers", []any{}).
		Eq("monitors.0.has_body", false)
}

func TestRegisterSendsASingleUseLinkAndAnswersTheSameForTakenEmails(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	openSignup(t, s)
	asked := s.Anon().Post("/api/auth/register", map[string]any{"email": " New@Coollabs.io "}).Expect(202).Eq("", map[string]any{})
	if c := asked.Cookie("owlee_session"); c != "" {
		t.Fatalf("register set a session: %s", c)
	}
	if n := mails(t, s, "register", "new@coollabs.io"); n != 1 {
		t.Fatalf("register links for the normalized address = %d, want 1", n)
	}
	token := linkToken(t, s, "register", "new@coollabs.io")
	var stored int
	// hook: sql the raw link token must never be stored
	if err := s.DB().QueryRow("SELECT COUNT(*) FROM email_tokens WHERE token_hash = $1", token).Scan(&stored); err != nil || stored != 0 {
		t.Fatalf("raw token stored: n=%d err=%v", stored, err)
	}

	weak := s.Anon().Post("/api/auth/register/complete", map[string]any{"token": token, "password": "short"}).Expect(422)
	weak.Str("fields.password")

	done := s.Anon().Post("/api/auth/register/complete", map[string]any{"token": token, "password": harness.Password}).Expect(201).
		Eq("email", "new@coollabs.io").
		Eq("display_name", "new").
		Eq("workspaces", []any{}).
		Eq("installation_admin", false)
	if line := done.SetCookieLine("owlee_session"); !strings.Contains(line, "Max-Age=7776000") {
		t.Fatalf("session cookie %q lacks Max-Age=7776000", line)
	}

	s.Anon().Post("/api/auth/register/complete", map[string]any{"token": token, "password": harness.Password}).
		Expect(422).Eq("fields.token", invalidLink)

	s.Anon().Post("/api/auth/register", map[string]any{"email": "new@coollabs.io"}).Expect(asked.Status).Eq("", map[string]any{})
	if n := mails(t, s, "register", "new@coollabs.io"); n != 1 {
		t.Fatalf("a taken address got a new register link: %d links", n)
	}

	oldShape := s.Anon().Post("/api/auth/register", map[string]any{"email": "x@coollabs.io", "password": harness.Password}).Expect(202)
	if c := oldShape.Cookie("owlee_session"); c != "" {
		t.Fatalf("one-step registration is gone, got session %s", c)
	}
}

func TestRegisterMailsStopAfterThreeAnHourPerAddress(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	openSignup(t, s)
	for i := 0; i < 4; i++ {
		s.Anon().Post("/api/auth/register", map[string]any{"email": "flood@coollabs.io"}).Expect(202)
	}
	if n := mails(t, s, "register", "flood@coollabs.io"); n != 3 {
		t.Fatalf("register mails = %d, want 3", n)
	}
}

func TestRecoverySetsThePasswordAndSignsOutEverySession(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	openSignup(t, s)
	email := "member@coollabs.io"
	first := register(t, s, email)
	second := session(s, login(s, email, harness.Password).Expect(200).Cookie("owlee_session"))

	unknown := s.Anon().Post("/api/auth/recovery", map[string]any{"email": "nobody@coollabs.io"}).Expect(202).Eq("", map[string]any{})
	s.Anon().Post("/api/auth/recovery", map[string]any{"email": email}).Expect(unknown.Status).Eq("", map[string]any{})
	if n := mails(t, s, "recovery", "nobody@coollabs.io"); n != 0 {
		t.Fatalf("unknown address got %d recovery links", n)
	}
	if n := mails(t, s, "recovery", email); n != 1 {
		t.Fatalf("known address got %d recovery links, want 1", n)
	}
	token := linkToken(t, s, "recovery", email)

	reset := s.Anon().Post("/api/auth/recovery/complete", map[string]any{"token": token, "password": newPassword}).Expect(200).
		Eq("email", email)
	fresh := session(s, reset.Cookie("owlee_session"))

	first.Get("/api/auth/me").Expect(401)
	second.Get("/api/auth/me").Expect(401)
	fresh.Get("/api/auth/me").Expect(200)
	login(s, email, harness.Password).Expect(401)
	login(s, email, newPassword).Expect(200)

	s.Anon().Post("/api/auth/recovery/complete", map[string]any{"token": token, "password": "another-new-passphrase"}).
		Expect(422).Str("fields.token")
}

func TestChangingThePasswordKeepsThisSessionAndEndsTheOthers(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	openSignup(t, s)
	email := "member@coollabs.io"
	current := register(t, s, email)
	other := session(s, login(s, email, harness.Password).Expect(200).Cookie("owlee_session"))

	current.Post("/api/auth/password", map[string]any{"current_password": "not-my-password", "new_password": newPassword}).
		Expect(422).Eq("fields.current_password", "The current password is wrong.")
	current.Post("/api/auth/password", map[string]any{"current_password": harness.Password, "new_password": "ChangeMe1234"}).
		Expect(422).Eq("fields.new_password", "password is too common")
	current.Post("/api/auth/password", map[string]any{"current_password": harness.Password, "new_password": newPassword}).Expect(204)
	current.Get("/api/auth/me").Expect(200)
	other.Get("/api/auth/me").Expect(401)
	login(s, email, newPassword).Expect(200)
}

func TestSessionsListAndRevokeOnlyTheCallersOwn(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	openSignup(t, s)
	email := "member@coollabs.io"
	member := register(t, s, email)
	other := session(s, login(s, email, harness.Password).Expect(200).Cookie("owlee_session"))

	listed := member.Get("/api/auth/sessions").Expect(200)
	if n := listed.Len(""); n != 2 {
		t.Fatalf("sessions = %d, want 2\n%s", n, listed.Text())
	}
	var currentID, otherID string
	for i := 0; i < 2; i++ {
		id := listed.Str(fmt.Sprintf("%d.id", i))
		switch listed.At(fmt.Sprintf("%d.current", i)) {
		case true:
			currentID = id
		case false:
			otherID = id
		}
	}
	if currentID == "" || otherID == "" {
		t.Fatalf("want one current and one other session\n%s", listed.Text())
	}

	owner := s.Owner()
	rootID := owner.Get("/api/auth/sessions").Expect(200).Str("0.id")
	member.Delete("/api/auth/sessions/" + rootID).Expect(404)
	owner.Get("/api/auth/me").Expect(200)

	revoked := member.Delete("/api/auth/sessions/" + otherID).Expect(204)
	if lines := revoked.Header.Values("Set-Cookie"); len(lines) != 0 {
		t.Fatalf("revoking another session set cookies: %v", lines)
	}
	other.Get("/api/auth/me").Expect(401)

	own := member.Delete("/api/auth/sessions/" + currentID).Expect(204)
	if line := own.SetCookieLine("owlee_session"); !strings.HasPrefix(line, "owlee_session=;") {
		t.Fatalf("revoking the own session did not clear the cookie: %q", line)
	}
	member.Get("/api/auth/me").Expect(401)
}

func TestCookieRoutesRefuseOtherOriginsAndIngestDoesNot(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Owner()
	origin := s.URL
	agent := map[string]any{"project_id": owner.Project, "name": "edge"}
	owner.Send(harness.Req{Method: "POST", Path: "/api/agents", Body: agent, Header: map[string]string{"Origin": "https://evil.example"}}).
		Expect(403).
		Eq("detail", "This request came from the origin https://evil.example, but Owlee accepts changes only from "+origin+". "+
			"Open Owlee at "+origin+", or set OWLEE_PUBLIC_ORIGIN to the address in the browser.")
	owner.Send(harness.Req{Method: "POST", Path: "/api/agents", Body: agent, Header: map[string]string{"Sec-Fetch-Site": "cross-site"}}).
		Expect(403).
		Eq("detail", "This request came from another site (Sec-Fetch-Site: cross-site), but Owlee accepts changes only from "+origin+". "+
			"Open Owlee at "+origin+", or set OWLEE_PUBLIC_ORIGIN to the address in the browser.")
	s.Anon().Send(harness.Req{
		Method: "POST", Path: "/api/auth/login",
		Body:   map[string]any{"email": harness.OwnerEmail, "password": harness.Password},
		Header: map[string]string{"Origin": "https://evil.example"},
	}).Expect(403)
	owner.Send(harness.Req{Method: "POST", Path: "/api/agents", Body: agent, Header: map[string]string{"Origin": origin, "Sec-Fetch-Site": "same-origin"}}).
		Expect(201)
	owner.Send(harness.Req{Method: "GET", Path: "/api/agents", Header: map[string]string{"Origin": "https://evil.example"}}).Expect(200)

	app := owner.Post("/api/error-apps", map[string]any{"project_id": owner.Project, "name": "App", "platform": "php"}).Expect(200)
	s.Anon().Send(harness.Req{
		Method: "POST",
		Path:   "/api/" + app.Str("id") + "/store/",
		Body:   map[string]any{"event_id": "0123456789abcdef0123456789abcdef", "message": "boom", "platform": "php"},
		Header: map[string]string{
			"Origin":         "https://shop.example",
			"Sec-Fetch-Site": "cross-site",
			"Authorization":  "Sentry sentry_key=" + app.Str("publicKey") + ", sentry_version=7",
		},
	}).Expect(200)
}

func TestSmtpPasswordIsSealedInTheDatabase(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Owner()
	owner.Put("/api/admin/settings/smtp", map[string]any{"host": "smtp.example.com", "password": "secret-pass", "from": "status@example.com"}).
		Expect(200).Eq("smtp.has_password", true)
	var stored string
	// hook: sql the sealed value is visible only in the database
	if err := s.DB().QueryRow("SELECT smtp_password FROM instance_settings WHERE id = 1").Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(stored, "v1:") || strings.Contains(stored, "secret-pass") {
		t.Fatalf("smtp_password stored as %q", stored)
	}
	// hook: sql a plaintext value left by an older build must not be used
	s.Exec("UPDATE instance_settings SET smtp_password = 'old-plaintext' WHERE id = 1")
	owner.Get("/api/admin/settings").Expect(200).Eq("smtp.has_password", false)
}

// A wrong token must never reach the password hash, and a failed hash must
// leave the link usable. Neither is observable from outside; the exact error
// shape is.
func TestAWrongLinkTokenCostsNoPasswordHash(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	openSignup(t, s)
	for _, path := range []string{"/api/auth/register/complete", "/api/auth/recovery/complete"} {
		s.Anon().Post(path, map[string]any{"token": "not-a-token", "password": harness.Password}).
			Expect(422).Eq("fields", map[string]any{"token": invalidLink})
	}
}

func TestWrongPasswordsLockOneAddressAndNotTheAccount(t *testing.T) {
	t.Parallel()
	// hook: env one trusted proxy hop lets X-Forwarded-For stand in for distinct client addresses
	s := harness.Start(t, harness.Env("OWLEE_PROXY_HOPS", "1"))
	s.Owner()
	from := func(peer, password string) int {
		return s.Anon().Send(harness.Req{
			Method: "POST", Path: "/api/auth/login",
			Body:   map[string]any{"email": harness.OwnerEmail, "password": password},
			Header: map[string]string{"X-Forwarded-For": peer},
		}).Status
	}
	attacker := "203.0.113.1"
	statuses := make([]int, 8)
	var wg sync.WaitGroup
	for i := range statuses {
		wg.Add(1)
		go func() {
			defer wg.Done()
			statuses[i] = from(attacker, "wrong-password-1")
		}()
	}
	wg.Wait()
	sort.Ints(statuses)
	if want := []int{401, 401, 401, 401, 401, 429, 429, 429}; fmt.Sprint(statuses) != fmt.Sprint(want) {
		t.Fatalf("statuses = %v, want %v", statuses, want)
	}
	if got := from(attacker, harness.Password); got != 429 {
		t.Fatalf("the address that guessed got %d, want 429", got)
	}
	if got := from("203.0.113.2", harness.Password); got != 200 {
		t.Fatalf("the owner from another address got %d, want 200", got)
	}
}

func TestLoginRateLimitsFollowTheEnvironment(t *testing.T) {
	t.Parallel()
	// hook: env a per-address burst of 2 makes the third attempt the first refused one
	s := harness.Start(t,
		harness.Env("OWLEE_LOGIN_RATE_IP_BURST", "2"),
		harness.Env("OWLEE_LOGIN_RATE_IP_PER_MIN", "1"),
		harness.Env("OWLEE_PROXY_HOPS", "1"),
	)
	from := func(peer string) *harness.Response {
		return s.Anon().Send(harness.Req{
			Method: "POST", Path: "/api/auth/login",
			Body:   map[string]any{"email": "nobody@coollabs.io", "password": "wrong-password-1"},
			Header: map[string]string{"X-Forwarded-For": peer},
		})
	}
	from("203.0.113.7").Expect(401)
	from("203.0.113.7").Expect(401)
	if limited := from("203.0.113.7").Expect(429); limited.Header.Get("Retry-After") == "" {
		t.Fatalf("429 without Retry-After: %v", limited.Header)
	}
	from("203.0.113.8").Expect(401)
}

func TestAJsonBodyOver512KibIsRefused(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	s.Owner()
	post := func(path string, n int) *harness.Response {
		return s.Anon().Post(path, map[string]any{"email": harness.OwnerEmail, "password": strings.Repeat("p", n)})
	}
	post("/api/auth/login", 512*1024).Expect(413)
	post("/api/agent/results", 512*1024).Expect(413)
	post("/api/auth/login", 400*1024).Expect(401)
}

func TestADisabledAccountCannotSignInAndItsSessionsStopWorking(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Owner()
	created := createUser(owner, "made@coollabs.io").Expect(201).
		Eq("email", "made@coollabs.io").
		Eq("installation_admin", false).
		Eq("disabled", false)
	createUser(owner, "MADE@coollabs.io").Expect(422).Eq("fields.email", "An account with this email already exists.")
	id := created.Str("id")
	made := s.SignIn("made@coollabs.io", harness.Password)
	made.Get("/api/auth/me").Expect(200)

	owner.Put("/api/admin/users/"+id+"/disabled", map[string]any{"disabled": true}).Expect(200).Eq("disabled", true)
	made.Get("/api/auth/me").Expect(401)
	refused := login(s, "made@coollabs.io", harness.Password).Expect(403).
		Eq("detail", "This account is disabled. Ask an admin to enable it.")
	if c := refused.Cookie("owlee_session"); c != "" && c != "owlee_session=" {
		t.Fatalf("a disabled login set a session: %s", c)
	}

	owner.Put("/api/admin/users/"+id+"/disabled", map[string]any{"disabled": false}).Expect(200).Eq("disabled", false)
	made = s.SignIn("made@coollabs.io", harness.Password)
	made.Get("/api/auth/me").Expect(200)

	// hook: sql a session that outlived the disable, such as one made mid-request, is refused too
	s.Exec("UPDATE users SET disabled_at = 1 WHERE id = $1", id)
	made.Get("/api/auth/me").Expect(401)
	made.As(owner.Workspace, owner.Project).Get("/api/monitors").Expect(401)
}

func TestAnAdminPasswordResetSignsOutEverySession(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Owner()
	id := createUser(owner, "made@coollabs.io").Expect(201).Str("id")
	first := s.SignIn("made@coollabs.io", harness.Password)
	second := s.SignIn("made@coollabs.io", harness.Password)
	path := "/api/admin/users/" + id + "/password"

	owner.Put(path, map[string]any{"password": "short"}).Expect(422).Str("fields.password")
	first.Get("/api/auth/me").Expect(200)

	owner.Put(path, map[string]any{"password": newPassword}).Expect(204)
	first.Get("/api/auth/me").Expect(401)
	second.Get("/api/auth/me").Expect(401)
	login(s, "made@coollabs.io", harness.Password).Expect(401)
	login(s, "made@coollabs.io", newPassword).Expect(200)
}

func TestOnlyAdminsManageAccountsAndOnlyRootManagesAdmins(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	root := s.Owner()
	member := s.Member(root)
	adminID := createUser(root, "admin@coollabs.io").Expect(201).Str("id")
	root.Put("/api/admin/users/"+adminID+"/admin", map[string]any{"admin": true}).Expect(200)
	admin := s.SignIn("admin@coollabs.io", harness.Password)

	type action struct {
		method, path string
		body         any
	}
	actions := func(id string) []action {
		return []action{
			{"PUT", "/api/admin/users/" + id + "/disabled", map[string]any{"disabled": true}},
			{"PUT", "/api/admin/users/" + id + "/password", map[string]any{"password": newPassword}},
			{"DELETE", "/api/admin/users/" + id, nil},
		}
	}
	createUser(member, "x@coollabs.io").Expect(403)
	for _, a := range actions(adminID) {
		member.Do(a.method, a.path, a.body).Expect(403)
	}
	otherID := createUser(root, "other@coollabs.io").Expect(201).Str("id")
	for _, a := range actions(otherID) {
		member.Do(a.method, a.path, a.body).Expect(403)
	}
	for _, a := range actions(root.UserID) {
		root.Do(a.method, a.path, a.body).Expect(409).Eq("detail", "The root account cannot be changed.")
	}

	peerID := createUser(admin, "second@coollabs.io").Expect(201).Str("id")
	root.Put("/api/admin/users/"+peerID+"/admin", map[string]any{"admin": true}).Expect(200)
	for _, a := range actions(peerID) {
		admin.Do(a.method, a.path, a.body).Expect(403).Eq("detail", "Only the root user can change an installation admin.")
	}

	admin.Put("/api/admin/users/"+member.UserID+"/disabled", map[string]any{"disabled": true}).Expect(200)

	editor := s.Editor()
	admin.Delete("/api/admin/users/"+editor.UserID).Expect(409).
		Eq("detail", "This account owns a workspace: Test workspace. Only the owner can delete a workspace, so disable the account instead.")

	admin.Delete("/api/admin/users/" + member.UserID).Expect(204)
	list := admin.Get("/api/admin/users").Expect(200)
	var emails []string
	for i := 0; i < list.Len(""); i++ {
		emails = append(emails, list.Str(fmt.Sprintf("%d.email", i)))
	}
	if len(emails) != 5 {
		t.Fatalf("users = %v, want 5", emails)
	}
	for _, email := range emails {
		if strings.HasPrefix(email, "member-") {
			t.Fatalf("deleted member still listed: %v", emails)
		}
	}
}

// The audit trail is for editors, so the overview shows a read-only member no
// activity.
func TestOverviewShowsActivityOnlyToEditors(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Owner()
	member := s.Member(owner)
	owner.Post("/api/api-tokens", map[string]any{
		"name": "CI", "scopes": []string{"status:read"}, "expires_in_days": nil, "resources": nil,
	}).Expect(201)

	if owner.Get("/api/overview").Expect(200).Len("activity") == 0 {
		t.Fatal("the owner sees no activity")
	}
	member.Get("/api/audit").Expect(403)
	member.Get("/api/overview").Expect(200).Eq("activity", []any{})
}
