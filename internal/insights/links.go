package insights

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"unicode/utf8"

	"github.com/coollabsio/owlee/internal/accounts"
	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

type domainBody struct {
	Domain string `json:"domain"`
}

type linkHostBody struct {
	Hostname string  `json:"hostname"`
	Note     *string `json:"note"`
	Enabled  *bool   `json:"enabled"`
	SiteID   *string `json:"site_id"`
}

type linkBody struct {
	HostID       string  `json:"host_id"`
	Slug         string  `json:"slug"`
	Destination  string  `json:"destination"`
	RedirectType *string `json:"redirect_type"`
	Enabled      *bool   `json:"enabled"`
}

type createLink struct {
	_         struct{} `body:"Create"`
	ProjectID string   `json:"project_id"`
	linkBody
}

func enabledOf(flag *bool) int64 { return platform.Bit(flag == nil || *flag) }

func noteOf(note *string) string {
	if note == nil {
		return ""
	}
	return *note
}

// Verified domains gate ingest and redirects for the whole workspace.

func (s *service) listDomains(w http.ResponseWriter, r *http.Request) error {
	member, err := s.a.RequireMember(r)
	if err != nil {
		return err
	}
	if err := member.RequireUnlimited(); err != nil {
		return err
	}
	domains, err := s.domainsJSON(r.Context(), member.WorkspaceID, nil)
	if err != nil {
		return err
	}
	app.WriteJSON(w, http.StatusOK, domains)
	return nil
}

func (s *service) createDomain(w http.ResponseWriter, r *http.Request) error {
	member, err := s.a.RequireMember(r)
	if err != nil {
		return err
	}
	var body domainBody
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	if err := member.RequireUnlimited(); err != nil {
		return err
	}
	domain, err := fieldOf("domain")(accounts.CleanHost(body.Domain))
	if err != nil {
		return err
	}
	ctx := r.Context()
	id := platform.NewID().String()
	if _, err := s.a.DB.ExecContext(ctx,
		"INSERT INTO domains (id, workspace_id, domain, verify_token, created_at) "+
			"VALUES ($1, $2, $3, $4, $5)",
		id, member.WorkspaceID.String(), domain, platform.GenerateToken(), nowSecs()); err != nil {
		return mapDB(err)
	}
	app.AuditText(ctx, s.a.DB, member, "domain.created", "domain", id, platform.Now())
	return s.writeDomain(w, r, http.StatusCreated, member.WorkspaceID, id)
}

func (s *service) verifyDomain(w http.ResponseWriter, r *http.Request) error {
	member, err := s.a.RequireMember(r)
	if err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	if err := member.RequireUnlimited(); err != nil {
		return err
	}
	ctx := r.Context()
	id := r.PathValue("id")
	if err := requireDomain(ctx, s.a.DB, member.WorkspaceID, id); err != nil {
		return err
	}
	ok, err := accounts.Verify(ctx, s.a, id)
	if err != nil {
		return err
	}
	if !ok {
		return app.BadRequest("The TXT record does not match this domain yet.")
	}
	app.AuditText(ctx, s.a.DB, member, "domain.verified", "domain", id, platform.Now())
	return s.writeDomain(w, r, http.StatusOK, member.WorkspaceID, id)
}

func (s *service) deleteDomain(w http.ResponseWriter, r *http.Request) error {
	member, err := s.a.RequireMember(r)
	if err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	if err := member.RequireUnlimited(); err != nil {
		return err
	}
	id := r.PathValue("id")
	result, err := s.a.DB.ExecContext(r.Context(), "DELETE FROM domains WHERE id = $1 AND workspace_id = $2",
		id, member.WorkspaceID.String())
	if err := changedOne(result, err); err != nil {
		return err
	}
	app.AuditText(r.Context(), s.a.DB, member, "domain.deleted", "domain", id, platform.Now())
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *service) writeDomain(w http.ResponseWriter, r *http.Request, status int, workspaceID platform.ID, id string) error {
	domains, err := s.domainsJSON(r.Context(), workspaceID, &id)
	if err != nil {
		return err
	}
	if len(domains) == 0 {
		return app.NotFound()
	}
	app.WriteJSON(w, status, domains[len(domains)-1])
	return nil
}

