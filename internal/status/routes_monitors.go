package status

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

const dayMs = 86_400_000

// 100 checks with the longest names and targets still fit in the body limit.
const maxAgentChecks = 100

type handlers struct{ a *app.App }

func limit(bucket *app.TokenBucket, key string) error {
	if decision := bucket.Check(key); !decision.Allowed {
		return app.Limited(decision.RetryAfterSecs)
	}
	return nil
}

func (h handlers) overview(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	projects, err := app.ProjectsOf(r, h.a.DB, member)
	if err != nil {
		return err
	}
	monitors, err := h.monitorList(ctx, member, projects)
	if err != nil {
		return err
	}
	incidents, err := listIncidents(ctx, h.a.DB, member.WorkspaceID, &incidentFilter{Projects: projects, Unresolved: true}, nil, 8)
	if err != nil {
		return err
	}
	views, err := h.incidentViews(ctx, member, incidents)
	if err != nil {
		return err
	}
	// The audit trail is for editors, like /api/audit.
	activity := []auditResponse{}
	if member.IsEditor() {
		audits, err := recentAudit(ctx, h.a.DB, member.WorkspaceID, 12)
		if err != nil {
			return err
		}
		for _, audit := range audits {
			activity = append(activity, auditResponse(audit))
		}
	}
	app.WriteJSON(w, http.StatusOK, map[string]any{"monitors": monitors, "incidents": views, "activity": activity})
	return nil
}

func (h handlers) monitorList(ctx context.Context, member *app.Member, projects app.Projects) ([]monitorResponse, error) {
	monitors, err := listMonitors(ctx, h.a.DB, member.WorkspaceID, projects)
	if err != nil {
		return nil, err
	}
	ids := make([]platform.ID, len(monitors))
	for index := range monitors {
		ids[index] = monitors[index].ID
	}
	stats, err := h.loadStats(ctx, ids)
	if err != nil {
		return nil, err
	}
	views := make([]monitorResponse, 0, len(monitors))
	for index := range monitors {
		views = append(views, h.monitorView(member, &monitors[index], presentMonitor(&monitors[index], stats, 30, nil)))
	}
	return views, nil
}

type monitorBody struct {
	// Read on create only. A monitor never moves to another project.
	ProjectID   *platform.ID `json:"project_id"`
	Name        string       `json:"name"`
	Description *string      `json:"description"`
	JobType     JobType      `json:"job_type"`
	URL         string       `json:"url"`
	Method      *string      `json:"method"`
	// Omitted keeps the saved headers. A header without a value keeps the
	// saved value for its name.
	Headers *[]headerBody `json:"headers"`
	// Blank keeps the saved body. `clear_body` removes it.
	Body      *string `json:"body"`
	ClearBody *bool   `json:"clear_body"`
	// Read by the test endpoint only: the saved monitor whose headers and body
	// fill in what the body leaves blank.
	MonitorID         *platform.ID `json:"monitor_id"`
	TimeoutMs         *int64       `json:"timeout_ms"`
	IntervalSeconds   *int64       `json:"interval_seconds"`
	DegradedAfterMs   *int64       `json:"degraded_after_ms"`
	ExpectedStatus    *int64       `json:"expected_status"`
	Assertions        *[]Assertion `json:"assertions"`
	FollowRedirects   *bool        `json:"follow_redirects"`
	FailureThreshold  *int32       `json:"failure_threshold"`
	Active            *bool        `json:"active"`
	Slug              *string      `json:"slug"`
	GraceSeconds      *int64       `json:"grace_seconds"`
	MaxRuntimeSeconds *int64       `json:"max_runtime_seconds"`
	Crontab           *string      `json:"crontab"`
	Timezone          *string      `json:"timezone"`
}

type headerBody struct {
	Name  string  `json:"name"`
	Value *string `json:"value"`
}

func (h handlers) listMonitors(w http.ResponseWriter, r *http.Request) error {
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	projects, err := app.ProjectsOf(r, h.a.DB, member)
	if err != nil {
		return err
	}
	monitors, err := h.monitorList(r.Context(), member, projects)
	if err != nil {
		return err
	}
	app.WriteJSON(w, http.StatusOK, monitors)
	return nil
}

func (h handlers) createMonitor(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	var body monitorBody
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	projectID, err := h.bodyProject(ctx, member, body.ProjectID)
	if err != nil {
		return err
	}
	input, err := monitorInput(&body, nil)
	if err != nil {
		return err
	}
	if fields := ValidateMonitor(input); fields != nil {
		return app.Validation(fields)
	}
	if err := h.uniqueHeartbeatSlug(ctx, projectID, input, nil); err != nil {
		return err
	}
	now := platform.Now()
	monitor := h.materialize(platform.NewID(), projectID, input, now, nil)
	if err := h.prepareHeartbeat(monitor, input, nil); err != nil {
		return err
	}
	if err := insertMonitor(ctx, h.a.DB, monitor); err != nil {
		return err
	}
	app.Audit(ctx, h.a.DB, member, "monitor.created", "monitor", &monitor.ID, now)
	if monitor.Active && monitor.JobType != JobHeartbeat {
		h.firstCheck(ctx, monitor.ID)
	}
	return h.writeDetail(w, r, http.StatusCreated, member, monitor.ID)
}

