package insights

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
)

// trackerSHA256 pins the bytes of data.js. Sites embed this script, so its
// wire format is a promise to every page that already loads it.
const trackerSHA256 = "4e52fbd9fc389f1dff729dc63184622c17fa2a3a174f11e3218965845d805978"

var cors = map[string]string{
	"Access-Control-Allow-Origin":  "*",
	"Access-Control-Allow-Methods": "GET, POST, OPTIONS",
	"Access-Control-Allow-Headers": "content-type",
	"Access-Control-Max-Age":       "86400",
}

func wantHeaders(t *testing.T, r *harness.Response, want map[string]string) {
	t.Helper()
	for name, value := range want {
		if got := r.Header.Values(name); len(got) != 1 || got[0] != value {
			t.Fatalf("%s %s: header %s = %q, want %q", r.Method, r.Path, name, got, value)
		}
	}
}

// fetchHit sends a body the way tracker.js does: fetch POST, credentials
// omitted, content-type application/json, from the tracked page's origin.
func fetchHit(s *harness.Server, origin, body string) *harness.Response {
	return s.Anon().Send(harness.Req{
		Method: "POST",
		Path:   "/api/receive",
		Body:   body,
		Header: map[string]string{
			"Content-Type":    "application/json",
			"Origin":          origin,
			"Referer":         origin + "/",
			"User-Agent":      browser,
			"Sec-Fetch-Mode":  "cors",
			"Sec-Fetch-Site":  "cross-site",
			"Accept-Language": "en-US",
		},
	})
}

// payload mirrors tracker.js: JSON.stringify({ type, ...payload(), ...extra }).
func payload(kind, site, url, referrer, extra string) string {
	ref := "null"
	if referrer != "" {
		ref = fmt.Sprintf("%q", referrer)
	}
	return fmt.Sprintf(`{"type":%q,"site":%q,"url":%q,"referrer":%s,"title":"Docs","hostname":"coolify.io","screen":"1920x1080","language":"en-US"%s}`,
		kind, site, url, ref, extra)
}

func wantAccepted(t *testing.T, r *harness.Response) {
	t.Helper()
	r.Expect(202)
	if len(r.Body) != 0 {
		t.Fatalf("202 body = %q, want empty", r.Body)
	}
	wantHeaders(t, r, cors)
}

func TestTrackerScriptIsServedWithCacheAndCors(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	r := s.Anon().Get("/data.js").Expect(200)
	wantHeaders(t, r, cors)
	wantHeaders(t, r, map[string]string{
		"Content-Type":  "application/javascript; charset=utf-8",
		"Cache-Control": "public, max-age=3600",
	})
	sum := sha256.Sum256(r.Body)
	if got := hex.EncodeToString(sum[:]); got != trackerSHA256 {
		t.Fatalf("data.js sha256 = %s, want %s (%d bytes)", got, trackerSHA256, len(r.Body))
	}
	for _, part := range []string{
		"new URL('/api/receive', script.src)",
		"headers: { 'content-type': 'application/json' }",
		"credentials: 'omit'",
		"window.owleeEvent = track",
	} {
		if !strings.Contains(r.Text(), part) {
			t.Fatalf("data.js lacks %q", part)
		}
	}

	head := s.Anon().Send(harness.Req{Method: "HEAD", Path: "/data.js"}).Expect(200)
	wantHeaders(t, head, map[string]string{"Content-Type": "application/javascript; charset=utf-8"})

	pre := s.Anon().Send(harness.Req{Method: "OPTIONS", Path: "/data.js", Header: map[string]string{
		"Origin": "https://coolify.io", "Access-Control-Request-Method": "GET",
	}}).Expect(204)
	wantHeaders(t, pre, cors)
	if len(pre.Body) != 0 {
		t.Fatalf("preflight body = %q", pre.Body)
	}
}

