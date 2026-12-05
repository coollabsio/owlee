package server

import (
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// logRequest writes the access log line, at debug level so it is off by
// default. Its target is `server/access`: OWLEE_LOG=info,server/access=debug.
// It never logs the query string, headers or body, which can hold tokens.
func logRequest(r *http.Request, w *headerWriter, started time.Time) {
	status := w.status
	if status == 0 {
		status = http.StatusOK
	}
	slog.Debug("request", "method", r.Method, "route", accessPath(r), "status", status,
		"duration_ms", time.Since(started).Milliseconds(), "bytes", w.sent)
}

// accessPath is the route pattern, or the path when no route matched. An
// invite link of the web app carries its token in the path.
func accessPath(r *http.Request) string {
	if r.Pattern != "" {
		return r.Pattern
	}
	path := r.URL.EscapedPath()
	if strings.HasPrefix(path, "/invite/") {
		return "/invite/{token}"
	}
	return path
}
