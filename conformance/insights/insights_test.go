package insights

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coollabsio/owlee/conformance/harness"
)

func TestSqliteCollectsPageviewsAndCountsShortLinkClicks(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	script := visit(s, "/data.js", "", nil).Expect(200).Text()
	if !strings.Contains(script, "/api/receive") || !strings.Contains(script, "window.owleeEvent") {
		t.Fatalf("tracker script:\n%s", script)
	}

	site := createSite(editor, "coolify.io")
	siteID, publicID := site.Str("id"), site.Str("public_id")

	receive(s, map[string]any{"site": "nope", "type": "pageview", "url": "https://coolify.io/"}, "https://coolify.io", browser).
		Problem(422, "validation_failed").Eq("fields.site", "Unknown site.")
	receive(s, map[string]any{
		"site":     publicID,
		"type":     "pageview",
		"url":      "https://coolify.io/docs?utm_source=github",
		"referrer": "https://github.com/coollabsio/coolify",
		"title":    "Docs",
		"hostname": "coolify.io",
	}, "https://coolify.io", browser).Expect(202)
	receive(s, map[string]any{"site": publicID, "type": "pageview", "url": "https://coolify.io/"}, "https://coolify.io", bot).Expect(202)

	overview := editor.Get("/api/sites/"+siteID+"/overview").Expect(200).Eq("pageviews", 1)
	if overview.Len("series") <= 1 {
		t.Fatalf("series has %d points", overview.Len("series"))
	}
	editor.Get("/api/sites/"+siteID+"/breakdown/path").Expect(200).Eq("rows.0.label", "/docs")

	host := editor.Post("/api/link-hosts", map[string]any{"hostname": "go.owlee.test", "enabled": true}).Expect(201)
	markVerified(s, host)
	link := editor.Post("/api/links", map[string]any{
		"project_id":    editor.Project,
		"host_id":       host.Str("id"),
		"slug":          "coolify",
		"destination":   "https://coolify.io",
		"redirect_type": "temporary",
	}).Expect(201)
	r := visit(s, "/go/coolify", "", nil).Expect(307)
	if got := r.Header.Get("Location"); got != "https://coolify.io" {
		t.Fatalf("Location = %q", got)
	}
	editor.Get("/api/links/"+link.Str("id")+"/overview").Expect(200).Eq("clicks", 1)
}

func TestPageviewsFilterSecretsInTheQueryAndFragment(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	site := createSite(editor, "coolify.io")
	receive(s, map[string]any{
		"site": site.Str("public_id"),
		"type": "pageview",
		"url":  "https://coolify.io/callback?page=2&reset_token=abc#access_token=xyz&state=s",
	}, "https://coolify.io", browser).Expect(202)
	for dimension, want := range map[string]string{
		"path":  "/callback#access_token=[Filtered]&state=s",
		"query": "page=2&reset_token=[Filtered]",
	} {
		editor.Get("/api/sites/"+site.Str("id")+"/breakdown/"+dimension).Expect(200).Eq("rows.0.label", want)
	}
}

// This runs on whichever database the harness was given (OWLEE_TEST_POSTGRES_URL selects Postgres).
func TestPostgresCollectsAPageviewWhenConfigured(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	domain := "pg-" + harness.RandomHex(4) + ".owlee.test"
	site := createSite(editor, domain)
	siteID := site.Str("id")
	if got := traffic(t, editor, siteID); got[0]["waiting"] != true {
		t.Fatalf("waiting = %v", got[0]["waiting"])
	}
	receive(s, map[string]any{"site": site.Str("public_id"), "type": "pageview", "url": "https://" + domain + "/ready"}, "https://"+domain, browser).Expect(202)
	editor.Get("/api/sites/"+siteID+"/overview").Expect(200).Eq("pageviews", 1)
	wantTraffic(t, traffic(t, editor, siteID), map[string]any{
		"tracker_url":   s.URL + "/data.js",
		"waiting":       false,
		"visitors_24h":  1,
		"pageviews_24h": 1,
	})
	// hook: sql the event row itself is not exposed over HTTP
	if n := count(t, s, "SELECT COUNT(*) FROM insight_events WHERE site_id = $1", siteID); n != 1 {
		t.Fatalf("insight_events rows = %d", n)
	}
}

