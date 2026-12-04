package ops

import (
	"context"
	"database/sql"
	"net/http"
	"time"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/quota"
	"github.com/coollabsio/owlee/internal/status"
)

// The dashboard is one request and a fixed set of statements, scoped to the
// member's workspace and optionally one project in it. Uptime and latency
// come from `monitor_daily_stats` for the current unix day. Visitors,
// pageviews, and clicks come from the insight daily rollups: the last seven
// midnights against the seven before. A down monitor's "since" is its open
// automatic incident. A degraded monitor has no incident, so "since" is the
// first unhealthy check after the last success.

const (
	rangeDays = 7
	daySecs   = 86_400
)

// Every statement binds the workspace as $1 and the project, or ” for all,
// as $2, and joins the owning project as `pr`.
const dashboardScope = "pr.workspace_id = $1 AND ($2 = '' OR pr.id = $2)"

type dashboardFilter struct {
	workspaceID platform.ID
	projectID   *platform.ID
	workspace   string
	project     string
}

func (s *dashboardFilter) args(extra ...any) []any {
	return append([]any{s.workspace, s.project}, extra...)
}

type dashboard struct {
	Monitors  dashboardMonitors  `json:"monitors"`
	Incidents dashboardIncidents `json:"incidents"`
	Pages     []dashboardPage    `json:"pages"`
	Errors    dashboardErrors    `json:"errors"`
	Analytics dashboardAnalytics `json:"analytics"`
	QuotaHits []quotaNotice      `json:"quota_hits"`
}

type dashboardMonitors struct {
	Up           int64            `json:"up"`
	Down         int64            `json:"down"`
	Degraded     int64            `json:"degraded"`
	Pending      int64            `json:"pending"`
	Paused       int64            `json:"paused"`
	UptimeToday  *serdeFloat      `json:"uptime_today"`
	AvgLatencyMs *int64           `json:"avg_latency_ms"`
	Failing      []failingMonitor `json:"failing"`
}

type failingMonitor struct {
	ID           string                    `json:"id"`
	Name         string                    `json:"name"`
	URL          string                    `json:"url"`
	State        string                    `json:"state"`
	Since        *platform.TimestampMillis `json:"since"`
	UptimeToday  *serdeFloat               `json:"uptime_today"`
	AvgLatencyMs *int64                    `json:"avg_latency_ms"`
}

type dashboardIncidents struct {
	Open  int64          `json:"open"`
	Items []incidentItem `json:"items"`
}

type incidentItem struct {
	ID        string                   `json:"id"`
	Title     string                   `json:"title"`
	Status    string                   `json:"status"`
	Impact    string                   `json:"impact"`
	StartedAt platform.TimestampMillis `json:"started_at"`
}

type dashboardPage struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Slug      string `json:"slug"`
	Published bool   `json:"published"`
	Banner    string `json:"banner"`
}

type dashboardErrors struct {
	Apps       int64       `json:"apps"`
	Unresolved int64       `json:"unresolved"`
	New24h     int64       `json:"new_24h"`
	Events24h  []int64     `json:"events_24h"`
	Issues     []issueItem `json:"issues"`
}

type issueItem struct {
	ID         string  `json:"id"`
	ShortID    *string `json:"short_id"`
	Title      string  `json:"title"`
	AppName    string  `json:"app_name"`
	Level      string  `json:"level"`
	EventCount int64   `json:"event_count"`
	LastSeen   string  `json:"last_seen"`
}

type dashboardAnalytics struct {
	Sites             int64         `json:"sites"`
	Links             int64         `json:"links"`
	Days              int64         `json:"days"`
	Visitors          int64         `json:"visitors"`
	Pageviews         int64         `json:"pageviews"`
	PreviousVisitors  int64         `json:"previous_visitors"`
	PreviousPageviews int64         `json:"previous_pageviews"`
	Clicks            int64         `json:"clicks"`
	PreviousClicks    int64         `json:"previous_clicks"`
	TopSites          []siteTraffic `json:"top_sites"`
}

type quotaNotice struct {
	Kind     string `json:"kind"`
	ID       string `json:"id"`
	Name     string `json:"name"`
	Used     int64  `json:"used"`
	Quota    int64  `json:"quota"`
	ResetsAt string `json:"resets_at"`
}

