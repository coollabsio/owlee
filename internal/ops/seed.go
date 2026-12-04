package ops

import (
	"context"
	"strconv"

	"github.com/coollabsio/owlee/internal/accounts"
	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/errortrack"
	"github.com/coollabsio/owlee/internal/insights"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/platform/secretbox"
	"github.com/coollabsio/owlee/internal/status"
)

const (
	dayMs  = 86_400_000
	hourMs = 3_600_000
	minMs  = 60_000
)

// Seed creates the demo account, monitors, status page, and incident history.
// It reports false, and changes nothing, when the database already has an
// account. (seed::seed)
func Seed(ctx context.Context, a *app.App) (bool, error) {
	var users int64
	if err := a.DB.QueryRowContext(ctx, "SELECT COUNT(*) AS n FROM users").Scan(&users); err != nil {
		return false, err
	}
	if users > 0 {
		return false, nil
	}
	now := platform.Now()
	hash, err := a.HashPassword(ctx, app.DemoPassword)
	if err != nil {
		return false, app.Internal()
	}
	userID := platform.NewID()
	if _, err := a.DB.ExecContext(ctx,
		"INSERT INTO users (id, email, normalized_email, display_name, password_hash, created_at, updated_at) "+
			"VALUES ($1, $2, $3, $4, $5, $6, $6)",
		userID.String(), app.DemoEmail, app.DemoEmail, "Test User", hash, now.Millis()); err != nil {
		return false, err
	}
	if err := accounts.MarkInitialized(ctx, a.DB, userID, now); err != nil {
		return false, err
	}
	scope, err := demoScope(ctx, a, userID, now)
	if err != nil {
		return false, err
	}

	key := a.Config.AppKey
	origin := trimOrigin(a.Config.PublicOrigin)
	degradedAfter := int64(800)
	api := newDemoMonitor(scope.APIProjectID, "Coolify API",
		"Public API and health endpoint for the Coolify control plane.",
		status.JobHTTP, origin+"/api/health", 10_000, &degradedAfter, 3, status.StateUp, 0, now)
	database := newDemoMonitor(scope.APIProjectID, "PostgreSQL",
		"Primary database accept path. A TCP connect is enough to call it reachable.",
		status.JobTCP, "127.0.0.1:"+strconv.Itoa(int(a.Config.Port)), 5_000, nil, 3, status.StateUp, 0, now)
	worker := newDemoMonitor(scope.WebsiteProjectID, "Webhook worker",
		"Background worker that delivers outbound hooks.",
		status.JobHTTP, "http://127.0.0.1:9/health", 3_000, nil, 2, status.StateDown, 6, now)
	for _, item := range []*demoMonitor{api, database, worker} {
		if err := insertDemoMonitor(ctx, a.DB, key, item); err != nil {
			return false, err
		}
	}

	today := now.UnixDay()
	for _, fill := range []struct {
		monitor *demoMonitor
		pattern dayPattern
	}{{api, healthy}, {database, healthy}, {worker, recentOutage}} {
		if err := fillDays(ctx, a.DB, fill.monitor.id, today, fill.pattern); err != nil {
			return false, err
		}
	}
	for _, fill := range []struct {
		monitor *demoMonitor
		up      bool
	}{{api, true}, {database, true}, {worker, false}} {
		if err := fillRecent(ctx, a.DB, fill.monitor, fill.up); err != nil {
			return false, err
		}
	}

	pageID := platform.NewID()
	if _, err := a.DB.ExecContext(ctx,
		"INSERT INTO status_pages (id, project_id, title, description, slug, published, homepage_url, created_at, updated_at) "+
			"VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)",
		pageID.String(), scope.WebsiteProjectID.String(), "coolLabs", "Status of Coolify and the services behind it.",
		"coollabs", platform.Bit(true), "https://coolify.io", now.Millis(), now.Millis()); err != nil {
		return false, err
	}
	if err := replaceComponents(ctx, a.DB, pageID, []*demoMonitor{api, database, worker}, now); err != nil {
		return false, err
	}

	resolvedAt := now.Millis() - 12*dayMs
	if err := insertHistory(ctx, a.DB, api, pageID, resolvedAt); err != nil {
		return false, err
	}
	if err := insertOpen(ctx, a.DB, worker, pageID, now.Millis()); err != nil {
		return false, err
	}
	if err := insertDemoMaintenance(ctx, a.DB, database, pageID, now.Millis()); err != nil {
		return false, err
	}
	if err := insertDemoChannel(ctx, a.DB, key, scope.WorkspaceID, now); err != nil {
		return false, err
	}
	if err := insights.SeedDemo(ctx, a, scope); err != nil {
		return false, err
	}
	if err := errortrack.SeedDemo(ctx, a, scope); err != nil {
		return false, err
	}
	_ = app.InsertAudit(ctx, a.DB, &userID, "seed.created", "installation", nil, now)
	return true, nil
}

