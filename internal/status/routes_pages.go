package status

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/coollabsio/owlee/internal/accounts"
	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

type pageBody struct {
	// Read on create only.
	ProjectID   *platform.ID `json:"project_id"`
	Title       string       `json:"title"`
	Description *string      `json:"description"`
	Slug        string       `json:"slug"`
	Published   *bool        `json:"published"`
	HomepageURL *string      `json:"homepage_url"`
	// Empty or missing is no custom hostname.
	Hostname   *string       `json:"hostname"`
	MonitorIDs []platform.ID `json:"monitor_ids"`
}

func (h handlers) pageView(ctx context.Context, page *Page, shown shown) (pageResponse, error) {
	parts, err := components(ctx, h.a.DB, page.ID)
	return shown.page(page, parts), err
}

// shown is the monitors and status pages a response may name. A cookie
// editor can link records of different projects, so a token with a resource
// limit sees only the links inside its limit.
type shown struct {
	all      bool
	monitors map[platform.ID]bool
	pages    map[platform.ID]bool
}

// shownAll names every link, for a response that shows only what its caller just linked.
var shownAll = shown{all: true}

func (h handlers) shownTo(ctx context.Context, member *app.Member) (shown, error) {
	if member.Limit == nil {
		return shownAll, nil
	}
	projects := member.VisibleProjects()
	monitors, err := listMonitors(ctx, h.a.DB, member.WorkspaceID, projects)
	if err != nil {
		return shown{}, err
	}
	pages, err := listPages(ctx, h.a.DB, member.WorkspaceID, projects)
	if err != nil {
		return shown{}, err
	}
	visible := shown{monitors: map[platform.ID]bool{}, pages: map[platform.ID]bool{}}
	for _, monitor := range monitors {
		visible.monitors[monitor.ID] = true
	}
	for _, page := range pages {
		visible.pages[page.ID] = true
	}
	return visible, nil
}

func (s shown) monitor(id platform.ID) bool { return s.all || s.monitors[id] }

func (s shown) pageID(id *platform.ID) *platform.ID {
	if id == nil || s.all || s.pages[*id] {
		return id
	}
	return nil
}

func (s shown) page(page *Page, parts []Component) pageResponse {
	kept := make([]Component, 0, len(parts))
	for _, part := range parts {
		if s.monitor(part.MonitorID) {
			kept = append(kept, part)
		}
	}
	return presentPage(page, kept)
}

func (s shown) incident(view incidentResponse) incidentResponse {
	if view.MonitorID != nil && !s.monitor(*view.MonitorID) {
		view.MonitorID = nil
	}
	view.PageID = s.pageID(view.PageID)
	return view
}

func (s shown) maintenance(view maintenanceResponse) maintenanceResponse {
	kept := make([]platform.ID, 0, len(view.MonitorIDs))
	for _, id := range view.MonitorIDs {
		if s.monitor(id) {
			kept = append(kept, id)
		}
	}
	view.MonitorIDs = kept
	view.PageID = s.pageID(view.PageID)
	return view
}

// keepHidden merges the monitor links of an update. The body lists only the
// monitors the caller sees, so a saved link outside its limit stays in its
// place, the body fills the other places in order, and the rest of the body
// comes last.
func keepHidden[T any](s shown, saved, body []T, monitorID func(T) platform.ID) []T {
	merged := make([]T, 0, len(saved)+len(body))
	next := 0
	for _, link := range saved {
		if !s.monitor(monitorID(link)) {
			merged = append(merged, link)
		} else if next < len(body) {
			merged = append(merged, body[next])
			next++
		}
	}
	return append(merged, body[next:]...)
}

func (h handlers) listPages(w http.ResponseWriter, r *http.Request) error {
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	projects, err := app.ProjectsOf(r, h.a.DB, member)
	if err != nil {
		return err
	}
	pages, err := listPages(r.Context(), h.a.DB, member.WorkspaceID, projects)
	if err != nil {
		return err
	}
	shown, err := h.shownTo(r.Context(), member)
	if err != nil {
		return err
	}
	views := make([]pageResponse, 0, len(pages))
	for index := range pages {
		view, err := h.pageView(r.Context(), &pages[index], shown)
		if err != nil {
			return err
		}
		views = append(views, view)
	}
	app.WriteJSON(w, http.StatusOK, views)
	return nil
}

func (h handlers) createPage(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	var body pageBody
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
	page, err := validatePage(&body)
	if err != nil {
		return err
	}
	other, err := pageBySlug(ctx, h.a.DB, page.Slug)
	if err != nil {
		return err
	}
	if other != nil {
		return app.Conflict("That status page slug is already in use.")
	}
	if page.Hostname, err = h.pageHostname(body.Hostname); err != nil {
		return err
	}
	names, err := h.componentNames(ctx, member, body.MonitorIDs)
	if err != nil {
		return err
	}
	now := platform.Now()
	page.ID, page.ProjectID, page.CreatedAt, page.UpdatedAt = platform.NewID(), projectID, now, now
	page.Published = body.Published == nil || *body.Published
	if err := savePage(ctx, h.a.DB, page, claimingHostname(member, insertPage)); err != nil {
		return err
	}
	if err := ensureHostDomain(ctx, h.a.DB, member, page.Hostname); err != nil {
		return err
	}
	if err := replaceComponents(ctx, h.a.DB, page.ID, names, now); err != nil {
		return err
	}
	app.Audit(ctx, h.a.DB, member, "page.created", "page", &page.ID, now)
	view, err := h.pageView(ctx, page, shownAll)
	if err != nil {
		return err
	}
	app.WriteJSON(w, http.StatusCreated, view)
	return nil
}

