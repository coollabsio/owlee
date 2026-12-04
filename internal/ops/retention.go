package ops

import (
	"context"
	"math"
	"time"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/errortrack"
	"github.com/coollabsio/owlee/internal/insights"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/telemetry"
)

// Retention deletes raw ingest rows in batches. Analytics daily rollups stay,
// because those are what the dashboards read. An issue stays while it has a
// stored event, and goes once its last event has aged out. Dead sessions and
// used or expired email links go too.

const pruneBatch = 500

type PruneStats struct {
	ErrorEvents     uint64
	ErrorIssues     uint64
	AnalyticsEvents uint64
}

// PruneExpired applies every retention setting. The status scheduler calls it
// hourly through app.Hooks.PruneExpired. (retention::prune_expired)
func PruneExpired(ctx context.Context, a *app.App) (PruneStats, error) {
	now := time.Now().UTC()
	ingest := &a.Config.Ingest
	nowUnix, nowMs := now.Unix(), now.UnixMilli()
	errorBefore := now.AddDate(0, 0, -int(ingest.ErrorRetentionDays)).Format("2006-01-02T15:04:05.000Z")
	analyticsBefore := nowUnix - saturatingMul(ingest.AnalyticsRetentionDays, 86_400)
	if err := pruneAuth(ctx, a.DB, nowMs); err != nil {
		return PruneStats{}, err
	}
	// The spike baseline reads 7 days. One more covers the hour in progress.
	if _, err := a.DB.ExecContext(ctx, "DELETE FROM error_hourly_usage WHERE hour < $1", nowUnix-8*86_400); err != nil {
		return PruneStats{}, err
	}
	if err := errortrack.PruneReplayUsage(ctx, a.DB, nowUnix-8*86_400); err != nil {
		return PruneStats{}, err
	}
	if _, err := errortrack.PruneReplays(ctx, a.DB, nowMs-saturatingMul(ingest.ReplayRetentionDays, 86_400_000)); err != nil {
		return PruneStats{}, err
	}
	// An upload that never assembled leaves its chunks.
	if _, err := deleteBatches(ctx, a.DB, "DELETE FROM sourcemap_chunks WHERE (workspace_id, sha1) IN "+
		"(SELECT workspace_id, sha1 FROM sourcemap_chunks WHERE created_at < $1 LIMIT 500)", nowMs-86_400_000); err != nil {
		return PruneStats{}, err
	}
	if _, err := deleteBatches(ctx, a.DB, "DELETE FROM sourcemap_files WHERE (app_id, debug_id) IN "+
		"(SELECT app_id, debug_id FROM sourcemap_files WHERE last_used_at < $1 LIMIT 500)",
		nowMs-saturatingMul(ingest.SourcemapRetentionDays, 86_400_000)); err != nil {
		return PruneStats{}, err
	}
	// Also the bundles whose apps were all deleted. A bundle and its files are stored in one transaction.
	if _, err := deleteBatches(ctx, a.DB, "DELETE FROM sourcemap_bundles WHERE id IN (SELECT id FROM sourcemap_bundles b WHERE created_at < $1 "+
		"AND NOT EXISTS (SELECT 1 FROM sourcemap_files f WHERE f.bundle_id = b.id) LIMIT 500)", nowMs); err != nil {
		return PruneStats{}, err
	}
	err := telemetry.Prune(ctx, a.DB, telemetry.Cutoffs{
		LogsBeforeMs:        nowMs - saturatingMul(ingest.LogRetentionDays, 86_400_000),
		SpansBeforeUs:       saturatingMul(nowMs-saturatingMul(ingest.TraceRetentionDays, 86_400_000), 1000),
		RollupsBeforeMinute: floorDiv(nowMs-saturatingMul(ingest.RollupRetentionDays, 86_400_000), 60_000),
	})
	if err != nil {
		return PruneStats{}, err
	}
	// Loading this month's salt deletes last month's, even with no analytics traffic.
	if _, err := insights.LoadSalt(ctx, a, nowUnix); err != nil {
		return PruneStats{}, err
	}
	return PruneBefore(ctx, a.DB, errorBefore, analyticsBefore)
}

func pruneAuth(ctx context.Context, db *platform.Database, nowMs int64) error {
	if _, err := db.ExecContext(ctx,
		"DELETE FROM sessions WHERE revoked_at IS NOT NULL OR idle_expires_at <= $1 OR absolute_expires_at <= $1", nowMs); err != nil {
		return err
	}
	_, err := db.ExecContext(ctx, "DELETE FROM email_tokens WHERE used_at IS NOT NULL OR expires_at <= $1", nowMs)
	return err
}

// PruneBefore deletes error events and orphaned issues older than errorBefore
// (RFC 3339 text) and raw analytics rows older than analyticsBeforeUnix.
// (retention::prune_before)
func PruneBefore(ctx context.Context, db *platform.Database, errorBefore string, analyticsBeforeUnix int64) (PruneStats, error) {
	var stats PruneStats
	var err error
	stats.ErrorEvents, err = deleteBatches(ctx, db,
		"DELETE FROM events WHERE id IN (SELECT id FROM events WHERE timestamp < $1 ORDER BY timestamp LIMIT 500)", errorBefore)
	if err != nil {
		return PruneStats{}, err
	}
	// An issue seen again inside the retention window stays, even when a
	// privacy request has removed its events.
	stats.ErrorIssues, err = deleteBatches(ctx, db,
		"DELETE FROM issues WHERE id IN (SELECT id FROM issues WHERE last_seen < $1 "+
			"AND NOT EXISTS (SELECT 1 FROM events WHERE events.issue_id = issues.id) LIMIT 500)", errorBefore)
	if err != nil {
		return PruneStats{}, err
	}
	stats.AnalyticsEvents, err = insights.PruneAnalytics(ctx, db, analyticsBeforeUnix)
	if err != nil {
		return PruneStats{}, err
	}
	return stats, nil
}

func deleteBatches(ctx context.Context, db *platform.Database, query string, before any) (uint64, error) {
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
		if deleted < pruneBatch {
			return total, nil
		}
	}
}

func saturatingMul(a, b int64) int64 {
	product := a * b
	if a != 0 && (product/a != b || (a == -1 && b == math.MinInt64)) {
		if (a < 0) != (b < 0) {
			return math.MinInt64
		}
		return math.MaxInt64
	}
	return product
}

func floorDiv(a, b int64) int64 {
	quotient := a / b
	if a%b != 0 && (a < 0) != (b < 0) {
		quotient--
	}
	return quotient
}
