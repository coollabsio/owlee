package insights

import (
	_ "embed"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/coollabsio/owlee/internal/app"
)

// posthog-js loads its own scripts from `<api_host>/static/`: the HTML snippet
// loads array.js, and the SDK loads the web vitals observers and the session
// recorder lazily. Owlee
// serves copies of one posthog-js release, so no visitor loads a script from a
// third-party CDN. scripts/update-posthog-js.sh replaces them.
const posthogJSVersion = "1.457.10"

var (
	//go:embed posthog-js/array.js
	posthogArrayJS string
	//go:embed posthog-js/web-vitals.js
	posthogWebVitalsJS string
	//go:embed posthog-js/web-vitals-with-attribution.js
	posthogWebVitalsAttributionJS string
	//go:embed posthog-js/lazy-recorder.js
	posthogLazyRecorderJS string

	posthogScripts = map[string]string{
		"array.js":                       posthogArrayJS,
		"web-vitals.js":                  posthogWebVitalsJS,
		"web-vitals-with-attribution.js": posthogWebVitalsAttributionJS,
		"lazy-recorder.js":               posthogLazyRecorderJS,
	}
	posthogScriptName    = regexp.MustCompile(`^[A-Za-z0-9._-]+\.js$`)
	posthogScriptVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`)
)

// posthogStatic answers `/static/<name>.js` and `/static/<version>/<name>.js`
// for any version. A script Owlee does not ship (surveys.js, recorder.js, ...)
// is an empty script, so a page logs no 404 for a feature Owlee does not support.
func posthogStatic(w http.ResponseWriter, r *http.Request) error {
	name := r.PathValue("path")
	if version, rest, versioned := strings.Cut(name, "/"); versioned {
		if !posthogScriptVersion.MatchString(version) {
			return app.NotFound()
		}
		name = rest
	}
	if !posthogScriptName.MatchString(name) {
		return app.NotFound()
	}
	body := posthogScripts[name]
	withCORS(w)
	header := w.Header()
	header.Set("Content-Type", "application/javascript; charset=utf-8")
	header.Set("Cache-Control", "public, max-age=86400")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	io.WriteString(w, body)
	return nil
}
