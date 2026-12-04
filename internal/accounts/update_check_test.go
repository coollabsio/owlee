package accounts

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/internal/platform"
)

// serve answers every request with body; the URL to ask.
func serve(t *testing.T, body string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, body)
	}))
	t.Cleanup(server.Close)
	return server.URL + "/version.json"
}

func TestAnAnswerLargerThanAVersionFileIsRefused(t *testing.T) {
	small := &updateCheck{url: serve(t, `{"version": "v9.1.0"}`), client: http.DefaultClient}
	if version, err := small.fetch(context.Background()); version != "9.1.0" || err != nil {
		t.Fatalf("got %q, %v", version, err)
	}
	padding := strings.Repeat(" ", 1024*1024)
	large := &updateCheck{url: serve(t, `{"version": "9.1.0"}`+padding), client: http.DefaultClient}
	if version, err := large.fetch(context.Background()); version != "" || err == nil {
		t.Fatalf("got %q, %v", version, err)
	}
}

func TestOnlyANewerReleaseIsAnUpdate(t *testing.T) {
	running, ok := parseSemver(platform.Version)
	if !ok {
		t.Fatalf("%q is not semver", platform.Version)
	}
	major, minor, patch := running.core[0], running.core[1], running.core[2]
	newer := fmt.Sprintf("%d.%d.%d", major, minor+1, patch)
	if got, ok := newerThanRunning(newer); !ok || got != newer {
		t.Fatalf("%s: got %q, %v", newer, got, ok)
	}
	// A pre-release of the running version is older than it.
	for _, version := range []string{platform.Version, "0.0.0", platform.Version + "-rc.1"} {
		if got, ok := newerThanRunning(version); ok {
			t.Errorf("%s: got %q", version, got)
		}
	}
}

func TestSemverParsesAndOrdersVersions(t *testing.T) {
	for _, version := range []string{"1.2.3", "1.2.3-rc.1", "1.2.3-0.alpha-1", "1.2.3+build.007", "1.2.3-rc+b"} {
		if _, ok := parseSemver(version); !ok {
			t.Errorf("%s is semver", version)
		}
	}
	for _, version := range []string{"", "1.2", "1.2.3.4", "01.2.3", "1.2.3-", "1.2.3-01", "1.2.3+", "1.2.3+a+b", "1.2.3-a..b", "1.2.x"} {
		if _, ok := parseSemver(version); ok {
			t.Errorf("%s is not semver", version)
		}
	}
	ordered := []string{"1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta", "1.0.0-beta.2", "1.0.0-beta.11", "1.0.0-rc.1", "1.0.0", "1.0.0+build", "1.0.1", "1.10.0", "2.0.0"}
	for i := 1; i < len(ordered); i++ {
		a, _ := parseSemver(ordered[i-1])
		b, _ := parseSemver(ordered[i])
		if compareSemver(a, b) >= 0 || compareSemver(b, a) <= 0 {
			t.Errorf("%s < %s", ordered[i-1], ordered[i])
		}
	}
}
