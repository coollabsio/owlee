package insights_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coollabsio/owlee/internal/accounts"
	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/apptest"
	"github.com/coollabsio/owlee/internal/insights"
	"github.com/coollabsio/owlee/internal/platform"
)

const (
	browser = "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_5) AppleWebKit/537.36 Chrome/128.0.0.0 Safari/537.36"
	bot     = "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)"
)

type response struct {
	status int
	body   string
	header http.Header
}

func (r response) json(t *testing.T) any {
	t.Helper()
	var value any
	if err := json.Unmarshal([]byte(r.body), &value); err != nil {
		t.Fatalf("%d %q: %v", r.status, r.body, err)
	}
	return value
}

func (r response) object(t *testing.T) map[string]any {
	t.Helper()
	object, ok := r.json(t).(map[string]any)
	if !ok {
		t.Fatalf("not an object: %s", r.body)
	}
	return object
}

// call sends a request with the browser user agent and an Origin taken from
// a `url` in the body.
func call(t *testing.T, env *apptest.Env, session *apptest.Session, method, path string, body any, headers ...string) response {
	t.Helper()
	var reader io.Reader
	origin := ""
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = strings.NewReader(string(data))
		if object, ok := body.(map[string]any); ok {
			if url, ok := object["url"].(string); ok {
				if scheme, rest, ok := strings.Cut(url, "://"); ok {
					host := rest[:strings.IndexAny(rest+"/", "/?#")]
					origin = scheme + "://" + host
				}
			}
		}
	}
	request, err := http.NewRequest(method, env.URL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if origin != "" {
		request.Header.Set("Origin", origin)
	}
	request.Header.Set("User-Agent", browser)
	if session != nil {
		request.Header.Set("Cookie", session.Cookie)
		request.Header.Set(app.WorkspaceHeader, session.WorkspaceID.String())
	}
	for i := 0; i+1 < len(headers); i += 2 {
		if strings.EqualFold(headers[i], "host") {
			request.Host = headers[i+1]
		} else {
			request.Header.Set(headers[i], headers[i+1])
		}
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	reply, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer reply.Body.Close()
	data, err := io.ReadAll(reply.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response{reply.StatusCode, string(data), reply.Header}
}

type m = map[string]any

func expect(t *testing.T, got response, status int) response {
	t.Helper()
	if got.status != status {
		t.Fatalf("status %d, want %d: %s", got.status, status, got.body)
	}
	return got
}

// unique makes hostnames and slugs that do not collide on a reused Postgres database.
func unique(prefix string) string {
	id := platform.NewID().String()
	return prefix + "-" + id[len(id)-12:]
}

func createSite(t *testing.T, env *apptest.Env, session *apptest.Session, domain string) map[string]any {
	t.Helper()
	return expect(t, call(t, env, session, "POST", "/api/sites",
		m{"project_id": session.ProjectID, "name": "Docs", "domain": domain}), 201).object(t)
}

func createLinkHost(t *testing.T, env *apptest.Env, session *apptest.Session, hostname string) map[string]any {
	t.Helper()
	return expect(t, call(t, env, session, "POST", "/api/link-hosts", m{"hostname": hostname}), 201).object(t)
}

// markVerified marks the domain that saving the link host added as verified,
// as if its TXT record resolved.
func markVerified(t *testing.T, env *apptest.Env, host map[string]any) {
	t.Helper()
	if _, err := env.App.DB.ExecContext(context.Background(),
		"UPDATE domains SET verified = 1 WHERE domain = $1 AND workspace_id = (SELECT workspace_id FROM insight_link_hosts WHERE id = $2)",
		host["hostname"], host["id"]); err != nil {
		t.Fatal(err)
	}
}

func createLink(t *testing.T, env *apptest.Env, session *apptest.Session, hostname, slug string) map[string]any {
	t.Helper()
	host := createLinkHost(t, env, session, hostname)
	markVerified(t, env, host)
	return expect(t, call(t, env, session, "POST", "/api/links", m{
		"project_id": session.ProjectID, "host_id": host["id"], "slug": slug, "destination": "https://example.org/landing",
	}), 201).object(t)
}

// production runs the app as a production server whose TXT lookups the test answers.
func production(env *apptest.Env) *accounts.MapResolver {
	env.App.Config.Environment = platform.Production
	env.App.Config.PublicOrigin = "http://owlee.example.com"
	dns := &accounts.MapResolver{}
	env.App.DNS = dns
	return dns
}

func receiveFrom(t *testing.T, env *apptest.Env, publicID any, host string) int {
	t.Helper()
	return call(t, env, nil, "POST", "/api/receive", m{"site": publicID, "type": "pageview", "url": "https://" + host + "/"}).status
}

// row is the entry of a listed array whose key has value.
func row(t *testing.T, list response, key, value string) map[string]any {
	t.Helper()
	for _, entry := range list.json(t).([]any) {
		if entry.(map[string]any)[key] == value {
			return entry.(map[string]any)
		}
	}
	t.Fatalf("no %s %q in %s", key, value, list.body)
	return nil
}

func jsonText(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func pageview(t *testing.T, env *apptest.Env, site map[string]any, path string) {
	t.Helper()
	domain := site["domain"].(string)
	expect(t, call(t, env, nil, "POST", "/api/receive", m{
		"site": site["public_id"], "type": "pageview", "url": "https://" + domain + path, "hostname": domain,
	}), 202)
}

func TestCollectsPageviewsAndCountsShortLinkClicks(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		script := expect(t, call(t, env, nil, "GET", "/data.js", nil), 200)
		if !strings.Contains(script.body, "/api/receive") || !strings.Contains(script.body, "window.owleeEvent") {
			t.Fatalf("script: %s", script.body)
		}
		for name, want := range map[string]string{
			"Content-Type": "application/javascript; charset=utf-8", "Cache-Control": "public, max-age=3600",
			"Access-Control-Allow-Origin": "*", "Access-Control-Allow-Methods": "GET, POST, OPTIONS",
			"Access-Control-Allow-Headers": "content-type", "Access-Control-Max-Age": "86400",
		} {
			if got := script.header.Get(name); got != want {
				t.Fatalf("%s: %q", name, got)
			}
		}
		domain := unique("docs") + ".test"
		site := createSite(t, env, &editor, domain)
		siteID := site["id"].(string)

		missing := expect(t, call(t, env, nil, "POST", "/api/receive", m{"site": "nope", "type": "pageview", "url": "https://" + domain + "/"}), 422)
		if missing.body != `{"type":"https://owlee.io/problems/validation-failed","title":"Validation failed","status":422,"code":"validation_failed","detail":"One or more fields are invalid.","fields":{"site":"Unknown site."}}` {
			t.Fatalf("%s", missing.body)
		}
		if missing.header.Get("Access-Control-Allow-Origin") != "*" {
			t.Fatal("an error has no CORS header")
		}
		accepted := expect(t, call(t, env, nil, "POST", "/api/receive", m{
			"site": site["public_id"], "type": "pageview", "url": "https://" + domain + "/docs?utm_source=github",
			"referrer": "https://github.com/coollabsio/coolify", "title": "Docs", "hostname": domain,
		}), 202)
		if accepted.body != "" {
			t.Fatalf("202 body %q", accepted.body)
		}
		expect(t, call(t, env, nil, "POST", "/api/receive", m{"site": site["public_id"], "type": "pageview", "url": "https://" + domain + "/"}, "User-Agent", bot), 202)

		overview := expect(t, call(t, env, &editor, "GET", "/api/sites/"+siteID+"/overview", nil), 200).object(t)
		if overview["pageviews"] != 1.0 || len(overview["series"].([]any)) <= 1 {
			t.Fatalf("bots are accepted and not stored: %v", overview)
		}
		pages := expect(t, call(t, env, &editor, "GET", "/api/sites/"+siteID+"/breakdown/path", nil), 200)
		if pages.body != `{"rows":[{"count":1,"label":"/docs","visitors":1}]}` {
			t.Fatalf("%s", pages.body)
		}
		for dimension, body := range map[string]string{
			"referrer":   `{"rows":[{"count":1,"label":"github.com","visitors":1}]}`,
			"utm_source": `{"rows":[{"count":1,"label":"github","visitors":1}]}`,
			"browser":    `{"rows":[{"count":1,"label":"Chrome","visitors":1}]}`,
			"entry":      `{"rows":[{"count":1,"label":"/docs","visitors":1}]}`,
		} {
			if got := expect(t, call(t, env, &editor, "GET", "/api/sites/"+siteID+"/breakdown/"+dimension, nil), 200); got.body != body {
				t.Fatalf("%s: %s", dimension, got.body)
			}
		}
		expect(t, call(t, env, &editor, "GET", "/api/sites/"+siteID+"/breakdown/nope", nil), 404)

		slug := unique("coolify")
		hostname := unique("go") + ".test"
		host := expect(t, call(t, env, &editor, "POST", "/api/link-hosts", m{"hostname": hostname, "enabled": true}), 201).object(t)
		markVerified(t, env, host)
		link := expect(t, call(t, env, &editor, "POST", "/api/links", m{
			"project_id": editor.ProjectID, "host_id": host["id"], "slug": slug,
			"destination": "https://coolify.io", "redirect_type": "temporary",
		}), 201).object(t)
		redirect := expect(t, call(t, env, nil, "GET", "/go/"+slug, nil), 307)
		if redirect.header.Get("Location") != "https://coolify.io" || redirect.header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%v", redirect.header)
		}
		clicks := expect(t, call(t, env, &editor, "GET", "/api/links/"+link["id"].(string)+"/overview", nil), 200).object(t)
		if clicks["clicks"] != 1.0 {
			t.Fatalf("%v", clicks)
		}
		expect(t, call(t, env, nil, "GET", "/go/"+unique("missing"), nil), 404)
	})
}

func TestPageviewsFilterSecretsInTheQueryAndFragment(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		domain := unique("cb") + ".test"
		site := createSite(t, env, &editor, domain)
		expect(t, call(t, env, nil, "POST", "/api/receive", m{
			"site": site["public_id"], "type": "pageview",
			"url": "https://" + domain + "/callback?page=2&reset_token=abc#access_token=xyz&state=s",
		}), 202)
		for dimension, label := range map[string]string{
			"path":  "/callback#access_token=[Filtered]&state=s",
			"query": "page=2&reset_token=[Filtered]",
		} {
			rows := expect(t, call(t, env, &editor, "GET", "/api/sites/"+site["id"].(string)+"/breakdown/"+dimension, nil), 200)
			if rows.body != `{"rows":[{"count":1,"label":"`+label+`","visitors":1}]}` {
				t.Fatalf("%s: %s", dimension, rows.body)
			}
		}
	})
}

