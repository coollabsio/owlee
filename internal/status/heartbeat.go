package status

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/platform/secretbox"
)

const (
	pingRegion         = "heartbeat"
	sentryRegion       = "sentry"
	heartbeatNotProbed = "A heartbeat monitor waits for a ping."
	defaultEnvironment = "production"
	// A clock that is a little early pings before the scheduled minute.
	earlyPingMs = 30_000
	// The least time for a ping that is retried while Owlee restarts.
	restartGraceMs = 60_000
	// The DSN key is public in browser apps. Bound what check-ins can create.
	maxSentryHeartbeats = 100
)

func heartbeatAAD(id platform.ID) []byte {
	return []byte("monitors.heartbeat_token:" + id.String())
}

// newHeartbeatToken gives the monitor a new ping token. It does not save it.
func newHeartbeatToken(key platform.AppKey, monitor *Monitor) {
	token := platform.GenerateToken()
	monitor.HeartbeatTokenHash = platform.HashToken(token)
	monitor.HeartbeatToken = secretbox.Seal(key, heartbeatAAD(monitor.ID), token)
}

// pingURL is empty when the token does not open with OWLEE_APP_KEY.
func (h handlers) pingURL(monitor *Monitor) string {
	if monitor.HeartbeatToken == "" {
		return ""
	}
	token, ok := secretbox.Open(h.a.Config.AppKey, heartbeatAAD(monitor.ID), monitor.HeartbeatToken)
	if !ok {
		return ""
	}
	return strings.TrimRight(h.a.Config.PublicOrigin, "/") + "/api/heartbeat/" + token
}

func slugFromName(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else if b.Len() > 0 && !strings.HasSuffix(b.String(), "-") {
			b.WriteByte('-')
		}
		if b.Len() == 64 {
			break
		}
	}
	if slug := strings.Trim(b.String(), "-"); slug != "" {
		return slug
	}
	return "heartbeat"
}

// deadlineAfterPing is when the ping after one at `at` is late.
func deadlineAfterPing(monitor *Monitor, at int64) int64 {
	if next, ok := nextRun(monitor, at+earlyPingMs); ok {
		return next + monitor.GraceSeconds*1000
	}
	return at + (monitor.IntervalSeconds+monitor.GraceSeconds)*1000
}

// deadlineAfterMiss is the deadline of the next expected run. Runs whose
// deadline is over too are skipped, so one tick records one failure.
func deadlineAfterMiss(monitor *Monitor, at int64) int64 {
	grace := monitor.GraceSeconds * 1000
	if next, ok := nextRun(monitor, at-grace); ok {
		return next + grace
	}
	interval := monitor.IntervalSeconds * 1000
	late := max(at-monitor.NextCheckAt.Millis(), 0)
	return monitor.NextCheckAt.Millis() + (late/interval+1)*interval
}

// nextRun is the next time of the crontab. ok is false for an interval.
func nextRun(monitor *Monitor, after int64) (int64, bool) {
	if monitor.Crontab == "" {
		return 0, false
	}
	next, err := nextCron(monitor.Crontab, monitor.Timezone, time.UnixMilli(after))
	if err != nil {
		slog.Error("a saved crontab does not work, using the interval", "monitor", monitor.ID.String(), "error", err)
		return 0, false
	}
	return next.UnixMilli(), true
}

