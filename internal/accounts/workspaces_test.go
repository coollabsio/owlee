package accounts_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/internal/accounts"
	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/apptest"
	"github.com/coollabsio/owlee/internal/platform"
)

// wsCall sends a request without an Origin header.
// cookie "" and workspace zero send neither.
func wsCall(t *testing.T, env *apptest.Env, method, path string, body any, cookie string, workspace platform.ID) (int, any, string) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = strings.NewReader(string(data))
	}
	request, err := http.NewRequest(method, env.URL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if cookie != "" {
		request.Header.Set("Cookie", cookie)
	}
	if !workspace.IsZero() {
		request.Header.Set(app.WorkspaceHeader, workspace.String())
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
	var decoded any
	_ = json.Unmarshal(data, &decoded)
	return response.StatusCode, decoded, wsSessionCookie(response.Header, env.App.CookieName())
}

func wsSessionCookie(header http.Header, name string) string {
	for _, value := range header.Values("Set-Cookie") {
		pair, _, _ := strings.Cut(value, ";")
		if strings.HasPrefix(pair, name+"=") {
			return pair
		}
	}
	return ""
}

func wsScoped(t *testing.T, env *apptest.Env, session apptest.Session, method, path string, body any) (int, any) {
	t.Helper()
	status, decoded, _ := wsCall(t, env, method, path, body, session.Cookie, session.WorkspaceID)
	return status, decoded
}

type wsObject = map[string]any

func wsField(t *testing.T, value any, keys ...any) any {
	t.Helper()
	for _, key := range keys {
		switch key := key.(type) {
		case string:
			object, ok := value.(wsObject)
			if !ok {
				t.Fatalf("%v is not an object, want key %q", value, key)
			}
			value = object[key]
		case int:
			list, ok := value.([]any)
			if !ok || key >= len(list) {
				t.Fatalf("%v has no index %d", value, key)
			}
			value = list[key]
		}
	}
	return value
}

func wsList(t *testing.T, value any) []any {
	t.Helper()
	list, ok := value.([]any)
	if !ok {
		t.Fatalf("%v is not a list", value)
	}
	return list
}

func wsNames(t *testing.T, value any) []string {
	t.Helper()
	names := []string{}
	for _, item := range wsList(t, value) {
		names = append(names, wsField(t, item, "name").(string))
	}
	return names
}

func wsExpect(t *testing.T, step string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s: got %#v, want %#v", step, got, want)
	}
}

func wsStatus(t *testing.T, step string, got, want int, body any) {
	t.Helper()
	if got != want {
		t.Fatalf("%s: status %d, want %d: %v", step, got, want, body)
	}
}

func wsEmailOf(t *testing.T, env *apptest.Env, session apptest.Session) string {
	t.Helper()
	status, me, _ := wsCall(t, env, "GET", "/api/auth/me", nil, session.Cookie, platform.ID{})
	wsStatus(t, "me", status, 200, me)
	return wsField(t, me, "email").(string)
}

func wsTokenOf(t *testing.T, invitation any) string {
	t.Helper()
	url, _ := wsField(t, invitation, "url").(string)
	origin, token, found := strings.Cut(url, "/invite/")
	if !found {
		t.Fatalf("invitation url %q has no /invite/ path", url)
	}
	wsExpect(t, "invitation origin", origin, "http://127.0.0.1")
	return token
}