func TestAnotherWorkspaceCannotReachInsightsByID(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		owner := env.EditorSession(t)
		outsider := env.EditorSession(t)
		site := createSite(t, env, &owner, unique("own")+".test")
		siteID := site["id"].(string)
		if site["project_id"] != owner.ProjectID.String() {
			t.Fatalf("%v", site["project_id"])
		}
		host := expect(t, call(t, env, &owner, "POST", "/api/link-hosts", m{"hostname": unique("go") + ".test", "site_id": siteID}), 201).object(t)
		markVerified(t, env, host)
		hostID := host["id"].(string)
		registry := expect(t, call(t, env, &owner, "POST", "/api/domains", m{"domain": unique("owner-only") + ".test"}), 201).object(t)
		registryID := registry["id"].(string)
		linkBody := m{"project_id": owner.ProjectID, "host_id": hostID, "slug": unique("s"), "destination": "https://coolify.io"}
		link := expect(t, call(t, env, &owner, "POST", "/api/links", linkBody), 201).object(t)
		linkID := link["id"].(string)
		if link["project_id"] != owner.ProjectID.String() {
			t.Fatalf("%v", link)
		}
		for _, request := range []struct {
			method, path string
			body         any
		}{
			{"GET", "/api/sites/" + siteID, nil},
			{"GET", "/api/sites/" + siteID + "/overview", nil},
			{"GET", "/api/sites/" + siteID + "/visitors", nil},
			{"GET", "/api/sites/" + siteID + "/realtime", nil},
			{"GET", "/api/sites/" + siteID + "/vitals", nil},
			{"GET", "/api/sites/" + siteID + "/events", nil},
			{"GET", "/api/sites/" + siteID + "/visitors/abc", nil},
			{"GET", "/api/sites/" + siteID + "/breakdown/path", nil},
			{"GET", "/api/sites/" + siteID + "/events/signup/properties", nil},
			{"DELETE", "/api/sites/" + siteID + "/analytics", nil},
			{"PUT", "/api/sites/" + siteID, m{"name": "Stolen", "domain": "evil.test"}},
			{"PUT", "/api/sites/" + siteID + "/quota", m{"daily_quota": 5}},
			{"PUT", "/api/sites/" + siteID + "/public", m{"enabled": true, "slug": unique("x"), "threshold": 0, "sections": []string{}}},
			{"DELETE", "/api/sites/" + siteID, nil},
			{"GET", "/api/links/" + linkID, nil},
			{"GET", "/api/links/" + linkID + "/overview", nil},
			{"GET", "/api/links/" + linkID + "/breakdown/country", nil},
			{"PUT", "/api/links/" + linkID, linkBody},
			{"PUT", "/api/links/" + linkID + "/public", m{"enabled": true, "slug": unique("x"), "threshold": 0, "sections": []string{}}},
			{"DELETE", "/api/links/" + linkID, nil},
			{"DELETE", "/api/link-hosts/" + hostID, nil},
			{"PUT", "/api/link-hosts/" + hostID, m{"hostname": host["hostname"]}},
			{"POST", "/api/domains/" + registryID + "/verify", nil},
			{"DELETE", "/api/domains/" + registryID, nil},
		} {
			got := call(t, env, &outsider, request.method, request.path, request.body)
			if got.status != 404 {
				t.Fatalf("%s %s: %d %s", request.method, request.path, got.status, got.body)
			}
		}
		for path, body := range map[string]m{
			"/api/links":      {"project_id": outsider.ProjectID, "host_id": hostID, "slug": unique("b"), "destination": "https://coolify.io"},
			"/api/link-hosts": {"hostname": unique("go") + ".evil.test", "site_id": siteID},
			"/api/sites":      {"project_id": owner.ProjectID, "name": "Docs", "domain": "evil.test"},
		} {
			expect(t, call(t, env, &outsider, "POST", path, body), 404)
		}
		for _, path := range []string{"/api/sites", "/api/links", "/api/link-hosts", "/api/domains"} {
			if got := expect(t, call(t, env, &outsider, "GET", path, nil), 200); got.body != "[]" {
				t.Fatalf("%s lists only the caller's workspace: %s", path, got.body)
			}
		}
		if got := expect(t, call(t, env, &owner, "GET", "/api/sites/"+siteID, nil), 200).object(t); got["name"] != "Docs" {
			t.Fatalf("the outsider's update landed: %v", got["name"])
		}
	})
}

func TestProjectFilterNarrowsTheSiteList(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		blog := platform.NewID()
		if _, err := env.App.DB.ExecContext(context.Background(),
			"INSERT INTO projects (id, workspace_id, name, color, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $5)",
			blog, editor.WorkspaceID, "Blog", "#10b981", platform.Now()); err != nil {
			t.Fatal(err)
		}
		base := unique("filter") + ".test"
		docs := createSite(t, env, &editor, base)
		time.Sleep(1100 * time.Millisecond)
		blogSite := expect(t, call(t, env, &editor, "POST", "/api/sites", m{"project_id": blog, "name": "Blog", "domain": "blog." + base}), 201).object(t)
		ids := func(got response) string {
			var out []string
			for _, row := range got.json(t).([]any) {
				out = append(out, row.(map[string]any)["id"].(string))
			}
			return strings.Join(out, ",")
		}
		if got := ids(expect(t, call(t, env, &editor, "GET", "/api/sites", nil), 200)); got != docs["id"].(string)+","+blogSite["id"].(string) {
			t.Fatalf("%s", got)
		}
		if got := ids(expect(t, call(t, env, &editor, "GET", "/api/sites?project="+blog.String(), nil), 200)); got != blogSite["id"] {
			t.Fatalf("%s", got)
		}
		outsider := env.EditorSession(t)
		expect(t, call(t, env, &editor, "GET", "/api/sites?project="+outsider.ProjectID.String(), nil), 404)
	})
}

func TestAnotherWorkspaceCannotTakeAGoSlug(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		owner := env.EditorSession(t)
		outsider := env.EditorSession(t)
		slug := unique("launch")
		var statuses []int
		var ownerHost string
		for index, session := range []*apptest.Session{&owner, &outsider} {
			hostname := unique("go") + ".test"
			if index == 0 {
				ownerHost = hostname
			}
			host := createLinkHost(t, env, session, hostname)
			markVerified(t, env, host)
			got := call(t, env, session, "POST", "/api/links", m{
				"project_id": session.ProjectID, "host_id": host["id"], "slug": slug, "destination": "https://" + hostname + "/launch",
			})
			statuses = append(statuses, got.status)
			if index == 1 && got.body != `{"type":"https://owlee.io/problems/conflict","title":"Conflict","status":409,"code":"conflict","detail":"That value is already in use, or it points at a missing record."}` {
				t.Fatalf("%s", got.body)
			}
		}
		if statuses[0] != 201 || statuses[1] != 409 {
			t.Fatalf("%v", statuses)
		}
		got := expect(t, call(t, env, nil, "GET", "/go/"+slug, nil), 307)
		if got.header.Get("Location") != "https://"+ownerHost+"/launch" {
			t.Fatalf("%v", got.header)
		}
	})
}

func TestGoLinksAnswerOnlyOnTheServersOwnHost(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		victim := env.EditorSession(t)
		attacker := env.EditorSession(t)
		victimHost := unique("links") + ".test"
		markVerified(t, env, createLinkHost(t, env, &victim, victimHost))
		attackerHost := unique("go") + ".test"
		slug := unique("login")
		createLink(t, env, &attacker, attackerHost, slug)

		for _, host := range []string{victimHost, attackerHost, "elsewhere.test"} {
			if got := call(t, env, nil, "GET", "/go/"+slug, nil, "Host", host); got.status != 404 || got.header.Get("Location") != "" {
				t.Fatalf("%s: %d %v", host, got.status, got.header)
			}
		}
		expect(t, call(t, env, nil, "GET", "/go/"+slug, nil), 307)
		expect(t, call(t, env, nil, "GET", "/"+slug, nil, "Host", attackerHost), 307)
	})
}

// A slug is stored in lowercase, so a link answers in any case.
func TestShortLinksMatchTheSlugInAnyCase(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		hostname := unique("go") + ".test"
		slug := unique("Mixed-Case")
		createLink(t, env, &editor, hostname, slug)

		for _, path := range []string{"/go/" + slug, "/go/" + strings.ToLower(slug), "/go/" + strings.ToUpper(slug)} {
			expect(t, call(t, env, nil, "GET", path, nil), 307)
		}
		expect(t, call(t, env, nil, "GET", "/"+slug, nil, "Host", hostname), 307)
	})
}

func traffic(t *testing.T, env *apptest.Env, session *apptest.Session, siteID string) [2]string {
	t.Helper()
	detail := expect(t, call(t, env, session, "GET", "/api/sites/"+siteID, nil), 200).object(t)
	var listed map[string]any
	for _, row := range expect(t, call(t, env, session, "GET", "/api/sites", nil), 200).json(t).([]any) {
		if row.(map[string]any)["id"] == siteID {
			listed = row.(map[string]any)
		}
	}
	var out [2]string
	for index, site := range []map[string]any{detail, listed} {
		out[index] = fmt.Sprintf("%v waiting=%v visitors=%v views=%v", site["tracker_url"], site["last_event_at"] == nil, site["visitors_24h"], site["pageviews_24h"])
	}
	return out
}

func TestSiteViewReportsTheTrackerURLAndTheLastDayOfTraffic(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		env.App.Config.PublicOrigin = "http://owlee.example.com:8080/"
		editor := env.EditorSession(t)
		site := createSite(t, env, &editor, unique("traffic")+".test")
		siteID := site["id"].(string)
		before := "http://owlee.example.com:8080/data.js waiting=true visitors=0 views=0"
		if got := traffic(t, env, &editor, siteID); got != [2]string{before, before} {
			t.Fatalf("%v", got)
		}
		start := time.Now().Unix()
		pageview(t, env, site, "/")
		pageview(t, env, site, "/pricing")
		after := "http://owlee.example.com:8080/data.js waiting=false visitors=1 views=2"
		if got := traffic(t, env, &editor, siteID); got != [2]string{after, after} {
			t.Fatalf("%v", got)
		}
		last := int64(expect(t, call(t, env, &editor, "GET", "/api/sites/"+siteID, nil), 200).object(t)["last_event_at"].(float64))
		if last < start || last > start+5 {
			t.Fatalf("last_event_at %d is not the time of the page view", last)
		}
		expect(t, call(t, env, &editor, "DELETE", "/api/sites/"+siteID+"/analytics", nil), 204)
		if got := traffic(t, env, &editor, siteID); got != [2]string{before, before} {
			t.Fatalf("%v", got)
		}
	})
}

func TestAPastedURLIsNotStoredAsADomain(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		for _, domain := range []string{"https://coolify.io/blog", "coolify.io/blog"} {
			got := expect(t, call(t, env, &editor, "POST", "/api/sites", m{"project_id": editor.ProjectID, "name": "Docs", "domain": domain}), 422)
			if !strings.Contains(got.body, `"fields":{"domain":"Enter a hostname without a scheme or path."}`) {
				t.Fatalf("%s", got.body)
			}
		}
		host := unique("pasted") + ".test"
		if site := createSite(t, env, &editor, "WWW."+strings.ToUpper(host)+":443"); site["domain"] != "www."+host {
			t.Fatalf("%v", site["domain"])
		}
	})
}

func TestMembersCanReadASiteButNotChangeIt(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		member := env.MemberSession(t, editor.WorkspaceID)
		site := createSite(t, env, &editor, unique("member")+".test")
		siteID := site["id"].(string)
		pageview(t, env, site, "/")
		for _, request := range []struct {
			method, path string
			body         any
		}{
			{"PUT", "/api/sites/" + siteID, m{"name": "Renamed", "domain": "coolify.io"}},
			{"DELETE", "/api/sites/" + siteID + "/analytics", nil},
			{"DELETE", "/api/sites/" + siteID, nil},
			{"PUT", "/api/sites/" + siteID + "/quota", m{"daily_quota": 5}},
			{"PUT", "/api/sites/" + siteID + "/public", m{"enabled": true, "slug": site["public_slug"], "threshold": 0, "sections": []string{}}},
		} {
			expect(t, call(t, env, &member, request.method, request.path, request.body), 403)
		}
		if got := traffic(t, env, &member, siteID); !strings.HasSuffix(got[0], "views=1") {
			t.Fatalf("the member's reset landed: %v", got)
		}
		detail := expect(t, call(t, env, &member, "GET", "/api/sites/"+siteID, nil), 200).object(t)
		if detail["name"] != "Docs" || detail["daily_quota"] != 1_000_000.0 || detail["public_enabled"] != false {
			t.Fatalf("%v", detail)
		}
	})
}

