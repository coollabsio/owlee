// Package server boots the App and assembles the HTTP handler. It is the one
// package that imports every domain package.
package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coollabsio/owlee/apps/web"
	"github.com/coollabsio/owlee/internal/accounts"
	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/errortrack"
	"github.com/coollabsio/owlee/internal/insights"
	"github.com/coollabsio/owlee/internal/ops"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/status"
	"github.com/coollabsio/owlee/internal/storage"
	"github.com/coollabsio/owlee/internal/telemetry"
	"github.com/coollabsio/owlee/migrations"
)

// No route streams, so a request that runs longer than this is stuck.
const requestTimeout = 60 * time.Second

// Longer than the 90 s that reverse proxies commonly keep an idle connection,
// so the proxy closes first and never sends a request into a closed connection.
const idleTimeout = 120 * time.Second

// How long requests in flight may finish at shutdown. Container runtimes
// commonly kill the process 10 s after the stop signal.
const shutdownLimit = 10 * time.Second

// Migrations is the runner over the embedded migration files.
func Migrations() (*platform.MigrationRunner, error) {
	catalog, err := platform.LoadMigrations(migrations.Files)
	if err != nil {
		return nil, err
	}
	return platform.NewMigrationRunner(platform.Version, catalog), nil
}

// TestingConfig is a development configuration for tests: SQLite at path,
// fast password hashing, no connectivity targets.
func TestingConfig(path string) platform.Config {
	config := platform.DevelopmentConfig()
	config.Port = 0
	config.PublicOrigin = "http://127.0.0.1"
	config.DatabasePath = path
	config.ArgonMemoryKiB = 32
	config.ConnectivityTargets = []string{}
	// Tests do not ask the CDN.
	config.UpdateCheck = false
	return config
}

// Boot connects, migrates, and builds the App. Every command that touches the
// database starts here.
func Boot(ctx context.Context, config platform.Config) (*app.App, error) {
	maxConnections := 8
	if config.DatabaseURL != "" {
		maxConnections = 16
	}
	database, err := platform.Connect(ctx, platform.DatabaseConfig{
		Path:           config.DatabasePath,
		PostgresURL:    config.DatabaseURL,
		MaxConnections: maxConnections,
	})
	if err != nil {
		return nil, err
	}
	a, err := boot(ctx, database, &config)
	if err != nil {
		database.Close()
		return nil, err
	}
	return a, nil
}

func boot(ctx context.Context, database *platform.Database, config *platform.Config) (*app.App, error) {
	runner, err := Migrations()
	if err != nil {
		return nil, err
	}
	applied, err := runner.Run(ctx, database)
	if err != nil {
		return nil, err
	}
	slog.Info("database ready", "applied", applied, "backend", config.BackendName())
	a, err := app.New(database, config)
	if err != nil {
		return nil, err
	}
	for _, step := range []func(context.Context, *app.App) error{storage.Boot, errortrack.Boot, insights.Boot, accounts.Boot} {
		if err := step(ctx, a); err != nil {
			return nil, err
		}
	}
	return a, nil
}

// Handler is the whole HTTP surface: the API, the public routes, and the web app.
func Handler(a *app.App) http.Handler { return newHandler(a, requestTimeout, nil) }

