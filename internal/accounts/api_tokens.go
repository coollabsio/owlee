package accounts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// A personal API token acts as its user in one workspace, limited to its
// scopes and to the product routes. These routes manage the caller's own
// tokens with the session cookie.

const displayPrefixLen = 12

var expiryDays = []int64{7, 30, 90, 365}

type tokenRow struct {
	ID         platform.ID               `json:"id"`
	Name       string                    `json:"name"`
	Prefix     string                    `json:"prefix"`
	Scopes     []app.Scope               `json:"scopes"`
	Resources  *app.ResourceLimit        `json:"resources"`
	CreatedAt  platform.TimestampMillis  `json:"created_at"`
	LastUsedAt *platform.TimestampMillis `json:"last_used_at"`
	ExpiresAt  *platform.TimestampMillis `json:"expires_at"`
	PausedAt   *platform.TimestampMillis `json:"paused_at"`
	// Only in the create and rotate responses. Owlee keeps the hash, not the token.
	Token *string `json:"token,omitempty"`
}

const tokenColumns = "id, name, token_prefix, scopes_json, resources_json, created_at, last_used_at, expires_at, paused_at"

func scanToken(row interface{ Scan(...any) error }) (tokenRow, error) {
	var token tokenRow
	var scopesJSON string
	var resourcesJSON sql.NullString
	var lastUsed, expires, paused platform.NullTimestamp
	if err := row.Scan(&token.ID, &token.Name, &token.Prefix, &scopesJSON, &resourcesJSON, &token.CreatedAt, &lastUsed, &expires, &paused); err != nil {
		return tokenRow{}, err
	}
	var texts []string
	if err := json.Unmarshal([]byte(scopesJSON), &texts); err != nil {
		return tokenRow{}, err
	}
	token.Scopes = make([]app.Scope, 0, len(texts))
	for _, text := range texts {
		scope, ok := app.ParseScope(text)
		if !ok {
			return tokenRow{}, errors.New("unknown token scope " + text)
		}
		token.Scopes = append(token.Scopes, scope)
	}
	if resourcesJSON.Valid {
		token.Resources = &app.ResourceLimit{}
		if err := json.Unmarshal([]byte(resourcesJSON.String), token.Resources); err != nil {
			return tokenRow{}, err
		}
	}
	token.LastUsedAt, token.ExpiresAt, token.PausedAt = lastUsed.Ptr(), expires.Ptr(), paused.Ptr()
	return token, nil
}

func registerAPITokens(r *app.Routes, a *app.App) {
	r.Cookie("GET /api-tokens", listTokens(a))
	r.Cookie("POST /api-tokens", createToken(a))
	r.Cookie("DELETE /api-tokens/{id}", revokeAPIToken(a))
	r.Cookie("POST /api-tokens/{id}/rotate", rotateToken(a))
	r.Cookie("POST /api-tokens/{id}/pause", pauseToken(a))
	r.Cookie("POST /api-tokens/{id}/resume", resumeToken(a))
}

func listTokens(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		member, err := a.RequireMember(r)
		if err != nil {
			return err
		}
		rows, err := a.DB.QueryContext(r.Context(),
			"SELECT "+tokenColumns+" FROM api_tokens WHERE workspace_id = $1 AND user_id = $2 AND revoked_at IS NULL "+
				"ORDER BY created_at DESC, id DESC",
			member.WorkspaceID.String(), member.User.ID.String())
		if err != nil {
			return err
		}
		defer rows.Close()
		tokens := []tokenRow{}
		for rows.Next() {
			token, err := scanToken(rows)
			if err != nil {
				return err
			}
			tokens = append(tokens, token)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		app.WriteJSON(w, http.StatusOK, tokens)
		return nil
	}
}

type newResources struct {
	Projects  []string `json:"projects"`
	ErrorApps []string `json:"error_apps"`
}

