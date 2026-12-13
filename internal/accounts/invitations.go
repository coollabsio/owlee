package accounts

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// The invitation link carries a random token and only its hash is stored.
// Accepting needs a signed-in account whose email matches the invite, or,
// when the address has no account yet and an installation admin sent the
// invite, creates one from the link.

const invitationLifetimeMillis = 7 * dayMillis

const pending = "accepted_at IS NULL AND revoked_at IS NULL"

type invitation struct {
	ID        platform.ID              `json:"id"`
	Email     string                   `json:"email"`
	Role      app.Role                 `json:"role"`
	ExpiresAt platform.TimestampMillis `json:"expires_at"`
	CreatedAt platform.TimestampMillis `json:"created_at"`
	// Only in the answer to the create call. The token cannot be read back later.
	URL *string `json:"url,omitempty"`
}

func registerInvitations(r *app.Routes, a *app.App) {
	// Members routes for tokens. `id` is an invitation id.
	r.Product(app.ProductMembers, "GET /invitations", listInvitations(a))
	r.Product(app.ProductMembers, "POST /invitations", createInvitation(a))
	// Cookie only: the invited person previews and accepts with the link
	// token, which is the `id` here.
	r.Cookie("GET /invitations/{id}", previewInvitation(a))
	r.Product(app.ProductMembers, "DELETE /invitations/{id}", revokeInvitation(a))
	r.Cookie("POST /invitations/{id}/accept", acceptInvitation(a))
	r.Cookie("POST /invitations/{id}/register", registerInvited(a))
}

func listInvitations(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		member, err := a.RequireMember(r)
		if err != nil {
			return err
		}
		if err := member.RequireUnlimited(); err != nil {
			return err
		}
		if err := member.RequireEditorToRead(); err != nil {
			return err
		}
		rows, err := a.DB.QueryContext(r.Context(),
			"SELECT id, email, role, expires_at, created_at FROM workspace_invitations "+
				"WHERE workspace_id = $1 AND "+pending+" AND expires_at > $2 ORDER BY created_at, id",
			member.WorkspaceID.String(), platform.Now().Millis())
		if err != nil {
			return err
		}
		defer rows.Close()
		invitations := []invitation{}
		for rows.Next() {
			var row invitation
			var roleText string
			if err := rows.Scan(&row.ID, &row.Email, &roleText, &row.ExpiresAt, &row.CreatedAt); err != nil {
				return err
			}
			if row.Role, err = app.ParseRole(roleText); err != nil {
				return err
			}
			invitations = append(invitations, row)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		app.WriteJSON(w, http.StatusOK, invitations)
		return nil
	}
}

// createInvitation: inviting an address again revokes its earlier link.
func createInvitation(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		member, err := a.RequireMember(r)
		if err != nil {
			return err
		}
		var body struct {
			_     struct{} `body:"CreateBody"`
			Email string   `json:"email"`
			Role  role     `json:"role"`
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
		normalized, err := requestEmail(body.Email)
		if err != nil {
			return err
		}
		ctx := r.Context()
		email := strings.TrimSpace(body.Email)
		now := platform.Now()
		expiresAt := platform.FromMillis(now.Millis() + invitationLifetimeMillis)
		id := platform.NewID()
		token := platform.GenerateToken()
		workspace := member.WorkspaceID.String()

		tx, err := a.DB.BeginImmediate(ctx)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err := app.LockWorkspace(ctx, tx, member.WorkspaceID); err != nil {
			return err
		}
		var already string
		err = tx.QueryRowContext(ctx,
			"SELECT m.id FROM memberships m JOIN users u ON u.id = m.user_id "+
				"WHERE m.workspace_id = $1 AND u.normalized_email = $2", workspace, normalized).Scan(&already)
		if err == nil {
			return app.Field("email", "This person is already a member of the workspace.")
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			"UPDATE workspace_invitations SET revoked_at = $1 "+
				"WHERE workspace_id = $2 AND normalized_email = $3 AND "+pending,
			now.Millis(), workspace, normalized); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO workspace_invitations "+
				"(id, workspace_id, email, normalized_email, role, token_hash, invited_by, expires_at, created_at) "+
				"VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)",
			id.String(), workspace, email, normalized, string(body.Role.Role), platform.HashToken(token),
			member.User.ID.String(), expiresAt.Millis(), now.Millis()); err != nil {
			return err
		}
		var name string
		if err := tx.QueryRowContext(ctx, "SELECT name FROM workspaces WHERE id = $1", workspace).Scan(&name); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}

		url := strings.TrimRight(a.Config.PublicOrigin, "/") + "/invite/" + token
		if _, ok := effectiveSMTP(ctx, a); ok && mailAllowed(a, normalized) {
			text := member.User.DisplayName + " invited you to the " + name + " workspace on Owlee.\n\n" +
				"Open this link to join:\n\n" + url + "\n\n" +
				"The link works once, for 7 days, for an account with this email address. " +
				"If you did not expect it, ignore this email."
			sendAccountMail(ctx, a, normalized, "You are invited to an Owlee workspace", text)
		}
		app.Audit(ctx, a.DB, member, "invitation.created", "invitation", &id, now)
		app.WriteJSON(w, http.StatusCreated, invitation{
			ID: id, Email: email, Role: body.Role.Role, ExpiresAt: expiresAt, CreatedAt: now, URL: &url,
		})
		return nil
	}
}

