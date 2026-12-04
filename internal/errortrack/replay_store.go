package errortrack

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/insights"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/scrub"
	"github.com/coollabsio/owlee/internal/storage"
)

// Replay rows: the one-transaction segment store, and the reads behind the
// replay routes. Every query takes the app id, so a replay of another app is
// never reached.

const (
	// A replay with a segment received this recently may still grow.
	liveMs        = 15 * 60 * 1000
	maxURLs       = 100
	maxURLChars   = 2048
	maxLabelChars = 200
	// Client clocks are trusted from 2 hours before to 5 minutes after the receive time.
	clampBeforeMs = 2 * 3600 * 1000
	clampAfterMs  = 5 * 60 * 1000
)

type storedSegment int

const (
	segmentAdded storedSegment = iota
	// The segment was stored before. No row or counter changed.
	segmentDuplicate
	segmentHourlyLimit
	segmentDailyBytes
)

// replayCaps is the per-app caps the store checks.
type replayCaps struct {
	hourlyLimit int64
	dailyBytes  int64
}

func clampMs(clientMs *int64, receivedMs int64) int64 {
	if clientMs == nil {
		return receivedMs
	}
	return min(max(*clientMs, receivedMs-clampBeforeMs), receivedMs+clampAfterMs)
}

func added(result sql.Result, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

// storeSegment stores one segment in one transaction: replay row, segment,
// byte counter, then the merge. Each counter changes only when its insert
// added a row, so retries and segments out of order converge to the same rows
// and counters.
func storeSegment(ctx context.Context, db *platform.Database, appKey platform.AppKey, appID string, caps replayCaps, segment *replaySegment, receivedMs int64) (storedSegment, error) {
	timeMs := clampMs(segment.timestampMs, receivedMs)
	size := int64(len(segment.data))
	tx, err := db.BeginImmediate(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	addedReplay, err := added(tx.ExecContext(ctx,
		"INSERT INTO replays (app_id, replay_id, replay_type, has_start, started_ms, last_ms, "+
			"received_ms, last_received_ms, segment_count, bytes, url_count) "+
			"VALUES ($1, $2, $3, 0, NULL, $4, $5, $5, 0, 0, 0) ON CONFLICT DO NOTHING",
		appID, segment.replayID, segment.replayType, timeMs, receivedMs))
	if err != nil {
		return 0, err
	}
	if addedReplay {
		var replays int64
		err := tx.QueryRowContext(ctx,
			"INSERT INTO replay_hourly_usage (app_id, hour, replays) VALUES ($1, $2, 1) "+
				"ON CONFLICT (app_id, hour) DO UPDATE SET replays = replay_hourly_usage.replays + 1 "+
				"WHERE replay_hourly_usage.replays < $3 RETURNING replays",
			appID, hourStart(receivedMs), caps.hourlyLimit).Scan(&replays)
		if errors.Is(err, sql.ErrNoRows) {
			return segmentHourlyLimit, nil
		}
		if err != nil {
			return 0, err
		}
	}
	if segment.segmentID == nextSegment {
		// The update locks the replay row on Postgres, so two requests of one
		// session take different ids. SQLite's write lock does the same.
		if _, err := tx.ExecContext(ctx, "UPDATE replays SET segment_count = segment_count WHERE app_id = $1 AND replay_id = $2",
			appID, segment.replayID); err != nil {
			return 0, err
		}
		if err := tx.QueryRowContext(ctx,
			"SELECT CAST(COALESCE(MAX(segment_id) + 1, 0) AS BIGINT) FROM replay_segments WHERE app_id = $1 AND replay_id = $2",
			appID, segment.replayID).Scan(&segment.segmentID); err != nil {
			return 0, err
		}
	}
	addedSegment, err := added(tx.ExecContext(ctx,
		"INSERT INTO replay_segments (app_id, replay_id, segment_id, time_ms, encoding, data) "+
			"VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT DO NOTHING",
		appID, segment.replayID, segment.segmentID, timeMs, segment.encoding, segment.data))
	if err != nil {
		return 0, err
	}
	if !addedSegment {
		return segmentDuplicate, tx.Commit()
	}
	if size > caps.dailyBytes {
		return segmentDailyBytes, nil
	}
	var dayBytes int64
	err = tx.QueryRowContext(ctx,
		"INSERT INTO replay_daily_usage (app_id, day, bytes) VALUES ($1, $2, $3) "+
			"ON CONFLICT (app_id, day) DO UPDATE SET bytes = replay_daily_usage.bytes + excluded.bytes "+
			"WHERE replay_daily_usage.bytes + excluded.bytes <= $4 RETURNING bytes",
		appID, dayStart(receivedMs), size, caps.dailyBytes).Scan(&dayBytes)
	if errors.Is(err, sql.ErrNoRows) {
		return segmentDailyBytes, nil
	}
	if err != nil {
		return 0, err
	}
	urls := cleanURLs(segment.urls)
	for _, url := range urls {
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO replay_urls (app_id, replay_id, url) SELECT $1, $2, $3 "+
				"WHERE (SELECT COUNT(*) FROM replay_urls WHERE app_id = $1 AND replay_id = $2) < $4 "+
				"ON CONFLICT DO NOTHING",
			appID, segment.replayID, url, int64(maxURLs)); err != nil {
			return 0, err
		}
	}
	// The same keyed hash as `event_users`. The IP address is never kept.
	for _, hash := range identityHashes(appKey, get(segment.event, "user"), "id", "email", "username") {
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO replay_users (user_hash, app_id, replay_id) VALUES ($1, $2, $3) "+
				"ON CONFLICT DO NOTHING",
			hash, appID, segment.replayID); err != nil {
			return 0, err
		}
	}
	isStart := segment.segmentID == 0
	var startedMs *int64
	if isStart {
		client := segment.startMs
		if client == nil {
			client = segment.timestampMs
		}
		started := clampMs(client, receivedMs)
		startedMs = &started
	}
	var browser, os, firstURL *string
	if segment.userAgent != nil {
		browserName, osName, _ := insights.ParseUserAgent(*segment.userAgent)
		browser, os = &browserName, &osName
	}
	if len(urls) > 0 {
		firstURL = &urls[0]
	}
	if _, err := tx.ExecContext(ctx,
		"UPDATE replays SET "+
			"segment_count = segment_count + 1, "+
			"bytes = bytes + $3, "+
			"last_ms = CASE WHEN last_ms < $4 THEN $4 ELSE last_ms END, "+
			"last_received_ms = CASE WHEN last_received_ms < $5 THEN $5 ELSE last_received_ms END, "+
			"has_start = CASE WHEN $6 = 1 THEN 1 ELSE has_start END, "+
			"started_ms = CASE WHEN $6 = 1 THEN $7 ELSE started_ms END, "+
			"replay_type = CASE WHEN $8 = 'session' THEN 'session' ELSE replay_type END, "+
			"first_url = COALESCE(first_url, $9), "+
			"release = COALESCE(release, $10), "+
			"environment = COALESCE(environment, $11), "+
			"browser = COALESCE(browser, $12), "+
			"os = COALESCE(os, $13), "+
			"user_label = COALESCE(user_label, $14), "+
			"url_count = (SELECT COUNT(*) FROM replay_urls u WHERE u.app_id = $1 AND u.replay_id = $2) "+
			"WHERE app_id = $1 AND replay_id = $2",
		appID, segment.replayID, size, timeMs, receivedMs, platform.Bit(isStart), startedMs,
		segment.replayType, firstURL, label(segment.release), label(segment.environment),
		browser, os, label(segment.userLabel())); err != nil {
		return 0, err
	}
	return segmentAdded, tx.Commit()
}

