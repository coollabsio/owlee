package errortrack

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// The issue feed, the issue page, an issue's events, and the privacy reads.

type issueQuery struct {
	workspaceID platform.ID
	visible     visibleApps
	// Empty means every project of the workspace.
	projectID string
	// Empty means every app.
	appID       string
	status      string
	search      string
	environment string
	since       string
	sort        string
	// `asc` or `desc`. Empty means the sort's own direction.
	order string
}

type tagValue struct {
	Value string `json:"value"`
	Count int64  `json:"count"`
}

// tagGroup is one tag key and its most common values across the matched events.
type tagGroup struct {
	Key    string     `json:"key"`
	Values []tagValue `json:"values"`
}

type issueAnalytics struct {
	latestPayload  *string
	latestReplayID *string
	latestTraceID  *string
	histogram      []int64
	users          int64
	periodEvents   int64
	tags           []tagGroup
}

const (
	tagKeyLimit   = 10
	tagValueLimit = 4
)

// Issues with their app and its project, for workspace filters.
const issueSource = `issues i
         JOIN error_apps a ON a.id = i.app_id
         JOIN projects pr ON pr.id = a.project_id`

// Every feed filter except status. issueFilterBinds returns its binds in order.
const issueFilters = `pr.workspace_id = ?
           AND (? = '' OR a.project_id = ?)
           AND (? = '' OR i.app_id = ?)
           AND (? = '' OR lower(i.title) LIKE ? ESCAPE '\' OR lower(COALESCE(i.culprit, '')) LIKE ? ESCAPE '\' OR lower(COALESCE(i.short_id, '')) LIKE ? ESCAPE '\')
           AND (? = '' OR EXISTS (SELECT 1 FROM events ev WHERE ev.issue_id = i.id AND ev.environment = ?))
           AND (? = '' OR EXISTS (SELECT 1 FROM events ev WHERE ev.issue_id = i.id AND ev.timestamp >= ?))`

func allIssueFilters() string {
	return issueFilters + " AND " + visibleFilter("i.app_id")
}

func flag(set bool) string {
	if set {
		return "1"
	}
	return ""
}

func issueFilterBinds(query *issueQuery, since string) []any {
	like := likePattern(query.search)
	return append([]any{
		query.workspaceID.String(),
		query.projectID, query.projectID,
		query.appID, query.appID,
		flag(strings.TrimSpace(query.search) != ""), like, like, like,
		query.environment, query.environment,
		flag(since != ""), since,
	}, query.visible.binds()...)
}

type issueCounts struct {
	Unresolved int64 `json:"unresolved"`
	Resolved   int64 `json:"resolved"`
	Ignored    int64 `json:"ignored"`
}

type issuePage struct {
	issues []issueRow
	// Counts per status under the same filters, ignoring the status filter.
	counts     issueCounts
	nextCursor *string
}

// The two stats of an issue row, each read from events_issue_stats. They take
// the since flag and the since bound, twice.
const issueStats = `CAST(CASE WHEN ? = '' THEN i.event_count
                     ELSE (SELECT COUNT(*) FROM events ev WHERE ev.issue_id = i.id AND ev.timestamp >= ?)
                END AS BIGINT) AS period_event_count,
                CAST((SELECT COUNT(DISTINCT ev.user_key) FROM events ev
                      WHERE ev.issue_id = i.id AND ev.user_key != '' AND (? = '' OR ev.timestamp >= ?)) AS BIGINT) AS user_count`

// issueSort is one order of the feed. Each breaks ties by id in the same
// direction, so `(key, id)` is a total order a cursor can resume from.
type issueSort struct {
	// The sort key: an expression over the issue `i`, or the name of a stat.
	key string
	// The key is one of issueStats.
	stat bool
	// The direction when the request names none.
	ascending bool
	numeric   bool
	cursor    func(issue *issueRow) app.Cursor
}

