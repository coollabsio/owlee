package accounts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// A user reaches a workspace only through a membership row. Every query here
// filters by workspace, and an outsider gets 404, never 403.

type workspaceAccess struct {
	ID        platform.ID              `json:"id"`
	Name      string                   `json:"name"`
	Role      app.Role                 `json:"role"`
	CreatedAt platform.TimestampMillis `json:"created_at"`
}

type memberRow struct {
	ID          platform.ID              `json:"id"`
	UserID      platform.ID              `json:"user_id"`
	Email       string                   `json:"email"`
	DisplayName string                   `json:"display_name"`
	Role        app.Role                 `json:"role"`
	CreatedAt   platform.TimestampMillis `json:"created_at"`
}

type project struct {
	ID        platform.ID              `json:"id"`
	Name      string                   `json:"name"`
	Color     string                   `json:"color"`
	CreatedAt platform.TimestampMillis `json:"created_at"`
}

// role is a request body role: "owner", "admin", or "member", else 422.
type role struct{ app.Role }

func (role) BodyVariants() []string { return []string{"owner", "admin", "member"} }

func (r *role) UnmarshalJSON(data []byte) error {
	var text string
	if err := json.Unmarshal(data, &text); err != nil {
		return err
	}
	parsed, err := app.ParseRole(text)
	if err != nil {
		return errors.New("unknown variant `" + text + "`, expected one of `owner`, `admin`, `member`")
	}
	r.Role = parsed
	return nil
}

func registerWorkspaces(r *app.Routes, a *app.App) {
	// Cookie only: the workspace list and create span workspaces, and a token
	// belongs to one.
	r.Cookie("GET /workspaces", listWorkspaces(a))
	r.Cookie("POST /workspaces", createWorkspaceRoute(a))
	r.Product(app.ProductWorkspace, "GET /workspace", getWorkspace(a))
	r.Product(app.ProductWorkspace, "PUT /workspace", renameWorkspace(a))
	r.Product(app.ProductWorkspace, "DELETE /workspace", deleteWorkspace(a))
	r.Product(app.ProductAudit, "GET /audit", listAudit(a))
	r.Product(app.ProductMembers, "GET /members", listMembers(a))
	r.Product(app.ProductMembers, "PUT /members/{id}", updateMember(a))
	r.Product(app.ProductMembers, "DELETE /members/{id}", removeMember(a))
	r.Product(app.ProductProjects, "GET /projects", listProjects(a))
	r.Product(app.ProductProjects, "POST /projects", createProject(a))
	r.Product(app.ProductProjects, "PUT /projects/{id}", updateProject(a))
	r.Product(app.ProductProjects, "DELETE /projects/{id}", deleteProject(a))
}

func accessForUser(ctx context.Context, db platform.Querier, userID platform.ID) ([]workspaceAccess, error) {
	rows, err := db.QueryContext(ctx,
		"SELECT w.id, w.name, w.created_at, m.role FROM memberships m "+
			"JOIN workspaces w ON w.id = m.workspace_id "+
			"WHERE m.user_id = $1 ORDER BY w.created_at, w.id", userID.String())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []workspaceAccess{}
	for rows.Next() {
		var access workspaceAccess
		var roleText string
		if err := rows.Scan(&access.ID, &access.Name, &access.CreatedAt, &roleText); err != nil {
			return nil, err
		}
		if access.Role, err = app.ParseRole(roleText); err != nil {
			return nil, err
		}
		out = append(out, access)
	}
	return out, rows.Err()
}

func createWorkspace(ctx context.Context, tx platform.Querier, ownerID platform.ID, name, projectName string, now platform.TimestampMillis) (CreatedWorkspace, error) {
	workspaceID := platform.NewID()
	if _, err := tx.ExecContext(ctx, "INSERT INTO workspaces (id, name, created_at, updated_at) VALUES ($1, $2, $3, $3)",
		workspaceID.String(), name, now.Millis()); err != nil {
		return CreatedWorkspace{}, err
	}
	if err := insertMembership(ctx, tx, workspaceID, ownerID, app.RoleOwner, now); err != nil {
		return CreatedWorkspace{}, err
	}
	projectID := platform.NewID()
	if err := insertProject(ctx, tx, projectID, workspaceID, projectName, DefaultProjectColor, now); err != nil {
		return CreatedWorkspace{}, err
	}
	return CreatedWorkspace{WorkspaceID: workspaceID, ProjectID: projectID}, nil
}

