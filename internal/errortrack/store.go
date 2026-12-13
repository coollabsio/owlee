package errortrack

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"modernc.org/sqlite"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/quota"
	"github.com/coollabsio/owlee/internal/scrub"
	"github.com/coollabsio/owlee/internal/status"
)

type errorApp struct {
	ID        string
	ProjectID platform.ID
	Name      string
	Slug      string
	PublicKey string
	Platform  string
	CreatedAt string
	// nil means this app uses the instance default.
	DailyQuota *int64
	// Empty allows every origin.
	AllowedDomains    []string
	InboundFilters    []inboundFilter
	SpikeProtection   bool
	ReplaysEnabled    bool
	ReplayDailyBytes  int64
	ReplayHourlyLimit int64
}

type issueRow struct {
	ID               string  `json:"id"`
	AppID            string  `json:"appId"`
	AppName          string  `json:"appName"`
	AppSlug          string  `json:"appSlug"`
	Title            string  `json:"title"`
	Culprit          *string `json:"culprit"`
	Status           string  `json:"status"`
	Level            string  `json:"level"`
	Platform         *string `json:"platform"`
	Environment      *string `json:"environment"`
	Release          *string `json:"release"`
	FirstSeen        string  `json:"firstSeen"`
	LastSeen         string  `json:"lastSeen"`
	EventCount       int64   `json:"eventCount"`
	ShortID          string  `json:"shortId"`
	Unhandled        bool    `json:"unhandled"`
	Priority         string  `json:"priority"`
	UserCount        int64   `json:"userCount"`
	PeriodEventCount int64   `json:"periodEventCount"`
	Trend24h         []int64 `json:"trend24h"`
	Trend14d         []int64 `json:"trend14d"`
}

type eventSummary struct {
	ID          string  `json:"id"`
	Timestamp   string  `json:"timestamp"`
	Level       string  `json:"level"`
	Title       string  `json:"title"`
	Environment *string `json:"environment"`
	Release     *string `json:"release"`
	User        *string `json:"user"`
}

// statement rewrites each `?` outside quotes to `$n`, the placeholder that
// both Postgres and SQLite accept.
func statement(query string) string {
	var rewritten strings.Builder
	rewritten.Grow(len(query) + 16)
	index := 1
	quoted := false
	for i := 0; i < len(query); i++ {
		switch c := query[i]; {
		case c == '\'':
			quoted = !quoted
			rewritten.WriteByte(c)
		case c == '?' && !quoted:
			rewritten.WriteByte('$')
			rewritten.WriteString(strconv.Itoa(index))
			index++
		default:
			rewritten.WriteByte(c)
		}
	}
	return rewritten.String()
}

func nowText() string {
	return time.Now().UTC().Format(rfc3339Millis)
}

func nullable(value sql.NullString) *string {
	if !value.Valid {
		return nil
	}
	return &value.String
}

// visibleApps is the error apps one request may see: all apps of the
// workspace, or only the apps a token's resource limit reaches.
type visibleApps struct {
	all  bool
	apps []string
}

// resolveVisible runs no query without a limit, so cookie sessions pay nothing.
func resolveVisible(ctx context.Context, db platform.Querier, workspaceID platform.ID, limit *app.ResourceLimit) (visibleApps, error) {
	if limit == nil {
		return visibleApps{all: true}, nil
	}
	rows, err := db.QueryContext(ctx, statement(
		`SELECT a.id, a.project_id FROM error_apps a JOIN projects pr ON pr.id = a.project_id
             WHERE pr.workspace_id = ?`), workspaceID.String())
	if err != nil {
		return visibleApps{}, err
	}
	defer rows.Close()
	visible := visibleApps{}
	for rows.Next() {
		var id, project string
		if err := rows.Scan(&id, &project); err != nil {
			return visibleApps{}, err
		}
		if slices.Contains(limit.ErrorApps, id) ||
			slices.ContainsFunc(limit.Projects, func(p platform.ID) bool { return p.String() == project }) {
			visible.apps = append(visible.apps, id)
		}
	}
	return visible, rows.Err()
}

func (v visibleApps) allows(appID string) bool {
	return v.all || slices.Contains(v.apps, appID)
}

// require makes a hidden app 404, the same as an app of another workspace.
func (v visibleApps) require(appID string) error {
	if v.allows(appID) {
		return nil
	}
	return app.NotFound()
}

