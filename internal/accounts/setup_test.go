package accounts_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/internal/accounts"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/server"
)

type setupInstall struct {
	url string
	db  *platform.Database
}

func setupBoot(t *testing.T, openSignup bool) setupInstall {
	t.Helper()
	config := server.TestingConfig(filepath.Join(t.TempDir(), "setup.sqlite"))
	config.OpenSignup = openSignup
	a, err := server.Boot(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	listener := httptest.NewServer(server.Handler(a))
	t.Cleanup(func() {
		listener.Close()
		a.DB.Close()
	})
	return setupInstall{url: listener.URL, db: a.DB}
}

func setupStarted(t *testing.T, openSignup bool) (setupInstall, string) {
	t.Helper()
	install := setupBoot(t, openSignup)
	token, issued, err := accounts.InitializeSetupToken(context.Background(), install.db, platform.Now())
	if err != nil || !issued {
		t.Fatalf("fresh database issues one setup token: issued %v, err %v", issued, err)
	}
	return install, token
}

// setupCall sends a request without an Origin header and returns the
// owlee_session pair the response set, or its first cookie pair.
func setupCall(t *testing.T, install setupInstall, method, path string, body any, cookie string) (int, map[string]any, string) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = strings.NewReader(string(data))
	}
	request, err := http.NewRequest(method, install.url+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if cookie != "" {
		request.Header.Set("Cookie", cookie)
	}
	response, err := http.DefaultTransport.RoundTrip(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	_ = json.Unmarshal(data, &decoded)
	pairs := []string{}
	for _, value := range response.Header.Values("Set-Cookie") {
		pair, _, _ := strings.Cut(value, ";")
		pairs = append(pairs, pair)
	}
	session := ""
	for _, pair := range pairs {
		if strings.HasPrefix(pair, "owlee_session=") {
			session = pair
			break
		}
	}
	if session == "" && len(pairs) > 0 {
		session = pairs[0]
	}
	return response.StatusCode, decoded, session
}

func setupOwnerBody(token string) map[string]any {
	return map[string]any{
		"token": token, "email": "owner@coollabs.io", "password": "correct-horse-battery", "display_name": "Owner",
	}
}

func setupExpect(t *testing.T, step string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s: got %#v, want %#v", step, got, want)
	}
}

func setupStatus(t *testing.T, step string, got, want int, body any) {
	t.Helper()
	if got != want {
		t.Fatalf("%s: status %d, want %d: %v", step, got, want, body)
	}
}

func TestSetupSucceedsOnceAndPublicSignupStaysClosed(t *testing.T) {
	install, token := setupStarted(t, false)

	status, meta, _ := setupCall(t, install, "GET", "/api/meta", nil, "")
	setupStatus(t, "meta", status, 200, meta)
	setupExpect(t, "signup closed", meta["signup_open"], false)
	setupExpect(t, "setup incomplete", meta["setup_complete"], false)
	setupExpect(t, "no demo", meta["demo"], nil)

	status, body, _ := setupCall(t, install, "GET", "/api/setup/status", nil, "")
	setupStatus(t, "setup status", status, 200, body)
	setupExpect(t, "status incomplete", body["complete"], false)

	status, problem, _ := setupCall(t, install, "POST", "/api/auth/register", map[string]any{
		"email": "ada@coollabs.io", "password": "correct-horse-battery", "display_name": "Ada",
	}, "")
	setupStatus(t, "register before setup", status, 403, problem)
	setupExpect(t, "registration closed before setup", problem["code"], "registration_closed")

	status, problem, cookie := setupCall(t, install, "POST", "/api/setup/complete", setupOwnerBody("not-the-token"), "")
	setupStatus(t, "wrong token", status, 401, problem)
	setupExpect(t, "wrong token code", problem["code"], "invalid_setup_token")
	setupExpect(t, "no cookie for a wrong token", cookie, "")

	status, user, cookie := setupCall(t, install, "POST", "/api/setup/complete", setupOwnerBody(token), "")
	setupStatus(t, "setup", status, 201, user)
	if _, has := user["role"]; has {
		t.Fatalf("setup user has no role: %v", user)
	}
	workspace := user["workspaces"].([]any)[0].(map[string]any)
	setupExpect(t, "workspace name", workspace["name"], "My workspace")
	setupExpect(t, "workspace role", workspace["role"], "owner")
	setupExpect(t, "root", user["root"], true)
	setupExpect(t, "installation admin", user["installation_admin"], true)
	setupExpect(t, "email", user["email"], "owner@coollabs.io")
	if cookie == "" {
		t.Fatal("setup sets a session cookie")
	}

	status, me, _ := setupCall(t, install, "GET", "/api/auth/me", nil, cookie)
	setupStatus(t, "me", status, 200, me)
	setupExpect(t, "me email", me["email"], "owner@coollabs.io")
	setupExpect(t, "me root", me["root"], true)

	status, problem, _ = setupCall(t, install, "POST", "/api/setup/complete", setupOwnerBody(token), "")
	setupStatus(t, "second setup", status, 409, problem)
	setupExpect(t, "second setup code", problem["code"], "setup_unavailable")

	status, problem, _ = setupCall(t, install, "POST", "/api/auth/register", map[string]any{
		"email": "second@coollabs.io", "password": "correct-horse-battery", "display_name": "Second",
	}, "")
	setupStatus(t, "register after setup", status, 403, problem)
	setupExpect(t, "registration closed after setup", problem["code"], "registration_closed")

	_, meta, _ = setupCall(t, install, "GET", "/api/meta", nil, "")
	setupExpect(t, "setup complete", meta["setup_complete"], true)
	setupExpect(t, "signup still closed", meta["signup_open"], false)
}