func insertMembership(ctx context.Context, tx platform.Querier, workspaceID, userID platform.ID, role app.Role, now platform.TimestampMillis) error {
	_, err := tx.ExecContext(ctx,
		"INSERT INTO memberships (id, workspace_id, user_id, role, created_at) "+
			"VALUES ($1, $2, $3, $4, $5) ON CONFLICT (workspace_id, user_id) DO NOTHING",
		platform.NewID().String(), workspaceID.String(), userID.String(), string(role), now.Millis())
	return err
}

func insertProject(ctx context.Context, tx platform.Querier, id, workspaceID platform.ID, name, color string, now platform.TimestampMillis) error {
	_, err := tx.ExecContext(ctx,
		"INSERT INTO projects (id, workspace_id, name, color, created_at, updated_at) "+
			"VALUES ($1, $2, $3, $4, $5, $5)",
		id.String(), workspaceID.String(), name, color, now.Millis())
	return err
}

type nameBody struct {
	Name string `json:"name"`
}

func listWorkspaces(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.RequireUser(r)
		if err != nil {
			return err
		}
		access, err := accessForUser(r.Context(), a.DB, user.ID)
		if err != nil {
			return err
		}
		app.WriteJSON(w, http.StatusOK, access)
		return nil
	}
}

func createWorkspaceRoute(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		var body nameBody
		if err := app.DecodeJSON(r, &body); err != nil {
			return err
		}
		user, err := a.RequireUser(r)
		if err != nil {
			return err
		}
		name, err := nameField(body.Name)
		if err != nil {
			return err
		}
		now := platform.Now()
		tx, err := a.DB.BeginImmediate(r.Context())
		if err != nil {
			return err
		}
		defer tx.Rollback()
		created, err := createWorkspace(r.Context(), tx, user.ID, name, "Default", now)
		if err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		app.Audit(r.Context(), a.DB, &app.Member{User: *user, WorkspaceID: created.WorkspaceID, Role: app.RoleOwner},
			"workspace.created", "workspace", &created.WorkspaceID, now)
		app.WriteJSON(w, http.StatusCreated, workspaceAccess{ID: created.WorkspaceID, Name: name, Role: app.RoleOwner, CreatedAt: now})
		return nil
	}
}

const auditPageSize = 50

// listAudit is for editors only, and only for a token without a resource
// limit: the log spans every project.
func listAudit(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		member, err := a.RequireMember(r)
		if err != nil {
			return err
		}
		// A bad limit is rejected before the checks below, and the cursor is
		// read after them.
		params, err := app.QueryPage(app.QueryOf(r))
		if err != nil {
			return err
		}
		if err := member.RequireUnlimited(); err != nil {
			return err
		}
		if err := member.RequireEditorToRead(); err != nil {
			return err
		}
		paging, err := params.Parse(auditPageSize)
		if err != nil {
			return err
		}
		beforeAt, beforeID, after, err := paging.IntAfter()
		if err != nil {
			return err
		}
		if !after {
			beforeAt, beforeID = math.MaxInt64, ""
		}
		events, err := auditPage(r.Context(), a.DB, member.WorkspaceID, beforeAt, beforeID, paging.Fetch())
		if err != nil {
			return err
		}
		app.WriteJSON(w, http.StatusOK, app.Finish(paging, events, func(event auditEvent) app.Cursor {
			return app.IntCursor(event.OccurredAt.Millis(), event.ID.String())
		}))
		return nil
	}
}

func getWorkspace(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		member, err := a.RequireMember(r)
		if err != nil {
			return err
		}
		access := workspaceAccess{ID: member.WorkspaceID, Role: member.Role}
		if err := a.DB.QueryRowContext(r.Context(), "SELECT name, created_at FROM workspaces WHERE id = $1",
			member.WorkspaceID.String()).Scan(&access.Name, &access.CreatedAt); err != nil {
			return err
		}
		app.WriteJSON(w, http.StatusOK, access)
		return nil
	}
}

