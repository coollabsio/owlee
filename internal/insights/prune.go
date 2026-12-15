package insights

import (
	"context"

	"github.com/coollabsio/owlee/internal/platform"
)

func pruneAnalytics(ctx context.Context, db *platform.Database, before int64) (uint64, error) {
	events, err := db.DeleteBatches(ctx,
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
		if _, err := db.DeleteBatches(ctx, query, before); err != nil {
			return 0, err
		}
	}
	return events, nil
}
