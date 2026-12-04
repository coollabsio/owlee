package securityheaders

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
)

const playerPolicy = "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
	"img-src data: blob:; font-src data:; connect-src 'none'; form-action 'none'; " +
	"base-uri 'none'; frame-ancestors 'self'"

// inlineScriptSources hashes every bare <script> body the way a browser checks
// it against CSP.
func inlineScriptSources(html string) string {
	var out strings.Builder
	parts := strings.Split(html, "<script>")
	for _, rest := range parts[1:] {
		script := rest[:strings.Index(rest, "</script>")]
		sum := sha256.Sum256([]byte(script))
		out.WriteString(" 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'")
	}
	return out.String()
}

func policy(scripts, frameAncestors string) string {
	return "default-src 'self'; script-src 'self'" + scripts + "; style-src 'self'; img-src 'self'; " +
		"object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors " + frameAncestors
}

func header(t *testing.T, r *harness.Response, name, want string) {
	t.Helper()
	if got := r.Header.Values(name); len(got) != 1 || got[0] != want {
		t.Fatalf("%s %s: %s = %q, want %q", r.Method, r.Path, name, got, want)
	}
}

func absent(t *testing.T, r *harness.Response, name string) {
	t.Helper()
	if got := r.Header.Values(name); len(got) != 0 {
		t.Fatalf("%s %s: %s = %q, want absent", r.Method, r.Path, name, got)
	}
}

func assertCommon(t *testing.T, r *harness.Response) {
	t.Helper()
	header(t, r, "x-content-type-options", "nosniff")
	header(t, r, "referrer-policy", "strict-origin-when-cross-origin")
	header(t, r, "cross-origin-opener-policy", "same-origin")
	header(t, r, "permissions-policy", "camera=(), microphone=(), geolocation=(), payment=()")
	absent(t, r, "strict-transport-security")
}

func scripts(t *testing.T, s *harness.Server) (string, string) {
	t.Helper()
	index := s.Anon().Get("/").Expect(200).Text()
	return index, inlineScriptSources(index)
}

func TestTheDashboardRefusesFramingAndAllowsOnlyItsOwnScripts(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	_, sources := scripts(t, s)
	for _, path := range []string{"/", "/monitors", "/status", "/status/", "/error-apps/1/replays/abc"} {
		r := s.Anon().Get(path).Expect(200)
		header(t, r, "content-security-policy", policy(sources, "'none'"))
		header(t, r, "x-frame-options", "DENY")
		assertCommon(t, r)
	}
}

func TestPublicStatusAndSharePagesCanBeEmbedded(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	_, sources := scripts(t, s)
	for _, path := range []string{"/status/acme", "/share/site/acme"} {
		r := s.Anon().Get(path).Expect(200)
		header(t, r, "content-security-policy", policy(sources, "*"))
		absent(t, r, "x-frame-options")
		assertCommon(t, r)
	}
}

func TestOtherPathsUnderStatusAndShareRefuseFraming(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	_, sources := scripts(t, s)
	for _, path := range []string{"/status/acme/", "/share/site/acme/"} {
		r := s.Anon().Get(path)
		header(t, r, "content-security-policy", policy(sources, "*"))
		absent(t, r, "x-frame-options")
	}
	for _, path := range []string{"/status/acme/extra", "/status//", "/share/site", "/share/site/acme/extra", "/share//acme"} {
		r := s.Anon().Get(path)
		header(t, r, "content-security-policy", policy(sources, "'none'"))
		header(t, r, "x-frame-options", "DENY")
	}
}

func TestApiAndIngestResponsesGetTheHeadersAndKeepCors(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	_, sources := scripts(t, s)
	health := s.Anon().Get("/api/health").Expect(200)
	header(t, health, "content-security-policy", policy(sources, "'none'"))
	header(t, health, "x-frame-options", "DENY")
	assertCommon(t, health)

	missing := s.Anon().Get("/api/nope").Expect(404)
	header(t, missing, "x-frame-options", "DENY")
	assertCommon(t, missing)

	for _, path := range []string{"/api/receive", "/data.js"} {
		r := s.Anon().Send(harness.Req{Method: http.MethodOptions, Path: path}).Expect(204)
		header(t, r, "access-control-allow-origin", "*")
		header(t, r, "access-control-allow-methods", "GET, POST, OPTIONS")
		header(t, r, "access-control-allow-headers", "content-type")
		header(t, r, "access-control-max-age", "86400")
		header(t, r, "x-frame-options", "DENY")
		assertCommon(t, r)
	}
}

func TestTheReplayPlayerIsFramedByOwleeOnlyAndRunsNoInlineScript(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	index, _ := scripts(t, s)
	r := s.Anon().Get("/replay-player.html")
	header(t, r, "content-security-policy", playerPolicy)
	header(t, r, "x-frame-options", "SAMEORIGIN")
	assertCommon(t, r)
	switch r.Status {
	case 404:
	case 200:
		if r.Text() == index {
			t.Fatal("the replay player is served as the app index")
		}
		header(t, r, "content-type", "text/html")
		if got := inlineScriptSources(r.Text()); got != "" {
			t.Fatalf("the player has inline scripts: %s", got)
		}
	default:
		t.Fatalf("/replay-player.html: status %d", r.Status)
	}

	nested := s.Anon().Get("/replay-player.html/x")
	header(t, nested, "x-frame-options", "DENY")
}
