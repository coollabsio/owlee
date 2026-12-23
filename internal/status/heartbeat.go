package status

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/platform/secretbox"
)

const (
	heartbeatRegion    = "heartbeat"
	missedPing         = "No ping arrived within the interval and grace period."
	failedPing         = "The ping reported a failure."
	failedCheckIn      = "The check-in reported an error."
	missedCheckIn      = "The check-in reported a missed run."
	timedOutCheckIn    = "The run stayed in progress past the maximum run time."
	heartbeatPaused    = "Resume the monitor before sending a ping."
	heartbeatNotProbed = "A heartbeat monitor waits for a ping."
	// Sentry check-ins create at most this many heartbeat monitors in a project.
	maxSentryHeartbeats = 100
)

// SentryCheckIn is one cron check-in from a Sentry SDK envelope.
type SentryCheckIn struct {
	CheckInID     string
	MonitorSlug   string
	Status        string
	Duration      *float64
	Environment   string
	HasConfig     bool
	IntervalSecs  int64
	Crontab       string
	Timezone      string
	GraceSeconds  int64
	MaxRuntimeSec int64
}

func heartbeatAAD(id platform.ID) []byte {
	return []byte("monitors.heartbeat_token:" + id.String())
}

func sealHeartbeatToken(key platform.AppKey, id platform.ID, token string) string {
	return secretbox.Seal(key, heartbeatAAD(id), token)
}

func openHeartbeatToken(key platform.AppKey, monitor *Monitor) (string, bool) {
	if monitor.HeartbeatToken == "" {
		return "", false
	}
	return secretbox.Open(key, heartbeatAAD(monitor.ID), monitor.HeartbeatToken)
}

func pingURL(origin, token string) string {
	return strings.TrimRight(origin, "/") + "/api/heartbeat/" + token
}

func slugFromName(name string) string {
	var b strings.Builder
	hyphen := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
			hyphen = false
		case b.Len() > 0 && !hyphen:
			b.WriteByte('-')
			hyphen = true
		}
		if b.Len() >= 64 {
			break
		}
	}
	slug := strings.Trim(b.String(), "-")
	if slug == "" {
		return "heartbeat"
	}
	if len(slug) > 64 {
		slug = strings.Trim(slug[:64], "-")
	}
	return slug
}

func heartbeatDeadline(monitor *Monitor, after platform.TimestampMillis) platform.TimestampMillis {
	grace := saturatingMul(monitor.GraceSeconds, 1000)
	if monitor.Crontab != "" {
		next, err := nextCron(monitor.Crontab, monitor.Timezone, after.Time())
		if err == nil {
			return platform.FromMillis(next.UnixMilli() + grace)
		}
	}
	return platform.FromMillis(after.Millis() + saturatingMul(monitor.IntervalSeconds, 1000) + grace)
}

func (h handlers) heartbeatPing(w http.ResponseWriter, r *http.Request) error {
	token := r.PathValue("token")
	if token == "" {
		return app.NotFound()
	}
	if err := limit(h.a.Limits.Heartbeat, "heartbeat:"+app.ClientOf(h.a.Config, r).LimitKey); err != nil {
		return err
	}
	monitor, err := monitorByHeartbeatToken(r.Context(), h.a.DB, platform.HashToken(token))
	if err != nil {
		return err
	}
	if monitor == nil {
		return app.NotFound()
	}
	status := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status")))
	// Jobs often POST their log output. Only a JSON body can carry a status.
	if r.Method == http.MethodPost && status == "" && r.ContentLength != 0 &&
		strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var body struct {
			Status *string `json:"status"`
		}
		if err := app.DecodeJSON(r, &body); err != nil {
			return err
		}
		if body.Status != nil {
			status = strings.ToLower(strings.TrimSpace(*body.Status))
		}
	}
	ok := status == "" || status == "ok" || status == "success" || status == "up"
	fail := status == "fail" || status == "error" || status == "down"
	if !ok && !fail {
		return app.BadQuery("status must be ok or fail.")
	}
	if err := h.recordHeartbeat(r.Context(), monitor, ok, 0, failReason(ok, failedPing), heartbeatRegion); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func failReason(ok bool, reason string) string {
	if ok {
		return ""
	}
	return reason
}