func TestAnotherWorkspaceCannotReachInsightsById(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Editor()
	outsider := s.Editor()
	site := createSite(owner, "coolify.io").Eq("project_id", owner.Project)
	siteID := site.Str("id")
	host := owner.Post("/api/link-hosts", map[string]any{"hostname": "go.owlee.test", "site_id": siteID}).Expect(201)
	markVerified(s, host)
	hostID := host.Str("id")
	registryID := owner.Post("/api/domains", map[string]any{"domain": "owner-only.test"}).Expect(201).Str("id")
	linkBody := map[string]any{
		"project_id":  owner.Project,
		"host_id":     hostID,
		"slug":        "coolify",
		"destination": "https://coolify.io",
	}
	link := owner.Post("/api/links", linkBody).Expect(201).Eq("project_id", owner.Project)
	linkID := link.Str("id")

	siteBody := map[string]any{"name": "Stolen", "domain": "evil.test"}
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/api/sites/" + siteID, nil},
		{"GET", "/api/sites/" + siteID + "/overview", nil},
		{"GET", "/api/sites/" + siteID + "/visitors", nil},
		{"GET", "/api/sites/" + siteID + "/events/signup/properties", nil},
		{"DELETE", "/api/sites/" + siteID + "/analytics", nil},
		{"PUT", "/api/sites/" + siteID, siteBody},
		{"DELETE", "/api/sites/" + siteID, nil},
		{"GET", "/api/links/" + linkID + "/overview", nil},
		{"PUT", "/api/links/" + linkID, linkBody},
		{"DELETE", "/api/links/" + linkID, nil},
		{"DELETE", "/api/link-hosts/" + hostID, nil},
		{"PUT", "/api/link-hosts/" + hostID, map[string]any{"hostname": "go.owlee.test"}},
		{"POST", "/api/domains/" + registryID + "/verify", nil},
		{"DELETE", "/api/domains/" + registryID, nil},
	} {
		outsider.Do(c.method, c.path, c.body).Expect(404)
	}

	for _, c := range []struct {
		path string
		body any
	}{
		{"/api/links", map[string]any{"project_id": outsider.Project, "host_id": hostID, "slug": "borrowed", "destination": "https://coolify.io"}},
		{"/api/link-hosts", map[string]any{"hostname": "go.evil.test", "site_id": siteID}},
		{"/api/sites", map[string]any{"project_id": owner.Project, "name": "Docs", "domain": "evil.test"}},
	} {
		outsider.Post(c.path, c.body).Expect(404)
	}

	for _, path := range []string{"/api/sites", "/api/links", "/api/link-hosts", "/api/domains"} {
		outsider.Get(path).Expect(200).Eq("", []any{})
	}
	owner.Get("/api/sites/"+siteID).Expect(200).Eq("name", "Docs")
}

func TestProjectFilterNarrowsTheSiteList(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	blog := editor.Post("/api/projects", map[string]any{"name": "Blog", "color": "#10b981"}).Expect(201).Str("id")
	docs := createSite(editor, "coolify.io").Str("id")
	blogSite := editor.Post("/api/sites", map[string]any{"project_id": blog, "name": "Blog", "domain": "blog.coolify.io"}).Expect(201).Str("id")

	ids := func(r *harness.Response) []string {
		out := []string{}
		for i := 0; i < r.Len(""); i++ {
			out = append(out, r.Str(itoa(i)+".id"))
		}
		return out
	}
	if got := ids(editor.Get("/api/sites").Expect(200)); !harness.JSONEqual(got, []string{docs, blogSite}) {
		t.Fatalf("all sites = %v", got)
	}
	if got := ids(editor.Get("/api/sites?project=" + blog).Expect(200)); !harness.JSONEqual(got, []string{blogSite}) {
		t.Fatalf("blog sites = %v", got)
	}
	outsider := s.Editor()
	editor.Get("/api/sites?project=" + outsider.Project).Expect(404)
}

func TestAnotherWorkspaceCannotTakeAGoSlug(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Editor()
	outsider := s.Editor()
	statuses := []int{}
	for _, c := range []struct {
		client   *harness.Client
		hostname string
	}{{owner, "go.owner.test"}, {outsider, "go.outsider.test"}} {
		host := createLinkHost(c.client, c.hostname)
		markVerified(s, host)
		r := c.client.Post("/api/links", map[string]any{
			"project_id":  c.client.Project,
			"host_id":     host.Str("id"),
			"slug":        "launch",
			"destination": "https://" + c.hostname + "/launch",
		})
		statuses = append(statuses, r.Status)
	}
	if statuses[0] != 201 || statuses[1] != 409 {
		t.Fatalf("link statuses = %v, want [201 409]", statuses)
	}
	r := visit(s, "/go/launch", "", nil)
	if r.Status < 300 || r.Status > 399 || r.Header.Get("Location") != "https://go.owner.test/launch" {
		t.Fatalf("GET /go/launch = %d Location %q", r.Status, r.Header.Get("Location"))
	}
}

