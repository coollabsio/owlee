package workspaces

import (
	"strings"
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
)

func TestSetupGivesTheRootUserAWorkspaceAndAProject(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	root := s.Owner()

	me := root.As("", "").Get("/api/auth/me").Expect(200)
	me.Eq("root", true).Eq("installation_admin", true).Missing("role")
	if n := me.Len("workspaces"); n != 1 {
		t.Fatalf("root has %d workspaces\n%s", n, me.Text())
	}
	me.Eq("workspaces.0.name", "My workspace").Eq("workspaces.0.role", "owner")

	projects := root.As(me.Str("workspaces.0.id"), "").Get("/api/projects").Expect(200)
	eqStrings(t, "projects", names(t, projects), "Default")
	projects.Eq("0.color", "#4f46e5")
}

func TestAnyUserCreatesAWorkspaceWithADefaultProject(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	user := s.Editor()
	bare := user.As("", "")

	bare.Post("/api/workspaces", map[string]any{"name": "   "}).Expect(422).
		Eq("fields.name", "Use 1 to 80 characters.")

	created := bare.Post("/api/workspaces", map[string]any{"name": " Side project "}).Expect(201)
	created.Eq("name", "Side project").Eq("role", "owner")
	side := user.As(created.Str("id"), "")

	eqStrings(t, "workspaces", names(t, bare.Get("/api/workspaces").Expect(200)), "Test workspace", "Side project")
	eqStrings(t, "projects", names(t, side.Get("/api/projects").Expect(200)), "Default")

	side.Put("/api/workspace", map[string]any{"name": "Renamed"}).Expect(200).Eq("name", "Renamed")
	side.Delete("/api/workspace").Expect(204)
	eqStrings(t, "workspaces", names(t, bare.Get("/api/workspaces").Expect(200)), "Test workspace")
}

func TestAnOutsiderGets404ForAForeignWorkspace(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Editor()
	outsider := s.Editor()

	for _, workspace := range []string{owner.Workspace, ""} {
		outsider.As(workspace, "").Get("/api/projects").Problem(404, "workspace_not_found")
	}
	s.Anon().As(owner.Workspace, "").Get("/api/projects").Expect(401)

	uri := "/api/projects/" + owner.Project
	outsider.Put(uri, map[string]any{"name": "Taken over", "color": "#000000"}).Expect(404)
	outsider.Delete(uri).Expect(404)
	eqStrings(t, "projects", names(t, owner.Get("/api/projects").Expect(200)), "Default")
}

func TestAMemberReadsProjectsAndCannotChangeThem(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Editor()
	member := s.Member(owner)

	projects := member.Get("/api/projects").Expect(200)
	eqStrings(t, "projects", names(t, projects), "Default")
	projects.Eq("0.id", owner.Project)

	member.Post("/api/projects", map[string]any{"name": "API", "color": "#0ea5e9"}).Expect(403)
	member.Get("/api/invitations").Expect(403)
	member.Delete("/api/workspace").Expect(403)
}

func TestProjectsKeepUniqueNamesAndTheLastOneStays(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Editor()

	owner.Delete("/api/projects/" + owner.Project).Expect(409)

	api := owner.Post("/api/projects", map[string]any{"name": "API", "color": "#0EA5E9"}).Expect(201)
	api.Eq("color", "#0ea5e9")

	owner.Post("/api/projects", map[string]any{"name": "API", "color": "#000000"}).Expect(422).
		Eq("fields.name", "A project with this name already exists.")
	owner.Post("/api/projects", map[string]any{"name": "Web", "color": "blue"}).Expect(422).
		Eq("fields.color", "Use a color like #4f46e5.")

	apiURI := "/api/projects/" + api.Str("id")
	owner.Put(apiURI, map[string]any{"name": "Backend", "color": "#111111"}).Expect(200)
	eqStrings(t, "projects", names(t, owner.Get("/api/projects").Expect(200)), "Default", "Backend")

	owner.Delete(apiURI).Expect(204)
	eqStrings(t, "projects", names(t, owner.Get("/api/projects").Expect(200)), "Default")
}

