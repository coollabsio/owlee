package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/coollabsio/owlee/internal/platform"
)

const (
	dayMillis = 86_400_000
	// WorkspaceHeader names the workspace of a cookie request.
	WorkspaceHeader = "X-Owlee-Workspace"
	// TokenPrefix starts every API token.
	TokenPrefix             = "owl_"
	lastUsedThrottleMillis  = 5 * 60 * 1000
	sessionIdleMillis       = 30 * dayMillis
	sessionAbsoluteMillis   = 90 * dayMillis
	sessionCookieMaxAgeSecs = 90 * 86_400
)

type User struct {
	ID                platform.ID
	Email             string
	DisplayName       string
	InstallationAdmin bool
	PasswordHash      string
	// Cannot sign in. Sessions stop working even if one was missed at disable time.
	Disabled  bool
	CreatedAt platform.TimestampMillis
}

// UserColumns is the column list ScanUser reads.
const UserColumns = "id, email, display_name, installation_admin, password_hash, disabled_at, created_at"

type scanner interface{ Scan(dest ...any) error }

// ScanUser reads a row selected with UserColumns.
func ScanUser(row scanner) (User, error) {
	var user User
	var admin int64
	var disabledAt sql.NullInt64
	err := row.Scan(&user.ID, &user.Email, &user.DisplayName, &admin, &user.PasswordHash, &disabledAt, &user.CreatedAt)
	user.InstallationAdmin = admin != 0
	user.Disabled = disabledAt.Valid
	return user, err
}

// UserByID is nil when no such user exists.
func UserByID(ctx context.Context, db platform.Querier, id platform.ID) (*User, error) {
	return optionalUser(db.QueryRowContext(ctx, "SELECT "+UserColumns+" FROM users WHERE id = $1", id.String()))
}

// UserByEmail takes the normalized email.
func UserByEmail(ctx context.Context, db platform.Querier, normalizedEmail string) (*User, error) {
	return optionalUser(db.QueryRowContext(ctx, "SELECT "+UserColumns+" FROM users WHERE normalized_email = $1", normalizedEmail))
}

