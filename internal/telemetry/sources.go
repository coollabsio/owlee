package telemetry

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// OTLP sources: one bearer token each, stored as its SHA-256.

// Telemetry tokens never start with `owl_`, the API token prefix.
const tokenPrefix = "otlp_"

const (
	maxNameChars  = 120
	maxDailyQuota = 1_000_000_000
)

// intakeKey is the IntakeStats key of one source and signal.
func intakeKey(sourceID string, signal Signal) string { return sourceID + ":" + signal.name() }

type source struct {
	id         string
	projectID  string
	name       string
	tokenHint  string
	dailyQuota *int64
	createdAt  int64
	firstLogAt *int64
}

const sourceColumns = "s.id, s.project_id, s.name, s.token_hint, s.daily_quota, s.created_at, s.first_log_at"

type scanner interface{ Scan(dest ...any) error }

func scanSource(row scanner) (source, error) {
	var s source
	var quota, firstLog sql.NullInt64
	if err := row.Scan(&s.id, &s.projectID, &s.name, &s.tokenHint, &quota, &s.createdAt, &firstLog); err != nil {
		return source{}, err
	}
	if quota.Valid {
		s.dailyQuota = &quota.Int64
	}
	if firstLog.Valid {
		s.firstLogAt = &firstLog.Int64
	}
	return s, nil
}

