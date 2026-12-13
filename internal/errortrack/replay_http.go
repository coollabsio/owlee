package errortrack

import (
	"net/http"
	"strconv"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// Replay routes. The list reads the workspace's visible apps. The other
// routes load one app through the workspace and token checks, then read only
// rows of that app.

const (
	replayPageSize = 50
	minDailyBytes  = 1024 * 1024
	maxDailyBytes  = 100 * 1024 * 1024 * 1024
	maxHourlyLimit = 100_000
)

func (h *handlers) setReplaySettings(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	var body struct {
		_           struct{} `body:"ReplaySettingsBody"`
		Enabled     bool     `json:"enabled"`
		DailyBytes  int64    `json:"dailyBytes"`
		HourlyLimit int64    `json:"hourlyLimit"`
	}
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	if body.DailyBytes < minDailyBytes || body.DailyBytes > maxDailyBytes {
		return app.Field("daily_bytes", "Use a daily limit from 1 MiB to 100 GiB.")
	}
	if body.HourlyLimit < 1 || body.HourlyLimit > maxHourlyLimit {
		return app.Field("hourly_limit", "Use an hourly limit from 1 to 100000 new replays.")
	}
	found, err := h.loadApp(ctx, member, r.PathValue("id"))
	if err != nil {
		return err
	}
	if err := setReplaySettings(ctx, h.a.DB, found.ID, body.Enabled, body.DailyBytes, body.HourlyLimit); err != nil {
		return err
	}
	app.AuditText(ctx, h.a.DB, member, "error_app.replay_settings_updated", "error_app", found.ID, platform.Now())
	updated, err := getApp(ctx, h.a.DB, member.WorkspaceID, found.ID)
	if err != nil {
		return err
	}
	return h.writeApp(w, r, updated)
}

type replayPage struct {
	Items      []replaySummary `json:"items"`
	NextCursor *string         `json:"nextCursor"`
}

// listReplays lists the replays of every app in the workspace that the caller can see.
func (h *handlers) listReplays(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	// Query<ReplayQuery>, Query<ProjectFilter>, then Query<PageParams>.
	query := app.QueryOf(r)
	var filter replayFilter
	var appID string
	var hasErrors *string
	err = query.Decode(
		app.StringField("app_id", &appID),
		app.StringField("url", &filter.url),
		app.StringField("release", &filter.release),
		app.StringField("environment", &filter.environment),
		app.OptionalString("hasErrors", &hasErrors),
	)
	if err != nil {
		return err
	}
	projectFilter, err := app.QueryProject(query)
	if err != nil {
		return err
	}
	paging, err := app.ParsePaging(query, replayPageSize)
	if err != nil {
		return err
	}
	project, err := projectFilter.Requested(ctx, h.a.DB, member.WorkspaceID)
	if err != nil {
		return err
	}
	if hasErrors != nil {
		switch *hasErrors {
		case "", "false":
		case "true":
			filter.hasErrors = true
		default:
			return app.BadRequest("hasErrors must be true or false")
		}
	}
	visible, err := h.visible(ctx, member)
	if err != nil {
		return err
	}
	scope := replayScope{workspaceID: member.WorkspaceID, visible: visible, appID: appID}
	if project != nil {
		scope.projectID = project.String()
	}
	page, err := listReplays(ctx, h.a.DB, scope, filter, paging)
	if err != nil {
		return err
	}
	app.WriteJSON(w, http.StatusOK, replayPage{page.Items, page.NextCursor})
	return nil
}

func (h *handlers) replayDetail(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	found, err := h.loadApp(ctx, member, r.PathValue("id"))
	if err != nil {
		return err
	}
	detail, err := loadReplayDetail(ctx, h.a.DB, found.ID, r.PathValue("replay_id"))
	if err != nil {
		return err
	}
	app.WriteJSON(w, http.StatusOK, detail)
	return nil
}

// replaySegment serves the bytes as the SDK sent them. A zlib recording goes
// out as `Content-Encoding: deflate`, so the browser inflates it.
func (h *handlers) replaySegment(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	found, err := h.loadApp(ctx, member, r.PathValue("id"))
	if err != nil {
		return err
	}
	segmentID, err := strconv.ParseInt(r.PathValue("segment_id"), 10, 64)
	if err != nil {
		return app.NotFound()
	}
	encoding, data, err := loadSegment(ctx, h.a, found.ID, r.PathValue("replay_id"), segmentID)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if encoding == encodingDeflate {
		w.Header().Set("Content-Encoding", "deflate")
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
	return nil
}

func (h *handlers) deleteReplay(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	found, err := h.loadApp(ctx, member, r.PathValue("id"))
	if err != nil {
		return err
	}
	replayID := r.PathValue("replay_id")
	if err := deleteReplay(ctx, h.a.DB, found.ID, replayID); err != nil {
		return err
	}
	app.AuditText(ctx, h.a.DB, member, "replay.deleted", "replay", replayID, platform.Now())
	w.WriteHeader(http.StatusNoContent)
	return nil
}