func (h handlers) getPage(w http.ResponseWriter, r *http.Request) error {
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	id, err := app.PathID(r, "id")
	if err != nil {
		return err
	}
	page, err := h.workspacePage(r.Context(), member, id)
	if err != nil {
		return err
	}
	shown, err := h.shownTo(r.Context(), member)
	if err != nil {
		return err
	}
	view, err := h.pageView(r.Context(), page, shown)
	if err != nil {
		return err
	}
	app.WriteJSON(w, http.StatusOK, view)
	return nil
}

func (h handlers) updatePage(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	id, err := app.PathID(r, "id")
	if err != nil {
		return err
	}
	var body pageBody
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	existing, err := h.workspacePage(ctx, member, id)
	if err != nil {
		return err
	}
	page, err := validatePage(&body)
	if err != nil {
		return err
	}
	other, err := pageBySlug(ctx, h.a.DB, page.Slug)
	if err != nil {
		return err
	}
	if other != nil && other.ID != id {
		return app.Conflict("That status page slug is already in use.")
	}
	if page.Hostname, err = h.pageHostname(body.Hostname); err != nil {
		return err
	}
	names, err := h.componentNames(ctx, member, body.MonitorIDs)
	if err != nil {
		return err
	}
	shown, err := h.shownTo(ctx, member)
	if err != nil {
		return err
	}
	parts, err := components(ctx, h.a.DB, id)
	if err != nil {
		return err
	}
	saved := make([]namedMonitor, 0, len(parts))
	for _, part := range parts {
		saved = append(saved, namedMonitor{Name: part.Name, ID: part.MonitorID})
	}
	names = keepHidden(shown, saved, names, func(monitor namedMonitor) platform.ID { return monitor.ID })
	now := platform.Now()
	page.ID, page.ProjectID, page.CreatedAt, page.UpdatedAt = id, existing.ProjectID, existing.CreatedAt, now
	page.Published = existing.Published
	if body.Published != nil {
		page.Published = *body.Published
	}
	if err := savePage(ctx, h.a.DB, page, claimingHostname(member, updatePage)); err != nil {
		return err
	}
	if err := ensureHostDomain(ctx, h.a.DB, member, page.Hostname); err != nil {
		return err
	}
	if err := replaceComponents(ctx, h.a.DB, id, names, now); err != nil {
		return err
	}
	app.Audit(ctx, h.a.DB, member, "page.updated", "page", &id, now)
	view, err := h.pageView(ctx, page, shown)
	if err != nil {
		return err
	}
	app.WriteJSON(w, http.StatusOK, view)
	return nil
}

// pageHostname is the clean custom hostname of a page, nil when raw is empty.
// It is never the Owlee server's own hostname. claimingHostname checks the
// other holders.
func (h handlers) pageHostname(raw *string) (*string, error) {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil, nil
	}
	clean, message := accounts.CleanHost(*raw)
	if message != "" {
		return nil, app.Field("hostname", message)
	}
	if !accounts.DNSName(clean) {
		return nil, app.Field("hostname", accounts.DNSNameMessage)
	}
	if own, ok := accounts.OriginHost(h.a.Config.PublicOrigin); ok && own == clean {
		return nil, app.Field("hostname", "This is the Owlee server's own hostname. The page is at /status/{slug} there.")
	}
	return &clean, nil
}

// claimingHostname is write after accounts.ClaimHost takes the page's hostname
// for member's workspace, in the same transaction, or refuses it with a 409.
func claimingHostname(member *app.Member, write func(context.Context, platform.Querier, *Page) error) func(context.Context, platform.Querier, *Page) error {
	return func(ctx context.Context, tx platform.Querier, page *Page) error {
		if page.Hostname != nil {
			if err := accounts.ClaimHost(ctx, tx, member.WorkspaceID.String(), *page.Hostname, page.ID.String()); err != nil {
				return err
			}
		}
		return write(ctx, tx, page)
	}
}

// ensureHostDomain lists a new hostname under the workspace's domains, where
// its TXT record is verified.
func ensureHostDomain(ctx context.Context, db platform.Querier, member *app.Member, hostname *string) error {
	if hostname == nil {
		return nil
	}
	return accounts.EnsureDomain(ctx, db, member.WorkspaceID.String(), *hostname)
}

type incidentBody struct {
	ProjectID *platform.ID   `json:"project_id"`
	Title     string         `json:"title"`
	Status    IncidentStatus `json:"status"`
	Impact    IncidentImpact `json:"impact"`
	Message   string         `json:"message"`
	PageID    *platform.ID   `json:"page_id"`
	MonitorID *platform.ID   `json:"monitor_id"`
}

// The largest page of incidents one request returns.
const incidentPage = 50

func incidentCursor(incident Incident) app.Cursor {
	return app.IntCursor(incident.StartedAt.Millis(), incident.ID.String())
}

func afterOf(paging app.Paging) (*keyAfter, error) {
	key, id, ok, err := paging.IntAfter()
	if err != nil || !ok {
		return nil, err
	}
	return &keyAfter{Key: key, ID: id}, nil
}

func (h handlers) listIncidents(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	query := app.QueryOf(r)
	project, err := app.QueryProject(query)
	if err != nil {
		return err
	}
	var filter incidentFilter
	err = query.Decode(
		app.StringField("q", &filter.Search),
		app.FuncField("status", func(value string) error {
			status, ok := ParseIncidentStatus(value)
			if !ok {
				return app.UnknownVariant(value, IncidentStatus("").BodyVariants()...)
			}
			filter.Status = status
			return nil
		}),
		app.FuncField("impact", func(value string) error {
			impact, ok := ParseIncidentImpact(value)
			if !ok {
				return app.UnknownVariant(value, IncidentImpact("").BodyVariants()...)
			}
			filter.Impact = impact
			return nil
		}),
	)
	if err != nil {
		return err
	}
	paging, err := app.ParsePaging(query, incidentPage)
	if err != nil {
		return err
	}
	if filter.Projects, err = project.Resolve(ctx, h.a.DB, member); err != nil {
		return err
	}
	after, err := afterOf(paging)
	if err != nil {
		return err
	}
	incidents, err := listIncidents(ctx, h.a.DB, member.WorkspaceID, &filter, after, paging.Fetch())
	if err != nil {
		return err
	}
	page := app.Finish(paging, incidents, incidentCursor)
	views, err := h.incidentViews(ctx, member, page.Items)
	if err != nil {
		return err
	}
	app.WriteJSON(w, http.StatusOK, app.Paged[incidentResponse]{Items: views, NextCursor: page.NextCursor})
	return nil
}