func TestSiteViewReportsTheTrackerUrlAndTheLastDayOfTraffic(t *testing.T) {
	t.Parallel()
	s := harness.Start(t, harness.Env("OWLEE_PUBLIC_ORIGIN", "http://owlee.example.com:8080/"))
	editor := s.Editor()
	site := createSite(editor, "coolify.io")
	siteID := site.Str("id")
	empty := map[string]any{
		"tracker_url":   "http://owlee.example.com:8080/data.js",
		"waiting":       true,
		"visitors_24h":  0,
		"pageviews_24h": 0,
	}
	wantTraffic(t, traffic(t, editor, siteID), empty)

	start := time.Now().Unix()
	pageview(t, s, site, "/")
	pageview(t, s, site, "/pricing")
	wantTraffic(t, traffic(t, editor, siteID), map[string]any{
		"tracker_url":   "http://owlee.example.com:8080/data.js",
		"waiting":       false,
		"visitors_24h":  1,
		"pageviews_24h": 2,
	})
	last := int64(editor.Get("/api/sites/" + siteID).Expect(200).Num("last_event_at"))
	if last < start || last > start+5 {
		t.Fatalf("last_event_at %d is not the time of the page view (%d)", last, start)
	}

	editor.Delete("/api/sites/" + siteID + "/analytics").Expect(204)
	wantTraffic(t, traffic(t, editor, siteID), empty)
}

func TestAPastedUrlIsNotStoredAsADomain(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	for _, domain := range []string{"https://coolify.io/blog", "coolify.io/blog"} {
		editor.Post("/api/sites", map[string]any{"project_id": editor.Project, "name": "Docs", "domain": domain}).
			Problem(422, "validation_failed")
	}
	createSite(editor, "WWW.Coolify.io:443").Eq("domain", "www.coolify.io")
}

func TestMembersCanReadASiteButNotChangeIt(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	member := s.Member(editor)
	site := createSite(editor, "coolify.io")
	siteID := site.Str("id")
	pageview(t, s, site, "/")
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"PUT", "/api/sites/" + siteID, map[string]any{"name": "Renamed", "domain": "coolify.io"}},
		{"DELETE", "/api/sites/" + siteID + "/analytics", nil},
		{"DELETE", "/api/sites/" + siteID, nil},
		{"PUT", "/api/sites/" + siteID + "/quota", map[string]any{"daily_quota": 5}},
		{"PUT", "/api/sites/" + siteID + "/public", map[string]any{"enabled": true, "slug": site.Str("public_slug"), "threshold": 0, "sections": []any{}}},
	} {
		member.Do(c.method, c.path, c.body).Problem(403, "forbidden")
	}
	if got := traffic(t, member, siteID)[0]["pageviews_24h"]; !harness.JSONEqual(got, 1) {
		t.Fatalf("pageviews_24h = %v; the member's reset landed", got)
	}
	member.Get("/api/sites/"+siteID).Expect(200).
		Eq("name", "Docs").Eq("daily_quota", 1000000).Eq("public_enabled", false)
}

func TestALinkDestinationWithAControlCharacterIsRefused(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	link := createLink(editor, "go.brand.test", "launch")
	existing := "/api/links/" + link.Str("id")
	for _, control := range []rune{0, '\t', '\n', '\r', 0x1b, 0x1f, 0x7f, 0x80, 0x9f} {
		message := "Destination cannot contain a control character."
		if control == '\n' || control == '\r' {
			message = "Destination cannot contain a line break."
		}
		for _, c := range []struct{ method, path, slug string }{
			{"POST", "/api/links", "other"},
			{"PUT", existing, "launch"},
		} {
			editor.Do(c.method, c.path, map[string]any{
				"project_id":  editor.Project,
				"host_id":     link.Str("host_id"),
				"slug":        c.slug,
				"destination": "https://example.org/a" + string(control) + "b",
			}).Expect(422).Eq("fields", map[string]any{"destination": message})
		}
	}
	editor.Get(existing).Expect(200).Eq("destination", "https://example.org/landing")
}

