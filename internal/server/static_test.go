package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

const testIndex = `<!doctype html>
<html lang="en">
  <head>
    <title>Owlee</title>
    <meta
      name="description"
      content="The default description."
    />
    <link rel="icon" href="/favicon.svg" />
  </head>
  <body><div id="root"></div></body>
</html>`

func TestAStatusPageGetsItsTitleAndDescriptionInTheHTML(t *testing.T) {
	assets := staticAssets{
		files: fstest.MapFS{"index.html": {Data: []byte(testIndex)}},
		statusPageMeta: func(_ context.Context, slug string) (string, string, bool) {
			switch slug {
			case "acme":
				return "Acme </title><script>alert(1)</script>", "", true
			case "beta page":
				return "Beta", "Beta & friends", true
			}
			return "", "", false
		},
	}
	get := func(path string) string {
		t.Helper()
		recorder := httptest.NewRecorder()
		assets.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		if recorder.Code != http.StatusOK {
			t.Fatalf("%s: status %d", path, recorder.Code)
		}
		return recorder.Body.String()
	}

	acme := get("/status/acme")
	for _, want := range []string{
		"<title>Acme &lt;/title&gt;&lt;script&gt;alert(1)&lt;/script&gt;</title>",
		`<meta property="og:title" content="Acme &lt;/title&gt;&lt;script&gt;alert(1)&lt;/script&gt;" />`,
		`<meta name="description" content="Current status and incident history of Acme &lt;/title&gt;`,
		`<link rel="icon" href="/favicon.svg" />`,
	} {
		if !strings.Contains(acme, want) {
			t.Errorf("/status/acme has no %q:\n%s", want, acme)
		}
	}
	if strings.Contains(acme, "<script>") || strings.Contains(acme, "The default description.") {
		t.Errorf("/status/acme:\n%s", acme)
	}

	if beta := get("/status/beta%20page"); !strings.Contains(beta, `<meta property="og:description" content="Beta &amp; friends" />`) {
		t.Errorf("/status/beta%%20page:\n%s", beta)
	}

	for _, path := range []string{"/status/unknown", "/status/acme/more", "/status/", "/monitors/acme"} {
		if body := get(path); body != testIndex {
			t.Errorf("%s: changed the HTML:\n%s", path, body)
		}
	}
}

func TestAStatusPageHostnameMarksTheHTMLOfItsRoot(t *testing.T) {
	assets := staticAssets{
		files: fstest.MapFS{"index.html": {Data: []byte(testIndex)}, "favicon.svg": {Data: []byte("<svg/>")}},
		statusPageMeta: func(_ context.Context, slug string) (string, string, bool) {
			return "Acme", "", slug == "acme"
		},
		statusPageHost: func(_ context.Context, host string) (string, bool) {
			return "acme", host == "status.acme.test"
		},
	}
	get := func(host, path string) (int, string) {
		t.Helper()
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.Host = host
		assets.ServeHTTP(recorder, request)
		return recorder.Code, recorder.Body.String()
	}

	code, body := get("status.acme.test", "/")
	if code != http.StatusOK || !strings.Contains(body, `<meta name="owlee-status-page" content="acme" />`) || !strings.Contains(body, "<title>Acme</title>") {
		t.Fatalf("/ on the page host: %d\n%s", code, body)
	}
	if code, body := get("status.acme.test", "/favicon.svg"); code != http.StatusOK || body != "<svg/>" {
		t.Errorf("/favicon.svg on the page host: %d %q", code, body)
	}
	for _, path := range []string{"/login", "/status/acme"} {
		if code, _ := get("status.acme.test", path); code != http.StatusNotFound {
			t.Errorf("%s on the page host: %d", path, code)
		}
	}
	if _, body := get("owlee.test", "/status/acme"); strings.Contains(body, "owlee-status-page") {
		t.Errorf("/status/acme on Owlee's host has the marker:\n%s", body)
	}
	if _, body := get("owlee.test", "/"); body != testIndex {
		t.Errorf("/ on Owlee's host changed the HTML:\n%s", body)
	}
}