func TestRequestsFromAnotherOriginDoNotUseTheSiteBucket(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		env.App.Limits.AnalyticsSite = app.PerMinute(1, 2)
		editor := env.EditorSession(t)
		domain := unique("bucket") + ".test"
		site := createSite(t, env, &editor, domain)
		receive := func(url string) response {
			return call(t, env, nil, "POST", "/api/receive", m{"site": site["public_id"], "type": "pageview", "url": url})
		}
		for range 5 {
			got := expect(t, receive("https://attacker.test/"), 403)
			if !strings.Contains(got.body, `"detail":"Origin is not allowed for this site."`) {
				t.Fatalf("%s", got.body)
			}
		}
		expect(t, receive("https://"+domain+"/"), 202)
		expect(t, receive("https://"+domain+"/"), 202)
		limited := expect(t, receive("https://"+domain+"/"), 429)
		if limited.header.Get("Retry-After") == "" {
			t.Fatal("no Retry-After")
		}
		counts := expect(t, call(t, env, &editor, "GET", "/api/sites/"+site["id"].(string), nil), 200).object(t)["intake"].(map[string]any)
		if counts["stored"] != 2.0 || counts["dropped"] != 6.0 || counts["last_drop"].(map[string]any)["reason"] != "source_rate_limit" {
			t.Fatalf("%v", counts)
		}
	})
}

func TestClicksPastTheLimitRedirectWithoutBeingCounted(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		hostname := unique("go") + ".limit.test"
		slug := unique("launch")
		link := createLink(t, env, &editor, hostname, slug)
		for range 12 {
			got := expect(t, call(t, env, nil, "GET", "/go/"+slug, nil), 307)
			if got.header.Get("Location") != "https://example.org/landing" {
				t.Fatalf("%v", got.header)
			}
		}
		got := expect(t, call(t, env, nil, "GET", "/"+slug, nil, "Host", hostname), 307)
		if got.header.Get("Location") != "https://example.org/landing" {
			t.Fatalf("%v", got.header)
		}
		expect(t, call(t, env, nil, "HEAD", "/go/"+slug, nil), 307)
		if got := expect(t, call(t, env, &editor, "GET", "/api/links/"+link["id"].(string), nil), 200).object(t); got["total_clicks"] != 10.0 {
			t.Fatalf("%v", got["total_clicks"])
		}
	})
}

func TestValuesPastTheDailyCapAreCountedAsOther(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		site := createSite(t, env, &editor, unique("cap")+".test")
		slug := unique("launch")
		link := createLink(t, env, &editor, unique("go")+".cap.test", slug)
		ctx := context.Background()
		now := time.Now().Unix()
		today := now - now%86_400
		tx, err := env.App.DB.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, owner := range []struct{ table, column, id, dimension string }{
			{"insight_dimension_daily", "site_id", site["id"].(string), "path"},
			{"insight_link_dimension_daily", "link_id", link["id"].(string), "referrer"},
		} {
			for index := range 1000 {
				if _, err := tx.ExecContext(ctx, "INSERT INTO "+owner.table+" ("+owner.column+", day, dimension, value, count) VALUES ($1, $2, $3, $4, 1)",
					owner.id, today, owner.dimension, fmt.Sprintf("/p%d", index)); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		pageview(t, env, site, "/p7")
		pageview(t, env, site, "/new-one")
		pageview(t, env, site, "/new-two")
		for _, referrer := range []string{"https://one.test/", "https://two.test/"} {
			expect(t, call(t, env, nil, "GET", "/go/"+slug, nil, "Referer", referrer), 307)
		}
		counts := func(table, column, id, dimension string) string {
			rows, err := env.App.DB.QueryContext(ctx, "SELECT value, count FROM "+table+" WHERE "+column+" = $1 AND dimension = $2 "+
				"AND (count > 1 OR value NOT LIKE '/p%') ORDER BY value", id, dimension)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var out []string
			for rows.Next() {
				var value string
				var count int64
				if err := rows.Scan(&value, &count); err != nil {
					t.Fatal(err)
				}
				out = append(out, fmt.Sprintf("%s=%d", value, count))
			}
			var total int64
			if err := env.App.DB.QueryRowContext(ctx, "SELECT CAST(COUNT(*) AS BIGINT) FROM "+table+" WHERE "+column+" = $1 AND dimension = $2", id, dimension).Scan(&total); err != nil {
				t.Fatal(err)
			}
			return fmt.Sprintf("%v %d", out, total)
		}
		if got := counts("insight_dimension_daily", "site_id", site["id"].(string), "path"); got != "[(other)=2 /p7=2] 1001" {
			t.Fatalf("%s", got)
		}
		if got := counts("insight_link_dimension_daily", "link_id", link["id"].(string), "referrer"); got != "[(other)=2] 1001" {
			t.Fatalf("%s", got)
		}
		// The visitor is new to each of the two paths that went to `(other)`.
		paths := expect(t, call(t, env, &editor, "GET", "/api/sites/"+site["id"].(string)+"/breakdown/path", nil), 200).object(t)["rows"].([]any)
		equal(t, paths[:2], []any{m{"label": "(other)", "count": 2, "visitors": 2}, m{"label": "/p7", "count": 2, "visitors": 1}})
		referrers := expect(t, call(t, env, &editor, "GET", "/api/links/"+link["id"].(string)+"/breakdown/referrer", nil), 200).object(t)["rows"].([]any)
		equal(t, referrers[0], m{"label": "(other)", "count": 2, "visitors": 2})
	})
}

func TestPublicStatsAreLimitedPerClient(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		site := createSite(t, env, &editor, unique("open")+".test")
		slug := unique("open-stats")
		expect(t, call(t, env, &editor, "PUT", "/api/sites/"+site["id"].(string)+"/public",
			m{"enabled": true, "slug": slug, "threshold": 0, "sections": []string{}}), 200)
		path := "/api/public/sites/" + slug + "/overview"
		for range 60 {
			expect(t, call(t, env, nil, "GET", path, nil), 200)
		}
		expect(t, call(t, env, nil, "GET", path, nil), 429)
	})
}

func TestOneVerifiedDomainCoversItsSitesAndLinkHosts(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		dns := production(env)
		ctx := context.Background()
		editor := env.EditorSession(t)
		expect(t, call(t, env, &editor, "POST", "/api/link-hosts", m{"hostname": "Owlee.Example.com"}), 422)
		for _, hostname := range []string{"bücher.example", "a_b.example", "a`)||host(`b.example"} {
			refused := expect(t, call(t, env, &editor, "POST", "/api/link-hosts", m{"hostname": hostname}), 422)
			if !strings.Contains(refused.body, `"fields":{"hostname":"Use letters a to z, digits, hyphens, and dots. Write an international name in its xn-- form."}`) {
				t.Fatalf("%s: %s", hostname, refused.body)
			}
		}

		brand := unique("brand") + ".test"
		site := createSite(t, env, &editor, "www."+brand)
		siteID, publicID := site["id"].(string), site["public_id"]
		if site["verified"] != false || site["ingest_open"] != false {
			t.Fatalf("%v", site)
		}
		if _, ok := site["verify_name"]; ok {
			t.Fatalf("%v", site)
		}
		host := createLinkHost(t, env, &editor, "go."+brand)
		hostID := host["id"].(string)
		if host["verified"] != false || host["redirect_open"] != false {
			t.Fatalf("%v", host)
		}
		if _, ok := host["verify_value"]; ok {
			t.Fatalf("%v", host)
		}
		stranger := createLinkHost(t, env, &editor, "not"+brand)
		if got := receiveFrom(t, env, publicID, "www."+brand); got != 403 {
			t.Fatalf("an unverified site collected: %d", got)
		}

		slug := unique("launch")
		linkBody := func(slug string) m {
			return m{"project_id": editor.ProjectID, "host_id": hostID, "slug": slug, "destination": "https://example.org/landing"}
		}
		uncovered := expect(t, call(t, env, &editor, "POST", "/api/links", linkBody(slug)), 422)
		if !strings.Contains(uncovered.body, `"fields":{"host_id":"Verify a domain that covers this hostname before you add links to it."}`) {
			t.Fatalf("%s", uncovered.body)
		}

		domain := expect(t, call(t, env, &editor, "POST", "/api/domains", m{"domain": strings.ToUpper(brand[:1]) + brand[1:]}), 201).object(t)
		if domain["domain"] != brand || domain["verified"] != false || domain["verify_name"] != "_owlee-verify."+brand {
			t.Fatalf("%v", domain)
		}
		expect(t, call(t, env, &editor, "POST", "/api/domains", m{"domain": brand}), 409)
		bad := expect(t, call(t, env, &editor, "POST", "/api/domains", m{"domain": "not a host"}), 422)
		if !strings.Contains(bad.body, `"fields":{"domain":`) {
			t.Fatalf("%s", bad.body)
		}

		domainID := domain["id"].(string)
		verify := "/api/domains/" + domainID + "/verify"
		expect(t, call(t, env, &editor, "POST", verify, nil), 400)
		value := domain["verify_value"].(string)
		dns.Set("_owlee-verify."+brand, []string{value})
		verified := expect(t, call(t, env, &editor, "POST", verify, nil), 200).object(t)
		if verified["verified"] != true {
			t.Fatalf("%v", verified)
		}
		// not<brand> is not under <brand>.
		if got, want := jsonText(t, verified["sites"]), fmt.Sprintf(`[{"domain":"www.%s","id":"%s","name":"Docs"}]`, brand, siteID); got != want {
			t.Fatalf("%s", got)
		}
		if got, want := jsonText(t, verified["link_hosts"]), fmt.Sprintf(`[{"hostname":"go.%s","id":"%s"}]`, brand, hostID); got != want {
			t.Fatalf("%s", got)
		}

		if got := expect(t, call(t, env, &editor, "GET", "/api/sites/"+siteID, nil), 200).object(t); got["verified"] != true || got["ingest_open"] != true {
			t.Fatalf("%v", got)
		}
		hosts := expect(t, call(t, env, &editor, "GET", "/api/link-hosts", nil), 200)
		if got := row(t, hosts, "hostname", "go."+brand); got["verified"] != true || got["redirect_open"] != true {
			t.Fatalf("%v", got)
		}
		if got := row(t, hosts, "hostname", "not"+brand); got["verified"] != false {
			t.Fatalf("%v", got)
		}
		if got := receiveFrom(t, env, publicID, "www."+brand); got != 202 {
			t.Fatalf("a verified site refused: %d", got)
		}

		if link := expect(t, call(t, env, &editor, "POST", "/api/links", linkBody(slug)), 201).object(t); link["host_id"] != hostID {
			t.Fatalf("%v", link)
		}
		expect(t, call(t, env, &editor, "POST", "/api/links", m{
			"project_id": editor.ProjectID, "host_id": stranger["id"], "slug": unique("other"), "destination": "https://example.org/landing",
		}), 422)
		for _, reserved := range []string{"api", "login/now", "decide", "otlp/v1/logs"} {
			got := expect(t, call(t, env, &editor, "POST", "/api/links", linkBody(reserved)), 422)
			if !strings.Contains(got.body, `"fields":{"slug":"That slug is reserved."}`) {
				t.Fatalf("%s", got.body)
			}
		}
		got := expect(t, call(t, env, nil, "GET", "/"+slug, nil, "Host", "go."+brand), 307)
		if got.header.Get("Location") != "https://example.org/landing" {
			t.Fatalf("%v", got.header)
		}

		dns.Set("_owlee-verify."+brand, nil)
		// A shared Postgres database also holds other tests' domains, and their
		// servers may clear this one first, so only SQLite has an exact count.
		cleared, err := accounts.RecheckVerified(ctx, env.App)
		if err != nil || cleared != 1 && env.App.DB.Backend() == platform.SQLite {
			t.Fatalf("%d %v", cleared, err)
		}
		if got := call(t, env, nil, "GET", "/"+slug, nil, "Host", "go."+brand); got.status/100 == 3 || got.header.Get("Location") != "" {
			t.Fatalf("a lapsed hostname redirected: %d", got.status)
		}

		dns.Set("_owlee-verify."+brand, []string{value})
		expect(t, call(t, env, &editor, "POST", verify, nil), 200)
		expect(t, call(t, env, nil, "GET", "/"+slug, nil, "Host", "go."+brand), 307)

		expect(t, call(t, env, &editor, "DELETE", "/api/domains/"+domainID, nil), 204)
		for _, left := range expect(t, call(t, env, &editor, "GET", "/api/domains", nil), 200).json(t).([]any) {
			if left := left.(map[string]any); left["domain"] == brand || left["verified"] != false {
				t.Fatalf("%v", left)
			}
		}
		if got := expect(t, call(t, env, &editor, "GET", "/api/sites/"+siteID, nil), 200).object(t); got["verified"] != false || got["ingest_open"] != false {
			t.Fatalf("%v", got)
		}
		for _, left := range expect(t, call(t, env, &editor, "GET", "/api/link-hosts", nil), 200).json(t).([]any) {
			if left.(map[string]any)["verified"] != false {
				t.Fatalf("%v", left)
			}
		}
		if got := receiveFrom(t, env, publicID, "www."+brand); got != 403 {
			t.Fatalf("a site collected after its domain went: %d", got)
		}
		if got := call(t, env, nil, "GET", "/"+slug, nil, "Host", "go."+brand); got.status/100 == 3 {
			t.Fatalf("a hostname redirected after its domain went: %d", got.status)
		}
	})
}

