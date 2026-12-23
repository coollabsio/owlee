// Package accounts owns users, sessions, setup, invitations, workspaces,
// memberships, projects, API tokens, instance settings, account mail, and
// domain verification.
package accounts

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// Boot runs after migrations in every command. It sets a.DNS.
func Boot(ctx context.Context, a *app.App) error {
	a.DNS = newSystemResolver()
	return nil
}

// Register adds the routes of this package.
func Register(r *app.Routes, a *app.App) {
	registerAuth(r, a)
	registerAdminUsers(r, a)
	registerWorkspaces(r, a)
	registerInvitations(r, a)
	registerAPITokens(r, a)
	registerUpdateCheck(r, a)
	// The reverse proxy calls these: no session, and no origin check.
	r.Open("GET /tls-allowed", tlsAllowed(a))
	r.Open("GET /traefik", traefikConfig(a))
}

// SetupURL is the one-time URL that creates the first owner account.
func SetupURL(origin, token string) string {
	return strings.TrimRight(origin, "/") + "/setup?token=" + token
}

// InitializeSetupToken stores a setup token when setup is unfinished and no
// unexpired token is stored. issued is false otherwise, so the server does
// not print the URL again.
func InitializeSetupToken(ctx context.Context, db *platform.Database, now platform.TimestampMillis) (token string, issued bool, err error) {
	return initializeSetupToken(ctx, db, now)
}

// BootSetupToken replaces every unused setup token while setup is
// unfinished, so each start prints a URL that works. Only the hash is stored,
// so a new token is the only way to show the URL again. issued is false after
// setup.
func BootSetupToken(ctx context.Context, db *platform.Database, now platform.TimestampMillis) (token string, issued bool, err error) {
	token, err = rotateSetupToken(ctx, db, now)
	if errors.Is(err, errSetupComplete) {
		return "", false, nil
	}
	return token, err == nil, err
}

// RotateSetupToken replaces every unused setup token. It refuses after setup
// is complete.
func RotateSetupToken(ctx context.Context, db *platform.Database, now platform.TimestampMillis) (token string, err error) {
	return rotateSetupToken(ctx, db, now)
}

// CreateAccount makes a member account. displayName nil is the part of the
// email before the @. Validation failures are *app.Error.
func CreateAccount(ctx context.Context, a *app.App, email string, displayName *string, password string, now platform.TimestampMillis) (*app.User, error) {
	fields, err := accountFields(email, displayName)
	if err != nil {
		return nil, err
	}
	if err := a.Passwords.Validate(password); err != nil {
		return nil, passwordField(err)
	}
	existing, err := app.UserByEmail(ctx, a.DB, fields.normalized)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return nil, app.Field("email", "An account with this email already exists.")
	}
	hash, err := a.HashPassword(ctx, password)
	if err != nil {
		return nil, passwordField(err)
	}
	id := platform.NewID()
	if err := insertUser(ctx, a.DB, id, fields.email, fields.normalized, fields.displayName, hash, now); err != nil {
		return nil, err
	}
	user, err := app.UserByID(ctx, a.DB, id)
	if err != nil {
		return nil, err
	}
	if user == nil {
		return nil, app.Internal()
	}
	return user, nil
}

// DisableAccount blocks or allows sign-in. Disabling ends every session; the
// account's data and memberships stay.
func DisableAccount(ctx context.Context, a *app.App, id platform.ID, disabled bool, now platform.TimestampMillis) error {
	var disabledAt any
	if disabled {
		disabledAt = now.Millis()
	}
	if _, err := a.DB.ExecContext(ctx, "UPDATE users SET disabled_at = $1, updated_at = $2 WHERE id = $3",
		disabledAt, now.Millis(), id.String()); err != nil {
		return err
	}
	if disabled {
		return revokeUserSessions(ctx, a.DB, id, "", now)
	}
	return nil
}

// ResetPassword replaces the password and ends every session, so whoever had
// the old password loses access.
func ResetPassword(ctx context.Context, a *app.App, id platform.ID, password string, now platform.TimestampMillis) error {
	if err := a.Passwords.Validate(password); err != nil {
		return passwordField(err)
	}
	hash, err := a.HashPassword(ctx, password)
	if err != nil {
		return passwordField(err)
	}
	if err := setPassword(ctx, a.DB, id, hash, now); err != nil {
		return err
	}
	return revokeUserSessions(ctx, a.DB, id, "", now)
}

