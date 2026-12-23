package status

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"unicode/utf8"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

const localRegion = "local"

// Outcome is a judged check result. An agent posts it as JSON.
type Outcome struct {
	Status     CheckStatus `json:"status"`
	StatusCode *int64      `json:"status_code"`
	LatencyMs  int64       `json:"latency_ms"`
	Error      *string     `json:"error"`
}

func maintenanceOutcome() Outcome {
	reason := "Skipped during a maintenance window."
	return Outcome{Status: CheckMaintenance, Error: &reason}
}

const unreadableRequest = "The saved request headers and body do not open with OWLEE_APP_KEY. " +
	"Restore the key the server used before, or edit the monitor and enter them again."

// Longest check error that is stored. An agent chooses this text.
const maxErrorBytes = 1024

func autoTitle(name string) string { return name + " is down" }

const (
	autoDownPrefix      = "Owlee recorded "
	autoRecoveredSuffix = " are succeeding again. This incident was resolved automatically."
)

func judgeProbe(rules *Rules, probe *Probe) Outcome {
	judgement := Judge(rules, probe)
	return Outcome{Status: judgement.Status, StatusCode: probe.StatusCode, LatencyMs: probe.LatencyMs, Error: judgement.Error}
}

// execute runs a check from this server and records it.
func execute(ctx context.Context, a *app.App, id platform.ID) error {
	monitor, err := activeMonitor(ctx, a, id)
	if err != nil {
		return err
	}
	if monitor.JobType == JobHeartbeat {
		return app.Conflict(heartbeatNotProbed)
	}
	release, ok := a.Inflight.TryAcquire(id.String())
	if !ok {
		return app.Busy()
	}
	defer release()
	now := platform.Now()
	paused, err := inMaintenance(ctx, a.DB, id, now.Millis())
	if err != nil {
		return err
	}
	outcome := maintenanceOutcome()
	if !paused {
		if outcome, err = trial(ctx, a, monitor); err != nil {
			return err
		}
	}
	return record(ctx, a, monitor, outcome, localRegion, now)
}

// trial probes and judges a monitor from this server without recording anything.
func trial(ctx context.Context, a *app.App, monitor *Monitor) (Outcome, error) {
	request, ok := monitor.Request.open(a.Config.AppKey, monitor.ID)
	if !ok {
		slog.Warn("monitor request does not open with OWLEE_APP_KEY", "monitor", monitor.ID.String())
		reason := unreadableRequest
		return Outcome{Status: CheckFailure, Error: &reason}, nil
	}
	probe := runProbe(ctx, a.MonitorHTTP, newJob(monitor, request))
	// A caller that went away proves nothing about the target or the network.
	if err := ctx.Err(); err != nil {
		return Outcome{}, err
	}
	if probe.TransportError != nil && !connectivityOf(a).online(ctx) {
		return Outcome{}, app.Offline()
	}
	return judgeProbe(&Rules{
		JobType:         monitor.JobType,
		ExpectedStatus:  monitor.ExpectedStatus,
		DegradedAfterMs: monitor.DegradedAfterMs,
		Assertions:      monitor.Assertions,
	}, &probe), nil
}

// submit records an outcome that an agent judged inside its network.
func submit(ctx context.Context, a *app.App, id platform.ID, outcome Outcome, region string) error {
	monitor, err := activeMonitor(ctx, a, id)
	if err != nil {
		return err
	}
	release, ok := a.Inflight.TryAcquire(id.String())
	if !ok {
		return app.Busy()
	}
	defer release()
	now := platform.Now()
	if monitor.AgentLostAt != nil {
		if err := agentReturned(ctx, a, monitor, region, now); err != nil {
			return err
		}
		if monitor, err = activeMonitor(ctx, a, id); err != nil {
			return err
		}
	}
	paused, err := inMaintenance(ctx, a.DB, id, now.Millis())
	if err != nil {
		return err
	}
	if paused {
		outcome = maintenanceOutcome()
	}
	return record(ctx, a, monitor, outcome, region, now)
}