func TestAVerifiedDomainDoesNotCoverAnotherWorkspace(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		dns := production(env)
		owner := env.EditorSession(t)
		outsider := env.EditorSession(t)
		brand := unique("brand") + ".test"
		domain := expect(t, call(t, env, &owner, "POST", "/api/domains", m{"domain": brand}), 201).object(t)
		dns.Set("_owlee-verify."+brand, []string{domain["verify_value"].(string)})
		expect(t, call(t, env, &owner, "POST", "/api/domains/"+domain["id"].(string)+"/verify", nil), 200)

		theirs := createLinkHost(t, env, &outsider, "go."+brand)
		if theirs["verified"] != false {
			t.Fatalf("%v", theirs)
		}
		site := createSite(t, env, &outsider, "www."+brand)
		if site["verified"] != false {
			t.Fatalf("%v", site)
		}
		if got := receiveFrom(t, env, site["public_id"], "www."+brand); got != 403 {
			t.Fatalf("another workspace's domain opened ingest: %d", got)
		}
		expect(t, call(t, env, &outsider, "POST", "/api/links", m{
			"project_id": outsider.ProjectID, "host_id": theirs["id"], "slug": unique("launch"), "destination": "https://example.org/landing",
		}), 422)
		for _, listed := range expect(t, call(t, env, &outsider, "GET", "/api/domains", nil), 200).json(t).([]any) {
			if listed.(map[string]any)["verified"] != false {
				t.Fatalf("%v", listed)
			}
		}

		// Each workspace claims its own copy.
		own := expect(t, call(t, env, &outsider, "POST", "/api/domains", m{"domain": brand}), 201).object(t)
		if own["verified"] != false || own["verify_value"] == domain["verify_value"] {
			t.Fatalf("%v", own)
		}
	})
}

func TestSavingASiteOrLinkHostAddsItsDomainOnce(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		production(env)
		editor := env.EditorSession(t)
		domains := func() string {
			var out []string
			for _, listed := range expect(t, call(t, env, &editor, "GET", "/api/domains", nil), 200).json(t).([]any) {
				listed := listed.(map[string]any)
				out = append(out, fmt.Sprintf("%v verified=%v", listed["domain"], listed["verified"]))
			}
			return strings.Join(out, ", ")
		}

		base := unique("asd") + ".test"
		createSite(t, env, &editor, base)
		if got := domains(); got != base+" verified=false" {
			t.Fatalf("%s", got)
		}

		other := "go." + unique("other") + ".test"
		createSite(t, env, &editor, "www."+base)
		createLinkHost(t, env, &editor, "go."+base)
		createLinkHost(t, env, &editor, other)
		if got := domains(); got != base+" verified=false, "+other+" verified=false" {
			t.Fatalf("%s", got)
		}
	})
}

func TestTxtVerification(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		dns := production(env)
		editor := env.EditorSession(t)
		domain := unique("txt") + ".test"
		site := createSite(t, env, &editor, domain)
		if site["verified"] != false || site["ingest_open"] != false {
			t.Fatalf("%v", site)
		}
		siteID := site["id"].(string)
		if got := receiveFrom(t, env, site["public_id"], domain); got != 403 {
			t.Fatalf("an unverified site collected: %d", got)
		}

		registered := row(t, expect(t, call(t, env, &editor, "GET", "/api/domains", nil), 200), "domain", domain)
		name, value := registered["verify_name"].(string), registered["verify_value"].(string)
		if registered["verified"] != false || name != "_owlee-verify."+domain || !strings.HasPrefix(value, "owlee-verify=") {
			t.Fatalf("%v", registered)
		}
		verify := "/api/domains/" + registered["id"].(string) + "/verify"
		siteVerified := func() any {
			return expect(t, call(t, env, &editor, "GET", "/api/sites/"+siteID, nil), 200).object(t)["verified"]
		}

		dns.Set(name, []string{"unrelated"})
		expect(t, call(t, env, &editor, "POST", verify, nil), 400)
		if got := siteVerified(); got != false {
			t.Fatalf("%v", got)
		}

		dns.Set(name, []string{value})
		ok := expect(t, call(t, env, &editor, "POST", verify, nil), 200).object(t)
		if ok["verified"] != true || ok["sites"].([]any)[0].(map[string]any)["id"] != siteID {
			t.Fatalf("%v", ok)
		}
		if got := receiveFrom(t, env, site["public_id"], domain); got != 202 {
			t.Fatalf("a verified site refused: %d", got)
		}

		dns.Set(name, nil)
		// A shared Postgres database also holds other tests' domains, and their
		// servers may clear this one first, so only SQLite has an exact count.
		cleared, err := accounts.RecheckVerified(context.Background(), env.App)
		if err != nil || cleared != 1 && env.App.DB.Backend() == platform.SQLite {
			t.Fatalf("%d %v", cleared, err)
		}
		if got := siteVerified(); got != false {
			t.Fatalf("%v", got)
		}
		if got := receiveFrom(t, env, site["public_id"], domain); got != 403 {
			t.Fatalf("a lapsed site collected: %d", got)
		}
	})
}

func TestAcceptsConcurrentPageviews(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		env.App.Limits.AnalyticsSite = app.PerMinute(240, 1000)
		env.App.Limits.AnalyticsIP = app.PerMinute(60, 1000)
		editor := env.EditorSession(t)
		domain := unique("busy") + ".test"
		site := createSite(t, env, &editor, domain)
		var wait sync.WaitGroup
		statuses := make([]int, 64)
		for i := range 64 {
			wait.Go(func() {
				statuses[i] = call(t, env, nil, "POST", "/api/receive",
					m{"site": site["public_id"], "type": "pageview", "url": fmt.Sprintf("https://%s/%d", domain, i)},
					"User-Agent", fmt.Sprintf("%s Visitor/%d", browser, i)).status
			})
		}
		wait.Wait()
		for _, status := range statuses {
			if status != 202 {
				t.Fatalf("%v", statuses)
			}
		}
		var stored int64
		if err := env.App.DB.QueryRowContext(context.Background(), "SELECT CAST(COUNT(*) AS BIGINT) FROM insight_events WHERE site_id = $1", site["id"]).Scan(&stored); err != nil {
			t.Fatal(err)
		}
		if stored != 64 {
			t.Fatalf("stored %d", stored)
		}
	})
}

func TestReceiveLimitsAndRefusals(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		domain := unique("refuse") + ".test"
		site := createSite(t, env, &editor, domain)
		big := expect(t, call(t, env, nil, "POST", "/api/receive", m{"site": site["public_id"], "type": "pageview", "url": "https://" + domain + "/", "title": strings.Repeat("x", 9000)}), 413)
		if big.body != `{"code":"payload_too_large","detail":"Event is larger than the configured limit.","status":413,"title":"Payload too large","type":"https://owlee.io/problems/payload-too-large"}` ||
			big.header.Get("Access-Control-Allow-Origin") != "*" {
			t.Fatalf("%s %v", big.body, big.header)
		}
		bad := expect(t, call(t, env, nil, "POST", "/api/receive", m{"type": "pageview"}), 422)
		if !strings.Contains(bad.body, `"fields":{"body":"Event JSON is invalid."}`) {
			t.Fatalf("%s", bad.body)
		}
		kind := expect(t, call(t, env, nil, "POST", "/api/receive", m{"site": site["public_id"], "type": "page view", "url": "https://" + domain + "/"}), 422)
		if !strings.Contains(kind.body, `"fields":{"type":"Invalid event type."}`) {
			t.Fatalf("%s", kind.body)
		}
		expect(t, call(t, env, nil, "POST", "/api/receive", m{"site": site["public_id"], "type": "pageview"}), 403)
		expect(t, call(t, env, nil, "POST", "/api/receive", m{"site": site["public_id"], "type": "pageview", "url": "https://" + domain + "/"}, "User-Agent", ""), 202)
		preflight := expect(t, call(t, env, nil, "OPTIONS", "/api/receive", nil), 204)
		if preflight.header.Get("Access-Control-Max-Age") != "86400" {
			t.Fatalf("%v", preflight.header)
		}

		env.App.Config.Environment = platform.Production
		unverified := expect(t, call(t, env, nil, "POST", "/api/receive", m{"site": site["public_id"], "type": "pageview", "url": "https://" + domain + "/"}), 403)
		if !strings.Contains(unverified.body, "Verify this domain before it can collect analytics.") {
			t.Fatalf("%s", unverified.body)
		}
		env.App.Config.Environment = platform.Development

		expect(t, call(t, env, &editor, "PUT", "/api/sites/"+site["id"].(string)+"/quota", m{"daily_quota": 0}), 422)
		capped := expect(t, call(t, env, &editor, "PUT", "/api/sites/"+site["id"].(string)+"/quota", m{"daily_quota": 1}), 200).object(t)
		if capped["daily_quota"] != 1.0 || capped["quota_override"] != 1.0 || capped["quota_exceeded"] != false {
			t.Fatalf("%v", capped)
		}
		expect(t, call(t, env, nil, "POST", "/api/receive", m{"site": site["public_id"], "type": "pageview", "url": "https://" + domain + "/"}), 202)
		over := expect(t, call(t, env, nil, "POST", "/api/receive", m{"site": site["public_id"], "type": "pageview", "url": "https://" + domain + "/"}), 429)
		if over.header.Get("Retry-After") == "" {
			t.Fatal("no Retry-After")
		}
		after := expect(t, call(t, env, &editor, "GET", "/api/sites/"+site["id"].(string), nil), 200).object(t)
		if after["used_today"] != 1.0 || after["quota_exceeded"] != true {
			t.Fatalf("%v", after)
		}
	})
}

