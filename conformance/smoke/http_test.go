package smoke

import (
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
)

// A 405 lists the methods in the order the route registers them, HEAD right
// after GET, each once, as axum builds Allow.
func TestAllowOrder(t *testing.T) {
	t.Parallel()
	c := harness.Start(t).Anon()
	for path, allow := range map[string]string{
		"/api/workspace": "GET,HEAD,PUT,DELETE",
		"/api/receive":   "POST,OPTIONS",
		"/data.js":       "GET,HEAD,OPTIONS",
		"/go/x":          "GET,HEAD",
	} {
		got := c.Send(harness.Req{Method: "PATCH", Path: path}).Expect(405).Header.Get("Allow")
		if got != allow {
			t.Errorf("PATCH %s: Allow %q, want %q", path, got, allow)
		}
	}
}

// A HEAD response has the Content-Length of the GET body, also on an empty
// body and above net/http's chunking threshold.
func TestHeadContentLength(t *testing.T) {
	t.Parallel()
	c := harness.Start(t).Anon()
	for _, path := range []string{"/api/openapi.json", "/", "/favicon.svg", "/go/x", "/api/mcp"} {
		get := c.Get(path)
		head := c.Send(harness.Req{Method: "HEAD", Path: path})
		want := head.Header.Get("Content-Length")
		if head.Status == 405 {
			if want != "0" {
				t.Errorf("HEAD %s: 405 with Content-Length %q, want \"0\"", path, want)
			}
			continue
		}
		if got := get.Header.Get("Content-Length"); want == "" || got != want {
			t.Errorf("%s: HEAD Content-Length %q, GET %q", path, want, got)
		}
	}
}