func wsParseID(t *testing.T, value any) platform.ID {
	t.Helper()
	id, err := platform.ParseID(value.(string))
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func wsMembershipURI(t *testing.T, members any, userID platform.ID) string {
	t.Helper()
	for _, row := range wsList(t, members) {
		if wsField(t, row, "user_id") == userID.String() {
			return "/api/members/" + wsField(t, row, "id").(string)
		}
	}
	t.Fatalf("no membership for %s in %v", userID, members)
	return ""
}

func TestWSSetupGivesTheRootUserAWorkspaceAndAProject(t *testing.T) {
	env := apptest.New(t)
	token, issued, err := accounts.InitializeSetupToken(context.Background(), env.App.DB, platform.Now())
	if err != nil || !issued {
		t.Fatalf("fresh database issues one setup token: issued %v, err %v", issued, err)
	}
	status, user, cookie := wsCall(t, env, "POST", "/api/setup/complete", wsObject{
		"token": token, "email": "ada@coollabs.io", "password": "correct-horse-battery", "display_name": "Ada",
	}, "", platform.ID{})
	wsStatus(t, "setup", status, 201, user)
	if cookie == "" {
		t.Fatal("setup sets a session cookie")
	}

	status, me, _ := wsCall(t, env, "GET", "/api/auth/me", nil, cookie, platform.ID{})
	wsStatus(t, "me", status, 200, me)
	wsExpect(t, "root", wsField(t, me, "root"), true)
	wsExpect(t, "installation admin", wsField(t, me, "installation_admin"), true)
	if _, has := me.(wsObject)["role"]; has {
		t.Fatalf("me has no role: %v", me)
	}
	workspaces := wsList(t, wsField(t, me, "workspaces"))
	wsExpect(t, "one workspace", len(workspaces), 1)
	wsExpect(t, "workspace name", wsField(t, workspaces[0], "name"), "My workspace")
	wsExpect(t, "workspace role", wsField(t, workspaces[0], "role"), "owner")

	workspace := wsParseID(t, wsField(t, workspaces[0], "id"))
	status, projects, _ := wsCall(t, env, "GET", "/api/projects", nil, cookie, workspace)
	wsStatus(t, "projects", status, 200, projects)
	wsExpect(t, "project names", wsNames(t, projects), []string{"Default"})
	wsExpect(t, "project color", wsField(t, projects, 0, "color"), "#4f46e5")
}

func TestWSAnyUserCreatesAWorkspaceWithADefaultProject(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		user := env.EditorSession(t)

		status, problem, _ := wsCall(t, env, "POST", "/api/workspaces", wsObject{"name": "   "}, user.Cookie, platform.ID{})
		wsStatus(t, "blank name", status, 422, problem)
		wsExpect(t, "blank name field", wsField(t, problem, "fields", "name"), "Use 1 to 80 characters.")

		status, created, _ := wsCall(t, env, "POST", "/api/workspaces", wsObject{"name": " Side project "}, user.Cookie, platform.ID{})
		wsStatus(t, "create", status, 201, created)
		wsExpect(t, "trimmed name", wsField(t, created, "name"), "Side project")
		wsExpect(t, "creator role", wsField(t, created, "role"), "owner")
		createdID := wsParseID(t, wsField(t, created, "id"))

		status, list, _ := wsCall(t, env, "GET", "/api/workspaces", nil, user.Cookie, platform.ID{})
		wsStatus(t, "list", status, 200, list)
		wsExpect(t, "workspace names", wsNames(t, list), []string{"Test workspace", "Side project"})

		status, projects, _ := wsCall(t, env, "GET", "/api/projects", nil, user.Cookie, createdID)
		wsStatus(t, "projects", status, 200, projects)
		wsExpect(t, "project names", wsNames(t, projects), []string{"Default"})

		status, renamed, _ := wsCall(t, env, "PUT", "/api/workspace", wsObject{"name": "Renamed"}, user.Cookie, createdID)
		wsStatus(t, "rename", status, 200, renamed)
		wsExpect(t, "renamed", wsField(t, renamed, "name"), "Renamed")

		status, body, _ := wsCall(t, env, "DELETE", "/api/workspace", nil, user.Cookie, createdID)
		wsStatus(t, "delete", status, 204, body)
		_, list, _ = wsCall(t, env, "GET", "/api/workspaces", nil, user.Cookie, platform.ID{})
		wsExpect(t, "names after delete", wsNames(t, list), []string{"Test workspace"})
	})
}

func TestWSAnOutsiderGets404ForAForeignWorkspace(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		owner := env.EditorSession(t)
		outsider := env.EditorSession(t)

		for _, workspace := range []platform.ID{owner.WorkspaceID, {}} {
			status, problem, _ := wsCall(t, env, "GET", "/api/projects", nil, outsider.Cookie, workspace)
			wsStatus(t, "outsider projects", status, 404, problem)
			wsExpect(t, "outsider code", wsField(t, problem, "code"), "workspace_not_found")
		}

		status, problem, _ := wsCall(t, env, "GET", "/api/projects", nil, "", owner.WorkspaceID)
		wsStatus(t, "anonymous projects", status, 401, problem)

		uri := "/api/projects/" + owner.ProjectID.String()
		status, problem = wsScoped(t, env, outsider, "PUT", uri, wsObject{"name": "Taken over", "color": "#000000"})
		wsStatus(t, "foreign project update", status, 404, problem)
		status, problem = wsScoped(t, env, outsider, "DELETE", uri, nil)
		wsStatus(t, "foreign project delete", status, 404, problem)
		_, projects := wsScoped(t, env, owner, "GET", "/api/projects", nil)
		wsExpect(t, "owner projects untouched", wsNames(t, projects), []string{"Default"})
	})
}

func TestWSAMemberReadsProjectsAndCannotChangeThem(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		owner := env.EditorSession(t)
		member := env.MemberSession(t, owner.WorkspaceID)
		wsExpect(t, "member project", member.ProjectID, owner.ProjectID)

		status, projects := wsScoped(t, env, member, "GET", "/api/projects", nil)
		wsStatus(t, "member projects", status, 200, projects)
		wsExpect(t, "project names", wsNames(t, projects), []string{"Default"})

		status, problem := wsScoped(t, env, member, "POST", "/api/projects", wsObject{"name": "API", "color": "#0ea5e9"})
		wsStatus(t, "member creates project", status, 403, problem)
		status, problem = wsScoped(t, env, member, "GET", "/api/invitations", nil)
		wsStatus(t, "member lists invitations", status, 403, problem)
		status, problem = wsScoped(t, env, member, "DELETE", "/api/workspace", nil)
		wsStatus(t, "member deletes workspace", status, 403, problem)
	})
}