func floorMod(value, divisor int64) int64 {
	return ((value % divisor) + divisor) % divisor
}

func floorSeconds(ms int64) int64 {
	return (ms - floorMod(ms, 1000)) / 1000
}

func hourStart(ms int64) int64 {
	seconds := floorSeconds(ms)
	return seconds - floorMod(seconds, 3600)
}

func dayStart(ms int64) int64 {
	seconds := floorSeconds(ms)
	return seconds - floorMod(seconds, 86_400)
}

func takeChars(text string, max int) string {
	count := 0
	for index := range text {
		if count == max {
			return text[:index]
		}
		count++
	}
	return text
}

func label(text *string) *string {
	if text == nil {
		return nil
	}
	cut := takeChars(*text, maxLabelChars)
	return &cut
}

// cleanURLs replaces sensitive query values with `[Filtered]`, as in error events.
func cleanURLs(urls []string) []string {
	var cleaned []string
	for _, url := range urls[:min(len(urls), maxURLs)] {
		url = takeChars(url, maxURLChars)
		if base, query, found := strings.Cut(url, "?"); found {
			url = base + "?" + scrub.Query(query)
		}
		if url = scrub.Text(url); !slices.Contains(cleaned, url) {
			cleaned = append(cleaned, url)
		}
	}
	return cleaned
}