func optionalUser(row *sql.Row) (*User, error) {
	user, err := ScanUser(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &user, nil
}

// CookieName is the session cookie. `__Host-` makes the browser refuse the
// cookie unless it is Secure, for path `/`, and set by this host, so a sibling
// subdomain cannot plant one.
func (a *App) CookieName() string {
	if a.Config.SecureCookies() {
		return "__Host-owlee_session"
	}
	return "owlee_session"
}

// SessionTokenHash is the hash of the session cookie, or "" without one.
func (a *App) SessionTokenHash(r *http.Request) string {
	cookies := r.CookiesNamed(a.CookieName())
	if len(cookies) == 0 {
		return ""
	}
	return platform.HashToken(cookies[len(cookies)-1].Value)
}

// authenticateSession returns the user of a live session, and slides its idle
// expiry when the last activity is more than five minutes old. nil for an
// unknown, revoked, or expired session and for a disabled user.
func authenticateSession(ctx context.Context, db *platform.Database, tokenHash string, now platform.TimestampMillis) (*User, error) {
	var userID string
	var last, idle, absolute int64
	var revoked sql.NullInt64
	err := db.QueryRowContext(ctx,
		"SELECT user_id, last_activity_at, idle_expires_at, absolute_expires_at, revoked_at "+
			"FROM sessions WHERE token_hash = $1", tokenHash).Scan(&userID, &last, &idle, &absolute, &revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if revoked.Valid || now.Millis() >= idle || now.Millis() >= absolute {
		return nil, nil
	}
	if now.Millis()-last > 5*60*1000 {
		idleExpires := min(now.Millis()+sessionIdleMillis, absolute)
		_, err := db.ExecContext(ctx,
			"UPDATE sessions SET last_activity_at = $1, idle_expires_at = $2 WHERE token_hash = $3",
			now.Millis(), idleExpires, tokenHash)
		if err != nil {
			return nil, err
		}
		if err := touchUser(ctx, db, userID, now); err != nil {
			return nil, err
		}
	}
	user, err := optionalUser(db.QueryRowContext(ctx, "SELECT "+UserColumns+" FROM users WHERE id = $1", userID))
	if err != nil || user == nil || user.Disabled {
		return nil, err
	}
	return user, nil
}

// RequireUser is the user of the session cookie, or 401. It never reads an API token.
func (a *App) RequireUser(r *http.Request) (*User, error) {
	tokenHash := a.SessionTokenHash(r)
	if tokenHash == "" {
		return nil, Unauthorized()
	}
	user, err := authenticateSession(r.Context(), a.DB, tokenHash, platform.Now())
	if err != nil {
		return nil, err
	}
	if user == nil {
		return nil, Unauthorized()
	}
	return user, nil
}

// RootUserID is nil before setup.
func RootUserID(ctx context.Context, db platform.Querier) (*platform.ID, error) {
	var root platform.NullID
	err := db.QueryRowContext(ctx, "SELECT root_user_id FROM installation_state WHERE id = 1").Scan(&root)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return root.Ptr(), err
}

// RequireCaller is the session user, or the owner of a token that holds the
// route's scope. The `/admin` routes are instance-wide, so neither names a
// workspace. A token acts with its user's standing, which RequireRoot and
// RequireInstallationAdmin still check. On a Cookie route the router refuses
// the token first.
func (a *App) RequireCaller(r *http.Request) (*User, error) {
	if token, ok := Bearer(r.Header); ok {
		owner, err := a.authorize(r, token)
		if err != nil {
			return nil, err
		}
		return &owner.User, nil
	}
	return a.RequireUser(r)
}

// RequireRoot is the caller when it is the root user, else 403. Register its
// routes with r.Product(ProductAdmin, …) so an admin token reaches them.
func (a *App) RequireRoot(r *http.Request) (*User, error) {
	user, err := a.RequireCaller(r)
	if err != nil {
		return nil, err
	}
	if err := a.EnsureRoot(r.Context(), user); err != nil {
		return nil, err
	}
	return user, nil
}

// EnsureRoot is 403 unless user is the root user. A route with a JSON body
// calls RequireCaller, then DecodeJSON, then EnsureRoot, so a bad body wins
// over 403.
func (a *App) EnsureRoot(ctx context.Context, user *User) error {
	root, err := RootUserID(ctx, a.DB)
	if err != nil {
		return err
	}
	if root == nil || *root != user.ID {
		return Forbidden("Only the root user can change instance settings.")
	}
	return nil
}

// IsInstallationAdmin is true for root and for an account the root user promoted.
func (a *App) IsInstallationAdmin(ctx context.Context, user *User) (bool, error) {
	root, err := RootUserID(ctx, a.DB)
	if err != nil {
		return false, err
	}
	return user.InstallationAdmin || (root != nil && *root == user.ID), nil
}

// RequireInstallationAdmin guards `/admin/*`: root, or an account the root
// user promoted, by session or by an admin token.
func (a *App) RequireInstallationAdmin(r *http.Request) (*User, error) {
	user, err := a.RequireCaller(r)
	if err != nil {
		return nil, err
	}
	admin, err := a.IsInstallationAdmin(r.Context(), user)
	if err != nil {
		return nil, err
	}
	if !admin {
		return nil, Forbidden("Only an admin can change this.")
	}
	return user, nil
}

// InsertSession stores a session row. token_hash is HashToken of the cookie value.
func InsertSession(ctx context.Context, db platform.Querier, id platform.ID, tokenHash string, userID platform.ID, now, idleExpires, absoluteExpires platform.TimestampMillis) error {
	_, err := db.ExecContext(ctx,
		"INSERT INTO sessions (id, token_hash, user_id, created_at, last_activity_at, idle_expires_at, absolute_expires_at) "+
			"VALUES ($1, $2, $3, $4, $4, $5, $6)",
		id.String(), tokenHash, userID.String(), now.Millis(), idleExpires.Millis(), absoluteExpires.Millis())
	if err != nil {
		return err
	}
	return touchUser(ctx, db, userID.String(), now)
}

// touchUser keeps the last activity on the account for Admin → Users, as
// sessions are deleted at sign-out.
func touchUser(ctx context.Context, db platform.Querier, userID string, now platform.TimestampMillis) error {
	_, err := db.ExecContext(ctx, "UPDATE users SET last_active_at = $1 WHERE id = $2", now.Millis(), userID)
	return err
}

// IssueSession stores a new session (idle 30 days, absolute 90 days) and sets its cookie.
func (a *App) IssueSession(w http.ResponseWriter, r *http.Request, user *User, now platform.TimestampMillis) error {
	token := platform.GenerateToken()
	idle := platform.FromMillis(now.Millis() + sessionIdleMillis)
	absolute := platform.FromMillis(now.Millis() + sessionAbsoluteMillis)
	if err := InsertSession(r.Context(), a.DB, platform.NewID(), platform.HashToken(token), user.ID, now, idle, absolute); err != nil {
		return err
	}
	cookie := a.CookieName() + "=" + token + "; HttpOnly; SameSite=Lax"
	if a.Config.SecureCookies() {
		cookie += "; Secure"
	}
	cookie += fmt.Sprintf("; Path=/; Max-Age=%d", sessionCookieMaxAgeSecs)
	w.Header().Add("Set-Cookie", cookie)
	return nil
}

// ClearSessionCookie tells the browser to drop the session cookie. The caller revokes the row.
func (a *App) ClearSessionCookie(w http.ResponseWriter) {
	cookie := a.CookieName() + "="
	if a.Config.SecureCookies() {
		cookie += "; Secure"
	}
	expires := time.Now().UTC().AddDate(-1, 0, 0).Format("Mon, 02 Jan 2006 15:04:05 GMT")
	w.Header().Add("Set-Cookie", cookie+"; Path=/; Max-Age=0; Expires="+expires)
}

// Bearer is the token of an `Authorization: Bearer owl_…` header, with the
// scheme in any case. Another bearer, such as one a proxy forwards, is not
// ours and leaves the cookie in charge.
func Bearer(headers http.Header) (string, bool) {
	token, ok := BearerToken(headers)
	if !ok || !strings.HasPrefix(token, TokenPrefix) {
		return "", false
	}
	return token, true
}

// APIProduct tags the routes a token can call. Its value is the scope slug.
type APIProduct string

const (
	ProductErrors APIProduct = "errors"
	// Replay recordings. The replay list and metadata are ProductErrors routes.
	ProductReplays APIProduct = "replays"
	// Source map uploads from build tools, on the Sentry upload routes.
	ProductSourcemaps APIProduct = "sourcemaps"
	ProductProjects   APIProduct = "projects"
	// Monitors, status pages, incidents, and maintenances.
	ProductStatus APIProduct = "status"
	// Private agents. Create and rotate return the agent's secret.
	ProductAgents        APIProduct = "agents"
	ProductNotifications APIProduct = "notifications"
	ProductInsights      APIProduct = "insights"
	// Feature flags of analytics sites, and their definitions for PostHog server SDKs.
	ProductFlags APIProduct = "flags"
	// Verified domains for analytics and short links.
	ProductDomains APIProduct = "domains"
	// Logs, services, and traces.
	ProductTelemetry APIProduct = "telemetry"
	// Telemetry sources.
	ProductSources   APIProduct = "sources"
	ProductWorkspace APIProduct = "workspace"
	// Members and invitations.
	ProductMembers APIProduct = "members"
	ProductAudit   APIProduct = "audit"
	ProductPrivacy APIProduct = "privacy"
	// Instance settings, accounts, and storage, outside any workspace. Only an
	// installation admin can grant it, and each route still checks the user's
	// own root or installation-admin standing.
	ProductAdmin APIProduct = "admin"
)

type Access string

const (
	AccessRead   Access = "read"
	AccessWrite  Access = "write"
	AccessDelete Access = "delete"
	// Rotates a secret, changes who can send data, makes data public, or
	// deletes all the data of a resource. A route asks for it with
	// Routes.ProductAdminAccess, whatever its method.
	AccessAdmin Access = "admin"
)

func AccessForMethod(method string) Access {
	switch method {
	case http.MethodGet, http.MethodHead:
		return AccessRead
	case http.MethodDelete:
		return AccessDelete
	}
	return AccessWrite
}

// ProductDef is a product and the accesses a token can be granted for it.
type ProductDef struct {
	Product  APIProduct
	Accesses []Access
	// Its routes answer 403 to a workspace member even for read.
	EditorOnly bool
	// The accesses on workspace-wide data. A token with a resource limit gets
	// 403 resource_not_allowed for them.
	WorkspaceWide []Access
	// The accesses only the workspace owner can grant. Its routes answer 403
	// to anyone else.
	OwnerOnly []Access
}

var (
	accessR   = []Access{AccessRead}
	accessW   = []Access{AccessWrite}
	accessRD  = []Access{AccessRead, AccessDelete}
	accessD   = []Access{AccessDelete}
	accessWD  = []Access{AccessWrite, AccessDelete}
	accessRWD = []Access{AccessRead, AccessWrite, AccessDelete}
	// Products with routes that rotate secrets or expose data.
	accessRWDA = []Access{AccessRead, AccessWrite, AccessDelete, AccessAdmin}
)

// Products is the one source of scope names and of the scopes a token can
// hold, in canonical order.
var Products = []ProductDef{
	{Product: ProductErrors, Accesses: accessRWDA},
	{Product: ProductReplays, Accesses: accessR},
	{Product: ProductSourcemaps, Accesses: accessW},
	{Product: ProductProjects, Accesses: accessRWD},
	{Product: ProductStatus, Accesses: accessRWD},
	{Product: ProductAgents, Accesses: accessRWDA},
	{Product: ProductNotifications, Accesses: accessRWD, EditorOnly: true, WorkspaceWide: accessRWD},
	{Product: ProductInsights, Accesses: accessRWDA},
	{Product: ProductFlags, Accesses: accessRWD},
	{Product: ProductDomains, Accesses: accessRWD, WorkspaceWide: accessRWD},
	{Product: ProductTelemetry, Accesses: accessR},
	{Product: ProductSources, Accesses: accessRWDA},
	{Product: ProductWorkspace, Accesses: accessRWD, WorkspaceWide: accessWD, OwnerOnly: accessD},
	{Product: ProductMembers, Accesses: accessRWD, WorkspaceWide: accessRWD},
	{Product: ProductAudit, Accesses: accessR, EditorOnly: true, WorkspaceWide: accessR},
	{Product: ProductPrivacy, Accesses: accessRD, EditorOnly: true, WorkspaceWide: accessRD},
	{Product: ProductAdmin, Accesses: accessRWD, WorkspaceWide: accessRWD},
}

func (p APIProduct) def() *ProductDef {
	for index := range Products {
		if Products[index].Product == p {
			return &Products[index]
		}
	}
	panic("app: product " + string(p) + " has no row in Products")
}

// Scope is `<product>:<access>`. A scope a product does not grant can still be
// named, as the one a request needed, but no token holds it.
type Scope struct {
	Product APIProduct
	Access  Access
}

// GrantableScopes is every scope a token can hold, in canonical order.
var GrantableScopes = func() []Scope {
	var scopes []Scope
	for _, def := range Products {
		for _, access := range def.Accesses {
			scopes = append(scopes, Scope{def.Product, access})
		}
	}
	return scopes
}()

// String is `errors:read`.
func (s Scope) String() string { return string(s.Product) + ":" + string(s.Access) }

func (s Scope) MarshalJSON() ([]byte, error) { return json.Marshal(s.String()) }

// EditorOnly: a workspace member gets 403 for it, whatever the access.
func (s Scope) EditorOnly() bool { return s.Product.def().EditorOnly }

// OwnerOnly: anyone but the workspace owner gets 403 for it.
func (s Scope) OwnerOnly() bool { return slices.Contains(s.Product.def().OwnerOnly, s.Access) }

// WorkspaceWide: a token with a resource limit gets 403 for it.
func (s Scope) WorkspaceWide() bool {
	return slices.Contains(s.Product.def().WorkspaceWide, s.Access)
}

// ParseScope accepts a grantable scope only.
func ParseScope(text string) (Scope, bool) {
	for _, scope := range GrantableScopes {
		if scope.String() == text {
			return scope, true
		}
	}
	return Scope{}, false
}

// ResourceLimit is the projects and error apps a token reaches. A project
// covers all of its apps, also ones created later.
type ResourceLimit struct {
	Projects  []platform.ID `json:"projects"`
	ErrorApps []string      `json:"error_apps"`
}

type Role string

const (
	RoleOwner  Role = "owner"
	RoleAdmin  Role = "admin"
	RoleMember Role = "member"
)

func ParseRole(text string) (Role, error) {
	switch role := Role(text); role {
	case RoleOwner, RoleAdmin, RoleMember:
		return role, nil
	}
	return "", fmt.Errorf("unknown membership role %s", text)
}

// Member is the session user inside the workspace named by the
// X-Owlee-Workspace header, or the owner of an `Authorization: Bearer owl_…`
// token, which wins over the cookie.
//
// Every query a handler runs after RequireMember must filter by WorkspaceID,
// and a record from another workspace is 404, never 403.
type Member struct {
	User        User
	WorkspaceID platform.ID
	Role        Role
	// nil for a cookie session and for a token without a resource limit.
	Limit *ResourceLimit
	// The caller sent a personal API token. Token callers never see secrets
	// a cookie session of the same role sees, such as monitor URL query strings.
	ViaToken bool
	// The scopes of the token. nil for a cookie session.
	Scopes []Scope
}

// RequireAccess is 403 missing_scope for a token without the scope. Use it
// when one field of a route needs more access than the route: a cookie
// session has every access its role allows.
func (m *Member) RequireAccess(product APIProduct, access Access) error {
	needed := Scope{Product: product, Access: access}
	if m.ViaToken && !slices.Contains(m.Scopes, needed) {
		return MissingScope(needed)
	}
	return nil
}

// IsEditor is true for owners and admins. Members only read.
func (m *Member) IsEditor() bool { return m.Role == RoleOwner || m.Role == RoleAdmin }

func (m *Member) RequireEditor() error {
	if m.IsEditor() {
		return nil
	}
	return Forbidden("Only a workspace admin can change this.")
}

// RequireEditorToRead is for lists only admins read, such as notification channels.
func (m *Member) RequireEditorToRead() error {
	if m.IsEditor() {
		return nil
	}
	return Forbidden("Only a workspace admin can see this.")
}

// RequireMember authenticates the request and resolves its workspace.
//
// 401 without a session or a valid token. 404 workspace_not_found when the
// header is missing or malformed, or the user is not a member, so an outsider
// cannot tell whether a workspace exists. With a token: 403 token_not_allowed
// outside the product routes, 403 missing_scope without the scope of the
// route's product and the request method.
func (a *App) RequireMember(r *http.Request) (*Member, error) {
	if token, ok := Bearer(r.Header); ok {
		return a.memberFromToken(r, token)
	}
	user, err := a.RequireUser(r)
	if err != nil {
		return nil, err
	}
	workspaceID, err := platform.ParseID(r.Header.Get(WorkspaceHeader))
	if err != nil {
		return nil, WorkspaceNotFound()
	}
	var roleText string
	err = a.DB.QueryRowContext(r.Context(), "SELECT role FROM memberships WHERE workspace_id = $1 AND user_id = $2",
		workspaceID.String(), user.ID.String()).Scan(&roleText)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, WorkspaceNotFound()
	}
	if err != nil {
		return nil, err
	}
	role, err := ParseRole(roleText)
	if err != nil {
		return nil, err
	}
	return &Member{User: *user, WorkspaceID: workspaceID, Role: role}, nil
}

// The token names the workspace. A workspace header must name the same one.
func (a *App) memberFromToken(r *http.Request, token string) (*Member, error) {
	owner, err := a.authorize(r, token)
	if err != nil {
		return nil, err
	}
	if headers := r.Header.Values(WorkspaceHeader); len(headers) > 0 {
		named, err := platform.ParseID(headers[0])
		if err != nil || named != owner.WorkspaceID {
			return nil, WorkspaceNotFound()
		}
	}
	owner.ViaToken = true
	return owner, nil
}

// authorize is AuthenticateToken, then 403 unless the route is a product
// route and the token holds the scope of its product and access. The access
// is the route's own, else the one the request method names.
func (a *App) authorize(r *http.Request, token string) (*Member, error) {
	owner, scopes, err := a.AuthenticateToken(r.Context(), token, platform.Now())
	if err != nil {
		return nil, err
	}
	route := routeOf(r)
	if route == nil || route.product == "" {
		return nil, TokenNotAllowed()
	}
	needed := Scope{Product: route.product, Access: route.access}
	if needed.Access == "" {
		needed.Access = AccessForMethod(r.Method)
	}
	if !slices.Contains(scopes, needed) {
		return nil, MissingScope(needed)
	}
	owner.Scopes = scopes
	return owner, nil
}

// AuthenticateToken returns the member and the scopes of an API token. It is
// 401 when the token is unknown, revoked, paused, or expired, when its user is
// disabled, or when the user left the workspace. It updates last_used_at at
// most every five minutes.
func (a *App) AuthenticateToken(ctx context.Context, token string, now platform.TimestampMillis) (*Member, []Scope, error) {
	tokenHash := platform.HashToken(token)
	var workspaceID, userID platform.ID
	var scopesJSON, roleText string
	var resourcesJSON sql.NullString
	var lastUsed, expiresAt sql.NullInt64
	var tokenID string
	err := a.DB.QueryRowContext(ctx,
		"SELECT t.id, t.workspace_id, t.user_id, t.scopes_json, t.resources_json, t.last_used_at, t.expires_at, m.role "+
			"FROM api_tokens t JOIN memberships m ON m.workspace_id = t.workspace_id AND m.user_id = t.user_id "+
			"WHERE t.token_hash = $1 AND t.revoked_at IS NULL AND t.paused_at IS NULL", tokenHash).
		Scan(&tokenID, &workspaceID, &userID, &scopesJSON, &resourcesJSON, &lastUsed, &expiresAt, &roleText)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, Unauthorized()
	}
	if err != nil {
		return nil, nil, err
	}
	if expiresAt.Valid && now.Millis() >= expiresAt.Int64 {
		return nil, nil, Unauthorized()
	}
	user, err := UserByID(ctx, a.DB, userID)
	if err != nil {
		return nil, nil, err
	}
	if user == nil || user.Disabled {
		return nil, nil, Unauthorized()
	}
	if !lastUsed.Valid || now.Millis()-lastUsed.Int64 > lastUsedThrottleMillis {
		if _, err := a.DB.ExecContext(ctx, "UPDATE api_tokens SET last_used_at = $1 WHERE token_hash = $2", now.Millis(), tokenHash); err != nil {
			return nil, nil, err
		}
	}
	role, err := ParseRole(roleText)
	if err != nil {
		return nil, nil, err
	}
	var scopeTexts []string
	if err := json.Unmarshal([]byte(scopesJSON), &scopeTexts); err != nil {
		return nil, nil, err
	}
	scopes := make([]Scope, 0, len(scopeTexts))
	for _, text := range scopeTexts {
		scope, ok := ParseScope(text)
		if !ok {
			return nil, nil, fmt.Errorf("unknown token scope %s", text)
		}
		scopes = append(scopes, scope)
	}
	member := &Member{User: *user, WorkspaceID: workspaceID, Role: role}
	if resourcesJSON.Valid {
		member.Limit = &ResourceLimit{}
		if err := json.Unmarshal([]byte(resourcesJSON.String), member.Limit); err != nil {
			return nil, nil, err
		}
	}
	return member, scopes, nil
}

