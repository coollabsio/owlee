package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"runtime"
	"strconv"
	"strings"
	"sync"
)

// InitLogging installs the process logger on stdout in the layout of the Rust
// server's tracing-subscriber: its compact text in development, JSON
// otherwise. RUST_LOG filters it; see parseRustLog.
func InitLogging(development bool) {
	value, set := os.LookupEnv("RUST_LOG")
	directives, ok := parseRustLog(value)
	if !set || !ok {
		directives = []logDirective{{level: slog.LevelInfo}}
	}
	slog.SetDefault(slog.New(&rustHandler{
		out:        os.Stdout,
		mu:         &sync.Mutex{},
		json:       !development,
		ansi:       os.Getenv("NO_COLOR") == "",
		directives: directives,
	}))
}

const (
	levelTrace = slog.LevelDebug - 4
	levelOff   = slog.LevelError + 100
)

// logDirective enables records at level and above for targets that start
// with target. An empty target matches every record.
type logDirective struct {
	target string
	level  slog.Level
}

// parseRustLog reads the subset of tracing's EnvFilter syntax that applies to
// Owlee's own records: comma-separated `level` and `target=level` directives,
// with levels trace, debug, info, warn, error, off (any case) or 0-5. A bare
// word that is no level is a target at trace, and the most specific matching
// target wins, the later one on a tie. Span and field directives (`[...]`,
// `{...}`) never match, as no record is inside a span. ok is false when a
// directive is invalid, and the caller then uses the default `info`.
func parseRustLog(value string) (directives []logDirective, ok bool) {
	for _, part := range strings.Split(value, ",") {
		if part == "" {
			continue
		}
		if level, isLevel := parseLogLevel(part); isLevel {
			directives = append(directives, logDirective{level: level})
			continue
		}
		target, levelText, hasLevel := strings.Cut(part, "=")
		level := levelTrace
		if hasLevel && levelText != "" {
			parsed, isLevel := parseLogLevel(levelText)
			if !isLevel {
				return nil, false
			}
			level = parsed
		}
		if target == "" {
			return nil, false
		}
		if strings.ContainsAny(target, "[{") {
			continue
		}
		directives = append(directives, logDirective{target: target, level: level})
	}
	return directives, true
}

func parseLogLevel(text string) (slog.Level, bool) {
	switch strings.ToLower(text) {
	case "trace", "5":
		return levelTrace, true
	case "debug", "4":
		return slog.LevelDebug, true
	case "info", "3":
		return slog.LevelInfo, true
	case "warn", "2":
		return slog.LevelWarn, true
	case "error", "1":
		return slog.LevelError, true
	case "off", "0":
		return levelOff, true
	}
	return 0, false
}

// enabledFor is the level the most specific directive for target allows.
func enabledFor(directives []logDirective, target string, level slog.Level) bool {
	best := -1
	for i, directive := range directives {
		if !strings.HasPrefix(target, directive.target) {
			continue
		}
		if best < 0 || len(directive.target) >= len(directives[best].target) {
			best = i
		}
	}
	return best >= 0 && level >= directives[best].level
}

type rustHandler struct {
	out        io.Writer
	mu         *sync.Mutex
	json, ansi bool
	directives []logDirective
	attrs      []slog.Attr
	group      string
}

func (h *rustHandler) Enabled(_ context.Context, level slog.Level) bool {
	for _, directive := range h.directives {
		if level >= directive.level {
			return true
		}
	}
	return false
}

func (h *rustHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	clone := *h
	clone.attrs = append(append([]slog.Attr{}, h.attrs...), h.prefixed(attrs)...)
	return &clone
}

func (h *rustHandler) WithGroup(name string) slog.Handler {
	clone := *h
	clone.group = h.group + name + "."
	return &clone
}

func (h *rustHandler) prefixed(attrs []slog.Attr) []slog.Attr {
	if h.group == "" {
		return attrs
	}
	out := make([]slog.Attr, len(attrs))
	for i, attr := range attrs {
		out[i] = slog.Attr{Key: h.group + attr.Key, Value: attr.Value}
	}
	return out
}