func TestEventsVitalsAndVisitors(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		domain := unique("events") + ".test"
		site := createSite(t, env, &editor, domain)
		siteID := site["id"].(string)
		send := func(body m) {
			body["site"] = site["public_id"]
			body["url"] = "https://" + domain + "/pricing"
			expect(t, call(t, env, nil, "POST", "/api/receive", body), 202)
		}
		send(m{"type": "pageview", "title": "  Pricing  "})
		send(m{"type": "signup", "data": m{"plan": "pro", "seats": 3, "tags": []any{"a", 1.5}}})
		send(m{"type": "performance", "vitals": m{"lcp": 1800, "inp": 120.5, "cls": 0.04, "fcp": -1, "ttfb": 70000}, "data": m{"ignored": true}})

		events := expect(t, call(t, env, &editor, "GET", "/api/sites/"+siteID+"/events", nil), 200).object(t)
		rows := events["rows"].([]any)
		if events["total"] != 1.0 || len(rows) != 1 || rows[0].(map[string]any)["name"] != "signup" {
			t.Fatalf("%v", events)
		}
		properties := expect(t, call(t, env, &editor, "GET", "/api/sites/"+siteID+"/events/signup/properties", nil), 200)
		if properties.body != `{"rows":[{"key":"plan","values":[{"count":1,"label":"pro"}]},{"key":"seats","values":[{"count":1,"label":"3"}]},{"key":"tags","values":[{"count":1,"label":"[\"a\",1.5]"}]}]}` {
			t.Fatalf("%s", properties.body)
		}
		vitals := expect(t, call(t, env, &editor, "GET", "/api/sites/"+siteID+"/vitals", nil), 200)
		if vitals.body != `{"rows":[{"device":"Desktop","metric":"cls","p75":0.04,"samples":1},{"device":"Desktop","metric":"inp","p75":120.5,"samples":1},{"device":"Desktop","metric":"lcp","p75":1800.0,"samples":1}]}` {
			t.Fatalf("%s", vitals.body)
		}
		visitors := expect(t, call(t, env, &editor, "GET", "/api/sites/"+siteID+"/visitors", nil), 200).object(t)["rows"].([]any)
		if len(visitors) != 1 {
			t.Fatalf("%v", visitors)
		}
		visitor := visitors[0].(map[string]any)
		if visitor["views"] != 1.0 || visitor["events"] != 1.0 || len(visitor["id"].(string)) != 32 {
			t.Fatalf("%v", visitor)
		}
		detail := expect(t, call(t, env, &editor, "GET", "/api/sites/"+siteID+"/visitors/"+visitor["id"].(string), nil), 200).object(t)
		activity := detail["activity"].([]any)
		if len(activity) != 3 || activity[0].(map[string]any)["title"] != "Pricing" ||
			activity[1].(map[string]any)["metadata"] != `{"plan":"pro","seats":3,"tags":["a",1.5]}` ||
			activity[2].(map[string]any)["metadata"] != nil {
			t.Fatalf("%v", activity)
		}
		profile := detail["visitor"].(map[string]any)
		if profile["views"] != 1.0 || profile["browser"] != "Chrome" || profile["os"] != "macOS" || profile["device"] != "Desktop" {
			t.Fatalf("%v", profile)
		}
		expect(t, call(t, env, &editor, "GET", "/api/sites/"+siteID+"/visitors/nobody", nil), 404)

		realtime := expect(t, call(t, env, &editor, "GET", "/api/sites/"+siteID+"/realtime", nil), 200).object(t)
		if realtime["current_visitors"] != 1.0 || len(realtime["activity"].([]any)) != 2 || len(realtime["series"].([]any)) != 1 {
			t.Fatalf("%v", realtime)
		}
		overview := expect(t, call(t, env, &editor, "GET", "/api/sites/"+siteID+"/overview", nil), 200).object(t)
		if overview["pageviews"] != 1.0 || overview["events"] != 1.0 || overview["visits"] != 1.0 || overview["bounces"] != 0.0 || overview["visitors"] != 1.0 {
			t.Fatalf("%v", overview)
		}
		expect(t, call(t, env, &editor, "GET", "/api/sites/"+siteID+"/overview?from=abc", nil), 400)
		expect(t, call(t, env, &editor, "GET", "/api/sites/"+siteID+"/overview?from=1&from=2", nil), 400)
		window := expect(t, call(t, env, &editor, "GET", "/api/sites/"+siteID+"/overview?from=86400&to=172800", nil), 200).object(t)
		if window["from"] != 86400.0 || window["to"] != 172800.0 || len(window["series"].([]any)) != 1 || window["unit"] != "day" {
			t.Fatalf("%v", window)
		}
	})
}

func TestPublicPagesShowOnlyTheirSections(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		domain := unique("public") + ".test"
		site := createSite(t, env, &editor, domain)
		siteID := site["id"].(string)
		pageview(t, env, site, "/a")
		pageview(t, env, site, "/a")
		pageview(t, env, site, "/b")
		slug := unique("stats")
		expect(t, call(t, env, &editor, "PUT", "/api/sites/"+siteID+"/public", m{"enabled": true, "slug": slug, "threshold": 0, "sections": []string{"bogus"}}), 422)
		expect(t, call(t, env, &editor, "PUT", "/api/sites/"+siteID+"/public", m{"enabled": true, "slug": "api", "threshold": 0, "sections": []string{}}), 422)
		updated := expect(t, call(t, env, &editor, "PUT", "/api/sites/"+siteID+"/public", m{"enabled": true, "slug": slug, "threshold": 2, "sections": []string{"pageviews", "path"}}), 200).object(t)
		if updated["public_enabled"] != true || updated["public_slug"] != slug {
			t.Fatalf("%v", updated)
		}
		overview := expect(t, call(t, env, nil, "GET", "/api/public/sites/"+slug+"/overview", nil), 200).object(t)
		if overview["pageviews"] != 3.0 || overview["visitors"] != nil || overview["name"] != "Docs" || overview["subtitle"] != domain {
			t.Fatalf("%v", overview)
		}
		series := overview["series"].([]any)
		if last := series[len(series)-1].(map[string]any); last["views"] != 3.0 || last["visitors"] != nil {
			t.Fatalf("%v", last)
		}
		paths := expect(t, call(t, env, nil, "GET", "/api/public/sites/"+slug+"/path", nil), 200)
		if paths.body != `{"rows":[{"count":2,"label":"/a"},{"count":1,"label":"Other"}]}` {
			t.Fatalf("%s", paths.body)
		}
		expect(t, call(t, env, nil, "GET", "/api/public/sites/"+slug+"/country", nil), 404)
		expect(t, call(t, env, nil, "GET", "/api/public/sites/"+unique("none")+"/overview", nil), 404)

		link := createLink(t, env, &editor, unique("go")+".test", unique("l"))
		linkSlug := unique("link-stats")
		expect(t, call(t, env, &editor, "PUT", "/api/links/"+link["id"].(string)+"/public", m{"enabled": true, "slug": linkSlug, "threshold": 0, "sections": []string{"clicks"}}), 200)
		linkPage := expect(t, call(t, env, nil, "GET", "/api/public/links/"+linkSlug+"/overview", nil), 200).object(t)
		if linkPage["subtitle"] != "Short link" || linkPage["clicks"] != 0.0 || linkPage["name"] != link["hostname"].(string)+"/"+link["slug"].(string) {
			t.Fatalf("%v", linkPage)
		}
	})
}

func TestDomainAndLinkBodies(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		hostname := unique("go") + ".test"
		created := expect(t, call(t, env, &editor, "POST", "/api/link-hosts", m{"hostname": hostname, "note": "Brand"}), 201)
		host := created.object(t)
		want := fmt.Sprintf(`{"created_at":%d,"enabled":true,"hostname":"%s","id":"%s","note":"Brand","redirect_open":true,"site_id":null,"verified":false}`,
			int64(host["created_at"].(float64)), hostname, host["id"])
		if created.body != want {
			t.Fatalf("%s\n%s", created.body, want)
		}
		domains := expect(t, call(t, env, &editor, "GET", "/api/domains", nil), 200)
		domain := row(t, domains, "domain", hostname)
		token := strings.TrimPrefix(domain["verify_value"].(string), "owlee-verify=")
		want = fmt.Sprintf(`[{"created_at":%d,"domain":"%s","id":"%s","link_hosts":[{"hostname":"%s","id":"%s"}],"sites":[],"status_pages":[],"verified":false,"verified_at":null,"verify_name":"_owlee-verify.%s","verify_value":"owlee-verify=%s"}]`,
			int64(domain["created_at"].(float64)), hostname, domain["id"], hostname, host["id"], hostname, token)
		if domains.body != want {
			t.Fatalf("%s\n%s", domains.body, want)
		}
		expect(t, call(t, env, &editor, "POST", "/api/link-hosts", m{"hostname": hostname, "note": strings.Repeat("n", 201)}), 422)
		expect(t, call(t, env, &editor, "POST", "/api/link-hosts", m{"hostname": hostname}), 409)
		markVerified(t, env, host)
		slug := unique("Docs")
		link := expect(t, call(t, env, &editor, "POST", "/api/links", m{
			"project_id": editor.ProjectID, "host_id": host["id"], "slug": "/" + slug + "/", "destination": " https://coolify.io/docs ", "redirect_type": "permanent",
		}), 201)
		linkRow := link.object(t)
		id := linkRow["id"].(string)
		want = fmt.Sprintf(`{"created_at":%d,"destination":"https://coolify.io/docs","enabled":true,"host_id":"%s","hostname":"%s","id":"%s","project_id":"%s","public_enabled":false,"public_sections":["clicks","visitors","referrer","country","browser","os","device"],"public_slug":"link-%s","public_threshold":5,"redirect_type":"permanent","slug":"%s","total_clicks":0}`,
			int64(linkRow["created_at"].(float64)), host["id"], hostname, id, editor.ProjectID, id[len(id)-8:], strings.ToLower(slug))
		if link.body != want {
			t.Fatalf("%s\n%s", link.body, want)
		}
		expect(t, call(t, env, nil, "GET", "/go/"+strings.ToLower(slug), nil), 308)
		for field, change := range map[string]m{
			"destination":   {"destination": "ftp://x"},
			"redirect_type": {"redirect_type": "forever"},
			"slug":          {"slug": "no spaces"},
		} {
			body := m{"project_id": editor.ProjectID, "host_id": host["id"], "slug": "x-" + slug, "destination": "https://a.test"}
			for key, value := range change {
				body[key] = value
			}
			got := expect(t, call(t, env, &editor, "POST", "/api/links", body), 422)
			if !strings.Contains(got.body, `"fields":{"`+field+`":`) {
				t.Fatalf("%v: %s", change, got.body)
			}
		}
		disabled := expect(t, call(t, env, &editor, "PUT", "/api/links/"+id, m{"host_id": host["id"], "slug": slug, "destination": "https://coolify.io", "enabled": false}), 200).object(t)
		if disabled["enabled"] != false || disabled["redirect_type"] != "temporary" {
			t.Fatalf("%v", disabled)
		}
		expect(t, call(t, env, nil, "GET", "/go/"+strings.ToLower(slug), nil), 404)
		expect(t, call(t, env, &editor, "DELETE", "/api/links/"+id, nil), 204)
		expect(t, call(t, env, &editor, "GET", "/api/links/"+id, nil), 404)
		expect(t, call(t, env, &editor, "DELETE", "/api/link-hosts/"+host["id"].(string), nil), 204)
	})
}