type replaySummary struct {
	ID             string  `json:"id"`
	AppID          string  `json:"appId"`
	AppName        string  `json:"appName"`
	ReplayType     string  `json:"replayType"`
	HasStart       bool    `json:"hasStart"`
	StartedMs      *int64  `json:"startedMs"`
	LastMs         int64   `json:"lastMs"`
	ReceivedMs     int64   `json:"receivedMs"`
	LastReceivedMs int64   `json:"lastReceivedMs"`
	DurationMs     *int64  `json:"durationMs"`
	SegmentCount   int64   `json:"segmentCount"`
	Bytes          int64   `json:"bytes"`
	FirstURL       *string `json:"firstUrl"`
	URLCount       int64   `json:"urlCount"`
	Release        *string `json:"release"`
	Environment    *string `json:"environment"`
	Browser        *string `json:"browser"`
	OS             *string `json:"os"`
	UserLabel      *string `json:"userLabel"`
	ErrorCount     int64   `json:"errorCount"`
	Live           bool    `json:"live"`
}

// summarySource is replays with their app and its project, for workspace filters.
const summarySource = `replays r
         JOIN error_apps a ON a.id = r.app_id
         JOIN projects pr ON pr.id = a.project_id`

const summaryColumns = "r.replay_id, a.id AS app_id, a.name AS app_name, r.replay_type, r.has_start, r.started_ms, r.last_ms, " +
	"r.received_ms, r.last_received_ms, r.segment_count, r.bytes, r.first_url, r.url_count, " +
	"r.release, r.environment, r.browser, r.os, r.user_label, " +
	"(SELECT CAST(COUNT(*) AS BIGINT) FROM events e WHERE e.app_id = r.app_id AND e.replay_id = r.replay_id) AS error_count"

// scanSummary reads leading into the columns before summaryColumns.
func scanSummary(row rowScanner, nowMs int64, leading ...any) (replaySummary, error) {
	var summary replaySummary
	var hasStart int64
	var startedMs sql.NullInt64
	var firstURL, release, environment, browser, os, userLabel sql.NullString
	dest := append(leading, &summary.ID, &summary.AppID, &summary.AppName, &summary.ReplayType, &hasStart, &startedMs, &summary.LastMs,
		&summary.ReceivedMs, &summary.LastReceivedMs, &summary.SegmentCount, &summary.Bytes, &firstURL,
		&summary.URLCount, &release, &environment, &browser, &os, &userLabel, &summary.ErrorCount)
	if err := row.Scan(dest...); err != nil {
		return summary, err
	}
	summary.HasStart = hasStart != 0
	if startedMs.Valid {
		summary.StartedMs = &startedMs.Int64
		if summary.HasStart {
			duration := max(summary.LastMs-startedMs.Int64, 0)
			summary.DurationMs = &duration
		}
	}
	summary.FirstURL = nullable(firstURL)
	summary.Release = nullable(release)
	summary.Environment = nullable(environment)
	summary.Browser = nullable(browser)
	summary.OS = nullable(os)
	summary.UserLabel = nullable(userLabel)
	summary.Live = nowMs-summary.LastReceivedMs <= liveMs
	return summary, nil
}

// replayScope is which replays a list reads: one workspace, narrowed by
// project, app, and the caller's visible apps.
type replayScope struct {
	workspaceID platform.ID
	visible     visibleApps
	projectID   string
	appID       string
}

type replayFilter struct {
	url         string
	release     string
	environment string
	hasErrors   bool
}