func TestRequestsFromAnotherOriginDoNotUseTheSiteBucket(t *testing.T) {
	t.Parallel()
	s := harness.Start(t,
		harness.Env("OWLEE_ANALYTICS_RATE_SITE_PER_MIN", "1"),
		harness.Env("OWLEE_ANALYTICS_RATE_SITE_BURST", "2"),
	)
	editor := s.Editor()
	site := createSite(editor, "coolify.io")
	hit := func(origin string) *harness.Response {
		return receive(s, map[string]any{"site": site.Str("public_id"), "type": "pageview", "url": origin + "/"}, origin, browser)
	}
	for i := 0; i < 5; i++ {
		hit("https://attacker.test").Problem(403, "forbidden")
	}
	hit("https://coolify.io").Expect(202)
	hit("https://coolify.io").Expect(202)
	hit("https://coolify.io").Expect(429)
}

func TestClicksPastTheLimitRedirectWithoutBeingCounted(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	link := createLink(editor, "go.limit.test", "launch")
	for i := 0; i < 12; i++ {
		r := visit(s, "/go/launch", "", nil).Expect(307)
		if got := r.Header.Get("Location"); got != "https://example.org/landing" {
			t.Fatalf("Location = %q", got)
		}
	}
	r := visit(s, "/launch", "go.limit.test", nil).Expect(307)
	if got := r.Header.Get("Location"); got != "https://example.org/landing" {
		t.Fatalf("Location = %q", got)
	}
	editor.Get("/api/links/"+link.Str("id")).Expect(200).Eq("total_clicks", 10)
}

