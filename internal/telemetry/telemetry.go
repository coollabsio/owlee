// Package telemetry owns telemetry sources, OTLP intake, logs, and traces.
// See ../README.md for the Rust modules it ports.
package telemetry

import (
	"github.com/coollabsio/owlee/internal/app"
)

// Register adds the routes of this package. The dashboard routes take the
// session cookie or an API token and are scoped to the member's workspace. The intake routes
// take a source's bearer token. OTEL_EXPORTER_OTLP_ENDPOINT is `https://<host>/otlp`.
func Register(r *app.Routes, a *app.App) {
	r.Product(app.ProductSources, "GET /telemetry-sources", listSourcesHandler(a))
	r.Product(app.ProductSources, "POST /telemetry-sources", createSource(a))
	r.Product(app.ProductSources, "PATCH /telemetry-sources/{id}", updateSource(a))
	r.Product(app.ProductSources, "DELETE /telemetry-sources/{id}", deleteSource(a))
	r.Product(app.ProductSources, "POST /telemetry-sources/{id}/rotate", rotateToken(a))
	r.Product(app.ProductTelemetry, "GET /logs", searchLogs(a))
	r.Product(app.ProductTelemetry, "GET /logs/facets", logFacets(a))
	r.Product(app.ProductTelemetry, "GET /logs/{id}", logDetail(a))
	r.Product(app.ProductTelemetry, "GET /services", listServices(a))
	r.Product(app.ProductTelemetry, "GET /services/{service}", serviceView(a))
	r.Product(app.ProductTelemetry, "GET /traces", listTraces(a))
	r.Product(app.ProductTelemetry, "GET /traces/{trace_id}", traceDetail(a))
	r.Root("POST /otlp/v1/logs", intakeHandler(a, Logs))
	r.Root("POST /otlp/v1/traces", intakeHandler(a, Traces))
	r.Root("POST /otlp/v1/metrics", intakeHandler(a, Metrics))
}