func activeMonitor(ctx context.Context, a *app.App, id platform.ID) (*Monitor, error) {
	monitor, err := getMonitor(ctx, a.DB, id)
	if err != nil {
		return nil, err
	}
	if monitor == nil {
		return nil, app.NotFound()
	}
	if !monitor.Active {
		return nil, app.Conflict("Resume the monitor before running a check.")
	}
	return monitor, nil
}

// truncateBytes cuts text to at most limit bytes, on a character boundary.
func truncateBytes(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit]
}

func saturatingMul(a, b int64) int64 {
	if a > 0 && a > math.MaxInt64/b {
		return math.MaxInt64
	}
	if a < 0 && a < math.MinInt64/b {
		return math.MinInt64
	}
	return a * b
}

func record(ctx context.Context, a *app.App, monitor *Monitor, outcome Outcome, region string, now platform.TimestampMillis) error {
	tx, err := a.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	next := now.Millis() + saturatingMul(monitor.IntervalSeconds, 1000)
	done, err := recordIn(ctx, tx, a, monitor, outcome, region, now, next)
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	done()
	return nil
}

// recordIn records a result in the caller's transaction. The caller runs
// `done` after the commit: it logs the change and sends the alerts.
func recordIn(ctx context.Context, tx platform.Querier, a *app.App, monitor *Monitor, outcome Outcome, region string,
	now platform.TimestampMillis, next int64) (done func(), err error) {
	id := monitor.ID
	if outcome.Error != nil {
		cut := truncateBytes(*outcome.Error, maxErrorBytes)
		outcome.Error = &cut
	}
	transition := ApplyOutcome(monitor.State, monitor.ConsecutiveFailures, monitor.FailureThreshold, outcome.Status)
	check := newCheck{
		ID:         platform.NewID(),
		MonitorID:  id,
		Status:     outcome.Status,
		StatusCode: outcome.StatusCode,
		LatencyMs:  outcome.LatencyMs,
		Error:      outcome.Error,
		Region:     region,
		CheckedAt:  now,
	}
	if err := insertCheck(ctx, tx, &check); err != nil {
		return nil, err
	}
	if err := bumpDaily(ctx, tx, id, now.UnixDay(), outcome.Status, outcome.LatencyMs, monitor.JobType != JobHeartbeat); err != nil {
		return nil, err
	}
	if err := saveOutcome(ctx, tx, id, transition.State, transition.ConsecutiveFailures, now.Millis(), next); err != nil {
		return nil, err
	}

	var notice *announcement
	if transition.OpenIncident {
		detail := "The check failed."
		if outcome.Error != nil {
			detail = *outcome.Error
		}
		message := fmt.Sprintf("%s%d consecutive failed checks for %s. %s", autoDownPrefix, transition.ConsecutiveFailures, monitor.Name, detail)
		incidentID, err := openIncident(ctx, tx, monitor, autoTitle(monitor.Name), message, now)
		if err != nil {
			return nil, err
		}
		if incidentID != nil {
			notice = &announcement{event: EventMonitorDown, incidentID: *incidentID, message: message}
		}
	} else if transition.ResolveIncident {
		message := "Checks for " + monitor.Name + autoRecoveredSuffix
		incidentID, err := resolveIncident(ctx, tx, id, message, now)
		if err != nil {
			return nil, err
		}
		if incidentID != nil {
			notice = &announcement{event: EventMonitorRecovered, incidentID: *incidentID, message: message}
		}
	}
	if notice != nil {
		notice.title = autoTitle(monitor.Name)
		notice.state = transition.State
		notice.check = &PayloadCheck{Status: outcome.Status, StatusCode: outcome.StatusCode, LatencyMs: outcome.LatencyMs, Error: outcome.Error}
		if err := announce(ctx, tx, a, monitor, notice, now); err != nil {
			return nil, err
		}
	}
	return func() {
		if transition.State != monitor.State {
			slog.Info("monitor state changed", "monitor", monitor.Name, "from", string(monitor.State), "to", string(transition.State))
		}
		if notice != nil {
			sendDue(ctx, a, now)
		}
	}, nil
}