func TestTrackerHitsAsTheScriptSendsThem(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	site := createSite(editor, "coolify.io")
	siteID, pub := site.Str("id"), site.Str("public_id")
	origin := "https://coolify.io"

	pre := s.Anon().Send(harness.Req{Method: "OPTIONS", Path: "/api/receive", Header: map[string]string{
		"Origin":                         origin,
		"Access-Control-Request-Method":  "POST",
		"Access-Control-Request-Headers": "content-type",
		"User-Agent":                     browser,
	}}).Expect(204)
	wantHeaders(t, pre, cors)
	if len(pre.Body) != 0 {
		t.Fatalf("preflight body = %q", pre.Body)
	}

	first := "https://coolify.io/docs?utm_source=github"
	wantAccepted(t, fetchHit(s, origin, payload("pageview", pub, first, "https://github.com/coollabsio/coolify", "")))
	// history.pushState: the previous URL becomes the referrer.
	second := "https://coolify.io/pricing"
	wantAccepted(t, fetchHit(s, origin, payload("pageview", pub, second, first, "")))
	wantAccepted(t, fetchHit(s, origin, payload("signup", pub, second, first, `,"data":{"plan":"pro","seats":3}`)))
	// owleeEvent(name) with no data: JSON.stringify drops data: undefined.
	wantAccepted(t, fetchHit(s, origin, payload("cta_click", pub, second, first, "")))
	wantAccepted(t, fetchHit(s, origin, payload("performance", pub, second, first, `,"vitals":{"ttfb":120.5,"fcp":300,"lcp":900,"cls":0.02,"inp":40}`)))
	wantAccepted(t, fetchHit(s, origin, payload("pageview", pub, "https://coolify.io/", "", "")))

	base := "/api/sites/" + siteID
	// A second view of /pricing breaks the count tie, which has no defined order.
	wantAccepted(t, fetchHit(s, origin, payload("pageview", pub, second, "https://coolify.io/", "")))
	editor.Get(base+"/breakdown/path").Expect(200).Eq("rows.0", map[string]any{"label": "/pricing", "count": 2, "visitors": 1})
	paths := editor.Get(base + "/breakdown/path")
	if got := []any{paths.At("rows.1.label"), paths.At("rows.2.label")}; !harness.JSONEqual(got, []string{"/docs", "/"}) && !harness.JSONEqual(got, []string{"/", "/docs"}) {
		t.Fatalf("other paths = %v", got)
	}
	editor.Get(base+"/breakdown/referrer").Expect(200).Eq("rows", []any{
		map[string]any{"label": "github.com", "count": 1, "visitors": 1},
	})
	editor.Get(base+"/breakdown/utm_source").Expect(200).Eq("rows", []any{
		map[string]any{"label": "github", "count": 1, "visitors": 1},
	})
	editor.Get(base+"/breakdown/screen").Expect(200).Eq("rows.0.label", "1920x1080").Eq("rows.0.count", 4)
	editor.Get(base+"/breakdown/language").Expect(200).Eq("rows.0.label", "en-US").Eq("rows.0.count", 4)
	editor.Get(base+"/breakdown/title").Expect(200).Eq("rows.0.label", "Docs")
	editor.Get(base+"/breakdown/browser").Expect(200).Eq("rows.0.label", "Chrome")
	editor.Get(base+"/overview").Expect(200).Eq("pageviews", 4).Eq("events", 2).Eq("visitors", 1)
	events := editor.Get(base+"/events").Expect(200).Eq("total", 2)
	names := map[any]bool{events.At("rows.0.name"): true, events.At("rows.1.name"): true}
	if !names["signup"] || !names["cta_click"] || events.Len("rows") != 2 {
		t.Fatalf("custom events = %s", events.Text())
	}
	events.Eq("rows.0.count", 1).Eq("rows.0.visitors", 1).Eq("rows.1.count", 1)
	editor.Get(base+"/events/signup/properties").Expect(200).Eq("rows", []any{
		map[string]any{"key": "plan", "values": []any{map[string]any{"label": "pro", "count": 1}}},
		map[string]any{"key": "seats", "values": []any{map[string]any{"label": "3", "count": 1}}},
	})
	vital := func(metric string, p75 float64) map[string]any {
		return map[string]any{"device": "Desktop", "metric": metric, "p75": p75, "samples": 1}
	}
	editor.Get(base+"/vitals").Expect(200).Eq("rows", []any{
		vital("cls", 0.02), vital("fcp", 300), vital("inp", 40), vital("lcp", 900), vital("ttfb", 120.5),
	})
	editor.Get(base).Expect(200).Eq("pageviews_24h", 4).Eq("visitors_24h", 1).Eq("intake.stored", 7).Eq("intake.dropped", 0)
}