func renameWorkspace(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		member, err := a.RequireMember(r)
		if err != nil {
			return err
		}
		var body nameBody
		if err := app.DecodeJSON(r, &body); err != nil {
			return err
		}
		if err := member.RequireUnlimited(); err != nil {
			return err
		}
		if err := member.RequireEditor(); err != nil {
			return err
		}
		name, err := nameField(body.Name)
		if err != nil {
			return err
		}
		now := platform.Now()
		var createdAt platform.TimestampMillis
		if err := a.DB.QueryRowContext(r.Context(),
			"UPDATE workspaces SET name = $1, updated_at = $2 WHERE id = $3 RETURNING created_at",
			name, now.Millis(), member.WorkspaceID.String()).Scan(&createdAt); err != nil {
			return err
		}
		app.Audit(r.Context(), a.DB, member, "workspace.renamed", "workspace", &member.WorkspaceID, now)
		app.WriteJSON(w, http.StatusOK, workspaceAccess{ID: member.WorkspaceID, Name: name, Role: member.Role, CreatedAt: createdAt})
		return nil
	}
}

func deleteWorkspace(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		member, err := a.RequireMember(r)
		if err != nil {
			return err
		}
		if member.Role != app.RoleOwner {
			return app.Forbidden("Only the workspace owner can delete it.")
		}
		if err := member.RequireUnlimited(); err != nil {
			return err
		}
		if _, err := a.DB.ExecContext(r.Context(), "DELETE FROM workspaces WHERE id = $1", member.WorkspaceID.String()); err != nil {
			return err
		}
		id := member.WorkspaceID.String()
		_ = app.InsertAudit(r.Context(), a.DB, &member.User.ID, "workspace.deleted", "workspace", &id, platform.Now())
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
}

const memberColumns = "SELECT m.id, m.user_id, m.role, m.created_at, u.email, u.display_name FROM memberships m "