// RequireProject is 404 unless the project belongs to the workspace. Call it
// for the project_id of every create body.
func RequireProject(ctx context.Context, db platform.Querier, workspaceID, projectID platform.ID) error {
	var id string
	err := db.QueryRowContext(ctx, "SELECT id FROM projects WHERE id = $1 AND workspace_id = $2",
		projectID.String(), workspaceID.String()).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return NotFound()
	}
	return err
}

// Projects is the projects a list covers: the `?project=` filter intersected
// with the token's resource limit. The zero value matches nothing.
type Projects struct {
	all  bool
	only []platform.ID
}

// AllProjects is every project of the workspace.
var AllProjects = Projects{all: true}

// OnlyProjects is these projects only. None matches nothing.
func OnlyProjects(ids ...platform.ID) Projects {
	return Projects{only: slices.Clone(ids)}
}

// All is true when the list covers every project of the workspace.
func (p Projects) All() bool { return p.all }

// SQL is " AND column IN ($first, …)", empty for all projects and
// " AND 1 = 0" for none. Bind Args after the parameters before $first.
func (p Projects) SQL(column string, first int) string {
	switch {
	case p.all:
		return ""
	case len(p.only) == 0:
		return " AND 1 = 0"
	}
	params := make([]string, len(p.only))
	for index := range p.only {
		params[index] = fmt.Sprintf("$%d", first+index)
	}
	return " AND " + column + " IN (" + strings.Join(params, ", ") + ")"
}

