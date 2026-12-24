package status

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/platform/secretbox"
)

const monitorColumns = "m.id, m.project_id, m.name, m.description, m.job_type, m.url, m.method, m.headers_json, m.body, " +
	"m.timeout_ms, m.interval_seconds, m.degraded_after_ms, m.expected_status, m.assertions_json, " +
	"m.follow_redirects, m.failure_threshold, m.active, m.state, m.consecutive_failures, m.last_checked_at, " +
	"m.next_check_at, m.created_at, m.updated_at, m.agent_id, m.check_type, m.state_changed_at, " +
	"m.agent_lost_at, m.heartbeat_slug, m.heartbeat_environment, m.heartbeat_token_hash, m.heartbeat_token, " +
	"m.grace_seconds, m.max_runtime_seconds, m.crontab, m.timezone, m.last_ping_at, m.last_started_at"

// inScope is SQL for: `column` names a project inside the workspace bound at
// `$n`, and one of projects bound from `$n + 1`. Bind with scopeArgs.
func inScope(column string, n int, projects app.Projects) string {
	return fmt.Sprintf("%s IN (SELECT id FROM projects WHERE workspace_id = $%d)", column, n) + projects.SQL(column, n+1)
}

func scopeArgs(workspaceID platform.ID, projects app.Projects) []any {
	return append([]any{workspaceID.String()}, projects.Args()...)
}

type scanner interface{ Scan(dest ...any) error }

func corrupt(format string, args ...any) error {
	return fmt.Errorf("corrupt row: "+format, args...)
}

func optional[T any](value T, err error) (*T, error) {
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &value, nil
}

