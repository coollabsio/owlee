package insights

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/coollabsio/owlee/internal/accounts"
	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/quota"
	"github.com/coollabsio/owlee/internal/scrub"
)

//go:embed tracker.js
var trackerScript string

func withCORS(w http.ResponseWriter) {
	header := w.Header()
	header.Set("Access-Control-Allow-Origin", "*")
	header.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	header.Set("Access-Control-Allow-Headers", "content-type")
	header.Set("Access-Control-Max-Age", "86400")
}

func preflight(w http.ResponseWriter, _ *http.Request) error {
	withCORS(w)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func script(w http.ResponseWriter, _ *http.Request) error {
	withCORS(w)
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.Header().Set("Content-Length", strconv.Itoa(len(trackerScript)))
	w.WriteHeader(http.StatusOK)
	io.WriteString(w, trackerScript)
	return nil
}

const payloadTooLarge = `{"code":"payload_too_large","detail":"Event is larger than the configured limit.","status":413,"title":"Payload too large","type":"https://owlee.io/problems/payload-too-large"}`

func writeTooLarge(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusRequestEntityTooLarge)
	io.WriteString(w, payloadTooLarge)
	return nil
}

// HeaderText is the first value of a header when it is visible ASCII or tab,
// and nil otherwise.
func HeaderText(headers http.Header, name string) *string {
	values := headers.Values(name)
	if len(values) == 0 || !visibleASCII(values[0]) {
		return nil
	}
	return &values[0]
}

func userAgentOf(headers http.Header) string {
	if ua := HeaderText(headers, "User-Agent"); ua != nil {
		return *ua
	}
	return ""
}

func invalidBody() error { return app.Field("body", "Event JSON is invalid.") }

// readIngestBody answers a refused body itself and reports whether it did.
func readIngestBody(w http.ResponseWriter, r *http.Request, max int) ([]byte, bool, error) {
	body, err := app.ReadIngestBody(r, max)
	if errors.Is(err, app.ErrBodyTooLarge) {
		return nil, true, writeTooLarge(w)
	}
	if err != nil {
		return nil, true, invalidBody()
	}
	return body, false, nil
}

// The CORS headers go on every answer, also the errors the router writes.
func (s *service) receive(w http.ResponseWriter, r *http.Request) error {
	withCORS(w)
	client := app.ClientOf(s.a.Config, r)
	body, refused, err := readIngestBody(w, r, s.a.Config.Ingest.AnalyticsMaxBodyBytes)
	if refused {
		return err
	}
	payload, err := parsePayload(body)
	if err != nil {
		return invalidBody()
	}
	if decision := s.a.Limits.AnalyticsIP.Check("analytics-ip:" + client.LimitKey); !decision.Allowed {
		return app.Limited(decision.RetryAfterSecs)
	}
	if err := s.acceptEvent(r.Context(), r.Header, client, payload); err != nil {
		return err
	}
	w.WriteHeader(http.StatusAccepted)
	return nil
}