// parseLimit returns the message for the `resources` field when an id does
// not name a project or an error app of the member's workspace.
func parseLimit(ctx context.Context, a *app.App, workspaceID platform.ID, body *newResources) (*app.ResourceLimit, string, error) {
	const foreign = "Choose projects and apps in this workspace."
	if len(body.Projects) == 0 && len(body.ErrorApps) == 0 {
		return nil, "Choose at least one project or app.", nil
	}
	projects, err := queryStrings(ctx, a.DB, "SELECT id FROM projects WHERE workspace_id = $1", workspaceID.String())
	if err != nil {
		return nil, "", err
	}
	apps, err := queryStrings(ctx, a.DB,
		"SELECT a.id FROM error_apps a JOIN projects pr ON pr.id = a.project_id WHERE pr.workspace_id = $1", workspaceID.String())
	if err != nil {
		return nil, "", err
	}
	limit := &app.ResourceLimit{Projects: []platform.ID{}, ErrorApps: []string{}}
	for _, raw := range body.Projects {
		id, err := platform.ParseID(raw)
		if err != nil || !slices.Contains(projects, id.String()) {
			return nil, foreign, nil
		}
		if !slices.Contains(limit.Projects, id) {
			limit.Projects = append(limit.Projects, id)
		}
	}
	for _, raw := range body.ErrorApps {
		if !slices.Contains(apps, raw) {
			return nil, foreign, nil
		}
		if !slices.Contains(limit.ErrorApps, raw) {
			limit.ErrorApps = append(limit.ErrorApps, raw)
		}
	}
	return limit, "", nil
}

func queryStrings(ctx context.Context, db platform.Querier, query string, args ...any) ([]string, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		out = append(out, value)
	}
	return out, rows.Err()
}

func createToken(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		member, err := a.RequireMember(r)
		if err != nil {
			return err
		}
		var body struct {
			_             struct{}      `serde:"NewToken"`
			Name          string        `json:"name"`
			Scopes        []string      `json:"scopes"`
			ExpiresInDays *int64        `json:"expires_in_days"`
			Resources     *newResources `json:"resources"`
		}
		if err := app.DecodeJSON(r, &body); err != nil {
			return err
		}
		ctx := r.Context()
		fields := map[string]string{}
		name := strings.TrimSpace(body.Name)
		if name == "" || utf8.RuneCountInString(name) > 100 {
			fields["name"] = "Use 1 to 100 characters."
		}
		known := true
		var parsed []app.Scope
		for _, text := range body.Scopes {
			scope, ok := app.ParseScope(text)
			known = known && ok
			parsed = append(parsed, scope)
		}
		holds := func(test func(app.Scope) bool) bool { return known && slices.ContainsFunc(parsed, test) }
		refuseAdmin := false
		if holds(func(scope app.Scope) bool { return scope.Product == app.ProductAdmin }) {
			admin, err := a.IsInstallationAdmin(ctx, &member.User)
			if err != nil {
				return err
			}
			refuseAdmin = !admin
		}
		switch {
		case !known:
			fields["scopes"] = "Choose known scopes only."
		case len(parsed) == 0:
			fields["scopes"] = "Choose at least one scope."
		// Admin scopes follow the installation role, not the workspace role.
		case !member.IsEditor() && holds(func(scope app.Scope) bool {
			return scope.Access != app.AccessRead && scope.Product != app.ProductAdmin
		}):
			fields["scopes"] = "A workspace member can choose read scopes only."
		case !member.IsEditor() && holds(app.Scope.EditorOnly):
			fields["scopes"] = "Only a workspace owner or admin can choose notifications, audit, or privacy scopes."
		case member.Role != app.RoleOwner && holds(app.Scope.OwnerOnly):
			fields["scopes"] = "Only the workspace owner can choose the workspace delete scope."
		case refuseAdmin:
			fields["scopes"] = "Only an installation admin can choose admin scopes."
		case body.Resources != nil && holds(app.Scope.WorkspaceWide):
			fields["scopes"] = "A token limited to projects or apps cannot hold workspace-wide scopes."
		}
		if body.ExpiresInDays != nil && !slices.Contains(expiryDays, *body.ExpiresInDays) {
			fields["expires_in_days"] = "Choose 7, 30, 90, or 365 days, or no expiry."
		}
		var limit *app.ResourceLimit
		if body.Resources != nil {
			parsed, message, err := parseLimit(ctx, a, member.WorkspaceID, body.Resources)
			if err != nil {
				return err
			}
			if message != "" {
				fields["resources"] = message
			}
			limit = parsed
		}
		if len(fields) > 0 {
			return app.Validation(fields)
		}
		// Canonical order without duplicates.
		scopes := []app.Scope{}
		for _, scope := range app.GrantableScopes {
			if slices.Contains(parsed, scope) {
				scopes = append(scopes, scope)
			}
		}
		scopesJSON, err := json.Marshal(scopes)
		if err != nil {
			return err
		}
		var resourcesJSON any
		if limit != nil {
			encoded, err := json.Marshal(limit)
			if err != nil {
				return err
			}
			resourcesJSON = string(encoded)
		}
		now := platform.Now()
		id := platform.NewID()
		token := app.TokenPrefix + platform.GenerateToken()
		prefix := token[:displayPrefixLen]
		var expiresAt *platform.TimestampMillis
		var expiresBind any
		if body.ExpiresInDays != nil {
			at := platform.FromMillis(now.Millis() + *body.ExpiresInDays*dayMillis)
			expiresAt, expiresBind = &at, at.Millis()
		}
		if _, err := a.DB.ExecContext(ctx,
			"INSERT INTO api_tokens (id, workspace_id, user_id, name, token_prefix, token_hash, scopes_json, resources_json, created_at, expires_at) "+
				"VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)",
			id.String(), member.WorkspaceID.String(), member.User.ID.String(), name, prefix, platform.HashToken(token),
			string(scopesJSON), resourcesJSON, now.Millis(), expiresBind); err != nil {
			return err
		}
		app.Audit(ctx, a.DB, member, "api_token.created", "api_token", &id, now)
		app.WriteJSON(w, http.StatusCreated, tokenRow{
			ID: id, Name: name, Prefix: prefix, Scopes: scopes, Resources: limit, CreatedAt: now,
			ExpiresAt: expiresAt, Token: &token,
		})
		return nil
	}
}