// listReplays is newest first by `(received_ms, replay_id)`.
func listReplays(ctx context.Context, db platform.Querier, scope replayScope, filter replayFilter, paging app.Paging) (app.Paged[replaySummary], error) {
	afterMs, afterID, after, err := paging.IntAfter()
	if err != nil {
		return app.Paged[replaySummary]{}, err
	}
	url := strings.TrimSpace(filter.url)
	args := append([]any{scope.workspaceID.String(), scope.projectID, scope.projectID, scope.appID, scope.appID},
		scope.visible.binds()...)
	args = append(args, url, replayLikePattern(url), filter.release, filter.release,
		filter.environment, filter.environment, platform.Bit(filter.hasErrors))
	keyset, limit := "", "$15"
	if after {
		keyset, limit = "AND (r.received_ms < $15 OR (r.received_ms = $15 AND r.replay_id < $16))", "$17"
		args = append(args, afterMs, afterID)
	}
	args = append(args, paging.Fetch())
	rows, err := db.QueryContext(ctx,
		`SELECT `+summaryColumns+` FROM `+summarySource+`
         WHERE pr.workspace_id = $1
           AND ($2 = '' OR a.project_id = $3)
           AND ($4 = '' OR r.app_id = $5)
           AND ($6 = '' OR $7 LIKE ('%,' || r.app_id || ',%'))
           AND ($8 = '' OR EXISTS (SELECT 1 FROM replay_urls u WHERE u.app_id = r.app_id
                AND u.replay_id = r.replay_id AND lower(u.url) LIKE $9 ESCAPE '\'))
           AND ($10 = '' OR r.release = $11)
           AND ($12 = '' OR r.environment = $13)
           AND ($14 = 0 OR EXISTS (SELECT 1 FROM events e WHERE e.app_id = r.app_id AND e.replay_id = r.replay_id))
           `+keyset+`
         ORDER BY r.received_ms DESC, r.replay_id DESC LIMIT `+limit, args...)
	if err != nil {
		return app.Paged[replaySummary]{}, err
	}
	defer rows.Close()
	now := time.Now().UnixMilli()
	items := []replaySummary{}
	for rows.Next() {
		summary, err := scanSummary(rows, now)
		if err != nil {
			return app.Paged[replaySummary]{}, err
		}
		items = append(items, summary)
	}
	if err := rows.Err(); err != nil {
		return app.Paged[replaySummary]{}, err
	}
	return app.Finish(paging, items, func(item replaySummary) app.Cursor {
		return app.IntCursor(item.ReceivedMs, item.ID)
	}), nil
}

func replayLikePattern(search string) string {
	var escaped strings.Builder
	for _, ch := range search {
		if ch == '\\' || ch == '%' || ch == '_' {
			escaped.WriteByte('\\')
		}
		// U+0130 is the one character whose lowercase is two characters.
		if ch == 'İ' {
			escaped.WriteString("i̇")
		} else {
			escaped.WriteRune(unicode.ToLower(ch))
		}
	}
	return "%" + escaped.String() + "%"
}

func summaryOf(ctx context.Context, db platform.Querier, appID, replayID string) (replaySummary, error) {
	summary, err := scanSummary(db.QueryRowContext(ctx,
		"SELECT "+summaryColumns+" FROM "+summarySource+" WHERE r.app_id = $1 AND r.replay_id = $2", appID, replayID),
		time.Now().UnixMilli())
	if errors.Is(err, sql.ErrNoRows) {
		return summary, app.NotFound()
	}
	return summary, err
}

type replayErrorRow struct {
	EventID     string `json:"eventId"`
	IssueID     string `json:"issueId"`
	Title       string `json:"title"`
	TimestampMs int64  `json:"timestampMs"`
}

type replayDetail struct {
	replaySummary
	URLs     []string         `json:"urls"`
	Segments []int64          `json:"segments"`
	Errors   []replayErrorRow `json:"errors"`
}

// The linked events a replay page lists.
const maxReplayErrors = 500

func loadReplayDetail(ctx context.Context, db platform.Querier, appID, replayID string) (*replayDetail, error) {
	summary, err := summaryOf(ctx, db, appID, replayID)
	if err != nil {
		return nil, err
	}
	detail := &replayDetail{replaySummary: summary, URLs: []string{}, Segments: []int64{}, Errors: []replayErrorRow{}}
	urls, err := db.QueryContext(ctx,
		"SELECT url FROM replay_urls WHERE app_id = $1 AND replay_id = $2 ORDER BY url", appID, replayID)
	if err != nil {
		return nil, err
	}
	defer urls.Close()
	for urls.Next() {
		var url string
		if err := urls.Scan(&url); err != nil {
			return nil, err
		}
		detail.URLs = append(detail.URLs, url)
	}
	if err := urls.Err(); err != nil {
		return nil, err
	}
	urls.Close()
	segments, err := db.QueryContext(ctx,
		"SELECT segment_id FROM replay_segments WHERE app_id = $1 AND replay_id = $2 ORDER BY segment_id", appID, replayID)
	if err != nil {
		return nil, err
	}
	defer segments.Close()
	for segments.Next() {
		var id int64
		if err := segments.Scan(&id); err != nil {
			return nil, err
		}
		detail.Segments = append(detail.Segments, id)
	}
	if err := segments.Err(); err != nil {
		return nil, err
	}
	segments.Close()
	events, err := db.QueryContext(ctx,
		"SELECT id, issue_id, title, timestamp FROM events WHERE app_id = $1 AND replay_id = $2 "+
			"ORDER BY timestamp, id LIMIT $3", appID, replayID, int64(maxReplayErrors))
	if err != nil {
		return nil, err
	}
	defer events.Close()
	for events.Next() {
		var row replayErrorRow
		var timestamp string
		if err := events.Scan(&row.EventID, &row.IssueID, &row.Title, &timestamp); err != nil {
			return nil, err
		}
		if parsed, ok := parseRFC3339(timestamp); ok {
			row.TimestampMs = parsed.UnixMilli()
		}
		detail.Errors = append(detail.Errors, row)
	}
	return detail, events.Err()
}