func parseIssueSort(sort string) issueSort {
	switch sort {
	case "age", "first_seen":
		return issueSort{"i.first_seen", false, true, false, func(i *issueRow) app.Cursor { return app.TextCursor(i.FirstSeen, i.ID) }}
	case "events":
		return issueSort{"period_event_count", true, false, true, func(i *issueRow) app.Cursor { return app.IntCursor(i.PeriodEventCount, i.ID) }}
	case "users":
		return issueSort{"user_count", true, false, true, func(i *issueRow) app.Cursor { return app.IntCursor(i.UserCount, i.ID) }}
	case "title":
		return issueSort{"i.title", false, true, false, func(i *issueRow) app.Cursor { return app.TextCursor(i.Title, i.ID) }}
	case "priority":
		return issueSort{"CAST(CASE i.level WHEN 'fatal' THEN 2 WHEN 'error' THEN 1 ELSE 0 END AS BIGINT)", false, false, true,
			func(i *issueRow) app.Cursor { return app.IntCursor(priorityRank(i.Level), i.ID) }}
	}
	return issueSort{"i.last_seen", false, false, false, func(i *issueRow) app.Cursor { return app.TextCursor(i.LastSeen, i.ID) }}
}

func listIssues(ctx context.Context, db platform.Querier, query *issueQuery, paging app.Paging) (*issuePage, error) {
	since := sinceBound(query.since)
	sinceFlag := flag(since != "")
	filters := issueFilterBinds(query, since)
	order := parseIssueSort(query.sort)
	var after []any
	if order.numeric {
		key, id, ok, err := paging.IntAfter()
		if err != nil {
			return nil, err
		}
		if ok {
			after = []any{key, key, id}
		}
	} else {
		key, id, ok, err := paging.TextAfter()
		if err != nil {
			return nil, err
		}
		if ok {
			after = []any{key, key, id}
		}
	}
	ascending := order.ascending
	switch query.order {
	case "asc":
		ascending = true
	case "desc":
		ascending = false
	}
	direction, past := "DESC", "<"
	if ascending {
		direction, past = "ASC", ">"
	}
	// The inner query picks the page. The stats read every event of an issue
	// in the range, so only a sort by a stat computes them for every issue:
	// any other sort computes them for the issues of the page.
	picked, column, stats := order.key+" AS sort_key", "sort_key", issueStats
	if order.stat {
		picked, column, stats = issueStats, order.key, "page.period_event_count, page.user_count"
	}
	keyset := "1 = 1"
	if after != nil {
		keyset = "(t." + column + " " + past + " ? OR (t." + column + " = ? AND t.id " + past + " ?))"
	}
	args := []any{sinceFlag, since, sinceFlag, since, query.status, query.status}
	args = append(args, filters...)
	args = append(args, after...)
	args = append(args, paging.Fetch())
	rows, err := db.QueryContext(ctx, statement(
		`SELECT `+issueColumns+`,
                `+stats+`
         FROM (SELECT t.* FROM (SELECT i.id, `+picked+`
                                FROM `+issueSource+`
                                WHERE (? = '' OR i.status = ?)
                                  AND `+allIssueFilters()+`) t
               WHERE `+keyset+`
               ORDER BY t.`+column+` `+direction+`, t.id `+direction+`
               LIMIT ?) page
         JOIN issues i ON i.id = page.id
         JOIN error_apps a ON a.id = i.app_id
         ORDER BY page.`+column+` `+direction+`, page.id `+direction), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	issues := []issueRow{}
	for rows.Next() {
		var periodEvents, users int64
		issue, err := scanIssue(rows, &periodEvents, &users)
		if err != nil {
			return nil, err
		}
		issue.PeriodEventCount = periodEvents
		issue.UserCount = users
		issues = append(issues, *issue)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	page := app.Finish(paging, issues, func(issue issueRow) app.Cursor { return order.cursor(&issue) })
	if err := attachTrends(ctx, db, page.Items); err != nil {
		return nil, err
	}

	result := &issuePage{issues: page.Items, nextCursor: page.NextCursor}
	counts, err := db.QueryContext(ctx, statement(
		`SELECT i.status, CAST(COUNT(*) AS BIGINT) AS total
         FROM `+issueSource+`
         WHERE `+allIssueFilters()+`
         GROUP BY i.status`), filters...)
	if err != nil {
		return nil, err
	}
	defer counts.Close()
	for counts.Next() {
		var status string
		var total int64
		if err := counts.Scan(&status, &total); err != nil {
			return nil, err
		}
		switch status {
		case "unresolved":
			result.counts.Unresolved = total
		case "resolved":
			result.counts.Resolved = total
		case "ignored":
			result.counts.Ignored = total
		}
	}
	return result, counts.Err()
}

// listEnvironments is the environments of the workspace's events, narrowed
// like the issue feed. It steps from one environment of an app to the next
// through events_app_environment, so it reads one index entry for each
// environment and not one for each event.
func listEnvironments(ctx context.Context, db platform.Querier, workspaceID platform.ID, visible visibleApps, projectID, appID string) ([]string, error) {
	args := append([]any{workspaceID.String(), projectID, projectID, appID, appID}, visible.binds()...)
	rows, err := db.QueryContext(ctx, statement(
		`WITH RECURSIVE seen (app_id, environment) AS (
             SELECT a.id, (SELECT e.environment FROM events e
                           WHERE e.app_id = a.id AND e.environment > ''
                           ORDER BY e.environment LIMIT 1)
             FROM error_apps a
             JOIN projects pr ON pr.id = a.project_id
             WHERE pr.workspace_id = ?
               AND (? = '' OR a.project_id = ?)
               AND (? = '' OR a.id = ?)
               AND `+visibleFilter("a.id")+`
             UNION ALL
             SELECT s.app_id, (SELECT e.environment FROM events e
                               WHERE e.app_id = s.app_id AND e.environment > s.environment
                               ORDER BY e.environment LIMIT 1)
             FROM seen s
             WHERE s.environment IS NOT NULL
         )
         SELECT DISTINCT environment FROM seen WHERE environment IS NOT NULL ORDER BY environment`), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	environments := []string{}
	for rows.Next() {
		var environment string
		if err := rows.Scan(&environment); err != nil {
			return nil, err
		}
		environments = append(environments, environment)
	}
	return environments, rows.Err()
}

const issueColumns = `i.id, i.app_id, a.name AS app_name, a.slug AS app_slug,
                i.title, i.culprit, i.status, i.level, i.platform, i.environment, i.release,
                i.first_seen, i.last_seen, i.event_count, i.short_id, i.unhandled`

// scanIssue reads issueColumns, then extra into the columns that follow them.
func scanIssue(row rowScanner, extra ...any) (*issueRow, error) {
	var issue issueRow
	var culprit, platformName, environment, release, shortID sql.NullString
	var unhandled int64
	dest := append([]any{&issue.ID, &issue.AppID, &issue.AppName, &issue.AppSlug, &issue.Title, &culprit,
		&issue.Status, &issue.Level, &platformName, &environment, &release,
		&issue.FirstSeen, &issue.LastSeen, &issue.EventCount, &shortID, &unhandled}, extra...)
	if err := row.Scan(dest...); err != nil {
		return nil, err
	}
	issue.Culprit = nullable(culprit)
	issue.Platform = nullable(platformName)
	issue.Environment = nullable(environment)
	issue.Release = nullable(release)
	issue.ShortID = shortID.String
	issue.Unhandled = unhandled != 0
	issue.Priority = priorityFor(issue.Level)
	issue.PeriodEventCount = issue.EventCount
	issue.Trend24h = make([]int64, 24)
	issue.Trend14d = make([]int64, 14)
	return &issue, nil
}

// getIssue matches the id or the short id. 404 unless the issue's app is in the workspace.
func getIssue(ctx context.Context, db platform.Querier, workspaceID platform.ID, id string) (*issueRow, error) {
	issue, err := scanIssue(db.QueryRowContext(ctx, statement(
		`SELECT `+issueColumns+` FROM `+issueSource+`
             WHERE (i.id = ? OR i.short_id = ?) AND pr.workspace_id = ?`), id, id, workspaceID.String()))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, app.NotFound()
	}
	return issue, err
}

// Keeps a statement to the apps of one workspace. Binds the workspace id.
const inWorkspace = `app_id IN (SELECT a.id FROM error_apps a
         JOIN projects pr ON pr.id = a.project_id WHERE pr.workspace_id = ?)`

func updateIssueStatus(ctx context.Context, db platform.Querier, workspaceID platform.ID, id, status string) (*issueRow, error) {
	if err := checkIssueStatus(status); err != nil {
		return nil, err
	}
	issue, err := getIssue(ctx, db, workspaceID, id)
	if err != nil {
		return nil, err
	}
	if _, err := db.ExecContext(ctx, statement("UPDATE issues SET status = ? WHERE id = ?"), status, issue.ID); err != nil {
		return nil, err
	}
	return getIssue(ctx, db, workspaceID, issue.ID)
}

func checkIssueStatus(status string) error {
	switch status {
	case "unresolved", "resolved", "ignored":
		return nil
	}
	return app.BadRequest("Status must be unresolved, resolved, or ignored")
}

type storedEvent struct {
	appID    string
	replayID *string
	traceID  *string
	payload  string
}

func getEvent(ctx context.Context, db platform.Querier, workspaceID platform.ID, visible visibleApps, id string) (*storedEvent, error) {
	args := append([]any{id, workspaceID.String()}, visible.binds()...)
	var event storedEvent
	var replayID, traceID sql.NullString
	err := db.QueryRowContext(ctx, statement(
		"SELECT app_id, replay_id, trace_id, payload FROM events WHERE id = ? AND "+inWorkspace+" AND "+visibleFilter("app_id")),
		args...).Scan(&event.appID, &replayID, &traceID, &event.payload)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, app.NotFound()
	}
	event.replayID = nullable(replayID)
	event.traceID = nullable(traceID)
	return &event, err
}

// edgeEventIDs is the oldest and newest stored events of an issue, ignoring any filter.
func edgeEventIDs(ctx context.Context, db platform.Querier, issueID string) (first, latest *string, err error) {
	var firstID, latestID sql.NullString
	err = db.QueryRowContext(ctx, statement(
		`SELECT
            (SELECT id FROM events WHERE issue_id = ? ORDER BY timestamp ASC, id ASC LIMIT 1) AS first_id,
            (SELECT id FROM events WHERE issue_id = ? ORDER BY timestamp DESC, id DESC LIMIT 1) AS latest_id`),
		issueID, issueID).Scan(&firstID, &latestID)
	return nullable(firstID), nullable(latestID), err
}

func likePattern(search string) string {
	var escaped strings.Builder
	for _, ch := range asciiLower(strings.TrimSpace(search)) {
		if ch == '\\' || ch == '%' || ch == '_' {
			escaped.WriteByte('\\')
		}
		escaped.WriteRune(ch)
	}
	return "%" + escaped.String() + "%"
}

// updateManyStatus counts the issues it changed. Ids outside the workspace or
// the visible apps match nothing.
func updateManyStatus(ctx context.Context, db platform.Querier, workspaceID platform.ID, visible visibleApps, ids []string, status string) (int64, error) {
	if err := checkIssueStatus(status); err != nil {
		return 0, err
	}
	query := statement("UPDATE issues SET status = ? WHERE (id = ? OR short_id = ?) AND " + inWorkspace + " AND " + visibleFilter("app_id"))
	var updated int64
	for _, id := range ids {
		args := append([]any{status, id, id, workspaceID.String()}, visible.binds()...)
		result, err := db.ExecContext(ctx, query, args...)
		if err != nil {
			return 0, err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return 0, err
		}
		updated += count
	}
	return updated, nil
}

// deleteIssues deletes the issues and their events. Ids outside the workspace
// or the visible apps are skipped.
func deleteIssues(ctx context.Context, db *platform.Database, workspaceID platform.ID, visible visibleApps, ids []string) (int64, error) {
	find := statement("SELECT id FROM issues WHERE (id = ? OR short_id = ?) AND " + inWorkspace + " AND " + visibleFilter("app_id"))
	deleteEvents := statement("DELETE FROM events WHERE issue_id = ?")
	deleteIssue := statement("DELETE FROM issues WHERE id = ?")
	tx, err := db.BeginImmediate(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var deleted int64
	for _, id := range ids {
		var issueID string
		err := tx.QueryRowContext(ctx, find, append([]any{id, id, workspaceID.String()}, visible.binds()...)...).Scan(&issueID)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, deleteEvents, issueID); err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, deleteIssue, issueID); err != nil {
			return 0, err
		}
		deleted++
	}
	return deleted, tx.Commit()
}