// revokeAPIToken matches only the caller's own live tokens in this workspace, so any other id is 404.
func revokeAPIToken(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		member, err := a.RequireMember(r)
		if err != nil {
			return err
		}
		id, err := app.PathID(r, "id")
		if err != nil {
			return err
		}
		now := platform.Now()
		result, err := a.DB.ExecContext(r.Context(),
			"UPDATE api_tokens SET revoked_at = $1 "+
				"WHERE id = $2 AND workspace_id = $3 AND user_id = $4 AND revoked_at IS NULL",
			now.Millis(), id.String(), member.WorkspaceID.String(), member.User.ID.String())
		if err != nil {
			return err
		}
		if affected, err := result.RowsAffected(); err != nil || affected == 0 {
			if err != nil {
				return err
			}
			return app.NotFound()
		}
		app.Audit(r.Context(), a.DB, member, "api_token.revoked", "api_token", &id, now)
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
}

// updateOwn applies set to one of the caller's own live tokens in this
// workspace and audits action. Any other id is 404. set starts its
// placeholders at $4.
func updateOwn(r *http.Request, a *app.App, action, set string, args ...any) (*app.Member, tokenRow, error) {
	member, err := a.RequireMember(r)
	if err != nil {
		return nil, tokenRow{}, err
	}
	id, err := app.PathID(r, "id")
	if err != nil {
		return nil, tokenRow{}, err
	}
	bind := append([]any{id.String(), member.WorkspaceID.String(), member.User.ID.String()}, args...)
	row, err := scanToken(a.DB.QueryRowContext(r.Context(),
		"UPDATE api_tokens SET "+set+" "+
			"WHERE id = $1 AND workspace_id = $2 AND user_id = $3 AND revoked_at IS NULL "+
			"RETURNING "+tokenColumns, bind...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, tokenRow{}, app.NotFound()
	}
	if err != nil {
		return nil, tokenRow{}, err
	}
	app.Audit(r.Context(), a.DB, member, action, "api_token", &id, platform.Now())
	return member, row, nil
}

func rotateToken(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		token := app.TokenPrefix + platform.GenerateToken()
		_, row, err := updateOwn(r, a, "api_token.rotated", "token_hash = $4, token_prefix = $5",
			platform.HashToken(token), token[:displayPrefixLen])
		if err != nil {
			return err
		}
		row.Token = &token
		app.WriteJSON(w, http.StatusOK, row)
		return nil
	}
}

// pauseToken: pausing again keeps the first pause time.
func pauseToken(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		_, row, err := updateOwn(r, a, "api_token.paused", "paused_at = COALESCE(paused_at, $4)", platform.Now().Millis())
		if err != nil {
			return err
		}
		app.WriteJSON(w, http.StatusOK, row)
		return nil
	}
}

func resumeToken(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		_, row, err := updateOwn(r, a, "api_token.resumed", "paused_at = NULL")
		if err != nil {
			return err
		}
		app.WriteJSON(w, http.StatusOK, row)
		return nil
	}
}