func collect[T any](rows *sql.Rows, err error, scan func(scanner) (T, error)) ([]T, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []T
	for rows.Next() {
		item, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func affected(result sql.Result, err error) (int64, error) {
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func nullInt(value *int64) any {
	if value == nil {
		return nil
	}
	return *value
}

func nullText(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}

func nullID(value *platform.ID) any {
	if value == nil {
		return nil
	}
	return value.String()
}

func nullMillis(value *platform.TimestampMillis) any {
	if value == nil {
		return nil
	}
	return value.Millis()
}

func int64Ptr(value sql.NullInt64) *int64 {
	if !value.Valid {
		return nil
	}
	return &value.Int64
}

func stringPtr(value sql.NullString) *string {
	if !value.Valid {
		return nil
	}
	return &value.String
}

type Monitor struct {
	ID                  platform.ID
	ProjectID           platform.ID
	Name                string
	Description         string
	JobType             JobType
	URL                 string
	Method              string
	Request             SealedRequest
	TimeoutMs           int64
	IntervalSeconds     int64
	DegradedAfterMs     *int64
	ExpectedStatus      *int64
	Assertions          []Assertion
	FollowRedirects     bool
	FailureThreshold    int32
	Active              bool
	State               MonitorState
	ConsecutiveFailures int32
	LastCheckedAt       *platform.TimestampMillis
	NextCheckAt         platform.TimestampMillis
	CreatedAt           platform.TimestampMillis
	UpdatedAt           platform.TimestampMillis
	// When State or Active last changed.
	StateChangedAt platform.TimestampMillis
	// The agent that runs this check. nil means this server runs it.
	AgentID *platform.ID
	// Set only for agent checks. nil means JobType says it all.
	CheckType *CheckType
	// Set while the monitor is down because its agent is silent. No check failed.
	AgentLostAt *platform.TimestampMillis
	// Heartbeat monitors only. Empty on the other types.
	HeartbeatSlug        string
	HeartbeatEnvironment string
	HeartbeatTokenHash   string
	HeartbeatToken       string
	GraceSeconds         int64
	MaxRuntimeSeconds    int64
	Crontab              string
	Timezone             string
	// The last good or failed ping. nil until the first one.
	LastPingAt *platform.TimestampMillis
	// Set while a run is in progress.
	LastStartedAt *platform.TimestampMillis
}

// MonitorRequest is what a monitor sends besides the URL.
type MonitorRequest struct {
	Headers []HeaderPair
	Body    string
}

// SealedRequest is a MonitorRequest as stored. Headers and bodies often carry
// API tokens, so both columns are sealed under OWLEE_APP_KEY and bound to the
// monitor id.
type SealedRequest struct {
	headersJSON string
	body        string
}

func monitorAAD(column string, id platform.ID) []byte {
	return []byte("monitors." + column + ":" + id.String())
}

func sealRequest(key platform.AppKey, monitorID platform.ID, request *MonitorRequest) SealedRequest {
	headers := request.Headers
	if headers == nil {
		headers = []HeaderPair{}
	}
	return SealedRequest{
		headersJSON: secretbox.Seal(key, monitorAAD("headers_json", monitorID), jsonText(headers)),
		body:        secretbox.Seal(key, monitorAAD("body", monitorID), request.Body),
	}
}

// open is false when either column does not open with OWLEE_APP_KEY.
func (s SealedRequest) open(key platform.AppKey, monitorID platform.ID) (*MonitorRequest, bool) {
	headersJSON, ok := secretbox.Open(key, monitorAAD("headers_json", monitorID), s.headersJSON)
	if !ok {
		return nil, false
	}
	var headers []struct {
		Name  *string `json:"name"`
		Value *string `json:"value"`
	}
	if err := json.Unmarshal([]byte(headersJSON), &headers); err != nil || headers == nil {
		return nil, false
	}
	request := &MonitorRequest{Headers: make([]HeaderPair, 0, len(headers))}
	for _, header := range headers {
		if header.Name == nil || header.Value == nil {
			return nil, false
		}
		request.Headers = append(request.Headers, HeaderPair{Name: *header.Name, Value: *header.Value})
	}
	body, ok := secretbox.Open(key, monitorAAD("body", monitorID), s.body)
	if !ok {
		return nil, false
	}
	request.Body = body
	return request, true
}

func jsonText(value any) string {
	encoded, err := app.MarshalJSON(value)
	if err != nil {
		return "[]"
	}
	return string(encoded)
}

func scanMonitor(row scanner) (Monitor, error) {
	return scanMonitorWith(row)
}

func scanMonitorWith(row scanner, extra ...any) (Monitor, error) {
	var (
		m                                                                 Monitor
		jobType, state, assertions                                        string
		degraded, expected                                                sql.NullInt64
		follow, threshold, active, fail                                   int64
		lastChecked, agentLost, pinged, started                           platform.NullTimestamp
		agentID                                                           platform.NullID
		checkType, slug, environment, tokenHash, token, crontab, timezone sql.NullString
	)
	dest := []any{&m.ID, &m.ProjectID, &m.Name, &m.Description, &jobType, &m.URL, &m.Method, &m.Request.headersJSON, &m.Request.body,
		&m.TimeoutMs, &m.IntervalSeconds, &degraded, &expected, &assertions,
		&follow, &threshold, &active, &state, &fail, &lastChecked,
		&m.NextCheckAt, &m.CreatedAt, &m.UpdatedAt, &agentID, &checkType, &m.StateChangedAt, &agentLost,
		&slug, &environment, &tokenHash, &token, &m.GraceSeconds, &m.MaxRuntimeSeconds, &crontab, &timezone, &pinged, &started}
	if err := row.Scan(append(dest, extra...)...); err != nil {
		return Monitor{}, err
	}
	var ok bool
	if m.JobType, ok = ParseJobType(jobType); !ok {
		return Monitor{}, corrupt("job type %s", jobType)
	}
	if m.State, ok = ParseMonitorState(state); !ok {
		return Monitor{}, corrupt("state %s", state)
	}
	m.DegradedAfterMs, m.ExpectedStatus = int64Ptr(degraded), int64Ptr(expected)
	if err := json.Unmarshal([]byte(assertions), &m.Assertions); err != nil {
		m.Assertions = nil
	}
	m.FollowRedirects, m.Active = platform.Flag(follow), platform.Flag(active)
	m.FailureThreshold = 3
	if threshold >= -1<<31 && threshold <= 1<<31-1 {
		m.FailureThreshold = int32(threshold)
	}
	if fail >= -1<<31 && fail <= 1<<31-1 {
		m.ConsecutiveFailures = int32(fail)
	}
	m.LastCheckedAt, m.AgentLostAt, m.AgentID = lastChecked.Ptr(), agentLost.Ptr(), agentID.Ptr()
	m.LastPingAt, m.LastStartedAt = pinged.Ptr(), started.Ptr()
	m.HeartbeatEnvironment = environment.String
	m.HeartbeatSlug, m.HeartbeatTokenHash, m.HeartbeatToken = slug.String, tokenHash.String, token.String
	m.Crontab, m.Timezone = crontab.String, timezone.String
	if checkType.Valid {
		parsed, ok := ParseCheckType(checkType.String)
		if !ok {
			return Monitor{}, corrupt("check type %s", checkType.String)
		}
		m.CheckType = &parsed
	}
	return m, nil
}

func listMonitors(ctx context.Context, db platform.Querier, workspaceID platform.ID, projects app.Projects) ([]Monitor, error) {
	rows, err := db.QueryContext(ctx,
		"SELECT "+monitorColumns+" FROM monitors m WHERE "+inScope("m.project_id", 1, projects)+" ORDER BY lower(m.name), m.id",
		scopeArgs(workspaceID, projects)...)
	return collect(rows, err, scanMonitor)
}

// getMonitor loads any monitor by id. Handlers use workspaceMonitor instead.
func getMonitor(ctx context.Context, db platform.Querier, id platform.ID) (*Monitor, error) {
	return optional(scanMonitor(db.QueryRowContext(ctx, "SELECT "+monitorColumns+" FROM monitors m WHERE m.id = $1", id.String())))
}

func workspaceMonitor(ctx context.Context, db platform.Querier, workspaceID, id platform.ID) (*Monitor, error) {
	return optional(scanMonitor(db.QueryRowContext(ctx,
		"SELECT "+monitorColumns+" FROM monitors m WHERE m.id = $1 AND "+inScope("m.project_id", 2, app.AllProjects),
		id.String(), workspaceID.String())))
}

func assertionsJSON(assertions []Assertion) string {
	if assertions == nil {
		assertions = []Assertion{}
	}
	return jsonText(assertions)
}

func insertMonitor(ctx context.Context, db platform.Querier, monitor *Monitor) error {
	var checkType any
	if monitor.CheckType != nil {
		checkType = string(*monitor.CheckType)
	}
	_, err := db.ExecContext(ctx,
		"INSERT INTO monitors ("+
			"id, name, description, job_type, url, method, headers_json, body, timeout_ms, interval_seconds, "+
			"degraded_after_ms, expected_status, assertions_json, follow_redirects, failure_threshold, active, "+
			"state, consecutive_failures, last_checked_at, next_check_at, created_at, updated_at, agent_id, check_type, "+
			"project_id, state_changed_at, heartbeat_slug, heartbeat_environment, heartbeat_token_hash, heartbeat_token, "+
			"grace_seconds, max_runtime_seconds, crontab, timezone"+
			") VALUES ("+
			"$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26, "+
			"$27, $28, $29, $30, $31, $32, $33, $34"+
			")",
		monitor.ID.String(), monitor.Name, monitor.Description, string(monitor.JobType), monitor.URL, monitor.Method,
		monitor.Request.headersJSON, monitor.Request.body, monitor.TimeoutMs, monitor.IntervalSeconds,
		nullInt(monitor.DegradedAfterMs), nullInt(monitor.ExpectedStatus), assertionsJSON(monitor.Assertions),
		platform.Bit(monitor.FollowRedirects), int64(monitor.FailureThreshold), platform.Bit(monitor.Active),
		string(monitor.State), int64(monitor.ConsecutiveFailures), nullMillis(monitor.LastCheckedAt),
		monitor.NextCheckAt.Millis(), monitor.CreatedAt.Millis(), monitor.UpdatedAt.Millis(),
		nullID(monitor.AgentID), checkType, monitor.ProjectID.String(), monitor.StateChangedAt.Millis(),
		nullText(emptyToNil(monitor.HeartbeatSlug)), nullText(emptyToNil(monitor.HeartbeatEnvironment)),
		nullText(emptyToNil(monitor.HeartbeatTokenHash)), nullText(emptyToNil(monitor.HeartbeatToken)),
		monitor.GraceSeconds, monitor.MaxRuntimeSeconds, monitor.Crontab, monitor.Timezone)
	return err
}

func emptyToNil(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

// updateMonitor saves the settings of a monitor. The next check stays as it is,
// because a ping or a check can move it during the edit. See setNextCheck.
func updateMonitor(ctx context.Context, db platform.Querier, monitor *Monitor) error {
	_, err := db.ExecContext(ctx,
		"UPDATE monitors SET name = $1, description = $2, job_type = $3, url = $4, method = $5, "+
			"headers_json = $6, body = $7, timeout_ms = $8, interval_seconds = $9, degraded_after_ms = $10, "+
			"expected_status = $11, assertions_json = $12, follow_redirects = $13, failure_threshold = $14, "+
			"state_changed_at = CASE WHEN active != $15 THEN $17 ELSE state_changed_at END, "+
			"active = $15, updated_at = $17, heartbeat_slug = $18, "+
			"grace_seconds = $19, max_runtime_seconds = $20, crontab = $21, timezone = $22, "+
			"heartbeat_environment = $23 WHERE id = $16",
		monitor.Name, monitor.Description, string(monitor.JobType), monitor.URL, monitor.Method,
		monitor.Request.headersJSON, monitor.Request.body, monitor.TimeoutMs, monitor.IntervalSeconds,
		nullInt(monitor.DegradedAfterMs), nullInt(monitor.ExpectedStatus), assertionsJSON(monitor.Assertions),
		platform.Bit(monitor.FollowRedirects), int64(monitor.FailureThreshold), platform.Bit(monitor.Active),
		monitor.ID.String(), monitor.UpdatedAt.Millis(),
		nullText(emptyToNil(monitor.HeartbeatSlug)), monitor.GraceSeconds, monitor.MaxRuntimeSeconds,
		monitor.Crontab, monitor.Timezone, nullText(emptyToNil(monitor.HeartbeatEnvironment)))
	if err != nil {
		return err
	}
	// Status pages show the component name, which starts as the monitor name.
	_, err = db.ExecContext(ctx, "UPDATE page_components SET name = $1 WHERE monitor_id = $2", monitor.Name, monitor.ID.String())
	return err
}

func heartbeatByToken(ctx context.Context, db platform.Querier, hash string) (*Monitor, error) {
	return optional(scanMonitor(db.QueryRowContext(ctx,
		"SELECT "+monitorColumns+" FROM monitors m WHERE m.heartbeat_token_hash = $1", hash)))
}

func heartbeatBySlug(ctx context.Context, db platform.Querier, projectID platform.ID, slug, environment string) (*Monitor, error) {
	return optional(scanMonitor(db.QueryRowContext(ctx,
		"SELECT "+monitorColumns+" FROM monitors m WHERE m.project_id = $1 AND m.heartbeat_slug = $2 AND m.heartbeat_environment = $3",
		projectID.String(), slug, environment)))
}

// lockHeartbeat reads a heartbeat monitor in a transaction of BeginImmediate
// and keeps every other writer off it until the commit. nil when it is gone.
func lockHeartbeat(ctx context.Context, tx platform.Querier, id platform.ID) (*Monitor, error) {
	return optional(scanMonitor(tx.QueryRowContext(ctx,
		"SELECT "+monitorColumns+" FROM monitors m WHERE m.id = $1 AND m.job_type = 'heartbeat'"+forUpdate(tx), id.String())))
}

// lockProject makes concurrent first check-ins of a project take turns.
func lockProject(ctx context.Context, tx platform.Querier, id platform.ID) error {
	var found string
	return tx.QueryRowContext(ctx, "SELECT id FROM projects WHERE id = $1"+forUpdate(tx), id.String()).Scan(&found)
}

// forUpdate locks the read row on Postgres. BeginImmediate locks all of SQLite.
func forUpdate(tx platform.Querier) string {
	if tx.Backend() == platform.SQLite {
		return ""
	}
	return " FOR UPDATE"
}

func countHeartbeats(ctx context.Context, db platform.Querier, projectID platform.ID) (int64, error) {
	var count int64
	err := db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM monitors WHERE project_id = $1 AND job_type = 'heartbeat'", projectID.String()).Scan(&count)
	return count, err
}

func setHeartbeatToken(ctx context.Context, db platform.Querier, monitor *Monitor, now int64) error {
	_, err := db.ExecContext(ctx,
		"UPDATE monitors SET heartbeat_token_hash = $1, heartbeat_token = $2, updated_at = $3 WHERE id = $4",
		monitor.HeartbeatTokenHash, monitor.HeartbeatToken, now, monitor.ID.String())
	return err
}

func setHeartbeatSchedule(ctx context.Context, db platform.Querier, id platform.ID, input *MonitorInput, now int64) error {
	_, err := db.ExecContext(ctx,
		"UPDATE monitors SET interval_seconds = $1, grace_seconds = $2, max_runtime_seconds = $3, crontab = $4, "+
			"timezone = $5, updated_at = $6 WHERE id = $7",
		input.IntervalSeconds, input.GraceSeconds, input.MaxRuntimeSeconds, input.Crontab, input.Timezone, now, id.String())
	return err
}

func setNextCheck(ctx context.Context, db platform.Querier, id platform.ID, next int64) error {
	_, err := db.ExecContext(ctx, "UPDATE monitors SET next_check_at = $1 WHERE id = $2", next, id.String())
	return err
}

func setHeartbeatStarted(ctx context.Context, db platform.Querier, id platform.ID, startedAt, deadline int64) error {
	_, err := db.ExecContext(ctx,
		"UPDATE monitors SET last_started_at = $1, next_check_at = $2, updated_at = $1 WHERE id = $3",
		startedAt, deadline, id.String())
	return err
}

// setHeartbeatEnded ends the run in progress. pingedAt is nil for a missed ping.
func setHeartbeatEnded(ctx context.Context, db platform.Querier, id platform.ID, pingedAt *platform.TimestampMillis) error {
	_, err := db.ExecContext(ctx,
		"UPDATE monitors SET last_started_at = NULL, last_ping_at = COALESCE($1, last_ping_at) WHERE id = $2",
		nullMillis(pingedAt), id.String())
	return err
}

func setActive(ctx context.Context, db platform.Querier, id platform.ID, active bool, now int64) error {
	_, err := db.ExecContext(ctx,
		"UPDATE monitors SET state_changed_at = CASE WHEN active != $1 THEN $2 ELSE state_changed_at END, "+
			"active = $1, updated_at = $2 WHERE id = $3",
		platform.Bit(active), now, id.String())
	return err
}

func deleteScoped(ctx context.Context, db platform.Querier, table string, workspaceID, id platform.ID) (bool, error) {
	count, err := affected(db.ExecContext(ctx,
		"DELETE FROM "+table+" WHERE id = $1 AND "+inScope("project_id", 2, app.AllProjects), id.String(), workspaceID.String()))
	return count > 0, err
}

func dueMonitors(ctx context.Context, db platform.Querier, now, limit int64) ([]Monitor, error) {
	rows, err := db.QueryContext(ctx,
		"SELECT "+monitorColumns+" FROM monitors m "+
			"WHERE m.active = 1 AND m.agent_id IS NULL AND m.next_check_at <= $1 "+
			// A heartbeat has no deadline before its first ping.
			"AND (m.job_type != 'heartbeat' OR m.last_ping_at IS NOT NULL OR m.last_started_at IS NOT NULL) "+
			"ORDER BY m.next_check_at LIMIT $2", now, limit)
	return collect(rows, err, scanMonitor)
}

func claimMonitor(ctx context.Context, db platform.Querier, id platform.ID, now, next int64) (bool, error) {
	count, err := affected(db.ExecContext(ctx,
		"UPDATE monitors SET next_check_at = $1, updated_at = $2 "+
			"WHERE id = $3 AND active = 1 AND next_check_at <= $2", next, now, id.String()))
	return count > 0, err
}

type Agent struct {
	ID           platform.ID
	ProjectID    platform.ID
	Name         string
	LastSeenAt   *platform.TimestampMillis
	CreatedAt    platform.TimestampMillis
	MonitorCount int64
}

const agentColumns = "a.id, a.project_id, a.name, a.last_seen_at, a.created_at, " +
	"(SELECT COUNT(*) FROM monitors m WHERE m.agent_id = a.id) AS monitor_count"

func scanAgent(row scanner) (Agent, error) {
	var agent Agent
	var lastSeen platform.NullTimestamp
	err := row.Scan(&agent.ID, &agent.ProjectID, &agent.Name, &lastSeen, &agent.CreatedAt, &agent.MonitorCount)
	agent.LastSeenAt = lastSeen.Ptr()
	return agent, err
}

func listAgents(ctx context.Context, db platform.Querier, workspaceID platform.ID, projects app.Projects) ([]Agent, error) {
	rows, err := db.QueryContext(ctx,
		"SELECT "+agentColumns+" FROM agents a WHERE "+inScope("a.project_id", 1, projects)+" ORDER BY lower(a.name), a.id",
		scopeArgs(workspaceID, projects)...)
	return collect(rows, err, scanAgent)
}

func workspaceAgent(ctx context.Context, db platform.Querier, workspaceID, id platform.ID) (*Agent, error) {
	return optional(scanAgent(db.QueryRowContext(ctx,
		"SELECT "+agentColumns+" FROM agents a WHERE a.id = $1 AND "+inScope("a.project_id", 2, app.AllProjects),
		id.String(), workspaceID.String())))
}

// agentNameTaken skips `except`, the agent that is being renamed.
func agentNameTaken(ctx context.Context, db platform.Querier, projectID platform.ID, name string, except *platform.ID) (bool, error) {
	exceptID := ""
	if except != nil {
		exceptID = except.String()
	}
	var id string
	err := db.QueryRowContext(ctx,
		"SELECT id FROM agents WHERE project_id = $1 AND lower(name) = lower($2) AND id != $3",
		projectID.String(), name, exceptID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func insertAgent(ctx context.Context, db platform.Querier, id, projectID platform.ID, name, tokenHash string, now platform.TimestampMillis) error {
	_, err := db.ExecContext(ctx,
		"INSERT INTO agents (id, project_id, name, token_hash, created_at) VALUES ($1, $2, $3, $4, $5)",
		id.String(), projectID.String(), name, tokenHash, now.Millis())
	return err
}

func setAgentToken(ctx context.Context, db platform.Querier, id platform.ID, tokenHash string) error {
	_, err := db.ExecContext(ctx, "UPDATE agents SET token_hash = $1 WHERE id = $2", tokenHash, id.String())
	return err
}

// AgentCheck is what an agent reports about one check in its config. Secrets never reach the server.
type AgentCheck struct {
	Name             string
	CheckType        CheckType
	Target           string
	IntervalSeconds  int64
	TimeoutMs        int64
	FailureThreshold int32
}

type namedMonitor struct {
	Name string
	ID   platform.ID
}

// syncAgentChecks makes the agent's monitors match its config: listed checks
// are created or updated and active, and the agent's other monitors are
// paused so their history stays.
func syncAgentChecks(ctx context.Context, db platform.Querier, key platform.AppKey, agent *Agent, checks []AgentCheck, now platform.TimestampMillis) ([]namedMonitor, error) {
	rows, err := db.QueryContext(ctx, "SELECT "+monitorColumns+" FROM monitors m WHERE m.agent_id = $1", agent.ID.String())
	existing, err := collect(rows, err, scanMonitor)
	if err != nil {
		return nil, err
	}
	ids := make([]namedMonitor, 0, len(checks))
	for _, check := range checks {
		var previous *Monitor
		for index := range existing {
			if existing[index].Name == check.Name {
				previous = &existing[index]
				break
			}
		}
		if previous != nil {
			_, err := db.ExecContext(ctx,
				"UPDATE monitors SET job_type = $1, check_type = $2, url = $3, timeout_ms = $4, "+
					"interval_seconds = $5, failure_threshold = $6, "+
					"state_changed_at = CASE WHEN active = 0 THEN $7 ELSE state_changed_at END, "+
					"active = 1, updated_at = $7 WHERE id = $8",
				string(check.CheckType.JobType()), string(check.CheckType), check.Target, check.TimeoutMs,
				check.IntervalSeconds, int64(check.FailureThreshold), now.Millis(), previous.ID.String())
			if err != nil {
				return nil, err
			}
			ids = append(ids, namedMonitor{check.Name, previous.ID})
			continue
		}
		id := platform.NewID()
		checkType := check.CheckType
		monitor := Monitor{
			ID:        id,
			ProjectID: agent.ProjectID,
			Name:      check.Name,
			JobType:   check.CheckType.JobType(),
			URL:       check.Target,
			Method:    "GET",
			// The agent's config holds anything a check sends.
			Request:          sealRequest(key, id, &MonitorRequest{}),
			TimeoutMs:        check.TimeoutMs,
			IntervalSeconds:  check.IntervalSeconds,
			FollowRedirects:  true,
			FailureThreshold: check.FailureThreshold,
			Active:           true,
			State:            StatePending,
			NextCheckAt:      now,
			CreatedAt:        now,
			UpdatedAt:        now,
			StateChangedAt:   now,
			AgentID:          &agent.ID,
			CheckType:        &checkType,
		}
		if err := insertMonitor(ctx, db, &monitor); err != nil {
			return nil, err
		}
		ids = append(ids, namedMonitor{check.Name, id})
	}
	for _, monitor := range existing {
		listed := false
		for _, check := range checks {
			listed = listed || check.Name == monitor.Name
		}
		if monitor.Active && !listed {
			if err := setActive(ctx, db, monitor.ID, false, now.Millis()); err != nil {
				return nil, err
			}
		}
	}
	return ids, nil
}

func renameAgent(ctx context.Context, db platform.Querier, id platform.ID, name string) error {
	_, err := db.ExecContext(ctx, "UPDATE agents SET name = $1 WHERE id = $2", name, id.String())
	return err
}

// agentMonitor is a monitor with the name of the agent that runs it.
type agentMonitor struct {
	Monitor   Monitor
	AgentName string
}

func scanAgentMonitor(row scanner) (agentMonitor, error) {
	var out agentMonitor
	var err error
	out.Monitor, err = scanMonitorWith(row, &out.AgentName)
	return out, err
}

// inMaintenanceSQL is true for monitor `m` when a run of a maintenance window
// covers the time bound at `$2`. A repeating window runs again each `repeat_ms`
// after its first start, for as long as its first run.
const inMaintenanceSQL = "EXISTS (SELECT 1 FROM maintenances w WHERE w.starts_at <= $2 " +
	"AND (w.ends_at >= $2 OR (w.repeat_ms > 0 AND ($2 - w.starts_at) % w.repeat_ms <= w.ends_at - w.starts_at)) AND ( " +
	"EXISTS (SELECT 1 FROM maintenance_monitors mm WHERE mm.maintenance_id = w.id AND mm.monitor_id = m.id) " +
	"OR ( " +
	"NOT EXISTS (SELECT 1 FROM maintenance_monitors mm WHERE mm.maintenance_id = w.id) " +
	"AND w.page_id IS NOT NULL " +
	"AND EXISTS (SELECT 1 FROM page_components pc WHERE pc.page_id = w.page_id AND pc.monitor_id = m.id) " +
	") " +
	"))"

// monitorsOfSilentAgents lists active monitors that still count as checked
// although their agent was last seen before cutoff. Monitors that are already
// down, or in a maintenance window at now, are left out.
func monitorsOfSilentAgents(ctx context.Context, db platform.Querier, cutoff, now int64) ([]agentMonitor, error) {
	rows, err := db.QueryContext(ctx,
		"SELECT "+monitorColumns+", a.name AS agent_name FROM monitors m "+
			"JOIN agents a ON a.id = m.agent_id "+
			"WHERE m.active = 1 AND m.agent_lost_at IS NULL AND m.state != 'down' "+
			"AND a.last_seen_at < $1 AND NOT ("+inMaintenanceSQL+")", cutoff, now)
	return collect(rows, err, scanAgentMonitor)
}

// monitorsOfReturnedAgents lists monitors marked as lost whose agent was seen at or after cutoff.
func monitorsOfReturnedAgents(ctx context.Context, db platform.Querier, cutoff int64) ([]agentMonitor, error) {
	rows, err := db.QueryContext(ctx,
		"SELECT "+monitorColumns+", a.name AS agent_name FROM monitors m "+
			"JOIN agents a ON a.id = m.agent_id "+
			"WHERE m.agent_lost_at IS NOT NULL AND a.last_seen_at >= $1", cutoff)
	return collect(rows, err, scanAgentMonitor)
}

// markAgentLost moves the monitor to down because its agent is silent. It is
// false when another tick or process did it first, or when the agent, the
// monitor, or a pause changed in the meantime.
func markAgentLost(ctx context.Context, tx platform.Querier, id platform.ID, cutoff, now int64) (bool, error) {
	count, err := affected(tx.ExecContext(ctx,
		"UPDATE monitors SET state = 'down', agent_lost_at = $1, state_changed_at = $1, updated_at = $1 "+
			"WHERE id = $2 AND active = 1 AND agent_lost_at IS NULL AND state != 'down' "+
			"AND EXISTS (SELECT 1 FROM agents a WHERE a.id = monitors.agent_id AND a.last_seen_at < $3)",
		now, id.String(), cutoff))
	return count > 0, err
}

// clearAgentLost ends the lost mark. The monitor is pending until the agent
// sends the next result. It is false when the mark was already gone.
func clearAgentLost(ctx context.Context, tx platform.Querier, id platform.ID, now int64) (bool, error) {
	count, err := affected(tx.ExecContext(ctx,
		"UPDATE monitors SET state = 'pending', consecutive_failures = 0, agent_lost_at = NULL, "+
			"state_changed_at = $1, updated_at = $1 WHERE id = $2 AND agent_lost_at IS NOT NULL",
		now, id.String()))
	return count > 0, err
}

// deleteAgent deletes an agent that no monitor uses. It is false when the agent is missing or in use.
func deleteAgent(ctx context.Context, db platform.Querier, id platform.ID) (bool, error) {
	count, err := affected(db.ExecContext(ctx,
		"DELETE FROM agents WHERE id = $1 "+
			"AND NOT EXISTS (SELECT 1 FROM monitors WHERE agent_id = $1)", id.String()))
	return count > 0, err
}

// authenticateAgent finds the agent for a token and records that it was seen.
func authenticateAgent(ctx context.Context, db platform.Querier, tokenHash string, now platform.TimestampMillis) (*Agent, error) {
	agent, err := optional(scanAgent(db.QueryRowContext(ctx, "SELECT "+agentColumns+" FROM agents a WHERE a.token_hash = $1", tokenHash)))
	if err != nil || agent == nil {
		return nil, err
	}
	_, err = db.ExecContext(ctx, "UPDATE agents SET last_seen_at = $1 WHERE id = $2", now.Millis(), agent.ID.String())
	if err != nil {
		return nil, err
	}
	return agent, nil
}

func saveOutcome(ctx context.Context, tx platform.Querier, id platform.ID, state MonitorState, consecutiveFailures int32, checkedAt, nextCheckAt int64) error {
	_, err := tx.ExecContext(ctx,
		"UPDATE monitors SET state_changed_at = CASE WHEN state != $1 THEN $3 ELSE state_changed_at END, "+
			"state = $1, consecutive_failures = $2, last_checked_at = $3, "+
			"next_check_at = $4, updated_at = $3 WHERE id = $5",
		string(state), int64(consecutiveFailures), checkedAt, nextCheckAt, id.String())
	return err
}

type newCheck struct {
	ID         platform.ID
	MonitorID  platform.ID
	Status     CheckStatus
	StatusCode *int64
	LatencyMs  int64
	Error      *string
	Region     string
	CheckedAt  platform.TimestampMillis
}

func insertCheck(ctx context.Context, tx platform.Querier, check *newCheck) error {
	_, err := tx.ExecContext(ctx,
		"INSERT INTO check_results (id, monitor_id, status, status_code, latency_ms, error, region, checked_at) "+
			"VALUES ($1, $2, $3, $4, $5, $6, $7, $8)",
		check.ID.String(), check.MonitorID.String(), string(check.Status), nullInt(check.StatusCode),
		check.LatencyMs, nullText(check.Error), check.Region, check.CheckedAt.Millis())
	return err
}

func bumpDaily(ctx context.Context, tx platform.Querier, monitorID platform.ID, day int64, status CheckStatus, latencyMs int64, timed bool) error {
	var success, degraded, failure, maintenance, latencySum, latencyCount int64
	switch status {
	case CheckSuccess:
		success, latencySum, latencyCount = 1, latencyMs, 1
	case CheckDegraded:
		degraded, latencySum, latencyCount = 1, latencyMs, 1
	case CheckFailure:
		failure, latencySum, latencyCount = 1, latencyMs, 1
	case CheckMaintenance:
		maintenance = 1
	}
	// A run time is not a response time.
	if !timed {
		latencySum, latencyCount = 0, 0
	}
	_, err := tx.ExecContext(ctx,
		"INSERT INTO monitor_daily_stats "+
			"(monitor_id, day, success, degraded, failure, maintenance, latency_sum, latency_count) "+
			"VALUES ($1, $2, $3, $4, $5, $6, $7, $8) "+
			"ON CONFLICT (monitor_id, day) DO UPDATE SET "+
			"success = monitor_daily_stats.success + EXCLUDED.success, "+
			"degraded = monitor_daily_stats.degraded + EXCLUDED.degraded, "+
			"failure = monitor_daily_stats.failure + EXCLUDED.failure, "+
			"maintenance = monitor_daily_stats.maintenance + EXCLUDED.maintenance, "+
			"latency_sum = monitor_daily_stats.latency_sum + EXCLUDED.latency_sum, "+
			"latency_count = monitor_daily_stats.latency_count + EXCLUDED.latency_count",
		monitorID.String(), day, success, degraded, failure, maintenance, latencySum, latencyCount)
	return err
}

type checkRow struct {
	ID         platform.ID
	Status     CheckStatus
	StatusCode *int64
	LatencyMs  int64
	Error      *string
	Region     string
	CheckedAt  platform.TimestampMillis
}

func scanCheck(row scanner) (checkRow, error) {
	var check checkRow
	var status string
	var code sql.NullInt64
	var message sql.NullString
	if err := row.Scan(&check.ID, &status, &code, &check.LatencyMs, &message, &check.Region, &check.CheckedAt); err != nil {
		return checkRow{}, err
	}
	var ok bool
	if check.Status, ok = ParseCheckStatus(status); !ok {
		return checkRow{}, corrupt("check status %s", status)
	}
	check.StatusCode, check.Error = int64Ptr(code), stringPtr(message)
	return check, nil
}

func recentChecks(ctx context.Context, db platform.Querier, monitorID platform.ID, limit int64) ([]checkRow, error) {
	rows, err := db.QueryContext(ctx,
		"SELECT id, status, status_code, latency_ms, error, region, checked_at FROM check_results "+
			"WHERE monitor_id = $1 ORDER BY checked_at DESC LIMIT $2", monitorID.String(), limit)
	return collect(rows, err, scanCheck)
}

// lastErrorCheck is the newest check that recorded an error: a failure, or a degraded check.
func lastErrorCheck(ctx context.Context, db platform.Querier, monitorID platform.ID) (*checkRow, error) {
	return optional(scanCheck(db.QueryRowContext(ctx,
		"SELECT id, status, status_code, latency_ms, error, region, checked_at FROM check_results "+
			"WHERE monitor_id = $1 AND error IS NOT NULL ORDER BY checked_at DESC LIMIT 1", monitorID.String())))
}

// answeredLatencies are the latencies of the checks that reached the target (success or degraded) since `since`.
func answeredLatencies(ctx context.Context, db platform.Querier, monitorID platform.ID, since int64) ([]int64, error) {
	rows, err := db.QueryContext(ctx,
		"SELECT latency_ms FROM check_results "+
			"WHERE monitor_id = $1 AND checked_at >= $2 AND status IN ('success', 'degraded')", monitorID.String(), since)
	return collect(rows, err, func(row scanner) (int64, error) {
		var latency int64
		return latency, row.Scan(&latency)
	})
}

// rowsForMonitors runs `{head} $1 AND monitor_id IN (...) {tail}` for these
// monitors only, so the query walks the `(monitor_id, ...)` index instead of
// the whole table. Long lists run in parts to stay under the bind limit.
func rowsForMonitors[T any](ctx context.Context, db platform.Querier, head, tail string, since int64, monitorIDs []platform.ID, scan func(scanner) (T, error)) ([]T, error) {
	var out []T
	for start := 0; start < len(monitorIDs); start += 500 {
		ids := monitorIDs[start:min(start+500, len(monitorIDs))]
		placeholders := make([]string, len(ids))
		args := make([]any, 0, len(ids)+1)
		args = append(args, since)
		for index, id := range ids {
			placeholders[index] = fmt.Sprintf("$%d", index+2)
			args = append(args, id.String())
		}
		rows, err := db.QueryContext(ctx, head+" $1 AND monitor_id IN ("+strings.Join(placeholders, ", ")+") "+tail, args...)
		part, err := collect(rows, err, scan)
		if err != nil {
			return nil, err
		}
		out = append(out, part...)
	}
	return out, nil
}

type dailyRow struct {
	MonitorID platform.ID
	Count     DailyCount
}

func dailySince(ctx context.Context, db platform.Querier, monitorIDs []platform.ID, startDay int64) ([]dailyRow, error) {
	return rowsForMonitors(ctx, db,
		"SELECT monitor_id, day, success, degraded, failure, maintenance, latency_sum, latency_count "+
			"FROM monitor_daily_stats WHERE day >=", "", startDay, monitorIDs,
		func(row scanner) (dailyRow, error) {
			var out dailyRow
			c := &out.Count
			return out, row.Scan(&out.MonitorID, &c.Day, &c.Success, &c.Degraded, &c.Failure, &c.Maintenance, &c.LatencySum, &c.LatencyCount)
		})
}

type statusCount struct {
	MonitorID platform.ID
	Status    CheckStatus
	Total     int64
}

func countsSince(ctx context.Context, db platform.Querier, monitorIDs []platform.ID, since int64) ([]statusCount, error) {
	return rowsForMonitors(ctx, db,
		"SELECT monitor_id, status, COUNT(*) AS n FROM check_results WHERE checked_at >=",
		"GROUP BY monitor_id, status", since, monitorIDs,
		func(row scanner) (statusCount, error) {
			var out statusCount
			var status string
			if err := row.Scan(&out.MonitorID, &status, &out.Total); err != nil {
				return statusCount{}, err
			}
			var ok bool
			if out.Status, ok = ParseCheckStatus(status); !ok {
				return statusCount{}, corrupt("check status %s", status)
			}
			return out, nil
		})
}

// prune deletes check results and notification deliveries older than
// olderThan, in batches, so no one statement holds the SQLite write lock for
// long. A failed table does not stop the other.
func prune(ctx context.Context, db *platform.Database, olderThan int64) error {
	_, resultsErr := db.DeleteBatches(ctx, "DELETE FROM check_results WHERE id IN "+
		"(SELECT id FROM check_results WHERE checked_at < $1 LIMIT 500)", olderThan)
	_, deliveriesErr := db.DeleteBatches(ctx, "DELETE FROM notification_deliveries WHERE id IN "+
		"(SELECT id FROM notification_deliveries WHERE created_at < $1 LIMIT 500)", olderThan)
	return errors.Join(resultsErr, deliveriesErr)
}

type Page struct {
	ID          platform.ID
	ProjectID   platform.ID
	Title       string
	Description string
	Slug        string
	Published   bool
	HomepageURL *string
	// A custom hostname that also serves the page, or nil.
	Hostname  *string
	CreatedAt platform.TimestampMillis
	UpdatedAt platform.TimestampMillis
}

const pageColumns = "id, project_id, title, description, slug, published, homepage_url, hostname, created_at, updated_at"

func scanPage(row scanner) (Page, error) {
	var page Page
	var published int64
	var homepage, hostname sql.NullString
	err := row.Scan(&page.ID, &page.ProjectID, &page.Title, &page.Description, &page.Slug, &published, &homepage, &hostname, &page.CreatedAt, &page.UpdatedAt)
	page.Published, page.HomepageURL, page.Hostname = platform.Flag(published), stringPtr(homepage), stringPtr(hostname)
	return page, err
}

func listPages(ctx context.Context, db platform.Querier, workspaceID platform.ID, projects app.Projects) ([]Page, error) {
	rows, err := db.QueryContext(ctx,
		"SELECT "+pageColumns+" FROM status_pages WHERE "+inScope("project_id", 1, projects)+" ORDER BY lower(title)",
		scopeArgs(workspaceID, projects)...)
	return collect(rows, err, scanPage)
}

func workspacePage(ctx context.Context, db platform.Querier, workspaceID, id platform.ID) (*Page, error) {
	return optional(scanPage(db.QueryRowContext(ctx,
		"SELECT "+pageColumns+" FROM status_pages WHERE id = $1 AND "+inScope("project_id", 2, app.AllProjects),
		id.String(), workspaceID.String())))
}

// pagesForMonitor lists the status pages in projects that show this monitor
// as a component. A page can sit in another project than the monitor.
func pagesForMonitor(ctx context.Context, db platform.Querier, workspaceID platform.ID, projects app.Projects, monitorID platform.ID) ([]Page, error) {
	rows, err := db.QueryContext(ctx,
		"SELECT "+pageColumns+" FROM status_pages "+
			"WHERE id IN (SELECT page_id FROM page_components WHERE monitor_id = $1) AND "+inScope("project_id", 2, projects)+" "+
			"ORDER BY lower(title)", append([]any{monitorID.String()}, scopeArgs(workspaceID, projects)...)...)
	return collect(rows, err, scanPage)
}

// openIncidentForMonitor is the newest unresolved incident in projects linked to this monitor, auto or manual.
func openIncidentForMonitor(ctx context.Context, db platform.Querier, workspaceID platform.ID, projects app.Projects, monitorID platform.ID) (*platform.ID, error) {
	var id platform.ID
	err := db.QueryRowContext(ctx,
		"SELECT id FROM incidents WHERE monitor_id = $1 AND status != 'resolved' AND "+inScope("project_id", 2, projects)+" "+
			"ORDER BY started_at DESC LIMIT 1", append([]any{monitorID.String()}, scopeArgs(workspaceID, projects)...)...).Scan(&id)
	return optional(id, err)
}

// incidentsForMonitor lists the newest incidents in projects linked to this monitor, auto or manual.
func incidentsForMonitor(ctx context.Context, db platform.Querier, workspaceID platform.ID, projects app.Projects, monitorID platform.ID, limit int64) ([]Incident, error) {
	args := append(append([]any{monitorID.String()}, scopeArgs(workspaceID, projects)...), limit)
	rows, err := db.QueryContext(ctx,
		incidentSelect("monitor_id = $1 AND "+inScope("project_id", 2, projects))+
			fmt.Sprintf(" ORDER BY started_at DESC, id LIMIT $%d", 3+projects.Params()),
		args...)
	return collect(rows, err, scanIncident)
}

// pageBySlug has no workspace: slugs are global because they route public traffic.
func pageBySlug(ctx context.Context, db platform.Querier, slug string) (*Page, error) {
	return optional(scanPage(db.QueryRowContext(ctx, "SELECT "+pageColumns+" FROM status_pages WHERE slug = $1", slug)))
}

func insertPage(ctx context.Context, db platform.Querier, page *Page) error {
	_, err := db.ExecContext(ctx,
		"INSERT INTO status_pages (id, project_id, title, description, slug, published, homepage_url, hostname, created_at, updated_at) "+
			"VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)",
		page.ID.String(), page.ProjectID.String(), page.Title, page.Description, page.Slug, platform.Bit(page.Published),
		nullText(page.HomepageURL), nullText(page.Hostname), page.CreatedAt.Millis(), page.UpdatedAt.Millis())
	return err
}

func updatePage(ctx context.Context, db platform.Querier, page *Page) error {
	_, err := db.ExecContext(ctx,
		"UPDATE status_pages SET title = $1, description = $2, slug = $3, published = $4, "+
			"homepage_url = $5, hostname = $6, updated_at = $7 WHERE id = $8",
		page.Title, page.Description, page.Slug, platform.Bit(page.Published), nullText(page.HomepageURL),
		nullText(page.Hostname), page.UpdatedAt.Millis(), page.ID.String())
	return err
}

// savePage writes page with write in a write transaction, so write can read
// before it writes, as the hostname claim does.
func savePage(ctx context.Context, db *platform.Database, page *Page, write func(context.Context, platform.Querier, *Page) error) error {
	tx, err := db.BeginImmediate(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := write(ctx, tx, page); err != nil {
		return err
	}
	return tx.Commit()
}

func projectWorkspace(ctx context.Context, db platform.Querier, projectID platform.ID) (platform.ID, error) {
	var workspaceID platform.ID
	return workspaceID, db.QueryRowContext(ctx, "SELECT workspace_id FROM projects WHERE id = $1", projectID.String()).Scan(&workspaceID)
}

type Component struct {
	ID          platform.ID
	MonitorID   platform.ID
	Name        string
	Description string
	Position    int64
}

func components(ctx context.Context, db platform.Querier, pageID platform.ID) ([]Component, error) {
	rows, err := db.QueryContext(ctx,
		"SELECT id, page_id, monitor_id, name, description, position FROM page_components "+
			"WHERE page_id = $1 ORDER BY position, name", pageID.String())
	return collect(rows, err, func(row scanner) (Component, error) {
		var component Component
		var page platform.ID
		return component, row.Scan(&component.ID, &page, &component.MonitorID, &component.Name, &component.Description, &component.Position)
	})
}

func replaceComponents(ctx context.Context, db *platform.Database, pageID platform.ID, monitors []namedMonitor, now platform.TimestampMillis) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "DELETE FROM page_components WHERE page_id = $1", pageID.String()); err != nil {
		return err
	}
	for position, monitor := range monitors {
		_, err := tx.ExecContext(ctx,
			"INSERT INTO page_components (id, page_id, monitor_id, name, description, position, created_at) "+
				"VALUES ($1, $2, $3, $4, '', $5, $6)",
			platform.NewID().String(), pageID.String(), monitor.ID.String(), monitor.Name, int64(position), now.Millis())
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

type Incident struct {
	ID         platform.ID
	ProjectID  platform.ID
	PageID     *platform.ID
	MonitorID  *platform.ID
	Title      string
	Status     IncidentStatus
	Impact     IncidentImpact
	Auto       bool
	StartedAt  platform.TimestampMillis
	ResolvedAt *platform.TimestampMillis
	CreatedAt  platform.TimestampMillis
	UpdatedAt  platform.TimestampMillis
}

type IncidentUpdate struct {
	ID         platform.ID
	IncidentID platform.ID
	Status     IncidentStatus
	Message    string
	CreatedAt  platform.TimestampMillis
}

func incidentSelect(filter string) string {
	return "SELECT id, project_id, page_id, monitor_id, title, status, impact, auto, started_at, resolved_at, created_at, updated_at " +
		"FROM incidents WHERE " + filter
}

func scanIncident(row scanner) (Incident, error) {
	var incident Incident
	var page, monitor platform.NullID
	var status, impact string
	var auto int64
	var resolved platform.NullTimestamp
	if err := row.Scan(&incident.ID, &incident.ProjectID, &page, &monitor, &incident.Title, &status, &impact, &auto,
		&incident.StartedAt, &resolved, &incident.CreatedAt, &incident.UpdatedAt); err != nil {
		return Incident{}, err
	}
	var ok bool
	if incident.Status, ok = ParseIncidentStatus(status); !ok {
		return Incident{}, corrupt("incident status %s", status)
	}
	if incident.Impact, ok = ParseIncidentImpact(impact); !ok {
		return Incident{}, corrupt("impact %s", impact)
	}
	incident.PageID, incident.MonitorID, incident.Auto, incident.ResolvedAt = page.Ptr(), monitor.Ptr(), platform.Flag(auto), resolved.Ptr()
	return incident, nil
}

// incidentFilter narrows the incident list. Status "" is any status, and
// Unresolved wins over Status.
type incidentFilter struct {
	// The zero value matches no project.
	Projects   app.Projects
	Unresolved bool
	Status     IncidentStatus
	Impact     IncidentImpact
	// Matched against the title, case-insensitively.
	Search string
}

type keyAfter struct {
	Key int64
	ID  string
}

// listIncidents is newest first, ordered by `(started_at, id)` so `after`
// resumes exactly where the previous page stopped. It returns at most limit rows.
func listIncidents(ctx context.Context, db platform.Querier, workspaceID platform.ID, filter *incidentFilter, after *keyAfter, limit int64) ([]Incident, error) {
	clauses := []string{inScope("project_id", 1, filter.Projects)}
	args := scopeArgs(workspaceID, filter.Projects)
	bind := func(value any) int {
		args = append(args, value)
		return len(args)
	}
	switch {
	case filter.Unresolved:
		clauses = append(clauses, "status != 'resolved'")
	case filter.Status != "":
		clauses = append(clauses, fmt.Sprintf("status = $%d", bind(string(filter.Status))))
	}
	if filter.Impact != "" {
		clauses = append(clauses, fmt.Sprintf("impact = $%d", bind(string(filter.Impact))))
	}
	if search := strings.TrimSpace(filter.Search); search != "" {
		clauses = append(clauses, fmt.Sprintf("lower(title) LIKE $%d ESCAPE '\\'", bind(likePattern(search))))
	}
	if after != nil {
		key := bind(after.Key)
		clauses = append(clauses, keysetBefore("started_at", key, bind(after.ID)))
	}
	query := fmt.Sprintf("%s ORDER BY started_at DESC, id DESC LIMIT $%d", incidentSelect(strings.Join(clauses, " AND ")), bind(limit))
	rows, err := db.QueryContext(ctx, query, args...)
	return collect(rows, err, scanIncident)
}

// keysetBefore matches rows after `(key, id)` in `key DESC, id DESC` order.
func keysetBefore(column string, key, id int) string {
	return fmt.Sprintf("(%s < $%d OR (%s = $%d AND id < $%d))", column, key, column, key, id)
}

// likePattern is a LIKE pattern that matches search literally, for `ESCAPE '\'`.
func likePattern(search string) string {
	var escaped strings.Builder
	escaped.WriteByte('%')
	for _, ch := range search {
		if ch == '\\' || ch == '%' || ch == '_' {
			escaped.WriteByte('\\')
		}
		if ch >= 'A' && ch <= 'Z' {
			ch += 'a' - 'A'
		}
		escaped.WriteRune(ch)
	}
	escaped.WriteByte('%')
	return escaped.String()
}

func workspaceIncident(ctx context.Context, db platform.Querier, workspaceID, id platform.ID) (*Incident, error) {
	return optional(scanIncident(db.QueryRowContext(ctx,
		incidentSelect("id = $1 AND "+inScope("project_id", 2, app.AllProjects)), id.String(), workspaceID.String())))
}

func editIncident(ctx context.Context, db platform.Querier, workspaceID, id platform.ID, title string, impact IncidentImpact, now platform.TimestampMillis) (bool, error) {
	count, err := affected(db.ExecContext(ctx,
		"UPDATE incidents SET title = $1, impact = $2, updated_at = $3 WHERE id = $4 AND "+inScope("project_id", 5, app.AllProjects),
		title, string(impact), now.Millis(), id.String(), workspaceID.String()))
	return count > 0, err
}

// editUpdate trusts the caller to have checked that incidentID is in its workspace.
func editUpdate(ctx context.Context, db *platform.Database, incidentID, updateID platform.ID, message string, now platform.TimestampMillis) (bool, error) {
	tx, err := db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	count, err := affected(tx.ExecContext(ctx, "UPDATE incident_updates SET message = $1 WHERE id = $2 AND incident_id = $3",
		message, updateID.String(), incidentID.String()))
	if err != nil || count == 0 {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE incidents SET updated_at = $1 WHERE id = $2", now.Millis(), incidentID.String()); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

const pageIncidents = "(page_id = $1 OR monitor_id IN " +
	"(SELECT monitor_id FROM page_components WHERE page_id = $1))"

// incidentsForPage is a status page's incident history, newest first, in keyset pages.
func incidentsForPage(ctx context.Context, db platform.Querier, pageID platform.ID, after *keyAfter, limit int64) ([]Incident, error) {
	if after != nil {
		rows, err := db.QueryContext(ctx,
			incidentSelect(pageIncidents)+" AND "+keysetBefore("started_at", 2, 3)+" ORDER BY started_at DESC, id DESC LIMIT $4",
			pageID.String(), after.Key, after.ID, limit)
		return collect(rows, err, scanIncident)
	}
	rows, err := db.QueryContext(ctx, incidentSelect(pageIncidents)+" ORDER BY started_at DESC, id DESC LIMIT $2", pageID.String(), limit)
	return collect(rows, err, scanIncident)
}

// openIncidentsForPage lists every unresolved incident of a status page, however old, for its banner.
func openIncidentsForPage(ctx context.Context, db platform.Querier, pageID platform.ID) ([]Incident, error) {
	rows, err := db.QueryContext(ctx,
		incidentSelect(pageIncidents)+" AND status != 'resolved' ORDER BY started_at DESC, id DESC", pageID.String())
	return collect(rows, err, scanIncident)
}

func updatesFor(ctx context.Context, db platform.Querier, incidentIDs []platform.ID) ([]IncidentUpdate, error) {
	if len(incidentIDs) == 0 {
		return nil, nil
	}
	placeholders := make([]string, len(incidentIDs))
	args := make([]any, len(incidentIDs))
	for index, id := range incidentIDs {
		placeholders[index] = fmt.Sprintf("$%d", index+1)
		args[index] = id.String()
	}
	rows, err := db.QueryContext(ctx,
		"SELECT id, incident_id, status, message, created_at FROM incident_updates "+
			"WHERE incident_id IN ("+strings.Join(placeholders, ", ")+") ORDER BY created_at", args...)
	return collect(rows, err, func(row scanner) (IncidentUpdate, error) {
		var update IncidentUpdate
		var status string
		if err := row.Scan(&update.ID, &update.IncidentID, &status, &update.Message, &update.CreatedAt); err != nil {
			return IncidentUpdate{}, err
		}
		var ok bool
		if update.Status, ok = ParseIncidentStatus(status); !ok {
			return IncidentUpdate{}, corrupt("incident status %s", status)
		}
		return update, nil
	})
}

func insertIncident(ctx context.Context, tx platform.Querier, incident *Incident, update *IncidentUpdate) error {
	_, err := tx.ExecContext(ctx,
		"INSERT INTO incidents (id, project_id, page_id, monitor_id, title, status, impact, auto, started_at, resolved_at, created_at, updated_at) "+
			"VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)",
		incident.ID.String(), incident.ProjectID.String(), nullID(incident.PageID), nullID(incident.MonitorID), incident.Title,
		string(incident.Status), string(incident.Impact), platform.Bit(incident.Auto), incident.StartedAt.Millis(),
		nullMillis(incident.ResolvedAt), incident.CreatedAt.Millis(), incident.UpdatedAt.Millis())
	if err != nil {
		return err
	}
	return insertUpdate(ctx, tx, update)
}

func insertUpdate(ctx context.Context, tx platform.Querier, update *IncidentUpdate) error {
	_, err := tx.ExecContext(ctx,
		"INSERT INTO incident_updates (id, incident_id, status, message, created_at) VALUES ($1, $2, $3, $4, $5)",
		update.ID.String(), update.IncidentID.String(), string(update.Status), update.Message, update.CreatedAt.Millis())
	return err
}

func applyIncidentStatus(ctx context.Context, tx platform.Querier, id platform.ID, status IncidentStatus, resolvedAt *int64, now int64) error {
	_, err := tx.ExecContext(ctx,
		"UPDATE incidents SET status = $1, resolved_at = $2, updated_at = $3 WHERE id = $4",
		string(status), nullInt(resolvedAt), now, id.String())
	return err
}

type Maintenance struct {
	ID        platform.ID
	ProjectID platform.ID
	PageID    *platform.ID
	Title     string
	Message   string
	// StartsAt and EndsAt are the first run of the window.
	StartsAt   platform.TimestampMillis
	EndsAt     platform.TimestampMillis
	Repeat     Repeat
	MonitorIDs []platform.ID
	CreatedAt  platform.TimestampMillis
}

// Occurrence is the run of the window that covers now, or else the next run.
// A window that does not repeat has only its first run. It agrees with inMaintenanceSQL.
func (m *Maintenance) Occurrence(now platform.TimestampMillis) (start, end platform.TimestampMillis) {
	every, length := m.Repeat.Millis(), m.EndsAt.Millis()-m.StartsAt.Millis()
	if every == 0 || now <= m.EndsAt {
		return m.StartsAt, m.EndsAt
	}
	first := m.StartsAt.Millis()
	run := first + (now.Millis()-first)/every*every
	if now.Millis()-run > length {
		run += every
	}
	return platform.FromMillis(run), platform.FromMillis(run + length)
}

const maintenanceColumns = "id, project_id, page_id, title, message, starts_at, ends_at, repeat_ms, created_at"

func scanMaintenance(row scanner) (Maintenance, error) {
	var maintenance Maintenance
	var page platform.NullID
	var every int64
	err := row.Scan(&maintenance.ID, &maintenance.ProjectID, &page, &maintenance.Title, &maintenance.Message,
		&maintenance.StartsAt, &maintenance.EndsAt, &every, &maintenance.CreatedAt)
	maintenance.PageID = page.Ptr()
	maintenance.Repeat = repeatOfMillis(every)
	return maintenance, err
}

func scanID(row scanner) (platform.ID, error) {
	var id platform.ID
	return id, row.Scan(&id)
}

// withMonitorIDs runs after the list query's rows are closed, so a
// transaction's single connection is free.
func withMonitorIDs(ctx context.Context, db platform.Querier, maintenances []Maintenance, err error) ([]Maintenance, error) {
	if err != nil {
		return nil, err
	}
	for index := range maintenances {
		rows, err := db.QueryContext(ctx, "SELECT monitor_id FROM maintenance_monitors WHERE maintenance_id = $1", maintenances[index].ID.String())
		if maintenances[index].MonitorIDs, err = collect(rows, err, scanID); err != nil {
			return nil, err
		}
	}
	return maintenances, nil
}

func listMaintenances(ctx context.Context, db platform.Querier, workspaceID platform.ID, projects app.Projects) ([]Maintenance, error) {
	rows, err := db.QueryContext(ctx,
		"SELECT "+maintenanceColumns+" FROM maintenances "+
			"WHERE "+inScope("project_id", 1, projects)+" ORDER BY starts_at DESC", scopeArgs(workspaceID, projects)...)
	maintenances, err := collect(rows, err, scanMaintenance)
	return withMonitorIDs(ctx, db, maintenances, err)
}

func maintenancesForPage(ctx context.Context, db platform.Querier, pageID platform.ID) ([]Maintenance, error) {
	rows, err := db.QueryContext(ctx,
		"SELECT "+maintenanceColumns+" FROM maintenances "+
			"WHERE page_id = $1 ORDER BY starts_at DESC LIMIT 20", pageID.String())
	maintenances, err := collect(rows, err, scanMaintenance)
	return withMonitorIDs(ctx, db, maintenances, err)
}

func workspaceMaintenance(ctx context.Context, db platform.Querier, workspaceID, id platform.ID) (*Maintenance, error) {
	maintenance, err := optional(scanMaintenance(db.QueryRowContext(ctx,
		"SELECT "+maintenanceColumns+" FROM maintenances "+
			"WHERE id = $1 AND "+inScope("project_id", 2, app.AllProjects), id.String(), workspaceID.String())))
	if err != nil || maintenance == nil {
		return nil, err
	}
	found, err := withMonitorIDs(ctx, db, []Maintenance{*maintenance}, nil)
	if err != nil {
		return nil, err
	}
	return &found[0], nil
}

func linkMaintenanceMonitors(ctx context.Context, tx platform.Querier, maintenance *Maintenance) error {
	for _, monitorID := range maintenance.MonitorIDs {
		_, err := tx.ExecContext(ctx, "INSERT INTO maintenance_monitors (maintenance_id, monitor_id) VALUES ($1, $2)",
			maintenance.ID.String(), monitorID.String())
		if err != nil {
			return err
		}
	}
	return nil
}

func insertMaintenance(ctx context.Context, db *platform.Database, maintenance *Maintenance) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx,
		"INSERT INTO maintenances (id, project_id, page_id, title, message, starts_at, ends_at, repeat_ms, created_at, updated_at) "+
			"VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $9)",
		maintenance.ID.String(), maintenance.ProjectID.String(), nullID(maintenance.PageID), maintenance.Title, maintenance.Message,
		maintenance.StartsAt.Millis(), maintenance.EndsAt.Millis(), maintenance.Repeat.Millis(), maintenance.CreatedAt.Millis())
	if err != nil {
		return err
	}
	if err := linkMaintenanceMonitors(ctx, tx, maintenance); err != nil {
		return err
	}
	return tx.Commit()
}

func updateMaintenance(ctx context.Context, db *platform.Database, maintenance *Maintenance, now platform.TimestampMillis) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx,
		"UPDATE maintenances SET page_id = $1, title = $2, message = $3, starts_at = $4, ends_at = $5, repeat_ms = $6, updated_at = $7 "+
			"WHERE id = $8",
		nullID(maintenance.PageID), maintenance.Title, maintenance.Message, maintenance.StartsAt.Millis(),
		maintenance.EndsAt.Millis(), maintenance.Repeat.Millis(), now.Millis(), maintenance.ID.String())
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM maintenance_monitors WHERE maintenance_id = $1", maintenance.ID.String()); err != nil {
		return err
	}
	if err := linkMaintenanceMonitors(ctx, tx, maintenance); err != nil {
		return err
	}
	return tx.Commit()
}

func inMaintenance(ctx context.Context, db platform.Querier, monitorID platform.ID, now int64) (bool, error) {
	var count int64
	err := db.QueryRowContext(ctx, "SELECT COUNT(*) AS n FROM monitors m WHERE m.id = $1 AND "+inMaintenanceSQL, monitorID.String(), now).Scan(&count)
	return count > 0, err
}

// Channel is a notification channel of a workspace.
type Channel struct {
	ID          platform.ID
	WorkspaceID platform.ID
	Name        string
	Provider    string
	// Plaintext here, sealed in `config_json`. nil when the stored value does
	// not open with OWLEE_APP_KEY.
	Config  map[string]any
	Enabled bool
	// Gets new and regressed error-tracking issues.
	ErrorIssues bool
	CreatedAt   platform.TimestampMillis
}

func (c *Channel) configText(name string) (string, bool) {
	value, ok := c.Config[name].(string)
	return value, ok
}

const channelColumns = "n.id, n.workspace_id, n.name, n.provider, n.config_json, n.enabled, n.error_issues, n.created_at"

// Channel configs hold webhook URLs and signing secrets, which are
// credentials, so the column is sealed per channel id.
func channelAAD(id platform.ID) []byte {
	return []byte("notifications.config_json:" + id.String())
}

func sealChannelConfig(key platform.AppKey, channel *Channel) (string, error) {
	if channel.Config == nil {
		return "", errors.New("an unreadable channel config cannot be saved")
	}
	return secretbox.Seal(key, channelAAD(channel.ID), jsonText(channel.Config)), nil
}

func scanChannel(key platform.AppKey) func(scanner) (Channel, error) {
	return func(row scanner) (Channel, error) {
		var channel Channel
		var stored string
		var enabled, errorIssues int64
		if err := row.Scan(&channel.ID, &channel.WorkspaceID, &channel.Name, &channel.Provider, &stored, &enabled, &errorIssues, &channel.CreatedAt); err != nil {
			return Channel{}, err
		}
		if plaintext, ok := secretbox.Open(key, channelAAD(channel.ID), stored); ok {
			var value any
			if json.Unmarshal([]byte(plaintext), &value) == nil {
				// Only an object has fields to read. Any other JSON value reads as no fields.
				channel.Config, _ = value.(map[string]any)
				if channel.Config == nil {
					channel.Config = map[string]any{}
				}
			}
		}
		if channel.Config == nil {
			slog.Warn("a notification channel config does not open with OWLEE_APP_KEY; an editor must enter it again", "channel", channel.ID.String())
		}
		channel.Enabled, channel.ErrorIssues = platform.Flag(enabled), platform.Flag(errorIssues)
		return channel, nil
	}
}

func listChannels(ctx context.Context, db platform.Querier, key platform.AppKey, workspaceID platform.ID) ([]Channel, error) {
	rows, err := db.QueryContext(ctx,
		"SELECT "+channelColumns+" FROM notifications n WHERE n.workspace_id = $1 ORDER BY lower(n.name)", workspaceID.String())
	return collect(rows, err, scanChannel(key))
}

func workspaceChannel(ctx context.Context, db platform.Querier, key platform.AppKey, workspaceID, id platform.ID) (*Channel, error) {
	return optional(scanChannel(key)(db.QueryRowContext(ctx,
		"SELECT "+channelColumns+" FROM notifications n WHERE n.id = $1 AND n.workspace_id = $2", id.String(), workspaceID.String())))
}

func channelMonitors(ctx context.Context, db platform.Querier, id platform.ID) ([]platform.ID, error) {
	rows, err := db.QueryContext(ctx, "SELECT monitor_id FROM notification_monitors WHERE notification_id = $1", id.String())
	return collect(rows, err, scanID)
}

func linkChannelMonitors(ctx context.Context, tx platform.Querier, channelID platform.ID, monitorIDs []platform.ID) error {
	for _, monitorID := range monitorIDs {
		_, err := tx.ExecContext(ctx, "INSERT INTO notification_monitors (notification_id, monitor_id) VALUES ($1, $2)",
			channelID.String(), monitorID.String())
		if err != nil {
			return err
		}
	}
	return nil
}

func insertChannel(ctx context.Context, db *platform.Database, key platform.AppKey, channel *Channel, monitorIDs []platform.ID) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	sealed, err := sealChannelConfig(key, channel)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx,
		"INSERT INTO notifications (id, workspace_id, name, provider, config_json, enabled, error_issues, created_at, updated_at) "+
			"VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $8)",
		channel.ID.String(), channel.WorkspaceID.String(), channel.Name, channel.Provider, sealed,
		platform.Bit(channel.Enabled), platform.Bit(channel.ErrorIssues), channel.CreatedAt.Millis())
	if err != nil {
		return err
	}
	if err := linkChannelMonitors(ctx, tx, channel.ID, monitorIDs); err != nil {
		return err
	}
	return tx.Commit()
}

func updateChannel(ctx context.Context, db *platform.Database, key platform.AppKey, channel *Channel, monitorIDs []platform.ID, now platform.TimestampMillis) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	sealed, err := sealChannelConfig(key, channel)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx,
		"UPDATE notifications SET name = $1, provider = $2, config_json = $3, enabled = $4, error_issues = $5, updated_at = $6 WHERE id = $7",
		channel.Name, channel.Provider, sealed, platform.Bit(channel.Enabled), platform.Bit(channel.ErrorIssues), now.Millis(), channel.ID.String())
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM notification_monitors WHERE notification_id = $1", channel.ID.String()); err != nil {
		return err
	}
	if err := linkChannelMonitors(ctx, tx, channel.ID, monitorIDs); err != nil {
		return err
	}
	return tx.Commit()
}