// binds are the two values of visibleFilter: a flag, then the ids as `,1,2,`.
// App ids are digits, so `,` and the `LIKE` wildcards never occur in them.
func (v visibleApps) binds() []any {
	if v.all {
		return []any{"", ""}
	}
	return []any{"1", "," + strings.Join(v.apps, ",") + ","}
}

// visibleFilter keeps rows whose column is a visible app.
func visibleFilter(column string) string {
	return "(? = '' OR ? LIKE ('%,' || " + column + " || ',%'))"
}

const appColumns = "a.id, a.project_id, a.name, a.slug, a.public_key, a.platform, a.created_at, " +
	"a.daily_quota, a.allowed_domains, a.inbound_filters, a.spike_protection, " +
	"a.replays_enabled, a.replay_daily_bytes, a.replay_hourly_limit"

type rowScanner interface {
	Scan(dest ...any) error
}

func scanApp(row rowScanner) (*errorApp, error) {
	var found errorApp
	var dailyQuota sql.NullInt64
	var allowedDomains, inboundFilters string
	var spikeProtection, replaysEnabled int64
	err := row.Scan(&found.ID, &found.ProjectID, &found.Name, &found.Slug, &found.PublicKey, &found.Platform,
		&found.CreatedAt, &dailyQuota, &allowedDomains, &inboundFilters, &spikeProtection,
		&replaysEnabled, &found.ReplayDailyBytes, &found.ReplayHourlyLimit)
	if err != nil {
		return nil, err
	}
	if dailyQuota.Valid {
		found.DailyQuota = &dailyQuota.Int64
	}
	found.AllowedDomains = lines(allowedDomains)
	found.InboundFilters = parseFilterList(inboundFilters)
	found.SpikeProtection = spikeProtection != 0
	found.ReplaysEnabled = replaysEnabled != 0
	return &found, nil
}

// lines splits text at `\n`: no empty last line, and a `\r` before
// the `\n` is dropped.
func lines(text string) []string {
	result := []string{}
	if text == "" {
		return result
	}
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		result = append(result, strings.TrimSuffix(line, "\r"))
	}
	return result
}

// listApps is the apps of a workspace, optionally of one project in it.
func listApps(ctx context.Context, db platform.Querier, workspaceID platform.ID, projectID *platform.ID) ([]*errorApp, error) {
	project := ""
	if projectID != nil {
		project = projectID.String()
	}
	rows, err := db.QueryContext(ctx, statement(
		`SELECT `+appColumns+` FROM error_apps a JOIN projects pr ON pr.id = a.project_id
             WHERE pr.workspace_id = ? AND (? = '' OR a.project_id = ?)
             ORDER BY a.created_at ASC`), workspaceID.String(), project, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var apps []*errorApp
	for rows.Next() {
		found, err := scanApp(rows)
		if err != nil {
			return nil, err
		}
		apps = append(apps, found)
	}
	return apps, rows.Err()
}

// getApp is 404 unless the app belongs to the workspace.
func getApp(ctx context.Context, db platform.Querier, workspaceID platform.ID, id string) (*errorApp, error) {
	found, err := scanApp(db.QueryRowContext(ctx, statement(
		`SELECT `+appColumns+` FROM error_apps a JOIN projects pr ON pr.id = a.project_id
             WHERE a.id = ? AND pr.workspace_id = ?`), id, workspaceID.String()))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, app.NotFound()
	}
	return found, err
}

// appActivity counts from `issues`, not `events`, so the counts stay all-time
// after retention prunes old event rows.
type appActivity struct {
	issueCount  int64
	eventCount  int64
	lastEventAt *string
}

func loadAppActivity(ctx context.Context, db platform.Querier, id string) (appActivity, error) {
	var activity appActivity
	var lastEventAt sql.NullString
	err := db.QueryRowContext(ctx, statement(
		`SELECT CAST(COUNT(*) AS BIGINT) AS issue_count,
                CAST(COALESCE(SUM(event_count), 0) AS BIGINT) AS event_count,
                MAX(last_seen) AS last_event_at
         FROM issues WHERE app_id = ?`), id).Scan(&activity.issueCount, &activity.eventCount, &lastEventAt)
	activity.lastEventAt = nullable(lastEventAt)
	return activity, err
}

