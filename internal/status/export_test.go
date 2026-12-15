package status

import (
	"context"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// Scheduler is the scheduler loop's state, for tests that drive ticks by hand.
type Scheduler = scheduler

func NewScheduler(started platform.TimestampMillis) *Scheduler { return newScheduler(started) }

func (s *Scheduler) Tick(ctx context.Context, a *app.App, at platform.TimestampMillis) error {
	return s.tick(ctx, a, at)
}

func GuardedRetain(ctx context.Context, a *app.App, at platform.TimestampMillis) bool {
	return guardedRetain(ctx, a, at)
}

func TrySchedulerLock(ctx context.Context, db platform.Querier, owner string, now int64) (bool, error) {
	return trySchedulerLock(ctx, db, owner, now)
}

func Prune(ctx context.Context, db *platform.Database, olderThan int64) error {
	return prune(ctx, db, olderThan)
}

func Execute(ctx context.Context, a *app.App, id platform.ID) error { return execute(ctx, a, id) }

func Submit(ctx context.Context, a *app.App, id platform.ID, outcome Outcome, region string) error {
	return submit(ctx, a, id, outcome, region)
}

func ReconcileAgents(ctx context.Context, a *app.App, now, watchingSince platform.TimestampMillis) error {
	return reconcileAgents(ctx, a, now, watchingSince)
}

func RetryDue(ctx context.Context, a *app.App, now platform.TimestampMillis) (int, error) {
	return retryDue(ctx, a, now)
}

const (
	LeaseMs      = leaseMs
	AgentGraceMs = agentGraceMs
)

var RetryDelaysMs = retryDelaysMs