// timeout is how long one request may run. extra adds routes after the domain
// packages, for tests of the shared layer.
func newHandler(a *app.App, timeout time.Duration, extra func(*app.Routes)) http.Handler {
	routes := app.NewRoutes(a)
	routes.Cookie("GET /health", health)
	routes.Cookie("GET /health/ready", ready(a))
	accounts.Register(routes, a)
	storage.Register(routes, a)
	status.Register(routes, a)
	insights.Register(routes, a)
	errortrack.Register(routes, a)
	telemetry.Register(routes, a)
	ops.Register(routes, a)
	if extra != nil {
		extra(routes)
	}

	dist := web.Dist()
	assets := staticAssets{files: dist, statusPageMeta: a.Hooks.StatusPageMeta, statusPageHost: a.Hooks.StatusPageHost}
	headers := newSecurityHeaders(inlineScripts(dist), a.Config.SecureCookies())
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		deadline := started.Add(timeout)
		ctx, cancel := context.WithDeadline(r.Context(), deadline)
		defer cancel()
		r = r.WithContext(ctx)
		// The context does not reach a read of the request body, so a client
		// that sends its body slowly would hold the connection without this.
		// No route streams its response, and a slow reader of a finished
		// response gets no limit, so writes have none.
		_ = http.NewResponseController(w).SetReadDeadline(deadline)
		r = dropFragment(r)
		class := classify(r.URL.EscapedPath())
		// `/` on a status page's own hostname is that page, which other sites
		// may embed like `/status/{slug}`.
		if r.URL.EscapedPath() == "/" && assets.statusPageHost != nil {
			if _, hosted := assets.statusPageHost(ctx, r.Host); hosted {
				class = classEmbeddable
			}
		}
		writer := &headerWriter{ResponseWriter: w, headers: headers, class: class, deadline: deadline, head: r.Method == http.MethodHead}
		defer func() { logRequest(r, writer, started) }()
		defer writer.finish()
		w = writer
		if routes.Serve(w, r) {
			return
		}
		// Unknown `/api` paths are a JSON 404. Every other path is a short link
		// on a custom domain, a file of the web app, or the web app itself.
		// `/api/` itself is the web app.
		if path := r.URL.EscapedPath(); path == "/api" || strings.HasPrefix(path, "/api/") && path != "/api/" {
			app.WriteError(w, r, app.NotFound())
			return
		}
		if redirect := a.Hooks.HostRedirect; redirect != nil && (r.Method == http.MethodGet || r.Method == http.MethodHead) && redirect(w, r) {
			return
		}
		assets.ServeHTTP(w, r)
	})
}

// dropFragment removes a `#fragment` that a client sent in the request
// target. net/http keeps it in the path.
func dropFragment(r *http.Request) *http.Request {
	target, _, found := strings.Cut(r.RequestURI, "#")
	if !found {
		return r
	}
	parsed, err := url.ParseRequestURI(target)
	if err != nil {
		return r
	}
	r = r.Clone(r.Context())
	r.URL, r.RequestURI = parsed, target
	return r
}

func health(w http.ResponseWriter, _ *http.Request) error {
	app.WriteJSON(w, http.StatusOK, struct {
		Status string `json:"status"`
	}{"ok"})
	return nil
}

func ready(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		if _, err := a.DB.ExecContext(r.Context(), "SELECT 1"); err != nil {
			return err
		}
		// The fields stay in sorted key order.
		app.WriteJSON(w, http.StatusOK, struct {
			Database string `json:"database"`
			Status   string `json:"status"`
		}{a.Config.BackendName(), "ok"})
		return nil
	}
}

// Serve starts the scheduler, listens on the configured address, and runs
// until ctx ends, then finishes the requests in flight.
func Serve(ctx context.Context, a *app.App) error {
	// Register sets a.Hooks, which the first retention run reads.
	handler := Handler(a)
	listener, err := net.Listen("tcp", a.Config.ListenAddr().String())
	if err != nil {
		return err
	}
	// The jobs end and give up the scheduler lock before Serve returns and
	// the caller closes the database.
	jobs, stopJobs := context.WithCancel(ctx)
	jobsDone := make(chan struct{})
	app.Go("scheduler", func() {
		defer close(jobsDone)
		status.Run(jobs, a)
	})
	defer func() {
		stopJobs()
		<-jobsDone
	}()
	slog.Info(fmt.Sprintf("Owlee listening on http://%s", listener.Addr()))
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 30 * time.Second, IdleTimeout: idleTimeout}
	failed := make(chan error, 1)
	go func() { failed <- server.Serve(listener) }()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	slog.Info("shutting down")
	shutdown, cancel := context.WithTimeout(context.Background(), shutdownLimit)
	defer cancel()
	if err := server.Shutdown(shutdown); err != nil {
		slog.Warn("requests still running at shutdown were cut off", "error", err)
		server.Close()
	}
	if err := <-failed; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
