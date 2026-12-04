package telemetry

import (
	"context"
	"database/sql"
	"errors"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// TraceHasSpans reports whether a live source in projects of the workspace
// has spans of the trace, for `traceSpans` on error events.
func TraceHasSpans(ctx context.Context, db *platform.Database, workspaceID platform.ID, projects app.Projects, traceID string) (bool, error) {
	var found int64
	err := db.QueryRowContext(ctx,
		"SELECT 1 AS found FROM spans s JOIN telemetry_sources t ON t.id = s.source_id "+
			"JOIN projects p ON p.id = t.project_id "+
			"WHERE s.trace_id = $1 AND p.workspace_id = $2 AND t.deleted_at IS NULL"+projects.SQL("p.id", 3)+" LIMIT 1",
		append([]any{traceID, workspaceID.String()}, projects.Args()...)...).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// Cutoffs is what retention deletes: rows older than each cutoff.
type Cutoffs struct {
	LogsBeforeMs  int64
	SpansBeforeUs int64
	// Unix minutes, as `span_rollups.minute`.
	RollupsBeforeMinute int64
}

const pruneBatch = 500

// Prune deletes old logs, spans, and rollups, and every row of a deleted
// source and then the source itself, in batches of 500 so no statement holds
// the database long.
func Prune(ctx context.Context, db *platform.Database, cutoffs Cutoffs) error {
	type source struct {
		id      string
		deleted bool
	}
	rows, err := db.QueryContext(ctx, "SELECT id, deleted_at FROM telemetry_sources")
	if err != nil {
		return err
	}
	var sources []source
	for rows.Next() {
		var id string
		var deletedAt sql.NullInt64
		if err := rows.Scan(&id, &deletedAt); err != nil {
			rows.Close()
			return err
		}
		sources = append(sources, source{id, deletedAt.Valid})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, s := range sources {
		before := func(cutoff int64) int64 {
			if s.deleted {
				return 1<<63 - 1
			}
			return cutoff
		}
		for _, step := range []struct {
			sql    string
			cutoff int64
		}{
			{"DELETE FROM logs WHERE id IN " +
				"(SELECT id FROM logs WHERE source_id = $1 AND time_ms < $2 LIMIT 500)", cutoffs.LogsBeforeMs},
			{"DELETE FROM spans WHERE (source_id, trace_id, span_id) IN " +
				"(SELECT source_id, trace_id, span_id FROM spans " +
				"WHERE source_id = $1 AND start_us < $2 LIMIT 500)", cutoffs.SpansBeforeUs},
			{"DELETE FROM span_rollups WHERE (source_id, service, operation, minute) IN " +
				"(SELECT source_id, service, operation, minute FROM span_rollups " +
				"WHERE source_id = $1 AND minute < $2 LIMIT 500)", cutoffs.RollupsBeforeMinute},
		} {
			for {
				result, err := db.ExecContext(ctx, step.sql, s.id, before(step.cutoff))
				if err != nil {
					return err
				}
				count, err := result.RowsAffected()
				if err != nil {
					return err
				}
				if count < pruneBatch {
					break
				}
			}
		}
		if s.deleted {
			if _, err := db.ExecContext(ctx, "DELETE FROM telemetry_sources WHERE id = $1", s.id); err != nil {
				return err
			}
			continue
		}
		// An operation with no rollup rows left frees its place under the cap of 200.
		if _, err := db.ExecContext(ctx,
			"DELETE FROM span_operations WHERE source_id = $1 AND NOT EXISTS "+
				"(SELECT 1 FROM span_rollups r WHERE r.source_id = span_operations.source_id "+
				"AND r.service = span_operations.service AND r.operation = span_operations.operation)",
			s.id); err != nil {
			return err
		}
	}
	return nil
}
