package insights

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/coollabsio/owlee/internal/accounts"
	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/quota"
)

// obj prints with sorted keys.
type obj = map[string]any

var siteSections = []string{"pageviews", "visitors", "path", "referrer", "country", "browser", "os", "device"}

var linkSections = []string{"clicks", "visitors", "referrer", "country", "browser", "os", "device"}

func sectionsJSON(keys []string) string {
	data, _ := json.Marshal(keys)
	return string(data)
}

const defaultColor = "#4f46e5"

type siteBody struct {
	Name   string  `json:"name"`
	Domain string  `json:"domain"`
	Color  *string `json:"color"`
}

type createSite struct {
	_         struct{} `body:"Create"`
	ProjectID string   `json:"project_id"`
	siteBody
}

type publicBody struct {
	Enabled   bool     `json:"enabled"`
	Slug      string   `json:"slug"`
	Threshold int64    `json:"threshold"`
	Sections  []string `json:"sections"`
}

type quotaBody struct {
	DailyQuota *int64 `json:"daily_quota"`
}

// siteColumns: every site query selects these, binding $1 to the start of
// the last 24 hours. The subqueries run per site on the (site_id, timestamp)
// index, so the list stays one statement.
const siteColumns = "s.id, s.project_id, s.public_id, s.name, s.domain, s.color, s.public_slug, " +
	"s.public_enabled, s.public_threshold, s.public_sections, s.created_at, s.daily_quota, " +
	"s.accept_without_origin, s.posthog_error_app_id, s.posthog_log_source_id, " +
	"(SELECT wp.workspace_id FROM projects wp WHERE wp.id = s.project_id) AS workspace_id, " +
	"(SELECT MAX(e.timestamp) FROM insight_events e WHERE e.site_id = s.id) AS last_event_at, " +
	"(SELECT CAST(COUNT(DISTINCT e.session_id) AS BIGINT) FROM insight_events e " +
	"WHERE e.site_id = s.id AND e.timestamp >= $1 AND e.event_type <> 'performance') AS visitors_24h, " +
	"(SELECT CAST(COUNT(*) AS BIGINT) FROM insight_events e " +
	"WHERE e.site_id = s.id AND e.timestamp >= $1 AND e.event_type = 'pageview') AS pageviews_24h"

type siteRow struct {
	id, projectID, publicID, name, domain, color, publicSlug string
	publicEnabled, publicThreshold                           int64
	publicSections                                           string
	createdAt                                                int64
	dailyQuota                                               *int64
	acceptWithoutOrigin                                      int64
	posthogErrorAppID                                        *string
	posthogLogSourceID                                       *string
	workspaceID                                              string
	lastEventAt                                              *int64
	visitors24h, pageviews24h                                int64
}

func scanSite(rows interface{ Scan(...any) error }) (siteRow, error) {
	var row siteRow
	err := rows.Scan(&row.id, &row.projectID, &row.publicID, &row.name, &row.domain, &row.color, &row.publicSlug,
		&row.publicEnabled, &row.publicThreshold, &row.publicSections, &row.createdAt, &row.dailyQuota,
		&row.acceptWithoutOrigin, &row.posthogErrorAppID, &row.posthogLogSourceID, &row.workspaceID, &row.lastEventAt, &row.visitors24h, &row.pageviews24h)
	return row, err
}