func (h handlers) createIncident(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	var body incidentBody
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
	title, message, err := validateIncident(body.Title, body.Message)
	if err != nil {
		return err
	}
	if err := h.ensureLinks(ctx, member, body.PageID, body.MonitorID); err != nil {
		return err
	}
	now := platform.Now()
	id := platform.NewID()
	incident := Incident{
		ID:        id,
		ProjectID: projectID,
		PageID:    body.PageID,
		MonitorID: body.MonitorID,
		Title:     title,
		Status:    body.Status,
		Impact:    body.Impact,
		StartedAt: now,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if body.Status == IncidentResolved {
		incident.ResolvedAt = &now
	}
	update := IncidentUpdate{ID: platform.NewID(), IncidentID: id, Status: body.Status, Message: message, CreatedAt: now}
	tx, err := h.a.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := insertIncident(ctx, tx, &incident, &update); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	app.Audit(ctx, h.a.DB, member, "incident.created", "incident", &id, now)
	h.notifyIncident(ctx, &incident, message)
	app.WriteJSON(w, http.StatusCreated, presentIncident(&incident, []IncidentUpdate{update}))
	return nil
}

func (h handlers) writeIncident(w http.ResponseWriter, r *http.Request, member *app.Member, id platform.ID) error {
	incident, err := h.workspaceIncident(r.Context(), member, id)
	if err != nil {
		return err
	}
	updates, err := updatesFor(r.Context(), h.a.DB, []platform.ID{id})
	if err != nil {
		return err
	}
	shown, err := h.shownTo(r.Context(), member)
	if err != nil {
		return err
	}
	app.WriteJSON(w, http.StatusOK, shown.incident(presentIncident(incident, updates)))
	return nil
}

func (h handlers) getIncident(w http.ResponseWriter, r *http.Request) error {
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	id, err := app.PathID(r, "id")
	if err != nil {
		return err
	}
	return h.writeIncident(w, r, member, id)
}

func (h handlers) addUpdate(w http.ResponseWriter, r *http.Request) error {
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
		_       struct{}       `body:"UpdateBody"`
		Status  IncidentStatus `json:"status"`
		Message string         `json:"message"`
	}
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	incident, err := h.workspaceIncident(ctx, member, id)
	if err != nil {
		return err
	}
	message, err := validateUpdateMessage(body.Message)
	if err != nil {
		return err
	}
	now := platform.Now()
	var previous *int64
	if incident.ResolvedAt != nil {
		millis := incident.ResolvedAt.Millis()
		previous = &millis
	}
	resolved := ResolvedAtAfterUpdate(previous, body.Status, now.Millis())
	update := IncidentUpdate{ID: platform.NewID(), IncidentID: id, Status: body.Status, Message: message, CreatedAt: now}
	tx, err := h.a.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := applyIncidentStatus(ctx, tx, id, body.Status, resolved, now.Millis()); err != nil {
		return err
	}
	if err := insertUpdate(ctx, tx, &update); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	app.Audit(ctx, h.a.DB, member, "incident.updated", "incident", &id, now)
	updated, err := workspaceIncident(ctx, h.a.DB, member.WorkspaceID, id)
	if err != nil {
		return err
	}
	if updated == nil {
		return app.Internal()
	}
	h.notifyIncident(ctx, updated, message)
	return h.writeIncident(w, r, member, id)
}

// editIncident corrects the wording. It sends no alerts. Status changes go through addUpdate.
func (h handlers) editIncident(w http.ResponseWriter, r *http.Request) error {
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
		_      struct{}       `body:"IncidentEditBody"`
		Title  string         `json:"title"`
		Impact IncidentImpact `json:"impact"`
	}
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	title := strings.TrimSpace(body.Title)
	if title == "" || utf8.RuneCountInString(title) > 200 {
		return app.Field("title", "Use 1 to 200 characters.")
	}
	if _, err := h.workspaceIncident(ctx, member, id); err != nil {
		return err
	}
	now := platform.Now()
	edited, err := editIncident(ctx, h.a.DB, member.WorkspaceID, id, title, body.Impact, now)
	if err != nil {
		return err
	}
	if !edited {
		return app.NotFound()
	}
	app.Audit(ctx, h.a.DB, member, "incident.edited", "incident", &id, now)
	return h.writeIncident(w, r, member, id)
}

// editUpdate corrects one timeline message. Its status and time stay as posted.
func (h handlers) editUpdate(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	id, err := app.PathID(r, "id")
	if err != nil {
		return err
	}
	updateID, err := app.PathID(r, "update_id")
	if err != nil {
		return err
	}
	var body struct {
		_       struct{} `body:"UpdateEditBody"`
		Message string   `json:"message"`
	}
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	message, err := validateUpdateMessage(body.Message)
	if err != nil {
		return err
	}
	if _, err := h.workspaceIncident(ctx, member, id); err != nil {
		return err
	}
	now := platform.Now()
	edited, err := editUpdate(ctx, h.a.DB, id, updateID, message, now)
	if err != nil {
		return err
	}
	if !edited {
		return app.NotFound()
	}
	app.Audit(ctx, h.a.DB, member, "incident.edited", "incident", &id, now)
	return h.writeIncident(w, r, member, id)
}