func deleteChannel(ctx context.Context, db platform.Querier, workspaceID, id platform.ID) (bool, error) {
	count, err := affected(db.ExecContext(ctx, "DELETE FROM notifications WHERE id = $1 AND workspace_id = $2", id.String(), workspaceID.String()))
	return count > 0, err
}

// channelsForMonitor lists the enabled channels of the project's workspace
// that want events about monitorID: those linked to it, and those linked to no monitor.
func channelsForMonitor(ctx context.Context, db platform.Querier, key platform.AppKey, projectID platform.ID, monitorID *platform.ID) ([]Channel, error) {
	monitor := ""
	if monitorID != nil {
		monitor = monitorID.String()
	}
	rows, err := db.QueryContext(ctx,
		"SELECT "+channelColumns+" FROM notifications n "+
			"WHERE n.enabled = 1 "+
			"AND n.workspace_id = (SELECT workspace_id FROM projects WHERE id = $1) "+
			"AND ( "+
			"NOT EXISTS (SELECT 1 FROM notification_monitors nm WHERE nm.notification_id = n.id) "+
			"OR EXISTS (SELECT 1 FROM notification_monitors nm WHERE nm.notification_id = n.id AND nm.monitor_id = $2) "+
			")", projectID.String(), monitor)
	return collect(rows, err, scanChannel(key))
}