func loadIssueAnalytics(ctx context.Context, db platform.Querier, issueID, timeRange, environment, search string) (*issueAnalytics, error) {
	rows, err := db.QueryContext(ctx, statement(
		`SELECT id, timestamp, level, title, environment, release, user_key, payload, replay_id,
         trace_id FROM events WHERE issue_id = ? ORDER BY timestamp DESC LIMIT 1000`), issueID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	start, ranged := sinceTime(timeRange)
	needle := asciiLower(strings.TrimSpace(search))
	count := bucketCount(timeRange)
	histogramStart := start
	if !ranged {
		histogramStart = time.Now().Add(-14 * 24 * time.Hour)
	}
	analytics := &issueAnalytics{histogram: make([]int64, count)}
	users := map[string]struct{}{}
	tags := map[string]map[string]int64{}
	for rows.Next() {
		var id, timestamp, level, title, payload string
		var eventEnvironment, release, userKey, replayID, traceID sql.NullString
		if err := rows.Scan(&id, &timestamp, &level, &title, &eventEnvironment, &release, &userKey, &payload, &replayID, &traceID); err != nil {
			return nil, err
		}
		if environment != "" && (!eventEnvironment.Valid || eventEnvironment.String != environment) {
			continue
		}
		if needle != "" && !strings.Contains(asciiLower(title), needle) {
			continue
		}
		parsed, parsedOK := parseRFC3339(timestamp)
		if ranged && parsedOK && parsed.Before(start) {
			continue
		}
		analytics.periodEvents++
		if userKey.String != "" {
			users[userKey.String] = struct{}{}
		}
		if parsedOK {
			if index, ok := bucketIndex(parsed, histogramStart, count); ok {
				analytics.histogram[index]++
			}
		}
		for _, tag := range storedTags([]byte(payload)) {
			if tags[tag.Key] == nil {
				tags[tag.Key] = map[string]int64{}
			}
			tags[tag.Key][tag.Value]++
		}
		if analytics.latestPayload == nil {
			analytics.latestPayload = &payload
			analytics.latestReplayID = nullable(replayID)
			analytics.latestTraceID = nullable(traceID)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	analytics.users = int64(len(users))
	type totalGroup struct {
		total int64
		group tagGroup
	}
	groups := make([]totalGroup, 0, len(tags))
	for _, key := range sortedKeysOf(tags) {
		counts := tags[key]
		entry := totalGroup{group: tagGroup{Key: key}}
		for _, value := range sortedKeysOf(counts) {
			entry.total += counts[value]
			entry.group.Values = append(entry.group.Values, tagValue{Value: value, Count: counts[value]})
		}
		values := entry.group.Values
		sort.SliceStable(values, func(i, j int) bool { return values[i].Count > values[j].Count })
		entry.group.Values = values[:min(len(values), tagValueLimit)]
		groups = append(groups, entry)
	}
	sort.SliceStable(groups, func(i, j int) bool { return groups[i].total > groups[j].total })
	analytics.tags = []tagGroup{}
	for _, entry := range groups[:min(len(groups), tagKeyLimit)] {
		analytics.tags = append(analytics.tags, entry.group)
	}
	return analytics, nil
}

func sortedKeysOf[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// eventFilter narrows an issue's events like the detail page's filters.
type eventFilter struct {
	timeRange   string
	environment string
	search      string
}

// binds are the values of eventFilters, in order.
func (f eventFilter) binds() []any {
	search := ""
	if strings.TrimSpace(f.search) != "" {
		search = likePattern(f.search)
	}
	since := sinceBound(f.timeRange)
	return []any{f.environment, f.environment, search, search, since, since}
}

const eventFilters = `(? = '' OR environment = ?)
           AND (? = '' OR lower(title) LIKE ? ESCAPE '\')
           AND (? = '' OR timestamp >= ?)`

const eventSummaryColumns = "id, timestamp, level, title, environment, release, payload"

// issueEvents is an issue's events, newest first by `(timestamp, id)`. The
// caller checks that the issue is in its workspace.
func issueEvents(ctx context.Context, db platform.Querier, issueID string, filter eventFilter, paging app.Paging) (app.Paged[eventSummary], error) {
	timestamp, id, after, err := paging.TextAfter()
	if err != nil {
		return app.Paged[eventSummary]{}, err
	}
	keyset := ""
	args := append([]any{issueID}, filter.binds()...)
	if after {
		keyset = "AND (timestamp < ? OR (timestamp = ? AND id < ?))"
		args = append(args, timestamp, timestamp, id)
	}
	args = append(args, paging.Fetch())
	rows, err := db.QueryContext(ctx, statement(
		`SELECT `+eventSummaryColumns+` FROM events
             WHERE issue_id = ? AND `+eventFilters+` `+keyset+`
             ORDER BY timestamp DESC, id DESC LIMIT ?`), args...)
	if err != nil {
		return app.Paged[eventSummary]{}, err
	}
	defer rows.Close()
	events := []eventSummary{}
	for rows.Next() {
		var event eventSummary
		var environment, release sql.NullString
		// The payload is read in place: storedUser keeps none of its bytes.
		var payload sql.RawBytes
		if err := rows.Scan(&event.ID, &event.Timestamp, &event.Level, &event.Title, &environment, &release, &payload); err != nil {
			return app.Paged[eventSummary]{}, err
		}
		event.Environment = nullable(environment)
		event.Release = nullable(release)
		event.User = userLabel(storedUser(payload))
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return app.Paged[eventSummary]{}, err
	}
	return app.Finish(paging, events, func(event eventSummary) app.Cursor {
		return app.TextCursor(event.Timestamp, event.ID)
	}), nil
}

// eventNeighbors is the filtered events just older and just newer than
// eventID, which must belong to the issue. The caller checks that the issue
// is in its workspace.
func eventNeighbors(ctx context.Context, db platform.Querier, issueID, eventID string, filter eventFilter) (older, newer *string, err error) {
	var timestamp string
	err = db.QueryRowContext(ctx, statement("SELECT timestamp FROM events WHERE id = ? AND issue_id = ?"),
		eventID, issueID).Scan(&timestamp)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, app.NotFound()
	}
	if err != nil {
		return nil, nil, err
	}
	var ids [2]*string
	for slot, side := range [][2]string{{"<", "DESC"}, {">", "ASC"}} {
		past, direction := side[0], side[1]
		args := append([]any{issueID}, filter.binds()...)
		args = append(args, timestamp, timestamp, eventID)
		var id string
		err := db.QueryRowContext(ctx, statement(
			`SELECT id FROM events
                 WHERE issue_id = ? AND `+eventFilters+`
                   AND (timestamp `+past+` ? OR (timestamp = ? AND id `+past+` ?))
                 ORDER BY timestamp `+direction+`, id `+direction+` LIMIT 1`), args...).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		ids[slot] = &id
	}
	return ids[0], ids[1], nil
}

func userLabel(user any) *string {
	for _, key := range []string{"email", "username", "id"} {
		if value, ok := getString(user, key); ok && strings.TrimSpace(value) != "" {
			return &value
		}
	}
	return nil
}

type userEvent struct {
	ID        string `json:"id"`
	AppID     string `json:"appId"`
	AppName   string `json:"appName"`
	Timestamp string `json:"timestamp"`
	Title     string `json:"title"`
	Payload   any    `json:"payload"`
}

// eventsForUser reads only events of the workspace's apps. The same person in
// another workspace stays untouched.
func eventsForUser(ctx context.Context, db platform.Querier, workspaceID platform.ID, userKey string) ([]userEvent, error) {
	rows, err := db.QueryContext(ctx, statement(
		`SELECT e.id, e.app_id, a.name AS app_name, e.timestamp, e.title, e.payload
         FROM events e
         JOIN error_apps a ON a.id = e.app_id
         JOIN projects pr ON pr.id = a.project_id
         WHERE e.id IN (SELECT event_id FROM event_users WHERE user_hash = ?)
           AND pr.workspace_id = ?
         ORDER BY e.timestamp`), userKey, workspaceID.String())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []userEvent{}
	for rows.Next() {
		var event userEvent
		var payload string
		if err := rows.Scan(&event.ID, &event.AppID, &event.AppName, &event.Timestamp, &event.Title, &payload); err != nil {
			return nil, err
		}
		event.Payload, _ = decodeValue([]byte(payload))
		events = append(events, event)
	}
	return events, rows.Err()
}

func deleteEventsForUser(ctx context.Context, db platform.Querier, workspaceID platform.ID, userKey string) (int64, error) {
	result, err := db.ExecContext(ctx, statement(
		`DELETE FROM events WHERE id IN (SELECT event_id FROM event_users WHERE user_hash = ?)
             AND `+inWorkspace), userKey, workspaceID.String())
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func attachTrends(ctx context.Context, db platform.Querier, issues []issueRow) error {
	if len(issues) == 0 {
		return nil
	}
	now := time.Now()
	index := make(map[string]int, len(issues))
	args := []any{now.Add(-14 * 24 * time.Hour).UTC().Format(rfc3339Millis)}
	for position := range issues {
		index[issues[position].ID] = position
		args = append(args, issues[position].ID)
	}
	// Only the events of the page's issues, through events_issue_stats.
	rows, err := db.QueryContext(ctx, statement("SELECT issue_id, timestamp FROM events WHERE timestamp >= ? AND issue_id IN ("+
		strings.TrimSuffix(strings.Repeat("?, ", len(issues)), ", ")+")"), args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var issueID, timestamp string
		if err := rows.Scan(&issueID, &timestamp); err != nil {
			return err
		}
		position, found := index[issueID]
		if !found {
			continue
		}
		parsed, ok := parseRFC3339(timestamp)
		if !ok {
			continue
		}
		if bucket, ok := bucketIndex(parsed, now.Add(-24*time.Hour), 24); ok {
			issues[position].Trend24h[bucket]++
		}
		if bucket, ok := bucketIndex(parsed, now.Add(-14*24*time.Hour), 14); ok {
			issues[position].Trend14d[bucket]++
		}
	}
	return rows.Err()
}

func sinceBound(spec string) string {
	if since, ok := sinceTime(spec); ok {
		return since.UTC().Format(rfc3339Millis)
	}
	return ""
}

func sinceTime(spec string) (time.Time, bool) {
	now := time.Now()
	switch spec {
	case "1h":
		return now.Add(-time.Hour), true
	case "24h":
		return now.Add(-24 * time.Hour), true
	case "7d":
		return now.Add(-7 * 24 * time.Hour), true
	case "14d":
		return now.Add(-14 * 24 * time.Hour), true
	case "30d":
		return now.Add(-30 * 24 * time.Hour), true
	}
	return time.Time{}, false
}

func bucketCount(spec string) int {
	switch spec {
	case "1h":
		return 12
	case "24h":
		return 24
	case "7d":
		return 7
	case "30d":
		return 30
	}
	return 14
}

func bucketIndex(timestamp, start time.Time, count int) (int, bool) {
	if count == 0 || timestamp.Before(start) {
		return 0, false
	}
	width := float64(max(time.Since(start).Milliseconds(), 1)) / float64(count)
	offset := float64(max(timestamp.Sub(start).Milliseconds(), 0))
	return min(int(offset/width), count-1), true
}

// priorityRank is the order of priorityFor, matching the `priority_rank`
// column of the issue feed.
func priorityRank(level string) int64 {
	switch level {
	case "fatal":
		return 2
	case "error":
		return 1
	}
	return 0
}

func priorityFor(level string) string {
	switch level {
	case "fatal":
		return "high"
	case "error":
		return "medium"
	}
	return "low"
}
