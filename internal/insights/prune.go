package insights

import (
	"context"

	"github.com/coollabsio/owlee/internal/platform"
)

const pruneBatch = 500

func pruneAnalytics(ctx context.Context, db platform.Querier, before int64) (uint64, error) {
	events, err := deleteBatches(ctx, db,
		"DELETE FROM insight_events WHERE id IN (SELECT id FROM insight_events WHERE timestamp < $1 ORDER BY timestamp LIMIT 500)", before)
	if err != nil {
		return 0, err
	}
	for _, query := range []string{
		"DELETE FROM insight_visits WHERE id IN (SELECT id FROM insight_visits WHERE last_at < $1 LIMIT 500)",
		"DELETE FROM insight_site_sessions WHERE (site_id, day, session_id) IN " +
			"(SELECT site_id, day, session_id FROM insight_site_sessions WHERE day < $1 LIMIT 500)",
		"DELETE FROM insight_link_sessions WHERE (link_id, day, session_id) IN " +
			"(SELECT link_id, day, session_id FROM insight_link_sessions WHERE day < $1 LIMIT 500)",
		"DELETE FROM insight_flag_calls WHERE (flag_id, value, day) IN " +
			"(SELECT flag_id, value, day FROM insight_flag_calls WHERE day < $1 LIMIT 500)",
		"DELETE FROM insight_flag_call_events WHERE (flag_id, uuid) IN " +
			"(SELECT flag_id, uuid FROM insight_flag_call_events WHERE day < $1 LIMIT 500)",
	} {
		if _, err := deleteBatches(ctx, db, query, before); err != nil {
			return 0, err
		}
	}
	return events, nil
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
		if deleted < pruneBatch {
			return total, nil
		}
	}
}