func channelByID(ctx context.Context, db platform.Querier, key platform.AppKey, id platform.ID) (*Channel, error) {
	return optional(scanChannel(key)(db.QueryRowContext(ctx, "SELECT "+channelColumns+" FROM notifications n WHERE n.id = $1", id.String())))
}

// insertPendingDelivery records a delivery as pending. With attempts 1 its
// first attempt holds it until nextAttemptAt, and a crash before
// settleDelivery leaves it for a retry. With attempts 0 nothing holds it, and
// the retry sends it from nextAttemptAt.
func insertPendingDelivery(ctx context.Context, db platform.Querier, id, notificationID platform.ID, monitorID, incidentID *platform.ID, event, payloadJSON string, now platform.TimestampMillis, attempts int64, nextAttemptAt platform.TimestampMillis) error {
	_, err := db.ExecContext(ctx,
		"INSERT INTO notification_deliveries "+
			"(id, notification_id, monitor_id, incident_id, event, status, created_at, attempts, next_attempt_at, payload_json) "+
			"VALUES ($1, $2, $3, $4, $5, 'pending', $6, $7, $8, $9)",
		id.String(), notificationID.String(), nullID(monitorID), nullID(incidentID), event, now.Millis(), attempts, nextAttemptAt.Millis(), payloadJSON)
	return err
}

