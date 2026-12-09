//go:build pprof

package main

import (
	"log/slog"
	"net/http"
	_ "net/http/pprof"
	"os"

	"github.com/coollabsio/owlee/internal/app"
)

// A build with -tags pprof serves the Go profiles at OWLEE_PPROF_LISTEN (for example 127.0.0.1:6060).
// Release builds leave this file out.
func init() {
	addr := os.Getenv("OWLEE_PPROF_LISTEN")
	if addr == "" {
		return
	}
	app.Go("pprof", func() { slog.Error("pprof listener stopped", "error", http.ListenAndServe(addr, nil)) })
}