func TestWSProjectsKeepUniqueNamesAndTheLastOneStays(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		owner := env.EditorSession(t)

		status, problem := wsScoped(t, env, owner, "DELETE", "/api/projects/"+owner.ProjectID.String(), nil)
		wsStatus(t, "delete last project", status, 409, problem)

		status, api := wsScoped(t, env, owner, "POST", "/api/projects", wsObject{"name": "API", "color": "#0EA5E9"})
		wsStatus(t, "create API", status, 201, api)
		wsExpect(t, "lowercased color", wsField(t, api, "color"), "#0ea5e9")

		status, problem = wsScoped(t, env, owner, "POST", "/api/projects", wsObject{"name": "API", "color": "#000000"})
		wsStatus(t, "duplicate name", status, 422, problem)
		wsExpect(t, "duplicate name field", wsField(t, problem, "fields", "name"), "A project with this name already exists.")
		status, problem = wsScoped(t, env, owner, "POST", "/api/projects", wsObject{"name": "Web", "color": "blue"})
		wsStatus(t, "bad color", status, 422, problem)
		wsExpect(t, "bad color field", wsField(t, problem, "fields", "color"), "Use a color like #4f46e5.")

		apiURI := "/api/projects/" + wsField(t, api, "id").(string)
		status, updated := wsScoped(t, env, owner, "PUT", apiURI, wsObject{"name": "Backend", "color": "#111111"})
		wsStatus(t, "update", status, 200, updated)
		_, projects := wsScoped(t, env, owner, "GET", "/api/projects", nil)
		wsExpect(t, "names after update", wsNames(t, projects), []string{"Default", "Backend"})

		status, body := wsScoped(t, env, owner, "DELETE", apiURI, nil)
		wsStatus(t, "delete", status, 204, body)
		_, projects = wsScoped(t, env, owner, "GET", "/api/projects", nil)
		wsExpect(t, "names after delete", wsNames(t, projects), []string{"Default"})
	})
}

func TestWSAnInvitationIsAcceptedOnlyByTheInvitedEmail(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		owner := env.EditorSession(t)
		invitee := env.EditorSession(t)
		stranger := env.EditorSession(t)
		inviteeEmail := wsEmailOf(t, env, invitee)

		status, invitation := wsScoped(t, env, owner, "POST", "/api/invitations", wsObject{"email": inviteeEmail, "role": "admin"})
		wsStatus(t, "invite", status, 201, invitation)
		wsExpect(t, "invitation email", wsField(t, invitation, "email"), inviteeEmail)
		wsExpect(t, "invitation role", wsField(t, invitation, "role"), "admin")
		token := wsTokenOf(t, invitation)
		if env.App.Config.DatabaseURL == "" {
			wsExpect(t, "no mail server is set on a fresh install", len(env.Outbox.Mails()), 0)
		}

		var stored string
		err := env.App.DB.QueryRowContext(context.Background(),
			"SELECT token_hash FROM workspace_invitations WHERE workspace_id = $1", owner.WorkspaceID).Scan(&stored)
		if err != nil {
			t.Fatal(err)
		}
		wsExpect(t, "stored token hash", stored, platform.HashToken(token))

		status, pending := wsScoped(t, env, owner, "GET", "/api/invitations", nil)
		wsStatus(t, "pending", status, 200, pending)
		wsExpect(t, "one pending", len(wsList(t, pending)), 1)
		wsExpect(t, "pending email", wsField(t, pending, 0, "email"), inviteeEmail)
		if _, has := wsField(t, pending, 0).(wsObject)["url"]; has {
			t.Fatalf("pending invitations hide the url: %v", pending)
		}

		status, preview, _ := wsCall(t, env, "GET", "/api/invitations/"+token, nil, "", platform.ID{})
		wsStatus(t, "preview", status, 200, preview)
		wsExpect(t, "preview body", preview, wsObject{
			"workspace_name": "Test workspace", "email": inviteeEmail, "role": "admin", "account_exists": true, "can_register": false,
		})

		accept := "/api/invitations/" + token + "/accept"
		status, problem, _ := wsCall(t, env, "POST", accept, nil, "", platform.ID{})
		wsStatus(t, "anonymous accept", status, 401, problem)
		status, problem, _ = wsCall(t, env, "POST", accept, nil, stranger.Cookie, platform.ID{})
		wsStatus(t, "stranger accept", status, 403, problem)
		status, problem, _ = wsCall(t, env, "GET", "/api/members", nil, stranger.Cookie, owner.WorkspaceID)
		wsStatus(t, "stranger members", status, 404, problem)

		status, accepted, _ := wsCall(t, env, "POST", accept, nil, invitee.Cookie, platform.ID{})
		wsStatus(t, "invitee accept", status, 200, accepted)
		wsExpect(t, "accepted workspace", wsField(t, accepted, "workspace_id"), owner.WorkspaceID.String())

		status, members := wsScoped(t, env, owner, "GET", "/api/members", nil)
		wsStatus(t, "members", status, 200, members)
		roles := [][2]string{}
		for _, member := range wsList(t, members) {
			roles = append(roles, [2]string{wsField(t, member, "email").(string), wsField(t, member, "role").(string)})
		}
		wsExpect(t, "member roles", roles, [][2]string{{wsEmailOf(t, env, owner), "owner"}, {inviteeEmail, "admin"}})

		status, problem, _ = wsCall(t, env, "POST", accept, nil, invitee.Cookie, platform.ID{})
		wsStatus(t, "a link works once", status, 404, problem)
		_, pending = wsScoped(t, env, owner, "GET", "/api/invitations", nil)
		wsExpect(t, "no pending", pending, []any{})

		status, problem = wsScoped(t, env, owner, "POST", "/api/invitations", wsObject{"email": inviteeEmail, "role": "member"})
		wsStatus(t, "invite a member", status, 422, problem)
		wsExpect(t, "already a member", wsField(t, problem, "fields", "email"), "This person is already a member of the workspace.")
	})
}

