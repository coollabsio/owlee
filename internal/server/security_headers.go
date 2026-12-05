package server

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Browser hardening headers on every response.
//
// Public status and share pages may be embedded on other sites, so they allow
// any frame ancestor. The replay player is framed by the dashboard only. The
// dashboard and everything else refuse framing.

// Recorded DOM is rebuilt in rrweb's sandboxed inner frame, which inherits
// this policy: recorded inline styles work, and nothing loads from or posts
// to another host.
const playerPolicy = "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
	"img-src data: blob:; font-src data:; connect-src 'none'; form-action 'none'; base-uri 'none'; " +
	"frame-ancestors 'self'"

const playerPath = "/replay-player.html"

type pathClass int

const (
	classApp pathClass = iota
	classEmbeddable
	classPlayer
)

// classify takes the path as the client sent it, so an encoded `/` is not a separator.
func classify(escapedPath string) pathClass {
	if escapedPath == playerPath {
		return classPlayer
	}
	// The two public routes of the web app (apps/web/src/app/App.tsx), which
	// also match with one `/` at the end. The dashboard's own `/status` and
	// every longer path are not public.
	segments := strings.Split(strings.TrimSuffix(strings.TrimPrefix(escapedPath, "/"), "/"), "/")
	if slices.Contains(segments, "") {
		return classApp
	}
	if len(segments) == 2 && segments[0] == "status" || len(segments) == 3 && segments[0] == "share" {
		return classEmbeddable
	}
	return classApp
}

type securityHeaders struct {
	appPolicy        string
	embeddablePolicy string
	// HSTS without includeSubDomains or preload: other hosts under the same
	// parent domain may not serve https.
	hsts bool
}

// The app bundle and its fonts load from this origin. The one inline script
// in index.html (the saved theme, applied before first paint) is allowed by
// its hash. Theme variables and React `style` props go through the CSSOM,
// which CSP does not limit.
// hsts is true when the public origin is https.
func newSecurityHeaders(inlineScripts []string, hsts bool) securityHeaders {
	var hashes strings.Builder
	for _, script := range inlineScripts {
		sum := sha256.Sum256([]byte(script))
		hashes.WriteString(" 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'")
	}
	policy := func(frameAncestors string) string {
		return "default-src 'self'; script-src 'self'" + hashes.String() + "; style-src 'self'; img-src 'self'; " +
			"object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors " + frameAncestors
	}
	return securityHeaders{appPolicy: policy("'none'"), embeddablePolicy: policy("*"), hsts: hsts}
}

func (s securityHeaders) apply(headers http.Header, class pathClass) {
	policy, frameOptions := s.appPolicy, "DENY"
	switch class {
	case classEmbeddable:
		policy, frameOptions = s.embeddablePolicy, ""
	case classPlayer:
		policy, frameOptions = playerPolicy, "SAMEORIGIN"
	}
	if headers.Get("Content-Security-Policy") == "" {
		headers.Set("Content-Security-Policy", policy)
	}
	// For browsers without CSP `frame-ancestors`.
	if frameOptions != "" {
		headers.Set("X-Frame-Options", frameOptions)
	}
	headers.Set("X-Content-Type-Options", "nosniff")
	if headers.Get("Referrer-Policy") == "" {
		headers.Set("Referrer-Policy", "strict-origin-when-cross-origin")
	}
	headers.Set("Cross-Origin-Opener-Policy", "same-origin")
	headers.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=()")
	if s.hsts {
		headers.Set("Strict-Transport-Security", "max-age=31536000")
	}
}

// headerWriter adds the headers when the handler writes the status, so a
// policy the handler set itself stays.
//
// A response that starts after the request's deadline becomes an empty 408,
// whatever the handler meant to send, as if the server had answered 408 at the
// deadline and dropped the handler. The clock decides, not the error, because
// a query that the context cut off and a body read that hit the read deadline
// fail in different ways, and some handlers answer those with their own status.
type headerWriter struct {
	http.ResponseWriter
	headers  securityHeaders
	class    pathClass
	deadline time.Time
	wrote    bool
	timedOut bool
	// A HEAD response holds its status line until finish, which adds the
	// Content-Length of the body the handler wrote. net/http
	// drops the body of a HEAD response and sends no length.
	head      bool
	status    int
	bodyBytes int
	// The body bytes sent, for the access log.
	sent int
}

func (w *headerWriter) WriteHeader(status int) {
	if !w.wrote {
		w.wrote = true
		header := w.ResponseWriter.Header()
		if !time.Now().Before(w.deadline) {
			w.timedOut = true
			clear(header)
			// The rest of the request body will not be read.
			header.Set("Connection", "close")
			status = http.StatusRequestTimeout
		}
		w.headers.apply(header, w.class)
		w.status = status
		if w.head {
			return
		}
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *headerWriter) Write(data []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	if w.head {
		w.bodyBytes += len(data)
		return len(data), nil
	}
	if w.timedOut {
		return len(data), nil
	}
	n, err := w.ResponseWriter.Write(data)
	w.sent += n
	return n, err
}

// finish sends the held status line of a HEAD response. The handler has returned.
func (w *headerWriter) finish() {
	if !w.head {
		return
	}
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	header := w.ResponseWriter.Header()
	if w.timedOut {
		header.Set("Content-Length", "0")
	} else if header.Get("Content-Length") == "" {
		header.Set("Content-Length", strconv.Itoa(w.bodyBytes))
	}
	w.ResponseWriter.WriteHeader(w.status)
}

func (w *headerWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