func scanMembers(rows *sql.Rows) ([]memberRow, error) {
	defer rows.Close()
	out := []memberRow{}
	for rows.Next() {
		row, err := scanMember(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func scanMember(row interface{ Scan(...any) error }) (memberRow, error) {
	var member memberRow
	var roleText string
	if err := row.Scan(&member.ID, &member.UserID, &roleText, &member.CreatedAt, &member.Email, &member.DisplayName); err != nil {
		return memberRow{}, err
	}
	parsed, err := app.ParseRole(roleText)
	member.Role = parsed
	return member, err
}

func listMembers(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		member, err := a.RequireMember(r)
		if err != nil {
			return err
		}
		if err := member.RequireUnlimited(); err != nil {
			return err
		}
		rows, err := a.DB.QueryContext(r.Context(), memberColumns+
			"JOIN users u ON u.id = m.user_id "+
			"WHERE m.workspace_id = $1 ORDER BY m.created_at, m.id", member.WorkspaceID.String())
		if err != nil {
			return err
		}
		members, err := scanMembers(rows)
		if err != nil {
			return err
		}
		app.WriteJSON(w, http.StatusOK, members)
		return nil
	}
}

func membership(ctx context.Context, tx platform.Querier, workspaceID, id platform.ID) (memberRow, error) {
	row, err := scanMember(tx.QueryRowContext(ctx, memberColumns+
		"JOIN users u ON u.id = m.user_id WHERE m.id = $1 AND m.workspace_id = $2",
		id.String(), workspaceID.String()))
	if errors.Is(err, sql.ErrNoRows) {
		return memberRow{}, app.NotFound()
	}
	return row, err
}

func updateMember(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		member, err := a.RequireMember(r)
		if err != nil {
			return err
		}
		id, err := app.PathID(r, "id")
		if err != nil {
			return err
		}
		var body struct {
			_    struct{} `body:"RoleBody"`
			Role role     `json:"role"`
		}
		if err := app.DecodeJSON(r, &body); err != nil {
			return err
		}
		if err := member.RequireEditor(); err != nil {
			return err
		}
		if err := member.RequireUnlimited(); err != nil {
			return err
		}
		if body.Role.Role == app.RoleOwner {
			return app.Field("role", "Choose admin or member.")
		}
		tx, err := a.DB.BeginImmediate(r.Context())
		if err != nil {
			return err
		}
		defer tx.Rollback()
		target, err := membership(r.Context(), tx, member.WorkspaceID, id)
		if err != nil {
			return err
		}
		if target.Role == app.RoleOwner {
			return app.Conflict("The owner's role cannot change.")
		}
		if _, err := tx.ExecContext(r.Context(), "UPDATE memberships SET role = $1 WHERE id = $2 AND workspace_id = $3",
			string(body.Role.Role), id.String(), member.WorkspaceID.String()); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		target.Role = body.Role.Role
		app.Audit(r.Context(), a.DB, member, "member.role_changed", "membership", &id, platform.Now())
		app.WriteJSON(w, http.StatusOK, target)
		return nil
	}
}

// removeMember: an editor removes anyone but the owner. A member removes only themselves.
func removeMember(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		member, err := a.RequireMember(r)
		if err != nil {
			return err
		}
		id, err := app.PathID(r, "id")
		if err != nil {
			return err
		}
		if err := member.RequireUnlimited(); err != nil {
			return err
		}
		tx, err := a.DB.BeginImmediate(r.Context())
		if err != nil {
			return err
		}
		defer tx.Rollback()
		target, err := membership(r.Context(), tx, member.WorkspaceID, id)
		if err != nil {
			return err
		}
		if target.UserID != member.User.ID {
			if err := member.RequireEditor(); err != nil {
				return err
			}
		}
		if target.Role == app.RoleOwner {
			return app.Conflict("The owner cannot be removed.")
		}
		if _, err := tx.ExecContext(r.Context(), "DELETE FROM memberships WHERE id = $1 AND workspace_id = $2",
			id.String(), member.WorkspaceID.String()); err != nil {
			return err
		}
		// Their pending links would let them back in after removal.
		if _, err := tx.ExecContext(r.Context(),
			"UPDATE workspace_invitations SET revoked_at = $1 "+
				"WHERE workspace_id = $2 AND invited_by = $3 AND accepted_at IS NULL AND revoked_at IS NULL",
			platform.Now().Millis(), member.WorkspaceID.String(), target.UserID.String()); err != nil {
			return err
		}
		// So do their tokens: they only stop while the membership is gone.
		if _, err := tx.ExecContext(r.Context(),
			"UPDATE api_tokens SET revoked_at = $1 WHERE workspace_id = $2 AND user_id = $3 AND revoked_at IS NULL",
			platform.Now().Millis(), member.WorkspaceID.String(), target.UserID.String()); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		app.Audit(r.Context(), a.DB, member, "member.removed", "membership", &id, platform.Now())
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
}

func listProjects(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		member, err := a.RequireMember(r)
		if err != nil {
			return err
		}
		projects, err := projectsIn(r.Context(), a.DB, member.WorkspaceID)
		if err != nil {
			return err
		}
		visible := member.VisibleProjects()
		projects = slices.DeleteFunc(projects, func(p project) bool { return !visible.Contains(p.ID) })
		app.WriteJSON(w, http.StatusOK, projects)
		return nil
	}
}