func TestWSOnlyAnAdminsInvitationCreatesTheAccountWithoutMailOrOpenRegistration(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		owner := env.EditorSession(t)
		email := "New.Person-" + platform.NewID().String() + "@example.com"
		if env.App.Config.DatabaseURL == "" {
			status, problem, _ := wsCall(t, env, "POST", "/api/auth/register", wsObject{"email": strings.ToLower(email)}, "", platform.ID{})
			wsStatus(t, "register on a fresh install", status, 403, problem)
			wsExpect(t, "registration closed", wsField(t, problem, "code"), "registration_closed")
		}

		status, invitation := wsScoped(t, env, owner, "POST", "/api/invitations", wsObject{"email": email, "role": "member"})
		wsStatus(t, "invite", status, 201, invitation)
		token := wsTokenOf(t, invitation)
		_, preview, _ := wsCall(t, env, "GET", "/api/invitations/"+token, nil, "", platform.ID{})
		wsExpect(t, "no account yet", wsField(t, preview, "account_exists"), false)
		wsExpect(t, "owner cannot create accounts", wsField(t, preview, "can_register"), false)

		register := "/api/invitations/" + token + "/register"
		status, problem, cookie := wsCall(t, env, "POST", register, wsObject{"password": "correct-horse-battery"}, "", platform.ID{})
		wsStatus(t, "a workspace owner who is not an installation admin cannot create accounts", status, 403, problem)
		wsExpect(t, "refusal detail", wsField(t, problem, "detail"),
			"Only invitations from an installation admin can create an account. Register, or ask an admin to create your account, then open this link again.")
		wsExpect(t, "no session on refusal", cookie, "")

		if _, err := env.App.DB.ExecContext(context.Background(),
			"UPDATE users SET installation_admin = 1 WHERE id = $1", owner.UserID); err != nil {
			t.Fatal(err)
		}
		_, preview, _ = wsCall(t, env, "GET", "/api/invitations/"+token, nil, "", platform.ID{})
		wsExpect(t, "admin can create accounts", wsField(t, preview, "can_register"), true)
		status, problem, _ = wsCall(t, env, "POST", "/api/invitations/not-a-token/register", wsObject{"password": "correct-horse-battery"}, "", platform.ID{})
		wsStatus(t, "unknown token", status, 404, problem)
		status, problem, _ = wsCall(t, env, "POST", register, wsObject{"password": "short"}, "", platform.ID{})
		wsStatus(t, "short password", status, 422, problem)
		if _, ok := wsField(t, problem, "fields", "password").(string); !ok {
			t.Fatalf("short password names the password field: %v", problem)
		}

		status, user, cookie := wsCall(t, env, "POST", register, wsObject{
			"password": "correct-horse-battery", "display_name": "New Person", "email": "attacker@example.com",
		}, "", platform.ID{})
		wsStatus(t, "register", status, 201, user)
		wsExpect(t, "invited email kept", wsField(t, user, "email"), email)
		wsExpect(t, "display name", wsField(t, user, "display_name"), "New Person")
		wsExpect(t, "not an installation admin", wsField(t, user, "installation_admin"), false)
		wsExpect(t, "joined workspace", wsField(t, user, "workspaces", 0, "id"), owner.WorkspaceID.String())
		wsExpect(t, "joined role", wsField(t, user, "workspaces", 0, "role"), "member")
		if cookie == "" {
			t.Fatal("register signs in")
		}
		status, members, _ := wsCall(t, env, "GET", "/api/members", nil, cookie, owner.WorkspaceID)
		wsStatus(t, "members", status, 200, members)
		wsExpect(t, "two members", len(wsList(t, members)), 2)

		status, problem, _ = wsCall(t, env, "POST", register, wsObject{"password": "correct-horse-battery"}, "", platform.ID{})
		wsStatus(t, "the link works once", status, 404, problem)
		status, body, _ := wsCall(t, env, "POST", "/api/auth/login", wsObject{
			"email": strings.ToLower(email), "password": "correct-horse-battery",
		}, "", platform.ID{})
		wsStatus(t, "login", status, 200, body)
	})
}

