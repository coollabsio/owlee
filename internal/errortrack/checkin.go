package errortrack

import (
	"log/slog"
	"net/http"

	"github.com/coollabsio/owlee/internal/status"
)

// Sentry's limit for one check-in item.
const maxCheckInBytes = 100 * 1024

// acceptCheckIn skips an item that is not valid. An error means that a valid
// check-in was not saved.
func (h *handlers) acceptCheckIn(r *http.Request, target *errorApp, payload []byte) error {
	if len(payload) > maxCheckInBytes {
		slog.Warn("skipped check-in item that is too large")
		return nil
	}
	value, err := decodeValue(payload)
	if err != nil {
		slog.Warn("skipped malformed check-in item", "error", err)
		return nil
	}
	return status.AcceptSentryCheckIn(r.Context(), h.a, target.ProjectID, parseCheckIn(value))
}

// parseCheckIn reads a check_in item. AcceptSentryCheckIn judges the values.
func parseCheckIn(value any) status.SentryCheckIn {
	var checkIn status.SentryCheckIn
	checkIn.MonitorSlug, _ = getString(value, "monitor_slug")
	checkIn.Status, _ = getString(value, "status")
	checkIn.Environment, _ = getString(value, "environment")
	checkIn.DurationSecs, _ = asF64(get(value, "duration"))
	config := get(value, "monitor_config")
	if config == nil {
		return checkIn
	}
	parsed := &status.SentryMonitorConfig{}
	parsed.MarginMinutes, _ = asI64(get(config, "checkin_margin"))
	parsed.MaxRuntimeMinutes, _ = asI64(get(config, "max_runtime"))
	parsed.Timezone, _ = getString(config, "timezone")
	schedule := get(config, "schedule")
	switch kind, _ := getString(schedule, "type"); kind {
	case "crontab":
		parsed.Crontab, _ = getString(schedule, "value")
	case "interval":
		parsed.IntervalValue, _ = asI64(get(schedule, "value"))
		parsed.IntervalUnit, _ = getString(schedule, "unit")
	}
	checkIn.Config = parsed
	return checkIn
}