// settleDelivery keeps the delivery pending when nextAttemptAt is set.
// Without it the delivery is final and its payload is dropped.
func settleDelivery(ctx context.Context, db platform.Querier, id platform.ID, status string, reason *string, nextAttemptAt *platform.TimestampMillis) error {
	_, err := db.ExecContext(ctx,
		"UPDATE notification_deliveries SET status = $1, error = $2, next_attempt_at = $3, "+
			"payload_json = CASE WHEN $1 = 'pending' THEN payload_json ELSE NULL END "+
			"WHERE id = $4",
		status, nullText(reason), nullMillis(nextAttemptAt), id.String())
	return err
}

// dueDelivery is a pending delivery whose next attempt is due.
type dueDelivery struct {
	ID             platform.ID
	NotificationID platform.ID
	Attempts       int64
	NextAttemptAt  int64
	PayloadJSON    string
}

func dueDeliveries(ctx context.Context, db platform.Querier, now, limit int64) ([]dueDelivery, error) {
	rows, err := db.QueryContext(ctx,
		"SELECT id, notification_id, attempts, next_attempt_at, payload_json FROM notification_deliveries "+
			"WHERE status = 'pending' AND next_attempt_at <= $1 AND payload_json IS NOT NULL "+
			"ORDER BY next_attempt_at LIMIT $2", now, limit)
	return collect(rows, err, func(row scanner) (dueDelivery, error) {
		var due dueDelivery
		return due, row.Scan(&due.ID, &due.NotificationID, &due.Attempts, &due.NextAttemptAt, &due.PayloadJSON)
	})
}