func TestWSANewInvitationReplacesTheOldLinkAndIsMailed(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		if err := accounts.PermitSignup(context.Background(), env.App.DB); err != nil {
			t.Fatal(err)
		}
		owner := env.EditorSession(t)
		outsider := env.EditorSession(t)
		body := wsObject{"email": "Grace@Example.com", "role": "member"}

		status, first := wsScoped(t, env, owner, "POST", "/api/invitations", body)
		wsStatus(t, "first invite", status, 201, first)
		status, second := wsScoped(t, env, owner, "POST", "/api/invitations", body)
		wsStatus(t, "second invite", status, 201, second)

		mails := env.Outbox.Mails()
		wsExpect(t, "two mails", len(mails), 2)
		wsExpect(t, "mail recipient", mails[1].To, "grace@example.com")
		if !strings.Contains(mails[1].Text, wsField(t, second, "url").(string)) {
			t.Fatalf("mail carries the new link: %s", mails[1].Text)
		}

		firstLink := "/api/invitations/" + wsTokenOf(t, first)
		status, problem, _ := wsCall(t, env, "GET", firstLink, nil, "", platform.ID{})
		wsStatus(t, "old link", status, 404, problem)
		secondLink := "/api/invitations/" + wsTokenOf(t, second)
		status, preview, _ := wsCall(t, env, "GET", secondLink, nil, "", platform.ID{})
		wsStatus(t, "new link", status, 200, preview)
		wsExpect(t, "preview email", wsField(t, preview, "email"), "Grace@Example.com")

		byID := "/api/invitations/" + wsField(t, second, "id").(string)
		status, problem = wsScoped(t, env, outsider, "DELETE", byID, nil)
		wsStatus(t, "outsider revokes", status, 404, problem)
		status, problem = wsScoped(t, env, owner, "DELETE", byID, nil)
		wsStatus(t, "owner revokes", status, 204, problem)
		status, problem, _ = wsCall(t, env, "GET", secondLink, nil, "", platform.ID{})
		wsStatus(t, "revoked link", status, 404, problem)
	})
}

func TestWSTheOwnerStaysAndAMemberCanLeave(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		owner := env.EditorSession(t)
		member := env.MemberSession(t, owner.WorkspaceID)
		other := env.MemberSession(t, owner.WorkspaceID)

		_, members := wsScoped(t, env, owner, "GET", "/api/members", nil)
		ownerURI := wsMembershipURI(t, members, owner.UserID)
		memberURI := wsMembershipURI(t, members, member.UserID)
		otherURI := wsMembershipURI(t, members, other.UserID)

		status, problem := wsScoped(t, env, owner, "DELETE", ownerURI, nil)
		wsStatus(t, "owner removes self", status, 409, problem)
		status, problem = wsScoped(t, env, owner, "PUT", ownerURI, wsObject{"role": "member"})
		wsStatus(t, "owner demotes self", status, 409, problem)

		status, problem = wsScoped(t, env, member, "DELETE", otherURI, nil)
		wsStatus(t, "member removes other", status, 403, problem)
		status, problem = wsScoped(t, env, member, "PUT", memberURI, wsObject{"role": "admin"})
		wsStatus(t, "member promotes self", status, 403, problem)

		status, promoted := wsScoped(t, env, owner, "PUT", otherURI, wsObject{"role": "admin"})
		wsStatus(t, "owner promotes other", status, 200, promoted)
		wsExpect(t, "promoted role", wsField(t, promoted, "role"), "admin")
		status, problem = wsScoped(t, env, other, "DELETE", ownerURI, nil)
		wsStatus(t, "admin removes owner", status, 409, problem)

		status, problem = wsScoped(t, env, member, "DELETE", memberURI, nil)
		wsStatus(t, "member leaves", status, 204, problem)
		status, problem = wsScoped(t, env, member, "GET", "/api/projects", nil)
		wsStatus(t, "former member projects", status, 404, problem)
		_, members = wsScoped(t, env, owner, "GET", "/api/members", nil)
		wsExpect(t, "two members left", len(wsList(t, members)), 2)
	})
}

