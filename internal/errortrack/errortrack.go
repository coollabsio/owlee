// Package errortrack owns Sentry-compatible error ingest, issues, alerts, and
// session replay.
//
// Dashboard routes are scoped to the member's workspace. Ingest routes keep
// the Sentry SDK paths and take the DSN key instead of a login.
package errortrack

import (
	"context"

	"github.com/coollabsio/owlee/internal/app"
)

// Boot runs after migrations in every command. (errors::privatize_events)
func Boot(ctx context.Context, a *app.App) error {
	return privatizeEvents(ctx, a.DB, a.Config.AppKey)
}

// Register adds the routes of this package and sets a.Hooks.PosthogException
// and a.Hooks.PosthogRecording.
func Register(r *app.Routes, a *app.App) {
	h := &handlers{a: a}
	a.Hooks.PosthogException = h.posthogException
	a.Hooks.PosthogRecording = h.posthogRecording

	r.Product(app.ProductErrors, "GET /error-apps", h.listApps)
	r.Product(app.ProductErrors, "POST /error-apps", h.createApp)
	r.Product(app.ProductErrors, "GET /error-apps/{id}", h.getApp)
	r.Product(app.ProductErrors, "PUT /error-apps/{id}", h.updateApp)
	r.Product(app.ProductErrors, "DELETE /error-apps/{id}", h.deleteApp)
	r.ProductAdminAccess(app.ProductErrors, "POST /error-apps/{id}/rotate-key", h.rotateAppKey)
	r.Product(app.ProductErrors, "PUT /error-apps/{id}/quota", h.setAppQuota)
	r.ProductAdminAccess(app.ProductErrors, "PUT /error-apps/{id}/protection", h.setAppProtection)
	r.Product(app.ProductErrors, "PUT /error-apps/{id}/replays-settings", h.setReplaySettings)
	r.Product(app.ProductErrors, "GET /error-apps/{id}/replays/{replay_id}", h.replayDetail)
	r.Product(app.ProductErrors, "DELETE /error-apps/{id}/replays/{replay_id}", h.deleteReplay)
	r.Product(app.ProductErrors, "GET /error-replays", h.listReplays)
	r.Product(app.ProductErrors, "GET /error-issues", h.listIssues)
	r.Product(app.ProductErrors, "POST /error-issues/bulk", h.bulkUpdate)
	r.Product(app.ProductErrors, "DELETE /error-issues/bulk", h.bulkDelete)
	r.Product(app.ProductErrors, "GET /error-issues/{id}", h.getIssue)
	r.Product(app.ProductErrors, "PATCH /error-issues/{id}", h.updateIssue)
	r.Product(app.ProductErrors, "DELETE /error-issues/{id}", h.deleteIssue)
	r.Product(app.ProductErrors, "GET /error-issues/{id}/events", h.issueEvents)
	r.Product(app.ProductErrors, "GET /error-issues/{id}/events/{event_id}/neighbors", h.eventNeighbors)
	r.Product(app.ProductErrors, "GET /error-events/{id}", h.getEvent)
	h.registerSourcemaps(r)
	h.registerProguard(r)

	// Recordings need the `replays:read` scope. `errors:read` reaches the
	// replay list and metadata only.
	r.Product(app.ProductReplays, "GET /error-apps/{id}/replays/{replay_id}/segments/{segment_id}", h.replaySegment)

	// The `privacy` scope. A token with a resource limit gets 403: a lookup
	// spans every app.
	r.Product(app.ProductPrivacy, "GET /privacy/errors", h.exportUserEvents)
	r.Product(app.ProductPrivacy, "DELETE /privacy/errors", h.deleteUserEvents)

	for _, path := range []string{"/{app_id}/envelope", "/{app_id}/envelope/"} {
		r.Ingest("POST "+path, h.ingestEnvelope)
		r.Ingest("OPTIONS "+path, h.ingestOptions)
	}
	for _, path := range []string{"/{app_id}/store", "/{app_id}/store/"} {
		r.Ingest("POST "+path, h.ingestStore)
		r.Ingest("OPTIONS "+path, h.ingestOptions)
	}
	// The CSP report route exists only with the trailing slash. It stores nothing.
	r.Ingest("POST /{app_id}/security/", h.ingestSecurity)
	r.Ingest("OPTIONS /{app_id}/security/", h.ingestOptions)
}

// SeedDemo writes the demo issues and events. (errors::seed_demo)
func SeedDemo(ctx context.Context, a *app.App, scope app.DemoScope) error {
	return seedDemo(ctx, a, scope)
}