type siteTraffic struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Domain    string `json:"domain"`
	Visitors  int64  `json:"visitors"`
	Pageviews int64  `json:"pageviews"`
}

func showDashboard(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		member, err := a.RequireMember(r)
		if err != nil {
			return err
		}
		projectFilter, err := app.QueryProject(app.QueryOf(r))
		if err != nil {
			return err
		}
		// One project or all: the statements below bind a single project.
		// Tokens never reach this route, and a limited one could not use it.
		if err := member.RequireUnlimited(); err != nil {
			return err
		}
		project, err := projectFilter.Requested(r.Context(), a.DB, member.WorkspaceID)
		if err != nil {
			return err
		}
		filter := &dashboardFilter{workspaceID: member.WorkspaceID, projectID: project, workspace: member.WorkspaceID.String()}
		if project != nil {
			filter.project = project.String()
		}
		ctx, db := r.Context(), a.DB
		var result dashboard
		if result.Monitors, err = dashboardMonitorSummary(ctx, db, filter, platform.Now()); err != nil {
			return err
		}
		if result.Incidents, err = dashboardIncidentSummary(ctx, db, filter); err != nil {
			return err
		}
		if result.Pages, err = dashboardPages(ctx, db, filter); err != nil {
			return err
		}
		if result.Errors, err = dashboardErrorSummary(ctx, db, filter); err != nil {
			return err
		}
		if result.Analytics, err = dashboardAnalyticsSummary(ctx, db, filter); err != nil {
			return err
		}
		if result.QuotaHits, err = quotaNotices(ctx, db, filter); err != nil {
			return err
		}
		app.WriteJSON(w, http.StatusOK, result)
		return nil
	}
}

func quotaNotices(ctx context.Context, db *platform.Database, filter *dashboardFilter) ([]quotaNotice, error) {
	resetsAt := quota.ResetsAt()
	hits, err := quota.Hits(ctx, db, filter.workspaceID, filter.projectID)
	if err != nil {
		return nil, err
	}
	notices := make([]quotaNotice, 0, len(hits))
	for _, hit := range hits {
		notices = append(notices, quotaNotice{Kind: hit.Kind, ID: hit.ID, Name: hit.Name, Used: hit.Used, Quota: hit.Quota, ResetsAt: resetsAt})
	}
	return notices, nil
}