func trimOrigin(origin string) string {
	for len(origin) > 0 && origin[len(origin)-1] == '/' {
		origin = origin[:len(origin)-1]
	}
	return origin
}

// demoScope is the demo workspace and its two projects. Every seed module
// writes into these.
func demoScope(ctx context.Context, a *app.App, userID platform.ID, now platform.TimestampMillis) (app.DemoScope, error) {
	tx, err := a.DB.BeginImmediate(ctx)
	if err != nil {
		return app.DemoScope{}, err
	}
	defer tx.Rollback()
	created, err := accounts.CreateWorkspace(ctx, tx, userID, "coolLabs", "Website", now)
	if err != nil {
		return app.DemoScope{}, err
	}
	apiProjectID := platform.NewID()
	if err := accounts.InsertProject(ctx, tx, apiProjectID, created.WorkspaceID, "API", "#0ea5e9", now); err != nil {
		return app.DemoScope{}, err
	}
	if err := tx.Commit(); err != nil {
		return app.DemoScope{}, err
	}
	return app.DemoScope{WorkspaceID: created.WorkspaceID, WebsiteProjectID: created.ProjectID, APIProjectID: apiProjectID}, nil
}

type demoMonitor struct {
	id                  platform.ID
	projectID           platform.ID
	name                string
	description         string
	jobType             status.JobType
	url                 string
	timeoutMs           int64
	degradedAfterMs     *int64
	failureThreshold    int64
	state               status.MonitorState
	consecutiveFailures int64
	now                 platform.TimestampMillis
}

func newDemoMonitor(projectID platform.ID, name, description string, jobType status.JobType, url string,
	timeoutMs int64, degradedAfterMs *int64, failureThreshold int64, state status.MonitorState,
	consecutiveFailures int64, now platform.TimestampMillis) *demoMonitor {
	return &demoMonitor{
		id: platform.NewID(), projectID: projectID, name: name, description: description, jobType: jobType,
		url: url, timeoutMs: timeoutMs, degradedAfterMs: degradedAfterMs, failureThreshold: failureThreshold,
		state: state, consecutiveFailures: consecutiveFailures, now: now,
	}
}

// insertDemoMonitor writes an HTTP GET every 20 seconds with no headers and
// no body, sealed as repo::SealedRequest seals them. (repo::insert_monitor)
func insertDemoMonitor(ctx context.Context, db *platform.Database, key platform.AppKey, m *demoMonitor) error {
	now := m.now.Millis()
	// Matches fillDays: healthy since the degraded day 12 days ago, down for the last day.
	stateChangedAt := now - 11*dayMs
	if m.state == status.StateDown {
		stateChangedAt = now - dayMs
	}
	var degradedAfter any
	if m.degradedAfterMs != nil {
		degradedAfter = *m.degradedAfterMs
	}
	id := m.id.String()
	_, err := db.ExecContext(ctx,
		"INSERT INTO monitors ("+
			"id, name, description, job_type, url, method, headers_json, body, timeout_ms, interval_seconds, "+
			"degraded_after_ms, expected_status, assertions_json, follow_redirects, failure_threshold, active, "+
			"state, consecutive_failures, last_checked_at, next_check_at, created_at, updated_at, agent_id, check_type, "+
			"project_id, state_changed_at"+
			") VALUES ("+
			"$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26"+
			")",
		id, m.name, m.description, string(m.jobType), m.url, "GET",
		secretbox.Seal(key, []byte("monitors.headers_json:"+id), "[]"),
		secretbox.Seal(key, []byte("monitors.body:"+id), ""),
		m.timeoutMs, int64(20), degradedAfter, nil, "[]", platform.Bit(true), m.failureThreshold, platform.Bit(true),
		string(m.state), m.consecutiveFailures, now, now, now-90*dayMs, now, nil, nil,
		m.projectID.String(), stateChangedAt)
	return err
}