func projectsIn(ctx context.Context, db platform.Querier, workspaceID platform.ID) ([]project, error) {
	rows, err := db.QueryContext(ctx,
		"SELECT id, name, color, created_at FROM projects WHERE workspace_id = $1 ORDER BY created_at, id", workspaceID.String())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []project{}
	for rows.Next() {
		var p project
		if err := rows.Scan(&p.ID, &p.Name, &p.Color, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

type projectBody struct {
	Name  string  `json:"name"`
	Color *string `json:"color"`
}

func createProject(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		member, err := a.RequireMember(r)
		if err != nil {
			return err
		}
		var body projectBody
		if err := app.DecodeJSON(r, &body); err != nil {
			return err
		}
		if err := member.RequireUnlimited(); err != nil {
			return err
		}
		if err := member.RequireEditor(); err != nil {
			return err
		}
		name, err := nameField(body.Name)
		if err != nil {
			return err
		}
		color, err := colorField(body.Color)
		if err != nil {
			return err
		}
		now := platform.Now()
		id := platform.NewID()
		tx, err := a.DB.BeginImmediate(r.Context())
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err := app.LockWorkspace(r.Context(), tx, member.WorkspaceID); err != nil {
			return err
		}
		if err := ensureNameFree(r.Context(), tx, member.WorkspaceID, name, nil); err != nil {
			return err
		}
		if err := insertProject(r.Context(), tx, id, member.WorkspaceID, name, color, now); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		app.Audit(r.Context(), a.DB, member, "project.created", "project", &id, now)
		app.WriteJSON(w, http.StatusCreated, project{ID: id, Name: name, Color: color, CreatedAt: now})
		return nil
	}
}

func updateProject(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		member, err := a.RequireMember(r)
		if err != nil {
			return err
		}
		id, err := app.PathID(r, "id")
		if err != nil {
			return err
		}
		var body projectBody
		if err := app.DecodeJSON(r, &body); err != nil {
			return err
		}
		if err := member.RequireVisible(id); err != nil {
			return err
		}
		if err := member.RequireEditor(); err != nil {
			return err
		}
		name, err := nameField(body.Name)
		if err != nil {
			return err
		}
		color, err := colorField(body.Color)
		if err != nil {
			return err
		}
		now := platform.Now()
		tx, err := a.DB.BeginImmediate(r.Context())
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err := app.LockWorkspace(r.Context(), tx, member.WorkspaceID); err != nil {
			return err
		}
		if err := ensureNameFree(r.Context(), tx, member.WorkspaceID, name, &id); err != nil {
			return err
		}
		var createdAt platform.TimestampMillis
		err = tx.QueryRowContext(r.Context(),
			"UPDATE projects SET name = $1, color = $2, updated_at = $3 "+
				"WHERE id = $4 AND workspace_id = $5 RETURNING created_at",
			name, color, now.Millis(), id.String(), member.WorkspaceID.String()).Scan(&createdAt)
		if errors.Is(err, sql.ErrNoRows) {
			return app.NotFound()
		}
		if err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		app.Audit(r.Context(), a.DB, member, "project.updated", "project", &id, now)
		app.WriteJSON(w, http.StatusOK, project{ID: id, Name: name, Color: color, CreatedAt: createdAt})
		return nil
	}
}

func deleteProject(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		member, err := a.RequireMember(r)
		if err != nil {
			return err
		}
		id, err := app.PathID(r, "id")
		if err != nil {
			return err
		}
		if err := member.RequireVisible(id); err != nil {
			return err
		}
		if err := member.RequireEditor(); err != nil {
			return err
		}
		tx, err := a.DB.BeginImmediate(r.Context())
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err := app.LockWorkspace(r.Context(), tx, member.WorkspaceID); err != nil {
			return err
		}
		projects, err := projectsIn(r.Context(), tx, member.WorkspaceID)
		if err != nil {
			return err
		}
		found := false
		for _, p := range projects {
			found = found || p.ID == id
		}
		if !found {
			return app.NotFound()
		}
		if len(projects) == 1 {
			return app.Conflict("A workspace keeps at least one project.")
		}
		if _, err := tx.ExecContext(r.Context(), "DELETE FROM projects WHERE id = $1 AND workspace_id = $2",
			id.String(), member.WorkspaceID.String()); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		app.Audit(r.Context(), a.DB, member, "project.deleted", "project", &id, platform.Now())
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
}

func ensureNameFree(ctx context.Context, tx platform.Querier, workspaceID platform.ID, name string, except *platform.ID) error {
	var id platform.ID
	err := tx.QueryRowContext(ctx, "SELECT id FROM projects WHERE workspace_id = $1 AND name = $2", workspaceID.String(), name).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if except != nil && *except == id {
		return nil
	}
	return app.Field("name", "A project with this name already exists.")
}

func nameField(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" || utf8.RuneCountInString(name) > 80 {
		return "", app.Field("name", "Use 1 to 80 characters.")
	}
	return name, nil
}

func colorField(raw *string) (string, error) {
	if raw == nil {
		return DefaultProjectColor, nil
	}
	color := asciiLower(strings.TrimSpace(*raw))
	valid := len(color) == 7 && color[0] == '#'
	for i := 1; valid && i < len(color); i++ {
		c := color[i]
		valid = c >= '0' && c <= '9' || c >= 'a' && c <= 'f'
	}
	if !valid {
		return "", app.Field("color", "Use a color like #4f46e5.")
	}
	return color, nil
}