func validateUpdateMessage(message string) (string, error) {
	message = strings.TrimSpace(message)
	if message == "" || utf8.RuneCountInString(message) > 5_000 {
		return "", app.Field("message", "Write an update between 1 and 5000 characters.")
	}
	return message, nil
}

type maintenanceBody struct {
	ProjectID  *platform.ID             `json:"project_id"`
	Title      string                   `json:"title"`
	Message    string                   `json:"message"`
	PageID     platform.ID              `json:"page_id"`
	MonitorIDs []platform.ID            `json:"monitor_ids"`
	StartsAt   platform.TimestampMillis `json:"starts_at"`
	EndsAt     platform.TimestampMillis `json:"ends_at"`
	Repeat     Repeat                   `json:"repeat,omitempty"`
}

func (h handlers) listMaintenances(w http.ResponseWriter, r *http.Request) error {
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	projects, err := app.ProjectsOf(r, h.a.DB, member)
	if err != nil {
		return err
	}
	now := platform.Now()
	rows, err := listMaintenances(r.Context(), h.a.DB, member.WorkspaceID, projects)
	if err != nil {
		return err
	}
	shown, err := h.shownTo(r.Context(), member)
	if err != nil {
		return err
	}
	views := make([]maintenanceResponse, 0, len(rows))
	for index := range rows {
		views = append(views, shown.maintenance(presentMaintenance(&rows[index], now)))
	}
	app.WriteJSON(w, http.StatusOK, views)
	return nil
}

// checkMaintenance validates the body and its links, and returns the window without its ids.
func (h handlers) checkMaintenance(ctx context.Context, member *app.Member, body *maintenanceBody) (*Maintenance, error) {
	title, message, err := validateMaintenance(body)
	if err != nil {
		return nil, err
	}
	if err := h.ensureLinks(ctx, member, &body.PageID, nil); err != nil {
		return nil, err
	}
	if _, err := h.componentNames(ctx, member, body.MonitorIDs); err != nil {
		return nil, err
	}
	return &Maintenance{
		PageID: &body.PageID, Title: title, Message: message,
		StartsAt: body.StartsAt, EndsAt: body.EndsAt, Repeat: body.Repeat, MonitorIDs: body.MonitorIDs,
	}, nil
}

func (h handlers) createMaintenance(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	var body maintenanceBody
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
	maintenance, err := h.checkMaintenance(ctx, member, &body)
	if err != nil {
		return err
	}
	now := platform.Now()
	maintenance.ID, maintenance.ProjectID, maintenance.CreatedAt = platform.NewID(), projectID, now
	if err := insertMaintenance(ctx, h.a.DB, maintenance); err != nil {
		return err
	}
	app.Audit(ctx, h.a.DB, member, "maintenance.created", "maintenance", &maintenance.ID, now)
	app.WriteJSON(w, http.StatusCreated, presentMaintenance(maintenance, now))
	return nil
}

// updateMaintenance keeps the project fixed after creation, like a status page's.
func (h handlers) updateMaintenance(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	id, err := app.PathID(r, "id")
	if err != nil {
		return err
	}
	var body maintenanceBody
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	existing, err := h.workspaceMaintenance(ctx, member, id)
	if err != nil {
		return err
	}
	maintenance, err := h.checkMaintenance(ctx, member, &body)
	if err != nil {
		return err
	}
	shown, err := h.shownTo(ctx, member)
	if err != nil {
		return err
	}
	maintenance.MonitorIDs = keepHidden(shown, existing.MonitorIDs, maintenance.MonitorIDs, func(id platform.ID) platform.ID { return id })
	now := platform.Now()
	maintenance.ID, maintenance.ProjectID, maintenance.CreatedAt = id, existing.ProjectID, existing.CreatedAt
	if err := updateMaintenance(ctx, h.a.DB, maintenance, now); err != nil {
		return err
	}
	app.Audit(ctx, h.a.DB, member, "maintenance.updated", "maintenance", &id, now)
	app.WriteJSON(w, http.StatusOK, shown.maintenance(presentMaintenance(maintenance, now)))
	return nil
}

func validateMaintenance(body *maintenanceBody) (title, message string, err error) {
	title, message = strings.TrimSpace(body.Title), strings.TrimSpace(body.Message)
	fields := map[string]string{}
	if title == "" || utf8.RuneCountInString(title) > 160 {
		fields["title"] = "Use 1 to 160 characters."
	}
	if message == "" || utf8.RuneCountInString(message) > 5_000 {
		fields["message"] = "Describe the window in 1 to 5000 characters."
	}
	if body.Repeat == "" {
		body.Repeat = RepeatNone
	}
	if body.EndsAt <= body.StartsAt {
		fields["ends_at"] = "The window must end after it starts."
	} else if every := body.Repeat.Millis(); every > 0 && body.EndsAt.Millis()-body.StartsAt.Millis() >= every {
		fields["ends_at"] = "A repeating window must end before it starts again."
	}
	if len(fields) > 0 {
		return "", "", app.Validation(fields)
	}
	return title, message, nil
}

type channelBody struct {
	Name        string          `json:"name"`
	Provider    string          `json:"provider"`
	Config      json.RawMessage `json:"config"`
	Enabled     *bool           `json:"enabled"`
	ErrorIssues *bool           `json:"error_issues"`
	MonitorIDs  []platform.ID   `json:"monitor_ids"`
}

func (h handlers) channelView(ctx context.Context, channel *Channel) (channelResponse, error) {
	monitors, err := channelMonitors(ctx, h.a.DB, channel.ID)
	if err != nil {
		return channelResponse{}, err
	}
	deliveries, err := recentDeliveries(ctx, h.a.DB, channel.ID)
	return presentChannel(channel, monitors, deliveries), err
}