func revokeInvitation(a *app.App) app.Handler {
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
		if err := member.RequireEditor(); err != nil {
			return err
		}
		now := platform.Now()
		result, err := a.DB.ExecContext(r.Context(),
			"UPDATE workspace_invitations SET revoked_at = $1 "+
				"WHERE id = $2 AND workspace_id = $3 AND "+pending,
			now.Millis(), id.String(), member.WorkspaceID.String())
		if err != nil {
			return err
		}
		if affected, err := result.RowsAffected(); err != nil || affected == 0 {
			if err != nil {
				return err
			}
			return app.NotFound()
		}
		app.Audit(r.Context(), a.DB, member, "invitation.revoked", "invitation", &id, now)
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
}

// previewInvitation is shown before sign-in, so the page can say which account the link is for.
func previewInvitation(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		ctx := r.Context()
		var email, normalized, roleText, workspaceName string
		var invitedBy platform.ID
		err := a.DB.QueryRowContext(ctx,
			"SELECT i.email, i.normalized_email, i.role, i.invited_by, w.name FROM workspace_invitations i "+
				"JOIN workspaces w ON w.id = i.workspace_id "+
				"WHERE i.token_hash = $1 AND "+pending+" AND i.expires_at > $2",
			platform.HashToken(r.PathValue("id")), platform.Now().Millis()).
			Scan(&email, &normalized, &roleText, &invitedBy, &workspaceName)
		if errors.Is(err, sql.ErrNoRows) {
			return app.NotFound()
		}
		if err != nil {
			return err
		}
		existing, err := app.UserByEmail(ctx, a.DB, normalized)
		if err != nil {
			return err
		}
		accountExists := existing != nil
		canRegister := false
		if !accountExists {
			if canRegister, err = inviterCreatesAccounts(ctx, a, invitedBy); err != nil {
				return err
			}
		}
		parsed, err := app.ParseRole(roleText)
		if err != nil {
			return err
		}
		app.WriteJSON(w, http.StatusOK, struct {
			AccountExists bool     `json:"account_exists"`
			CanRegister   bool     `json:"can_register"`
			Email         string   `json:"email"`
			Role          app.Role `json:"role"`
			WorkspaceName string   `json:"workspace_name"`
		}{accountExists, canRegister, email, parsed, workspaceName})
		return nil
	}
}

// inviterCreatesAccounts: anyone may invite, but only an installation admin
// may create accounts. A link from anyone else would let them claim an
// address they do not control.
func inviterCreatesAccounts(ctx context.Context, a *app.App, inviter platform.ID) (bool, error) {
	user, err := app.UserByID(ctx, a.DB, inviter)
	if err != nil || user == nil || user.Disabled {
		return false, err
	}
	return a.IsInstallationAdmin(ctx, user)
}

func acceptInvitation(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.RequireUser(r)
		if err != nil {
			return err
		}
		ctx := r.Context()
		now := platform.Now()
		tx, err := a.DB.BeginImmediate(ctx)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		var id, workspaceID platform.ID
		var invited, roleText string
		err = tx.QueryRowContext(ctx,
			"SELECT id, workspace_id, normalized_email, role FROM workspace_invitations "+
				"WHERE token_hash = $1 AND "+pending+" AND expires_at > $2",
			platform.HashToken(r.PathValue("id")), now.Millis()).Scan(&id, &workspaceID, &invited, &roleText)
		if errors.Is(err, sql.ErrNoRows) {
			return app.NotFound()
		}
		if err != nil {
			return err
		}
		if platform.NormalizeEmail(user.Email) != invited {
			return app.Forbidden("This invitation was sent to another email address.")
		}
		// The guard on the update makes a second accept of the same link lose.
		if claimed, err := claimInvitation(ctx, tx, id.String(), now); err != nil || !claimed {
			if err != nil {
				return err
			}
			return app.NotFound()
		}
		parsed, err := app.ParseRole(roleText)
		if err != nil {
			return err
		}
		if err := insertMembership(ctx, tx, workspaceID, user.ID, parsed, now); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		app.Audit(ctx, a.DB, &app.Member{User: *user, WorkspaceID: workspaceID, Role: parsed}, "invitation.accepted", "invitation", &id, now)
		app.WriteJSON(w, http.StatusOK, struct {
			WorkspaceID platform.ID `json:"workspace_id"`
		}{workspaceID})
		return nil
	}
}