// Long enough for a healthy target to answer. A slow one keeps running in the
// background and the response shows the monitor as pending.
const firstCheckWait = 5 * time.Second

func (h handlers) firstCheck(ctx context.Context, id platform.ID) {
	done := make(chan struct{})
	app.Go("first monitor check", func() {
		defer close(done)
		detached, cancel := app.Detached(ctx, probeLimit)
		defer cancel()
		err := execute(detached, h.a, id)
		if err != nil && !app.Is(err, app.KindBusy) && !app.Is(err, app.KindOffline) {
			slog.Warn("first check failed", "error", err, "monitor", id.String())
		}
	})
	select {
	case <-done:
	case <-time.After(firstCheckWait):
	}
}

func (h handlers) getMonitor(w http.ResponseWriter, r *http.Request) error {
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	id, err := app.PathID(r, "id")
	if err != nil {
		return err
	}
	return h.writeDetail(w, r, http.StatusOK, member, id)
}

func (h handlers) updateMonitor(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	id, err := app.PathID(r, "id")
	if err != nil {
		return err
	}
	var body monitorBody
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	existing, err := h.workspaceMonitor(ctx, member, id)
	if err != nil {
		return err
	}
	if err := rejectAgentMonitor(existing, "Edit this check in the agent config."); err != nil {
		return err
	}
	body.URL = keptURL(member, existing.URL, body.URL)
	input, err := monitorInput(&body, h.savedRequest(existing))
	if err != nil {
		return err
	}
	if fields := ValidateMonitor(input); fields != nil {
		return app.Validation(fields)
	}
	if err := h.uniqueHeartbeatSlug(ctx, existing.ProjectID, input, &id); err != nil {
		return err
	}
	now := platform.Now()
	monitor := h.materialize(id, existing.ProjectID, input, now, existing)
	if err := h.prepareHeartbeat(monitor, input, existing); err != nil {
		return err
	}
	if monitor.Active && (!existing.Active || monitor.JobType != existing.JobType) {
		monitor.NextCheckAt = now
		if monitor.JobType == JobHeartbeat {
			monitor.NextCheckAt = heartbeatDeadline(monitor, now)
		}
	}
	tx, err := h.a.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := updateMonitor(ctx, tx, monitor); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	app.Audit(ctx, h.a.DB, member, "monitor.updated", "monitor", &id, now)
	return h.writeDetail(w, r, http.StatusOK, member, id)
}

// keptURL: a token caller reads the URL without secrets. Sending that URL
// back keeps the saved one, so an edit through the API does not drop its
// query string.
func keptURL(member *app.Member, saved, url string) string {
	if member.ViaToken && strings.TrimSpace(url) == WithoutSecrets(saved) {
		return saved
	}
	return url
}

// guard runs after the editor check of a DELETE, before the row goes.
type guard func(ctx context.Context, member *app.Member, id platform.ID) error

// visible is the guard of a record that sits in a project: 404 when it is
// missing, in another workspace, or in a project the token's limit hides.
func visible[T any](find func(ctx context.Context, member *app.Member, id platform.ID) (*T, error)) guard {
	return func(ctx context.Context, member *app.Member, id platform.ID) error {
		_, err := find(ctx, member, id)
		return err
	}
}

// unlimited is the guard of a workspace-wide record.
func unlimited(_ context.Context, member *app.Member, _ platform.ID) error {
	return member.RequireUnlimited()
}

// deleteRoute is a DELETE of a record of the workspace.
func (h handlers) deleteRoute(check guard, remove func(ctx context.Context, db platform.Querier, workspaceID, id platform.ID) (bool, error), action, resource string) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		member, err := h.a.RequireMember(r)
		if err != nil {
			return err
		}
		id, err := app.PathID(r, "id")
		if err != nil {
			return err
		}
		if err := member.RequireEditor(); err != nil {
			return err
		}
		if err := check(r.Context(), member, id); err != nil {
			return err
		}
		removed, err := remove(r.Context(), h.a.DB, member.WorkspaceID, id)
		if err != nil {
			return err
		}
		if !removed {
			return app.NotFound()
		}
		app.Audit(r.Context(), h.a.DB, member, action, resource, &id, platform.Now())
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
}

func deleteFrom(table string) func(ctx context.Context, db platform.Querier, workspaceID, id platform.ID) (bool, error) {
	return func(ctx context.Context, db platform.Querier, workspaceID, id platform.ID) (bool, error) {
		return deleteScoped(ctx, db, table, workspaceID, id)
	}
}