func (h handlers) writeChannel(w http.ResponseWriter, r *http.Request, status int, channel *Channel) error {
	view, err := h.channelView(r.Context(), channel)
	if err != nil {
		return err
	}
	app.WriteJSON(w, status, view)
	return nil
}

// listChannels is for editors only. Responses carry masked configs, see presentChannel.
func (h handlers) listChannels(w http.ResponseWriter, r *http.Request) error {
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	if err := member.RequireEditorToRead(); err != nil {
		return err
	}
	if err := member.RequireUnlimited(); err != nil {
		return err
	}
	channels, err := listChannels(r.Context(), h.a.DB, h.a.Config.AppKey, member.WorkspaceID)
	if err != nil {
		return err
	}
	views := make([]channelResponse, 0, len(channels))
	for index := range channels {
		view, err := h.channelView(r.Context(), &channels[index])
		if err != nil {
			return err
		}
		views = append(views, view)
	}
	app.WriteJSON(w, http.StatusOK, views)
	return nil
}

func (h handlers) createChannel(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	var body channelBody
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	if err := member.RequireUnlimited(); err != nil {
		return err
	}
	channel, err := validateChannel(&body, nil, h.a.Config.AllowPrivateWebhooks)
	if err != nil {
		return err
	}
	if _, err := h.componentNames(ctx, member, body.MonitorIDs); err != nil {
		return err
	}
	now := platform.Now()
	channel.ID, channel.WorkspaceID, channel.CreatedAt = platform.NewID(), member.WorkspaceID, now
	channel.Enabled = body.Enabled == nil || *body.Enabled
	channel.ErrorIssues = body.ErrorIssues == nil || *body.ErrorIssues
	if err := insertChannel(ctx, h.a.DB, h.a.Config.AppKey, channel, body.MonitorIDs); err != nil {
		return err
	}
	app.Audit(ctx, h.a.DB, member, "notification.created", "notification", &channel.ID, now)
	return h.writeChannel(w, r, http.StatusCreated, channel)
}

// editorChannel loads the channel of an editor's request to `/notifications/{id}`.
func (h handlers) editorChannel(r *http.Request, body any) (*app.Member, *Channel, error) {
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
	if err := member.RequireUnlimited(); err != nil {
		return nil, nil, err
	}
	channel, err := workspaceChannel(r.Context(), h.a.DB, h.a.Config.AppKey, member.WorkspaceID, id)
	if err != nil {
		return nil, nil, err
	}
	if channel == nil {
		return nil, nil, app.NotFound()
	}
	return member, channel, nil
}

func (h handlers) updateChannel(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var body channelBody
	member, existing, err := h.editorChannel(r, &body)
	if err != nil {
		return err
	}
	channel, err := validateChannel(&body, existing, h.a.Config.AllowPrivateWebhooks)
	if err != nil {
		return err
	}
	if _, err := h.componentNames(ctx, member, body.MonitorIDs); err != nil {
		return err
	}
	channel.ID, channel.WorkspaceID, channel.CreatedAt = existing.ID, existing.WorkspaceID, existing.CreatedAt
	channel.Enabled, channel.ErrorIssues = existing.Enabled, existing.ErrorIssues
	if body.Enabled != nil {
		channel.Enabled = *body.Enabled
	}
	if body.ErrorIssues != nil {
		channel.ErrorIssues = *body.ErrorIssues
	}
	now := platform.Now()
	if err := updateChannel(ctx, h.a.DB, h.a.Config.AppKey, channel, body.MonitorIDs, now); err != nil {
		return err
	}
	app.Audit(ctx, h.a.DB, member, "notification.updated", "notification", &channel.ID, now)
	return h.writeChannel(w, r, http.StatusOK, channel)
}

// testLimits keep the test button from sending mail and webhooks in bulk
// through this server: an email channel takes any recipient.
type testLimits struct {
	user    *app.TokenBucket
	channel *app.TokenBucket
}

func testLimitsOf(a *app.App) *testLimits {
	return app.State(a, func(*app.App) *testLimits {
		return &testLimits{user: app.PerHour(60, 10), channel: app.PerHour(20, 5)}
	})
}

func (h handlers) testChannel(w http.ResponseWriter, r *http.Request) error {
	member, channel, err := h.editorChannel(r, nil)
	if err != nil {
		return err
	}
	limits := testLimitsOf(h.a)
	if err := limit(limits.user, member.User.ID.String()); err != nil {
		return err
	}
	if err := limit(limits.channel, channel.ID.String()); err != nil {
		return err
	}
	message := "This is a test notification from Owlee."
	payload := NotificationPayload{Event: EventTest, SentAt: platform.Now().String(), Message: &message}
	Deliver(r.Context(), h.a, channel, &payload, nil, nil)
	return h.writeChannel(w, r, http.StatusOK, channel)
}

// The largest page of a status page's incident history.
const publicIncidentPage = 20

// publishedPage is a published page by slug, after the caller's public rate limit.
func (h handlers) publishedPage(r *http.Request) (*Page, error) {
	client := app.ClientOf(h.a.Config, r)
	if err := limit(h.a.Limits.PublicPage, "public-page:"+client.LimitKey); err != nil {
		return nil, err
	}
	page, err := pageBySlug(r.Context(), h.a.DB, r.PathValue("slug"))
	if err != nil {
		return nil, err
	}
	if page == nil || !page.Published {
		return nil, app.NotFound()
	}
	return page, nil
}

func (h handlers) statusPageMeta(ctx context.Context, slug string) (string, string, bool) {
	page, err := pageBySlug(ctx, h.a.DB, slug)
	if err != nil {
		slog.Error("status page meta", "slug", slug, "error", err)
		return "", "", false
	}
	if page == nil || !page.Published {
		return "", "", false
	}
	return page.Title, page.Description, true
}