// deleteAccount refuses a workspace owner: a workspace keeps exactly one
// owner and ownership cannot move. Sessions, memberships, and sent
// invitations go with the account.
func deleteAccount(ctx context.Context, a *app.App, id platform.ID, now platform.TimestampMillis) error {
	if err := revokeUserSessions(ctx, a.DB, id, "", now); err != nil {
		return err
	}
	tx, err := a.DB.BeginImmediate(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx,
		"SELECT w.name FROM memberships m JOIN workspaces w ON w.id = m.workspace_id "+
			"WHERE m.user_id = $1 AND m.role = 'owner' ORDER BY w.name", id.String())
	if err != nil {
		return err
	}
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		names = append(names, name)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(names) > 0 {
		what := "workspaces"
		if len(names) == 1 {
			what = "a workspace"
		}
		return app.Conflict(fmt.Sprintf("This account owns %s: %s. Only the owner can delete a workspace, so disable the account instead.",
			what, strings.Join(names, ", ")))
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM users WHERE id = $1", id.String()); err != nil {
		return err
	}
	return tx.Commit()
}

func registerAdminUsers(r *app.Routes, a *app.App) {
	r.Product(app.ProductAdmin, "GET /admin/users", listUsers(a))
	r.Product(app.ProductAdmin, "POST /admin/users", createUser(a))
	r.Product(app.ProductAdmin, "DELETE /admin/users/{id}", deleteUser(a))
	r.Product(app.ProductAdmin, "PUT /admin/users/{id}/admin", setUserAdmin(a))
	r.Product(app.ProductAdmin, "PUT /admin/users/{id}/disabled", setUserDisabled(a))
	r.Product(app.ProductAdmin, "PUT /admin/users/{id}/password", setUserPassword(a))
}

// The /admin handlers take the caller (a.RequireCaller) before the path and
// the body, and check its standing after them: the caller, then the path and
// the JSON body, then RequireRoot or requireInstallationAdmin in the handler.

// requireInstallationAdmin gives 403 unless the caller, already
// authenticated, is an installation admin.
func requireInstallationAdmin(ctx context.Context, a *app.App, caller *app.User) error {
	admin, err := a.IsInstallationAdmin(ctx, caller)
	if err != nil {
		return err
	}
	if !admin {
		return app.Forbidden("Only an admin can change this.")
	}
	return nil
}

// accountBody lists its fields in key order, so its JSON keys are sorted.
type accountBody struct {
	Disabled          bool                      `json:"disabled"`
	DisplayName       string                    `json:"display_name"`
	Email             string                    `json:"email"`
	ID                platform.ID               `json:"id"`
	InstallationAdmin bool                      `json:"installation_admin"`
	LastActiveAt      *platform.TimestampMillis `json:"last_active_at"`
	Root              bool                      `json:"root"`
	WorkspaceCount    int64                     `json:"workspace_count"`
}

func accountBodyOf(row account, root *platform.ID) accountBody {
	isRoot := root != nil && *root == row.id
	return accountBody{
		Disabled: row.disabled, DisplayName: row.displayName, Email: row.email, ID: row.id,
		InstallationAdmin: isRoot || row.installationAdmin, LastActiveAt: row.lastActiveAt.Ptr(), Root: isRoot,
		WorkspaceCount: row.workspaceCount,
	}
}

func listUsers(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		caller, err := a.RequireCaller(r)
		if err != nil {
			return err
		}
		if err := requireInstallationAdmin(r.Context(), a, caller); err != nil {
			return err
		}
		root, err := app.RootUserID(r.Context(), a.DB)
		if err != nil {
			return err
		}
		accounts, err := listAccounts(r.Context(), a.DB)
		if err != nil {
			return err
		}
		bodies := make([]accountBody, 0, len(accounts))
		for _, row := range accounts {
			bodies = append(bodies, accountBodyOf(row, root))
		}
		app.WriteJSON(w, http.StatusOK, bodies)
		return nil
	}
}

func writeAccount(w http.ResponseWriter, r *http.Request, a *app.App, status int, id platform.ID) error {
	root, err := app.RootUserID(r.Context(), a.DB)
	if err != nil {
		return err
	}
	accounts, err := listAccounts(r.Context(), a.DB)
	if err != nil {
		return err
	}
	for _, row := range accounts {
		if row.id == id {
			app.WriteJSON(w, status, accountBodyOf(row, root))
			return nil
		}
	}
	return app.NotFound()
}

// createUser makes a member, as registration does.
func createUser(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		actor, err := a.RequireCaller(r)
		if err != nil {
			return err
		}
		var body struct {
			_           struct{} `body:"CreateBody"`
			Email       string   `json:"email"`
			Password    string   `json:"password"`
			DisplayName *string  `json:"display_name"`
		}
		if err := app.DecodeJSON(r, &body); err != nil {
			return err
		}
		if err := requireInstallationAdmin(r.Context(), a, actor); err != nil {
			return err
		}
		now := platform.Now()
		user, err := CreateAccount(r.Context(), a, body.Email, body.DisplayName, body.Password, now)
		if err != nil {
			return err
		}
		auditUser(r.Context(), a, actor.ID, "user.created", user.ID, now)
		return writeAccount(w, r, a, http.StatusCreated, user.ID)
	}
}

