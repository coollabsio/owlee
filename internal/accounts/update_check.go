package accounts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// Asks the coolLabs CDN for the latest Owlee release, so installation admins
// see "Update to v<version>" in the sidebar. OWLEE_UPDATE_CHECK=false turns it
// off.

// versionURL is the latest release, `{"version": "0.5.0"}`, kept in the
// coollabs-cdn repository at json/owlee/version.json.
const versionURL = "https://cdn.coollabs.io/owlee/version.json"

const (
	// How long an answer is kept before the next request asks again.
	updateCacheFor = 24 * time.Hour
	// A failure (CDN down, timeout) is kept for a shorter time, so one error
	// does not hide an update for a day.
	updateRetryAfter = time.Hour
	// version.json has a few dozen bytes: a larger answer is refused before
	// it fills the memory.
	maxUpdateAnswerBytes = 4 * 1024
)

type updateCheck struct {
	url    string
	client *http.Client
	// mu is held across a fetch, so concurrent requests ask the CDN once.
	mu sync.Mutex
	// Until when latest holds. latest is "" after a failure.
	until  time.Time
	latest string
}

func registerUpdateCheck(r *app.Routes, a *app.App) {
	r.Product(app.ProductAdmin, "GET /admin/update", updateStatus(a))
}

// updateStatus says whether a newer Owlee release is out. The server asks the
// coolLabs CDN at most once a day, and once an hour after a failure.
func updateStatus(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		if _, err := a.RequireInstallationAdmin(r); err != nil {
			return err
		}
		var latest, releaseURL *string
		if a.Config.UpdateCheck {
			check := app.State(a, func(a *app.App) *updateCheck {
				return &updateCheck{url: versionURL, client: a.HTTP.Direct}
			})
			if version, ok := check.newerVersion(r.Context()); ok {
				release := "https://github.com/coollabsio/owlee/releases/tag/v" + version
				latest, releaseURL = &version, &release
			}
		}
		app.WriteJSON(w, http.StatusOK, struct {
			CurrentVersion string  `json:"current_version"`
			LatestVersion  *string `json:"latest_version"`
			ReleaseURL     *string `json:"release_url"`
		}{platform.Version, latest, releaseURL})
		return nil
	}
}

// newerVersion is the latest release when it is newer than this server; false
// when it is not, or the CDN did not answer.
func (c *updateCheck) newerVersion(ctx context.Context) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Now().After(c.until) {
		latest, err := c.fetch(ctx)
		if err != nil {
			slog.Warn("the update check could not read the latest Owlee version", "error", err)
		}
		// A request that went away is not an answer from the CDN.
		if ctx.Err() == nil {
			keep := updateCacheFor
			if latest == "" {
				keep = updateRetryAfter
			}
			c.until, c.latest = time.Now().Add(keep), latest
		}
		return newerThanRunning(latest)
	}
	return newerThanRunning(c.latest)
}

// fetch returns the version the CDN gives, without a leading `v`. It is ""
// when the answer is not a semver version.
func (c *updateCheck) fetch(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url, nil)
	if err != nil {
		return "", err
	}
	response, err := c.client.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode >= 400 {
		return "", fmt.Errorf("HTTP status %s", response.Status)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxUpdateAnswerBytes+1))
	if err != nil {
		return "", err
	}
	if len(body) > maxUpdateAnswerBytes {
		return "", fmt.Errorf("the answer is larger than %d bytes", maxUpdateAnswerBytes)
	}
	var file struct {
		Version *string `json:"version"`
	}
	if err := json.Unmarshal(body, &file); err != nil {
		return "", err
	}
	if file.Version == nil {
		return "", errors.New("missing field `version`")
	}
	version := strings.TrimLeft(strings.TrimSpace(*file.Version), "v")
	if _, ok := parseSemver(version); !ok {
		slog.Warn("the update check got a version that is not semver", "version", *file.Version)
		return "", nil
	}
	return version, nil
}

// newerThanRunning is latest when it is a newer version than this server.
func newerThanRunning(latest string) (string, bool) {
	parsed, ok := parseSemver(latest)
	if !ok {
		return "", false
	}
	running, ok := parseSemver(platform.Version)
	if !ok || compareSemver(parsed, running) <= 0 {
		return "", false
	}
	return latest, true
}

// semver is a Semantic Versioning 2.0.0 version: three numbers without
// leading zeros, then an optional `-pre.release` and `+build`.
type semver struct {
	core  [3]uint64
	pre   []string
	build string
}

func parseSemver(text string) (semver, bool) {
	text, build, hasBuild := strings.Cut(text, "+")
	text, pre, hasPre := strings.Cut(text, "-")
	parts := strings.Split(text, ".")
	if len(parts) != 3 {
		return semver{}, false
	}
	v := semver{build: build}
	for i, part := range parts {
		n, ok := semverNumber(part)
		if !ok {
			return semver{}, false
		}
		v.core[i] = n
	}
	if hasPre {
		v.pre = strings.Split(pre, ".")
		for _, id := range v.pre {
			if !semverIdentifier(id) || isDigits(id) && len(id) > 1 && id[0] == '0' {
				return semver{}, false
			}
		}
	}
	if hasBuild {
		for _, id := range strings.Split(build, ".") {
			if !semverIdentifier(id) {
				return semver{}, false
			}
		}
	}
	return v, true
}

func semverNumber(text string) (uint64, bool) {
	if !isDigits(text) || len(text) > 1 && text[0] == '0' {
		return 0, false
	}
	n, err := strconv.ParseUint(text, 10, 64)
	return n, err == nil
}

func semverIdentifier(id string) bool {
	if id == "" {
		return false
	}
	for _, c := range id {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '-') {
			return false
		}
	}
	return true
}

func isDigits(text string) bool {
	if text == "" {
		return false
	}
	for _, c := range text {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// compareSemver orders by SemVer precedence: a pre-release sorts before its
// release. A version with build metadata sorts after the same version without.
func compareSemver(a, b semver) int {
	for i := range a.core {
		if a.core[i] != b.core[i] {
			if a.core[i] < b.core[i] {
				return -1
			}
			return 1
		}
	}
	switch {
	case len(a.pre) == 0 && len(b.pre) > 0:
		return 1
	case len(a.pre) > 0 && len(b.pre) == 0:
		return -1
	}
	for i := 0; i < len(a.pre) && i < len(b.pre); i++ {
		if c := comparePreIdentifier(a.pre[i], b.pre[i]); c != 0 {
			return c
		}
	}
	if c := len(a.pre) - len(b.pre); c != 0 {
		return c
	}
	return strings.Compare(a.build, b.build)
}

// comparePreIdentifier: numbers compare as numbers and sort before words.
func comparePreIdentifier(a, b string) int {
	aNumber, bNumber := isDigits(a), isDigits(b)
	switch {
	case aNumber && bNumber:
		if len(a) != len(b) {
			return len(a) - len(b)
		}
		return strings.Compare(a, b)
	case aNumber:
		return -1
	case bNumber:
		return 1
	}
	return strings.Compare(a, b)
}