// statusPageHost is the slug of the published page that serves on host, a
// custom hostname. Production serves a hostname only after a verified domain
// of the page's workspace covers it. Development serves it unverified, the
// same rule as for short-link hosts.
func (h handlers) statusPageHost(ctx context.Context, host string) (string, bool) {
	host, message := accounts.CleanHost(host)
	if message != "" {
		return "", false
	}
	if own, ok := accounts.OriginHost(h.a.Config.PublicOrigin); ok && own == host {
		return "", false
	}
	var slug, workspaceID string
	err := h.a.DB.QueryRowContext(ctx,
		"SELECT s.slug, p.workspace_id FROM status_pages s JOIN projects p ON p.id = s.project_id "+
			"WHERE s.hostname = $1 AND s.published = 1", host).Scan(&slug, &workspaceID)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Error("status page host", "host", host, "error", err)
		}
		return "", false
	}
	if h.a.Config.Environment != platform.Development {
		covered, err := accounts.Covered(ctx, h.a.DB, workspaceID, host)
		if err != nil || !covered {
			return "", false
		}
	}
	return slug, true
}

func (h handlers) publicIncidents(ctx context.Context, pageID platform.ID, parts []Component, paging app.Paging) (app.Paged[publicIncident], error) {
	after, err := afterOf(paging)
	if err != nil {
		return app.Paged[publicIncident]{}, err
	}
	incidents, err := incidentsForPage(ctx, h.a.DB, pageID, after, paging.Fetch())
	if err != nil {
		return app.Paged[publicIncident]{}, err
	}
	page := app.Finish(paging, incidents, incidentCursor)
	views, err := h.publicViews(ctx, page.Items, parts)
	return app.Paged[publicIncident]{Items: views, NextCursor: page.NextCursor}, err
}

func (h handlers) publicViews(ctx context.Context, incidents []Incident, parts []Component) ([]publicIncident, error) {
	ids := make([]platform.ID, len(incidents))
	for index := range incidents {
		ids[index] = incidents[index].ID
	}
	updates, err := updatesFor(ctx, h.a.DB, ids)
	if err != nil {
		return nil, err
	}
	views := make([]publicIncident, 0, len(incidents))
	for index := range incidents {
		var component *string
		for part := range parts {
			if incidents[index].MonitorID != nil && parts[part].MonitorID == *incidents[index].MonitorID {
				component = &parts[part].Name
				break
			}
		}
		views = append(views, presentPublicIncident(&incidents[index], updates, component))
	}
	return views, nil
}

// publicPageIncidents serves older entries of a status page's incident history, after `?cursor=`.
func (h handlers) publicPageIncidents(w http.ResponseWriter, r *http.Request) error {
	paging, err := app.ParsePaging(app.QueryOf(r), publicIncidentPage)
	if err != nil {
		return err
	}
	page, err := h.publishedPage(r)
	if err != nil {
		return err
	}
	parts, err := components(r.Context(), h.a.DB, page.ID)
	if err != nil {
		return err
	}
	incidents, err := h.publicIncidents(r.Context(), page.ID, parts, paging)
	if err != nil {
		return err
	}
	app.WriteJSON(w, http.StatusOK, incidents)
	return nil
}

func (h handlers) publicPage(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	page, err := h.publishedPage(r)
	if err != nil {
		return err
	}
	parts, err := components(ctx, h.a.DB, page.ID)
	if err != nil {
		return err
	}
	monitorIDs := make([]platform.ID, len(parts))
	for index := range parts {
		monitorIDs[index] = parts[index].MonitorID
	}
	stats, err := h.loadStats(ctx, monitorIDs)
	if err != nil {
		return err
	}
	view := publicPage{
		Title:       page.Title,
		Description: page.Description,
		Slug:        page.Slug,
		HomepageURL: page.HomepageURL,
		Components:  []publicComponent{},
	}
	var states []MonitorState
	for _, part := range parts {
		monitor, err := getMonitor(ctx, h.a.DB, part.MonitorID)
		if err != nil {
			return err
		}
		if monitor == nil {
			continue
		}
		states = append(states, monitor.State)
		response := presentMonitor(monitor, stats, 90, nil)
		description := part.Description
		if description == "" {
			description = monitor.Description
		}
		view.Components = append(view.Components, publicComponent{
			ID: part.ID, Name: part.Name, Description: description, State: monitor.State,
			Uptime90d: response.Uptime90d, Bars: response.Bars,
		})
	}
	incidents, err := h.publicIncidents(ctx, page.ID, parts, app.FirstPage(publicIncidentPage))
	if err != nil {
		return err
	}
	view.Incidents, view.IncidentsNextCursor = incidents.Items, incidents.NextCursor
	open, err := openIncidentsForPage(ctx, h.a.DB, page.ID)
	if err != nil {
		return err
	}
	impacts := make([]IncidentImpact, len(open))
	for index := range open {
		impacts[index] = open[index].Impact
	}
	if view.OpenIncidents, err = h.publicViews(ctx, open, parts); err != nil {
		return err
	}
	view.Banner = BannerOf(states, impacts)
	now := platform.Now()
	maintenances, err := maintenancesForPage(ctx, h.a.DB, page.ID)
	if err != nil {
		return err
	}
	view.Maintenances = []publicMaintenance{}
	for index := range maintenances {
		window := presentMaintenance(&maintenances[index], now)
		if window.EndsAt.Millis() >= now.Millis()-dayMs {
			view.Maintenances = append(view.Maintenances, publicMaintenance{
				ID: window.ID, Title: window.Title, Message: window.Message,
				StartsAt: window.StartsAt, EndsAt: window.EndsAt, Repeat: window.Repeat, Active: window.Active,
			})
		}
	}
	app.WriteJSON(w, http.StatusOK, view)
	return nil
}