// queryRows runs query and calls scan for each row.
func queryRows(ctx context.Context, db *platform.Database, query string, args []any, scan func(*sql.Rows) error) error {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func dashboardMonitorSummary(ctx context.Context, db *platform.Database, filter *dashboardFilter, now platform.TimestampMillis) (dashboardMonitors, error) {
	summary := dashboardMonitors{Failing: []failingMonitor{}}
	err := queryRows(ctx, db,
		"SELECT m.state, CAST(m.active AS BIGINT) AS active, CAST(COUNT(*) AS BIGINT) AS n "+
			"FROM monitors m JOIN projects pr ON pr.id = m.project_id "+
			"WHERE "+dashboardScope+" GROUP BY m.state, m.active",
		filter.args(), func(rows *sql.Rows) error {
			var state string
			var active, n int64
			if err := rows.Scan(&state, &active, &n); err != nil {
				return err
			}
			if active == 0 {
				summary.Paused += n
				return nil
			}
			switch state {
			case "up":
				summary.Up += n
			case "down":
				summary.Down += n
			case "degraded":
				summary.Degraded += n
			case "pending":
				summary.Pending += n
			}
			return nil
		})
	if err != nil {
		return summary, err
	}

	today := now.UnixDay()
	var success, degraded, failure, latencySum, latencyCount int64
	err = db.QueryRowContext(ctx,
		"SELECT CAST(COALESCE(SUM(d.success), 0) AS BIGINT) AS success, "+
			"CAST(COALESCE(SUM(d.degraded), 0) AS BIGINT) AS degraded, "+
			"CAST(COALESCE(SUM(d.failure), 0) AS BIGINT) AS failure, "+
			"CAST(COALESCE(SUM(d.latency_sum), 0) AS BIGINT) AS latency_sum, "+
			"CAST(COALESCE(SUM(d.latency_count), 0) AS BIGINT) AS latency_count "+
			"FROM monitor_daily_stats d "+
			"JOIN monitors m ON m.id = d.monitor_id "+
			"JOIN projects pr ON pr.id = m.project_id "+
			"WHERE d.day = $3 AND "+dashboardScope,
		filter.args(today)...).Scan(&success, &degraded, &failure, &latencySum, &latencyCount)
	if err != nil {
		return summary, err
	}
	summary.UptimeToday = ratio(success+degraded, failure)
	summary.AvgLatencyMs = average(latencySum, latencyCount)

	err = queryRows(ctx, db,
		"WITH failing AS ( "+
			"SELECT m.id, m.name, m.url, m.state FROM monitors m "+
			"JOIN projects pr ON pr.id = m.project_id "+
			"WHERE m.active = 1 AND m.state IN ('down', 'degraded') AND "+dashboardScope+" "+
			"), "+
			"needs_streak AS ( "+
			"SELECT f.id FROM failing f "+
			"WHERE f.state != 'down' "+
			"OR NOT EXISTS ( "+
			"SELECT 1 FROM incidents i "+
			"WHERE i.monitor_id = f.id AND i.auto = 1 AND i.status != 'resolved' "+
			") "+
			"), "+
			"last_ok AS ( "+
			"SELECT c.monitor_id, MAX(c.checked_at) AS at "+
			"FROM check_results c "+
			"INNER JOIN needs_streak n ON n.id = c.monitor_id "+
			"WHERE c.status = 'success' "+
			"GROUP BY c.monitor_id "+
			"), "+
			"streak AS ( "+
			"SELECT c.monitor_id, MIN(c.checked_at) AS at "+
			"FROM check_results c "+
			"INNER JOIN needs_streak n ON n.id = c.monitor_id "+
			"LEFT JOIN last_ok o ON o.monitor_id = c.monitor_id "+
			"WHERE c.status IN ('failure', 'degraded') "+
			"AND c.checked_at > COALESCE(o.at, 0) "+
			"GROUP BY c.monitor_id "+
			"), "+
			"open_inc AS ( "+
			"SELECT monitor_id, MAX(started_at) AS at FROM incidents "+
			"WHERE auto = 1 AND status != 'resolved' AND monitor_id IS NOT NULL "+
			"GROUP BY monitor_id "+
			"), "+
			"day_stats AS ( "+
			"SELECT monitor_id, "+
			"CAST(SUM(success) AS BIGINT) AS success, "+
			"CAST(SUM(degraded) AS BIGINT) AS degraded, "+
			"CAST(SUM(failure) AS BIGINT) AS failure, "+
			"CAST(SUM(latency_sum) AS BIGINT) AS latency_sum, "+
			"CAST(SUM(latency_count) AS BIGINT) AS latency_count "+
			"FROM monitor_daily_stats WHERE day = $3 "+
			"GROUP BY monitor_id "+
			") "+
			"SELECT f.id, f.name, f.url, f.state, "+
			"CASE WHEN f.state = 'down' THEN COALESCE(i.at, s.at) ELSE s.at END AS since_ms, "+
			"CAST(COALESCE(t.success, 0) AS BIGINT) AS success, "+
			"CAST(COALESCE(t.degraded, 0) AS BIGINT) AS degraded, "+
			"CAST(COALESCE(t.failure, 0) AS BIGINT) AS failure, "+
			"CAST(COALESCE(t.latency_sum, 0) AS BIGINT) AS latency_sum, "+
			"CAST(COALESCE(t.latency_count, 0) AS BIGINT) AS latency_count "+
			"FROM failing f "+
			"LEFT JOIN open_inc i ON i.monitor_id = f.id "+
			"LEFT JOIN streak s ON s.monitor_id = f.id "+
			"LEFT JOIN day_stats t ON t.monitor_id = f.id "+
			"ORDER BY CASE f.state WHEN 'down' THEN 0 ELSE 1 END, since_ms ASC NULLS LAST "+
			"LIMIT 8",
		filter.args(today), func(rows *sql.Rows) error {
			var item failingMonitor
			var rawURL string
			var since sql.NullInt64
			var success, degraded, failure, latencySum, latencyCount int64
			if err := rows.Scan(&item.ID, &item.Name, &rawURL, &item.State, &since,
				&success, &degraded, &failure, &latencySum, &latencyCount); err != nil {
				return err
			}
			item.URL = status.WithoutSecrets(rawURL)
			if since.Valid && since.Int64 > 0 {
				at := platform.FromMillis(since.Int64)
				item.Since = &at
			}
			item.UptimeToday = ratio(success+degraded, failure)
			item.AvgLatencyMs = average(latencySum, latencyCount)
			summary.Failing = append(summary.Failing, item)
			return nil
		})
	return summary, err
}

func dashboardIncidentSummary(ctx context.Context, db *platform.Database, filter *dashboardFilter) (dashboardIncidents, error) {
	result := dashboardIncidents{Items: []incidentItem{}}
	err := db.QueryRowContext(ctx,
		"SELECT CAST(COUNT(*) AS BIGINT) AS n FROM incidents i "+
			"JOIN projects pr ON pr.id = i.project_id "+
			"WHERE i.status != 'resolved' AND "+dashboardScope,
		filter.args()...).Scan(&result.Open)
	if err != nil {
		return result, err
	}
	err = queryRows(ctx, db,
		"SELECT i.id, i.title, i.status, i.impact, i.started_at FROM incidents i "+
			"JOIN projects pr ON pr.id = i.project_id "+
			"WHERE i.status != 'resolved' AND "+dashboardScope+" ORDER BY i.started_at DESC LIMIT 8",
		filter.args(), func(rows *sql.Rows) error {
			var item incidentItem
			if err := rows.Scan(&item.ID, &item.Title, &item.Status, &item.Impact, &item.StartedAt); err != nil {
				return err
			}
			result.Items = append(result.Items, item)
			return nil
		})
	return result, err
}

type pageAccum struct {
	row     dashboardPage
	states  []status.MonitorState
	impacts []status.IncidentImpact
}

func dashboardPages(ctx context.Context, db *platform.Database, filter *dashboardFilter) ([]dashboardPage, error) {
	var pages []*pageAccum
	find := func(id string) *pageAccum {
		for _, page := range pages {
			if page.row.ID == id {
				return page
			}
		}
		return nil
	}
	err := queryRows(ctx, db,
		"SELECT p.id, p.title, p.slug, CAST(p.published AS BIGINT) AS published, m.state "+
			"FROM status_pages p "+
			"JOIN projects pr ON pr.id = p.project_id "+
			"LEFT JOIN page_components c ON c.page_id = p.id "+
			"LEFT JOIN monitors m ON m.id = c.monitor_id "+
			"WHERE "+dashboardScope+" "+
			"ORDER BY lower(p.title), c.position",
		filter.args(), func(rows *sql.Rows) error {
			var row dashboardPage
			var published int64
			var stateText sql.NullString
			if err := rows.Scan(&row.ID, &row.Title, &row.Slug, &published, &stateText); err != nil {
				return err
			}
			state, known := status.ParseMonitorState(stateText.String)
			if page := find(row.ID); page != nil {
				if known {
					page.states = append(page.states, state)
				}
				return nil
			}
			row.Published = published != 0
			page := &pageAccum{row: row}
			if known {
				page.states = append(page.states, state)
			}
			pages = append(pages, page)
			return nil
		})
	if err != nil {
		return nil, err
	}

	// Any project's incident may name a page, so only the workspace bounds this.
	err = queryRows(ctx, db,
		"SELECT i.page_id, i.impact FROM incidents i "+
			"JOIN projects pr ON pr.id = i.project_id "+
			"WHERE i.status != 'resolved' AND i.page_id IS NOT NULL AND pr.workspace_id = $1",
		[]any{filter.workspace}, func(rows *sql.Rows) error {
			var pageID, impactText string
			if err := rows.Scan(&pageID, &impactText); err != nil {
				return err
			}
			impact, known := status.ParseIncidentImpact(impactText)
			if page := find(pageID); known && page != nil {
				page.impacts = append(page.impacts, impact)
			}
			return nil
		})
	if err != nil {
		return nil, err
	}

	result := make([]dashboardPage, 0, len(pages))
	for _, page := range pages {
		page.row.Banner = status.PageBanner(page.states, page.impacts)
		result = append(result, page.row)
	}
	return result, nil
}

// Error apps joined as `a` with their project as `pr`.
const (
	appsJoin      = "error_apps a JOIN projects pr ON pr.id = a.project_id"
	issueAppsJoin = "error_apps a ON a.id = i.app_id JOIN projects pr ON pr.id = a.project_id"
	eventAppsJoin = "error_apps a ON a.id = e.app_id JOIN projects pr ON pr.id = a.project_id"
)

func dashboardErrorSummary(ctx context.Context, db *platform.Database, filter *dashboardFilter) (dashboardErrors, error) {
	result := dashboardErrors{Issues: []issueItem{}}
	start := trendStart(time.Now().UTC())
	cutoff := start.Format("2006-01-02T15:04:05.000Z")
	err := db.QueryRowContext(ctx,
		"SELECT "+
			"(SELECT CAST(COUNT(*) AS BIGINT) FROM "+appsJoin+" WHERE "+dashboardScope+") AS apps, "+
			"(SELECT CAST(COUNT(*) AS BIGINT) FROM issues i JOIN "+issueAppsJoin+" "+
			"WHERE i.status = 'unresolved' AND "+dashboardScope+") AS unresolved, "+
			"(SELECT CAST(COUNT(*) AS BIGINT) FROM issues i JOIN "+issueAppsJoin+" "+
			"WHERE i.status = 'unresolved' AND i.first_seen >= $3 AND "+dashboardScope+") AS new_24h",
		filter.args(cutoff)...).Scan(&result.Apps, &result.Unresolved, &result.New24h)
	if err != nil {
		return result, err
	}

	err = queryRows(ctx, db,
		"SELECT i.id, i.short_id, i.title, i.level, i.event_count, i.last_seen, "+
			"a.name AS app_name "+
			"FROM issues i JOIN "+issueAppsJoin+" "+
			"WHERE i.status = 'unresolved' AND "+dashboardScope+" "+
			"ORDER BY i.last_seen DESC "+
			"LIMIT 5",
		filter.args(), func(rows *sql.Rows) error {
			var item issueItem
			var shortID sql.NullString
			if err := rows.Scan(&item.ID, &shortID, &item.Title, &item.Level, &item.EventCount, &item.LastSeen, &item.AppName); err != nil {
				return err
			}
			if shortID.Valid {
				item.ShortID = &shortID.String
			}
			result.Issues = append(result.Issues, item)
			return nil
		})
	if err != nil {
		return result, err
	}

	byHour := map[string]int64{}
	err = queryRows(ctx, db,
		"SELECT substr(e.timestamp, 1, 13) AS bucket, CAST(COUNT(*) AS BIGINT) AS n "+
			"FROM events e JOIN "+eventAppsJoin+" "+
			"WHERE e.timestamp >= $3 AND "+dashboardScope+" "+
			"GROUP BY substr(e.timestamp, 1, 13)",
		filter.args(cutoff), func(rows *sql.Rows) error {
			var bucket string
			var n int64
			if err := rows.Scan(&bucket, &n); err != nil {
				return err
			}
			byHour[bucket] = n
			return nil
		})
	if err != nil {
		return result, err
	}
	result.Events24h = make([]int64, 0, 24)
	for index := range 24 {
		hour := start.Add(time.Duration(index) * time.Hour).Format("2006-01-02T15")
		result.Events24h = append(result.Events24h, byHour[hour])
	}
	return result, nil
}

// Sites and links of the scope, joined as `s` and `l` with their project as `pr`.
const (
	sitesJoin      = "insight_sites s JOIN projects pr ON pr.id = s.project_id"
	linksJoin      = "insight_links l JOIN projects pr ON pr.id = l.project_id"
	dailySitesJoin = "insight_sites s ON s.id = d.site_id JOIN projects pr ON pr.id = s.project_id"
	dailyLinksJoin = "insight_links l ON l.id = d.link_id JOIN projects pr ON pr.id = l.project_id"
)

func dashboardAnalyticsSummary(ctx context.Context, db *platform.Database, filter *dashboardFilter) (dashboardAnalytics, error) {
	result := dashboardAnalytics{Days: rangeDays, TopSites: []siteTraffic{}}
	now := time.Now().Unix()
	today := now - floorMod(now, daySecs)
	currentFrom := today - (rangeDays-1)*daySecs
	previousFrom := today - (rangeDays*2-1)*daySecs
	err := db.QueryRowContext(ctx,
		"SELECT "+
			"(SELECT CAST(COUNT(*) AS BIGINT) FROM "+sitesJoin+" WHERE "+dashboardScope+") AS sites, "+
			"(SELECT CAST(COUNT(*) AS BIGINT) FROM "+linksJoin+" WHERE "+dashboardScope+") AS links",
		filter.args()...).Scan(&result.Sites, &result.Links)
	if err != nil {
		return result, err
	}
	err = db.QueryRowContext(ctx,
		"SELECT "+
			"CAST(COALESCE(SUM(CASE WHEN d.day >= $3 THEN d.pageviews ELSE 0 END), 0) AS BIGINT) AS pageviews, "+
			"CAST(COALESCE(SUM(CASE WHEN d.day >= $3 THEN d.visitors ELSE 0 END), 0) AS BIGINT) AS visitors, "+
			"CAST(COALESCE(SUM(CASE WHEN d.day < $3 THEN d.pageviews ELSE 0 END), 0) AS BIGINT) AS previous_pageviews, "+
			"CAST(COALESCE(SUM(CASE WHEN d.day < $3 THEN d.visitors ELSE 0 END), 0) AS BIGINT) AS previous_visitors "+
			"FROM insight_daily d JOIN "+dailySitesJoin+" "+
			"WHERE d.day >= $4 AND d.day <= $5 AND "+dashboardScope,
		filter.args(currentFrom, previousFrom, today)...).Scan(&result.Pageviews, &result.Visitors, &result.PreviousPageviews, &result.PreviousVisitors)
	if err != nil {
		return result, err
	}
	err = db.QueryRowContext(ctx,
		"SELECT "+
			"CAST(COALESCE(SUM(CASE WHEN d.day >= $3 THEN d.clicks ELSE 0 END), 0) AS BIGINT) AS clicks, "+
			"CAST(COALESCE(SUM(CASE WHEN d.day < $3 THEN d.clicks ELSE 0 END), 0) AS BIGINT) AS previous_clicks "+
			"FROM insight_link_daily d JOIN "+dailyLinksJoin+" "+
			"WHERE d.day >= $4 AND d.day <= $5 AND "+dashboardScope,
		filter.args(currentFrom, previousFrom, today)...).Scan(&result.Clicks, &result.PreviousClicks)
	if err != nil {
		return result, err
	}
	err = queryRows(ctx, db,
		"SELECT s.id, s.name, s.domain, "+
			"CAST(COALESCE(SUM(d.pageviews), 0) AS BIGINT) AS pageviews, "+
			"CAST(COALESCE(SUM(d.visitors), 0) AS BIGINT) AS visitors "+
			"FROM "+sitesJoin+" "+
			"LEFT JOIN insight_daily d ON d.site_id = s.id AND d.day >= $3 AND d.day <= $4 "+
			"WHERE "+dashboardScope+" "+
			"GROUP BY s.id, s.name, s.domain "+
			"ORDER BY pageviews DESC, s.name "+
			"LIMIT 5",
		filter.args(currentFrom, today), func(rows *sql.Rows) error {
			var site siteTraffic
			if err := rows.Scan(&site.ID, &site.Name, &site.Domain, &site.Pageviews, &site.Visitors); err != nil {
				return err
			}
			result.TopSites = append(result.TopSites, site)
			return nil
		})
	return result, err
}

// trendStart is the top of the hour 23 hours ago, the first of 24 buckets.
func trendStart(now time.Time) time.Time {
	return now.Add(-23 * time.Hour).Truncate(time.Hour)
}

func ratio(up, down int64) *serdeFloat {
	total := up + down
	if total == 0 {
		return nil
	}
	value := serdeFloat(float64(up) / float64(total))
	return &value
}

func average(sum, count int64) *int64 {
	if count <= 0 {
		return nil
	}
	value := sum / count
	return &value
}

func floorMod(a, b int64) int64 {
	return a - floorDiv(a, b)*b
}