func TestSetupEnvOpenSignupDoesNotOpenRegistration(t *testing.T) {
	install, token := setupStarted(t, true)
	status, problem, _ := setupCall(t, install, "POST", "/api/auth/register", map[string]any{
		"email": "ada@coollabs.io", "password": "correct-horse-battery",
	}, "")
	setupStatus(t, "register before setup", status, 403, problem)
	setupExpect(t, "registration closed before setup", problem["code"], "registration_closed")

	status, body, _ := setupCall(t, install, "POST", "/api/setup/complete", setupOwnerBody(token), "")
	setupStatus(t, "setup", status, 201, body)

	status, problem, _ = setupCall(t, install, "POST", "/api/auth/register", map[string]any{
		"email": "second@coollabs.io", "password": "correct-horse-battery", "display_name": "Second",
	}, "")
	setupStatus(t, "register after setup", status, 403, problem)
	setupExpect(t, "registration closed after setup", problem["code"], "registration_closed")
	status, meta, _ := setupCall(t, install, "GET", "/api/meta", nil, "")
	setupStatus(t, "meta", status, 200, meta)
	setupExpect(t, "signup closed", meta["signup_open"], false)
}

func TestSetupRotateIssuesANewUnusedTokenAndRefusesAfterSetup(t *testing.T) {
	ctx := context.Background()
	install := setupBoot(t, false)
	now := platform.Now()
	first, issued, err := accounts.InitializeSetupToken(ctx, install.db, now)
	if err != nil || !issued {
		t.Fatalf("fresh database issues one setup token: issued %v, err %v", issued, err)
	}
	_, issued, err = accounts.InitializeSetupToken(ctx, install.db, now)
	if err != nil || issued {
		t.Fatalf("a live token is not printed again: issued %v, err %v", issued, err)
	}

	rotated, err := accounts.RotateSetupToken(ctx, install.db, now)
	if err != nil {
		t.Fatal(err)
	}
	if rotated == first {
		t.Fatal("rotation issues a new token")
	}

	status, problem, _ := setupCall(t, install, "POST", "/api/setup/complete", setupOwnerBody(first), "")
	setupStatus(t, "rotated-out token", status, 401, problem)
	setupExpect(t, "rotated-out token code", problem["code"], "invalid_setup_token")

	status, user, cookie := setupCall(t, install, "POST", "/api/setup/complete", setupOwnerBody(rotated), "")
	setupStatus(t, "setup with rotated token", status, 201, user)
	if cookie == "" {
		t.Fatal("setup sets a session cookie")
	}
	setupExpect(t, "root", user["root"], true)

	_, err = accounts.RotateSetupToken(ctx, install.db, now)
	if err == nil || err.Error() != "setup is already complete and cannot run again" {
		t.Fatalf("rotation after setup: got %v, want the already-complete error", err)
	}
}

func TestSetupSessionCookieAuthenticates(t *testing.T) {
	install, token := setupStarted(t, false)
	status, body, cookie := setupCall(t, install, "POST", "/api/setup/complete", setupOwnerBody(token), "")
	setupStatus(t, "setup", status, 201, body)
	if !strings.HasPrefix(cookie, "owlee_session=") {
		t.Fatalf("setup sets owlee_session, got %q", cookie)
	}
	status, me, _ := setupCall(t, install, "GET", "/api/auth/me", nil, cookie)
	setupStatus(t, "me", status, 200, me)
}
