// Package status owns monitors, the checker and its scheduler, agents,
// incidents, maintenances, status pages, banners, and notification channels.
package status

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/coollabsio/owlee/internal/accounts"
	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/storage"
)

// Register adds the routes of this package.
func Register(r *app.Routes, a *app.App) {
	h := handlers{a}
	// Cross-product summaries with the audit log stay with the session.
	r.Cookie("GET /overview", h.overview)

	status := func(pattern string, handler app.Handler) { r.Product(app.ProductStatus, pattern, handler) }
	status("GET /monitors", h.listMonitors)
	status("POST /monitors", h.createMonitor)
	status("POST /monitors/test", h.testMonitor)
	status("GET /monitors/{id}", h.getMonitor)
	status("PUT /monitors/{id}", h.updateMonitor)
	status("DELETE /monitors/{id}", h.deleteRoute(visible(h.workspaceMonitor), deleteFrom("monitors"), "monitor.deleted", "monitor"))
	status("POST /monitors/{id}/checks", h.runCheck)
	status("POST /monitors/{id}/active", h.setActive)
	status("POST /monitors/{id}/heartbeat-token", h.rotateHeartbeatToken)

	r.Open("GET /heartbeat/{token}", h.heartbeatPing)
	r.Open("POST /heartbeat/{token}", h.heartbeatPing)

	status("GET /pages", h.listPages)
	status("POST /pages", h.createPage)
	status("GET /pages/{id}", h.getPage)
	status("PUT /pages/{id}", h.updatePage)
	status("DELETE /pages/{id}", h.deleteRoute(visible(h.workspacePage), deleteFrom("status_pages"), "page.deleted", "page"))

	status("GET /incidents", h.listIncidents)
	status("POST /incidents", h.createIncident)
	status("GET /incidents/{id}", h.getIncident)
	status("PUT /incidents/{id}", h.editIncident)
	status("DELETE /incidents/{id}", h.deleteRoute(visible(h.workspaceIncident), deleteFrom("incidents"), "incident.deleted", "incident"))
	status("POST /incidents/{id}/updates", h.addUpdate)
	status("PUT /incidents/{id}/updates/{update_id}", h.editUpdate)

	status("GET /maintenances", h.listMaintenances)
	status("POST /maintenances", h.createMaintenance)
	status("PUT /maintenances/{id}", h.updateMaintenance)
	status("DELETE /maintenances/{id}", h.deleteRoute(visible(h.workspaceMaintenance), deleteFrom("maintenances"), "maintenance.deleted", "maintenance"))

	// Private agents. Create and rotate return the agent's secret.
	agents := func(pattern string, handler app.Handler) { r.Product(app.ProductAgents, pattern, handler) }
	agents("GET /agents", h.listAgents)
	agents("POST /agents", h.createAgent)
	agents("PUT /agents/{id}", h.renameAgent)
	agents("DELETE /agents/{id}", h.deleteAgent)
	r.ProductAdminAccess(app.ProductAgents, "POST /agents/{id}/token", h.rotateAgentToken)

	notifications := func(pattern string, handler app.Handler) { r.Product(app.ProductNotifications, pattern, handler) }
	notifications("GET /notifications", h.listChannels)
	notifications("POST /notifications", h.createChannel)
	notifications("PUT /notifications/{id}", h.updateChannel)
	notifications("DELETE /notifications/{id}", h.deleteRoute(unlimited, deleteChannel, "notification.deleted", "notification"))
	notifications("POST /notifications/{id}/test", h.testChannel)

	// No auth, so a bearer header changes nothing. Each handler rate limits.
	r.Open("GET /public/{slug}", h.publicPage)
	r.Open("GET /public/{slug}/incidents", h.publicPageIncidents)
	a.Hooks.StatusPageMeta = h.statusPageMeta
	a.Hooks.StatusPageHost = h.statusPageHost

	r.Open("POST /agent/checks", h.agentChecks)
	r.Open("POST /agent/heartbeat", h.agentHeartbeat)
	r.Open("POST /agent/results", h.agentResult)
}

// scheduler is what the loop remembers between ticks.
type scheduler struct {
	started     platform.TimestampMillis
	lastRecheck int64
}

func newScheduler(started platform.TimestampMillis) *scheduler {
	return &scheduler{started: started, lastRecheck: started.Millis()}
}

// Run runs the scheduler and retention loops until ctx ends, waits for both,
// and then gives up the scheduler lock, so the next process takes over at
// once instead of when the lock expires. `serve` calls it once.
func Run(ctx context.Context, a *app.App) {
	var loops sync.WaitGroup
	loops.Add(2)
	app.Go("scheduler", func() { defer loops.Done(); start(ctx, a) })
	app.Go("retention", func() { defer loops.Done(); retain(ctx, a) })
	loops.Wait()
	released, cancel := app.Detached(ctx, 5*time.Second)
	defer cancel()
	if err := releaseSchedulerLock(released, a.DB, a.SchedulerID); err != nil {
		logError("releasing the scheduler lock failed", err)
	}
}