func claimInvitation(ctx context.Context, tx platform.Querier, id string, now platform.TimestampMillis) (bool, error) {
	result, err := tx.ExecContext(ctx, "UPDATE workspace_invitations SET accepted_at = $1 WHERE id = $2 AND "+pending, now.Millis(), id)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	return affected == 1, err
}

// registerInvited creates the invited account, joins the workspace, and signs
// in. The link proves the address, so this needs neither open registration
// nor a mail server, but only when an installation admin sent it. The email
// always comes from the invitation.
func registerInvited(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		var body struct {
			_           struct{} `body:"RegisterBody"`
			Password    string   `json:"password"`
			DisplayName *string  `json:"display_name"`
		}
		if err := app.DecodeJSON(r, &body); err != nil {
			return err
		}
		ctx := r.Context()
		if err := limitAuthIP(a, r); err != nil {
			return err
		}
		if err := a.Passwords.Validate(body.Password); err != nil {
			return passwordField(err)
		}
		displayName, err := displayNameField(body.DisplayName)
		if err != nil {
			return err
		}
		tokenHash := platform.HashToken(r.PathValue("id"))
		// A wrong token must not buy a password hash, so look before hashing
		// and claim the link only after.
		var invitedEmail string
		var invitedBy platform.ID
		err = a.DB.QueryRowContext(ctx,
			"SELECT email, invited_by FROM workspace_invitations "+
				"WHERE token_hash = $1 AND "+pending+" AND expires_at > $2",
			tokenHash, platform.Now().Millis()).Scan(&invitedEmail, &invitedBy)
		if errors.Is(err, sql.ErrNoRows) {
			return app.NotFound()
		}
		if err != nil {
			return err
		}
		allowed, err := inviterCreatesAccounts(ctx, a, invitedBy)
		if err != nil {
			return err
		}
		if !allowed {
			return app.Forbidden("Only invitations from an installation admin can create an account. Register, or ask an admin to create your account, then open this link again.")
		}
		fields, err := accountFields(invitedEmail, displayName)
		if err != nil {
			return err
		}
		existing, err := app.UserByEmail(ctx, a.DB, fields.normalized)
		if err != nil {
			return err
		}
		if existing != nil {
			return accountExists()
		}
		hash, err := a.HashPassword(ctx, body.Password)
		if err != nil {
			return passwordField(err)
		}

		now := platform.Now()
		tx, err := a.DB.BeginImmediate(ctx)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		var id, workspaceID, roleText string
		err = tx.QueryRowContext(ctx,
			"SELECT id, workspace_id, role FROM workspace_invitations "+
				"WHERE token_hash = $1 AND "+pending+" AND expires_at > $2",
			tokenHash, now.Millis()).Scan(&id, &workspaceID, &roleText)
		if errors.Is(err, sql.ErrNoRows) {
			return app.NotFound()
		}
		if err != nil {
			return err
		}
		if claimed, err := claimInvitation(ctx, tx, id, now); err != nil || !claimed {
			if err != nil {
				return err
			}
			return app.NotFound()
		}
		var taken string
		err = tx.QueryRowContext(ctx, "SELECT id FROM users WHERE normalized_email = $1", fields.normalized).Scan(&taken)
		if err == nil {
			return accountExists()
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		userID := platform.NewID()
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO users (id, email, normalized_email, display_name, password_hash, created_at, updated_at) "+
				"VALUES ($1, $2, $3, $4, $5, $6, $6)",
			userID.String(), fields.email, fields.normalized, fields.displayName, hash, now.Millis()); err != nil {
			return err
		}
		workspace, err := platform.ParseID(workspaceID)
		if err != nil {
			return err
		}
		parsed, err := app.ParseRole(roleText)
		if err != nil {
			return err
		}
		if err := insertMembership(ctx, tx, workspace, userID, parsed, now); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		user, err := app.UserByID(ctx, a.DB, userID)
		if err != nil {
			return err
		}
		if user == nil {
			return app.Internal()
		}
		if err := a.IssueSession(w, r, user, now); err != nil {
			return err
		}
		auditUser(ctx, a, user.ID, "auth.register_invited", user.ID, now)
		app.AuditText(ctx, a.DB, &app.Member{User: *user, WorkspaceID: workspace, Role: parsed}, "invitation.accepted", "invitation", id, now)
		return writeUser(w, r, a, http.StatusCreated, user)
	}
}

func accountExists() error {
	return app.Conflict("This email already has an account. Sign in to accept the invitation.")
}