func (h handlers) recordHeartbeat(ctx context.Context, monitor *Monitor, ok bool, latencyMs int64, reason, region string) error {
	if !monitor.Active {
		return app.Conflict(heartbeatPaused)
	}
	release, held := h.a.Inflight.TryAcquire(monitor.ID.String())
	if !held {
		return app.Busy()
	}
	defer release()
	now := platform.Now()
	paused, err := inMaintenance(ctx, h.a.DB, monitor.ID, now.Millis())
	if err != nil {
		return err
	}
	outcome := Outcome{Status: CheckSuccess, LatencyMs: latencyMs}
	if !ok {
		outcome.Status = CheckFailure
		outcome.Error = &reason
	}
	if paused {
		outcome = maintenanceOutcome()
	}
	if err := clearHeartbeatStart(ctx, h.a.DB, monitor.ID); err != nil {
		return err
	}
	return record(ctx, h.a, monitor, outcome, region, now)
}

func missHeartbeat(ctx context.Context, a *app.App, id platform.ID, at platform.TimestampMillis) error {
	monitor, err := getMonitor(ctx, a.DB, id)
	if err != nil {
		return err
	}
	if monitor == nil || !monitor.Active || monitor.JobType != JobHeartbeat {
		return app.NotFound()
	}
	release, held := a.Inflight.TryAcquire(id.String())
	if !held {
		return app.Busy()
	}
	defer release()
	paused, err := inMaintenance(ctx, a.DB, id, at.Millis())
	if err != nil {
		return err
	}
	reason := missedPing
	if monitor.LastStartedAt != nil && monitor.MaxRuntimeSeconds > 0 &&
		at.Millis() >= monitor.LastStartedAt.Millis()+saturatingMul(monitor.MaxRuntimeSeconds, 1000) {
		reason = timedOutCheckIn
	}
	outcome := Outcome{Status: CheckFailure, Error: &reason}
	if paused {
		outcome = maintenanceOutcome()
	}
	if err := clearHeartbeatStart(ctx, a.DB, id); err != nil {
		return err
	}
	return record(ctx, a, monitor, outcome, heartbeatRegion, at)
}

func startHeartbeat(ctx context.Context, a *app.App, monitor *Monitor, at platform.TimestampMillis) error {
	next := monitor.NextCheckAt
	if monitor.MaxRuntimeSeconds > 0 {
		timeout := platform.FromMillis(at.Millis() + saturatingMul(monitor.MaxRuntimeSeconds, 1000))
		if timeout.Millis() < next.Millis() {
			next = timeout
		}
	}
	return markHeartbeatStart(ctx, a.DB, monitor.ID, at.Millis(), next.Millis())
}

// AcceptSentryCheckIn applies one Sentry cron check-in to the heartbeat
// monitor of `projectID` named by monitor_slug. An unknown slug with
// monitor_config creates the monitor. A check-in that matches nothing is
// ignored.
func AcceptSentryCheckIn(ctx context.Context, a *app.App, projectID platform.ID, checkIn SentryCheckIn) error {
	// Sentry slugs may hold capitals and underscores; heartbeat slugs do not.
	raw := strings.TrimSpace(checkIn.MonitorSlug)
	if raw == "" || utf8.RuneCountInString(raw) > 64 {
		return nil
	}
	slug := slugFromName(raw)
	monitor, err := monitorByHeartbeatSlug(ctx, a.DB, projectID, slug)
	if err != nil {
		return err
	}
	if monitor == nil {
		if !checkIn.HasConfig {
			return nil
		}
		monitor, err = upsertHeartbeatFromSentry(ctx, a, projectID, slug, checkIn)
		if err != nil {
			return err
		}
		if monitor == nil {
			return nil
		}
	} else if checkIn.HasConfig {
		if err := applySentryConfig(ctx, a, monitor, checkIn); err != nil {
			return err
		}
		if monitor, err = getMonitor(ctx, a.DB, monitor.ID); err != nil || monitor == nil {
			return err
		}
	}
	if !monitor.Active {
		return nil
	}
	now := platform.Now()
	latency := int64(0)
	if checkIn.Duration != nil && *checkIn.Duration > 0 {
		latency = int64(*checkIn.Duration * 1000)
	}
	h := handlers{a}
	switch checkIn.Status {
	case "in_progress":
		return startHeartbeat(ctx, a, monitor, now)
	case "ok":
		return h.recordHeartbeat(ctx, monitor, true, latency, "", "sentry")
	case "error":
		return h.recordHeartbeat(ctx, monitor, false, latency, failedCheckIn, "sentry")
	case "missed":
		return h.recordHeartbeat(ctx, monitor, false, latency, missedCheckIn, "sentry")
	default:
		return nil
	}
}