// start runs the scheduler loop until ctx ends.
func start(ctx context.Context, a *app.App) {
	state := newScheduler(platform.Now())
	for {
		state.guardedTick(ctx, a, platform.Now())
		if err := a.DB.Checkpoint(ctx); err != nil && ctx.Err() == nil {
			logError("database checkpoint failed", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

const (
	retainEvery = time.Hour
	// A run that takes longer ends here. The deletes are batched, so the next
	// run goes on where this one stopped.
	retainLimit = 15 * time.Minute
	// How often a process that did not run retention asks for the lock again.
	retainPoll = time.Minute
)

// retain deletes expired rows hourly until ctx ends, apart from the scheduler
// loop, so a large backlog does not hold up the checks. Like the checks, it
// runs only in the process that holds the scheduler lock.
func retain(ctx context.Context, a *app.App) {
	var lastRun time.Time
	for {
		if time.Since(lastRun) >= retainEvery && guardedRetain(ctx, a, platform.Now()) {
			lastRun = time.Now()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(retainPoll):
		}
	}
}

// guardedRetain runs retention when this process holds the scheduler lock,
// and says whether it did. A panic ends the run, and the next poll tries again.
func guardedRetain(ctx context.Context, a *app.App, at platform.TimestampMillis) (ran bool) {
	defer app.Recover("retention")
	now := at.Millis()
	leader, err := trySchedulerLock(ctx, a.DB, a.SchedulerID, now)
	if err != nil || !leader {
		if err != nil && ctx.Err() == nil {
			logError("retention lock failed", err)
		}
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, retainLimit)
	defer cancel()
	// A step that fails is logged, and the next step runs.
	retentionMs := saturatingMul(a.Config.Ingest.CheckRetentionDays, 86_400_000)
	if err := prune(ctx, a.DB, now-retentionMs); err != nil {
		logError("check retention failed", err)
	}
	if a.Hooks.PruneExpired != nil {
		if err := a.Hooks.PruneExpired(ctx); err != nil {
			logError("ingest retention failed", err)
		}
	}
	if err := a.DB.ReclaimFreePages(ctx); err != nil {
		logError("incremental vacuum failed", err)
	}
	if err := a.DB.Optimize(ctx); err != nil {
		logError("database optimize failed", err)
	}
	return true
}

// guardedTick keeps the loop alive when a tick panics: the next tick runs a second later.
func (s *scheduler) guardedTick(ctx context.Context, a *app.App, at platform.TimestampMillis) {
	defer app.Recover("scheduler tick")
	if err := s.tick(ctx, a, at); err != nil && ctx.Err() == nil {
		logError("scheduler tick failed", err)
	}
}

// The longest probe is the 120 s a monitor may set as its timeout. The rest
// is for the queries around it.
const probeLimit = 3 * time.Minute

// tick does one round of scheduler work when this process holds the leader
// lock. Probes and delivery retries run detached, so a slow target does not
// delay the next tick. They do not end with ctx: a probe that is cut off
// would be recorded as a failed check.
func (s *scheduler) tick(ctx context.Context, a *app.App, at platform.TimestampMillis) error {
	now := at.Millis()
	leader, err := trySchedulerLock(ctx, a.DB, a.SchedulerID, now)
	if err != nil || !leader {
		return err
	}
	due, err := dueMonitors(ctx, a.DB, now, 20)
	if err != nil {
		return err
	}
	for _, monitor := range due {
		if monitor.JobType == JobHeartbeat {
			if err := missHeartbeat(ctx, a, monitor.ID, at, s.started); err != nil {
				slog.Error("recording a missed heartbeat failed", "error", err, "id", monitor.ID.String())
			}
			continue
		}
		claimed, err := claimMonitor(ctx, a.DB, monitor.ID, now, now+saturatingMul(monitor.IntervalSeconds, 1000))
		if err != nil {
			return err
		}
		if !claimed {
			continue
		}
		id := monitor.ID
		app.Go("monitor check", func() {
			detached, cancel := app.Detached(ctx, probeLimit)
			defer cancel()
			err := execute(detached, a, id)
			if err != nil && !app.Is(err, app.KindBusy) && !app.Is(err, app.KindNotFound) && !app.Is(err, app.KindOffline) {
				slog.Error("monitor check failed", "error", err, "id", id.String())
			}
		})
	}
	if err := reconcileAgents(ctx, a, at, s.started); err != nil {
		logError("agent liveness check failed", err)
	}
	// Claims keep two overlapping runs off the same delivery.
	sendDue(ctx, a, at)
	storage.Tick(ctx, a, now)
	if now-s.lastRecheck >= saturatingMul(a.Config.Ingest.DomainRecheckSecs, 1000) {
		cleared, err := accounts.RecheckVerified(ctx, a)
		switch {
		case err != nil:
			logError("domain re-check failed", err)
		case cleared > 0:
			slog.Info("domains lost TXT verification", "cleared", cleared)
		}
		s.lastRecheck = now
	}
	return nil
}