// claimDelivery takes a due delivery for one attempt. It is false when another worker took it first.
func claimDelivery(ctx context.Context, db platform.Querier, id platform.ID, dueAt, leaseUntil int64) (bool, error) {
	count, err := affected(db.ExecContext(ctx,
		"UPDATE notification_deliveries SET attempts = attempts + 1, next_attempt_at = $1 "+
			"WHERE id = $2 AND status = 'pending' AND next_attempt_at = $3", leaseUntil, id.String(), dueAt))
	return count == 1, err
}

type Delivery struct {
	ID       platform.ID
	Event    string
	Status   string
	Error    *string
	Attempts int64
	// Set while the delivery waits for a retry.
	NextAttemptAt *platform.TimestampMillis
	CreatedAt     platform.TimestampMillis
}

func recentDeliveries(ctx context.Context, db platform.Querier, notificationID platform.ID) ([]Delivery, error) {
	rows, err := db.QueryContext(ctx,
		"SELECT id, notification_id, event, status, error, attempts, next_attempt_at, created_at "+
			"FROM notification_deliveries WHERE notification_id = $1 ORDER BY created_at DESC LIMIT 8", notificationID.String())
	return collect(rows, err, func(row scanner) (Delivery, error) {
		var delivery Delivery
		var notification platform.ID
		var reason sql.NullString
		var next platform.NullTimestamp
		err := row.Scan(&delivery.ID, &notification, &delivery.Event, &delivery.Status, &reason, &delivery.Attempts, &next, &delivery.CreatedAt)
		delivery.Error, delivery.NextAttemptAt = stringPtr(reason), next.Ptr()
		return delivery, err
	})
}