func (h handlers) incidentViews(ctx context.Context, member *app.Member, incidents []Incident) ([]incidentResponse, error) {
	shown, err := h.shownTo(ctx, member)
	if err != nil {
		return nil, err
	}
	ids := make([]platform.ID, len(incidents))
	for index := range incidents {
		ids[index] = incidents[index].ID
	}
	updates, err := updatesFor(ctx, h.a.DB, ids)
	if err != nil {
		return nil, err
	}
	views := make([]incidentResponse, 0, len(incidents))
	for index := range incidents {
		views = append(views, shown.incident(presentIncident(&incidents[index], updates)))
	}
	return views, nil
}

// notifyIncident does not end with the request, so a client that hangs up
// mid-send still leaves a delivery for every channel.
func (h handlers) notifyIncident(ctx context.Context, incident *Incident, message string) {
	ctx, cancel := app.Detached(ctx, app.DetachedQueries)
	defer cancel()
	payload := NotificationPayload{
		Event:    EventIncidentUpdated,
		SentAt:   platform.Now().String(),
		Incident: &PayloadIncident{ID: incident.ID.String(), Title: incident.Title, Status: incident.Status, Impact: incident.Impact},
		Message:  &message,
	}
	if incident.MonitorID != nil {
		if monitor, err := getMonitor(ctx, h.a.DB, *incident.MonitorID); err == nil && monitor != nil {
			payload.Monitor = payloadMonitor(monitor, monitor.State)
		}
	}
	fanout(ctx, h.a, &payload, incident.ProjectID, incident.MonitorID, &incident.ID)
}

// validatePage returns the page's own fields. The caller sets its ids and times.
func validatePage(body *pageBody) (*Page, error) {
	fields := map[string]string{}
	title := strings.TrimSpace(body.Title)
	if title == "" || utf8.RuneCountInString(title) > 120 {
		fields["title"] = "Use 1 to 120 characters."
	}
	description := ""
	if body.Description != nil {
		description = *body.Description
	}
	if utf8.RuneCountInString(description) > 2_000 {
		fields["description"] = "Keep the description under 2000 characters."
	}
	slug := strings.ToLower(strings.TrimSpace(body.Slug))
	if ValidateSlug(slug) != nil {
		fields["slug"] = "Use 1 to 64 lowercase letters, numbers, and single hyphens."
	}
	var homepage *string
	if body.HomepageURL != nil {
		if trimmed := strings.TrimSpace(*body.HomepageURL); trimmed != "" {
			homepage = &trimmed
			if !(strings.HasPrefix(trimmed, "https://") || strings.HasPrefix(trimmed, "http://")) {
				fields["homepage_url"] = "Homepage must be an http(s) URL."
			}
		}
	}
	if len(fields) > 0 {
		return nil, app.Validation(fields)
	}
	return &Page{Title: title, Description: strings.TrimSpace(description), Slug: slug, HomepageURL: homepage}, nil
}

func validateIncident(title, message string) (string, string, error) {
	fields := map[string]string{}
	title, message = strings.TrimSpace(title), strings.TrimSpace(message)
	if title == "" || utf8.RuneCountInString(title) > 200 {
		fields["title"] = "Use 1 to 200 characters."
	}
	if message == "" || utf8.RuneCountInString(message) > 5_000 {
		fields["message"] = "Write an update between 1 and 5000 characters."
	}
	if len(fields) > 0 {
		return "", "", app.Validation(fields)
	}
	return title, message, nil
}

func validEmail(email string) bool {
	local, domain, found := strings.Cut(email, "@")
	return found && local != "" && domain != "" && strings.Contains(domain, ".") &&
		!strings.ContainsFunc(email, unicode.IsSpace) && len(email) <= 200
}

// validateChannel returns the channel's name, provider, and config. Responses
// never carry a channel's URL, secret, or token, so on update an omitted or blank
// `url`, `secret`, `token`, `chat_id`, `server_url`, or `topic` keeps the saved one
// while the provider stays the same. An ntfy token is kept only for the same server.
func validateChannel(body *channelBody, existing *Channel, allowPrivate bool) (*Channel, error) {
	name := strings.TrimSpace(body.Name)
	if name == "" || utf8.RuneCountInString(name) > 80 {
		return nil, app.Field("name", "Use 1 to 80 characters.")
	}
	provider := strings.ToLower(strings.TrimSpace(body.Provider))
	var given map[string]any
	// Only an object has fields. Any other JSON value reads as no fields.
	_ = json.Unmarshal(body.Config, &given)
	text := func(config map[string]any, key string) string {
		value, _ := config[key].(string)
		return value
	}
	field := func(key string) string {
		if value := strings.TrimSpace(text(given, key)); value != "" {
			return value
		}
		if existing != nil && existing.Provider == provider {
			return text(existing.Config, key)
		}
		return ""
	}
	channel := &Channel{Name: name, Provider: provider}
	switch provider {
	case "email":
		to := strings.TrimSpace(text(given, "to"))
		if !validEmail(to) {
			return nil, app.Field("config", "Enter the recipient email.")
		}
		channel.Config = map[string]any{"to": to}
	case "webhook":
		target, err := requireHTTPURL(field("url"), allowPrivate)
		if err != nil {
			return nil, err
		}
		channel.Config = map[string]any{"url": target, "secret": field("secret")}
	case "slack", "discord":
		target, err := requireHTTPURL(field("url"), allowPrivate)
		if err != nil {
			return nil, err
		}
		channel.Config = map[string]any{"url": target}
	case "telegram":
		token, chatID := field("token"), field("chat_id")
		// A blank thread ID clears the saved one.
		threadID := strings.TrimSpace(text(given, "thread_id"))
		switch {
		case !validTelegramToken(token):
			return nil, app.Field("config", "Enter the bot token from @BotFather, as 123456:ABC-DEF.")
		case !validTelegramChat(chatID):
			return nil, app.Field("config", "Enter the chat ID as a number, such as -1001234567890, or a channel as @name.")
		case threadID != "" && !allDigits(threadID, 18):
			return nil, app.Field("config", "Enter the message thread ID as a number, or leave it blank.")
		}
		channel.Config = map[string]any{"token": token, "chat_id": chatID, "thread_id": threadID}
	case "ntfy":
		server := field("server_url")
		if server == "" {
			server = "https://ntfy.sh"
		}
		server, err := ntfyServer(server, allowPrivate)
		if err != nil {
			return nil, err
		}
		topic := field("topic")
		token := strings.TrimSpace(text(given, "token"))
		// The saved token goes only to the server it was saved for, so a new
		// server URL cannot take it to another host.
		if token == "" && existing != nil && existing.Provider == provider && text(existing.Config, "server_url") == server {
			token = text(existing.Config, "token")
		}
		switch {
		case !validNtfyTopic(topic):
			return nil, app.Field("config", "Enter the topic with up to 64 letters, digits, dashes, or underscores.")
		case token != "" && !validNtfyToken(token):
			return nil, app.Field("config", "Enter the access token as tk_ followed by letters and digits, or leave it blank.")
		}
		channel.Config = map[string]any{"server_url": server, "topic": topic, "token": token}
	default:
		return nil, app.Field("provider", "Use email, webhook, slack, discord, telegram, or ntfy.")
	}
	return channel, nil
}