func (s *service) listSites(w http.ResponseWriter, r *http.Request) error {
	member, err := s.a.RequireMember(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	projects, err := app.ProjectsOf(r, s.a.DB, member)
	if err != nil {
		return err
	}
	query := "SELECT " + siteColumns + " FROM insight_sites s JOIN projects p ON p.id = s.project_id " +
		"WHERE p.workspace_id = $2" + projects.SQL("s.project_id", 3) + " ORDER BY s.created_at"
	args := append([]any{nowSecs() - 86_400, member.WorkspaceID.String()}, projects.Args()...)
	rows, err := s.a.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	var sites []siteRow
	for rows.Next() {
		site, err := scanSite(rows)
		if err != nil {
			rows.Close()
			return err
		}
		sites = append(sites, site)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	out := []any{}
	for _, site := range sites {
		value, err := s.siteJSON(ctx, site)
		if err != nil {
			return err
		}
		out = append(out, value)
	}
	app.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (s *service) createSite(w http.ResponseWriter, r *http.Request) error {
	member, err := s.a.RequireMember(r)
	if err != nil {
		return err
	}
	var body createSite
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	ctx := r.Context()
	projectID, err := owningProject(ctx, s.a.DB, member, body.ProjectID)
	if err != nil {
		return err
	}
	id := platform.NewID().String()
	publicID := publicToken()
	name, domain, color, err := validSite(body.siteBody)
	if err != nil {
		return err
	}
	suffix := id[len(id)-6:]
	slug, message := cleanPublicSlug(slugify(name) + "-" + suffix)
	if message != "" {
		slug = "site-" + suffix
	}
	if _, err := s.a.DB.ExecContext(ctx,
		"INSERT INTO insight_sites (id, project_id, public_id, name, domain, color, public_slug, public_sections, created_at) "+
			"VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)",
		id, projectID.String(), publicID, name, domain, color, slug, sectionsJSON(siteSections), nowSecs()); err != nil {
		return mapDB(err)
	}
	if err := accounts.EnsureDomain(ctx, s.a.DB, member.WorkspaceID.String(), domain); err != nil {
		return err
	}
	app.AuditText(ctx, s.a.DB, member, "site.created", "site", id, platform.Now())
	site, err := s.fetchSite(ctx, member.WorkspaceID, id)
	if err != nil {
		return err
	}
	app.WriteJSON(w, http.StatusCreated, site)
	return nil
}

func validSite(body siteBody) (name, domain, color string, err error) {
	if name, err = fieldOf("name")(cleanName(body.Name)); err != nil {
		return
	}
	if domain, err = fieldOf("domain")(accounts.CleanHost(body.Domain)); err != nil {
		return
	}
	color = defaultColor
	if body.Color != nil {
		color, err = fieldOf("color")(cleanColor(*body.Color))
	}
	return
}

func (s *service) getSite(w http.ResponseWriter, r *http.Request) error {
	member, err := s.a.RequireMember(r)
	if err != nil {
		return err
	}
	id := r.PathValue("id")
	if err := requireSite(r.Context(), s.a.DB, member, id); err != nil {
		return err
	}
	return s.writeSite(w, r, member.WorkspaceID, id)
}

func (s *service) writeSite(w http.ResponseWriter, r *http.Request, workspaceID platform.ID, id string) error {
	site, err := s.fetchSite(r.Context(), workspaceID, id)
	if err != nil {
		return err
	}
	app.WriteJSON(w, http.StatusOK, site)
	return nil
}

func (s *service) updateSite(w http.ResponseWriter, r *http.Request) error {
	member, err := s.a.RequireMember(r)
	if err != nil {
		return err
	}
	var body siteBody
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	ctx := r.Context()
	id := r.PathValue("id")
	if err := requireSite(ctx, s.a.DB, member, id); err != nil {
		return err
	}
	name, domain, color, err := validSite(body)
	if err != nil {
		return err
	}
	// The domain is the origin allow-list of the site, so a new one changes
	// who can send data.
	var current string
	if err := s.a.DB.QueryRowContext(ctx, "SELECT domain FROM insight_sites WHERE id = $1", id).Scan(&current); err != nil {
		return err
	}
	if domain != current {
		if err := member.RequireAccess(app.ProductInsights, app.AccessAdmin); err != nil {
			return err
		}
	}
	result, err := s.a.DB.ExecContext(ctx,
		"UPDATE insight_sites SET name = $1, domain = $2, color = $3 WHERE id = $4",
		name, domain, color, id)
	if err := changedOne(result, mapDB(err)); err != nil {
		return err
	}
	if err := accounts.EnsureDomain(ctx, s.a.DB, member.WorkspaceID.String(), domain); err != nil {
		return err
	}
	app.AuditText(ctx, s.a.DB, member, "site.updated", "site", id, platform.Now())
	return s.writeSite(w, r, member.WorkspaceID, id)
}

func (s *service) deleteSite(w http.ResponseWriter, r *http.Request) error {
	return s.deleteOwned(w, r, requireSite, "DELETE FROM insight_sites WHERE id = $1", "site.deleted", "site")
}

// deleteOwned deletes the row of the path id after require finds it in the workspace.
func (s *service) deleteOwned(w http.ResponseWriter, r *http.Request, require requireFunc, query, action, resourceType string) error {
	member, err := s.a.RequireMember(r)
	if err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	ctx := r.Context()
	id := r.PathValue("id")
	if err := require(ctx, s.a.DB, member, id); err != nil {
		return err
	}
	result, err := s.a.DB.ExecContext(ctx, query, id)
	if err := changedOne(result, err); err != nil {
		return err
	}
	app.AuditText(ctx, s.a.DB, member, action, resourceType, id, platform.Now())
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *service) resetSite(w http.ResponseWriter, r *http.Request) error {
	member, err := s.a.RequireMember(r)
	if err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	ctx := r.Context()
	id := r.PathValue("id")
	if err := requireSite(ctx, s.a.DB, member, id); err != nil {
		return err
	}
	for _, query := range []string{
		"DELETE FROM insight_events WHERE site_id = $1",
		"DELETE FROM insight_visits WHERE site_id = $1",
		"DELETE FROM insight_daily WHERE site_id = $1",
		"DELETE FROM insight_dimension_daily WHERE site_id = $1",
		"DELETE FROM insight_site_sessions WHERE site_id = $1",
	} {
		if _, err := s.a.DB.ExecContext(ctx, query, id); err != nil {
			return err
		}
	}
	app.AuditText(ctx, s.a.DB, member, "site.analytics_reset", "site", id, platform.Now())
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *service) updateSitePublic(w http.ResponseWriter, r *http.Request) error {
	return s.updatePublic(w, r, requireSite,
		"UPDATE insight_sites SET public_enabled = $1, public_slug = $2, public_threshold = $3, public_sections = $4 WHERE id = $5",
		siteSections, s.writeSite, "site.public_updated", "site")
}

func (s *service) updatePublic(w http.ResponseWriter, r *http.Request, require requireFunc, query string, allowed []string,
	write func(http.ResponseWriter, *http.Request, platform.ID, string) error, action, resourceType string) error {
	member, err := s.a.RequireMember(r)
	if err != nil {
		return err
	}
	var body publicBody
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	ctx := r.Context()
	id := r.PathValue("id")
	if err := require(ctx, s.a.DB, member, id); err != nil {
		return err
	}
	if body.Threshold < 0 || body.Threshold > 100_000 {
		return app.Field("threshold", "Threshold must be between 0 and 100000.")
	}
	for _, section := range body.Sections {
		if !contains(allowed, section) {
			return app.Field("sections", "Unknown section.")
		}
	}
	slug, err := fieldOf("slug")(cleanPublicSlug(body.Slug))
	if err != nil {
		return err
	}
	sections := body.Sections
	if sections == nil {
		sections = []string{}
	}
	result, err := s.a.DB.ExecContext(ctx, query, platform.Bit(body.Enabled), slug, body.Threshold, sectionsJSON(sections), id)
	if err := changedOne(result, mapDB(err)); err != nil {
		return err
	}
	app.AuditText(ctx, s.a.DB, member, action, resourceType, id, platform.Now())
	return write(w, r, member.WorkspaceID, id)
}

func (s *service) setSiteQuota(w http.ResponseWriter, r *http.Request) error {
	member, err := s.a.RequireMember(r)
	if err != nil {
		return err
	}
	var body quotaBody
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	ctx := r.Context()
	id := r.PathValue("id")
	if err := requireSite(ctx, s.a.DB, member, id); err != nil {
		return err
	}
	if body.DailyQuota != nil && (*body.DailyQuota < 1 || *body.DailyQuota > 100_000_000) {
		return app.Field("daily_quota", "Use a daily cap from 1 to 100000000, or leave it empty to inherit.")
	}
	result, err := s.a.DB.ExecContext(ctx,
		"UPDATE insight_sites SET daily_quota = $1 WHERE id = $2 "+
			"AND project_id IN (SELECT id FROM projects WHERE workspace_id = $3)",
		body.DailyQuota, id, member.WorkspaceID.String())
	if err := changedOne(result, err); err != nil {
		return err
	}
	app.AuditText(ctx, s.a.DB, member, "site.quota_updated", "site", id, platform.Now())
	return s.writeSite(w, r, member.WorkspaceID, id)
}

type originBody struct {
	AcceptWithoutOrigin bool `json:"accept_without_origin"`
}

func (s *service) setSiteOrigin(w http.ResponseWriter, r *http.Request) error {
	member, err := s.a.RequireMember(r)
	if err != nil {
		return err
	}
	var body originBody
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	ctx := r.Context()
	id := r.PathValue("id")
	if err := requireSite(ctx, s.a.DB, member, id); err != nil {
		return err
	}
	result, err := s.a.DB.ExecContext(ctx,
		"UPDATE insight_sites SET accept_without_origin = $1 WHERE id = $2 "+
			"AND project_id IN (SELECT id FROM projects WHERE workspace_id = $3)",
		platform.Bit(body.AcceptWithoutOrigin), id, member.WorkspaceID.String())
	if err := changedOne(result, err); err != nil {
		return err
	}
	app.AuditText(ctx, s.a.DB, member, "site.origin_updated", "site", id, platform.Now())
	return s.writeSite(w, r, member.WorkspaceID, id)
}

type posthogErrorsBody struct {
	PosthogErrorAppID *string `json:"posthog_error_app_id"`
}

// setSitePosthogErrors names the error app that takes the `$exception` events
// of the site's PostHog SDKs, or none.
func (s *service) setSitePosthogErrors(w http.ResponseWriter, r *http.Request) error {
	member, err := s.a.RequireMember(r)
	if err != nil {
		return err
	}
	var body posthogErrorsBody
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	ctx := r.Context()
	id := r.PathValue("id")
	if err := requireSite(ctx, s.a.DB, member, id); err != nil {
		return err
	}
	if body.PosthogErrorAppID != nil {
		if err := requireErrorApp(ctx, s.a.DB, member, *body.PosthogErrorAppID); err != nil {
			return err
		}
	}
	result, err := s.a.DB.ExecContext(ctx,
		"UPDATE insight_sites SET posthog_error_app_id = $1 WHERE id = $2 "+
			"AND project_id IN (SELECT id FROM projects WHERE workspace_id = $3)",
		body.PosthogErrorAppID, id, member.WorkspaceID.String())
	if err := changedOne(result, err); err != nil {
		return err
	}
	app.AuditText(ctx, s.a.DB, member, "site.posthog_errors_updated", "site", id, platform.Now())
	return s.writeSite(w, r, member.WorkspaceID, id)
}

type posthogLogsBody struct {
	PosthogLogSourceID *string `json:"posthog_log_source_id"`
}

// setSitePosthogLogs names the telemetry source that stores the logs PostHog
// SDKs send with the site's public id, or none. The source must be live, in
// the workspace, and in a project the member sees.
func (s *service) setSitePosthogLogs(w http.ResponseWriter, r *http.Request) error {
	member, err := s.a.RequireMember(r)
	if err != nil {
		return err
	}
	var body posthogLogsBody
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	ctx := r.Context()
	id := r.PathValue("id")
	if err := requireSite(ctx, s.a.DB, member, id); err != nil {
		return err
	}
	if body.PosthogLogSourceID != nil {
		if err := requireOwned(ctx, s.a.DB, "SELECT t.project_id FROM telemetry_sources t JOIN projects p ON p.id = t.project_id "+
			"WHERE t.id = $1 AND p.workspace_id = $2 AND t.deleted_at IS NULL", member, *body.PosthogLogSourceID); err != nil {
			return err
		}
	}
	result, err := s.a.DB.ExecContext(ctx,
		"UPDATE insight_sites SET posthog_log_source_id = $1 WHERE id = $2 "+
			"AND project_id IN (SELECT id FROM projects WHERE workspace_id = $3)",
		body.PosthogLogSourceID, id, member.WorkspaceID.String())
	if err := changedOne(result, err); err != nil {
		return err
	}
	app.AuditText(ctx, s.a.DB, member, "site.posthog_logs_updated", "site", id, platform.Now())
	return s.writeSite(w, r, member.WorkspaceID, id)
}

func (s *service) fetchSite(ctx context.Context, workspaceID platform.ID, id string) (obj, error) {
	site, err := scanSite(s.a.DB.QueryRowContext(ctx, "SELECT "+siteColumns+" FROM insight_sites s WHERE s.id = $2 "+
		"AND s.project_id IN (SELECT id FROM projects WHERE workspace_id = $3)",
		nowSecs()-86_400, id, workspaceID.String()))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, app.NotFound()
	}
	if err != nil {
		return nil, err
	}
	return s.siteJSON(ctx, site)
}

func (s *service) siteJSON(ctx context.Context, site siteRow) (obj, error) {
	db := s.a.DB
	verified, err := accounts.Covered(ctx, db, site.workspaceID, site.domain)
	if err != nil {
		return nil, err
	}
	global, err := quota.AnalyticsQuota(ctx, db)
	if err != nil {
		return nil, err
	}
	daily := quota.Effective(global, site.dailyQuota)
	used, err := quota.Used(ctx, db, quota.Analytics, site.id)
	if err != nil {
		return nil, err
	}
	origin := strings.TrimRight(s.a.Config.PublicOrigin, "/")
	return obj{
		"id":                    site.id,
		"project_id":            site.projectID,
		"public_id":             site.publicID,
		"name":                  site.name,
		"domain":                site.domain,
		"color":                 site.color,
		"public_slug":           site.publicSlug,
		"public_enabled":        site.publicEnabled != 0,
		"public_threshold":      site.publicThreshold,
		"public_sections":       parseSections(site.publicSections),
		"created_at":            site.createdAt,
		"verified":              verified,
		"tracker_url":           origin + "/data.js",
		"posthog_host":          origin + "/api/posthog",
		"accept_without_origin": site.acceptWithoutOrigin != 0,
		"posthog_error_app_id":  site.posthogErrorAppID,
		"posthog_log_source_id": site.posthogLogSourceID,
		"last_event_at":         site.lastEventAt,
		"visitors_24h":          site.visitors24h,
		"pageviews_24h":         site.pageviews24h,
		"ingest_open":           verified || s.development(),
		"intake":                intakeJSON(s.a.AnalyticsIntake.Get(site.id)),
		"daily_quota":           daily,
		"quota_override":        site.dailyQuota,
		"used_today":            used,
		"quota_exceeded":        used >= daily,
		"resets_at":             quota.ResetsAt(),
	}, nil
}

// intakeJSON has the keys of IntakeCounts sorted, as json! prints a struct it holds.
func intakeJSON(counts app.IntakeCounts) obj {
	var last any
	if counts.LastDrop != nil {
		last = obj{"at": counts.LastDrop.At, "reason": counts.LastDrop.Reason}
	}
	return obj{"stored": counts.Stored, "dropped": counts.Dropped, "last_drop": last}
}

// parseSections reads a stored sections list. Text that is not a list of strings is empty.
func parseSections(text string) []string {
	var sections []string
	if json.Unmarshal([]byte(text), &sections) != nil || sections == nil {
		return []string{}
	}
	return sections
}

func (s *service) development() bool { return s.a.Config.Environment == platform.Development }

type requireFunc func(ctx context.Context, db platform.Querier, member *app.Member, id string) error

// requireSite is 404 unless the site is in the workspace and the token's limit
// shows its project.
func requireSite(ctx context.Context, db platform.Querier, member *app.Member, id string) error {
	return requireOwned(ctx, db, "SELECT s.project_id FROM insight_sites s JOIN projects p ON p.id = s.project_id "+
		"WHERE s.id = $1 AND p.workspace_id = $2", member, id)
}

// requireErrorApp is 404 unless the error app is in the workspace and the
// token's limit shows it, by its project or by the app itself, as the errors
// API shows apps.
func requireErrorApp(ctx context.Context, db platform.Querier, member *app.Member, id string) error {
	var projectID platform.ID
	err := db.QueryRowContext(ctx, "SELECT a.project_id FROM error_apps a JOIN projects p ON p.id = a.project_id "+
		"WHERE a.id = $1 AND p.workspace_id = $2", id, member.WorkspaceID.String()).Scan(&projectID)
	if errors.Is(err, sql.ErrNoRows) {
		return app.NotFound()
	}
	if err != nil {
		return err
	}
	if member.Limit != nil && !slices.Contains(member.Limit.ErrorApps, id) && !slices.Contains(member.Limit.Projects, projectID) {
		return app.NotFound()
	}
	return nil
}

// requireLink is 404 unless the link is in the workspace and the token's limit
// shows its project.
func requireLink(ctx context.Context, db platform.Querier, member *app.Member, id string) error {
	return requireOwned(ctx, db, "SELECT l.project_id FROM insight_links l JOIN projects p ON p.id = l.project_id "+
		"WHERE l.id = $1 AND p.workspace_id = $2", member, id)
}

// requireOwned is 404 unless query finds the project of id in the member's
// workspace and the member sees that project.
func requireOwned(ctx context.Context, db platform.Querier, query string, member *app.Member, id string) error {
	var projectID platform.ID
	err := db.QueryRowContext(ctx, query, id, member.WorkspaceID.String()).Scan(&projectID)
	if errors.Is(err, sql.ErrNoRows) {
		return app.NotFound()
	}
	if err != nil {
		return err
	}
	return member.RequireVisible(projectID)
}

// requireLinkHost: a host belongs to its site's project. A host without a site
// is workspace-wide, so a token with a limit gets 403 on it.
func requireLinkHost(ctx context.Context, db platform.Querier, member *app.Member, id string) error {
	var siteProject platform.NullID
	err := db.QueryRowContext(ctx, "SELECT s.project_id FROM insight_link_hosts h LEFT JOIN insight_sites s ON s.id = h.site_id "+
		"WHERE h.id = $1 AND h.workspace_id = $2", id, member.WorkspaceID.String()).Scan(&siteProject)
	if errors.Is(err, sql.ErrNoRows) {
		return app.NotFound()
	}
	if err != nil {
		return err
	}
	if !siteProject.Valid {
		return member.RequireUnlimited()
	}
	return member.RequireVisible(siteProject.ID)
}

// requireHostLinksVisible: the links on a host can be in other projects than
// the host's site. A change to the host or its deletion acts on them too, so a
// token with a limit gets 403 when a link on the host is in a project that the
// limit leaves out.
func requireHostLinksVisible(ctx context.Context, db platform.Querier, member *app.Member, id string) error {
	if member.Limit == nil {
		return nil
	}
	projects := member.VisibleProjects()
	var hidden int64
	err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM insight_links WHERE host_id = $1 "+
		"AND project_id NOT IN (SELECT id FROM projects WHERE 1 = 1"+projects.SQL("id", 2)+")",
		append([]any{id}, projects.Args()...)...).Scan(&hidden)
	if err != nil {
		return err
	}
	if hidden > 0 {
		return app.ResourceNotAllowed()
	}
	return nil
}

// requireHostSite checks the site_id a link host is created or updated with.
// No site makes the host workspace-wide.
func requireHostSite(ctx context.Context, db platform.Querier, member *app.Member, siteID *string) error {
	if siteID == nil {
		return member.RequireUnlimited()
	}
	return requireSite(ctx, db, member, *siteID)
}

// requireCoveredHost: a link can move to or start on a host only after a
// verified domain covers it.
func requireCoveredHost(ctx context.Context, db platform.Querier, workspaceID platform.ID, id string) error {
	var hostname string
	err := db.QueryRowContext(ctx, "SELECT hostname FROM insight_link_hosts WHERE id = $1 AND workspace_id = $2",
		id, workspaceID.String()).Scan(&hostname)
	if errors.Is(err, sql.ErrNoRows) {
		return app.NotFound()
	}
	if err != nil {
		return err
	}
	covered, err := accounts.Covered(ctx, db, workspaceID.String(), hostname)
	if err != nil {
		return err
	}
	if !covered {
		return app.Field("host_id", "Verify a domain that covers this hostname before you add links to it.")
	}
	return nil
}

func requireDomain(ctx context.Context, db platform.Querier, workspaceID platform.ID, id string) error {
	return requireRow(ctx, db, "SELECT id FROM domains WHERE id = $1 AND workspace_id = $2", workspaceID, id)
}

func requireRow(ctx context.Context, db platform.Querier, query string, workspaceID platform.ID, id string) error {
	var found string
	err := db.QueryRowContext(ctx, query, id, workspaceID.String()).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return app.NotFound()
	}
	return err
}

// owningProject parses the project_id of a create body, which must name a
// project in the workspace that the token's limit lists.
func owningProject(ctx context.Context, db platform.Querier, member *app.Member, raw string) (platform.ID, error) {
	projectID, err := platform.ParseID(raw)
	if err != nil {
		return platform.ID{}, app.NotFound()
	}
	return projectID, member.RequireProjectForCreate(ctx, db, projectID)
}

// changedOne is 404 when the statement touched no row.
func changedOne(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed == 0 {
		return app.NotFound()
	}
	return nil
}

// fieldOf turns the result of a clean function into a 422 error on the field name.
func fieldOf(name string) func(value, message string) (string, error) {
	return func(value, message string) (string, error) {
		if message != "" {
			return "", app.Field(name, message)
		}
		return value, nil
	}
}

func contains(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

func publicToken() string {
	var out strings.Builder
	out.WriteString("pub_")
	count := 0
	for _, c := range platform.GenerateToken() {
		if count == 20 {
			break
		}
		if isASCIIAlphanumeric(c) {
			out.WriteRune(c)
			count++
		}
	}
	return out.String()
}