func TestAnInvitationIsAcceptedOnlyByTheInvitedEmail(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Editor()
	invitee := s.Editor().As("", "")
	stranger := s.Editor().As("", "")

	invitation := owner.Post("/api/invitations", map[string]any{"email": invitee.Email, "role": "admin"}).Expect(201)
	invitation.Eq("email", invitee.Email).Eq("role", "admin")
	token := tokenOf(t, s, invitation)

	// hook: sql the link token is stored only as its SHA-256 hex digest
	var stored string
	if err := s.DB().QueryRow("SELECT token_hash FROM workspace_invitations WHERE workspace_id = $1", owner.Workspace).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != sha256Hex(token) {
		t.Fatalf("stored token_hash %q is not the SHA-256 of the link token", stored)
	}

	pending := owner.Get("/api/invitations").Expect(200)
	if n := pending.Len(""); n != 1 {
		t.Fatalf("%d pending invitations\n%s", n, pending.Text())
	}
	pending.Eq("0.email", invitee.Email).Missing("0.url")

	s.Anon().Get("/api/invitations/"+token).Expect(200).Eq("", map[string]any{
		"workspace_name": "Test workspace",
		"email":          invitee.Email,
		"role":           "admin",
		"account_exists": true,
		"can_register":   false,
	})

	accept := "/api/invitations/" + token + "/accept"
	s.Anon().Post(accept, nil).Expect(401)
	stranger.Post(accept, nil).Expect(403)
	stranger.As(owner.Workspace, "").Get("/api/members").Expect(404)

	invitee.Post(accept, nil).Expect(200).Eq("workspace_id", owner.Workspace)

	members := owner.Get("/api/members").Expect(200)
	got := []string{}
	for i := 0; i < members.Len(""); i++ {
		got = append(got, members.Str(itoa(i)+".email")+" "+members.Str(itoa(i)+".role"))
	}
	eqStrings(t, "members", got, owner.Email+" owner", invitee.Email+" admin")

	invitee.Post(accept, nil).Expect(404)
	owner.Get("/api/invitations").Expect(200).Eq("", []any{})

	owner.Post("/api/invitations", map[string]any{"email": invitee.Email, "role": "member"}).Expect(422).
		Eq("fields.email", "This person is already a member of the workspace.")
}

func TestOnlyAnAdminsInvitationCreatesTheAccountWithoutMailOrOpenRegistration(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Editor()
	anon := s.Anon()

	anon.Post("/api/auth/register", map[string]any{"email": "new.person@example.com"}).
		Problem(403, "registration_closed")

	invitation := owner.Post("/api/invitations", map[string]any{"email": "New.Person@example.com", "role": "member"}).Expect(201)
	token := tokenOf(t, s, invitation)
	anon.Get("/api/invitations/"+token).Expect(200).Eq("account_exists", false).Eq("can_register", false)

	register := "/api/invitations/" + token + "/register"
	denied := anon.Post(register, map[string]any{"password": harness.Password}).Expect(403)
	denied.Eq("detail", "Only invitations from an installation admin can create an account. Register, or ask an admin to create your account, then open this link again.")
	if c := denied.Cookie("owlee_session"); c != "" {
		t.Fatalf("a refused register set %q", c)
	}

	s.Owner().Put("/api/admin/users/"+owner.UserID+"/admin", map[string]any{"admin": true}).Expect(200)
	anon.Get("/api/invitations/"+token).Expect(200).Eq("can_register", true)

	anon.Post("/api/invitations/not-a-token/register", map[string]any{"password": harness.Password}).Expect(404)
	short := anon.Post(register, map[string]any{"password": "short"}).Expect(422)
	if _, ok := short.At("fields.password").(string); !ok {
		t.Fatalf("no password field error\n%s", short.Text())
	}

	user := anon.Post(register, map[string]any{
		"password":     harness.Password,
		"display_name": "New Person",
		"email":        "attacker@example.com",
	}).Expect(201)
	user.Eq("email", "New.Person@example.com").Eq("display_name", "New Person").
		Eq("installation_admin", false).
		Eq("workspaces.0.id", owner.Workspace).Eq("workspaces.0.role", "member")
	cookie := user.Cookie("owlee_session")
	if cookie == "" {
		t.Fatal("register did not sign in")
	}
	members := s.Anon().Send(harness.Req{Method: "GET", Path: "/api/members", Header: map[string]string{
		"Cookie": cookie, "x-owlee-workspace": owner.Workspace,
	}}).Expect(200)
	if n := members.Len(""); n != 2 {
		t.Fatalf("%d members\n%s", n, members.Text())
	}

	anon.Post(register, map[string]any{"password": harness.Password}).Expect(404)
	anon.Post("/api/auth/login", map[string]any{"email": "new.person@example.com", "password": harness.Password}).Expect(200)
}