func (h *rustHandler) Handle(_ context.Context, record slog.Record) error {
	target := logTarget(record.PC)
	if !enabledFor(h.directives, target, record.Level) {
		return nil
	}
	attrs := append([]slog.Attr{}, h.attrs...)
	record.Attrs(func(attr slog.Attr) bool {
		attrs = append(attrs, h.prefixed([]slog.Attr{attr})...)
		return true
	})
	timestamp := record.Time.UTC().Format("2006-01-02T15:04:05.000000Z")
	level := levelName(record.Level)
	var line bytes.Buffer
	if h.json {
		line.WriteString(`{"timestamp":"` + timestamp + `","level":"` + level + `","fields":{"message":`)
		writeJSON(&line, record.Message)
		for _, attr := range attrs {
			line.WriteByte(',')
			writeJSON(&line, attr.Key)
			line.WriteByte(':')
			writeJSON(&line, jsonValue(attr.Value.Resolve()))
		}
		line.WriteString(`},"target":`)
		writeJSON(&line, target)
		line.WriteString("}\n")
	} else {
		padded := fmt.Sprintf("%5s", level)
		if h.ansi {
			fmt.Fprintf(&line, "\x1b[2m%s\x1b[0m %s%s\x1b[0m \x1b[2m%s\x1b[0m\x1b[2m:\x1b[0m %s",
				timestamp, levelColor(record.Level), padded, target, record.Message)
		} else {
			fmt.Fprintf(&line, "%s %s %s: %s", timestamp, padded, target, record.Message)
		}
		for _, attr := range attrs {
			value := textValue(attr.Value.Resolve())
			if h.ansi {
				fmt.Fprintf(&line, " \x1b[3m%s\x1b[0m\x1b[2m=\x1b[0m%s", attr.Key, value)
			} else {
				fmt.Fprintf(&line, " %s=%s", attr.Key, value)
			}
		}
		line.WriteByte('\n')
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	_, err := h.out.Write(line.Bytes())
	return err
}

// logTarget stands in for the Rust module path of the calling code:
// owlee_platform::<file> for internal/platform, owlee_server::errors::<file>
// and owlee_server::insights::<file> for those features, and
// owlee_server::<file> for the rest, except the files in renamedTargets.
// RUST_LOG targets such as `owlee`, `owlee_server`, and
// `owlee_platform::config` match it by prefix.
func logTarget(pc uintptr) string {
	if pc == 0 {
		return "owlee_server"
	}
	frame, _ := runtime.CallersFrames([]uintptr{pc}).Next()
	file := strings.TrimSuffix(path.Base(frame.File), ".go")
	pkg := path.Base(path.Dir(frame.File))
	if target, ok := renamedTargets[pkg+"/"+file]; ok {
		return target
	}
	switch pkg {
	case "platform":
		return "owlee_platform::" + file
	case "errortrack":
		return "owlee_server::errors::" + file
	case "insights":
		return "owlee_server::insights::" + file
	}
	return "owlee_server::" + file
}

// renamedTargets are Go files whose Rust module has another name.
var renamedTargets = map[string]string{
	"platform/migrate": "owlee_platform::db",
	"server/server":    "owlee_server::state",
}

func levelName(level slog.Level) string {
	switch {
	case level >= slog.LevelError:
		return "ERROR"
	case level >= slog.LevelWarn:
		return "WARN"
	case level >= slog.LevelInfo:
		return "INFO"
	case level >= slog.LevelDebug:
		return "DEBUG"
	}
	return "TRACE"
}

func levelColor(level slog.Level) string {
	switch {
	case level >= slog.LevelError:
		return "\x1b[31m"
	case level >= slog.LevelWarn:
		return "\x1b[33m"
	case level >= slog.LevelInfo:
		return "\x1b[32m"
	case level >= slog.LevelDebug:
		return "\x1b[34m"
	}
	return "\x1b[35m"
}

// textValue is a field as tracing prints it: a string quoted, as a plain
// `&str` field, and an error as its message, as `%error`.
func textValue(value slog.Value) string {
	if value.Kind() == slog.KindString {
		return strconv.Quote(value.String())
	}
	if err, ok := value.Any().(error); ok && value.Kind() == slog.KindAny {
		return err.Error()
	}
	return value.String()
}

func jsonValue(value slog.Value) any {
	switch value.Kind() {
	case slog.KindString:
		return value.String()
	case slog.KindInt64, slog.KindUint64, slog.KindFloat64, slog.KindBool:
		return value.Any()
	}
	return textValue(value)
}

// writeJSON encodes as serde_json does: no HTML escaping.
func writeJSON(buffer *bytes.Buffer, value any) {
	encoder := json.NewEncoder(buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		buffer.WriteString(`null`)
		return
	}
	buffer.Truncate(buffer.Len() - 1)
}