// Params is how many parameters SQL takes.
func (p Projects) Params() int {
	if p.all {
		return 0
	}
	return len(p.only)
}

// Args are the values SQL binds.
func (p Projects) Args() []any {
	if p.all {
		return nil
	}
	args := make([]any, len(p.only))
	for index, id := range p.only {
		args[index] = id.String()
	}
	return args
}

// Contains reports whether the project is in the list.
func (p Projects) Contains(id platform.ID) bool {
	return p.all || slices.Contains(p.only, id)
}

// VisibleProjects is the projects the member sees: all of them, or the
// token's limit.
func (m *Member) VisibleProjects() Projects {
	if m.Limit == nil {
		return AllProjects
	}
	return OnlyProjects(m.Limit.Projects...)
}

// RequireVisible is for a lookup by id: 404 when the token's limit hides the
// project, the same as a project in another workspace.
func (m *Member) RequireVisible(projectID platform.ID) error {
	if m.Limit != nil && !slices.Contains(m.Limit.Projects, projectID) {
		return NotFound()
	}
	return nil
}

// RequireProjectForCreate is for the project_id of a create body: 404 unless
// the project is in the workspace, 403 resource_not_allowed when the token's
// limit leaves it out.
func (m *Member) RequireProjectForCreate(ctx context.Context, db platform.Querier, projectID platform.ID) error {
	if err := RequireProject(ctx, db, m.WorkspaceID, projectID); err != nil {
		return err
	}
	if m.Limit != nil && !slices.Contains(m.Limit.Projects, projectID) {
		return ResourceNotAllowed()
	}
	return nil
}

