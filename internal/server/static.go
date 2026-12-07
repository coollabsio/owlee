package server

import (
	"context"
	"html"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
)

// staticAssets serves the embedded web app. Routes that match nothing end
// here, so a client-side route gets index.html.
type staticAssets struct {
	files fs.FS
	// The title and description of a published status page. Nil in tests
	// that serve no status pages.
	statusPageMeta func(ctx context.Context, slug string) (title, description string, found bool)
	// The slug of the published status page on a custom hostname. Nil in
	// tests that serve no status pages.
	statusPageHost func(ctx context.Context, host string) (slug string, found bool)
}

// The content types by extension. Anything else is application/octet-stream.
var mimeTypes = map[string]string{
	"html": "text/html", "htm": "text/html", "js": "text/javascript", "mjs": "application/javascript",
	"css": "text/css", "svg": "image/svg+xml", "json": "application/json", "map": "text/plain",
	"png": "image/png", "jpg": "image/jpeg", "jpeg": "image/jpeg", "gif": "image/gif",
	"webp": "image/webp", "avif": "image/avif", "ico": "image/x-icon",
	"woff": "application/font-woff", "woff2": "font/woff2", "ttf": "font/ttf", "otf": "application/font-sfnt",
	"txt": "text/plain", "xml": "text/xml", "webmanifest": "application/manifest+json",
	"wasm": "application/wasm", "pdf": "application/pdf",
}

func (s staticAssets) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	// The path as the client sent it, still escaped: `/favicon%2Esvg` is no
	// file. The embedded FS holds nothing outside the web app either way.
	name := strings.TrimLeft(r.URL.EscapedPath(), "/")
	if strings.Contains(name, "..") {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if fs.ValidPath(name) {
		if info, err := fs.Stat(s.files, name); err == nil && !info.IsDir() {
			s.serve(w, name, strings.HasPrefix(name, "assets/"))
			return
		}
	}
	if strings.Contains(name, ".") {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	// A status page's own hostname serves the page at `/` and no other
	// route of the web app. Its files and `/api/public` still load.
	if s.statusPageHost != nil {
		if slug, found := s.statusPageHost(r.Context(), r.Host); found {
			if name != "" || !s.servePage(w, r, slug, true) {
				w.WriteHeader(http.StatusNotFound)
			}
			return
		}
	}
	if slug, ok := statusSlug(name); ok && s.servePage(w, r, slug, false) {
		return
	}
	s.serve(w, "index.html", false)
}

// servePage serves index.html with the title and description of the
// published status page slug. hosted marks the HTML of a custom hostname, so
// the web app shows that page at `/`. It reports whether it wrote the response.
func (s staticAssets) servePage(w http.ResponseWriter, r *http.Request, slug string, hosted bool) bool {
	if s.statusPageMeta == nil {
		return false
	}
	title, description, found := s.statusPageMeta(r.Context(), slug)
	if !found {
		return false
	}
	index, err := fs.ReadFile(s.files, "index.html")
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		return true
	}
	hostedSlug := ""
	if hosted {
		hostedSlug = slug
	}
	write(w, "index.html", withPageMeta(index, title, description, hostedSlug), false)
	return true
}

// statusSlug returns the slug of a public status page path, `status/{slug}`.
func statusSlug(name string) (string, bool) {
	escaped, found := strings.CutPrefix(name, "status/")
	if !found || escaped == "" || strings.Contains(escaped, "/") {
		return "", false
	}
	slug, err := url.PathUnescape(escaped)
	return slug, err == nil
}

// withPageMeta replaces the title and the description of index.html with
// those of a status page, for the tab and for link previews, which do not run
// the app. A hostedSlug adds the `owlee-status-page` meta tag, which tells
// the web app to show that page at `/`. It returns index unchanged when it
// has no title before its description.
func withPageMeta(index []byte, title, description, hostedSlug string) []byte {
	head, rest, found := strings.Cut(string(index), "<title>")
	if !found {
		return index
	}
	_, rest, found = strings.Cut(rest, `name="description"`)
	if !found {
		return index
	}
	_, tail, found := strings.Cut(rest, "/>")
	if !found {
		return index
	}
	if description == "" {
		description = "Current status and incident history of " + title + "."
	}
	title, description = html.EscapeString(title), html.EscapeString(description)
	tags := "<title>" + title + "</title>" +
		`<meta name="description" content="` + description + `" />` +
		`<meta property="og:type" content="website" />` +
		`<meta property="og:title" content="` + title + `" />` +
		`<meta property="og:description" content="` + description + `" />` +
		`<meta name="twitter:card" content="summary" />`
	if hostedSlug != "" {
		tags += `<meta name="owlee-status-page" content="` + html.EscapeString(hostedSlug) + `" />`
	}
	return []byte(head + tags + tail)
}

func (s staticAssets) serve(w http.ResponseWriter, name string, immutable bool) {
	contents, err := fs.ReadFile(s.files, name)
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	write(w, name, contents, immutable)
}

func write(w http.ResponseWriter, name string, contents []byte, immutable bool) {
	contentType := mimeTypes[strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))]
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	cache := "no-cache"
	if immutable {
		cache = "public, max-age=31536000, immutable"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", cache)
	w.Header().Set("Content-Length", strconv.Itoa(len(contents)))
	w.WriteHeader(http.StatusOK)
	w.Write(contents)
}

// inlineScripts returns the bodies of the <script> elements without src in
// index.html, for the CSP hashes.
func inlineScripts(files fs.FS) []string {
	html, err := fs.ReadFile(files, "index.html")
	if err != nil {
		return nil
	}
	var scripts []string
	elements := strings.Split(string(html), "<script")
	for _, element := range elements[1:] {
		attributes, rest, ok := strings.Cut(element, ">")
		if !ok {
			continue
		}
		body, _, ok := strings.Cut(rest, "</script>")
		if !ok || strings.Contains(attributes, "src=") {
			continue
		}
		scripts = append(scripts, body)
	}
	return scripts
}