// The salt key is the zero-padded month. A newer month deletes the older salts and the legacy `secret` key.
func TestSaltRotatesMonthly(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		ctx := context.Background()
		db := env.App.DB
		if _, err := db.ExecContext(ctx, "INSERT INTO insight_settings (key, value) VALUES ('secret', 'old'), ('salt:2000-01', 'older') ON CONFLICT (key) DO NOTHING"); err != nil {
			t.Fatal(err)
		}
		march := time.Date(2099, 3, 15, 0, 0, 0, 0, time.UTC).Unix()
		first, err := insights.LoadSalt(ctx, env.App, march)
		if err != nil {
			t.Fatal(err)
		}
		var stored string
		if err := db.QueryRowContext(ctx, "SELECT value FROM insight_settings WHERE key = 'salt:2099-03'").Scan(&stored); err != nil || stored != first || len(first) < 32 {
			t.Fatalf("%q %q %v", stored, first, err)
		}
		var legacy int64
		if err := db.QueryRowContext(ctx, "SELECT CAST(COUNT(*) AS BIGINT) FROM insight_settings WHERE key IN ('secret', 'salt:2000-01')").Scan(&legacy); err != nil || legacy != 0 {
			t.Fatalf("%d %v", legacy, err)
		}
		if again, err := insights.LoadSalt(ctx, env.App, march+86_400); err != nil || again != first {
			t.Fatalf("%q %v", again, err)
		}
		if _, err := db.ExecContext(ctx, "DELETE FROM insight_settings WHERE key >= 'salt:2099'"); err != nil {
			t.Fatal(err)
		}
	})
}

func TestPruneAnalytics(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		domain := unique("prune") + ".test"
		site := createSite(t, env, &editor, domain)
		siteID := site["id"].(string)
		pageview(t, env, site, "/")
		ctx := context.Background()
		db := env.App.DB
		if _, err := db.ExecContext(ctx, "UPDATE insight_events SET timestamp = 1000 WHERE site_id = $1", siteID); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, "UPDATE insight_visits SET last_at = 1000 WHERE site_id = $1", siteID); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, "UPDATE insight_site_sessions SET day = 0 WHERE site_id = $1", siteID); err != nil {
			t.Fatal(err)
		}
		deleted, err := insights.PruneAnalytics(ctx, db, 2000)
		if err != nil || deleted < 1 {
			t.Fatalf("%d %v", deleted, err)
		}
		for _, table := range []string{"insight_events", "insight_visits", "insight_site_sessions"} {
			var left int64
			if err := db.QueryRowContext(ctx, "SELECT CAST(COUNT(*) AS BIGINT) FROM "+table+" WHERE site_id = $1", siteID).Scan(&left); err != nil || left != 0 {
				t.Fatalf("%s: %d %v", table, left, err)
			}
		}
		if got := expect(t, call(t, env, &editor, "GET", "/api/sites/"+siteID+"/overview", nil), 200).object(t); got["pageviews"] != 1.0 {
			t.Fatalf("the daily rollup went with the raw rows: %v", got)
		}
	})
}

func TestSeedDemo(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		if env.App.DB.Backend() == platform.Postgres {
			t.Skip("the demo public id and slug are fixed, so the seed runs once per database")
		}
		editor := env.EditorSession(t)
		scope := app.DemoScope{WorkspaceID: editor.WorkspaceID, WebsiteProjectID: editor.ProjectID, APIProjectID: editor.ProjectID}
		if err := insights.SeedDemo(context.Background(), env.App, scope); err != nil {
			t.Fatal(err)
		}
		sites := expect(t, call(t, env, &editor, "GET", "/api/sites", nil), 200).json(t).([]any)
		if len(sites) != 1 || sites[0].(map[string]any)["public_id"] != "pub_coollabs_demo" {
			t.Fatalf("%v", sites)
		}
		overview := expect(t, call(t, env, nil, "GET", "/api/public/sites/coollabs/overview", nil), 200).object(t)
		if overview["pageviews"] != 56.0 {
			t.Fatalf("%v", overview["pageviews"])
		}
		link := expect(t, call(t, env, nil, "GET", "/api/public/links/coolify-link/overview", nil), 200).object(t)
		if link["clicks"] != 14.0 {
			t.Fatalf("%v", link["clicks"])
		}
	})
}

func TestALinkDestinationWithAControlCharacterIsRefused(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		link := createLink(t, env, &editor, unique("go")+".brand.test", unique("launch"))
		existing := "/api/links/" + link["id"].(string)
		for _, control := range []rune{'\x00', '\t', '\n', '\r', '\x1b', '\x1f', '\x7f', '\u0080', '\u009f'} {
			message := "Destination cannot contain a control character."
			if control == '\n' || control == '\r' {
				message = "Destination cannot contain a line break."
			}
			for _, request := range []struct{ method, path, slug string }{
				{"POST", "/api/links", unique("other")},
				{"PUT", existing, link["slug"].(string)},
			} {
				got := expect(t, call(t, env, &editor, request.method, request.path, m{
					"project_id": editor.ProjectID, "host_id": link["host_id"], "slug": request.slug,
					"destination": "https://example.org/a" + string(control) + "b",
				}), 422)
				if !strings.Contains(got.body, `"fields":{"destination":"`+message+`"}`) {
					t.Fatalf("%s %q: %s", request.method, control, got.body)
				}
			}
		}
		if kept := expect(t, call(t, env, &editor, "GET", existing, nil), 200).object(t); kept["destination"] != "https://example.org/landing" {
			t.Fatalf("%v", kept["destination"])
		}
		body := m{"project_id": editor.ProjectID, "host_id": link["host_id"], "slug": link["slug"], "destination": " https://example.org/ü?q=1#f\t"}
		updated := expect(t, call(t, env, &editor, "PUT", existing, body), 200).object(t)
		if updated["destination"] != "https://example.org/ü?q=1#f" {
			t.Fatalf("%v", updated["destination"])
		}
	})
}

// apiToken stores an API token of the session's user and returns its secret.
// resources is the JSON resource limit, or "" for none.
func apiToken(t *testing.T, env *apptest.Env, session *apptest.Session, scopes, resources string) string {
	t.Helper()
	secret := app.TokenPrefix + platform.GenerateToken()
	var limit any
	if resources != "" {
		limit = resources
	}
	if _, err := env.App.DB.ExecContext(context.Background(),
		"INSERT INTO api_tokens (id, workspace_id, user_id, name, token_prefix, token_hash, scopes_json, resources_json, created_at) "+
			"VALUES ($1, $2, $3, 'CI', $4, $5, $6, $7, $8)",
		platform.NewID().String(), session.WorkspaceID.String(), session.UserID.String(), secret[:12],
		platform.HashToken(secret), scopes, limit, platform.Now().Millis()); err != nil {
		t.Fatal(err)
	}
	return secret
}

// verifyAll marks every domain of the session's workspace as verified.
func verifyAll(t *testing.T, env *apptest.Env, session *apptest.Session) {
	t.Helper()
	if _, err := env.App.DB.ExecContext(context.Background(), "UPDATE domains SET verified = 1 WHERE workspace_id = $1",
		session.WorkspaceID.String()); err != nil {
		t.Fatal(err)
	}
}

// limitedTo is the resource limit of one project.
func limitedTo(project platform.ID) string {
	return `{"projects":["` + project.String() + `"],"error_apps":[]}`
}

func withToken(t *testing.T, env *apptest.Env, secret, method, path string, body any) response {
	t.Helper()
	return call(t, env, nil, method, path, body, "Authorization", "Bearer "+secret)
}

func ids(t *testing.T, list response) []string {
	t.Helper()
	out := []string{}
	for _, entry := range expect(t, list, 200).json(t).([]any) {
		out = append(out, entry.(map[string]any)["id"].(string))
	}
	return out
}

// addProject adds a second project to the session's workspace.
func addProject(t *testing.T, env *apptest.Env, session *apptest.Session, name string) platform.ID {
	t.Helper()
	id := platform.NewID()
	if _, err := env.App.DB.ExecContext(context.Background(),
		"INSERT INTO projects (id, workspace_id, name, color, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $5)",
		id, session.WorkspaceID, name, "#10b981", platform.Now()); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestALimitedTokenReachesOnlyTheSitesAndLinksOfItsProjects(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		blog := addProject(t, env, &editor, "Blog")
		base := unique("limit") + ".test"
		shopSite := createSite(t, env, &editor, base)
		blogSite := expect(t, call(t, env, &editor, "POST", "/api/sites", m{"project_id": blog, "name": "Blog", "domain": "blog." + base}), 201).object(t)
		blogSiteID := blogSite["id"].(string)
		// A host without a site.
		openHost := createLinkHost(t, env, &editor, "go.shop."+base)
		shopHost := expect(t, call(t, env, &editor, "POST", "/api/link-hosts", m{"hostname": "l." + base, "site_id": shopSite["id"]}), 201).object(t)
		blogHost := expect(t, call(t, env, &editor, "POST", "/api/link-hosts", m{"hostname": "go.blog." + base, "site_id": blogSiteID}), 201).object(t)
		verifyAll(t, env, &editor)
		shopLink := expect(t, call(t, env, &editor, "POST", "/api/links", m{
			"project_id": editor.ProjectID, "host_id": openHost["id"], "slug": unique("shop"), "destination": "https://example.org",
		}), 201).object(t)
		blogLink := expect(t, call(t, env, &editor, "POST", "/api/links", m{
			"project_id": blog, "host_id": blogHost["id"], "slug": unique("blog"), "destination": "https://example.org",
		}), 201).object(t)

		token := apiToken(t, env, &editor, `["insights:read","insights:write","insights:delete"]`, limitedTo(editor.ProjectID))
		equal(t, ids(t, withToken(t, env, token, "GET", "/api/sites", nil)), []string{shopSite["id"].(string)})
		equal(t, ids(t, withToken(t, env, token, "GET", "/api/links", nil)), []string{shopLink["id"].(string)})
		// The host without a site is workspace-wide, so the limit hides it too.
		equal(t, ids(t, withToken(t, env, token, "GET", "/api/link-hosts", nil)), []string{shopHost["id"].(string)})
		expect(t, withToken(t, env, token, "GET", "/api/sites?project="+blog.String(), nil), 404)

		expect(t, withToken(t, env, token, "GET", "/api/sites/"+shopSite["id"].(string), nil), 200)
		for _, path := range []string{
			"/api/sites/" + blogSiteID,
			"/api/sites/" + blogSiteID + "/overview",
			"/api/links/" + blogLink["id"].(string),
		} {
			expect(t, withToken(t, env, token, "GET", path, nil), 404)
		}
		expect(t, withToken(t, env, token, "PUT", "/api/link-hosts/"+blogHost["id"].(string),
			m{"hostname": "go.blog." + base, "site_id": blogSiteID}), 404)

		refused := expect(t, withToken(t, env, token, "POST", "/api/sites", m{"project_id": blog, "name": "Blog", "domain": "blog2." + base}), 403)
		equal(t, refused.object(t)["code"], "resource_not_allowed")
		refused = expect(t, withToken(t, env, token, "POST", "/api/link-hosts", m{"hostname": "go.new." + base}), 403)
		equal(t, refused.object(t)["code"], "resource_not_allowed")
		expect(t, withToken(t, env, token, "POST", "/api/sites", m{"project_id": editor.ProjectID, "name": "Shop", "domain": "shop." + base}), 201)
	})
}

func TestInsightsTokensNeedTheScope(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		site := createSite(t, env, &editor, unique("scope")+".test")
		siteID := site["id"].(string)
		read := apiToken(t, env, &editor, `["insights:read"]`, "")

		expect(t, withToken(t, env, read, "GET", "/api/sites/"+siteID, nil), 200)
		refused := expect(t, withToken(t, env, read, "PUT", "/api/sites/"+siteID, m{"name": "Docs", "domain": site["domain"]}), 403)
		equal(t, refused.object(t)["code"], "missing_scope")
		for _, check := range [][3]string{
			{"GET", "/api/domains", "domains:read"},
			{"DELETE", "/api/sites/" + siteID + "/analytics", "insights:admin"},
		} {
			refused := expect(t, withToken(t, env, read, check[0], check[1], nil), 403)
			equal(t, refused.object(t)["detail"], "This token needs the "+check[2]+" scope.")
		}

		slug := unique("open-stats")
		expect(t, call(t, env, &editor, "PUT", "/api/sites/"+siteID+"/public",
			m{"enabled": true, "slug": slug, "threshold": 0, "sections": []string{}}), 200)
		expect(t, withToken(t, env, read, "GET", "/api/public/sites/"+slug+"/overview", nil), 200)
	})
}

