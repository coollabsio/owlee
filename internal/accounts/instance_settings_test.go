package accounts_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/internal/accounts"
	"github.com/coollabsio/owlee/internal/apptest"
	"github.com/coollabsio/owlee/internal/platform"
)

type settingsReply struct {
	status int
	raw    string
	body   map[string]any
	cookie string
}

func settingsStarted(t *testing.T, envSMTP bool) (*apptest.Env, string) {
	t.Helper()
	env := apptest.New(t)
	if envSMTP {
		username, password := "env-user", "env-secret"
		env.App.Config.SMTP = &platform.SMTPConfig{
			Host: "smtp.env.example", Port: 2525, Username: &username, Password: &password, From: "env@example.com",
		}
	}
	token, issued, err := accounts.InitializeSetupToken(context.Background(), env.App.DB, platform.Now())
	if err != nil || !issued {
		t.Fatalf("setup token: issued %v, err %v", issued, err)
	}
	return env, token
}

func settingsCall(t *testing.T, env *apptest.Env, method, path, body, cookie string) settingsReply {
	t.Helper()
	request, err := http.NewRequest(method, env.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	if cookie != "" {
		request.Header.Set("Cookie", cookie)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	reply := settingsReply{status: response.StatusCode, raw: string(data)}
	_ = json.Unmarshal(data, &reply.body)
	var pairs []string
	for _, value := range response.Header.Values("Set-Cookie") {
		pair, _, _ := strings.Cut(value, ";")
		pairs = append(pairs, pair)
	}
	for _, pair := range pairs {
		if strings.HasPrefix(pair, "owlee_session=") {
			reply.cookie = pair
		}
	}
	if reply.cookie == "" && len(pairs) > 0 {
		reply.cookie = pairs[0]
	}
	return reply
}

func settingsField(reply settingsReply, path ...string) any {
	var value any = reply.body
	for _, key := range path {
		object, _ := value.(map[string]any)
		value = object[key]
	}
	return value
}

func settingsExpect(t *testing.T, step string, reply settingsReply, wantStatus int, fields map[string]any) {
	t.Helper()
	if reply.status != wantStatus {
		t.Fatalf("%s: status %d, want %d: %s", step, reply.status, wantStatus, reply.raw)
	}
	for path, want := range fields {
		if got := settingsField(reply, strings.Split(path, ".")...); got != want {
			t.Fatalf("%s: %s = %#v, want %#v: %s", step, path, got, want, reply.raw)
		}
	}
}

// settingsRegister asks for the link, then follows the one in the mail.
func settingsRegister(t *testing.T, env *apptest.Env, email string) settingsReply {
	t.Helper()
	reply := settingsCall(t, env, "POST", "/api/auth/register", `{"email":"`+email+`"}`, "")
	if reply.status != http.StatusAccepted {
		return reply
	}
	mails := env.Outbox.Mails()
	if len(mails) == 0 {
		t.Fatal("register sends a mail")
	}
	_, rest, found := strings.Cut(mails[len(mails)-1].Text, "token=")
	fields := strings.Fields(rest)
	if !found || len(fields) == 0 {
		t.Fatalf("no link in the mail: %s", mails[len(mails)-1].Text)
	}
	return settingsCall(t, env, "POST", "/api/auth/register/complete",
		`{"token":"`+fields[0]+`","password":"correct-horse-battery","display_name":"Member"}`, "")
}

func settingsRootSession(t *testing.T, env *apptest.Env, token string) string {
	t.Helper()
	reply := settingsCall(t, env, "POST", "/api/setup/complete",
		`{"token":"`+token+`","email":"owner@coollabs.io","password":"correct-horse-battery","display_name":"Andras"}`, "")
	settingsExpect(t, "complete setup", reply, http.StatusCreated, map[string]any{"root": true, "installation_admin": true})
	if reply.cookie == "" {
		t.Fatal("setup sets a session cookie")
	}
	return reply.cookie
}

func TestSettingsRootOpensRegistrationOnlyAfterSMTPAndMembersCannot(t *testing.T) {
	env, token := settingsStarted(t, false)
	root := settingsRootSession(t, env, token)

	settingsExpect(t, "settings without a session", settingsCall(t, env, "GET", "/api/admin/settings", "", ""), http.StatusUnauthorized, nil)

	settings := settingsCall(t, env, "GET", "/api/admin/settings", "", root)
	settingsExpect(t, "root reads settings", settings, http.StatusOK, map[string]any{
		"registration_open":      false,
		"smtp_ready":             false,
		"initialized":            true,
		"root_user.email":        "owner@coollabs.io",
		"root_user.display_name": "Andras",
		"smtp":                   nil,
	})

	reply := settingsCall(t, env, "PUT", "/api/admin/settings/registration", `{"open":true}`, root)
	settingsExpect(t, "open registration without SMTP", reply, http.StatusConflict, map[string]any{"code": "email_not_configured"})

	settingsExpect(t, "register while closed", settingsRegister(t, env, "second@coollabs.io"), http.StatusForbidden,
		map[string]any{"code": "registration_closed"})

	saved := settingsCall(t, env, "PUT", "/api/admin/settings/smtp",
		`{"host":"smtp.example.com","port":587,"username":"mailer","password":"secret-pass","from":"status@example.com"}`, root)
	settingsExpect(t, "save SMTP", saved, http.StatusOK, map[string]any{
		"smtp.source": "saved", "smtp.has_password": true, "smtp_ready": true,
	})
	if strings.Contains(saved.raw, "secret-pass") {
		t.Fatalf("saved settings leak the password: %s", saved.raw)
	}

	reply = settingsCall(t, env, "PUT", "/api/admin/settings/registration", `{"open":true}`, root)
	settingsExpect(t, "open registration", reply, http.StatusOK, map[string]any{"registration_open": true})

	settingsExpect(t, "meta while open", settingsCall(t, env, "GET", "/api/meta", "", ""), http.StatusOK, map[string]any{"signup_open": true})

	member := settingsRegister(t, env, "second@coollabs.io")
	settingsExpect(t, "register while open", member, http.StatusCreated, map[string]any{"root": false, "installation_admin": false})
	if workspaces, ok := settingsField(member, "workspaces").([]any); !ok || len(workspaces) != 0 {
		t.Fatalf("a new member has no workspaces: %s", member.raw)
	}
	if member.cookie == "" {
		t.Fatal("registration sets a session cookie")
	}
	memberCookie := member.cookie

	settingsExpect(t, "member reads settings", settingsCall(t, env, "GET", "/api/admin/settings", "", memberCookie), http.StatusForbidden, nil)
	settingsExpect(t, "member closes registration",
		settingsCall(t, env, "PUT", "/api/admin/settings/registration", `{"open":false}`, memberCookie), http.StatusForbidden, nil)
	settingsExpect(t, "member lists users", settingsCall(t, env, "GET", "/api/admin/users", "", memberCookie), http.StatusForbidden, nil)

	memberID, _ := settingsField(member, "id").(string)
	settingsExpect(t, "member promotes self",
		settingsCall(t, env, "PUT", "/api/admin/users/"+memberID+"/admin", `{"admin":true}`, memberCookie), http.StatusForbidden, nil)

	reply = settingsCall(t, env, "PUT", "/api/admin/users/"+memberID+"/admin", `{"admin":true}`, root)
	settingsExpect(t, "root promotes member", reply, http.StatusOK, map[string]any{"installation_admin": true, "root": false})

	reply = settingsCall(t, env, "GET", "/api/auth/me", "", memberCookie)
	settingsExpect(t, "promoted member me", reply, http.StatusOK, map[string]any{"installation_admin": true, "root": false})

	users := settingsCall(t, env, "GET", "/api/admin/users", "", memberCookie)
	settingsExpect(t, "admin lists users", users, http.StatusOK, nil)
	var listed []map[string]any
	if err := json.Unmarshal([]byte(users.raw), &listed); err != nil {
		t.Fatalf("users is a list: %s", users.raw)
	}
	foundRoot := false
	for _, user := range listed {
		foundRoot = foundRoot || (user["root"] == true && user["email"] == "owner@coollabs.io")
	}
	if !foundRoot {
		t.Fatalf("users list the root user: %s", users.raw)
	}
	// Signed in, so active; registered without a workspace.
	foundMember := false
	for _, user := range listed {
		if user["id"] != memberID {
			continue
		}
		foundMember = true
		if _, active := user["last_active_at"].(string); user["workspace_count"] != float64(0) || !active {
			t.Fatalf("member in the users list: %v", user)
		}
	}
	if !foundMember {
		t.Fatalf("users list the member: %s", users.raw)
	}

	settingsExpect(t, "installation admin closes registration",
		settingsCall(t, env, "PUT", "/api/admin/settings/registration", `{"open":false}`, memberCookie), http.StatusForbidden, nil)

	rootID, _ := settingsField(settings, "root_user", "id").(string)
	reply = settingsCall(t, env, "PUT", "/api/admin/users/"+rootID+"/admin", `{"admin":false}`, root)
	settingsExpect(t, "demote root", reply, http.StatusConflict, map[string]any{"detail": "The root user stays an installation admin."})

	reply = settingsCall(t, env, "PUT", "/api/admin/users/"+memberID+"/admin", `{"admin":false}`, root)
	settingsExpect(t, "demote member", reply, http.StatusOK, map[string]any{"installation_admin": false})

	reply = settingsCall(t, env, "DELETE", "/api/admin/settings/smtp", "", root)
	settingsExpect(t, "clear SMTP", reply, http.StatusOK, map[string]any{"registration_open": false, "smtp_ready": false, "smtp": nil})

	settingsExpect(t, "meta after clearing", settingsCall(t, env, "GET", "/api/meta", "", ""), http.StatusOK, map[string]any{"signup_open": false})
	settingsExpect(t, "register after clearing", settingsRegister(t, env, "third@coollabs.io"), http.StatusForbidden,
		map[string]any{"code": "registration_closed"})

	reply = settingsCall(t, env, "PUT", "/api/admin/settings/registration", `{"open":true}`, root)
	settingsExpect(t, "open registration after clearing", reply, http.StatusConflict, map[string]any{"code": "email_not_configured"})
}

func TestSettingsEnvironmentSMTPCanOpenRegistrationAndClearingStillClosesIt(t *testing.T) {
	env, token := settingsStarted(t, true)
	root := settingsRootSession(t, env, token)

	settings := settingsCall(t, env, "GET", "/api/admin/settings", "", root)
	settingsExpect(t, "root reads settings", settings, http.StatusOK, map[string]any{
		"smtp_ready": true, "smtp.source": "environment", "smtp.host": "smtp.env.example",
	})
	if strings.Contains(settings.raw, "env-secret") {
		t.Fatalf("settings leak the environment password: %s", settings.raw)
	}

	reply := settingsCall(t, env, "PUT", "/api/admin/settings/registration", `{"open":true}`, root)
	settingsExpect(t, "open registration", reply, http.StatusOK, map[string]any{"registration_open": true})

	settingsExpect(t, "register while open", settingsRegister(t, env, "env@coollabs.io"), http.StatusCreated, nil)

	reply = settingsCall(t, env, "DELETE", "/api/admin/settings/smtp", "", root)
	settingsExpect(t, "clear saved SMTP", reply, http.StatusOK, map[string]any{
		"registration_open": false, "smtp.source": "environment", "smtp_ready": true,
	})

	settingsExpect(t, "register after clearing", settingsRegister(t, env, "later@coollabs.io"), http.StatusForbidden,
		map[string]any{"code": "registration_closed"})
}

func TestSettingsOnlyAnAdminReadsTheUpdateStatus(t *testing.T) {
	env, token := settingsStarted(t, false)
	root := settingsRootSession(t, env, token)

	settingsExpect(t, "update without a session", settingsCall(t, env, "GET", "/api/admin/update", "", ""), http.StatusUnauthorized, nil)

	// TestingConfig turns the check off, so no release is newer.
	settingsExpect(t, "root reads the update", settingsCall(t, env, "GET", "/api/admin/update", "", root), http.StatusOK, map[string]any{
		"current_version": platform.Version,
		"latest_version":  nil,
		"release_url":     nil,
	})
}