type dayPattern int

const (
	healthy dayPattern = iota
	recentOutage
)

func fillDays(ctx context.Context, db *platform.Database, monitorID platform.ID, today int64, pattern dayPattern) error {
	for offset := range int64(90) {
		day := today - 89 + offset
		age := today - day
		var success, degraded, failure, latency int64
		switch {
		case pattern == healthy && age == 12:
			success, degraded, failure, latency = 40, 8, 0, 620
		case pattern == healthy:
			success, degraded, failure, latency = 48, 0, 0, 42
		case age <= 1:
			success, degraded, failure, latency = 0, 0, 48, 12
		case age == 6:
			success, degraded, failure, latency = 20, 0, 28, 80
		default:
			success, degraded, failure, latency = 48, 0, 0, 18
		}
		count := success + degraded + failure
		if _, err := db.ExecContext(ctx,
			"INSERT INTO monitor_daily_stats "+
				"(monitor_id, day, success, degraded, failure, maintenance, latency_sum, latency_count) "+
				"VALUES ($1, $2, $3, $4, $5, 0, $6, $7)",
			monitorID.String(), day, success, degraded, failure, latency*count, count); err != nil {
			return err
		}
	}
	return nil
}

func fillRecent(ctx context.Context, db *platform.Database, m *demoMonitor, up bool) error {
	now := platform.Now().Millis()
	for index := range int64(36) {
		checkedAt := now - index*minMs
		status, latency := "failure", int64(8)
		var statusCode, failure any = nil, "connection refused"
		if up {
			status, latency = "success", 36+(index%9)*4
			statusCode, failure = int64(200), nil
		}
		if _, err := db.ExecContext(ctx,
			"INSERT INTO check_results (id, monitor_id, status, status_code, latency_ms, error, region, checked_at) "+
				"VALUES ($1, $2, $3, $4, $5, $6, 'local', $7)",
			platform.NewID().String(), m.id.String(), status, statusCode, latency, failure, checkedAt); err != nil {
			return err
		}
	}
	return nil
}

