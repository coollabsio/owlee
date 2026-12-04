// Package ops owns the cross-product surfaces: the dashboard, MCP, the
// OpenAPI document, retention, and the demo seed. It may import every other
// domain package. See ../README.md for the Rust modules it ports.
package ops

import (
	"context"
	"fmt"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// Register adds the routes of this package and sets a.Hooks.PruneExpired.
func Register(r *app.Routes, a *app.App) {
	r.Cookie("GET /dashboard", showDashboard(a))
	r.Open("POST /mcp", serveMCP(a, r, documentTools()))
	r.Open("GET /v1/openapi.json", serveOpenAPI(a))
	r.Open("GET /openapi.json", serveOpenAPI(a))
	a.Hooks.PruneExpired = func(ctx context.Context) error {
		_, err := PruneExpired(ctx, a)
		return err
	}
}

// RefuseSeedInProduction keeps the demo account, which has a published
// password, out of production.
func RefuseSeedInProduction(config *platform.Config) error {
	if config.Environment == platform.Development {
		return nil
	}
	return fmt.Errorf("owlee seed refuses to run in production: it creates %s with the password \"%s\". "+
		"Set OWLEE_ENV=development to seed a local database", app.DemoEmail, app.DemoPassword)
}