// appForIngest looks the app up without a workspace, because ingest knows
// only the DSN. An unknown id is 404 before a wrong key is 401.
func appForIngest(ctx context.Context, db platform.Querier, id, publicKey string) (*errorApp, error) {
	found, err := appByID(ctx, db, id)
	if err != nil {
		return nil, err
	}
	if found.PublicKey != publicKey {
		return nil, app.Unauthorized()
	}
	return found, nil
}

// appByID is for ingest only, which has no workspace to scope the lookup by.
func appByID(ctx context.Context, db platform.Querier, id string) (*errorApp, error) {
	found, err := scanApp(db.QueryRowContext(ctx, statement(
		`SELECT `+appColumns+` FROM error_apps a WHERE a.id = ?`), id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, app.NotFound()
	}
	return found, err
}

// createApp trusts the caller to check that projectID is in the member's workspace.
func createApp(ctx context.Context, db *platform.Database, projectID platform.ID, name, platformName string) (*errorApp, error) {
	name, err := appName(name)
	if err != nil {
		return nil, err
	}
	platformName = normalizePlatform(platformName)
	publicKey := newPublicKey()
	createdAt := nowText()
	var id, slug string
	for retries := 0; ; retries++ {
		if slug, err = uniqueSlug(ctx, db, slugify(name)); err != nil {
			return nil, err
		}
		id, err = insertApp(ctx, db, projectID, name, slug, publicKey, platformName, createdAt)
		if err == nil {
			break
		}
		// A concurrent create took the same free slug first. Pick again.
		if retries >= 3 || !isUniqueViolation(err) {
			return nil, err
		}
	}
	return &errorApp{
		ID:                id,
		ProjectID:         projectID,
		Name:              name,
		Slug:              slug,
		PublicKey:         publicKey,
		Platform:          platformName,
		CreatedAt:         createdAt,
		AllowedDomains:    []string{},
		InboundFilters:    []inboundFilter{filterBrowserExtensions, filterWebCrawlers},
		SpikeProtection:   true,
		ReplayDailyBytes:  512 * 1024 * 1024,
		ReplayHourlyLimit: 1000,
	}, nil
}

func appName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 120 {
		return "", app.BadRequest("App name must be between 1 and 120 characters")
	}
	return name, nil
}

func newPublicKey() string {
	var keyBytes [16]byte
	_, _ = rand.Read(keyBytes[:])
	return hex.EncodeToString(keyBytes[:])
}

// updateApp keeps the slug, so issue short ids and links keep working. A nil
// platform keeps the platform.
func updateApp(ctx context.Context, db platform.Querier, workspaceID platform.ID, id, name string, platformName *string) (*errorApp, error) {
	name, err := appName(name)
	if err != nil {
		return nil, err
	}
	found, err := getApp(ctx, db, workspaceID, id)
	if err != nil {
		return nil, err
	}
	newPlatform := found.Platform
	if platformName != nil {
		newPlatform = normalizePlatform(*platformName)
	}
	if _, err := db.ExecContext(ctx, statement("UPDATE error_apps SET name = ?, platform = ? WHERE id = ?"),
		name, newPlatform, found.ID); err != nil {
		return nil, err
	}
	return getApp(ctx, db, workspaceID, found.ID)
}

// rotatePublicKey: ingest compares the key on every request, so the old DSN
// stops working at once.
func rotatePublicKey(ctx context.Context, db platform.Querier, workspaceID platform.ID, id string) (*errorApp, error) {
	found, err := getApp(ctx, db, workspaceID, id)
	if err != nil {
		return nil, err
	}
	if _, err := db.ExecContext(ctx, statement("UPDATE error_apps SET public_key = ? WHERE id = ?"),
		newPublicKey(), found.ID); err != nil {
		return nil, err
	}
	return getApp(ctx, db, workspaceID, found.ID)
}

// insertApp returns the new app's id.
func insertApp(ctx context.Context, db *platform.Database, projectID platform.ID, name, slug, publicKey, platformName, createdAt string) (string, error) {
	tx, err := db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var nextID int64
	if err := tx.QueryRowContext(ctx, statement(
		"UPDATE error_app_counters SET next_id = next_id + 1 WHERE id = 1 RETURNING next_id")).Scan(&nextID); err != nil {
		return "", err
	}
	id := strconv.FormatInt(nextID-1, 10)
	if _, err := tx.ExecContext(ctx, statement(
		"INSERT INTO error_apps (id, project_id, name, slug, public_key, platform, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)"),
		id, projectID.String(), name, slug, publicKey, platformName, createdAt); err != nil {
		return "", err
	}
	return id, tx.Commit()
}