func (h handlers) limitChecks(member *app.Member) error {
	return limit(h.a.Limits.Check, member.User.ID.String())
}

func (h handlers) runCheck(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	id, err := app.PathID(r, "id")
	if err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	monitor, err := h.workspaceMonitor(ctx, member, id)
	if err != nil {
		return err
	}
	if err := rejectAgentMonitor(monitor, "The agent runs this check on its own schedule."); err != nil {
		return err
	}
	if monitor.JobType == JobHeartbeat {
		return app.Conflict(heartbeatNotProbed)
	}
	if err := h.limitChecks(member); err != nil {
		return err
	}
	if err := execute(ctx, h.a, id); err != nil {
		return err
	}
	return h.writeDetail(w, r, http.StatusOK, member, id)
}

// testMonitor runs a monitor that is not saved yet, with the create body and its checks.
func (h handlers) testMonitor(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	var body monitorBody
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	projectID, err := h.bodyProject(ctx, member, body.ProjectID)
	if err != nil {
		return err
	}
	var saved *savedRequest
	if body.MonitorID != nil {
		monitor, err := h.workspaceMonitor(ctx, member, *body.MonitorID)
		if err != nil {
			return err
		}
		saved = h.savedRequest(monitor)
	}
	input, err := monitorInput(&body, saved)
	if err != nil {
		return err
	}
	if fields := ValidateMonitor(input); fields != nil {
		return app.Validation(fields)
	}
	if input.JobType == JobHeartbeat {
		return app.Conflict(heartbeatNotProbed)
	}
	if err := h.limitChecks(member); err != nil {
		return err
	}
	monitor := h.materialize(platform.NewID(), projectID, input, platform.Now(), nil)
	outcome, err := trial(ctx, h.a, monitor)
	if err != nil {
		return err
	}
	app.WriteJSON(w, http.StatusOK, outcome)
	return nil
}

func (h handlers) listAgents(w http.ResponseWriter, r *http.Request) error {
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	projects, err := app.ProjectsOf(r, h.a.DB, member)
	if err != nil {
		return err
	}
	agents, err := listAgents(r.Context(), h.a.DB, member.WorkspaceID, projects)
	if err != nil {
		return err
	}
	views := make([]agentResponse, 0, len(agents))
	for index := range agents {
		views = append(views, presentAgent(&agents[index]))
	}
	app.WriteJSON(w, http.StatusOK, views)
	return nil
}

// agentWithToken prints the agent with its new token, keys sorted as a JSON value's are.
func agentWithToken(agent *Agent, token string) map[string]any {
	view := presentAgent(agent)
	return map[string]any{
		"id": view.ID, "project_id": view.ProjectID, "name": view.Name, "last_seen_at": view.LastSeenAt,
		"online": view.Online, "monitor_count": view.MonitorCount, "created_at": view.CreatedAt, "token": token,
	}
}

func (h handlers) createAgent(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	var body struct {
		_         struct{}     `body:"AgentBody"`
		ProjectID *platform.ID `json:"project_id"`
		Name      string       `json:"name"`
	}
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	projectID, err := h.bodyProject(ctx, member, body.ProjectID)
	if err != nil {
		return err
	}
	name, err := h.agentName(ctx, projectID, body.Name, nil)
	if err != nil {
		return err
	}
	id := platform.NewID()
	token := platform.GenerateToken()
	now := platform.Now()
	if err := insertAgent(ctx, h.a.DB, id, projectID, name, platform.HashToken(token), now); err != nil {
		return err
	}
	app.Audit(ctx, h.a.DB, member, "agent.created", "agent", &id, now)
	agent, err := workspaceAgent(ctx, h.a.DB, member.WorkspaceID, id)
	if err != nil {
		return err
	}
	if agent == nil {
		return app.Internal()
	}
	app.WriteJSON(w, http.StatusCreated, agentWithToken(agent, token))
	return nil
}

// agentName is a name that is valid and free in the project. `except` is the agent that is renamed.
func (h handlers) agentName(ctx context.Context, projectID platform.ID, raw string, except *platform.ID) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" || utf8.RuneCountInString(name) > 60 {
		return "", app.Field("name", "Use 1 to 60 characters.")
	}
	taken, err := agentNameTaken(ctx, h.a.DB, projectID, name, except)
	if err != nil {
		return "", err
	}
	if taken {
		return "", app.Field("name", "An agent with this name already exists in this project.")
	}
	return name, nil
}