func upsertHeartbeatFromSentry(ctx context.Context, a *app.App, projectID platform.ID, slug string, checkIn SentryCheckIn) (*Monitor, error) {
	// The DSN key is public in browser apps. Bound what it can create.
	count, err := countHeartbeats(ctx, a.DB, projectID)
	if err != nil {
		return nil, err
	}
	if count >= maxSentryHeartbeats {
		slog.Warn("ignored sentry monitor_config: project has too many heartbeat monitors", "slug", slug)
		return nil, nil
	}
	input := MonitorInput{
		Name:              slug,
		JobType:           JobHeartbeat,
		Slug:              slug,
		IntervalSeconds:   3600,
		GraceSeconds:      60,
		TimeoutMs:         30_000,
		FailureThreshold:  1,
		FollowRedirects:   true,
		Active:            true,
		MaxRuntimeSeconds: checkIn.MaxRuntimeSec,
		Crontab:           checkIn.Crontab,
		Timezone:          checkIn.Timezone,
	}
	if checkIn.IntervalSecs >= 15 {
		input.IntervalSeconds = checkIn.IntervalSecs
	}
	if checkIn.GraceSeconds > 0 {
		input.GraceSeconds = checkIn.GraceSeconds
	}
	if input.Timezone == "" {
		input.Timezone = "UTC"
	}
	if fields := ValidateMonitor(&input); fields != nil {
		slog.Warn("ignored sentry monitor_config", "slug", slug, "fields", fmt.Sprint(fields))
		return nil, nil
	}
	now := platform.Now()
	h := handlers{a}
	monitor := h.materialize(platform.NewID(), projectID, &input, now, nil)
	token := platform.GenerateToken()
	monitor.HeartbeatSlug = input.Slug
	monitor.HeartbeatTokenHash = platform.HashToken(token)
	monitor.HeartbeatToken = sealHeartbeatToken(a.Config.AppKey, monitor.ID, token)
	monitor.GraceSeconds = input.GraceSeconds
	monitor.MaxRuntimeSeconds = input.MaxRuntimeSeconds
	monitor.Crontab = strings.TrimSpace(input.Crontab)
	monitor.Timezone = input.Timezone
	checkType := CheckHeartbeat
	monitor.CheckType = &checkType
	monitor.URL = input.Slug
	monitor.NextCheckAt = heartbeatDeadline(monitor, now)
	if err := insertMonitor(ctx, a.DB, monitor); err != nil {
		return nil, err
	}
	return monitor, nil
}

func applySentryConfig(ctx context.Context, a *app.App, monitor *Monitor, checkIn SentryCheckIn) error {
	if checkIn.IntervalSecs >= 15 {
		monitor.IntervalSeconds = checkIn.IntervalSecs
	}
	if checkIn.GraceSeconds > 0 {
		monitor.GraceSeconds = checkIn.GraceSeconds
	}
	if checkIn.MaxRuntimeSec > 0 {
		monitor.MaxRuntimeSeconds = checkIn.MaxRuntimeSec
	}
	if checkIn.Crontab != "" && validCrontab(checkIn.Crontab) == nil {
		monitor.Crontab = checkIn.Crontab
	}
	if checkIn.Timezone != "" {
		if _, err := loadTimezone(checkIn.Timezone); err == nil {
			monitor.Timezone = checkIn.Timezone
		}
	}
	monitor.UpdatedAt = platform.Now()
	return updateMonitor(ctx, a.DB, monitor)
}