func TestTrackerHitWithAPlainTextBodyIsAccepted(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	site := createSite(editor, "coolify.io")
	r := s.Anon().Send(harness.Req{
		Method: "POST",
		Path:   "/api/receive",
		Body:   payload("pageview", site.Str("public_id"), "https://coolify.io/beacon", "", ""),
		Header: map[string]string{"Content-Type": "text/plain;charset=UTF-8", "Origin": "https://coolify.io", "User-Agent": browser},
	})
	wantAccepted(t, r)
	editor.Get("/api/sites/"+site.Str("id")+"/breakdown/path").Expect(200).Eq("rows.0.label", "/beacon")
}

func TestRejectedHitsCarryCorsAndAProblem(t *testing.T) {
	t.Parallel()
	s := harness.Start(t, harness.Env("OWLEE_ANALYTICS_MAX_BODY_BYTES", "512"))
	editor := s.Editor()
	site := createSite(editor, "coolify.io")
	pub := site.Str("public_id")
	origin := "https://coolify.io"
	for _, c := range []struct {
		name, body string
		status     int
		code       string
		field      string
		detail     string
	}{
		{"unknown site", payload("pageview", "pub_nope", origin+"/", "", ""), 422, "validation_failed", "fields.site", "Unknown site."},
		{"broken json", `{"type":"pageview",`, 422, "validation_failed", "fields.body", "Event JSON is invalid."},
		{"bad type", payload("sign up!", pub, origin+"/", "", ""), 422, "validation_failed", "fields.type", "Invalid event type."},
		{"too large", payload("pageview", pub, origin+"/"+strings.Repeat("a", 600), "", ""), 413, "payload_too_large", "detail", "Event is larger than the configured limit."},
	} {
		r := fetchHit(s, origin, c.body)
		r.Problem(c.status, c.code).Eq(c.field, c.detail)
		wantHeaders(t, r, cors)
	}
	r := fetchHit(s, "https://evil.test", payload("pageview", pub, "https://evil.test/", "", ""))
	r.Problem(403, "forbidden").Eq("detail", "Origin is not allowed for this site.")
	wantHeaders(t, r, cors)
	editor.Get("/api/sites/"+site.Str("id")).Expect(200).Eq("intake.stored", 0).Eq("pageviews_24h", 0)
}

func TestOriginRulesForAHit(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	site := createSite(editor, "coolify.io")
	pub := site.Str("public_id")
	hit := func(header map[string]string) int {
		h := map[string]string{"Content-Type": "application/json", "User-Agent": browser}
		for k, v := range header {
			h[k] = v
		}
		return s.Anon().Send(harness.Req{Method: "POST", Path: "/api/receive", Body: payload("pageview", pub, "https://coolify.io/", "", ""), Header: h}).Status
	}
	for _, c := range []struct {
		name   string
		header map[string]string
		want   int
	}{
		{"site origin", map[string]string{"Origin": "https://coolify.io"}, 202},
		{"subdomain", map[string]string{"Origin": "https://www.coolify.io"}, 202},
		{"origin with port", map[string]string{"Origin": "https://coolify.io:8443"}, 202},
		{"referer without origin", map[string]string{"Referer": "https://docs.coolify.io/page"}, 202},
		{"lookalike", map[string]string{"Origin": "https://evilcoolify.io"}, 403},
		{"origin wins over referer", map[string]string{"Origin": "https://evil.test", "Referer": "https://coolify.io/"}, 403},
		{"neither header", map[string]string{"Origin": ""}, 403},
		{"localhost in development", map[string]string{"Origin": "http://localhost:3000"}, 202},
		{"loopback in development", map[string]string{"Origin": "http://127.0.0.1:5173"}, 202},
	} {
		if got := hit(c.header); got != c.want {
			t.Fatalf("%s: status %d, want %d", c.name, got, c.want)
		}
	}
	editor.Get("/api/sites/"+site.Str("id")).Expect(200).Eq("pageviews_24h", 6)

	hostID := editor.Post("/api/link-hosts", map[string]any{"hostname": "coolify.dev", "site_id": site.Str("id")}).Expect(201).Str("id")
	if got := hit(map[string]string{"Origin": "https://coolify.dev"}); got != 202 {
		t.Fatalf("a link host of the site: status %d", got)
	}
	editor.Put("/api/link-hosts/"+hostID, map[string]any{"hostname": "coolify.dev", "site_id": site.Str("id"), "enabled": false}).Expect(200)
	if got := hit(map[string]string{"Origin": "https://coolify.dev"}); got != 403 {
		t.Fatalf("a disabled link host: status %d", got)
	}

	// A site that accepts events from apps and servers takes a hit with
	// neither header, and still checks an Origin that is sent.
	site.Eq("accept_without_origin", false)
	editor.Put("/api/sites/"+site.Str("id")+"/origin", map[string]any{"accept_without_origin": true}).Expect(200).
		Eq("accept_without_origin", true)
	if got := hit(map[string]string{"Origin": ""}); got != 202 {
		t.Fatalf("neither header, accepted without origin: status %d", got)
	}
	if got := hit(map[string]string{"Origin": "https://evil.test"}); got != 403 {
		t.Fatalf("another origin, accepted without origin: status %d", got)
	}
}

