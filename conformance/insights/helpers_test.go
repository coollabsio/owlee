package insights

import (
	"encoding/json"
	"strconv"
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
)

const (
	browser = "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_5) AppleWebKit/537.36 Chrome/128.0.0.0 Safari/537.36"
	bot     = "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)"
)

func createSite(c *harness.Client, domain string) *harness.Response {
	return c.Post("/api/sites", map[string]any{"project_id": c.Project, "name": "Docs", "domain": domain}).Expect(201)
}

// receive posts one tracker event. An empty origin sends no Origin header.
func receive(s *harness.Server, body any, origin, ua string) *harness.Response {
	raw, ok := body.(string)
	if !ok {
		data, err := json.Marshal(body)
		if err != nil {
			panic(err)
		}
		raw = string(data)
	}
	return s.Anon().Send(harness.Req{
		Method: "POST",
		Path:   "/api/receive",
		Body:   raw,
		Header: map[string]string{"Content-Type": "application/json", "Origin": origin, "User-Agent": ua},
	})
}

func pageview(t *testing.T, s *harness.Server, site *harness.Response, path string) {
	t.Helper()
	domain := site.Str("domain")
	receive(s, map[string]any{
		"site":     site.Str("public_id"),
		"type":     "pageview",
		"url":      "https://" + domain + path,
		"hostname": domain,
	}, "https://"+domain, browser).Expect(202)
}

// traffic is what the setup guide and the site list read, from the detail and from the list.
func traffic(t *testing.T, c *harness.Client, siteID string) [2]map[string]any {
	t.Helper()
	detail := c.Get("/api/sites/" + siteID).Expect(200)
	list := c.Get("/api/sites").Expect(200)
	var listed any
	for i := 0; i < list.Len(""); i++ {
		if harness.At(list.JSON, itoa(i)+".id") == siteID {
			listed = harness.At(list.JSON, itoa(i))
		}
	}
	if listed == nil {
		t.Fatalf("site %s is not listed\n%s", siteID, list.Text())
	}
	pick := func(site any) map[string]any {
		return map[string]any{
			"tracker_url":   harness.At(site, "tracker_url"),
			"waiting":       harness.At(site, "last_event_at") == nil,
			"visitors_24h":  harness.At(site, "visitors_24h"),
			"pageviews_24h": harness.At(site, "pageviews_24h"),
		}
	}
	return [2]map[string]any{pick(detail.JSON), pick(listed)}
}

func wantTraffic(t *testing.T, got [2]map[string]any, want map[string]any) {
	t.Helper()
	for i, view := range got {
		if !harness.JSONEqual(view, want) {
			t.Fatalf("traffic view %d = %s, want %s", i, harness.Show(view), harness.Show(want))
		}
	}
}

func createLinkHost(c *harness.Client, hostname string) *harness.Response {
	return c.Post("/api/link-hosts", map[string]any{"hostname": hostname}).Expect(201)
}

// markVerified marks the domain that saving the link host added as verified,
// as if its TXT record resolved.
func markVerified(s *harness.Server, host *harness.Response) {
	// hook: sql the TXT lookup uses the system resolver, which a test cannot answer
	s.Exec("UPDATE domains SET verified = 1 WHERE domain = $1 AND workspace_id = "+
		"(SELECT workspace_id FROM insight_link_hosts WHERE id = $2)", host.Str("hostname"), host.Str("id"))
}

func createLink(c *harness.Client, hostname, slug string) *harness.Response {
	host := createLinkHost(c, hostname)
	markVerified(c.S, host)
	return c.Post("/api/links", map[string]any{
		"project_id":  c.Project,
		"host_id":     host.Str("id"),
		"slug":        slug,
		"destination": "https://example.org/landing",
	}).Expect(201)
}

// listed is the row of the GET list at path whose field equals value.
func listed(t *testing.T, c *harness.Client, path, field, value string) any {
	t.Helper()
	list := c.Get(path).Expect(200)
	for i := 0; i < list.Len(""); i++ {
		if row := list.At(itoa(i)); harness.At(row, field) == value {
			return row
		}
	}
	t.Fatalf("GET %s has no %s %q\n%s", path, field, value, list.Text())
	return nil
}

// visit is an anonymous browser GET. host, when set, replaces the Host header.
func visit(s *harness.Server, path, host string, header map[string]string) *harness.Response {
	h := map[string]string{"User-Agent": browser}
	for k, v := range header {
		h[k] = v
	}
	return s.Anon().Send(harness.Req{Method: "GET", Path: path, Header: h, RawHost: host})
}

func count(t *testing.T, s *harness.Server, query string, args ...any) int {
	t.Helper()
	var n int
	if err := s.DB().QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

func itoa(i int) string { return strconv.Itoa(i) }