type auditRow struct {
	ID           platform.ID
	Action       string
	ResourceType string
	ResourceID   *string
	OccurredAt   platform.TimestampMillis
}

func recentAudit(ctx context.Context, db platform.Querier, workspaceID platform.ID, limit int64) ([]auditRow, error) {
	rows, err := db.QueryContext(ctx,
		"SELECT id, actor_id, action, resource_type, resource_id, occurred_at FROM audit_events "+
			"WHERE workspace_id = $1 ORDER BY occurred_at DESC LIMIT $2", workspaceID.String(), limit)
	return collect(rows, err, func(row scanner) (auditRow, error) {
		var audit auditRow
		var actor platform.NullID
		var resource sql.NullString
		err := row.Scan(&audit.ID, &actor, &audit.Action, &audit.ResourceType, &resource, &audit.OccurredAt)
		audit.ResourceID = stringPtr(resource)
		return audit, err
	})
}

// releaseSchedulerLock gives up the lock if owner holds it.
func releaseSchedulerLock(ctx context.Context, db platform.Querier, owner string) error {
	_, err := db.ExecContext(ctx, "DELETE FROM scheduler_lock WHERE id = 1 AND owner = $1", owner)
	return err
}

func trySchedulerLock(ctx context.Context, db platform.Querier, owner string, now int64) (bool, error) {
	var winner string
	err := db.QueryRowContext(ctx,
		"INSERT INTO scheduler_lock (id, owner, expires_at) VALUES (1, $1, $2) "+
			"ON CONFLICT (id) DO UPDATE SET owner = EXCLUDED.owner, expires_at = EXCLUDED.expires_at "+
			"WHERE scheduler_lock.expires_at < $3 OR scheduler_lock.owner = $1 "+
			"RETURNING owner", owner, now+30_000, now).Scan(&winner)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}