// loadSegment is the bytes of a segment, from the row or from the bucket.
func loadSegment(ctx context.Context, a *app.App, appID, replayID string, segmentID int64) (encoding string, data []byte, err error) {
	var location string
	err = a.DB.QueryRowContext(ctx,
		"SELECT encoding, data, location FROM replay_segments WHERE app_id = $1 AND replay_id = $2 AND segment_id = $3",
		appID, replayID, segmentID).Scan(&encoding, &data, &location)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, app.NotFound()
	}
	if err != nil || location != "s3" {
		return encoding, data, err
	}
	data, err = storage.Read(ctx, a, storage.Segment(appID, replayID, segmentID), int64(a.Config.Ingest.ReplayMaxBodyBytes))
	if err == nil && data == nil {
		err = app.NotFound()
	}
	return encoding, data, err
}

// deleteReplay deletes the row. Segments, URLs, and user hashes go by cascade.
func deleteReplay(ctx context.Context, db platform.Querier, appID, replayID string) error {
	result, err := db.ExecContext(ctx, "DELETE FROM replays WHERE app_id = $1 AND replay_id = $2", appID, replayID)
	if err != nil {
		return err
	}
	deleted, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if deleted == 0 {
		return app.NotFound()
	}
	return nil
}

func setReplaySettings(ctx context.Context, db platform.Querier, appID string, enabled bool, dailyBytes, hourlyLimit int64) error {
	_, err := db.ExecContext(ctx,
		"UPDATE error_apps SET replays_enabled = $1, replay_daily_bytes = $2, replay_hourly_limit = $3 WHERE id = $4",
		platform.Bit(enabled), dailyBytes, hourlyLimit, appID)
	return err
}

type replayUsage struct {
	todayBytes  int64
	hourReplays int64
	totalBytes  int64
}

func loadReplayUsage(ctx context.Context, db platform.Querier, appID string) (replayUsage, error) {
	now := time.Now().UnixMilli()
	var todayBytes, hourReplays, totalBytes sql.NullInt64
	err := db.QueryRowContext(ctx,
		"SELECT "+
			"(SELECT bytes FROM replay_daily_usage WHERE app_id = $1 AND day = $2) AS today_bytes, "+
			"(SELECT replays FROM replay_hourly_usage WHERE app_id = $1 AND hour = $3) AS hour_replays, "+
			"(SELECT CAST(SUM(bytes) AS BIGINT) FROM replays WHERE app_id = $1) AS total_bytes",
		appID, dayStart(now), hourStart(now)).Scan(&todayBytes, &hourReplays, &totalBytes)
	return replayUsage{todayBytes.Int64, hourReplays.Int64, totalBytes.Int64}, err
}

// startedMsOf is the replay an event links to, when it exists in the event's
// app. found is false without the row. startedMs is nil until segment 0 arrives.
func startedMsOf(ctx context.Context, db platform.Querier, appID, replayID string) (startedMs *int64, found bool, err error) {
	var started sql.NullInt64
	err = db.QueryRowContext(ctx, "SELECT started_ms FROM replays WHERE app_id = $1 AND replay_id = $2",
		appID, replayID).Scan(&started)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if started.Valid {
		startedMs = &started.Int64
	}
	return startedMs, true, nil
}

// issueReplayEventCount counts the events of the issue that link to a replay
// stored in the same app.
func issueReplayEventCount(ctx context.Context, db platform.Querier, issueID string) (int64, error) {
	var count int64
	err := db.QueryRowContext(ctx,
		"SELECT CAST(COUNT(*) AS BIGINT) AS count FROM events e WHERE e.issue_id = $1 "+
			"AND e.replay_id IS NOT NULL "+
			"AND EXISTS (SELECT 1 FROM replays r WHERE r.app_id = e.app_id AND r.replay_id = e.replay_id)",
		issueID).Scan(&count)
	return count, err
}