func TestValuesPastTheDailyCapAreCountedAsOther(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	site := createSite(editor, "coolify.io")
	link := createLink(editor, "go.cap.test", "launch")
	now := time.Now().Unix()
	day := now - now%86400
	// hook: sql fill today's distinct-value cap without 1000 real visits
	tx, err := s.DB().Begin()
	if err != nil {
		t.Fatal(err)
	}
	for _, fill := range []struct{ table, ownerColumn, owner, dimension string }{
		{"insight_dimension_daily", "site_id", site.Str("id"), "path"},
		{"insight_link_dimension_daily", "link_id", link.Str("id"), "referrer"},
	} {
		query := fmt.Sprintf("INSERT INTO %s (%s, day, dimension, value, count) VALUES ($1, $2, $3, $4, 1)", fill.table, fill.ownerColumn)
		for i := 0; i < 1000; i++ {
			if _, err := tx.Exec(query, fill.owner, day, fill.dimension, fmt.Sprintf("/p%d", i)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	pageview(t, s, site, "/p7")
	pageview(t, s, site, "/new-one")
	pageview(t, s, site, "/new-two")
	for _, referrer := range []string{"https://one.test/", "https://two.test/"} {
		visit(s, "/go/launch", "", map[string]string{"Referer": referrer}).Expect(307)
	}

	// hook: sql the cap is per stored row; breakdowns do not show the row count
	counts := func(table, dimension string) string {
		rows, err := s.DB().Query(fmt.Sprintf(
			"SELECT value, count FROM %s WHERE dimension = $1 AND (count > 1 OR value NOT LIKE '/p%%') ORDER BY value", table), dimension)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var value string
			var n int
			if err := rows.Scan(&value, &n); err != nil {
				t.Fatal(err)
			}
			out = append(out, fmt.Sprintf("%s=%d", value, n))
		}
		total := count(t, s, fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE dimension = $1", table), dimension)
		return fmt.Sprintf("%v total=%d", out, total)
	}
	if got := counts("insight_dimension_daily", "path"); got != "[(other)=2 /p7=2] total=1001" {
		t.Fatalf("site paths: %s", got)
	}
	if got := counts("insight_link_dimension_daily", "referrer"); got != "[(other)=2] total=1001" {
		t.Fatalf("link referrers: %s", got)
	}
}

func TestPublicStatsAreLimitedPerClient(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	site := createSite(editor, "coolify.io")
	editor.Put("/api/sites/"+site.Str("id")+"/public", map[string]any{"enabled": true, "slug": "open-stats", "threshold": 0, "sections": []any{}}).Expect(200)
	// The bucket holds 60 and refills one per second, so a slow loop earns one
	// extra answer per elapsed second.
	began := time.Now()
	allowed := 0
	for visit(s, "/api/public/sites/open-stats/overview", "", nil).Status == 200 {
		allowed++
		if allowed > 200 {
			t.Fatal("public stats were never limited")
		}
	}
	visit(s, "/api/public/sites/open-stats/overview", "", nil).Expect(429)
	if most := 60 + int(time.Since(began).Seconds()) + 1; allowed < 60 || allowed > most {
		t.Fatalf("%d answers before 429, want 60 to %d", allowed, most)
	}
}

// productionApp runs in production with its own public hostname, so domains
// must verify before they collect or redirect.
func productionApp(t *testing.T) *harness.Server {
	return harness.Start(t, harness.Production(), harness.Env("OWLEE_PUBLIC_ORIGIN", "http://owlee.example.com"))
}

func receiveFrom(s *harness.Server, publicID, host string) int {
	origin := "https://" + host
	return receive(s, map[string]any{"site": publicID, "type": "pageview", "url": origin + "/"}, origin, browser).Status
}

func redirected(r *harness.Response) bool { return r.Status >= 300 && r.Status < 400 }

func TestOneVerifiedDomainCoversItsSitesAndLinkHosts(t *testing.T) {
	t.Parallel()
	s := productionApp(t)
	editor := s.Editor()
	editor.Post("/api/link-hosts", map[string]any{"hostname": "Owlee.Example.com"}).Expect(422)

	site := createSite(editor, "www.brand.test").Eq("verified", false).Eq("ingest_open", false).Missing("verify_name")
	siteID, publicID := site.Str("id"), site.Str("public_id")
	host := createLinkHost(editor, "go.brand.test").Eq("verified", false).Eq("redirect_open", false).Missing("verify_value")
	hostID := host.Str("id")
	stranger := createLinkHost(editor, "notbrand.test")
	if got := receiveFrom(s, publicID, "www.brand.test"); got != 403 {
		t.Fatalf("unverified site: status %d", got)
	}

	linkBody := func(slug string) map[string]any {
		return map[string]any{
			"project_id":  editor.Project,
			"host_id":     hostID,
			"slug":        slug,
			"destination": "https://example.org/landing",
		}
	}
	if r := editor.Post("/api/links", linkBody("launch")).Expect(422); !strings.Contains(r.Text(), "host_id") {
		t.Fatalf("link on an unverified host: %s", r.Text())
	}

	domain := editor.Post("/api/domains", map[string]any{"domain": "Brand.test"}).Expect(201).
		Eq("domain", "brand.test").
		Eq("verified", false).
		Eq("verify_name", "_owlee-verify.brand.test")
	editor.Post("/api/domains", map[string]any{"domain": "brand.test"}).Expect(409)
	if r := editor.Post("/api/domains", map[string]any{"domain": "not a host"}).Expect(422); !strings.Contains(r.Text(), "domain") {
		t.Fatalf("bad domain: %s", r.Text())
	}

	domainID := domain.Str("id")
	editor.Post("/api/domains/"+domainID+"/verify", nil).Expect(400)
	// hook: sql the TXT lookup uses the system resolver, which a test cannot answer
	s.Exec("UPDATE domains SET verified = 1, verified_at = $1 WHERE id = $2", time.Now().Unix(), domainID)
	row := listed(t, editor, "/api/domains", "id", domainID)
	if harness.At(row, "verified") != true {
		t.Fatalf("domain = %s", harness.Show(row))
	}
	// notbrand.test is not under brand.test.
	if got, want := harness.At(row, "sites"), []any{map[string]any{"id": siteID, "name": "Docs", "domain": "www.brand.test"}}; !harness.JSONEqual(got, want) {
		t.Fatalf("sites = %s", harness.Show(got))
	}
	if got, want := harness.At(row, "link_hosts"), []any{map[string]any{"id": hostID, "hostname": "go.brand.test"}}; !harness.JSONEqual(got, want) {
		t.Fatalf("link_hosts = %s", harness.Show(got))
	}

	editor.Get("/api/sites/"+siteID).Expect(200).Eq("verified", true).Eq("ingest_open", true)
	for name, verified := range map[string]bool{"go.brand.test": true, "notbrand.test": false} {
		row := listed(t, editor, "/api/link-hosts", "hostname", name)
		if harness.At(row, "verified") != verified || harness.At(row, "redirect_open") != verified {
			t.Fatalf("link host %s = %s", name, harness.Show(row))
		}
	}
	if got := receiveFrom(s, publicID, "www.brand.test"); got != 202 {
		t.Fatalf("verified site: status %d", got)
	}

	editor.Post("/api/links", linkBody("launch")).Expect(201).Eq("host_id", hostID)
	editor.Post("/api/links", map[string]any{
		"project_id":  editor.Project,
		"host_id":     stranger.Str("id"),
		"slug":        "other",
		"destination": "https://example.org/landing",
	}).Expect(422)
	for _, slug := range []string{"api", "login/now"} {
		editor.Post("/api/links", linkBody(slug)).Expect(422)
	}
	r := visit(s, "/launch", "go.brand.test", nil).Expect(307)
	if got := r.Header.Get("Location"); got != "https://example.org/landing" {
		t.Fatalf("Location = %q", got)
	}

	// hook: sql stands in for the periodic re-check clearing the flag
	s.Exec("UPDATE domains SET verified = 0, verified_at = NULL WHERE id = $1", domainID)
	if r := visit(s, "/launch", "go.brand.test", nil); redirected(r) || r.Header.Get("Location") != "" {
		t.Fatalf("unverified host redirected: %d Location %q", r.Status, r.Header.Get("Location"))
	}

	// hook: sql the TXT lookup uses the system resolver, which a test cannot answer
	s.Exec("UPDATE domains SET verified = 1, verified_at = $1 WHERE id = $2", time.Now().Unix(), domainID)
	visit(s, "/launch", "go.brand.test", nil).Expect(307)

	editor.Delete("/api/domains/" + domainID).Expect(204)
	left := editor.Get("/api/domains").Expect(200)
	for i := 0; i < left.Len(""); i++ {
		if left.At(itoa(i)+".domain") == "brand.test" || left.At(itoa(i)+".verified") != false {
			t.Fatalf("domains after delete: %s", left.Text())
		}
	}
	editor.Get("/api/sites/"+siteID).Expect(200).Eq("verified", false).Eq("ingest_open", false)
	hosts := editor.Get("/api/link-hosts").Expect(200)
	for i := 0; i < hosts.Len(""); i++ {
		if hosts.At(itoa(i)+".verified") != false {
			t.Fatalf("link hosts after delete: %s", hosts.Text())
		}
	}
	if got := receiveFrom(s, publicID, "www.brand.test"); got != 403 {
		t.Fatalf("site after delete: status %d", got)
	}
	if r := visit(s, "/launch", "go.brand.test", nil); redirected(r) {
		t.Fatalf("host after delete redirected: %d", r.Status)
	}
}

func TestAVerifiedDomainDoesNotCoverAnotherWorkspace(t *testing.T) {
	t.Parallel()
	s := productionApp(t)
	owner := s.Editor()
	outsider := s.Editor()
	domain := owner.Post("/api/domains", map[string]any{"domain": "brand.test"}).Expect(201)
	// hook: sql the TXT lookup uses the system resolver, which a test cannot answer
	s.Exec("UPDATE domains SET verified = 1, verified_at = $1 WHERE id = $2", time.Now().Unix(), domain.Str("id"))
	owner.Get("/api/domains").Expect(200).Eq("0.domain", "brand.test").Eq("0.verified", true)

	theirs := createLinkHost(outsider, "go.brand.test").Eq("verified", false)
	site := createSite(outsider, "www.brand.test").Eq("verified", false)
	if got := receiveFrom(s, site.Str("public_id"), "www.brand.test"); got != 403 {
		t.Fatalf("outsider site: status %d", got)
	}
	outsider.Post("/api/links", map[string]any{
		"project_id":  outsider.Project,
		"host_id":     theirs.Str("id"),
		"slug":        "launch",
		"destination": "https://example.org/landing",
	}).Expect(422)
	domains := outsider.Get("/api/domains").Expect(200)
	for i := 0; i < domains.Len(""); i++ {
		if domains.At(itoa(i)+".verified") != false {
			t.Fatalf("outsider domains: %s", domains.Text())
		}
	}

	// Each workspace claims its own copy.
	own := outsider.Post("/api/domains", map[string]any{"domain": "brand.test"}).Expect(201).Eq("verified", false)
	if own.Str("verify_value") == domain.Str("verify_value") {
		t.Fatalf("both workspaces got verify_value %q", own.Str("verify_value"))
	}
}

// An unverified host of another workspace does not keep a hostname from the
// workspace that verified its domain. The squatter's host keeps its links, is
// disabled, and gets a placeholder hostname.
func TestAVerifiedDomainTakesALinkHostnameFromAnUnverifiedHolder(t *testing.T) {
	t.Parallel()
	s := productionApp(t)
	owner := s.Editor()
	squatter := s.Editor()
	squatted := createLink(squatter, "go.brand.test", "launch")
	squatterHost := squatted.Str("host_id")
	// hook: sql the TXT lookup uses the system resolver, which a test cannot answer
	s.Exec("UPDATE domains SET verified = 0")

	// Without a verified domain the owner cannot take it.
	owner.Post("/api/link-hosts", map[string]any{"hostname": "go.brand.test"}).Expect(409)
	domain := owner.Post("/api/domains", map[string]any{"domain": "brand.test"}).Expect(201).Str("id")
	// hook: sql the TXT lookup uses the system resolver, which a test cannot answer
	s.Exec("UPDATE domains SET verified = 1 WHERE id = $1", domain)

	host := createLinkHost(owner, "go.brand.test").Eq("verified", true)
	owner.Post("/api/links", map[string]any{
		"project_id": owner.Project, "host_id": host.Str("id"), "slug": "spring", "destination": "https://brand.test/spring",
	}).Expect(201)
	if r := visit(s, "/spring", "go.brand.test", nil); !redirected(r) || r.Header.Get("Location") != "https://brand.test/spring" {
		t.Fatalf("GET go.brand.test/spring = %d Location %q", r.Status, r.Header.Get("Location"))
	}
	released := squatter.Get("/api/link-hosts").Expect(200)
	released.Eq("0.id", squatterHost).Eq("0.hostname", squatterHost+".released.invalid").Eq("0.enabled", false)
	squatter.Get("/api/links/"+squatted.Str("id")).Expect(200).Eq("host_id", squatterHost)

	// A holder with a verified domain keeps the hostname, also against a workspace that verified it too.
	// hook: sql the squatter verifies brand.test too
	s.Exec("UPDATE domains SET verified = 1")
	squatter.Put("/api/link-hosts/"+squatterHost, map[string]any{"hostname": "go.brand.test"}).Expect(409)
	owner.Get("/api/link-hosts").Expect(200).Eq("0.hostname", "go.brand.test")
}

func TestSqliteAcceptsConcurrentPageviews(t *testing.T) {
	t.Parallel()
	s := harness.Start(t,
		harness.Env("OWLEE_ANALYTICS_RATE_SITE_BURST", "1000"),
		harness.Env("OWLEE_ANALYTICS_RATE_IP_BURST", "1000"),
	)
	editor := s.Editor()
	site := createSite(editor, "coolify.io")
	publicID := site.Str("public_id")
	statuses := make([]int, 64)
	var wg sync.WaitGroup
	for i := range statuses {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			body := map[string]any{"site": publicID, "type": "pageview", "url": fmt.Sprintf("https://coolify.io/%d", i)}
			statuses[i] = receive(s, body, "https://coolify.io", fmt.Sprintf("%s Visitor/%d", browser, i)).Status
		}(i)
	}
	wg.Wait()
	for i, status := range statuses {
		if status != 202 {
			t.Fatalf("event %d: status %d; all: %v", i, status, statuses)
		}
	}
	editor.Get("/api/sites/"+site.Str("id")+"/overview").Expect(200).Eq("pageviews", 64).Eq("visitors", 64)
}

func TestSavingASiteOrLinkHostAddsItsDomainOnce(t *testing.T) {
	t.Parallel()
	s := productionApp(t)
	editor := s.Editor()
	domains := func() []any {
		list := editor.Get("/api/domains").Expect(200)
		out := []any{}
		for i := 0; i < list.Len(""); i++ {
			out = append(out, []any{list.At(itoa(i) + ".domain"), list.At(itoa(i) + ".verified")})
		}
		return out
	}

	createSite(editor, "asd.test")
	if got := domains(); !harness.JSONEqual(got, []any{[]any{"asd.test", false}}) {
		t.Fatalf("domains = %s", harness.Show(got))
	}

	createSite(editor, "www.asd.test")
	createLinkHost(editor, "go.asd.test")
	createLinkHost(editor, "go.other.test")
	if got, want := domains(), []any{[]any{"asd.test", false}, []any{"go.other.test", false}}; !harness.JSONEqual(got, want) {
		t.Fatalf("domains = %s", harness.Show(got))
	}
}