// listSources returns the live sources of a workspace in projects.
func listSources(ctx context.Context, db platform.Querier, workspaceID platform.ID, projects app.Projects) ([]source, error) {
	rows, err := db.QueryContext(ctx, "SELECT "+sourceColumns+" FROM telemetry_sources s JOIN projects p ON p.id = s.project_id "+
		"WHERE p.workspace_id = $1"+projects.SQL("s.project_id", 2)+" AND s.deleted_at IS NULL "+
		"ORDER BY s.created_at, s.id", append([]any{workspaceID.String()}, projects.Args()...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var sources []source
	for rows.Next() {
		s, err := scanSource(rows)
		if err != nil {
			return nil, err
		}
		sources = append(sources, s)
	}
	return sources, rows.Err()
}

// getSource is 404 unless the source is live, in the workspace, and in a
// project the member can see.
func getSource(ctx context.Context, db platform.Querier, member *app.Member, id string) (source, error) {
	s, err := scanSource(db.QueryRowContext(ctx, "SELECT "+sourceColumns+" FROM telemetry_sources s JOIN projects p ON p.id = s.project_id "+
		"WHERE s.id = $1 AND p.workspace_id = $2 AND s.deleted_at IS NULL", id, member.WorkspaceID.String()))
	if errors.Is(err, sql.ErrNoRows) {
		return source{}, app.NotFound()
	}
	if err != nil {
		return source{}, err
	}
	return s, requireVisible(member, s.projectID)
}

// requireVisible is 404 unless the member sees the project, as a text id.
func requireVisible(member *app.Member, projectID string) error {
	id, err := platform.ParseID(projectID)
	if err != nil {
		return app.NotFound()
	}
	return member.RequireVisible(id)
}

// liveSource is the source of id unless it is deleted, or nil.
func liveSource(ctx context.Context, db platform.Querier, id string) (*source, error) {
	s, err := scanSource(db.QueryRowContext(ctx, "SELECT "+sourceColumns+" FROM telemetry_sources s WHERE s.id = $1 AND s.deleted_at IS NULL", id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// sourceForToken is the live source a bearer token belongs to, or nil.
func sourceForToken(ctx context.Context, db platform.Querier, token string) (*source, error) {
	s, err := scanSource(db.QueryRowContext(ctx, "SELECT "+sourceColumns+" FROM telemetry_sources s WHERE s.token_hash = $1 AND s.deleted_at IS NULL",
		platform.HashToken(token)))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &s, nil
}

type intakeView struct {
	Logs    app.IntakeCounts `json:"logs"`
	Traces  app.IntakeCounts `json:"traces"`
	Metrics app.IntakeCounts `json:"metrics"`
}

type sourceView struct {
	ID         string                    `json:"id"`
	ProjectID  string                    `json:"projectId"`
	Name       string                    `json:"name"`
	TokenHint  string                    `json:"tokenHint"`
	DailyQuota *int64                    `json:"dailyQuota"`
	CreatedAt  platform.TimestampMillis  `json:"createdAt"`
	FirstLogAt *platform.TimestampMillis `json:"firstLogAt"`
	Intake     intakeView                `json:"intake"`
}

type sourceWithToken struct {
	sourceView
	Token string `json:"token"`
}

func viewOf(a *app.App, s source) sourceView {
	intake := func(signal Signal) app.IntakeCounts { return a.TelemetryIntake.Get(intakeKey(s.id, signal)) }
	view := sourceView{
		ID:         s.id,
		ProjectID:  s.projectID,
		Name:       s.name,
		TokenHint:  s.tokenHint,
		DailyQuota: s.dailyQuota,
		CreatedAt:  platform.FromMillis(s.createdAt),
		Intake:     intakeView{Logs: intake(Logs), Traces: intake(Traces), Metrics: intake(Metrics)},
	}
	if s.firstLogAt != nil {
		at := platform.FromMillis(*s.firstLogAt)
		view.FirstLogAt = &at
	}
	return view
}

func newToken() (token, hint string) {
	token = tokenPrefix + platform.GenerateToken()
	return token, token[len(token)-4:]
}

func cleanName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > maxNameChars {
		return "", app.Field("name", "Use a name of 1 to 120 characters.")
	}
	return name, nil
}

func requireFreeName(ctx context.Context, db platform.Querier, projectID, name, exceptID string) error {
	var id string
	err := db.QueryRowContext(ctx,
		"SELECT id FROM telemetry_sources WHERE project_id = $1 AND name = $2 AND id <> $3 AND deleted_at IS NULL",
		projectID, name, exceptID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return app.Field("name", "A source with this name exists in the project.")
}

func listSourcesHandler(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		member, err := a.RequireMember(r)
		if err != nil {
			return err
		}
		projects, err := app.ProjectsOf(r, a.DB, member)
		if err != nil {
			return err
		}
		sources, err := listSources(r.Context(), a.DB, member.WorkspaceID, projects)
		if err != nil {
			return err
		}
		views := make([]sourceView, 0, len(sources))
		for _, s := range sources {
			views = append(views, viewOf(a, s))
		}
		app.WriteJSON(w, http.StatusOK, views)
		return nil
	}
}

func createSource(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		member, err := a.RequireMember(r)
		if err != nil {
			return err
		}
		var body struct {
			_         struct{}    `body:"NewSource"`
			ProjectID platform.ID `json:"project_id"`
			Name      string      `json:"name"`
		}
		if err := app.DecodeJSON(r, &body); err != nil {
			return err
		}
		if err := member.RequireEditor(); err != nil {
			return err
		}
		ctx := r.Context()
		if err := member.RequireProjectForCreate(ctx, a.DB, body.ProjectID); err != nil {
			return err
		}
		name, err := cleanName(body.Name)
		if err != nil {
			return err
		}
		projectID := body.ProjectID.String()
		if err := requireFreeName(ctx, a.DB, projectID, name, ""); err != nil {
			return err
		}
		token, hint := newToken()
		s := source{
			id:        platform.NewID().String(),
			projectID: projectID,
			name:      name,
			tokenHint: hint,
			createdAt: platform.Now().Millis(),
		}
		if _, err := a.DB.ExecContext(ctx,
			"INSERT INTO telemetry_sources (id, project_id, name, token_hash, token_hint, created_at) "+
				"VALUES ($1, $2, $3, $4, $5, $6)",
			s.id, s.projectID, s.name, platform.HashToken(token), s.tokenHint, s.createdAt); err != nil {
			return err
		}
		app.AuditText(ctx, a.DB, member, "telemetry_source.created", "telemetry_source", s.id, platform.Now())
		app.WriteJSON(w, http.StatusOK, sourceWithToken{sourceView: viewOf(a, s), Token: token})
		return nil
	}
}

func updateSource(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		member, err := a.RequireMember(r)
		if err != nil {
			return err
		}
		var body struct {
			_    struct{} `body:"SourcePatch"`
			Name *string  `json:"name"`
			// Absent leaves the quota. null inherits the instance default.
			DailyQuota app.Present[int64] `json:"dailyQuota,omitzero"`
		}
		if err := app.DecodeJSON(r, &body); err != nil {
			return err
		}
		quotaSet, quota := body.DailyQuota.Set, body.DailyQuota.Value
		if err := member.RequireEditor(); err != nil {
			return err
		}
		ctx := r.Context()
		s, err := getSource(ctx, a.DB, member, r.PathValue("id"))
		if err != nil {
			return err
		}
		if quota != nil && (*quota < 1 || *quota > maxDailyQuota) {
			return app.Field("dailyQuota", "Use a daily cap from 1 to 1000000000, or leave it empty to inherit.")
		}
		if body.Name != nil {
			if s.name, err = cleanName(*body.Name); err != nil {
				return err
			}
			if err := requireFreeName(ctx, a.DB, s.projectID, s.name, s.id); err != nil {
				return err
			}
		}
		if quotaSet {
			s.dailyQuota = quota
		}
		if _, err := a.DB.ExecContext(ctx, "UPDATE telemetry_sources SET name = $1, daily_quota = $2 WHERE id = $3",
			s.name, s.dailyQuota, s.id); err != nil {
			return err
		}
		app.AuditText(ctx, a.DB, member, "telemetry_source.updated", "telemetry_source", s.id, platform.Now())
		app.WriteJSON(w, http.StatusOK, viewOf(a, s))
		return nil
	}
}

// deleteSource stops intake at once. Retention deletes the rows in batches, then the source.
func deleteSource(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		member, err := a.RequireMember(r)
		if err != nil {
			return err
		}
		if err := member.RequireEditor(); err != nil {
			return err
		}
		ctx := r.Context()
		s, err := getSource(ctx, a.DB, member, r.PathValue("id"))
		if err != nil {
			return err
		}
		if _, err := a.DB.ExecContext(ctx, "UPDATE telemetry_sources SET deleted_at = $1 WHERE id = $2 AND deleted_at IS NULL",
			platform.Now().Millis(), s.id); err != nil {
			return err
		}
		// The row stays until its logs are pruned, so the sites that send PostHog logs to it let go now.
		if _, err := a.DB.ExecContext(ctx, "UPDATE insight_sites SET posthog_log_source_id = NULL WHERE posthog_log_source_id = $1",
			s.id); err != nil {
			return err
		}
		app.AuditText(ctx, a.DB, member, "telemetry_source.deleted", "telemetry_source", s.id, platform.Now())
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
}

func rotateToken(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		member, err := a.RequireMember(r)
		if err != nil {
			return err
		}
		if err := member.RequireEditor(); err != nil {
			return err
		}
		ctx := r.Context()
		s, err := getSource(ctx, a.DB, member, r.PathValue("id"))
		if err != nil {
			return err
		}
		token, hint := newToken()
		if _, err := a.DB.ExecContext(ctx, "UPDATE telemetry_sources SET token_hash = $1, token_hint = $2 WHERE id = $3",
			platform.HashToken(token), hint, s.id); err != nil {
			return err
		}
		app.AuditText(ctx, a.DB, member, "telemetry_source.token_rotated", "telemetry_source", s.id, platform.Now())
		app.WriteJSON(w, http.StatusOK, struct {
			Token string `json:"token"`
		}{token})
		return nil
	}
}