func openAutoIncident(ctx context.Context, tx platform.Querier, monitorID platform.ID, newestFirst bool) (*platform.ID, error) {
	query := "SELECT id FROM incidents WHERE monitor_id = $1 AND auto = 1 AND status != 'resolved' LIMIT 1"
	if newestFirst {
		query = "SELECT id FROM incidents WHERE monitor_id = $1 AND auto = 1 AND status != 'resolved' " +
			"ORDER BY started_at DESC LIMIT 1"
	}
	var id platform.ID
	err := tx.QueryRowContext(ctx, query, monitorID.String()).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &id, nil
}

// openIncident opens the automatic incident of a monitor. It returns nil when one is already open.
func openIncident(ctx context.Context, tx platform.Querier, monitor *Monitor, title, message string, now platform.TimestampMillis) (*platform.ID, error) {
	open, err := openAutoIncident(ctx, tx, monitor.ID, false)
	if err != nil || open != nil {
		return nil, err
	}
	incidentID := platform.NewID()
	incident := Incident{
		ID:        incidentID,
		ProjectID: monitor.ProjectID,
		MonitorID: &monitor.ID,
		Title:     title,
		Status:    IncidentInvestigating,
		Impact:    ImpactMajor,
		Auto:      true,
		StartedAt: now,
		CreatedAt: now,
		UpdatedAt: now,
	}
	update := IncidentUpdate{ID: platform.NewID(), IncidentID: incidentID, Status: IncidentInvestigating, Message: message, CreatedAt: now}
	if err := insertIncident(ctx, tx, &incident, &update); err != nil {
		return nil, err
	}
	return &incidentID, nil
}

// resolveIncident resolves the open automatic incident of a monitor. It returns nil when none is open.
func resolveIncident(ctx context.Context, tx platform.Querier, monitorID platform.ID, message string, now platform.TimestampMillis) (*platform.ID, error) {
	incidentID, err := openAutoIncident(ctx, tx, monitorID, true)
	if err != nil || incidentID == nil {
		return nil, err
	}
	resolvedAt := now.Millis()
	if err := applyIncidentStatus(ctx, tx, *incidentID, IncidentResolved, &resolvedAt, now.Millis()); err != nil {
		return nil, err
	}
	update := IncidentUpdate{ID: platform.NewID(), IncidentID: *incidentID, Status: IncidentResolved, Message: message, CreatedAt: now}
	if err := insertUpdate(ctx, tx, &update); err != nil {
		return nil, err
	}
	return incidentID, nil
}

// announcement is what the notification channels hear about an automatic incident.
type announcement struct {
	event      string
	incidentID platform.ID
	title      string
	message    string
	// The monitor state after the change.
	state MonitorState
	// nil when no check caused the change.
	check *PayloadCheck
}

// announce queues a delivery to every channel in the transaction that opens or
// resolves the incident, so no alert is lost when the process stops before it
// sends. sendDue sends them after the commit, apart from the caller.
func announce(ctx context.Context, tx platform.Querier, a *app.App, monitor *Monitor, notice *announcement, now platform.TimestampMillis) error {
	status := IncidentInvestigating
	if notice.event == EventMonitorRecovered {
		status = IncidentResolved
	}
	payload := NotificationPayload{
		Event:    notice.event,
		SentAt:   now.String(),
		Monitor:  payloadMonitor(monitor, notice.state),
		Check:    notice.check,
		Incident: &PayloadIncident{ID: notice.incidentID.String(), Title: notice.title, Status: status, Impact: ImpactMajor},
		Message:  &notice.message,
	}
	body, err := app.MarshalJSON(&payload)
	if err != nil {
		return err
	}
	channels, err := channelsForMonitor(ctx, tx, a.Config.AppKey, monitor.ProjectID, &monitor.ID)
	if err != nil {
		return err
	}
	for index := range channels {
		if err := insertPendingDelivery(ctx, tx, platform.NewID(), channels[index].ID, &monitor.ID, &notice.incidentID,
			payload.Event, string(body), platform.Now(), 0, now); err != nil {
			return err
		}
	}
	return nil
}

