package platform

import (
	"log/slog"
	"testing"
)

// Each case was checked against the Rust server's EnvFilter with `owlee migrate`.
func TestRustLogFilter(t *testing.T) {
	const config, db = "owlee_platform::config", "owlee_platform::db"
	cases := []struct {
		rustLog string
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
		{"owlee", true, db, slog.LevelDebug, true},
		{"owlee=error", true, config, slog.LevelWarn, false},
		{"owlee_server=debug", true, db, slog.LevelInfo, false},
		{"owlee_platform::config", true, config, slog.LevelWarn, true},
		{"owlee_platform::config", true, db, slog.LevelInfo, false},
		{"owlee_platform=warn,owlee_platform::db=info", true, db, slog.LevelInfo, true},
		{"owlee_platform=info,owlee_platform=error", true, db, slog.LevelInfo, false},
		{"owlee_platform::db=trace,error", true, config, slog.LevelWarn, false},
		{"bogus=", true, db, slog.LevelInfo, false},
		{"foo[bar]=info", true, db, slog.LevelInfo, false},
		{"=warn", false, "", 0, false},
		{"owlee=loud", false, "", 0, false},
	}
	for _, c := range cases {
		directives, ok := parseRustLog(c.rustLog)
		if ok != c.valid {
			t.Errorf("RUST_LOG=%q: valid %v, want %v", c.rustLog, ok, c.valid)
			continue
		}
		if ok && enabledFor(directives, c.target, c.level) != c.enabled {
			t.Errorf("RUST_LOG=%q: %s at %v enabled %v, want %v", c.rustLog, c.target, c.level, !c.enabled, c.enabled)
		}
	}
}