// changeHeartbeat runs one change of a heartbeat monitor. Pings, check-ins and
// misses can come at the same time, also in two processes, so `change` gets the
// monitor as it is under the lock. A monitor that is gone or paused is skipped.
// `change` returns what to do after the commit, or nil.
func changeHeartbeat(ctx context.Context, a *app.App, id platform.ID,
	change func(tx platform.Querier, monitor *Monitor) (func(), error)) error {
	tx, err := a.DB.BeginImmediate(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	monitor, err := lockHeartbeat(ctx, tx, id)
	if err != nil || monitor == nil || !monitor.Active {
		return err
	}
	done, err := change(tx, monitor)
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if done != nil {
		done()
	}
	return nil
}

// endRun records the result of a run. A failure in a maintenance window does
// not count. A success does, so a monitor that was down recovers at once.
func endRun(ctx context.Context, tx platform.Querier, a *app.App, monitor *Monitor, outcome Outcome, region string,
	pingedAt *platform.TimestampMillis, now platform.TimestampMillis, deadline int64) (func(), error) {
	if outcome.Status == CheckFailure {
		paused, err := inMaintenance(ctx, tx, monitor.ID, now.Millis())
		if err != nil {
			return nil, err
		}
		if paused {
			outcome = maintenanceOutcome()
		}
	}
	if err := setHeartbeatEnded(ctx, tx, monitor.ID, pingedAt); err != nil {
		return nil, err
	}
	return recordIn(ctx, tx, a, monitor, outcome, region, now, deadline)
}

func recordPing(ctx context.Context, a *app.App, id platform.ID, outcome Outcome, region string) error {
	return changeHeartbeat(ctx, a, id, func(tx platform.Querier, monitor *Monitor) (func(), error) {
		now := platform.Now()
		return endRun(ctx, tx, a, monitor, outcome, region, &now, now, deadlineAfterPing(monitor, now.Millis()))
	})
}

// missHeartbeat records that no ping came before the deadline. No ping can
// arrive while Owlee is down, so a deadline from before `started` gets a grace
// period from there.
func missHeartbeat(ctx context.Context, a *app.App, id platform.ID, at, started platform.TimestampMillis) error {
	return changeHeartbeat(ctx, a, id, func(tx platform.Querier, monitor *Monitor) (func(), error) {
		deadline := monitor.NextCheckAt
		if deadline.Millis() > at.Millis() {
			return nil, nil
		}
		if deadline.Millis() < started.Millis() {
			return nil, setNextCheck(ctx, tx, id, started.Millis()+max(monitor.GraceSeconds*1000, restartGraceMs))
		}
		reason := "No ping arrived by " + inZone(deadline, monitor.Timezone) + "."
		if monitor.LastStartedAt != nil {
			reason = "The run did not finish within " + shortDuration(monitor.MaxRuntimeSeconds) + "."
		}
		outcome := Outcome{Status: CheckFailure, Error: &reason}
		return endRun(ctx, tx, a, monitor, outcome, pingRegion, nil, at, deadlineAfterMiss(monitor, at.Millis()))
	})
}

// shortDuration writes `30m` where time.Duration writes `30m0s`.
func shortDuration(seconds int64) string {
	text := (time.Duration(seconds) * time.Second).String()
	if strings.HasSuffix(text, "m0s") {
		text = strings.TrimSuffix(text, "0s")
	}
	if strings.HasSuffix(text, "h0m") {
		text = strings.TrimSuffix(text, "0m")
	}
	return text
}

func inZone(at platform.TimestampMillis, timezone string) string {
	loc, err := loadTimezone(timezone)
	if err != nil {
		loc = time.UTC
	}
	return at.Time().In(loc).Format("2006-01-02 15:04 MST")
}

// pingOutcome reads the `status` of a ping: a word, or the exit code of the job.
func pingOutcome(status string) (Outcome, bool) {
	reason := "The job reported a failure."
	switch status = strings.ToLower(strings.TrimSpace(status)); status {
	case "", "ok", "success", "up":
		return Outcome{Status: CheckSuccess}, true
	case "fail", "error", "down":
		return Outcome{Status: CheckFailure, Error: &reason}, true
	}
	code, err := strconv.ParseUint(status, 10, 8)
	if err != nil {
		return Outcome{}, false
	}
	if code == 0 {
		return Outcome{Status: CheckSuccess}, true
	}
	reason = fmt.Sprintf("The job failed with exit code %d.", code)
	return Outcome{Status: CheckFailure, Error: &reason}, true
}

func (h handlers) heartbeatPing(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	if err := limit(h.a.Limits.Heartbeat, app.ClientOf(h.a.Config, r).LimitKey); err != nil {
		return err
	}
	monitor, err := heartbeatByToken(ctx, h.a.DB, platform.HashToken(r.PathValue("token")))
	if err != nil {
		return err
	}
	if monitor == nil {
		return app.NotFound()
	}
	if err := limit(h.a.Limits.HeartbeatMonitor, monitor.ID.String()); err != nil {
		return err
	}
	status := r.URL.Query().Get("status")
	// Jobs often POST their log output. Only a JSON body can carry a status.
	if r.Method == http.MethodPost && status == "" && r.ContentLength != 0 &&
		strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var body struct {
			_      struct{} `body:"HeartbeatPingBody"`
			Status *string  `json:"status"`
		}
		if err := app.DecodeJSON(r, &body); err != nil {
			return err
		}
		if body.Status != nil {
			status = *body.Status
		}
	}
	outcome, ok := pingOutcome(status)
	if !ok {
		return app.BadQuery("status must be ok, fail, or an exit code from 0 to 255.")
	}
	if err := recordPing(ctx, h.a, monitor.ID, outcome, pingRegion); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// rotateHeartbeatToken replaces the ping URL. The old URL stops working at once.
func (h handlers) rotateHeartbeatToken(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	id, err := app.PathID(r, "id")
	if err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	monitor, err := h.workspaceMonitor(ctx, member, id)
	if err != nil {
		return err
	}
	if monitor.JobType != JobHeartbeat {
		return app.Conflict("Only a heartbeat monitor has a ping URL.")
	}
	now := platform.Now()
	newHeartbeatToken(h.a.Config.AppKey, monitor)
	if err := setHeartbeatToken(ctx, h.a.DB, monitor, now.Millis()); err != nil {
		return err
	}
	app.Audit(ctx, h.a.DB, member, "monitor.ping_url_rotated", "monitor", &id, now)
	return h.writeWithPingURL(w, r, http.StatusOK, member, monitor)
}

// writeWithPingURL writes the detail with the ping URL also for an API token,
// which gets it only in the answer that makes a new one.
func (h handlers) writeWithPingURL(w http.ResponseWriter, r *http.Request, status int, member *app.Member, monitor *Monitor) error {
	detail, err := h.detail(r.Context(), member, monitor.ID)
	if err != nil {
		return err
	}
	detail.PingURL = h.pingURL(monitor)
	app.WriteJSON(w, status, detail)
	return nil
}

// heartbeatInput reads the body of a heartbeat monitor. What it leaves out
// keeps the value of `existing`, or the default for a new monitor.
func heartbeatInput(body *monitorBody, existing *Monitor) *MonitorInput {
	input := heartbeatDefaults()
	input.Name = body.Name
	if existing != nil {
		input.Slug, input.Environment = existing.HeartbeatSlug, existing.HeartbeatEnvironment
		input.IntervalSeconds, input.GraceSeconds = existing.IntervalSeconds, existing.GraceSeconds
		input.MaxRuntimeSeconds, input.FailureThreshold = existing.MaxRuntimeSeconds, existing.FailureThreshold
		input.Crontab, input.Timezone = existing.Crontab, existing.Timezone
	}
	setText := func(target *string, value *string) {
		if value != nil {
			*target = strings.TrimSpace(*value)
		}
	}
	setText(&input.Description, body.Description)
	setText(&input.Slug, body.Slug)
	setText(&input.Environment, body.Environment)
	setText(&input.Crontab, body.Crontab)
	setText(&input.Timezone, body.Timezone)
	if input.Slug == "" {
		input.Slug = slugFromName(input.Name)
	}
	if input.Environment == "" {
		input.Environment = defaultEnvironment
	}
	if input.Timezone == "" {
		input.Timezone = "UTC"
	}
	setNumber := func(target *int64, value *int64) {
		if value != nil {
			*target = *value
		}
	}
	setNumber(&input.IntervalSeconds, body.IntervalSeconds)
	setNumber(&input.GraceSeconds, body.GraceSeconds)
	setNumber(&input.MaxRuntimeSeconds, body.MaxRuntimeSeconds)
	if body.FailureThreshold != nil {
		input.FailureThreshold = *body.FailureThreshold
	}
	if body.Active != nil {
		input.Active = *body.Active
	}
	return &input
}

// uniqueHeartbeat refuses a slug and environment that another monitor of the project has.
func (h handlers) uniqueHeartbeat(ctx context.Context, projectID platform.ID, input *MonitorInput, except *platform.ID) error {
	if input.JobType != JobHeartbeat {
		return nil
	}
	taken, err := heartbeatBySlug(ctx, h.a.DB, projectID, input.Slug, input.Environment)
	if err != nil {
		return err
	}
	if taken != nil && (except == nil || taken.ID != *except) {
		return app.Field("slug", "A heartbeat monitor with this slug and environment already exists in this project.")
	}
	return nil
}

// rescheduleHeartbeat moves the deadline of an edited monitor when it resumes or
// its schedule changes. The lock keeps a ping that comes during the edit from
// being undone by it.
func rescheduleHeartbeat(ctx context.Context, tx platform.Querier, monitor *Monitor, now platform.TimestampMillis) error {
	saved, err := lockHeartbeat(ctx, tx, monitor.ID)
	if err != nil {
		return err
	}
	if saved == nil {
		return app.NotFound()
	}
	if monitor.Active && !saved.Active {
		// The end of a run that was in progress may have been ignored.
		if err := setHeartbeatEnded(ctx, tx, monitor.ID, nil); err != nil {
			return err
		}
		return setNextCheck(ctx, tx, monitor.ID, deadlineAfterPing(monitor, now.Millis()))
	}
	changed := monitor.IntervalSeconds != saved.IntervalSeconds || monitor.GraceSeconds != saved.GraceSeconds ||
		monitor.Crontab != saved.Crontab || monitor.Timezone != saved.Timezone
	if changed && saved.LastStartedAt == nil {
		return setNextCheck(ctx, tx, monitor.ID, deadlineAfterPing(monitor, now.Millis()))
	}
	return nil
}

// SentryCheckIn is one cron check-in from a Sentry SDK envelope. Its values are not checked yet.
type SentryCheckIn struct {
	MonitorSlug  string
	Environment  string
	Status       string
	DurationSecs float64
	// nil when the check-in has no monitor_config.
	Config *SentryMonitorConfig
}

// SentryMonitorConfig has zero values for what the SDK left out.
type SentryMonitorConfig struct {
	Crontab           string
	IntervalValue     int64
	IntervalUnit      string
	Timezone          string
	MarginMinutes     int64
	MaxRuntimeMinutes int64
}

var sentryUnitSecs = map[string]int64{"minute": 60, "hour": 3_600, "day": 86_400, "week": 604_800, "month": 31 * 86_400}

// schedule puts the config over `input`. ok is false when the result is not a
// schedule that Owlee can watch, and the config is then ignored as a whole.
func (c *SentryMonitorConfig) schedule(input MonitorInput) (MonitorInput, bool) {
	switch unit := sentryUnitSecs[c.IntervalUnit]; {
	case c.Crontab != "":
		input.Crontab = strings.TrimSpace(c.Crontab)
	case unit > 0 && c.IntervalValue > 0 && c.IntervalValue <= 31*86_400/unit:
		input.Crontab, input.IntervalSeconds = "", c.IntervalValue*unit
	default:
		return input, false
	}
	if c.Timezone != "" {
		input.Timezone = c.Timezone
	}
	if c.MarginMinutes > 0 {
		input.GraceSeconds = min(c.MarginMinutes, 24*60) * 60
	}
	if c.MaxRuntimeMinutes > 0 {
		input.MaxRuntimeSeconds = min(c.MaxRuntimeMinutes, 7*24*60) * 60
	}
	fields := map[string]string{}
	validateSchedule(&input, fields)
	return input, len(fields) == 0
}

// AcceptSentryCheckIn applies one Sentry cron check-in to the heartbeat monitor
// of the project with its slug and environment. A monitor_config creates the
// monitor when it is unknown. A check-in that matches nothing is ignored.
func AcceptSentryCheckIn(ctx context.Context, a *app.App, projectID platform.ID, checkIn SentryCheckIn) error {
	raw := strings.TrimSpace(checkIn.MonitorSlug)
	environment := checkIn.Environment
	if environment == "" {
		environment = defaultEnvironment
	}
	if raw == "" || utf8.RuneCountInString(raw) > 64 || !validEnvironment(environment) {
		return nil
	}
	switch checkIn.Status {
	case "in_progress", "ok", "error":
	default:
		return nil
	}
	// Sentry slugs may hold capitals and underscores; heartbeat slugs do not.
	slug := slugFromName(raw)
	monitor, err := heartbeatBySlug(ctx, a.DB, projectID, slug, environment)
	if err == nil && monitor == nil && checkIn.Config != nil {
		monitor, err = createFromCheckIn(ctx, a, projectID, slug, environment, checkIn.Config)
	}
	if err != nil || monitor == nil {
		return err
	}
	if !a.Limits.HeartbeatMonitor.Check(monitor.ID.String()).Allowed {
		slog.Warn("check-in dropped: too many for one monitor", "monitor", monitor.ID.String())
		return nil
	}
	if checkIn.Config != nil {
		if err := applyConfig(ctx, a, monitor.ID, checkIn.Config); err != nil {
			return err
		}
	}
	if checkIn.Status == "in_progress" {
		// The end of the run is due next, not the next run.
		return changeHeartbeat(ctx, a, monitor.ID, func(tx platform.Querier, monitor *Monitor) (func(), error) {
			now := platform.Now().Millis()
			return nil, setHeartbeatStarted(ctx, tx, monitor.ID, now, now+monitor.MaxRuntimeSeconds*1000)
		})
	}
	outcome := Outcome{Status: CheckSuccess}
	if checkIn.DurationSecs > 0 {
		outcome.LatencyMs = int64(math.Min(checkIn.DurationSecs, 31*86_400) * 1000)
	}
	if checkIn.Status == "error" {
		reason := "The check-in reported an error."
		outcome.Status, outcome.Error = CheckFailure, &reason
	}
	return recordPing(ctx, a, monitor.ID, outcome, sentryRegion)
}

func createFromCheckIn(ctx context.Context, a *app.App, projectID platform.ID, slug, environment string, config *SentryMonitorConfig) (*Monitor, error) {
	input := heartbeatDefaults()
	input.Name, input.Slug, input.Environment = slug, slug, environment
	if environment != defaultEnvironment {
		input.Name += " (" + environment + ")"
	}
	input, ok := config.schedule(input)
	if !ok {
		slog.Warn("ignored the monitor_config of a check-in: its schedule is not valid", "slug", slug)
		return nil, nil
	}
	tx, err := a.DB.BeginImmediate(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := lockProject(ctx, tx, projectID); err != nil {
		return nil, err
	}
	if monitor, err := heartbeatBySlug(ctx, tx, projectID, slug, environment); err != nil || monitor != nil {
		return monitor, err
	}
	count, err := countHeartbeats(ctx, tx, projectID)
	if err != nil {
		return nil, err
	}
	if count >= maxSentryHeartbeats {
		slog.Warn("ignored the monitor_config of a check-in: the project has too many heartbeat monitors", "slug", slug)
		return nil, nil
	}
	monitor := handlers{a}.materialize(platform.NewID(), projectID, &input, platform.Now(), nil)
	if err := insertMonitor(ctx, tx, monitor); err != nil {
		return nil, err
	}
	return monitor, tx.Commit()
}

// applyConfig saves the schedule of a check-in. The ping that follows sets the deadline.
func applyConfig(ctx context.Context, a *app.App, id platform.ID, config *SentryMonitorConfig) error {
	return changeHeartbeat(ctx, a, id, func(tx platform.Querier, monitor *Monitor) (func(), error) {
		saved := MonitorInput{
			IntervalSeconds: monitor.IntervalSeconds, GraceSeconds: monitor.GraceSeconds,
			MaxRuntimeSeconds: monitor.MaxRuntimeSeconds, Crontab: monitor.Crontab, Timezone: monitor.Timezone,
		}
		input, ok := config.schedule(saved)
		if !ok {
			slog.Warn("ignored the monitor_config of a check-in: its schedule is not valid", "monitor", id.String())
			return nil, nil
		}
		return nil, setHeartbeatSchedule(ctx, tx, id, &input, platform.Now().Millis())
	})
}

// heartbeatDefaults are the settings that a new heartbeat monitor has when nobody sets them.
func heartbeatDefaults() MonitorInput {
	return MonitorInput{
		JobType:           JobHeartbeat,
		Method:            "GET",
		TimeoutMs:         30_000,
		IntervalSeconds:   86_400,
		FollowRedirects:   true,
		FailureThreshold:  1,
		Active:            true,
		Environment:       defaultEnvironment,
		GraceSeconds:      300,
		MaxRuntimeSeconds: 1_800,
		Timezone:          "UTC",
	}
}