// Domains gate ingest for the whole workspace, so a limited token gets 403.
func TestALimitedTokenCannotReachDomains(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		domain := expect(t, call(t, env, &editor, "POST", "/api/domains", m{"domain": unique("gate") + ".test"}), 201).object(t)
		token := apiToken(t, env, &editor, `["domains:read","domains:write","domains:delete"]`, limitedTo(editor.ProjectID))
		for _, check := range []struct {
			method, path string
			body         any
		}{
			{"GET", "/api/domains", nil},
			{"POST", "/api/domains", m{"domain": unique("more") + ".test"}},
			{"POST", "/api/domains/" + domain["id"].(string) + "/verify", nil},
			{"DELETE", "/api/domains/" + domain["id"].(string), nil},
		} {
			refused := expect(t, withToken(t, env, token, check.method, check.path, check.body), 403)
			equal(t, refused.object(t)["code"], "resource_not_allowed")
		}
		unlimited := apiToken(t, env, &editor, `["domains:read","domains:delete"]`, "")
		equal(t, ids(t, withToken(t, env, unlimited, "GET", "/api/domains", nil)), []string{domain["id"].(string)})
		expect(t, withToken(t, env, unlimited, "DELETE", "/api/domains/"+domain["id"].(string), nil), 204)
	})
}

func TestALimitedTokenResetsOnlyTheAnalyticsOfSitesItSees(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		blog := addProject(t, env, &editor, "Blog")
		base := unique("reset") + ".test"
		shopSite := createSite(t, env, &editor, base)
		blogSite := expect(t, call(t, env, &editor, "POST", "/api/sites", m{"project_id": blog, "name": "Blog", "domain": "blog." + base}), 201).object(t)
		token := apiToken(t, env, &editor, `["insights:admin"]`, limitedTo(editor.ProjectID))

		expect(t, withToken(t, env, token, "DELETE", "/api/sites/"+blogSite["id"].(string)+"/analytics", nil), 404)
		expect(t, withToken(t, env, token, "DELETE", "/api/sites/"+shopSite["id"].(string)+"/analytics", nil), 204)
	})
}

func TestALimitedTokenCannotPutALinkOnAHiddenHost(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		blog := addProject(t, env, &editor, "Blog")
		base := unique("hidden") + ".test"
		shopSite := createSite(t, env, &editor, base)
		blogSite := expect(t, call(t, env, &editor, "POST", "/api/sites", m{"project_id": blog, "name": "Blog", "domain": "blog." + base}), 201).object(t)
		shopHost := expect(t, call(t, env, &editor, "POST", "/api/link-hosts", m{"hostname": "l." + base, "site_id": shopSite["id"]}), 201).object(t)
		blogHost := expect(t, call(t, env, &editor, "POST", "/api/link-hosts", m{"hostname": "go.blog." + base, "site_id": blogSite["id"]}), 201).object(t)
		verifyAll(t, env, &editor)
		token := apiToken(t, env, &editor, `["insights:read","insights:write"]`, limitedTo(editor.ProjectID))
		link := func(host map[string]any, slug string) m {
			return m{"project_id": editor.ProjectID, "host_id": host["id"], "slug": slug, "destination": "https://example.org"}
		}

		// Slugs are unique across the instance, and the Postgres database outlives a run.
		slug := unique("b")
		expect(t, withToken(t, env, token, "POST", "/api/links", link(blogHost, unique("a"))), 404)
		created := expect(t, withToken(t, env, token, "POST", "/api/links", link(shopHost, slug)), 201).object(t)
		path := "/api/links/" + created["id"].(string)
		expect(t, withToken(t, env, token, "PUT", path, link(blogHost, slug)), 404)
		equal(t, expect(t, withToken(t, env, token, "GET", path, nil), 200).object(t)["host_id"], shopHost["id"])
	})
}

func equal(t *testing.T, got, want any) {
	t.Helper()
	if jsonText(t, got) != jsonText(t, want) {
		t.Fatalf("got %s, want %s", jsonText(t, got), jsonText(t, want))
	}
}

func TestALatePostHogEventLandsOnItsOwnDayAndVisit(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		domain := unique("late") + ".test"
		site := createSite(t, env, &editor, domain)
		now := time.Now().UTC()
		send := func(at time.Time, path string) {
			expect(t, call(t, env, nil, "POST", "/api/posthog/i/v1/analytics/events", m{
				"created_at": now.Format(time.RFC3339),
				"batch": []any{m{"event": "$pageview", "timestamp": at.Format(time.RFC3339),
					"properties": m{"$current_url": "https://" + domain + path}}},
			}, "Origin", "https://"+domain, "Authorization", "Bearer "+site["public_id"].(string)), 200)
		}
		send(now, "/now")
		send(now.AddDate(0, 0, -2), "/offline")

		ctx := context.Background()
		days := map[string]int64{}
		var visits int64
		err := env.App.DB.QueryRowContext(ctx, "SELECT CAST(COUNT(DISTINCT visit_id) AS BIGINT) FROM insight_events WHERE site_id = $1", site["id"]).Scan(&visits)
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{"/now", "/offline"} {
			var timestamp, pageviews int64
			if err := env.App.DB.QueryRowContext(ctx,
				"SELECT e.timestamp, d.pageviews FROM insight_events e JOIN insight_daily d ON d.site_id = e.site_id "+
					"AND d.day = e.timestamp - e.timestamp % 86400 WHERE e.site_id = $1 AND e.pathname = $2",
				site["id"], path).Scan(&timestamp, &pageviews); err != nil {
				t.Fatal(path, err)
			}
			if pageviews != 1 {
				t.Fatalf("%s: %d page views on its day", path, pageviews)
			}
			days[path] = timestamp / 86400
		}
		if days["/now"]-days["/offline"] != 2 || visits != 2 {
			t.Fatalf("days = %v, visits = %d", days, visits)
		}
		var bounces, totalTime int64
		if err := env.App.DB.QueryRowContext(ctx, "SELECT CAST(SUM(bounces) AS BIGINT), CAST(SUM(total_time) AS BIGINT) FROM insight_daily WHERE site_id = $1",
			site["id"]).Scan(&bounces, &totalTime); err != nil {
			t.Fatal(err)
		}
		if bounces != 2 || totalTime != 0 {
			t.Fatalf("bounces = %d, total time = %d", bounces, totalTime)
		}
	})
}

// An SDK resends a batch whose answer it did not get, with the same uuids.
func TestAResentPostHogBatchIsCountedOnce(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		domain := unique("resend") + ".test"
		site := createSite(t, env, &editor, domain)
		siteID := site["id"].(string)
		send := func(batch ...any) {
			expect(t, call(t, env, nil, "POST", "/api/posthog/i/v1/analytics/events", m{"batch": batch},
				"Origin", "https://"+domain, "Authorization", "Bearer "+site["public_id"].(string)), 200)
		}
		event := func(name, uuid string) m {
			return m{"event": name, "uuid": uuid, "properties": m{"$current_url": "https://" + domain + "/"}}
		}
		pageview := event("$pageview", "0193a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b")
		signup := event("signup", "0193a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5c")
		send(pageview, signup)
		send(pageview, signup)
		// A repeat inside one batch, and in another case than the first.
		again := event("$pageview", "0193A1B2-C3D4-7E5F-8A9B-0C1D2E3F4A5D")
		send(again, again, event("$pageview", "0193a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5d"))
		// Without a valid uuid an event is always new.
		send(event("$pageview", "not-a-uuid"), event("$pageview", "not-a-uuid"))

		ctx := context.Background()
		var events, uuids, pageviews, customs, visits, visitPageviews, visitEvents int64
		if err := env.App.DB.QueryRowContext(ctx,
			"SELECT CAST(COUNT(*) AS BIGINT), CAST(COUNT(uuid) AS BIGINT) FROM insight_events WHERE site_id = $1",
			siteID).Scan(&events, &uuids); err != nil {
			t.Fatal(err)
		}
		if err := env.App.DB.QueryRowContext(ctx,
			"SELECT CAST(SUM(pageviews) AS BIGINT), CAST(SUM(events) AS BIGINT), CAST(SUM(visits) AS BIGINT) FROM insight_daily WHERE site_id = $1",
			siteID).Scan(&pageviews, &customs, &visits); err != nil {
			t.Fatal(err)
		}
		if err := env.App.DB.QueryRowContext(ctx,
			"SELECT CAST(SUM(pageviews) AS BIGINT), CAST(SUM(events) AS BIGINT) FROM insight_visits WHERE site_id = $1",
			siteID).Scan(&visitPageviews, &visitEvents); err != nil {
			t.Fatal(err)
		}
		if events != 5 || uuids != 3 || pageviews != 4 || customs != 1 || visits != 1 || visitPageviews != 4 || visitEvents != 1 {
			t.Fatalf("events = %d, uuids = %d, daily = %d/%d/%d, visit = %d/%d",
				events, uuids, pageviews, customs, visits, visitPageviews, visitEvents)
		}
		counts := expect(t, call(t, env, &editor, "GET", "/api/sites/"+siteID, nil), 200).object(t)["intake"].(map[string]any)
		if counts["stored"] != 5.0 || counts["dropped"] != 0.0 {
			t.Fatalf("%v", counts)
		}
	})
}

// TestConvexChecksAPostHogTokenAtDecide: Convex posts the token of a new
// PostHog log stream to `/decide` at the host's root and fails the stream on
// any 4xx, so a site's public id must pass and anything else must not.
func TestConvexChecksAPostHogTokenAtDecide(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		site := createSite(t, env, &editor, unique("decide")+".test")
		for _, path := range []string{"/decide?v=3", "/decide/", "/api/posthog/decide", "/api/posthog/decide/?v=3"} {
			for _, key := range []string{"api_key", "token"} {
				got := expect(t, call(t, env, nil, "POST", path, m{key: site["public_id"], "distinct_id": "convex-verification"}), 200)
				if !strings.Contains(got.body, `"featureFlags":{}`) {
					t.Fatalf("%s: %s", path, got.body)
				}
			}
			expect(t, call(t, env, nil, "POST", path, m{"api_key": "pub_nope", "distinct_id": "convex-verification"}), 401)
			expect(t, call(t, env, nil, "POST", path, m{"distinct_id": "convex-verification"}), 401)
			expect(t, call(t, env, nil, "POST", path, nil), 401)
		}
	})
}

