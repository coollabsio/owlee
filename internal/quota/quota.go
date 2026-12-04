// Package quota counts ingest per UTC day and per hour. The error, analytics,
// and telemetry intake paths and the dashboard all read it, so it imports no
// domain package.
package quota

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"time"

	"github.com/coollabsio/owlee/internal/platform"
)

// Kinds of ingest_usage rows.
const (
	Error     = "error"
	Analytics = "analytics"
)

// UsageHit is an error app or analytics site that reached its daily quota.
type UsageHit struct {
	Kind  string
	ID    string
	Name  string
	Used  int64
	Quota int64
}

// Effective is the custom quota when one is set, else the global one.
func Effective(global int64, custom *int64) int64 {
	if custom != nil {
		return *custom
	}
	return global
}

func ErrorQuota(ctx context.Context, db platform.Querier) (int64, error) {
	errorQuota, _, err := Limits(ctx, db)
	return errorQuota, err
}

func AnalyticsQuota(ctx context.Context, db platform.Querier) (int64, error) {
	_, analyticsQuota, err := Limits(ctx, db)
	return analyticsQuota, err
}

// Limits is the instance's daily error and analytics quotas.
func Limits(ctx context.Context, db platform.Querier) (errorDaily, analyticsDaily int64, err error) {
	err = db.QueryRowContext(ctx,
		"SELECT error_daily_quota, analytics_daily_quota FROM instance_settings WHERE id = 1").
		Scan(&errorDaily, &analyticsDaily)
	return errorDaily, analyticsDaily, err
}

// Used is today's count of the subject.
func Used(ctx context.Context, db platform.Querier, kind, subjectID string) (int64, error) {
	var count int64
	err := db.QueryRowContext(ctx,
		"SELECT count FROM ingest_usage WHERE kind = $1 AND subject_id = $2 AND day = $3",
		kind, subjectID, Today()).Scan(&count)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return count, err
}