// domainsJSON is the workspace's domains, or the one with id, each with the
// sites, link hosts, and status page hostnames it covers.
func (s *service) domainsJSON(ctx context.Context, workspaceID platform.ID, id *string) ([]any, error) {
	db := s.a.DB
	workspace := workspaceID.String()
	type domainRow struct {
		id, domain, token string
		verified          int64
		verifiedAt        *int64
		createdAt         int64
	}
	query := "SELECT id, domain, verify_token, verified, verified_at, created_at FROM domains WHERE workspace_id = $1"
	args := []any{workspace}
	if id != nil {
		query += " AND id = $2"
		args = append(args, *id)
	}
	var domains []domainRow
	err := eachRow(ctx, db, func(rows *sql.Rows) error {
		var d domainRow
		if err := rows.Scan(&d.id, &d.domain, &d.token, &d.verified, &d.verifiedAt, &d.createdAt); err != nil {
			return err
		}
		domains = append(domains, d)
		return nil
	}, query+" ORDER BY domain", args...)
	if err != nil {
		return nil, err
	}
	type site struct{ id, name, domain string }
	var sites []site
	err = eachRow(ctx, db, func(rows *sql.Rows) error {
		var s site
		if err := rows.Scan(&s.id, &s.name, &s.domain); err != nil {
			return err
		}
		sites = append(sites, s)
		return nil
	}, "SELECT s.id, s.name, s.domain FROM insight_sites s JOIN projects p ON p.id = s.project_id "+
		"WHERE p.workspace_id = $1 ORDER BY s.name", workspace)
	if err != nil {
		return nil, err
	}
	type host struct{ id, hostname string }
	var hosts []host
	err = eachRow(ctx, db, func(rows *sql.Rows) error {
		var h host
		if err := rows.Scan(&h.id, &h.hostname); err != nil {
			return err
		}
		hosts = append(hosts, h)
		return nil
	}, "SELECT id, hostname FROM insight_link_hosts WHERE workspace_id = $1 ORDER BY hostname", workspace)
	if err != nil {
		return nil, err
	}
	type page struct{ id, title, hostname string }
	var pages []page
	err = eachRow(ctx, db, func(rows *sql.Rows) error {
		var p page
		if err := rows.Scan(&p.id, &p.title, &p.hostname); err != nil {
			return err
		}
		pages = append(pages, p)
		return nil
	}, "SELECT s.id, s.title, s.hostname FROM status_pages s JOIN projects p ON p.id = s.project_id "+
		"WHERE p.workspace_id = $1 AND s.hostname IS NOT NULL ORDER BY s.hostname", workspace)
	if err != nil {
		return nil, err
	}
	out := []any{}
	for _, d := range domains {
		coveredSites, coveredHosts, coveredPages := []any{}, []any{}, []any{}
		for _, site := range sites {
			if accounts.Covers(d.domain, site.domain) {
				coveredSites = append(coveredSites, obj{"id": site.id, "name": site.name, "domain": site.domain})
			}
		}
		for _, host := range hosts {
			if accounts.Covers(d.domain, host.hostname) {
				coveredHosts = append(coveredHosts, obj{"id": host.id, "hostname": host.hostname})
			}
		}
		for _, page := range pages {
			if accounts.Covers(d.domain, page.hostname) {
				coveredPages = append(coveredPages, obj{"id": page.id, "title": page.title, "hostname": page.hostname})
			}
		}
		out = append(out, obj{
			"id":           d.id,
			"verified":     d.verified != 0,
			"verified_at":  d.verifiedAt,
			"verify_name":  accounts.RecordName(d.domain),
			"verify_value": accounts.RecordValue(d.token),
			"created_at":   d.createdAt,
			"domain":       d.domain,
			"sites":        coveredSites,
			"link_hosts":   coveredHosts,
			"status_pages": coveredPages,
		})
	}
	return out, nil
}