// editAgent loads the agent of an editor's request to `/agents/{id}`.
func (h handlers) editAgent(r *http.Request, body any) (*app.Member, *Agent, error) {
	member, err := h.a.RequireMember(r)
	if err != nil {
		return nil, nil, err
	}
	id, err := app.PathID(r, "id")
	if err != nil {
		return nil, nil, err
	}
	if body != nil {
		if err := app.DecodeJSON(r, body); err != nil {
			return nil, nil, err
		}
	}
	if err := member.RequireEditor(); err != nil {
		return nil, nil, err
	}
	agent, err := h.workspaceAgent(r.Context(), member, id)
	if err != nil {
		return nil, nil, err
	}
	return member, agent, nil
}

// renameAgent keeps the agent in its project: its monitors move with their
// project, and a monitor never moves to another project.
func (h handlers) renameAgent(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var body struct {
		_    struct{} `body:"AgentRenameBody"`
		Name string   `json:"name"`
	}
	member, agent, err := h.editAgent(r, &body)
	if err != nil {
		return err
	}
	name, err := h.agentName(ctx, agent.ProjectID, body.Name, &agent.ID)
	if err != nil {
		return err
	}
	if err := renameAgent(ctx, h.a.DB, agent.ID, name); err != nil {
		return err
	}
	app.Audit(ctx, h.a.DB, member, "agent.renamed", "agent", &agent.ID, platform.Now())
	agent.Name = name
	app.WriteJSON(w, http.StatusOK, presentAgent(agent))
	return nil
}

// rotateAgentToken replaces the agent's token. The old token stops working at once.
func (h handlers) rotateAgentToken(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, agent, err := h.editAgent(r, nil)
	if err != nil {
		return err
	}
	token := platform.GenerateToken()
	if err := setAgentToken(ctx, h.a.DB, agent.ID, platform.HashToken(token)); err != nil {
		return err
	}
	app.Audit(ctx, h.a.DB, member, "agent.token_rotated", "agent", &agent.ID, platform.Now())
	app.WriteJSON(w, http.StatusOK, agentWithToken(agent, token))
	return nil
}

func (h handlers) deleteAgent(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, agent, err := h.editAgent(r, nil)
	if err != nil {
		return err
	}
	removed, err := deleteAgent(ctx, h.a.DB, agent.ID)
	if err != nil {
		return err
	}
	if !removed {
		return app.Conflict(fmt.Sprintf("%s still has %d monitor(s). Delete them first.", agent.Name, agent.MonitorCount))
	}
	app.Audit(ctx, h.a.DB, member, "agent.deleted", "agent", &agent.ID, platform.Now())
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (h handlers) requireAgent(r *http.Request) (*Agent, error) {
	token, ok := app.BearerToken(r.Header)
	if !ok {
		return nil, app.Unauthorized()
	}
	agent, err := authenticateAgent(r.Context(), h.a.DB, platform.HashToken(token), platform.Now())
	if err != nil {
		return nil, err
	}
	if agent == nil {
		return nil, app.Unauthorized()
	}
	return agent, nil
}

// agentChecks takes the agent's config, without secrets, when the agent starts.
func (h handlers) agentChecks(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		_      struct{} `body:"AgentChecksBody"`
		Checks []struct {
			Name             string    `json:"name"`
			CheckType        CheckType `json:"check_type"`
			Target           string    `json:"target"`
			IntervalSeconds  int64     `json:"interval_seconds"`
			TimeoutMs        int64     `json:"timeout_ms"`
			FailureThreshold int32     `json:"failure_threshold"`
		} `json:"checks"`
	}
	// The body is read before the token, so a malformed body is 4xx even without one.
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	agent, err := h.requireAgent(r)
	if err != nil {
		return err
	}
	if err := limit(h.a.Limits.AgentChecks, "agent:"+agent.ID.String()); err != nil {
		return err
	}
	if len(body.Checks) > maxAgentChecks {
		return app.Field("checks", fmt.Sprintf("Send at most %d checks.", maxAgentChecks))
	}
	checks := make([]AgentCheck, 0, len(body.Checks))
	for _, check := range body.Checks {
		name := strings.TrimSpace(check.Name)
		input := MonitorInput{
			Name:             name,
			JobType:          check.CheckType.JobType(),
			URL:              strings.TrimSpace(check.Target),
			Method:           "GET",
			TimeoutMs:        check.TimeoutMs,
			IntervalSeconds:  check.IntervalSeconds,
			FollowRedirects:  true,
			FailureThreshold: check.FailureThreshold,
			Active:           true,
		}
		if fields := ValidateMonitor(&input); fields != nil {
			names := make([]string, 0, len(fields))
			for field := range fields {
				names = append(names, field)
			}
			sort.Strings(names)
			for index, field := range names {
				names[index] = field + ": " + fields[field]
			}
			return app.Field("checks", fmt.Sprintf("Check \"%s\": %s", name, strings.Join(names, " ")))
		}
		for _, known := range checks {
			if known.Name == name {
				return app.Field("checks", fmt.Sprintf("Check \"%s\" is listed twice.", name))
			}
		}
		checks = append(checks, AgentCheck{
			Name:      name,
			CheckType: check.CheckType,
			// The agent probes with its own config, so the stored target needs no credentials.
			Target:           withoutUserinfo(input.URL),
			IntervalSeconds:  input.IntervalSeconds,
			TimeoutMs:        input.TimeoutMs,
			FailureThreshold: input.FailureThreshold,
		})
	}
	ids, err := syncAgentChecks(r.Context(), h.a.DB, h.a.Config.AppKey, agent, checks, platform.Now())
	if err != nil {
		return err
	}
	registered := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		registered = append(registered, map[string]any{"name": id.Name, "monitor_id": id.ID})
	}
	app.WriteJSON(w, http.StatusOK, map[string]any{"checks": registered})
	return nil
}