// RequireUnlimited is for workspace-wide routes: 403 resource_not_allowed for
// a token with any limit.
func (m *Member) RequireUnlimited() error {
	if m.Limit != nil {
		return ResourceNotAllowed()
	}
	return nil
}

// Audit writes an audit row scoped to the member's workspace. A failure is
// logged, not returned. resourceID may be nil.
func Audit(ctx context.Context, db platform.Querier, member *Member, action, resourceType string, resourceID *platform.ID, now platform.TimestampMillis) {
	var resource any
	if resourceID != nil {
		resource = resourceID.String()
	}
	audit(ctx, db, member, action, resourceType, resource, now)
}

// AuditText is Audit for a resource whose id is not a platform.ID, such as an
// error app.
func AuditText(ctx context.Context, db platform.Querier, member *Member, action, resourceType, resourceID string, now platform.TimestampMillis) {
	audit(ctx, db, member, action, resourceType, resourceID, now)
}

func audit(ctx context.Context, db platform.Querier, member *Member, action, resourceType string, resource any, now platform.TimestampMillis) {
	_, err := db.ExecContext(ctx,
		"INSERT INTO audit_events (id, workspace_id, actor_id, action, resource_type, resource_id, metadata_json, occurred_at) "+
			"VALUES ($1, $2, $3, $4, $5, $6, '{}', $7)",
		platform.NewID().String(), member.WorkspaceID.String(), member.User.ID.String(), action, resourceType, resource, now.Millis())
	if err != nil {
		slog.Warn("writing an audit event failed", "error", err, "action", action)
	}
}

// InsertAudit writes an audit row without a workspace, for instance-level and
// CLI actions. actorID and resourceID may be nil.
func InsertAudit(ctx context.Context, db platform.Querier, actorID *platform.ID, action, resourceType string, resourceID *string, now platform.TimestampMillis) error {
	var actor, resource any
	if actorID != nil {
		actor = actorID.String()
	}
	if resourceID != nil {
		resource = *resourceID
	}
	_, err := db.ExecContext(ctx,
		"INSERT INTO audit_events (id, actor_id, action, resource_type, resource_id, metadata_json, occurred_at) "+
			"VALUES ($1, $2, $3, $4, $5, '{}', $6)",
		platform.NewID().String(), actor, action, resourceType, resource, now.Millis())
	return err
}

// LockWorkspace serializes writers of one workspace on Postgres. SQLite's
// BEGIN IMMEDIATE already does.
func LockWorkspace(ctx context.Context, tx *platform.Tx, workspaceID platform.ID) error {
	if tx.Backend() != platform.Postgres {
		return nil
	}
	var id string
	err := tx.QueryRowContext(ctx, "SELECT id FROM workspaces WHERE id = $1 FOR UPDATE", workspaceID.String()).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}