// replaceComponents lists the monitors on the page in order. (repo::replace_components)
func replaceComponents(ctx context.Context, db *platform.Database, pageID platform.ID, monitors []*demoMonitor, now platform.TimestampMillis) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "DELETE FROM page_components WHERE page_id = $1", pageID.String()); err != nil {
		return err
	}
	for position, m := range monitors {
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO page_components (id, page_id, monitor_id, name, description, position, created_at) "+
				"VALUES ($1, $2, $3, $4, '', $5, $6)",
			platform.NewID().String(), pageID.String(), m.id.String(), m.name, int64(position), now.Millis()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type demoIncident struct {
	projectID, pageID, monitorID platform.ID
	title                        string
	status                       status.IncidentStatus
	impact                       status.IncidentImpact
	auto                         bool
	startedAt                    int64
	resolvedAt                   *int64
	updatedAt                    int64
}

type demoUpdate struct {
	status    status.IncidentStatus
	message   string
	createdAt int64
}

// insertIncident writes the incident and its updates in one transaction.
// (repo::insert_incident, repo::insert_update)
func insertIncident(ctx context.Context, db *platform.Database, incident demoIncident, updates []demoUpdate) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	id := platform.NewID().String()
	var resolvedAt any
	if incident.resolvedAt != nil {
		resolvedAt = *incident.resolvedAt
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO incidents (id, project_id, page_id, monitor_id, title, status, impact, auto, started_at, resolved_at, created_at, updated_at) "+
			"VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)",
		id, incident.projectID.String(), incident.pageID.String(), incident.monitorID.String(), incident.title,
		string(incident.status), string(incident.impact), platform.Bit(incident.auto), incident.startedAt,
		resolvedAt, incident.startedAt, incident.updatedAt); err != nil {
		return err
	}
	for _, update := range updates {
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO incident_updates (id, incident_id, status, message, created_at) VALUES ($1, $2, $3, $4, $5)",
			platform.NewID().String(), id, string(update.status), update.message, update.createdAt); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func insertHistory(ctx context.Context, db *platform.Database, api *demoMonitor, pageID platform.ID, when int64) error {
	resolvedAt := when + 3*hourMs
	return insertIncident(ctx, db, demoIncident{
		projectID: api.projectID, pageID: pageID, monitorID: api.id,
		title: "Elevated API latency", status: status.IncidentResolved, impact: status.ImpactMinor,
		startedAt: when, resolvedAt: &resolvedAt, updatedAt: resolvedAt,
	}, []demoUpdate{
		{status.IncidentInvestigating, "API latency climbed above the degraded line. We are looking at the database pool.", when},
		{status.IncidentIdentified, "A lock on the sessions table was holding checkouts. The query has been rewritten.", when + 45*minMs},
		{status.IncidentResolved, "Latency is back under 100ms. We are leaving the incident resolved.", resolvedAt},
	})
}

func insertOpen(ctx context.Context, db *platform.Database, worker *demoMonitor, pageID platform.ID, now int64) error {
	started := now - 35*minMs
	return insertIncident(ctx, db, demoIncident{
		projectID: worker.projectID, pageID: pageID, monitorID: worker.id,
		title: "Webhook worker unreachable", status: status.IncidentIdentified, impact: status.ImpactMajor,
		auto: true, startedAt: started, updatedAt: now - 10*minMs,
	}, []demoUpdate{
		{status.IncidentInvestigating, "Checks to the worker are failing. We are looking at the host.", started},
		{status.IncidentIdentified, "The process is not accepting connections. A restart is in progress.", now - 10*minMs},
	})
}

// insertDemoMaintenance plans a failover drill on the database monitor. (repo::insert_maintenance)
func insertDemoMaintenance(ctx context.Context, db *platform.Database, database *demoMonitor, pageID platform.ID, now int64) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	id := platform.NewID().String()
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO maintenances (id, project_id, page_id, title, message, starts_at, ends_at, created_at, updated_at) "+
			"VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $8)",
		id, database.projectID.String(), pageID.String(), "Database failover drill",
		"We will fail the primary over to the replica and watch replication catch up. Reads stay up; writes pause for a few minutes.",
		now+26*hourMs, now+28*hourMs, now); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO maintenance_monitors (maintenance_id, monitor_id) VALUES ($1, $2)", id, database.id.String()); err != nil {
		return err
	}
	return tx.Commit()
}

// insertDemoChannel adds an email channel to the demo address, its config
// sealed as repo::seal_channel_config seals it. (repo::insert_channel)
func insertDemoChannel(ctx context.Context, db *platform.Database, key platform.AppKey, workspaceID platform.ID, now platform.TimestampMillis) error {
	id := platform.NewID().String()
	config, err := app.MarshalJSON(object{"to": app.DemoEmail})
	if err != nil {
		return err
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO notifications (id, workspace_id, name, provider, config_json, enabled, error_issues, created_at, updated_at) "+
			"VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $8)",
		id, workspaceID.String(), "Ops email", "email",
		secretbox.Seal(key, []byte("notifications.config_json:"+id), string(config)),
		platform.Bit(true), platform.Bit(true), now.Millis()); err != nil {
		return err
	}
	return tx.Commit()
}