const linkHostColumns = "id, workspace_id, site_id, hostname, note, enabled, created_at"

func (s *service) listLinkHosts(w http.ResponseWriter, r *http.Request) error {
	member, err := s.a.RequireMember(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	// A token with a limit sees the hosts of the sites it sees, and no host
	// without a site.
	projects := member.VisibleProjects()
	visible := ""
	if !projects.All() {
		visible = " AND site_id IN (SELECT id FROM insight_sites WHERE 1 = 1" + projects.SQL("project_id", 2) + ")"
	}
	var hosts []linkHostRow
	err = eachRow(ctx, s.a.DB, func(rows *sql.Rows) error {
		host, err := scanLinkHost(rows)
		hosts = append(hosts, host)
		return err
	}, "SELECT "+linkHostColumns+" FROM insight_link_hosts WHERE workspace_id = $1"+visible+" ORDER BY hostname",
		append([]any{member.WorkspaceID.String()}, projects.Args()...)...)
	if err != nil {
		return err
	}
	out := []any{}
	for _, host := range hosts {
		value, err := s.linkHostJSON(ctx, host)
		if err != nil {
			return err
		}
		out = append(out, value)
	}
	app.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (s *service) createLinkHost(w http.ResponseWriter, r *http.Request) error {
	member, err := s.a.RequireMember(r)
	if err != nil {
		return err
	}
	var body linkHostBody
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	ctx := r.Context()
	id := platform.NewID().String()
	hostname, err := s.linkHostname(ctx, body.Hostname)
	if err != nil {
		return err
	}
	note := noteOf(body.Note)
	if utf8.RuneCountInString(note) > 200 {
		return app.Field("note", "Use at most 200 characters.")
	}
	if err := requireHostSite(ctx, s.a.DB, member, body.SiteID); err != nil {
		return err
	}
	workspace := member.WorkspaceID.String()
	tx, err := s.a.DB.BeginImmediate(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := releaseHostname(ctx, tx, workspace, hostname, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO insight_link_hosts (id, workspace_id, site_id, hostname, note, enabled, created_at) "+
			"VALUES ($1, $2, $3, $4, $5, $6, $7)",
		id, workspace, body.SiteID, hostname, note, enabledOf(body.Enabled), nowSecs()); err != nil {
		return mapDB(err)
	}
	if err := accounts.EnsureDomain(ctx, tx, workspace, hostname); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	app.AuditText(ctx, s.a.DB, member, "link_host.created", "link_host", id, platform.Now())
	return s.writeLinkHost(w, r, http.StatusCreated, id)
}

func (s *service) updateLinkHost(w http.ResponseWriter, r *http.Request) error {
	member, err := s.a.RequireMember(r)
	if err != nil {
		return err
	}
	var body linkHostBody
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	ctx := r.Context()
	id := r.PathValue("id")
	if err := requireLinkHost(ctx, s.a.DB, member, id); err != nil {
		return err
	}
	if err := requireHostLinksVisible(ctx, s.a.DB, member, id); err != nil {
		return err
	}
	hostname, err := s.linkHostname(ctx, body.Hostname)
	if err != nil {
		return err
	}
	if err := requireHostSite(ctx, s.a.DB, member, body.SiteID); err != nil {
		return err
	}
	workspace := member.WorkspaceID.String()
	tx, err := s.a.DB.BeginImmediate(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := releaseHostname(ctx, tx, workspace, hostname, id); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx,
		"UPDATE insight_link_hosts SET hostname = $1, note = $2, enabled = $3, site_id = $4 "+
			"WHERE id = $5 AND workspace_id = $6",
		hostname, noteOf(body.Note), enabledOf(body.Enabled), body.SiteID, id, workspace)
	if err := changedOne(result, mapDB(err)); err != nil {
		return err
	}
	if err := accounts.EnsureDomain(ctx, tx, workspace, hostname); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	app.AuditText(ctx, s.a.DB, member, "link_host.updated", "link_host", id, platform.Now())
	return s.writeLinkHost(w, r, http.StatusOK, id)
}

func (s *service) deleteLinkHost(w http.ResponseWriter, r *http.Request) error {
	member, err := s.a.RequireMember(r)
	if err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	ctx := r.Context()
	id := r.PathValue("id")
	if err := requireLinkHost(ctx, s.a.DB, member, id); err != nil {
		return err
	}
	if err := requireHostLinksVisible(ctx, s.a.DB, member, id); err != nil {
		return err
	}
	result, err := s.a.DB.ExecContext(ctx, "DELETE FROM insight_link_hosts WHERE id = $1 AND workspace_id = $2",
		id, member.WorkspaceID.String())
	if err := changedOne(result, err); err != nil {
		return err
	}
	app.AuditText(ctx, s.a.DB, member, "link_host.deleted", "link_host", id, platform.Now())
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// linkHostname refuses a name that is not a DNS name, this server's own
// host, which serves the app, and the hostname of a status page.
func (s *service) linkHostname(ctx context.Context, raw string) (string, error) {
	hostname, err := fieldOf("hostname")(accounts.CleanHost(raw))
	if err != nil {
		return "", err
	}
	// A proxy rule and a certificate take only a DNS name.
	if !accounts.DNSName(hostname) {
		return "", app.Field("hostname", accounts.DNSNameMessage)
	}
	if own, ok := accounts.OriginHost(s.a.Config.PublicOrigin); ok && own == hostname {
		return "", app.Field("hostname", "This is the Owlee server's own hostname. Links on it use /go/{slug}.")
	}
	use, err := accounts.HostInUse(ctx, s.a.DB, hostname)
	if err != nil {
		return "", err
	}
	if use == accounts.HostStatusPage {
		return "", conflict()
	}
	return hostname, nil
}

// releaseHostname lets a workspace take a hostname from a host row of another
// workspace when a verified domain of the caller covers the hostname and no
// verified domain of the holder does. The holder's host could not redirect
// anyway. It keeps its id, settings, and links, but gets the placeholder
// hostname `<id>.released.invalid` and is disabled, so the holder can give it
// another hostname. In all other cases the save meets the UNIQUE hostname and
// gets 409.
func releaseHostname(ctx context.Context, tx platform.Querier, workspaceID, hostname, selfID string) error {
	var holderID, holderWorkspace string
	err := tx.QueryRowContext(ctx, "SELECT id, workspace_id FROM insight_link_hosts WHERE hostname = $1 AND id <> $2",
		hostname, selfID).Scan(&holderID, &holderWorkspace)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil || holderWorkspace == workspaceID {
		return err
	}
	ours, err := accounts.Covered(ctx, tx, workspaceID, hostname)
	if err != nil || !ours {
		return err
	}
	theirs, err := accounts.Covered(ctx, tx, holderWorkspace, hostname)
	if err != nil || theirs {
		return err
	}
	_, err = tx.ExecContext(ctx, "UPDATE insight_link_hosts SET hostname = $1, enabled = 0 WHERE id = $2",
		holderID+".released.invalid", holderID)
	return err
}

type linkHostRow struct {
	id, workspaceID    string
	siteID             *string
	hostname, note     string
	enabled, createdAt int64
}

func scanLinkHost(row interface{ Scan(...any) error }) (linkHostRow, error) {
	var host linkHostRow
	err := row.Scan(&host.id, &host.workspaceID, &host.siteID, &host.hostname, &host.note, &host.enabled, &host.createdAt)
	return host, err
}

func (s *service) writeLinkHost(w http.ResponseWriter, r *http.Request, status int, id string) error {
	ctx := r.Context()
	host, err := scanLinkHost(s.a.DB.QueryRowContext(ctx, "SELECT "+linkHostColumns+" FROM insight_link_hosts WHERE id = $1", id))
	if errors.Is(err, sql.ErrNoRows) {
		return app.NotFound()
	}
	if err != nil {
		return err
	}
	value, err := s.linkHostJSON(ctx, host)
	if err != nil {
		return err
	}
	app.WriteJSON(w, status, value)
	return nil
}

func (s *service) linkHostJSON(ctx context.Context, host linkHostRow) (obj, error) {
	verified, err := accounts.Covered(ctx, s.a.DB, host.workspaceID, host.hostname)
	if err != nil {
		return nil, err
	}
	return obj{
		"id":            host.id,
		"site_id":       host.siteID,
		"verified":      verified,
		"redirect_open": verified || s.development(),
		"hostname":      host.hostname,
		"note":          host.note,
		"enabled":       host.enabled != 0,
		"created_at":    host.createdAt,
	}, nil
}

const linkSelect = "SELECT l.id, l.project_id, l.host_id, d.hostname, l.slug, l.destination, l.redirect_type, l.enabled, " +
	"l.public_slug, l.public_enabled, l.public_threshold, l.public_sections, l.created_at, " +
	"CAST(COALESCE(SUM(s.clicks), 0) AS BIGINT) AS total_clicks " +
	"FROM insight_links l JOIN insight_link_hosts d ON d.id = l.host_id " +
	"LEFT JOIN insight_link_daily s ON s.link_id = l.id"

func scanLink(row interface{ Scan(...any) error }) (obj, error) {
	var id, projectID, hostID, hostname, slug, destination, redirectType, publicSlug, publicSections string
	var enabled, publicEnabled, publicThreshold, createdAt, totalClicks int64
	if err := row.Scan(&id, &projectID, &hostID, &hostname, &slug, &destination, &redirectType, &enabled,
		&publicSlug, &publicEnabled, &publicThreshold, &publicSections, &createdAt, &totalClicks); err != nil {
		return nil, err
	}
	return obj{
		"id":               id,
		"project_id":       projectID,
		"host_id":          hostID,
		"hostname":         hostname,
		"slug":             slug,
		"destination":      destination,
		"redirect_type":    redirectType,
		"enabled":          enabled != 0,
		"public_slug":      publicSlug,
		"public_enabled":   publicEnabled != 0,
		"public_threshold": publicThreshold,
		"public_sections":  parseSections(publicSections),
		"created_at":       createdAt,
		"total_clicks":     totalClicks,
	}, nil
}

func (s *service) listLinks(w http.ResponseWriter, r *http.Request) error {
	member, err := s.a.RequireMember(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	projects, err := app.ProjectsOf(r, s.a.DB, member)
	if err != nil {
		return err
	}
	query := linkSelect + " JOIN projects p ON p.id = l.project_id WHERE p.workspace_id = $1" +
		projects.SQL("l.project_id", 2) + " GROUP BY l.id, d.hostname ORDER BY l.created_at DESC"
	args := append([]any{member.WorkspaceID.String()}, projects.Args()...)
	rows, err := s.a.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []any{}
	for rows.Next() {
		link, err := scanLink(rows)
		if err != nil {
			return err
		}
		out = append(out, link)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	app.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (s *service) createLink(w http.ResponseWriter, r *http.Request) error {
	member, err := s.a.RequireMember(r)
	if err != nil {
		return err
	}
	var body createLink
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	ctx := r.Context()
	projectID, err := owningProject(ctx, s.a.DB, member, body.ProjectID)
	if err != nil {
		return err
	}
	if err := requireLinkHost(ctx, s.a.DB, member, body.HostID); err != nil {
		return err
	}
	if err := requireCoveredHost(ctx, s.a.DB, member.WorkspaceID, body.HostID); err != nil {
		return err
	}
	id, err := insertLink(ctx, s.a.DB, projectID, body.linkBody)
	if err != nil {
		return err
	}
	app.AuditText(ctx, s.a.DB, member, "link.created", "link", id, platform.Now())
	link, err := fetchLink(ctx, s.a.DB, member.WorkspaceID, id)
	if err != nil {
		return err
	}
	app.WriteJSON(w, http.StatusCreated, link)
	return nil
}

func insertLink(ctx context.Context, db *platform.Database, projectID platform.ID, body linkBody) (string, error) {
	id := platform.NewID().String()
	slug, destination, redirect, err := validLink(body)
	if err != nil {
		return "", err
	}
	_, err = db.ExecContext(ctx,
		"INSERT INTO insight_links (id, project_id, host_id, slug, destination, redirect_type, enabled, public_slug, public_sections, created_at) "+
			"VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)",
		id, projectID.String(), body.HostID, slug, destination, redirect, enabledOf(body.Enabled),
		"link-"+id[len(id)-8:], sectionsJSON(linkSections), nowSecs())
	return id, mapDB(err)
}

func validLink(body linkBody) (slug, destination, redirect string, err error) {
	if slug, err = fieldOf("slug")(cleanLinkSlug(body.Slug)); err != nil {
		return
	}
	if destination, err = fieldOf("destination")(cleanDestination(body.Destination)); err != nil {
		return
	}
	redirect = "temporary"
	if body.RedirectType != nil {
		redirect = *body.RedirectType
	}
	if redirect != "temporary" && redirect != "permanent" {
		err = app.Field("redirect_type", "Use temporary or permanent.")
	}
	return
}

func fetchLink(ctx context.Context, db platform.Querier, workspaceID platform.ID, id string) (obj, error) {
	link, err := scanLink(db.QueryRowContext(ctx, linkSelect+" WHERE l.id = $1 "+
		"AND l.project_id IN (SELECT id FROM projects WHERE workspace_id = $2) GROUP BY l.id, d.hostname",
		id, workspaceID.String()))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, app.NotFound()
	}
	return link, err
}

func (s *service) writeLink(w http.ResponseWriter, r *http.Request, workspaceID platform.ID, id string) error {
	link, err := fetchLink(r.Context(), s.a.DB, workspaceID, id)
	if err != nil {
		return err
	}
	app.WriteJSON(w, http.StatusOK, link)
	return nil
}

func (s *service) getLink(w http.ResponseWriter, r *http.Request) error {
	member, err := s.a.RequireMember(r)
	if err != nil {
		return err
	}
	id := r.PathValue("id")
	if err := requireLink(r.Context(), s.a.DB, member, id); err != nil {
		return err
	}
	return s.writeLink(w, r, member.WorkspaceID, id)
}

func (s *service) updateLink(w http.ResponseWriter, r *http.Request) error {
	member, err := s.a.RequireMember(r)
	if err != nil {
		return err
	}
	var body linkBody
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	ctx := r.Context()
	id := r.PathValue("id")
	if err := requireLink(ctx, s.a.DB, member, id); err != nil {
		return err
	}
	slug, destination, redirect, err := validLink(body)
	if err != nil {
		return err
	}
	var current string
	if err := s.a.DB.QueryRowContext(ctx, "SELECT host_id FROM insight_links WHERE id = $1", id).Scan(&current); err != nil {
		return err
	}
	if current != body.HostID {
		if err := requireLinkHost(ctx, s.a.DB, member, body.HostID); err != nil {
			return err
		}
		if err := requireCoveredHost(ctx, s.a.DB, member.WorkspaceID, body.HostID); err != nil {
			return err
		}
	}
	result, err := s.a.DB.ExecContext(ctx,
		"UPDATE insight_links SET host_id = $1, slug = $2, destination = $3, redirect_type = $4, enabled = $5 WHERE id = $6",
		body.HostID, slug, destination, redirect, enabledOf(body.Enabled), id)
	if err := changedOne(result, mapDB(err)); err != nil {
		return err
	}
	app.AuditText(ctx, s.a.DB, member, "link.updated", "link", id, platform.Now())
	return s.writeLink(w, r, member.WorkspaceID, id)
}

func (s *service) deleteLink(w http.ResponseWriter, r *http.Request) error {
	return s.deleteOwned(w, r, requireLink, "DELETE FROM insight_links WHERE id = $1", "link.deleted", "link")
}

func (s *service) updateLinkPublic(w http.ResponseWriter, r *http.Request) error {
	return s.updatePublic(w, r, requireLink,
		"UPDATE insight_links SET public_enabled = $1, public_slug = $2, public_threshold = $3, public_sections = $4 WHERE id = $5",
		linkSections, s.writeLink, "link.public_updated", "link")
}