func TestWSRemovingAnAdminRevokesTheirPendingInvitations(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		owner := env.EditorSession(t)
		admin := env.MemberSession(t, owner.WorkspaceID)
		_, members := wsScoped(t, env, owner, "GET", "/api/members", nil)
		uri := wsMembershipURI(t, members, admin.UserID)
		status, body := wsScoped(t, env, owner, "PUT", uri, wsObject{"role": "admin"})
		wsStatus(t, "promote", status, 200, body)
		status, invitation := wsScoped(t, env, admin, "POST", "/api/invitations", wsObject{"email": "backdoor@example.com", "role": "admin"})
		wsStatus(t, "admin invites", status, 201, invitation)

		status, body = wsScoped(t, env, owner, "DELETE", uri, nil)
		wsStatus(t, "remove admin", status, 204, body)
		_, pending := wsScoped(t, env, owner, "GET", "/api/invitations", nil)
		wsExpect(t, "no pending", pending, []any{})
		status, body, _ = wsCall(t, env, "GET", "/api/invitations/"+wsTokenOf(t, invitation), nil, "", platform.ID{})
		wsStatus(t, "revoked link", status, 404, body)
	})
}

func TestWSScopesAWorkspace(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		owner := env.EditorSession(t)
		member := env.MemberSession(t, owner.WorkspaceID)
		invitee := env.EditorSession(t)

		status, problem := wsScoped(t, env, owner, "DELETE", "/api/projects/"+owner.ProjectID.String(), nil)
		wsStatus(t, "delete last project", status, 409, problem)
		project := wsObject{"name": "API", "color": "#0ea5e9"}
		status, problem = wsScoped(t, env, member, "POST", "/api/projects", project)
		wsStatus(t, "member creates project", status, 403, problem)
		status, api := wsScoped(t, env, owner, "POST", "/api/projects", project)
		wsStatus(t, "owner creates project", status, 201, api)
		status, renamed := wsScoped(t, env, owner, "PUT", "/api/projects/"+wsField(t, api, "id").(string), wsObject{"name": "Backend", "color": "#111111"})
		wsStatus(t, "rename project", status, 200, renamed)
		status, projects := wsScoped(t, env, member, "GET", "/api/projects", nil)
		wsStatus(t, "member projects", status, 200, projects)
		wsExpect(t, "project names", wsNames(t, projects), []string{"Default", "Backend"})

		status, problem, _ = wsCall(t, env, "GET", "/api/projects", nil, invitee.Cookie, owner.WorkspaceID)
		wsStatus(t, "invitee before joining", status, 404, problem)

		body := wsObject{"email": wsEmailOf(t, env, invitee), "role": "member"}
		status, first := wsScoped(t, env, owner, "POST", "/api/invitations", body)
		wsStatus(t, "first invite", status, 201, first)
		status, second := wsScoped(t, env, owner, "POST", "/api/invitations", body)
		wsStatus(t, "second invite", status, 201, second)
		status, pending := wsScoped(t, env, owner, "GET", "/api/invitations", nil)
		wsStatus(t, "pending", status, 200, pending)
		wsExpect(t, "one pending", len(wsList(t, pending)), 1)
		status, accepted, _ := wsCall(t, env, "POST", "/api/invitations/"+wsTokenOf(t, second)+"/accept", nil, invitee.Cookie, platform.ID{})
		wsStatus(t, "accept", status, 200, accepted)
		status, members := wsScoped(t, env, owner, "GET", "/api/members", nil)
		wsStatus(t, "members", status, 200, members)
		wsExpect(t, "three members", len(wsList(t, members)), 3)
		_, me, _ := wsCall(t, env, "GET", "/api/auth/me", nil, invitee.Cookie, platform.ID{})
		wsExpect(t, "invitee in two workspaces", len(wsList(t, wsField(t, me, "workspaces"))), 2)

		status, problem = wsScoped(t, env, owner, "DELETE", "/api/workspace", nil)
		wsStatus(t, "delete workspace", status, 204, problem)
		_, me, _ = wsCall(t, env, "GET", "/api/auth/me", nil, invitee.Cookie, platform.ID{})
		wsExpect(t, "invitee in one workspace", len(wsList(t, wsField(t, me, "workspaces"))), 1)
	})
}

func wsNewToken(t *testing.T, env *apptest.Env, session apptest.Session, scopes []string, resources any) string {
	t.Helper()
	status, created := wsScoped(t, env, session, "POST", "/api/api-tokens",
		wsObject{"name": "CI", "scopes": scopes, "expires_in_days": nil, "resources": resources})
	wsStatus(t, "create token", status, 201, created)
	return wsField(t, created, "token").(string)
}

// wsWithToken sends a request with only the bearer token.
func wsWithToken(t *testing.T, env *apptest.Env, token, method, path string, body any) (int, any) {
	t.Helper()
	text := ""
	if body != nil {
		text = tokEncode(t, body)
	}
	reply := tokCall(t, env, method, path, text, tokBearer(token)...)
	return reply.status, reply.body
}

