package platform

import (
	"log/slog"
	"testing"
)

func TestLogFilter(t *testing.T) {
	const config, db = "platform/config", "platform/migrate"
	cases := []struct {
		filter  string
		valid   bool
		target  string
		level   slog.Level
		enabled bool
	}{
		{"info", true, db, slog.LevelInfo, true},
		{"warn", true, db, slog.LevelInfo, false},
		{"WARN", true, config, slog.LevelWarn, true},
		{"2", true, config, slog.LevelWarn, true},
		{"error", true, config, slog.LevelWarn, false},
		{"debug", true, db, slog.LevelDebug, true},
		{"off", true, config, slog.LevelError, false},
		{"", true, config, slog.LevelError, false},
		{"platform", true, db, slog.LevelDebug, true},
		{"platform=error", true, config, slog.LevelWarn, false},
		{"server=debug", true, db, slog.LevelInfo, false},
		{"platform/config", true, config, slog.LevelWarn, true},
		{"platform/config", true, db, slog.LevelInfo, false},
		{"platform=warn,platform/migrate=info", true, db, slog.LevelInfo, true},
		{"platform=info,platform=error", true, db, slog.LevelInfo, false},
		{"platform/migrate=trace,error", true, config, slog.LevelWarn, false},
		{"bogus=", true, db, slog.LevelInfo, false},
		{"foo[bar]=info", true, db, slog.LevelInfo, false},
		{"=warn", false, "", 0, false},
		{"platform=loud", false, "", 0, false},
	}
	for _, c := range cases {
		directives, ok := parseLogFilter(c.filter)
		if ok != c.valid {
			t.Errorf("OWLEE_LOG=%q: valid %v, want %v", c.filter, ok, c.valid)
			continue
		}
		if ok && enabledFor(directives, c.target, c.level) != c.enabled {
			t.Errorf("OWLEE_LOG=%q: %s at %v enabled %v, want %v", c.filter, c.target, c.level, !c.enabled, c.enabled)
		}
	}
}