type userReplay struct {
	AppID   string `json:"appId"`
	AppName string `json:"appName"`
	replaySummary
	URLs []string `json:"urls"`
	// Paths of the segment route, one per stored segment.
	Segments []string `json:"segments"`
}

const userReplays = "(r.app_id, r.replay_id) IN (SELECT app_id, replay_id FROM replay_users WHERE user_hash = $1) " +
	"AND r.app_id IN (SELECT a.id FROM error_apps a JOIN projects pr ON pr.id = a.project_id WHERE pr.workspace_id = $2)"

// replaysForUser reads only replays of the workspace's apps. The same person
// in another workspace stays untouched.
func replaysForUser(ctx context.Context, db platform.Querier, workspaceID platform.ID, userHash string) ([]userReplay, error) {
	rows, err := db.QueryContext(ctx,
		"SELECT r.app_id, a.name AS app_name, "+summaryColumns+" FROM replays r "+
			"JOIN error_apps a ON a.id = r.app_id WHERE "+userReplays+" ORDER BY r.received_ms",
		userHash, workspaceID.String())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := time.Now().UnixMilli()
	replays := []userReplay{}
	for rows.Next() {
		var replay userReplay
		replay.replaySummary, err = scanSummary(rows, now, &replay.AppID, &replay.AppName)
		if err != nil {
			return nil, err
		}
		replays = append(replays, replay)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for i := range replays {
		replay := &replays[i]
		detail, err := loadReplayDetail(ctx, db, replay.AppID, replay.ID)
		if err != nil {
			return nil, err
		}
		replay.URLs = detail.URLs
		replay.Segments = []string{}
		for _, segment := range detail.Segments {
			replay.Segments = append(replay.Segments,
				"/api/error-apps/"+replay.AppID+"/replays/"+replay.ID+"/segments/"+strconv.FormatInt(segment, 10))
		}
	}
	return replays, nil
}

func deleteReplaysForUser(ctx context.Context, db platform.Querier, workspaceID platform.ID, userHash string) error {
	_, err := db.ExecContext(ctx,
		"DELETE FROM replays WHERE (app_id, replay_id) IN "+
			"(SELECT r.app_id, r.replay_id FROM replays r WHERE "+userReplays+")",
		userHash, workspaceID.String())
	return err
}

// pruneReplays deletes replays whose last segment arrived before beforeMs, by
// the server clock, so a future client timestamp cannot keep one. Segments go
// first in batches of 500, then the replay rows, whose URLs and user hashes
// follow by cascade.
func pruneReplays(ctx context.Context, db platform.Querier, beforeMs int64) (uint64, error) {
	if _, err := deleteBatches(ctx, db,
		"DELETE FROM replay_segments WHERE (app_id, replay_id, segment_id) IN "+
			"(SELECT s.app_id, s.replay_id, s.segment_id FROM replay_segments s "+
			"JOIN replays r ON r.app_id = s.app_id AND r.replay_id = s.replay_id "+
			"WHERE r.last_received_ms < $1 LIMIT 500)", beforeMs); err != nil {
		return 0, err
	}
	return deleteBatches(ctx, db,
		"DELETE FROM replays WHERE (app_id, replay_id) IN "+
			"(SELECT app_id, replay_id FROM replays WHERE last_received_ms < $1 LIMIT 500)", beforeMs)
}

// pruneReplayUsage deletes usage rows of days and hours that no cap reads anymore.
func pruneReplayUsage(ctx context.Context, db platform.Querier, beforeUnix int64) error {
	if _, err := db.ExecContext(ctx, "DELETE FROM replay_daily_usage WHERE day < $1", beforeUnix); err != nil {
		return err
	}
	_, err := db.ExecContext(ctx, "DELETE FROM replay_hourly_usage WHERE hour < $1", beforeUnix)
	return err
}

func deleteBatches(ctx context.Context, db platform.Querier, query string, before int64) (uint64, error) {
	var total uint64
	for {
		result, err := db.ExecContext(ctx, query, before)
		if err != nil {
			return total, err
		}
		deleted, err := result.RowsAffected()
		if err != nil {
			return total, err
		}
		total += uint64(deleted)
		if deleted < 500 {
			return total, nil
		}
	}
}