func (h handlers) agentHeartbeat(w http.ResponseWriter, r *http.Request) error {
	if _, err := h.requireAgent(r); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (h handlers) agentResult(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		_         struct{}    `body:"AgentResultBody"`
		MonitorID platform.ID `json:"monitor_id"`
		Outcome
	}
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	agent, err := h.requireAgent(r)
	if err != nil {
		return err
	}
	if err := limit(h.a.Limits.AgentResult, "agent:"+agent.ID.String()); err != nil {
		return err
	}
	monitor, err := getMonitor(r.Context(), h.a.DB, body.MonitorID)
	if err != nil {
		return err
	}
	if monitor == nil {
		return app.NotFound()
	}
	if monitor.AgentID == nil || *monitor.AgentID != agent.ID {
		return app.Forbidden("This monitor does not belong to this agent.")
	}
	if err := submit(r.Context(), h.a, monitor.ID, body.Outcome, agent.Name); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (h handlers) setActive(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	id, err := app.PathID(r, "id")
	if err != nil {
		return err
	}
	var body struct {
		_      struct{} `body:"ActiveBody"`
		Active bool     `json:"active"`
	}
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	monitor, err := h.workspaceMonitor(ctx, member, id)
	if err != nil {
		return err
	}
	now := platform.Now()
	next := monitor.NextCheckAt.Millis()
	if body.Active {
		next = now.Millis()
		if monitor.JobType == JobHeartbeat {
			next = heartbeatDeadline(monitor, now).Millis()
		}
	}
	if err := setActive(ctx, h.a.DB, id, body.Active, next, now.Millis()); err != nil {
		return err
	}
	action := "monitor.paused"
	if body.Active {
		action = "monitor.resumed"
	}
	app.Audit(ctx, h.a.DB, member, action, "monitor", &id, now)
	return h.writeDetail(w, r, http.StatusOK, member, id)
}

func (h handlers) loadStats(ctx context.Context, monitorIDs []platform.ID) (monitorStats, error) {
	now := platform.Now()
	daily, err := dailySince(ctx, h.a.DB, monitorIDs, now.UnixDay()-89)
	if err != nil {
		return monitorStats{}, err
	}
	counts, err := countsSince(ctx, h.a.DB, monitorIDs, now.Millis()-dayMs)
	return monitorStats{Daily: daily, Counts: counts}, err
}

func (h handlers) writeDetail(w http.ResponseWriter, r *http.Request, status int, member *app.Member, id platform.ID) error {
	detail, err := h.detail(r.Context(), member, id)
	if err != nil {
		return err
	}
	app.WriteJSON(w, status, detail)
	return nil
}

func (h handlers) detail(ctx context.Context, member *app.Member, id platform.ID) (*monitorDetail, error) {
	db := h.a.DB
	monitor, err := h.workspaceMonitor(ctx, member, id)
	if err != nil {
		return nil, err
	}
	stats, err := h.loadStats(ctx, []platform.ID{id})
	if err != nil {
		return nil, err
	}
	recent, err := recentChecks(ctx, db, id, 60)
	if err != nil {
		return nil, err
	}
	channels, err := channelsForMonitor(ctx, db, h.a.Config.AppKey, monitor.ProjectID, &id)
	if err != nil {
		return nil, err
	}
	detail := &monitorDetail{
		monitorResponse:   h.monitorView(member, monitor, presentMonitor(monitor, stats, 90, recent)),
		AlertChannels:     []linkedChannel{},
		AlertChannelCount: len(channels),
		StatusPages:       []linkedPage{},
		Incidents:         []monitorIncident{},
	}
	// Channels are workspace-wide, so a token with a resource limit names none.
	if member.IsEditor() && member.Limit == nil {
		for _, channel := range channels {
			detail.AlertChannels = append(detail.AlertChannels, linkedChannel{ID: channel.ID, Name: channel.Name, Provider: channel.Provider})
		}
	}
	// A cookie editor can link records of different projects, so the linked
	// pages and incidents follow the token's limit, not the monitor's project.
	projects := member.VisibleProjects()
	pages, err := pagesForMonitor(ctx, db, member.WorkspaceID, projects, id)
	if err != nil {
		return nil, err
	}
	for _, page := range pages {
		detail.StatusPages = append(detail.StatusPages, linkedPage{ID: page.ID, Title: page.Title, Slug: page.Slug})
	}
	if detail.OpenIncidentID, err = openIncidentForMonitor(ctx, db, member.WorkspaceID, projects, id); err != nil {
		return nil, err
	}
	lastError, err := lastErrorCheck(ctx, db, id)
	if err != nil {
		return nil, err
	}
	if lastError != nil {
		view := presentCheck(*lastError)
		detail.LastError = &view
	}
	latencies, err := answeredLatencies(ctx, db, id, platform.Now().Millis()-dayMs)
	if err != nil {
		return nil, err
	}
	detail.Latency24h = summarizeLatency(latencies)
	incidents, err := incidentsForMonitor(ctx, db, member.WorkspaceID, projects, id, 10)
	if err != nil {
		return nil, err
	}
	for _, incident := range incidents {
		detail.Incidents = append(detail.Incidents, monitorIncident{
			ID: incident.ID, Title: incident.Title, Status: incident.Status, StartedAt: incident.StartedAt, ResolvedAt: incident.ResolvedAt,
		})
	}
	return detail, nil
}

// savedRequest is a monitor's stored request and URL.
type savedRequest struct {
	Request *MonitorRequest
	URL     string
}

// savedRequest is nil when the stored request does not open with OWLEE_APP_KEY.
func (h handlers) savedRequest(monitor *Monitor) *savedRequest {
	request, ok := monitor.Request.open(h.a.Config.AppKey, monitor.ID)
	if !ok {
		return nil
	}
	return &savedRequest{Request: request, URL: monitor.URL}
}

// monitorInput fills the header values and the body that the request leaves
// blank from `stored`. They are kept only while the URL stays on the same
// origin, so a new URL cannot receive secrets its editor never saw.
func monitorInput(body *monitorBody, stored *savedRequest) (*MonitorInput, error) {
	target := strings.TrimSpace(body.URL)
	if body.JobType == JobHTTP && hasUserinfo(target) {
		return nil, app.Field("url", "Remove the user name and password from the URL. Send them in an Authorization header instead.")
	}
	var moved, saved *MonitorRequest
	if stored != nil {
		if sameTargetOrigin(stored.URL, target) {
			saved = stored.Request
		} else {
			moved = stored.Request
		}
	}
	var headers []HeaderPair
	switch {
	case body.Headers == nil && moved != nil && len(moved.Headers) > 0:
		return nil, app.Field("headers", "Enter the headers again. The URL now points to another site.")
	case body.Headers == nil:
		if saved != nil {
			headers = append(headers, saved.Headers...)
		}
	default:
		for _, header := range *body.Headers {
			name := strings.TrimSpace(header.Name)
			value, found := "", false
			if header.Value != nil && *header.Value != "" {
				value, found = *header.Value, true
			} else if saved != nil {
				for _, known := range saved.Headers {
					if strings.EqualFold(known.Name, name) {
						value, found = known.Value, true
						break
					}
				}
			}
			if !found {
				return nil, app.Field("headers", "Enter a value for the "+name+" header.")
			}
			headers = append(headers, HeaderPair{Name: name, Value: value})
		}
	}
	requestBody := ""
	if body.ClearBody == nil || !*body.ClearBody {
		switch {
		case body.Body != nil && *body.Body != "":
			requestBody = *body.Body
		case moved != nil && moved.Body != "":
			return nil, app.Field("body", "Enter the body again, or remove it. The URL now points to another site.")
		case saved != nil:
			requestBody = saved.Body
		}
	}
	input := &MonitorInput{
		Name:             body.Name,
		JobType:          body.JobType,
		URL:              target,
		Method:           "GET",
		Headers:          headers,
		Body:             requestBody,
		TimeoutMs:        30_000,
		IntervalSeconds:  60,
		DegradedAfterMs:  body.DegradedAfterMs,
		ExpectedStatus:   body.ExpectedStatus,
		FollowRedirects:  true,
		FailureThreshold: 3,
		Active:           true,
		GraceSeconds:     60,
		Timezone:         "UTC",
	}
	if body.JobType == JobHeartbeat {
		input.FailureThreshold = 1
		input.URL = ""
	}
	if body.Description != nil {
		input.Description = *body.Description
	}
	if body.Method != nil {
		input.Method = *body.Method
	}
	if body.TimeoutMs != nil {
		input.TimeoutMs = *body.TimeoutMs
	}
	if body.IntervalSeconds != nil {
		input.IntervalSeconds = *body.IntervalSeconds
	}
	if body.Assertions != nil {
		input.Assertions = *body.Assertions
	}
	if body.FollowRedirects != nil {
		input.FollowRedirects = *body.FollowRedirects
	}
	if body.FailureThreshold != nil {
		input.FailureThreshold = *body.FailureThreshold
	}
	if body.Active != nil {
		input.Active = *body.Active
	}
	if body.Slug != nil {
		input.Slug = strings.TrimSpace(*body.Slug)
	}
	if body.GraceSeconds != nil {
		input.GraceSeconds = *body.GraceSeconds
	}
	if body.MaxRuntimeSeconds != nil {
		input.MaxRuntimeSeconds = *body.MaxRuntimeSeconds
	}
	if body.Crontab != nil {
		input.Crontab = strings.TrimSpace(*body.Crontab)
	}
	if body.Timezone != nil {
		input.Timezone = strings.TrimSpace(*body.Timezone)
	}
	return input, nil
}

// origin is the scheme, host, and port of a URL whose scheme has them, as the
// web defines an origin. ok is false for any other text, such as a TCP `host:port`.
func origin(raw string) (string, bool) {
	parsed, err := app.ParseURL(raw)
	if err != nil || !parsed.IsSpecialScheme() || parsed.Scheme() == "file" {
		return "", false
	}
	return parsed.Scheme() + "://" + parsed.Hostname() + ":" + strconv.Itoa(int(parsed.DecodedPort())), true
}

// sameTargetOrigin is true when scheme, host, and port match. A target that
// is not a URL, such as a TCP `host:port`, must match exactly.
func sameTargetOrigin(saved, target string) bool {
	savedOrigin, savedOK := origin(saved)
	targetOrigin, targetOK := origin(target)
	if savedOK && targetOK {
		return savedOrigin == targetOrigin
	}
	if savedOK {
		if _, err := app.ParseURL(target); err == nil {
			return false
		}
	}
	return strings.TrimSpace(saved) == target
}

// hasUserinfo finds credentials in a URL. They would be stored and shown in plaintext, unlike headers.
func hasUserinfo(raw string) bool {
	parsed, err := app.ParseURL(raw)
	return err == nil && (parsed.Username() != "" || parsed.Password() != "")
}

func withoutUserinfo(raw string) string {
	parsed, err := app.ParseURL(raw)
	if err != nil || parsed.Username() == "" && parsed.Password() == "" {
		return raw
	}
	parsed.SetUsername("")
	parsed.SetPassword("")
	return parsed.Href(false)
}

func (h handlers) materialize(id, projectID platform.ID, input *MonitorInput, now platform.TimestampMillis, previous *Monitor) *Monitor {
	monitor := &Monitor{
		ID:               id,
		ProjectID:        projectID,
		Name:             strings.TrimSpace(input.Name),
		Description:      strings.TrimSpace(input.Description),
		JobType:          input.JobType,
		URL:              input.URL,
		Method:           input.Method,
		Request:          sealRequest(h.a.Config.AppKey, id, &MonitorRequest{Headers: input.Headers, Body: input.Body}),
		TimeoutMs:        input.TimeoutMs,
		IntervalSeconds:  input.IntervalSeconds,
		DegradedAfterMs:  input.DegradedAfterMs,
		ExpectedStatus:   input.ExpectedStatus,
		Assertions:       input.Assertions,
		FollowRedirects:  input.FollowRedirects,
		FailureThreshold: input.FailureThreshold,
		Active:           input.Active,
		State:            StatePending,
		NextCheckAt:      now,
		CreatedAt:        now,
		UpdatedAt:        now,
		StateChangedAt:   now,
	}
	if previous != nil {
		monitor.State = previous.State
		monitor.ConsecutiveFailures = previous.ConsecutiveFailures
		monitor.LastCheckedAt = previous.LastCheckedAt
		monitor.NextCheckAt = previous.NextCheckAt
		monitor.CreatedAt = previous.CreatedAt
		monitor.StateChangedAt = previous.StateChangedAt
		monitor.HeartbeatSlug = previous.HeartbeatSlug
		monitor.HeartbeatTokenHash = previous.HeartbeatTokenHash
		monitor.HeartbeatToken = previous.HeartbeatToken
		monitor.LastStartedAt = previous.LastStartedAt
	}
	return monitor
}

func (h handlers) uniqueHeartbeatSlug(ctx context.Context, projectID platform.ID, input *MonitorInput, except *platform.ID) error {
	if input.JobType != JobHeartbeat {
		return nil
	}
	slug := strings.TrimSpace(input.Slug)
	if slug == "" {
		slug = slugFromName(input.Name)
		input.Slug = slug
	}
	taken, err := heartbeatSlugTaken(ctx, h.a.DB, projectID, slug, except)
	if err != nil {
		return err
	}
	if taken {
		return app.Field("slug", "A heartbeat monitor with this slug already exists in this project.")
	}
	return nil
}

func (h handlers) prepareHeartbeat(monitor *Monitor, input *MonitorInput, previous *Monitor) error {
	if input.JobType != JobHeartbeat {
		monitor.HeartbeatSlug = ""
		monitor.HeartbeatTokenHash = ""
		monitor.HeartbeatToken = ""
		monitor.GraceSeconds = 0
		monitor.MaxRuntimeSeconds = 0
		monitor.Crontab = ""
		monitor.Timezone = ""
		monitor.LastStartedAt = nil
		return nil
	}
	slug := strings.TrimSpace(input.Slug)
	if slug == "" {
		slug = slugFromName(input.Name)
	}
	monitor.HeartbeatSlug = slug
	monitor.URL = slug
	monitor.GraceSeconds = input.GraceSeconds
	monitor.MaxRuntimeSeconds = input.MaxRuntimeSeconds
	monitor.Crontab = strings.TrimSpace(input.Crontab)
	monitor.Timezone = strings.TrimSpace(input.Timezone)
	if monitor.Timezone == "" {
		monitor.Timezone = "UTC"
	}
	checkType := CheckHeartbeat
	monitor.CheckType = &checkType
	if previous == nil || previous.HeartbeatToken == "" {
		token := platform.GenerateToken()
		monitor.HeartbeatTokenHash = platform.HashToken(token)
		monitor.HeartbeatToken = sealHeartbeatToken(h.a.Config.AppKey, monitor.ID, token)
		monitor.NextCheckAt = heartbeatDeadline(monitor, monitor.UpdatedAt)
	}
	return nil
}

// bodyProject is the `project_id` of a create body. Missing is a field error,
// a project outside the member's workspace is 404, and one outside the
// token's limit 403.
func (h handlers) bodyProject(ctx context.Context, member *app.Member, projectID *platform.ID) (platform.ID, error) {
	if projectID == nil {
		return platform.ID{}, app.Field("project_id", "Choose a project.")
	}
	return *projectID, member.RequireProjectForCreate(ctx, h.a.DB, *projectID)
}

// found is a by-id lookup: 404 for a record in another workspace or in a
// project the token's limit hides.
func found[T any](member *app.Member, record *T, err error, projectID func(*T) platform.ID) (*T, error) {
	if err != nil {
		return nil, err
	}
	if record == nil {
		return nil, app.NotFound()
	}
	if err := member.RequireVisible(projectID(record)); err != nil {
		return nil, err
	}
	return record, nil
}

func (h handlers) workspaceMonitor(ctx context.Context, member *app.Member, id platform.ID) (*Monitor, error) {
	monitor, err := workspaceMonitor(ctx, h.a.DB, member.WorkspaceID, id)
	return found(member, monitor, err, func(m *Monitor) platform.ID { return m.ProjectID })
}

func (h handlers) workspaceAgent(ctx context.Context, member *app.Member, id platform.ID) (*Agent, error) {
	agent, err := workspaceAgent(ctx, h.a.DB, member.WorkspaceID, id)
	return found(member, agent, err, func(a *Agent) platform.ID { return a.ProjectID })
}

func (h handlers) workspacePage(ctx context.Context, member *app.Member, id platform.ID) (*Page, error) {
	page, err := workspacePage(ctx, h.a.DB, member.WorkspaceID, id)
	return found(member, page, err, func(p *Page) platform.ID { return p.ProjectID })
}

func (h handlers) workspaceIncident(ctx context.Context, member *app.Member, id platform.ID) (*Incident, error) {
	incident, err := workspaceIncident(ctx, h.a.DB, member.WorkspaceID, id)
	return found(member, incident, err, func(i *Incident) platform.ID { return i.ProjectID })
}

func (h handlers) workspaceMaintenance(ctx context.Context, member *app.Member, id platform.ID) (*Maintenance, error) {
	maintenance, err := workspaceMaintenance(ctx, h.a.DB, member.WorkspaceID, id)
	return found(member, maintenance, err, func(m *Maintenance) platform.ID { return m.ProjectID })
}

func rejectAgentMonitor(monitor *Monitor, reason string) error {
	if monitor.AgentID != nil {
		return app.Conflict(reason)
	}
	return nil
}

// monitorView: request headers, bodies, URL credentials, and query strings
// often carry API tokens. Editors see which headers and body are saved,
// members do not. Only an editor's cookie session sees the full URL, see keptURL.
func (h handlers) monitorView(member *app.Member, monitor *Monitor, response monitorResponse) monitorResponse {
	if member.IsEditor() {
		revealRequest(&response, h.a.Config.AppKey, monitor)
		if token, ok := openHeartbeatToken(h.a.Config.AppKey, monitor); ok {
			response.PingURL = pingURL(h.a.Config.PublicOrigin, token)
		}
	}
	if !member.IsEditor() || member.ViaToken {
		response.URL = WithoutSecrets(response.URL)
	}
	return response
}