func TestLocalhostHitsFollowOwleeIngestAllowLocalhost(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		opts []harness.Option
		want int
	}{
		{"development default", nil, 202},
		{"development off", []harness.Option{harness.Env("OWLEE_INGEST_ALLOW_LOCALHOST", "false")}, 403},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := harness.Start(t, c.opts...)
			editor := s.Editor()
			site := createSite(editor, "coolify.io")
			for _, origin := range []string{"http://localhost:3000", "http://127.0.0.1:8080", "http://[::1]:8080"} {
				r := fetchHit(s, origin, payload("pageview", site.Str("public_id"), origin+"/", "", ""))
				if r.Status != c.want {
					t.Fatalf("%s: status %d, want %d\n%s", origin, r.Status, c.want, r.Text())
				}
			}
			if c.want == 403 {
				fetchHit(s, "https://coolify.io", payload("pageview", site.Str("public_id"), "https://coolify.io/", "", "")).Expect(202)
			}
		})
	}
}

func TestProductionCollectsOnlyForAVerifiedDomain(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name      string
		localhost string
		want      int
	}{
		{"localhost refused by default", "", 403},
		{"localhost allowed by env", "true", 202},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			opts := []harness.Option{harness.Production()}
			if c.localhost != "" {
				opts = append(opts, harness.Env("OWLEE_INGEST_ALLOW_LOCALHOST", c.localhost))
			}
			s := harness.Start(t, opts...)
			editor := s.Editor()
			site := createSite(editor, "coolify.io").Eq("verified", false).Missing("verify_name")
			siteID, pub := site.Str("id"), site.Str("public_id")
			domain := listed(t, editor, "/api/domains", "domain", "coolify.io")
			if harness.At(domain, "verify_name") != "_owlee-verify.coolify.io" || harness.At(domain, "verified") != false {
				t.Fatalf("domain = %s", harness.Show(domain))
			}
			if v, _ := harness.At(domain, "verify_value").(string); !strings.HasPrefix(v, "owlee-verify=") || len(v) <= len("owlee-verify=") {
				t.Fatalf("verify_value = %q", v)
			}
			domainID, _ := harness.At(domain, "id").(string)

			fetchHit(s, "https://coolify.io", payload("pageview", pub, "https://coolify.io/", "", "")).
				Problem(403, "forbidden").Eq("detail", "Verify this domain before it can collect analytics.")
			fetchHit(s, "https://evil.test", payload("pageview", pub, "https://evil.test/", "", "")).
				Problem(403, "forbidden").Eq("detail", "Origin is not allowed for this site.")
			editor.Post("/api/domains/"+domainID+"/verify", nil).Problem(400, "bad_request")

			// hook: sql the TXT lookup uses the system resolver, which a test cannot answer
			s.Exec("UPDATE domains SET verified = 1 WHERE id = $1", domainID)
			wantAccepted(t, fetchHit(s, "https://coolify.io", payload("pageview", pub, "https://coolify.io/", "", "")))
			local := fetchHit(s, "http://localhost:3000", payload("pageview", pub, "http://localhost:3000/", "", ""))
			if local.Status != c.want {
				t.Fatalf("localhost: status %d, want %d\n%s", local.Status, c.want, local.Text())
			}
			want := 1
			if c.want == 202 {
				want = 2
			}
			editor.Get("/api/sites/"+siteID+"/overview").Expect(200).Eq("pageviews", want)
			editor.Get("/api/sites/"+siteID).Expect(200).Eq("verified", true)
		})
	}
}
