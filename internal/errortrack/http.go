package errortrack

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/coollabsio/owlee/internal/accounts"
	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/quota"
	"github.com/coollabsio/owlee/internal/telemetry"
)

// Dashboard routes of error tracking. Each is scoped to the member's
// workspace, and to the apps a token's resource limit reaches.

// visible is the apps this request may see. Resolve it once per request.
func (h *handlers) visible(ctx context.Context, member *app.Member) (visibleApps, error) {
	return resolveVisible(ctx, h.a.DB, member.WorkspaceID, member.Limit)
}

// requireVisibleApp is for routes that change an app by id: 404 when the
// token's limit hides it.
func (h *handlers) requireVisibleApp(ctx context.Context, member *app.Member, id string) error {
	if member.Limit == nil {
		return nil
	}
	found, err := getApp(ctx, h.a.DB, member.WorkspaceID, id)
	if err != nil {
		return err
	}
	visible, err := h.visible(ctx, member)
	if err != nil {
		return err
	}
	return visible.require(found.ID)
}

// requireVisibleIssue is for routes that change an issue by id or short id:
// 404 when the token's limit hides it.
func (h *handlers) requireVisibleIssue(ctx context.Context, member *app.Member, id string) error {
	if member.Limit == nil {
		return nil
	}
	issue, err := getIssue(ctx, h.a.DB, member.WorkspaceID, id)
	if err != nil {
		return err
	}
	visible, err := h.visible(ctx, member)
	if err != nil {
		return err
	}
	return visible.require(issue.AppID)
}

type appView struct {
	ID              string             `json:"id"`
	ProjectID       platform.ID        `json:"projectId"`
	Name            string             `json:"name"`
	Slug            string             `json:"slug"`
	Platform        string             `json:"platform"`
	PublicKey       string             `json:"publicKey"`
	DSN             string             `json:"dsn"`
	CreatedAt       string             `json:"createdAt"`
	DailyQuota      int64              `json:"dailyQuota"`
	QuotaOverride   *int64             `json:"quotaOverride"`
	UsedToday       int64              `json:"usedToday"`
	QuotaExceeded   bool               `json:"quotaExceeded"`
	ResetsAt        string             `json:"resetsAt"`
	IssueCount      int64              `json:"issueCount"`
	EventCount      int64              `json:"eventCount"`
	LastEventAt     *string            `json:"lastEventAt"`
	Intake          app.IntakeCounts   `json:"intake"`
	AllowedDomains  []string           `json:"allowedDomains"`
	InboundFilters  []inboundFilter    `json:"inboundFilters"`
	FilterOptions   []filterInfo       `json:"filterOptions"`
	SpikeProtection bool               `json:"spikeProtection"`
	SpikeLimit      int64              `json:"spikeLimit"`
	UsedThisHour    int64              `json:"usedThisHour"`
	AcceptCheckIns  bool               `json:"acceptCheckIns"`
	Replays         replaySettingsView `json:"replays"`
}

type replaySettingsView struct {
	Enabled     bool  `json:"enabled"`
	DailyBytes  int64 `json:"dailyBytes"`
	HourlyLimit int64 `json:"hourlyLimit"`
	TodayBytes  int64 `json:"todayBytes"`
	HourReplays int64 `json:"hourReplays"`
	// Compressed bytes of every stored segment of the app.
	TotalBytes int64 `json:"totalBytes"`
}

func (h *handlers) listApps(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	filter, err := app.QueryProject(app.QueryOf(r))
	if err != nil {
		return err
	}
	project, err := filter.Requested(ctx, h.a.DB, member.WorkspaceID)
	if err != nil {
		return err
	}
	visible, err := h.visible(ctx, member)
	if err != nil {
		return err
	}
	apps, err := listApps(ctx, h.a.DB, member.WorkspaceID, project)
	if err != nil {
		return err
	}
	views := []*appView{}
	for _, found := range apps {
		if !visible.allows(found.ID) {
			continue
		}
		view, err := h.appView(ctx, found)
		if err != nil {
			return err
		}
		views = append(views, view)
	}
	app.WriteJSON(w, http.StatusOK, views)
	return nil
}