// Reserve counts one item against today's quota. False means the quota is used up.
func Reserve(ctx context.Context, db platform.Querier, kind, subjectID string, quota int64) (bool, error) {
	var count int64
	err := db.QueryRowContext(ctx,
		"INSERT INTO ingest_usage (kind, subject_id, day, count) VALUES ($1, $2, $3, 1) "+
			"ON CONFLICT (kind, subject_id, day) DO UPDATE SET count = ingest_usage.count + 1 "+
			"WHERE ingest_usage.count < $4 "+
			"RETURNING count",
		kind, subjectID, Today(), quota).Scan(&count)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

const baselineHours = 168

// SpikeLimit is the hourly limit of an error app: three times the mean plus
// three standard deviations of the last 168 hours, and at least a 24th of the daily cap.
func SpikeLimit(sum, sumSquares, dailyCap int64) int64 {
	hours := float64(baselineHours)
	mean := float64(sum) / hours
	deviation := math.Sqrt(math.Max(float64(sumSquares)/hours-mean*mean, 0))
	floor := (max(dailyCap, 1) + 23) / 24
	return max(floor, saturate(math.Ceil(3*mean+3*deviation)))
}

// saturate converts value to int64. NaN is 0, and a value out of range is
// the nearest int64 bound, where a plain conversion is undefined.
func saturate(value float64) int64 {
	switch {
	case math.IsNaN(value):
		return 0
	case value >= math.MaxInt64:
		return math.MaxInt64
	case value <= math.MinInt64:
		return math.MinInt64
	}
	return int64(value)
}

// CurrentHour is the Unix second at which the current hour started.
func CurrentHour() int64 {
	now := time.Now().Unix()
	return now - mod(now, 3600)
}

func SecsUntilNextHour() uint64 {
	return uint64(3600 - mod(time.Now().Unix(), 3600))
}

func mod(value, divisor int64) int64 {
	return ((value % divisor) + divisor) % divisor
}

func HourUsed(ctx context.Context, db platform.Querier, appID string, hour int64) (int64, error) {
	var count int64
	err := db.QueryRowContext(ctx, "SELECT count FROM error_hourly_usage WHERE app_id = $1 AND hour = $2", appID, hour).Scan(&count)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return count, err
}

// HourBaseline is the sum and the sum of squares of the 168 hourly counts before hour.
func HourBaseline(ctx context.Context, db platform.Querier, appID string, hour int64) (total, squares int64, err error) {
	err = db.QueryRowContext(ctx,
		"SELECT CAST(COALESCE(SUM(count), 0) AS BIGINT) AS total, "+
			"CAST(COALESCE(SUM(count * count), 0) AS BIGINT) AS squares "+
			"FROM error_hourly_usage WHERE app_id = $1 AND hour >= $2 AND hour < $3",
		appID, hour-baselineHours*3600, hour).Scan(&total, &squares)
	return total, squares, err
}

// ReserveHour counts one event against the hour's limit. False means the limit is reached.
func ReserveHour(ctx context.Context, db platform.Querier, appID string, hour, limit int64) (bool, error) {
	var count int64
	err := db.QueryRowContext(ctx,
		"INSERT INTO error_hourly_usage (app_id, hour, count) VALUES ($1, $2, 1) "+
			"ON CONFLICT (app_id, hour) DO UPDATE SET count = error_hourly_usage.count + 1 "+
			"WHERE error_hourly_usage.count < $3 "+
			"RETURNING count",
		appID, hour, limit).Scan(&count)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// Hits lists the error apps and then the analytics sites of the workspace
// that reached today's quota. projectID nil covers every project.
func Hits(ctx context.Context, db platform.Querier, workspaceID platform.ID, projectID *platform.ID) ([]UsageHit, error) {
	day := Today()
	project := ""
	if projectID != nil {
		project = projectID.String()
	}
	hits := []UsageHit{}
	for _, source := range []struct{ kind, query string }{
		{Error, "SELECT p.id, p.name, u.count AS used, " +
			"COALESCE(p.daily_quota, s.error_daily_quota) AS quota " +
			"FROM error_apps p " +
			"JOIN projects pr ON pr.id = p.project_id " +
			"JOIN instance_settings s ON s.id = 1 " +
			"JOIN ingest_usage u ON u.kind = 'error' AND u.subject_id = p.id AND u.day = $1 " +
			"WHERE u.count >= COALESCE(p.daily_quota, s.error_daily_quota) " +
			"AND pr.workspace_id = $2 AND ($3 = '' OR pr.id = $3) " +
			"ORDER BY p.name"},
		{Analytics, "SELECT p.id, p.name, u.count AS used, " +
			"COALESCE(p.daily_quota, s.analytics_daily_quota) AS quota " +
			"FROM insight_sites p " +
			"JOIN projects pr ON pr.id = p.project_id " +
			"JOIN instance_settings s ON s.id = 1 " +
			"JOIN ingest_usage u ON u.kind = 'analytics' AND u.subject_id = p.id AND u.day = $1 " +
			"WHERE u.count >= COALESCE(p.daily_quota, s.analytics_daily_quota) " +
			"AND pr.workspace_id = $2 AND ($3 = '' OR pr.id = $3) " +
			"ORDER BY p.name"},
	} {
		rows, err := db.QueryContext(ctx, source.query, day, workspaceID.String(), project)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			hit := UsageHit{Kind: source.kind}
			if err := rows.Scan(&hit.ID, &hit.Name, &hit.Used, &hit.Quota); err != nil {
				rows.Close()
				return nil, err
			}
			hits = append(hits, hit)
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return hits, nil
}

// Today is the UTC date as YYYY-MM-DD, the `day` of ingest_usage.
func Today() string { return time.Now().UTC().Format("2006-01-02") }

func nextMidnight(now time.Time) time.Time {
	return time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, time.UTC)
}

// ResetsAt is the next UTC midnight as RFC 3339 with whole seconds.
func ResetsAt() string {
	return nextMidnight(time.Now().UTC()).Format("2006-01-02T15:04:05Z")
}

func SecsUntilUTCMidnight() uint64 {
	now := time.Now().UTC()
	return uint64(max(int64(nextMidnight(now).Sub(now)/time.Second), 1))
}