func validEventType(kind string) bool {
	if kind == "" || len(kind) > 64 {
		return false
	}
	for _, c := range kind {
		if !(isASCIIAlphanumeric(c) || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func (s *service) acceptEvent(ctx context.Context, headers http.Header, client app.Client, payload eventPayload) error {
	if !validEventType(payload.kind) {
		return app.Field("type", "Invalid event type.")
	}
	site, err := s.findIntakeSite(ctx, payload.site)
	if err != nil {
		return err
	}
	if site == nil {
		return app.Field("site", "Unknown site.")
	}
	if err := s.admit(ctx, site, headers); err != nil {
		return err
	}
	return s.store(ctx, site, headers, client, payload, sdkPlatform{}, nowSecs())
}

// sdkPlatform is the OS and device type that a native or server SDK reports.
// They replace the ones from the user agent, which does not describe the device.
// description, built from a native SDK's device properties, replaces the user
// agent in the visitor hash.
type sdkPlatform struct{ os, device, description *string }

// intakeSite is the site that an event names with its public id.
type intakeSite struct {
	id, domain, workspaceID string
	dailyQuota              *int64
	acceptWithoutOrigin     bool
	// The error app that takes the site's `$exception` events, or nil.
	posthogErrorAppID *string
	// Whether that app stores replays.
	posthogReplays bool
}

func (s *service) findIntakeSite(ctx context.Context, publicID string) (*intakeSite, error) {
	var site intakeSite
	var withoutOrigin int64
	var replays sql.NullInt64
	err := s.a.DB.QueryRowContext(ctx,
		"SELECT s.id, s.domain, s.daily_quota, s.accept_without_origin, p.workspace_id, "+
			// Only an app of the site's workspace, whatever the column holds.
			"(SELECT a.id FROM error_apps a JOIN projects ap ON ap.id = a.project_id "+
			"WHERE a.id = s.posthog_error_app_id AND ap.workspace_id = p.workspace_id), "+
			"(SELECT a.replays_enabled FROM error_apps a JOIN projects ap ON ap.id = a.project_id "+
			"WHERE a.id = s.posthog_error_app_id AND ap.workspace_id = p.workspace_id) "+
			"FROM insight_sites s JOIN projects p ON p.id = s.project_id WHERE s.public_id = $1",
		publicID).Scan(&site.id, &site.domain, &site.dailyQuota, &withoutOrigin, &site.workspaceID, &site.posthogErrorAppID, &replays)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	site.acceptWithoutOrigin = withoutOrigin != 0
	site.posthogReplays = replays.Int64 != 0
	return &site, nil
}

// admit checks the origin and the domain verification, once for each
// request. A request without Origin and Referer passes only when the site
// accepts events from apps and servers.
func (s *service) admit(ctx context.Context, site *intakeSite, headers http.Header) error {
	intake := s.a.AnalyticsIntake
	origin, referer := HeaderText(headers, "Origin"), HeaderText(headers, "Referer")
	_, hasHost := RequestHost(origin, referer)
	if !site.acceptWithoutOrigin || hasHost {
		allowed, err := allowedHosts(ctx, s.a.DB, site.id, site.domain)
		if err != nil {
			return err
		}
		if !originAllowed(origin, referer, allowed, s.a.Config.Environment == platform.Development) {
			intake.Dropped(site.id, app.DropOriginNotAllowed)
			return app.Forbidden("Origin is not allowed for this site.")
		}
	}
	if !s.development() {
		covered, err := accounts.Covered(ctx, s.a.DB, site.workspaceID, site.domain)
		if err != nil {
			return err
		}
		if !covered {
			intake.Dropped(site.id, app.DropUnverifiedDomain)
			return app.Forbidden("Verify this domain before it can collect analytics.")
		}
	}
	return nil
}

// store stores one event that admit let in, at the unix time at.
func (s *service) store(ctx context.Context, site *intakeSite, headers http.Header, client app.Client, payload eventPayload, sdk sdkPlatform, at int64) error {
	event, err := s.prepare(ctx, site, headers, client, payload, sdk, at)
	if err != nil || event == nil {
		return err
	}
	return s.storeEvents(ctx, site, []incoming{*event})[0]
}

// storeEvents stores the events of one request in order, in one write
// transaction, and returns the error of each. An event that fails does not
// stop the ones after it.
func (s *service) storeEvents(ctx context.Context, site *intakeSite, events []incoming) []error {
	results, err := recordAll(ctx, s.a.DB, site, events)
	return s.outcomes(site, len(events), results, err)
}

// outcomes counts what recordAll or recordFlagCalls did with each of count
// items in the site's intake, and returns the error of each.
func (s *service) outcomes(site *intakeSite, count int, results []recorded, err error) []error {
	intake := s.a.AnalyticsIntake
	errs := make([]error, count)
	for index := range count {
		switch {
		case err != nil:
			errs[index] = err
			intake.Dropped(site.id, app.DropStorageFailed)
		case errors.Is(results[index].err, errQuotaUsedUp):
			errs[index] = app.Limited(quota.SecsUntilUTCMidnight())
			intake.Dropped(site.id, app.DropDailyQuota)
		case results[index].err != nil:
			errs[index] = results[index].err
			intake.Dropped(site.id, app.DropStorageFailed)
		// A repeated PostHog event is accepted, as it was stored before.
		case results[index].stored:
			intake.Stored(site.id)
		}
	}
	return errs
}

// keep takes a token of the site's bucket for one event that admit let in.
// It is false for a bot's event, which is accepted and not stored, and with
// an error when the bucket is empty.
func (s *service) keep(site *intakeSite, headers http.Header) (bool, error) {
	// After the origin and verification checks, so traffic from other web
	// pages cannot use up the site's bucket. A script can still forge Origin.
	if decision := s.a.Limits.AnalyticsSite.Check("analytics-site:" + site.id); !decision.Allowed {
		s.a.AnalyticsIntake.Dropped(site.id, app.DropSourceRateLimit)
		return false, app.Limited(decision.RetryAfterSecs)
	}
	ua := userAgentOf(headers)
	return ua != "" && !isBot(ua), nil
}

// prepare builds the row of one event that admit let in, at the unix time at.
// The visitor hash takes the month of the receive time, as older salts are
// deleted. A bot's event is accepted and not stored: prepare returns nil.
func (s *service) prepare(ctx context.Context, site *intakeSite, headers http.Header, client app.Client, payload eventPayload, sdk sdkPlatform, at int64) (*incoming, error) {
	db := s.a.DB
	siteID := site.id
	if keep, err := s.keep(site, headers); !keep {
		return nil, err
	}
	ua := userAgentOf(headers)
	performance := payload.kind == "performance"
	event := incoming{siteID: &siteID, eventType: payload.kind}
	if payload.url != nil {
		if page, ok := parsePage(*payload.url); ok {
			path := scrubPath(page.path)
			event.pathname = &path
			if page.query != nil {
				query := scrub.Query(*page.query)
				event.urlQuery = &query
			}
			event.utm = page.utm
		}
	}
	if payload.referrer != nil {
		if host, ok := referrerDomain(*payload.referrer); ok && !sameSite(host, site.domain) {
			event.referrer = &host
		}
	}
	if performance && payload.vitals != nil {
		event.vitals = cleanVitals(*payload.vitals)
	}
	if !performance && payload.data != nil {
		event.data = flatten(payload.data)
		if metadata := jsonString(payload.data); len(metadata) <= 4096 {
			event.metadata = &metadata
		}
	}
	now := nowSecs()
	salt, err := saltOf(s.a).forTime(ctx, db, now)
	if err != nil {
		return nil, err
	}
	where := locate(geoOf(s.a).reader, headers, client.Hops, client.IP, s.a.Config.Ingest.AnalyticsGeo)
	browser, os, device := ParseUserAgent(ua)
	hashed := ua
	if sdk.description != nil {
		hashed = *sdk.description
	}
	session := sessionID(salt, siteID, client.IP, hashed, now)
	event.timestamp, event.sessionID, event.uuid = at, &session, payload.uuid
	event.title = clippedNonEmpty(payload.title, strings.TrimSpace, 500)
	event.hostname = clippedNonEmpty(payload.hostname, strings.ToLower, 100)
	event.screen = clippedNonEmpty(payload.screen, nil, 11)
	event.language = clippedNonEmpty(payload.language, nil, 35)
	event.country, event.region, event.city = where.country, where.region, where.city
	event.browser, event.os, event.device = &browser, &os, &device
	if sdk.os != nil {
		event.os = sdk.os
	}
	if sdk.device != nil {
		event.device = sdk.device
	}
	return &event, nil
}

func clippedNonEmpty(value *string, transform func(string) string, max int) *string {
	if value == nil {
		return nil
	}
	text := *value
	if transform != nil {
		text = transform(text)
	}
	return nonEmpty(clip(text, max))
}

// scrubPath filters the URL fragment too, where OAuth puts `access_token=`.
func scrubPath(path string) string {
	if before, fragment, ok := strings.Cut(path, "#"); ok {
		return before + "#" + scrub.Query(fragment)
	}
	return path
}

func allowedHosts(ctx context.Context, db platform.Querier, siteID, domain string) ([]string, error) {
	hosts := []string{domain}
	err := eachRow(ctx, db, func(rows *sql.Rows) error {
		var hostname string
		if err := rows.Scan(&hostname); err != nil {
			return err
		}
		if !contains(hosts, hostname) {
			hosts = append(hosts, hostname)
		}
		return nil
	}, "SELECT hostname FROM insight_link_hosts WHERE site_id = $1 AND enabled = 1", siteID)
	return hosts, err
}

// shortLink serves /go/{slug} only on the server's own host. Slugs are unique
// across workspaces, so on another workspace's link host or status page it
// would redirect that hostname to any workspace's destination.
func (s *service) shortLink(w http.ResponseWriter, r *http.Request) error {
	host, _ := accounts.CleanHost(hostHeader(r))
	if own, ok := accounts.OriginHost(s.a.Config.PublicOrigin); !ok || own != host {
		w.WriteHeader(http.StatusNotFound)
		return nil
	}
	s.resolveSlug(w, r, nil, strings.Trim(r.PathValue("slug"), "/"))
	return nil
}

// hostRedirect serves a short link on a custom hostname. It reports whether it wrote the response.
func (s *service) hostRedirect(w http.ResponseWriter, r *http.Request) bool {
	host, message := accounts.CleanHost(hostHeader(r))
	if message != "" {
		return false
	}
	if own, ok := accounts.OriginHost(s.a.Config.PublicOrigin); ok && own == host {
		return false
	}
	var workspaceID string
	err := s.a.DB.QueryRowContext(r.Context(),
		"SELECT workspace_id FROM insight_link_hosts WHERE hostname = $1 AND enabled = 1", host).Scan(&workspaceID)
	if err != nil {
		return false
	}
	// Development serves an unverified hostname, the same rule as for sites.
	if !s.development() {
		covered, err := accounts.Covered(r.Context(), s.a.DB, workspaceID, host)
		if err != nil || !covered {
			return false
		}
	}
	s.resolveSlug(w, r, &host, strings.Trim(r.URL.EscapedPath(), "/"))
	return true
}

// hostHeader is the Host header. Go moves it from r.Header to r.Host.
func hostHeader(r *http.Request) string {
	if !visibleASCII(r.Host) {
		return ""
	}
	return r.Host
}

func (s *service) resolveSlug(w http.ResponseWriter, r *http.Request, host *string, slug string) {
	// A slug is stored as cleanSlug returns it, in lowercase.
	slug, message := cleanSlug(slug)
	if message != "" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	ctx := r.Context()
	type target struct{ id, destination, kind string }
	var targets []target
	scan := func(rows *sql.Rows) error {
		var t target
		if err := rows.Scan(&t.id, &t.destination, &t.kind); err != nil {
			return err
		}
		targets = append(targets, t)
		return nil
	}
	var err error
	if host != nil {
		err = eachRow(ctx, s.a.DB, scan,
			"SELECT l.id, l.destination, l.redirect_type FROM insight_links l "+
				"JOIN insight_link_hosts d ON d.id = l.host_id "+
				"WHERE d.hostname = $1 AND l.slug = $2 AND d.enabled = 1 AND l.enabled = 1", *host, slug)
	} else {
		err = eachRow(ctx, s.a.DB, scan,
			"SELECT l.id, l.destination, l.redirect_type FROM insight_links l "+
				"JOIN insight_link_hosts d ON d.id = l.host_id "+
				"WHERE l.slug = $1 AND d.enabled = 1 AND l.enabled = 1", slug)
	}
	if err != nil {
		slog.Error("link lookup failed", "error", err)
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	if len(targets) != 1 {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	link := targets[0]
	client := app.ClientOf(s.a.Config, r)
	ua := userAgentOf(r.Header)
	if r.Method != http.MethodHead && ua != "" && !isBot(ua) &&
		s.a.Limits.InsightsLinkClicks.Check("link-click:"+client.LimitKey).Allowed {
		if err := s.recordClick(ctx, r.Header, client, link.id, ua); err != nil {
			slog.Warn("click was not recorded", "error", err)
		}
	}
	redirectTo(w, link.destination, link.kind == "permanent")
}

func (s *service) recordClick(ctx context.Context, headers http.Header, client app.Client, linkID, ua string) error {
	browser, os, device := ParseUserAgent(ua)
	now := nowSecs()
	where := locate(geoOf(s.a).reader, headers, client.Hops, client.IP, s.a.Config.Ingest.AnalyticsGeo)
	salt, err := saltOf(s.a).forTime(ctx, s.a.DB, now)
	if err != nil {
		return err
	}
	session := sessionID(salt, linkID, client.IP, ua, now)
	click := incoming{
		linkID: &linkID, timestamp: now, eventType: "click", sessionID: &session,
		country: where.country, region: where.region, city: where.city,
		browser: &browser, os: &os, device: &device,
	}
	if referer := HeaderText(headers, "Referer"); referer != nil {
		if host, ok := referrerDomain(*referer); ok {
			click.referrer = &host
		}
	}
	_, err = record(ctx, s.a.DB, click)
	return err
}

func redirectTo(w http.ResponseWriter, destination string, permanent bool) {
	for i := 0; i < len(destination); i++ {
		if c := destination[i]; c != '\t' && (c < 0x20 || c == 0x7f) {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
	}
	status := http.StatusTemporaryRedirect
	if permanent {
		status = http.StatusPermanentRedirect
	}
	w.Header().Set("Location", destination)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
}