// isUniqueViolation reports a unique violation: Postgres 23505, or SQLite
// SQLITE_CONSTRAINT_UNIQUE or SQLITE_CONSTRAINT_PRIMARYKEY.
func isUniqueViolation(err error) bool {
	var pgError *pgconn.PgError
	if errors.As(err, &pgError) {
		return pgError.Code == "23505"
	}
	var sqliteError *sqlite.Error
	return errors.As(err, &sqliteError) && (sqliteError.Code() == 2067 || sqliteError.Code() == 1555)
}

func deleteApp(ctx context.Context, db *platform.Database, workspaceID platform.ID, id string) error {
	found, err := getApp(ctx, db, workspaceID, id)
	if err != nil {
		return err
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, query := range []string{
		"DELETE FROM events WHERE app_id = ?",
		"DELETE FROM issues WHERE app_id = ?",
		"DELETE FROM error_apps WHERE id = ?",
	} {
		if _, err := tx.ExecContext(ctx, statement(query), found.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type ingested struct {
	id string
	// DropSpikeProtection or DropDailyQuota when nothing new was stored.
	refused       app.DropReason
	retryAfterSec uint64
	// Set when this event opened the issue or reopened a resolved one.
	alert *issueAlert
}

type issueAlert struct {
	// status.EventIssueNew or status.EventIssueRegressed.
	event   string
	issueID string
	shortID string
	title   string
	culprit *string
}

func simpleUUID(id uuid.UUID) string {
	return hex.EncodeToString(id[:])
}

func ingestEvent(ctx context.Context, db *platform.Database, appKey platform.AppKey, target *errorApp, event *normalizedEvent, dailyQuota, keepFirst, windowSecs int64) (*ingested, error) {
	// Immediate: the read-then-write would fail on SQLite with SQLITE_BUSY
	// if another connection wrote in between, such as an alert delivery.
	tx, err := db.BeginImmediate(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// `events.id` is unique across apps. A resend from the same app is a
	// duplicate. The same id from another app is a different event, and must
	// not be swallowed by a row its sender cannot see, so it is stored under
	// an id derived from the app. That id is stable, so its resends dedup too.
	derived := simpleUUID(uuid.NewSHA1(uuid.NameSpaceOID, []byte(target.ID+":"+event.EventID)))
	eventID := ""
	for _, candidate := range []string{event.EventID, derived} {
		var owner string
		err := tx.QueryRowContext(ctx, statement("SELECT app_id FROM events WHERE id = ?"), candidate).Scan(&owner)
		if errors.Is(err, sql.ErrNoRows) {
			eventID = candidate
			break
		}
		if err != nil {
			return nil, err
		}
		if owner == target.ID {
			if err := tx.Commit(); err != nil {
				return nil, err
			}
			return &ingested{id: candidate}, nil
		}
	}
	if eventID == "" {
		eventID = simpleUUID(uuid.New())
	}
	// Daily first, so a spent cap answers with the longer back-off. Either
	// refusal rolls back, so a refused event spends neither counter.
	reserved, err := quota.Reserve(ctx, tx, quota.Error, target.ID, dailyQuota)
	if err != nil {
		return nil, err
	}
	if !reserved {
		return &ingested{refused: app.DropDailyQuota, retryAfterSec: quota.SecsUntilUTCMidnight()}, nil
	}
	// Every app counts its hours, so turning spike protection on finds a baseline.
	hour := quota.CurrentHour()
	hourLimit := int64(1<<63 - 1)
	if target.SpikeProtection {
		sum, sumSquares, err := quota.HourBaseline(ctx, tx, target.ID, hour)
		if err != nil {
			return nil, err
		}
		hourLimit = quota.SpikeLimit(sum, sumSquares, dailyQuota)
	}
	reserved, err = quota.ReserveHour(ctx, tx, target.ID, hour, hourLimit)
	if err != nil {
		return nil, err
	}
	if !reserved {
		return &ingested{refused: app.DropSpikeProtection, retryAfterSec: quota.SecsUntilNextHour()}, nil
	}
	newIssueID := uuid.New().String()
	platformName := target.Platform
	if event.Platform != nil {
		platformName = *event.Platform
	}
	var issueID, title string
	var storedShortID, culprit, windowStart sql.NullString
	var storedCount int64
	// Events arrive out of order, so the issue keeps its earliest and latest
	// times and the fields of its latest event. The times are RFC 3339 UTC
	// text of one width, so text order is time order.
	if err := tx.QueryRowContext(ctx, statement(
		`INSERT INTO issues (
            id, app_id, fingerprint, title, culprit, status, level, platform,
            environment, release, first_seen, last_seen, event_count, short_id, unhandled
         ) VALUES (?, ?, ?, ?, ?, 'unresolved', ?, ?, ?, ?, ?, ?, 1, ?, ?)
         ON CONFLICT (app_id, fingerprint) DO UPDATE SET
            title = CASE WHEN excluded.last_seen >= issues.last_seen THEN excluded.title ELSE issues.title END,
            culprit = CASE WHEN excluded.last_seen >= issues.last_seen THEN excluded.culprit ELSE issues.culprit END,
            level = CASE WHEN excluded.last_seen >= issues.last_seen THEN excluded.level ELSE issues.level END,
            platform = CASE WHEN excluded.last_seen >= issues.last_seen THEN excluded.platform ELSE issues.platform END,
            environment = CASE WHEN excluded.last_seen >= issues.last_seen THEN excluded.environment ELSE issues.environment END,
            release = CASE WHEN excluded.last_seen >= issues.last_seen THEN excluded.release ELSE issues.release END,
            first_seen = CASE WHEN excluded.first_seen < issues.first_seen THEN excluded.first_seen ELSE issues.first_seen END,
            last_seen = CASE WHEN excluded.last_seen > issues.last_seen THEN excluded.last_seen ELSE issues.last_seen END,
            event_count = issues.event_count + 1,
            unhandled = CASE WHEN excluded.unhandled = 1 THEN 1 ELSE issues.unhandled END
         RETURNING id, short_id, title, culprit, stored_count, sample_window_start`),
		newIssueID, target.ID, event.Fingerprint, event.Title, event.Culprit, event.Level, platformName,
		event.Environment, event.Release, event.Timestamp, event.Timestamp, newIssueID,
		platform.Bit(eventUnhandled(event)),
	).Scan(&issueID, &storedShortID, &title, &culprit, &storedCount, &windowStart); err != nil {
		return nil, err
	}
	// A new issue holds its id as a short id until here, so only a new issue
	// takes a number and short ids have no gaps.
	if issueID == newIssueID {
		var nextIssue int64
		var slug string
		if err := tx.QueryRowContext(ctx, statement(
			"UPDATE error_apps SET next_issue = next_issue + 1 WHERE id = ? RETURNING next_issue, slug"),
			target.ID).Scan(&nextIssue, &slug); err != nil {
			return nil, err
		}
		// Slugs are lower case and unique on the instance, and the number has no dash,
		// so no two apps share a short id.
		storedShortID = sql.NullString{String: strings.ToUpper(slug) + "-" + strconv.FormatInt(nextIssue-1, 10), Valid: true}
		if _, err := tx.ExecContext(ctx, statement("UPDATE issues SET short_id = ? WHERE id = ?"),
			storedShortID.String, issueID); err != nil {
			return nil, err
		}
	}
	result := &ingested{id: eventID}
	alert := issueAlert{issueID: issueID, shortID: storedShortID.String, title: title, culprit: nullable(culprit)}
	if issueID == newIssueID {
		alert.event = status.EventIssueNew
		result.alert = &alert
	} else {
		// A conditional update, so of two concurrent events only one sees the reopen.
		reopened, err := tx.ExecContext(ctx, statement(
			"UPDATE issues SET status = 'unresolved' WHERE id = ? AND status = 'resolved'"), issueID)
		if err != nil {
			return nil, err
		}
		if count, err := reopened.RowsAffected(); err != nil {
			return nil, err
		} else if count == 1 {
			alert.event = status.EventIssueRegressed
			result.alert = &alert
		}
	}
	keepFirst = max(keepFirst, 1)
	windowOpen := false
	if windowStart.Valid {
		if start, ok := parseRFC3339(windowStart.String); ok {
			windowOpen = time.Since(start) < time.Duration(max(windowSecs, 1))*time.Second
		}
	}
	if storedCount < keepFirst || !windowOpen {
		hashes := userHashes(appKey, event)
		payload := storedPayload(event.Raw)
		userKey := ""
		if len(hashes) > 0 {
			userKey = hashes[0]
		}
		if _, err := tx.ExecContext(ctx, statement(
			`INSERT INTO events (
                id, app_id, issue_id, timestamp, level, title, environment, release, user_key, payload,
                replay_id, trace_id
             ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
			eventID, target.ID, issueID, event.Timestamp, event.Level, event.Title, event.Environment,
			event.Release, userKey, payload, replayTag(event), traceTag(event)); err != nil {
			return nil, err
		}
		for _, hash := range hashes {
			if _, err := tx.ExecContext(ctx, statement(insertUser), hash, eventID); err != nil {
				return nil, err
			}
		}
		nextStored := storedCount + 1
		nextWindow := nullable(windowStart)
		if nextStored >= keepFirst {
			now := nowText()
			nextWindow = &now
		}
		if _, err := tx.ExecContext(ctx, statement(
			"UPDATE issues SET stored_count = ?, sample_window_start = ? WHERE id = ?"),
			nextStored, nextWindow, issueID); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return result, nil
}

func setDailyQuota(ctx context.Context, db platform.Querier, workspaceID platform.ID, id string, dailyQuota *int64) (*errorApp, error) {
	found, err := getApp(ctx, db, workspaceID, id)
	if err != nil {
		return nil, err
	}
	if _, err := db.ExecContext(ctx, statement("UPDATE error_apps SET daily_quota = ? WHERE id = ?"), dailyQuota, found.ID); err != nil {
		return nil, err
	}
	return getApp(ctx, db, workspaceID, found.ID)
}

func setProtection(ctx context.Context, db platform.Querier, workspaceID platform.ID, id string, allowedDomains []string, filters []inboundFilter, spikeProtection bool) (*errorApp, error) {
	found, err := getApp(ctx, db, workspaceID, id)
	if err != nil {
		return nil, err
	}
	if _, err := db.ExecContext(ctx, statement(
		"UPDATE error_apps SET allowed_domains = ?, inbound_filters = ?, spike_protection = ? WHERE id = ?"),
		strings.Join(allowedDomains, "\n"), filterList(filters), platform.Bit(spikeProtection), found.ID); err != nil {
		return nil, err
	}
	return getApp(ctx, db, workspaceID, found.ID)
}

func slugify(name string) string {
	var slug strings.Builder
	last := byte(0)
	for _, ch := range name {
		if isASCIIAlphanumeric(ch) {
			last = asciiLower(string(ch))[0]
			slug.WriteByte(last)
		} else if (ch == ' ' || ch == '-' || ch == '_') && last != '-' && slug.Len() > 0 {
			last = '-'
			slug.WriteByte(last)
		}
	}
	if trimmed := strings.Trim(slug.String(), "-"); trimmed != "" {
		return trimmed
	}
	return "app"
}

func uniqueSlug(ctx context.Context, db platform.Querier, base string) (string, error) {
	candidate := base
	for suffix := 2; ; suffix++ {
		var id string
		err := db.QueryRowContext(ctx, statement("SELECT id FROM error_apps WHERE slug = ?"), candidate).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return candidate, nil
		}
		if err != nil {
			return "", err
		}
		candidate = base + "-" + strconv.Itoa(suffix)
	}
}

func normalizePlatform(name string) string {
	switch name = asciiLower(strings.TrimSpace(name)); name {
	case "php", "javascript", "node", "laravel", "rust", "python", "java", "go", "ruby", "dotnet", "other":
		return name
	case "browser":
		return "javascript"
	case "nodejs":
		return "node"
	case "golang":
		return "go"
	case "csharp":
		return "dotnet"
	case "":
		return "other"
	}
	var kept []rune
	for _, ch := range name {
		if isASCIIAlphanumeric(ch) || ch == '-' {
			if kept = append(kept, ch); len(kept) == 32 {
				break
			}
		}
	}
	if len(kept) == 0 {
		return "other"
	}
	return string(kept)
}

func buildDSN(origin, publicKey, appID string) string {
	origin = strings.TrimRight(strings.TrimSpace(origin), "/")
	scheme, rest, found := strings.Cut(origin, "://")
	if !found {
		scheme, rest = "http", origin
	}
	return scheme + "://" + publicKey + "@" + rest + "/" + appID
}

// privatizeEvents hashes `user_key` and scrubs `payload` on rows stored
// before either existed. The privacy migration clears `user_key`, so each row
// runs once.
func privatizeEvents(ctx context.Context, db platform.Querier, appKey platform.AppKey) error {
	type pending struct{ id, payload string }
	for {
		rows, err := db.QueryContext(ctx, "SELECT id, payload FROM events WHERE user_key IS NULL LIMIT 500")
		if err != nil {
			return err
		}
		var batch []pending
		for rows.Next() {
			var row pending
			if err := rows.Scan(&row.id, &row.payload); err != nil {
				rows.Close()
				return err
			}
			batch = append(batch, row)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(batch) == 0 {
			return nil
		}
		for _, row := range batch {
			var hashes []string
			payload := "{}"
			if raw, err := decodeValue([]byte(row.payload)); err == nil {
				hashes = userHashes(appKey, normalizeEvent(cloneValue(raw)))
				scrub.RawEvent(raw)
				payload = marshalValue(raw)
			}
			for _, hash := range hashes {
				if _, err := db.ExecContext(ctx, statement(insertUser), hash, row.id); err != nil {
					return err
				}
			}
			userKey := ""
			if len(hashes) > 0 {
				userKey = hashes[0]
			}
			if _, err := db.ExecContext(ctx, statement("UPDATE events SET user_key = ?, payload = ? WHERE id = ?"),
				userKey, payload, row.id); err != nil {
				return err
			}
		}
	}
}

const insertUser = "INSERT INTO event_users (user_hash, event_id) VALUES (?, ?) ON CONFLICT DO NOTHING"

func eventUnhandled(event *normalizedEvent) bool {
	return slices.ContainsFunc(event.Exceptions, func(exception exceptionInfo) bool {
		return exception.Handled != nil && !*exception.Handled
	})
}

// replayTag is the `replayId` tag that the Sentry browser SDK sets while it records.
func replayTag(event *normalizedEvent) *string {
	for _, tag := range event.Tags {
		if tag.Key == "replayId" {
			if id := asciiLower(tag.Value); isReplayID(id) {
				return &id
			}
			return nil
		}
	}
	return nil
}

// traceTag is `contexts.trace.trace_id`, which links the event to its
// OpenTelemetry trace.
func traceTag(event *normalizedEvent) *string {
	text, ok := getString(event.Contexts["trace"], "trace_id")
	if !ok {
		return nil
	}
	id := asciiLower(text)
	if len(id) != 32 || !isLowerHex(id) || strings.Trim(id, "0") == "" {
		return nil
	}
	return &id
}

// storedPayload is the JSON of an event for `events.payload`: without its
// secrets, and inside the caps of limitRawEvent. It leaves raw as it is.
func storedPayload(raw map[string]any) string {
	stored := cloneValue(raw).(map[string]any)
	scrub.RawEvent(stored)
	limitRawEvent(stored)
	return marshalValue(stored)
}

// userHashes is the hash of every identity on the event, in this order. The
// first one is the event's `user_key`, which counts distinct users.
func userHashes(appKey platform.AppKey, event *normalizedEvent) []string {
	return identityHashes(appKey, event.User, "id", "email", "username", "ip_address")
}

func identityHashes(appKey platform.AppKey, user any, fields ...string) []string {
	var hashes []string
	for _, key := range fields {
		value, ok := getString(user, key)
		if !ok {
			continue
		}
		if value = strings.TrimSpace(value); value == "" || value == "{{auto}}" {
			continue
		}
		if hash := hashUserKey(appKey, value); !slices.Contains(hashes, hash) {
			hashes = append(hashes, hash)
		}
	}
	return hashes
}

// hashUserKey is keyed, so the stored value cannot be reversed with a list of
// emails or addresses. Lowercased so `Ada@Example.com` and `ada@example.com`
// match, with the full Unicode mapping of lowercase.
func hashUserKey(appKey platform.AppKey, value string) string {
	digest := sha256.New()
	digest.Write(appKey[:])
	digest.Write([]byte{0})
	digest.Write([]byte(lowercase(strings.TrimSpace(value))))
	return hex.EncodeToString(digest.Sum(nil)[:16])
}
