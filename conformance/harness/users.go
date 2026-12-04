package harness

import (
	"strconv"
	"strings"
)

// Password is the password of every account the harness creates.
const Password = "correct-horse-battery"

// OwnerEmail is the root account that Owner creates through setup.
const OwnerEmail = "ada@coollabs.io"

// Owner completes setup with the printed token and signs in as the root user,
// acting in the first workspace ("My workspace") and its first project.
// Later calls on the same server return the same session.
func (s *Server) Owner() *Client {
	s.t.Helper()
	if s.owner != nil {
		return s.owner
	}
	token := s.SetupToken()
	if token == "" {
		s.t.Fatalf("no setup URL was printed\n%s", s.Logs())
	}
	r := s.Anon().Post("/api/setup/complete", map[string]any{
		"token":        token,
		"email":        OwnerEmail,
		"password":     Password,
		"display_name": "Ada",
	}).Expect(201)
	c := &Client{
		S:         s,
		t:         s.t,
		Cookie:    r.Cookie("owlee_session"),
		Workspace: r.Str("workspaces.0.id"),
		UserID:    r.Str("id"),
		Email:     OwnerEmail,
		Password:  Password,
	}
	c.Project = c.Get("/api/projects").Expect(200).Str("0.id")
	s.owner = c
	return c
}

// Invited creates an account through an invitation from the root user into
// the root user's workspace, and returns its session acting there.
func (s *Server) Invited(label, role string) *Client {
	s.t.Helper()
	owner := s.Owner()
	email := label + "-" + RandomHex(4) + "@example.com"
	invite := owner.Post("/api/invitations", map[string]any{"email": email, "role": role}).Expect(201)
	token := invite.Str("url")[strings.LastIndex(invite.Str("url"), "/")+1:]
	r := s.Anon().Post("/api/invitations/"+token+"/register", map[string]any{
		"password":     Password,
		"display_name": strings.ToUpper(label[:1]) + label[1:],
	}).Expect(201)
	return &Client{
		S:         s,
		t:         s.t,
		Cookie:    r.Cookie("owlee_session"),
		Workspace: owner.Workspace,
		Project:   owner.Project,
		UserID:    r.Str("id"),
		Email:     email,
		Password:  Password,
	}
}

// Editor is a fresh non-root user who owns a new workspace ("Test workspace")
// with a "Default" project, and belongs to no other workspace.
func (s *Server) Editor() *Client {
	s.t.Helper()
	c := s.Invited("editor", "member")
	ws := c.Post("/api/workspaces", map[string]any{"name": "Test workspace"}).Expect(201)
	s.Owner().removeMember(c.UserID)
	c.Workspace = ws.Str("id")
	c.Project = c.Get("/api/projects").Expect(200).Str("0.id")
	return c
}

// Member is a fresh read-only member of admin's workspace. admin must be an
// owner or admin there.
func (s *Server) Member(admin *Client) *Client {
	s.t.Helper()
	return s.Join(admin, "member", "member")
}

// Join makes a fresh user with role in admin's workspace and no other.
func (s *Server) Join(admin *Client, label, role string) *Client {
	s.t.Helper()
	owner := s.Owner()
	if admin.Workspace == owner.Workspace {
		c := s.Invited(label, role)
		return c.As(admin.Workspace, admin.Project)
	}
	c := s.Invited(label, "member")
	invite := admin.Post("/api/invitations", map[string]any{"email": c.Email, "role": role}).Expect(201)
	token := invite.Str("url")[strings.LastIndex(invite.Str("url"), "/")+1:]
	c.Post("/api/invitations/"+token+"/accept", nil).Expect(200)
	owner.removeMember(c.UserID)
	return c.As(admin.Workspace, admin.Project)
}

func (c *Client) removeMember(userID string) {
	c.t.Helper()
	members := c.Get("/api/members").Expect(200)
	for i := 0; i < members.Len(""); i++ {
		if At(members.JSON, itoa(i)+".user_id") == userID {
			c.Delete("/api/members/" + members.Str(itoa(i)+".id")).Expect(204)
			return
		}
	}
	c.t.Fatalf("user %s is not a member\n%s", userID, members.Text())
}

// SignIn posts credentials and returns a session in the user's first workspace.
func (s *Server) SignIn(email, password string) *Client {
	s.t.Helper()
	r := s.Anon().Post("/api/auth/login", map[string]any{"email": email, "password": password}).Expect(200)
	c := &Client{S: s, t: s.t, Cookie: r.Cookie("owlee_session"), UserID: r.Str("id"), Email: email, Password: password}
	if ws, ok := r.At("workspaces.0.id").(string); ok {
		c.Workspace = ws
		c.Project = c.Get("/api/projects").Expect(200).Str("0.id")
	}
	return c
}

func itoa(i int) string { return strconv.Itoa(i) }
