package errortrack

import (
	"log/slog"
	"net/http"

	"github.com/coollabsio/owlee/internal/status"
)

func (h *handlers) acceptCheckIn(r *http.Request, target *errorApp, payload []byte) {
	value, err := decodeValue(payload)
	if err != nil {
		slog.Warn("skipped malformed check-in item", "error", err)
		return
	}
	checkIn, ok := parseCheckIn(value)
	if !ok {
		slog.Warn("skipped check-in item with a missing field")
		return
	}
	if err := status.AcceptSentryCheckIn(r.Context(), h.a, target.ProjectID, checkIn); err != nil {
		slog.Error("failed to apply sentry check-in", "error", err)
	}
}

func parseCheckIn(value any) (status.SentryCheckIn, bool) {
	slug, slugOK := getString(value, "monitor_slug")
	state, stateOK := getString(value, "status")
	if !slugOK || !stateOK || slug == "" || state == "" {
		return status.SentryCheckIn{}, false
	}
	checkIn := status.SentryCheckIn{
		MonitorSlug: slug,
		Status:      state,
	}
	if id, ok := getString(value, "check_in_id"); ok {
		checkIn.CheckInID = id
	}
	if env, ok := getString(value, "environment"); ok {
		checkIn.Environment = env
	}
	if duration, ok := asF64(get(value, "duration")); ok {
		checkIn.Duration = &duration
	}
	config := get(value, "monitor_config")
	if config == nil {
		return checkIn, true
	}
	checkIn.HasConfig = true
	if margin, ok := asI64(get(config, "checkin_margin")); ok && margin > 0 {
		checkIn.GraceSeconds = margin * 60
	}
	if runtime, ok := asI64(get(config, "max_runtime")); ok && runtime > 0 {
		if runtime > 10_080 {
			runtime = 10_080
		}
		checkIn.MaxRuntimeSec = runtime * 60
	}
	if tz, ok := getString(config, "timezone"); ok {
		checkIn.Timezone = tz
	}
	schedule := get(config, "schedule")
	kind, _ := getString(schedule, "type")
	switch kind {
	case "crontab":
		if expr, ok := getString(schedule, "value"); ok {
			checkIn.Crontab = expr
		}
	case "interval":
		unit, _ := getString(schedule, "unit")
		if amount, ok := asI64(get(schedule, "value")); ok {
			if seconds, ok := intervalFromSentry(amount, unit); ok {
				checkIn.IntervalSecs = seconds
			}
		}
	}
	return checkIn, true
}

func intervalFromSentry(value int64, unit string) (int64, bool) {
	if value < 1 {
		return 0, false
	}
	var seconds int64
	switch unit {
	case "minute":
		seconds = value * 60
	case "hour":
		seconds = value * 3600
	case "day":
		seconds = value * 86_400
	case "week":
		seconds = value * 604_800
	case "month":
		seconds = value * 30 * 86_400
	case "year":
		seconds = value * 365 * 86_400
	default:
		return 0, false
	}
	if seconds < 15 {
		seconds = 15
	}
	if seconds > 604_800 {
		seconds = 604_800
	}
	return seconds, true
}