func setUserAdmin(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		actor, err := a.RequireCaller(r)
		if err != nil {
			return err
		}
		id, err := app.PathID(r, "id")
		if err != nil {
			return err
		}
		var body struct {
			_     struct{} `body:"AdminBody"`
			Admin bool     `json:"admin"`
		}
		if err := app.DecodeJSON(r, &body); err != nil {
			return err
		}
		if err := a.EnsureRoot(r.Context(), actor); err != nil {
			return err
		}
		root, err := app.RootUserID(r.Context(), a.DB)
		if err != nil {
			return err
		}
		if root != nil && *root == id {
			return app.Conflict("The root user stays an installation admin.")
		}
		now := platform.Now()
		updated, err := setInstallationAdmin(r.Context(), a.DB, id, body.Admin, now)
		if err != nil {
			return err
		}
		if !updated {
			return app.NotFound()
		}
		action := "instance.admin_revoked"
		if body.Admin {
			action = "instance.admin_granted"
		}
		auditUser(r.Context(), a, actor.ID, action, id, now)
		return writeAccount(w, r, a, http.StatusOK, id)
	}
}

// managedTarget never changes the root account, and only the root user
// changes an installation admin, so one admin cannot lock out or take over another.
func managedTarget(ctx context.Context, a *app.App, actor *app.User, id platform.ID) (*app.User, error) {
	root, err := app.RootUserID(ctx, a.DB)
	if err != nil {
		return nil, err
	}
	if root != nil && *root == id {
		return nil, app.Conflict("The root account cannot be changed.")
	}
	target, err := app.UserByID(ctx, a.DB, id)
	if err != nil {
		return nil, err
	}
	if target == nil {
		return nil, app.NotFound()
	}
	if target.InstallationAdmin && (root == nil || *root != actor.ID) {
		return nil, app.Forbidden("Only the root user can change an installation admin.")
	}
	return target, nil
}

func setUserDisabled(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		actor, err := a.RequireCaller(r)
		if err != nil {
			return err
		}
		id, err := app.PathID(r, "id")
		if err != nil {
			return err
		}
		var body struct {
			_        struct{} `body:"DisabledBody"`
			Disabled bool     `json:"disabled"`
		}
		if err := app.DecodeJSON(r, &body); err != nil {
			return err
		}
		if err := requireInstallationAdmin(r.Context(), a, actor); err != nil {
			return err
		}
		target, err := managedTarget(r.Context(), a, actor, id)
		if err != nil {
			return err
		}
		now := platform.Now()
		if err := DisableAccount(r.Context(), a, target.ID, body.Disabled, now); err != nil {
			return err
		}
		action := "user.enabled"
		if body.Disabled {
			action = "user.disabled"
		}
		auditUser(r.Context(), a, actor.ID, action, id, now)
		return writeAccount(w, r, a, http.StatusOK, id)
	}
}

func setUserPassword(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		actor, err := a.RequireCaller(r)
		if err != nil {
			return err
		}
		id, err := app.PathID(r, "id")
		if err != nil {
			return err
		}
		var body struct {
			_        struct{} `body:"PasswordBody"`
			Password string   `json:"password"`
		}
		if err := app.DecodeJSON(r, &body); err != nil {
			return err
		}
		if err := requireInstallationAdmin(r.Context(), a, actor); err != nil {
			return err
		}
		target, err := managedTarget(r.Context(), a, actor, id)
		if err != nil {
			return err
		}
		now := platform.Now()
		if err := ResetPassword(r.Context(), a, target.ID, body.Password, now); err != nil {
			return err
		}
		auditUser(r.Context(), a, actor.ID, "user.password_set", id, now)
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
}

func deleteUser(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		actor, err := a.RequireCaller(r)
		if err != nil {
			return err
		}
		id, err := app.PathID(r, "id")
		if err != nil {
			return err
		}
		if err := requireInstallationAdmin(r.Context(), a, actor); err != nil {
			return err
		}
		target, err := managedTarget(r.Context(), a, actor, id)
		if err != nil {
			return err
		}
		now := platform.Now()
		if err := deleteAccount(r.Context(), a, target.ID, now); err != nil {
			return err
		}
		auditUser(r.Context(), a, actor.ID, "user.deleted", id, now)
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
}
