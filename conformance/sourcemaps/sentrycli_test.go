package sourcemaps

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestSentryCLIUpload runs the sentry-cli binary named by SENTRY_CLI, as the
// bundler plugins do: with a release, with none, and with the literal
// `undefined` that a plugin passes when it finds no git SHA.
func TestSentryCLIUpload(t *testing.T) {
	cli := os.Getenv("SENTRY_CLI")
	if cli == "" {
		t.Skip("set SENTRY_CLI to a sentry-cli 2.x binary")
	}
	t.Parallel()
	r := newRig(t)
	token := r.uploader(r.editor)
	for _, release := range [][]string{{"--release", "1.0.0"}, nil, {"--release", "undefined"}} {
		shop := r.app(r.editor, "Shop")
		dist := t.TempDir()
		write := func(name, body string) {
			if err := os.WriteFile(filepath.Join(dist, name), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		write("app.js", "console.log(1)\n//# debugId="+sentryCLIDebugID+"\n//# sourceMappingURL=app.js.map\n")
		write("app.js.map", `{"version":3,"sources":["app.ts"],"names":[],"mappings":"AAAA","debugId":"`+sentryCLIDebugID+`"}`)

		cmd := exec.Command(cli, append([]string{"sourcemaps", "upload", "--org", "owlee", "--project", shop.Slug, dist}, release...)...)
		cmd.Env = append(os.Environ(), "SENTRY_URL="+r.s.URL, "SENTRY_AUTH_TOKEN="+token, "SENTRY_LOG_LEVEL=info")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("sentry-cli %v: %v\n%s", release, err, out)
		}
		eq(t, r.fileRows(shop), [][2]string{{sentryCLIDebugID, "~/app.js"}}, "file rows")
	}
}