// validTelegramToken also keeps the token, which goes in the request path,
// free of `/`, `?`, and other characters that would change the URL.
func validTelegramToken(token string) bool {
	id, secret, found := strings.Cut(token, ":")
	return found && allDigits(id, 20) && secret != "" && len(secret) <= 100 &&
		!strings.ContainsFunc(secret, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-')
		})
}

// validTelegramChat takes a user, group, or channel ID, which is negative for
// groups and channels, or the `@name` of a public channel.
func validTelegramChat(chat string) bool {
	if name, ok := strings.CutPrefix(chat, "@"); ok {
		return len(name) >= 4 && len(name) <= 32 &&
			!strings.ContainsFunc(name, func(r rune) bool {
				return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_')
			})
	}
	return allDigits(strings.TrimPrefix(chat, "-"), 20)
}

// ntfyServer returns the server URL with no trailing slash. It may have a
// path, for a server behind a proxy, but no credentials, query, or fragment.
func ntfyServer(server string, allowPrivate bool) (string, error) {
	server, err := requireHTTPURL(strings.TrimRight(server, "/"), allowPrivate)
	if err != nil {
		return "", err
	}
	parsed, err := url.Parse(server)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || strings.HasSuffix(server, "?") || strings.HasSuffix(server, "#") {
		return "", app.Field("config", "Enter the server URL as https://ntfy.sh or the address of your server, with no user name, query, or fragment.")
	}
	return server, nil
}

func validNtfyTopic(topic string) bool {
	return topic != "" && len(topic) <= 64 && !strings.ContainsFunc(topic, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-')
	})
}

func validNtfyToken(token string) bool {
	secret, found := strings.CutPrefix(token, "tk_")
	return found && secret != "" && len(secret) <= 64 && !strings.ContainsFunc(secret, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9')
	})
}

func allDigits(value string, limit int) bool {
	return value != "" && len(value) <= limit && !strings.ContainsFunc(value, func(r rune) bool { return r < '0' || r > '9' })
}

func requireHTTPURL(target string, allowPrivate bool) (string, error) {
	if !(strings.HasPrefix(target, "https://") || strings.HasPrefix(target, "http://")) {
		return "", app.Field("config", "Enter an http(s) URL.")
	}
	if !allowPrivate {
		if err := app.CheckWebhookURL(target); err != nil {
			return "", app.Field("config", err.Error())
		}
	}
	return target, nil
}

// componentNames resolves linked monitors, which must sit in the member's
// workspace and limit. Any other id reads as missing, so a foreign or hidden
// id is indistinguishable from an unknown one. A repeated id is refused, since
// each monitor links to a page, maintenance or channel at most once.
func (h handlers) componentNames(ctx context.Context, member *app.Member, ids []platform.ID) ([]namedMonitor, error) {
	names := make([]namedMonitor, 0, len(ids))
	seen := make(map[platform.ID]bool, len(ids))
	for _, id := range ids {
		if seen[id] {
			return nil, app.Field("monitor_ids", "Each monitor can be listed only once.")
		}
		seen[id] = true
		monitor, err := h.workspaceMonitor(ctx, member, id)
		if err != nil {
			return nil, unknownLink(err, "monitor_ids", "One of the monitors does not exist.")
		}
		names = append(names, namedMonitor{Name: monitor.Name, ID: monitor.ID})
	}
	return names, nil
}

// unknownLink: a linked id that is not found is a field error of the body, not a 404 of the route.
func unknownLink(err error, field, message string) error {
	if app.Is(err, app.KindNotFound) {
		return app.Field(field, message)
	}
	return err
}

func (h handlers) ensureLinks(ctx context.Context, member *app.Member, pageID, monitorID *platform.ID) error {
	if pageID != nil {
		if _, err := h.workspacePage(ctx, member, *pageID); err != nil {
			return unknownLink(err, "page_id", "Choose a status page.")
		}
	}
	if monitorID != nil {
		if _, err := h.workspaceMonitor(ctx, member, *monitorID); err != nil {
			return unknownLink(err, "monitor_id", "Choose a monitor.")
		}
	}
	return nil
}