func TestPostHogScriptsLoadFromTheIntake(t *testing.T) {
	env := apptest.New(t)
	script := func(path string, status int) response {
		t.Helper()
		got := expect(t, call(t, env, nil, "GET", "/api/posthog/static/"+path, nil), status)
		if status == 200 {
			for name, want := range map[string]string{
				"Content-Type": "application/javascript; charset=utf-8", "Cache-Control": "public, max-age=86400",
				"X-Content-Type-Options": "nosniff",
			} {
				if value := got.header.Get(name); value != want {
					t.Fatalf("%s %s: %q", path, name, value)
				}
			}
		}
		return got
	}
	if body := script("array.js", 200).body; !strings.Contains(body, "posthog") || len(body) < 100_000 {
		t.Fatalf("array.js: %d bytes", len(body))
	}
	vitals := script("1.2.3/web-vitals.js", 200).body
	if !strings.Contains(vitals, "postHogWebVitalsCallbacks") {
		t.Fatalf("web-vitals.js: %.200s", vitals)
	}
	if body := script("web-vitals.js?v=1.2.3", 200).body; body != vitals {
		t.Fatal("web-vitals.js differs without the version in the path")
	}
	if body := script("1.457.2-beta.1/web-vitals-with-attribution.js", 200).body; body == vitals || !strings.Contains(body, "postHogWebVitalsCallbacks") {
		t.Fatalf("web-vitals-with-attribution.js: %.200s", body)
	}
	if body := script("1.457.10/lazy-recorder.js", 200).body; !strings.Contains(body, "initSessionRecording") || len(body) < 100_000 {
		t.Fatalf("lazy-recorder.js: %d bytes", len(body))
	}
	for _, path := range []string{"1.456.2/surveys.js", "surveys.js?v=1.456.2", "recorder.js"} {
		if got := script(path, 200); got.body != "" || got.header.Get("Content-Length") != "0" {
			t.Fatalf("%s: %q", path, got.body)
		}
	}
	head := expect(t, call(t, env, nil, "HEAD", "/api/posthog/static/array.js", nil), 200)
	if head.body != "" || head.header.Get("Content-Type") != "application/javascript; charset=utf-8" {
		t.Fatalf("HEAD: %q %v", head.body, head.header)
	}
	for _, path := range []string{"abc/x.js", "1.2/x.js", "..%2Fx.js", "1.2.3/..%2Fx.js", "a/b/c.js", "1.2.3/a/b.js", "array.css", "1.2.3/", "x%20y.js"} {
		script(path, 404)
	}
	expect(t, call(t, env, nil, "POST", "/api/posthog/static/array.js", nil), 405)
}

// A batch is stored in one transaction. It must count what the same events
// count when each arrives alone: a later event joins the visit of an earlier
// one, a visitor counts once a day for each value, and a uuid counts once.
func TestAPostHogBatchCountsLikeItsEventsSentOneByOne(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		now := time.Now().UTC()
		events := func(domain string) []any {
			event := func(name, uuid string, ago time.Duration, path string, properties m) m {
				if properties == nil {
					properties = m{}
				}
				properties["$current_url"] = "https://" + domain + path
				return m{"event": name, "uuid": "0193a1b2-c3d4-7e5f-8a9b-0000000000" + uuid,
					"timestamp": now.Add(-ago).Format(time.RFC3339), "properties": properties}
			}
			return []any{
				event("$pageview", "01", 50*time.Hour, "/offline", m{"$referrer": "https://news.example.org/a"}),
				event("$pageview", "02", 3*time.Hour, "/", m{"$referrer": "https://news.example.org/a"}),
				event("$pageview", "03", 3*time.Hour-time.Minute, "/pricing", nil),
				event("$pageview", "03", 3*time.Hour-time.Minute, "/pricing", nil),
				event("signup", "04", 3*time.Hour-2*time.Minute, "/pricing", m{"plan": "pro"}),
				event("$web_vitals", "05", 3*time.Hour-2*time.Minute, "/pricing", m{"$web_vitals_LCP_value": 1800.5}),
				event("$pageview", "06", time.Hour, "/", nil),
				// Late: before the visit that the event above started.
				event("$pageview", "07", 2*time.Hour, "/docs", m{"$referrer": "https://search.example.com/"}),
				event("$pageview", "02", 3*time.Hour, "/", nil),
				event("$pageview", "08", 59*time.Minute, "/pricing", nil),
			}
		}
		report := func(send func(domain, publicID string, batch []any)) string {
			domain := unique("batch") + ".test"
			site := createSite(t, env, &editor, domain)
			siteID := site["id"].(string)
			send(domain, site["public_id"].(string), events(domain))
			out := []any{}
			overview := expect(t, call(t, env, &editor, "GET", "/api/sites/"+siteID+"/overview", nil), 200).object(t)
			delete(overview, "from")
			delete(overview, "to")
			out = append(out, overview)
			for _, dimension := range []string{"path", "referrer", "browser", "os", "device"} {
				out = append(out, expect(t, call(t, env, &editor, "GET", "/api/sites/"+siteID+"/breakdown/"+dimension, nil), 200).object(t)["rows"])
			}
			visitors := expect(t, call(t, env, &editor, "GET", "/api/sites/"+siteID+"/visitors", nil), 200).object(t)["rows"].([]any)
			for _, visitor := range visitors {
				delete(visitor.(map[string]any), "id")
			}
			out = append(out, visitors, expect(t, call(t, env, &editor, "GET", "/api/sites/"+siteID, nil), 200).object(t)["intake"])
			var used int64
			if err := env.App.DB.QueryRowContext(context.Background(),
				"SELECT CAST(COALESCE(SUM(count), 0) AS BIGINT) FROM ingest_usage WHERE kind = 'analytics' AND subject_id = $1", siteID).Scan(&used); err != nil {
				t.Fatal(err)
			}
			return strings.ReplaceAll(jsonText(t, append(out, used)), domain, "site.test")
		}
		post := func(domain, publicID string, batch []any) {
			expect(t, call(t, env, nil, "POST", "/api/posthog/batch/", m{"batch": batch},
				"Origin", "https://"+domain, "Authorization", "Bearer "+publicID), 200)
		}
		together := report(post)
		alone := report(func(domain, publicID string, batch []any) {
			for _, event := range batch {
				post(domain, publicID, []any{event})
			}
		})
		if together != alone {
			t.Fatalf("one batch:\n%s\none by one:\n%s", together, alone)
		}
		if !strings.Contains(together, `"pageviews":6`) || !strings.Contains(together, `"visits":4`) || !strings.Contains(together, `"stored":8`) {
			t.Fatalf("%s", together)
		}
	})
}

// One event that fails does not undo or stop the others of its batch, and the
// batch fails only when nothing of it was stored.
func TestAPostHogBatchKeepsTheEventsAroundOneThatFails(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		domain := unique("partial") + ".test"
		site := createSite(t, env, &editor, domain)
		siteID := site["id"].(string)
		post := func(paths ...string) response {
			batch := []any{}
			for _, path := range paths {
				batch = append(batch, m{"event": "$pageview", "properties": m{"$current_url": "https://" + domain + path, "title": "T" + path}})
			}
			return call(t, env, nil, "POST", "/api/posthog/batch/", m{"batch": batch},
				"Origin", "https://"+domain, "Authorization", "Bearer "+site["public_id"].(string))
		}
		paths := func() string {
			rows := expect(t, call(t, env, &editor, "GET", "/api/sites/"+siteID+"/breakdown/path", nil), 200).object(t)["rows"].([]any)
			names := []string{}
			for _, row := range rows {
				names = append(names, fmt.Sprintf("%v=%v", row.(map[string]any)["label"], row.(map[string]any)["count"]))
			}
			return strings.Join(names, " ")
		}
		// Postgres refuses a NUL in a text, and SQLite stores it.
		expect(t, post("/a", "/nul\x00", "/b"), 200)
		if got := paths(); !strings.Contains(got, "/a=1") || !strings.Contains(got, "/b=1") {
			t.Fatalf("paths = %q", got)
		}
		used := expect(t, call(t, env, &editor, "GET", "/api/sites/"+siteID, nil), 200).object(t)["used_today"].(float64)
		expect(t, call(t, env, &editor, "PUT", "/api/sites/"+siteID+"/quota", m{"daily_quota": used + 2}), 200)
		expect(t, post("/c", "/d", "/e", "/f"), 200)
		if got := paths(); !strings.Contains(got, "/c=1") || !strings.Contains(got, "/d=1") || strings.Contains(got, "/e") || strings.Contains(got, "/f") {
			t.Fatalf("paths = %q", got)
		}
		refused := expect(t, post("/g", "/h"), 429)
		if refused.header.Get("Retry-After") == "" {
			t.Fatalf("%v", refused.header)
		}
		detail := expect(t, call(t, env, &editor, "GET", "/api/sites/"+siteID, nil), 200).object(t)
		intake := detail["intake"].(map[string]any)
		if detail["used_today"] != used+2 || intake["stored"] != used+2 || intake["dropped"].(float64) < 4 {
			t.Fatalf("used = %v, intake = %v", detail["used_today"], intake)
		}
	})
}

// The visitor list reads the newest sessions first. It must return the same
// rows as grouping every session of the window, also when the newest events
// all come from a few sessions.
func TestVisitorsMatchEveryGroupedSession(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		now := time.Now().Unix()
		insert := func(siteID, session string, count, newest int64, eventType string) {
			t.Helper()
			_, err := env.App.DB.ExecContext(context.Background(),
				"INSERT INTO insight_events (id, site_id, timestamp, event_type, session_id) "+
					"WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i < $1 - 1) "+
					"SELECT CAST($2 AS TEXT) || CAST(i AS TEXT), CAST($3 AS TEXT), $4 - i, CAST($5 AS TEXT), CAST($6 AS TEXT) FROM n",
				count, fmt.Sprint(siteID, session, eventType, newest, "-"), siteID, newest, eventType, session)
			if err != nil {
				t.Fatal(err)
			}
		}
		grouped := func(siteID string) string {
			t.Helper()
			rows := []any{}
			result, err := env.App.DB.QueryContext(context.Background(), "SELECT session_id, CAST(MIN(timestamp) AS BIGINT), CAST(MAX(timestamp) AS BIGINT), "+
				"CAST(SUM(CASE WHEN event_type = 'pageview' THEN 1 ELSE 0 END) AS BIGINT), "+
				"CAST(SUM(CASE WHEN event_type NOT IN ('pageview', 'performance') THEN 1 ELSE 0 END) AS BIGINT) "+
				"FROM insight_events WHERE site_id = $1 AND session_id IS NOT NULL AND timestamp >= $2 AND timestamp <= $3 "+
				"GROUP BY session_id ORDER BY MAX(timestamp) DESC LIMIT 100", siteID, now-30*86_400, now)
			if err != nil {
				t.Fatal(err)
			}
			defer result.Close()
			for result.Next() {
				var id string
				var firstSeen, lastSeen, views, events int64
				if err := result.Scan(&id, &firstSeen, &lastSeen, &views, &events); err != nil {
					t.Fatal(err)
				}
				rows = append(rows, m{"id": id, "first_seen": firstSeen, "last_seen": lastSeen, "views": views, "events": events})
			}
			if err := result.Err(); err != nil {
				t.Fatal(err)
			}
			return jsonText(t, rows)
		}
		listed := func(siteID string) string {
			return jsonText(t, expect(t, call(t, env, &editor, "GET", "/api/sites/"+siteID+"/visitors", nil), 200).object(t)["rows"])
		}

		many := createSite(t, env, &editor, unique("many")+".test")["id"].(string)
		for k := range int64(150) {
			session := fmt.Sprintf("s%03d", k)
			insert(many, session, k%4+1, now-k*60, "pageview")
			insert(many, session, k%3, now-k*60-30, "signup")
			insert(many, session, 1, now-k*60-40, "performance")
		}
		insert(many, "s000", 5, now-40*86_400, "pageview")

		busy := createSite(t, env, &editor, unique("busy")+".test")["id"].(string)
		insert(busy, "busy", 10_050, now, "pageview")
		insert(busy, "early", 2, now-20_000, "signup")
		insert(busy, "earlier", 3, now-30_000, "pageview")

		for _, siteID := range []string{many, busy} {
			if got, want := listed(siteID), grouped(siteID); got != want {
				t.Fatalf("got  %.300s\nwant %.300s", got, want)
			}
		}
		if rows := strings.Count(listed(many), `"id"`); rows != 100 {
			t.Fatalf("many: %d rows, want 100", rows)
		}
		if rows := strings.Count(listed(busy), `"id"`); rows != 3 {
			t.Fatalf("busy: %d rows, want 3", rows)
		}
	})
}