var wsSettingsScopes = []string{
	"projects:read",
	"projects:write",
	"projects:delete",
	"workspace:read",
	"workspace:write",
	"members:read",
	"members:delete",
	"audit:read",
}

func TestWSALimitedTokenSeesItsProjectsAndNoWorkspaceSettings(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		owner := env.EditorSession(t)
		shop := owner.ProjectID.String()
		status, created := wsScoped(t, env, owner, "POST", "/api/projects", wsObject{"name": "Billing"})
		wsStatus(t, "create Billing", status, 201, created)
		billing := wsField(t, created, "id").(string)
		limit := wsObject{"projects": []string{billing}, "error_apps": []string{}}
		// Workspace-wide scopes cannot go with a resource limit.
		status, problem := wsScoped(t, env, owner, "POST", "/api/api-tokens",
			wsObject{"name": "CI", "scopes": wsSettingsScopes, "expires_in_days": nil, "resources": limit})
		wsStatus(t, "settings scopes with a limit", status, 422, problem)
		limited := wsNewToken(t, env, owner, wsSettingsScopes[:4], limit)

		status, projects := wsWithToken(t, env, limited, "GET", "/api/projects", nil)
		wsStatus(t, "limited projects", status, 200, projects)
		wsExpect(t, "limited project names", wsNames(t, projects), []string{"Billing"})
		status, problem = wsWithToken(t, env, limited, "PUT", "/api/projects/"+shop, wsObject{"name": "Shop"})
		wsStatus(t, "rename foreign project", status, 404, problem)
		status, problem = wsWithToken(t, env, limited, "DELETE", "/api/projects/"+shop, nil)
		wsStatus(t, "delete foreign project", status, 404, problem)
		status, renamed := wsWithToken(t, env, limited, "PUT", "/api/projects/"+billing, wsObject{"name": "Invoices"})
		wsStatus(t, "rename own project", status, 200, renamed)

		status, workspace := wsWithToken(t, env, limited, "GET", "/api/workspace", nil)
		wsStatus(t, "workspace", status, 200, workspace)
		wsExpect(t, "workspace id", wsField(t, workspace, "id"), owner.WorkspaceID.String())
		wsExpect(t, "workspace role", wsField(t, workspace, "role"), "owner")

		status, problem = wsWithToken(t, env, limited, "POST", "/api/projects", wsObject{"name": "API"})
		wsStatus(t, "create project", status, 403, problem)
		wsExpect(t, "create project code", wsField(t, problem, "code"), "resource_not_allowed")
	})
}

func TestWSTheAuditLogPagesNewestFirstForEditors(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		owner := env.EditorSession(t)
		member := env.MemberSession(t, owner.WorkspaceID)
		token := wsNewToken(t, env, owner, wsSettingsScopes, nil)
		for _, name := range []string{"API", "Web"} {
			status, body := wsWithToken(t, env, token, "POST", "/api/projects", wsObject{"name": name})
			wsStatus(t, "create "+name, status, 201, body)
		}
		status, renamed := wsWithToken(t, env, token, "PUT", "/api/workspace", wsObject{"name": "Renamed"})
		wsStatus(t, "rename workspace", status, 200, renamed)
		_, workspace := wsWithToken(t, env, token, "GET", "/api/workspace", nil)
		wsExpect(t, "workspace name", wsField(t, workspace, "name"), "Renamed")

		ours := []string{}
		path := "/api/audit?limit=2"
		for {
			status, page := wsWithToken(t, env, token, "GET", path, nil)
			wsStatus(t, path, status, 200, page)
			for _, item := range wsList(t, wsField(t, page, "items")) {
				wsExpect(t, "actor", wsField(t, item, "actor", "id"), owner.UserID.String())
				action := wsField(t, item, "action").(string)
				if strings.HasPrefix(action, "project.") || strings.HasPrefix(action, "workspace.") {
					ours = append(ours, action)
				}
			}
			cursor, ok := wsField(t, page, "next_cursor").(string)
			if !ok {
				break
			}
			path = "/api/audit?limit=2&cursor=" + cursor
		}
		wsExpect(t, "audit actions", ours, []string{"workspace.renamed", "project.created", "project.created"})

		status, page := wsScoped(t, env, owner, "GET", "/api/audit", nil)
		wsStatus(t, "owner cookie audit", status, 200, page)
		status, problem := wsScoped(t, env, member, "GET", "/api/audit", nil)
		wsStatus(t, "member audit", status, 403, problem)
	})
}

