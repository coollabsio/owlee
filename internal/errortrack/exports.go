package errortrack

import (
	"context"

	"github.com/coollabsio/owlee/internal/platform"
)

// PruneReplays deletes replays last received before beforeMs (Unix
// milliseconds), segments first, and returns the number of replays deleted.
// (errors::prune_replays)
func PruneReplays(ctx context.Context, db *platform.Database, beforeMs int64) (uint64, error) {
	return pruneReplays(ctx, db, beforeMs)
}

// PruneReplayUsage deletes replay hourly and daily usage rows older than
// beforeUnix (Unix seconds). (errors::prune_replay_usage)
func PruneReplayUsage(ctx context.Context, db *platform.Database, beforeUnix int64) error {
	return pruneReplayUsage(ctx, db, beforeUnix)
}