func (h *handlers) createApp(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	var body struct {
		_         struct{}    `body:"NewApp"`
		Name      string      `json:"name"`
		Platform  string      `json:"platform,omitempty"`
		ProjectID platform.ID `json:"project_id"`
	}
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	if err := member.RequireProjectForCreate(ctx, h.a.DB, body.ProjectID); err != nil {
		return err
	}
	created, err := createApp(ctx, h.a.DB, body.ProjectID, body.Name, body.Platform)
	if err != nil {
		return err
	}
	app.AuditText(ctx, h.a.DB, member, "error_app.created", "error_app", created.ID, platform.Now())
	return h.writeApp(w, r, created)
}

func (h *handlers) getApp(w http.ResponseWriter, r *http.Request) error {
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	found, err := h.loadApp(r.Context(), member, r.PathValue("id"))
	if err != nil {
		return err
	}
	return h.writeApp(w, r, found)
}

// loadApp is the app when it is in the member's workspace and the token's
// limit reaches it, else 404.
func (h *handlers) loadApp(ctx context.Context, member *app.Member, id string) (*errorApp, error) {
	found, err := getApp(ctx, h.a.DB, member.WorkspaceID, id)
	if err != nil {
		return nil, err
	}
	visible, err := h.visible(ctx, member)
	if err != nil {
		return nil, err
	}
	return found, visible.require(found.ID)
}

func (h *handlers) setAppQuota(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	var body struct {
		_          struct{} `body:"QuotaBody"`
		DailyQuota *int64   `json:"daily_quota"`
	}
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	if body.DailyQuota != nil && (*body.DailyQuota < 1 || *body.DailyQuota > 100_000_000) {
		return app.Field("daily_quota", "Use a daily cap from 1 to 100000000, or leave it empty to inherit.")
	}
	id := r.PathValue("id")
	if err := h.requireVisibleApp(ctx, member, id); err != nil {
		return err
	}
	updated, err := setDailyQuota(ctx, h.a.DB, member.WorkspaceID, id, body.DailyQuota)
	if err != nil {
		return err
	}
	app.AuditText(ctx, h.a.DB, member, "error_app.quota_updated", "error_app", updated.ID, platform.Now())
	return h.writeApp(w, r, updated)
}

const maxAllowedDomains = 50

func (h *handlers) setAppProtection(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	var body struct {
		_               struct{} `body:"ProtectionBody"`
		AllowedDomains  []string `json:"allowedDomains"`
		InboundFilters  []string `json:"inboundFilters"`
		SpikeProtection bool     `json:"spikeProtection"`
		AcceptCheckIns  *bool    `json:"acceptCheckIns"`
	}
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	domains, err := parseDomains(body.AllowedDomains)
	if err != nil {
		return err
	}
	var filters []inboundFilter
	for _, raw := range body.InboundFilters {
		filter, known := filterFromID(raw)
		if !known {
			return app.Field("inbound_filters", "Unknown inbound filter.")
		}
		if !slices.Contains(filters, filter) {
			filters = append(filters, filter)
		}
	}
	id := r.PathValue("id")
	if err := h.requireVisibleApp(ctx, member, id); err != nil {
		return err
	}
	updated, err := setProtection(ctx, h.a.DB, member.WorkspaceID, id, domains, filters, body.SpikeProtection, body.AcceptCheckIns)
	if err != nil {
		return err
	}
	app.AuditText(ctx, h.a.DB, member, "error_app.protection_updated", "error_app", updated.ID, platform.Now())
	return h.writeApp(w, r, updated)
}

// parseDomains cuts URLs to their host, so a pasted
// `https://shop.example.com/path` is stored as `shop.example.com`.
func parseDomains(raw []string) ([]string, error) {
	domains := []string{}
	for _, entry := range raw {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		host := "*"
		if entry != "*" {
			bare := entry
			if _, rest, found := strings.Cut(entry, "://"); found {
				bare = rest
			}
			if end := strings.IndexAny(bare, "/?#"); end >= 0 {
				bare = bare[:end]
			}
			cleaned, message := accounts.CleanHost(bare)
			if message != "" {
				return nil, app.Field("allowed_domains", message)
			}
			host = cleaned
		}
		if !slices.Contains(domains, host) {
			domains = append(domains, host)
		}
	}
	if len(domains) > maxAllowedDomains {
		return nil, app.Field("allowed_domains", "Use at most 50 allowed domains.")
	}
	return domains, nil
}