func TestANewInvitationReplacesTheOldLinkAndIsMailed(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Editor()
	outsider := s.Editor()
	sink := newMailSink(t)
	s.Owner().Put("/api/admin/settings/smtp", map[string]any{
		"host": sink.Host, "port": sink.Port, "from": "status@example.com",
	}).Expect(200)
	body := map[string]any{"email": "Grace@Example.com", "role": "member"}

	first := owner.Post("/api/invitations", body).Expect(201)
	second := owner.Post("/api/invitations", body).Expect(201)
	sink.waitFor(t, 2)

	firstLink := "/api/invitations/" + tokenOf(t, s, first)
	s.Anon().Get(firstLink).Expect(404)
	secondLink := "/api/invitations/" + tokenOf(t, s, second)
	s.Anon().Get(secondLink).Expect(200).Eq("email", "Grace@Example.com")

	byID := "/api/invitations/" + second.Str("id")
	outsider.Delete(byID).Expect(404)
	owner.Delete(byID).Expect(204)
	s.Anon().Get(secondLink).Expect(404)
}

func TestTheOwnerStaysAndAMemberCanLeave(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Editor()
	member := s.Member(owner)
	other := s.Member(owner)

	ownerURI := membershipURI(t, owner, owner.UserID)
	memberURI := membershipURI(t, owner, member.UserID)
	otherURI := membershipURI(t, owner, other.UserID)

	owner.Delete(ownerURI).Expect(409)
	owner.Put(ownerURI, map[string]any{"role": "member"}).Expect(409)

	member.Delete(otherURI).Expect(403)
	member.Put(memberURI, map[string]any{"role": "admin"}).Expect(403)

	owner.Put(otherURI, map[string]any{"role": "admin"}).Expect(200).Eq("role", "admin")
	other.Delete(ownerURI).Expect(409)

	member.Delete(memberURI).Expect(204)
	member.Get("/api/projects").Expect(404)
	if n := owner.Get("/api/members").Expect(200).Len(""); n != 2 {
		t.Fatalf("%d members after one left", n)
	}
}

func TestRemovingAnAdminRevokesTheirPendingInvitations(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Editor()
	admin := s.Member(owner)
	uri := membershipURI(t, owner, admin.UserID)
	owner.Put(uri, map[string]any{"role": "admin"}).Expect(200)
	invitation := admin.Post("/api/invitations", map[string]any{"email": "backdoor@example.com", "role": "admin"}).Expect(201)

	owner.Delete(uri).Expect(204)
	owner.Get("/api/invitations").Expect(200).Eq("", []any{})
	s.Anon().Get("/api/invitations/" + tokenOf(t, s, invitation)).Expect(404)
}

// The Rust test runs only on Postgres; here it runs on the harness backend,
// which is Postgres when OWLEE_TEST_POSTGRES_URL is set.
func TestPostgresScopesAWorkspaceWhenConfigured(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Editor()
	member := s.Member(owner)
	invitee := s.Editor().As("", "")

	owner.Delete("/api/projects/" + owner.Project).Expect(409)
	project := map[string]any{"name": "API", "color": "#0ea5e9"}
	member.Post("/api/projects", project).Expect(403)
	api := owner.Post("/api/projects", project).Expect(201)
	owner.Put("/api/projects/"+api.Str("id"), map[string]any{"name": "Backend", "color": "#111111"}).Expect(200)
	eqStrings(t, "projects", names(t, member.Get("/api/projects").Expect(200)), "Default", "Backend")

	invitee.As(owner.Workspace, "").Get("/api/projects").Expect(404)

	body := map[string]any{"email": invitee.Email, "role": "member"}
	owner.Post("/api/invitations", body).Expect(201)
	second := owner.Post("/api/invitations", body).Expect(201)
	if n := owner.Get("/api/invitations").Expect(200).Len(""); n != 1 {
		t.Fatalf("%d pending invitations, want 1", n)
	}
	invitee.Post("/api/invitations/"+tokenOf(t, s, second)+"/accept", nil).Expect(200)
	if n := owner.Get("/api/members").Expect(200).Len(""); n != 3 {
		t.Fatalf("%d members, want 3", n)
	}
	if n := invitee.Get("/api/auth/me").Expect(200).Len("workspaces"); n != 2 {
		t.Fatalf("invitee has %d workspaces, want 2", n)
	}

	owner.Delete("/api/workspace").Expect(204)
	me := invitee.Get("/api/auth/me").Expect(200)
	if n := me.Len("workspaces"); n != 1 {
		t.Fatalf("invitee has %d workspaces after delete, want 1\n%s", n, me.Text())
	}
	if strings.Contains(me.Text(), owner.Workspace) {
		t.Fatalf("deleted workspace still listed\n%s", me.Text())
	}
}