func TestWSAnAdminTokenInvitesAndChangesRolesButOnlyTheOwnerDeletesTheWorkspace(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		owner := env.EditorSession(t)
		admin := env.MemberSession(t, owner.WorkspaceID)
		member := env.MemberSession(t, owner.WorkspaceID)
		_, members := wsScoped(t, env, owner, "GET", "/api/members", nil)
		adminURI := wsMembershipURI(t, members, admin.UserID)
		memberURI := wsMembershipURI(t, members, member.UserID)
		promote := wsObject{"role": "admin"}
		status, body := wsScoped(t, env, owner, "PUT", adminURI, promote)
		wsStatus(t, "promote admin", status, 200, body)
		token := wsNewToken(t, env, admin, []string{"members:read", "members:write"}, nil)

		status, invitation := wsWithToken(t, env, token, "POST", "/api/invitations",
			wsObject{"email": "new@example.com", "role": "member"})
		wsStatus(t, "token invites", status, 201, invitation)
		_, pending := wsScoped(t, env, owner, "GET", "/api/invitations", nil)
		wsExpect(t, "pending email", wsField(t, pending, 0, "email"), "new@example.com")

		status, body = wsWithToken(t, env, token, "PUT", memberURI, wsObject{"role": "owner"})
		wsStatus(t, "token makes an owner", status, 422, body)
		status, changed := wsWithToken(t, env, token, "PUT", memberURI, promote)
		wsStatus(t, "token promotes member", status, 200, changed)
		wsExpect(t, "promoted role", wsField(t, changed, "role"), "admin")

		// An admin cannot choose workspace:delete (see the token tests), and the
		// route itself refuses anyone but the owner.
		status, problem := wsScoped(t, env, admin, "DELETE", "/api/workspace", nil)
		wsStatus(t, "admin deletes workspace", status, 403, problem)
		wsExpect(t, "admin delete code", wsField(t, problem, "code"), "forbidden")
		ownerToken := wsNewToken(t, env, owner, []string{"workspace:delete"}, nil)
		status, body = wsWithToken(t, env, ownerToken, "DELETE", "/api/workspace", nil)
		wsStatus(t, "owner token deletes workspace", status, 204, body)
		status, body = wsScoped(t, env, owner, "GET", "/api/workspace", nil)
		wsStatus(t, "deleted workspace", status, 404, body)
	})
}

func TestWSAnAdminTokenThatRemovesItsOwnMemberStopsWorking(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		owner := env.EditorSession(t)
		admin := env.MemberSession(t, owner.WorkspaceID)
		_, members := wsScoped(t, env, owner, "GET", "/api/members", nil)
		uri := wsMembershipURI(t, members, admin.UserID)
		status, body := wsScoped(t, env, owner, "PUT", uri, wsObject{"role": "admin"})
		wsStatus(t, "promote admin", status, 200, body)
		token := wsNewToken(t, env, admin, []string{"members:read", "members:delete", "workspace:read"}, nil)
		status, body = wsWithToken(t, env, token, "DELETE", uri, nil)
		wsStatus(t, "token removes its own member", status, 204, body)
		status, body = wsWithToken(t, env, token, "GET", "/api/workspace", nil)
		wsStatus(t, "token after removal", status, 401, body)
	})
}

func TestWSRemovingAMemberRevokesTheirTokensForGood(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		owner := env.EditorSession(t)
		removed := env.MemberSession(t, owner.WorkspaceID)
		leaver := env.MemberSession(t, owner.WorkspaceID)
		_, members := wsScoped(t, env, owner, "GET", "/api/members", nil)
		removedURI := wsMembershipURI(t, members, removed.UserID)
		status, body := wsScoped(t, env, owner, "PUT", removedURI, wsObject{"role": "admin"})
		wsStatus(t, "promote", status, 200, body)
		removedToken := wsNewToken(t, env, removed, []string{"members:read", "status:write"}, nil)
		leaverToken := wsNewToken(t, env, leaver, []string{"members:read"}, nil)

		status, body = wsScoped(t, env, owner, "DELETE", removedURI, nil)
		wsStatus(t, "owner removes admin", status, 204, body)
		status, body = wsScoped(t, env, leaver, "DELETE", wsMembershipURI(t, members, leaver.UserID), nil)
		wsStatus(t, "member leaves", status, 204, body)

		for _, back := range []struct {
			name    string
			session apptest.Session
			token   string
		}{{"removed", removed, removedToken}, {"leaver", leaver, leaverToken}} {
			status, invitation := wsScoped(t, env, owner, "POST", "/api/invitations", wsObject{"email": wsEmailOf(t, env, back.session), "role": "member"})
			wsStatus(t, back.name+" invite again", status, 201, invitation)
			status, body, _ = wsCall(t, env, "POST", "/api/invitations/"+wsTokenOf(t, invitation)+"/accept", nil, back.session.Cookie, platform.ID{})
			wsStatus(t, back.name+" accept again", status, 200, body)

			status, body = wsWithToken(t, env, back.token, "GET", "/api/members", nil)
			wsStatus(t, back.name+" old token after rejoining", status, 401, body)
			status, tokens := wsScoped(t, env, back.session, "GET", "/api/api-tokens", nil)
			wsStatus(t, back.name+" token list", status, 200, tokens)
			wsExpect(t, back.name+" no old tokens listed", tokens, []any{})
		}
	})
}