// How long an agent may be silent before its monitors stop counting as
// checked. An agent sends a heartbeat every 15 s, so this is eight missed
// heartbeats in a row. A restart of the agent or of its host, or a short
// network fault, ends well inside this time.
const agentGraceMs = 120_000

const (
	agentLostPrefix = "Owlee has not heard from agent "
	agentBackPrefix = "Owlee hears from agent "
)

func agentLostTitle(monitor, agent string) string {
	return monitor + " is not checked: agent " + agent + " is offline"
}

// reconcileAgents makes the monitors of every agent match whether the agent still reports.
//
// A monitor of an agent that is silent for longer than agentGraceMs goes down
// with an incident that names the agent. It comes back when the agent is heard
// again. Every step is a conditional update, so more ticks or more processes
// change nothing.
//
// watchingSince is when this process started. Agents cannot report while no
// server runs, so that time does not count as silence.
func reconcileAgents(ctx context.Context, a *app.App, now, watchingSince platform.TimestampMillis) error {
	cutoff := now.Millis() - agentGraceMs
	returned, err := monitorsOfReturnedAgents(ctx, a.DB, cutoff)
	if err != nil {
		return err
	}
	for index := range returned {
		if err := agentReturned(ctx, a, &returned[index].Monitor, returned[index].AgentName, now); err != nil {
			return err
		}
	}
	if watchingSince.Millis() > cutoff {
		return nil
	}
	silent, err := monitorsOfSilentAgents(ctx, a.DB, cutoff, now.Millis())
	if err != nil {
		return err
	}
	for index := range silent {
		if err := agentLost(ctx, a, &silent[index].Monitor, silent[index].AgentName, cutoff, now); err != nil {
			return err
		}
	}
	return nil
}

func agentLost(ctx context.Context, a *app.App, monitor *Monitor, agent string, cutoff int64, now platform.TimestampMillis) error {
	tx, err := a.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	marked, err := markAgentLost(ctx, tx, monitor.ID, cutoff, now.Millis())
	if err != nil || !marked {
		return err
	}
	title := agentLostTitle(monitor.Name, agent)
	message := fmt.Sprintf("%s%s for %d minutes. Nothing checks %s until the agent "+
		"reports again, so its real state is unknown.", agentLostPrefix, agent, agentGraceMs/60_000, monitor.Name)
	incidentID, err := openIncident(ctx, tx, monitor, title, message, now)
	if err != nil {
		return err
	}
	if incidentID != nil {
		if err := announce(ctx, tx, a, monitor, &announcement{
			event: EventMonitorDown, incidentID: *incidentID, title: title, message: message, state: StateDown,
		}, now); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	slog.Warn("agent is silent, monitor marked down", "monitor", monitor.Name, "agent", agent)
	if incidentID != nil {
		sendDue(ctx, a, now)
	}
	return nil
}

func agentReturned(ctx context.Context, a *app.App, monitor *Monitor, agent string, now platform.TimestampMillis) error {
	tx, err := a.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	cleared, err := clearAgentLost(ctx, tx, monitor.ID, now.Millis())
	if err != nil || !cleared {
		return err
	}
	message := fmt.Sprintf("%s%s again. Checks for %s continue. "+
		"This incident was resolved automatically.", agentBackPrefix, agent, monitor.Name)
	incidentID, err := resolveIncident(ctx, tx, monitor.ID, message, now)
	if err != nil {
		return err
	}
	if incidentID != nil {
		if err := announce(ctx, tx, a, monitor, &announcement{
			event: EventMonitorRecovered, incidentID: *incidentID, title: agentLostTitle(monitor.Name, agent),
			message: message, state: StatePending,
		}, now); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	slog.Info("agent is back", "monitor", monitor.Name, "agent", agent)
	if incidentID != nil {
		sendDue(ctx, a, now)
	}
	return nil
}