func (h *handlers) updateApp(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	var body struct {
		_        struct{} `body:"AppUpdate"`
		Name     string   `json:"name"`
		Platform *string  `json:"platform"`
	}
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	id := r.PathValue("id")
	if err := h.requireVisibleApp(ctx, member, id); err != nil {
		return err
	}
	updated, err := updateApp(ctx, h.a.DB, member.WorkspaceID, id, body.Name, body.Platform)
	if err != nil {
		return err
	}
	app.AuditText(ctx, h.a.DB, member, "error_app.updated", "error_app", updated.ID, platform.Now())
	return h.writeApp(w, r, updated)
}

// rotateAppKey gives the app a new DSN key. The old DSN is rejected from the
// next request on.
func (h *handlers) rotateAppKey(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	id := r.PathValue("id")
	if err := h.requireVisibleApp(ctx, member, id); err != nil {
		return err
	}
	rotated, err := rotatePublicKey(ctx, h.a.DB, member.WorkspaceID, id)
	if err != nil {
		return err
	}
	app.AuditText(ctx, h.a.DB, member, "error_app.key_rotated", "error_app", rotated.ID, platform.Now())
	return h.writeApp(w, r, rotated)
}

func (h *handlers) deleteApp(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	id := r.PathValue("id")
	if err := h.requireVisibleApp(ctx, member, id); err != nil {
		return err
	}
	if err := deleteApp(ctx, h.a.DB, member.WorkspaceID, id); err != nil {
		return err
	}
	app.AuditText(ctx, h.a.DB, member, "error_app.deleted", "error_app", id, platform.Now())
	app.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (h *handlers) writeApp(w http.ResponseWriter, r *http.Request, found *errorApp) error {
	view, err := h.appView(r.Context(), found)
	if err != nil {
		return err
	}
	app.WriteJSON(w, http.StatusOK, view)
	return nil
}

func (h *handlers) appView(ctx context.Context, found *errorApp) (*appView, error) {
	db := h.a.DB
	global, err := quota.ErrorQuota(ctx, db)
	if err != nil {
		return nil, err
	}
	dailyQuota := quota.Effective(global, found.DailyQuota)
	usedToday, err := quota.Used(ctx, db, quota.Error, found.ID)
	if err != nil {
		return nil, err
	}
	activity, err := loadAppActivity(ctx, db, found.ID)
	if err != nil {
		return nil, err
	}
	hour := quota.CurrentHour()
	usedThisHour, err := quota.HourUsed(ctx, db, found.ID, hour)
	if err != nil {
		return nil, err
	}
	sum, sumSquares, err := quota.HourBaseline(ctx, db, found.ID, hour)
	if err != nil {
		return nil, err
	}
	usage, err := loadReplayUsage(ctx, db, found.ID)
	if err != nil {
		return nil, err
	}
	return &appView{
		ID:              found.ID,
		ProjectID:       found.ProjectID,
		Name:            found.Name,
		Slug:            found.Slug,
		Platform:        found.Platform,
		PublicKey:       found.PublicKey,
		DSN:             buildDSN(h.a.Config.PublicOrigin, found.PublicKey, found.ID),
		CreatedAt:       found.CreatedAt,
		DailyQuota:      dailyQuota,
		QuotaOverride:   found.DailyQuota,
		UsedToday:       usedToday,
		QuotaExceeded:   usedToday >= dailyQuota,
		ResetsAt:        quota.ResetsAt(),
		IssueCount:      activity.issueCount,
		EventCount:      activity.eventCount,
		LastEventAt:     activity.lastEventAt,
		Intake:          h.a.ErrorIntake.Get(found.ID),
		AllowedDomains:  found.AllowedDomains,
		InboundFilters:  found.InboundFilters,
		FilterOptions:   allFilters,
		SpikeProtection: found.SpikeProtection,
		SpikeLimit:      quota.SpikeLimit(sum, sumSquares, dailyQuota),
		UsedThisHour:    usedThisHour,
		AcceptCheckIns:  found.AcceptCheckIns,
		Replays: replaySettingsView{
			Enabled:     found.ReplaysEnabled,
			DailyBytes:  found.ReplayDailyBytes,
			HourlyLimit: found.ReplayHourlyLimit,
			TodayBytes:  usage.todayBytes,
			HourReplays: usage.hourReplays,
			TotalBytes:  usage.totalBytes,
		},
	}, nil
}

type issueFeed struct {
	Issues       []issueRow  `json:"issues"`
	Environments []string    `json:"environments"`
	Counts       issueCounts `json:"counts"`
	NextCursor   *string     `json:"nextCursor"`
}

// The largest page of issues one request returns.
const issuePageSize = 50

type issueDetail struct {
	issueRow
	Latest        any     `json:"latest"`
	FirstEventID  *string `json:"firstEventId"`
	LatestEventID *string `json:"latestEventId"`
	// Every environment in the issue's app, so the filter keeps its options while filtered.
	Environments     []string   `json:"environments"`
	Histogram        []int64    `json:"histogram"`
	Tags             []tagGroup `json:"tags"`
	ReplayEventCount int64      `json:"replayEventCount"`
}

func (h *handlers) listIssues(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	// Query<IssueFilter>, Query<ProjectFilter>, then Query<PageParams>.
	query := app.QueryOf(r)
	var status, appID, search, environment, since, sort, order string
	err = query.Decode(
		app.StringField("status", &status),
		app.StringField("app_id", &appID),
		app.StringField("q", &search),
		app.StringField("environment", &environment),
		app.StringField("since", &since),
		app.StringField("sort", &sort),
		app.StringField("order", &order),
	)
	if err != nil {
		return err
	}
	projectFilter, err := app.QueryProject(query)
	if err != nil {
		return err
	}
	paging, err := app.ParsePaging(query, issuePageSize)
	if err != nil {
		return err
	}
	project, err := projectFilter.Requested(ctx, h.a.DB, member.WorkspaceID)
	if err != nil {
		return err
	}
	projectID := ""
	if project != nil {
		projectID = project.String()
	}
	switch status {
	case "", "all":
		status = ""
	case "unresolved", "resolved", "ignored":
	default:
		return app.BadRequest("Status filter must be unresolved, resolved, ignored, or all")
	}
	visible, err := h.visible(ctx, member)
	if err != nil {
		return err
	}
	environments, err := listEnvironments(ctx, h.a.DB, member.WorkspaceID, visible, projectID, appID)
	if err != nil {
		return err
	}
	page, err := listIssues(ctx, h.a.DB, &issueQuery{
		workspaceID: member.WorkspaceID,
		visible:     visible,
		projectID:   projectID,
		appID:       appID,
		status:      status,
		search:      search,
		environment: environment,
		since:       since,
		sort:        sort,
		order:       order,
	}, paging)
	if err != nil {
		return err
	}
	app.WriteJSON(w, http.StatusOK, issueFeed{page.issues, environments, page.counts, page.nextCursor})
	return nil
}

// detailFilter decodes the detail page's Query<DetailFilter>, `?range=&environment=&q=`.
func detailFilter(query app.Query) (eventFilter, error) {
	var filter eventFilter
	err := query.Decode(
		app.StringField("range", &filter.timeRange),
		app.StringField("environment", &filter.environment),
		app.StringField("q", &filter.search),
	)
	if filter.timeRange == "" {
		filter.timeRange = "14d"
	}
	return filter, err
}

// loadIssue is the issue when it is in the member's workspace and the token's
// limit reaches its app, else 404.
func (h *handlers) loadIssue(ctx context.Context, member *app.Member, id string) (*issueRow, visibleApps, error) {
	issue, err := getIssue(ctx, h.a.DB, member.WorkspaceID, id)
	if err != nil {
		return nil, visibleApps{}, err
	}
	visible, err := h.visible(ctx, member)
	if err != nil {
		return nil, visibleApps{}, err
	}
	return issue, visible, visible.require(issue.AppID)
}

func (h *handlers) getIssue(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	filter, err := detailFilter(app.QueryOf(r))
	if err != nil {
		return err
	}
	issue, visible, err := h.loadIssue(ctx, member, r.PathValue("id"))
	if err != nil {
		return err
	}
	analytics, err := loadIssueAnalytics(ctx, h.a.DB, issue.ID, filter.timeRange, filter.environment, filter.search)
	if err != nil {
		return err
	}
	firstEventID, latestEventID, err := edgeEventIDs(ctx, h.a.DB, issue.ID)
	if err != nil {
		return err
	}
	environments, err := listEnvironments(ctx, h.a.DB, member.WorkspaceID, visible, "", issue.AppID)
	if err != nil {
		return err
	}
	replayEventCount, err := issueReplayEventCount(ctx, h.a.DB, issue.ID)
	if err != nil {
		return err
	}
	var latest any
	if analytics.latestPayload != nil {
		latest, err = h.eventWithReplay(ctx, member, issue.AppID, analytics.latestReplayID, analytics.latestTraceID, *analytics.latestPayload)
		if err != nil {
			return err
		}
	}
	issue.PeriodEventCount = analytics.periodEvents
	issue.UserCount = analytics.users
	app.WriteJSON(w, http.StatusOK, issueDetail{
		issueRow:         *issue,
		Latest:           latest,
		FirstEventID:     firstEventID,
		LatestEventID:    latestEventID,
		Environments:     environments,
		Histogram:        analytics.histogram,
		Tags:             analytics.tags,
		ReplayEventCount: replayEventCount,
	})
	return nil
}

// The largest page of an issue's events one request returns.
const eventPageSize = 50

type eventPage struct {
	Items      []eventSummary `json:"items"`
	NextCursor *string        `json:"nextCursor"`
}

// issueEvents lists an issue's events, newest first, under the detail page's filters.
func (h *handlers) issueEvents(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	query := app.QueryOf(r)
	filter, err := detailFilter(query)
	if err != nil {
		return err
	}
	paging, err := app.ParsePaging(query, eventPageSize)
	if err != nil {
		return err
	}
	issue, _, err := h.loadIssue(ctx, member, r.PathValue("id"))
	if err != nil {
		return err
	}
	events, err := issueEvents(ctx, h.a.DB, issue.ID, filter, paging)
	if err != nil {
		return err
	}
	app.WriteJSON(w, http.StatusOK, eventPage{events.Items, events.NextCursor})
	return nil
}

// eventNeighbors names the events next to one event, under the detail page's
// filters, so Older and Newer reach every event and not only the loaded page.
func (h *handlers) eventNeighbors(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	filter, err := detailFilter(app.QueryOf(r))
	if err != nil {
		return err
	}
	issue, _, err := h.loadIssue(ctx, member, r.PathValue("id"))
	if err != nil {
		return err
	}
	older, newer, err := eventNeighbors(ctx, h.a.DB, issue.ID, r.PathValue("event_id"), filter)
	if err != nil {
		return err
	}
	app.WriteJSON(w, http.StatusOK, struct {
		OlderID *string `json:"olderId"`
		NewerID *string `json:"newerId"`
	}{older, newer})
	return nil
}

// Each id is a bind value of one statement, so a body of the size the route
// allows could otherwise carry tens of thousands of them.
const maxBulkIssues = 500

func (h *handlers) bulkUpdate(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	var body struct {
		_      struct{} `body:"BulkBody"`
		IDs    []string `json:"ids"`
		Status string   `json:"status"`
	}
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	if len(body.IDs) > maxBulkIssues {
		return app.Field("ids", fmt.Sprintf("Select at most %d issues.", maxBulkIssues))
	}
	visible, err := h.visible(ctx, member)
	if err != nil {
		return err
	}
	updated, err := updateManyStatus(ctx, h.a.DB, member.WorkspaceID, visible, body.IDs, body.Status)
	if err != nil {
		return err
	}
	// One row for the request, not one for each issue.
	if updated > 0 {
		app.Audit(ctx, h.a.DB, member, "error_issue.bulk_updated", "error_issue", nil, platform.Now())
	}
	app.WriteJSON(w, http.StatusOK, map[string]any{"updated": updated})
	return nil
}

func (h *handlers) bulkDelete(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	var body struct {
		_   struct{} `body:"BulkDeleteBody"`
		IDs []string `json:"ids"`
	}
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	if len(body.IDs) > maxBulkIssues {
		return app.Field("ids", fmt.Sprintf("Select at most %d issues.", maxBulkIssues))
	}
	visible, err := h.visible(ctx, member)
	if err != nil {
		return err
	}
	deleted, err := deleteIssues(ctx, h.a.DB, member.WorkspaceID, visible, body.IDs)
	if err != nil {
		return err
	}
	if deleted > 0 {
		app.Audit(ctx, h.a.DB, member, "error_issue.bulk_deleted", "error_issue", nil, platform.Now())
	}
	app.WriteJSON(w, http.StatusOK, map[string]any{"deleted": deleted})
	return nil
}

func (h *handlers) deleteIssue(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	visible, err := h.visible(ctx, member)
	if err != nil {
		return err
	}
	id := r.PathValue("id")
	deleted, err := deleteIssues(ctx, h.a.DB, member.WorkspaceID, visible, []string{id})
	if err != nil {
		return err
	}
	if deleted == 0 {
		return app.NotFound()
	}
	app.AuditText(ctx, h.a.DB, member, "error_issue.deleted", "error_issue", id, platform.Now())
	app.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (h *handlers) updateIssue(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	var body struct {
		_      struct{} `body:"StatusBody"`
		Status string   `json:"status"`
	}
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	id := r.PathValue("id")
	if err := h.requireVisibleIssue(ctx, member, id); err != nil {
		return err
	}
	issue, err := updateIssueStatus(ctx, h.a.DB, member.WorkspaceID, id, body.Status)
	if err != nil {
		return err
	}
	app.AuditText(ctx, h.a.DB, member, "error_issue.updated", "error_issue", id, platform.Now())
	app.WriteJSON(w, http.StatusOK, issue)
	return nil
}

func (h *handlers) getEvent(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	visible, err := h.visible(ctx, member)
	if err != nil {
		return err
	}
	event, err := getEvent(ctx, h.a.DB, member.WorkspaceID, visible, r.PathValue("id"))
	if err != nil {
		return err
	}
	body, err := h.eventWithReplay(ctx, member, event.appID, event.replayID, event.traceID, event.payload)
	if err != nil {
		return err
	}
	app.WriteJSON(w, http.StatusOK, body)
	return nil
}

// eventWithReplay is the normalized event with `replay`, the linked replay
// when it exists in the same app, else null, and `traceSpans`, whether a
// source the member sees has spans of the event's trace.
func (h *handlers) eventWithReplay(ctx context.Context, member *app.Member, appID string, replayID, traceID *string, payload string) (map[string]any, error) {
	var replay any
	if replayID != nil {
		startedMs, found, err := startedMsOf(ctx, h.a.DB, appID, *replayID)
		if err != nil {
			return nil, err
		}
		if found {
			replay = map[string]any{"id": *replayID, "startedMs": startedMs}
		}
	}
	raw, _ := decodeValue([]byte(payload))
	body := normalizeEvent(raw).sorted()
	body["replay"] = replay
	traceSpans := false
	if traceID != nil {
		var err error
		if traceSpans, err = telemetry.TraceHasSpans(ctx, h.a.DB, member.WorkspaceID, member.VisibleProjects(), *traceID); err != nil {
			return nil, err
		}
	}
	body["traceSpans"] = traceSpans
	return body, nil
}

// exportUserEvents returns everything the workspace's apps stored for one
// error-tracking user, found by the id, email, username, or IP address the
// SDK sent. Editors only: payloads hold personal data.
func (h *handlers) exportUserEvents(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	query, err := privacyQuery(r)
	if err != nil {
		return err
	}
	if err := member.RequireUnlimited(); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	user, key, err := h.privacyKey(query)
	if err != nil {
		return err
	}
	events, err := eventsForUser(ctx, h.a.DB, member.WorkspaceID, key)
	if err != nil {
		return err
	}
	replays, err := replaysForUser(ctx, h.a.DB, member.WorkspaceID, key)
	if err != nil {
		return err
	}
	// The events and replays go through toValue, so every object in the body
	// prints with sorted keys.
	app.WriteJSON(w, http.StatusOK, map[string]any{"user": user, "events": toValue(events), "replays": toValue(replays)})
	return nil
}

func (h *handlers) deleteUserEvents(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	query, err := privacyQuery(r)
	if err != nil {
		return err
	}
	if err := member.RequireUnlimited(); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	_, key, err := h.privacyKey(query)
	if err != nil {
		return err
	}
	deleted, err := deleteEventsForUser(ctx, h.a.DB, member.WorkspaceID, key)
	if err != nil {
		return err
	}
	if err := deleteReplaysForUser(ctx, h.a.DB, member.WorkspaceID, key); err != nil {
		return err
	}
	// No resource id: the user's id, email or address is personal data.
	app.Audit(ctx, h.a.DB, member, "privacy.error_user_deleted", "error_user", nil, platform.Now())
	app.WriteJSON(w, http.StatusOK, map[string]any{"deleted": deleted})
	return nil
}

// privacyQuery decodes Query<PrivacyQuery>, the `?user=` of the privacy routes.
func privacyQuery(r *http.Request) (string, error) {
	var user string
	return user, app.QueryOf(r).Decode(app.StringField("user", &user))
}

// privacyKey is the trimmed `?user=` and its keyed hash.
func (h *handlers) privacyKey(query string) (user, key string, err error) {
	user = strings.TrimSpace(query)
	if user == "" {
		return "", "", app.Field("user", "Enter a user id, email, username, or IP address.")
	}
	return user, hashUserKey(h.a.Config.AppKey, user), nil
}
