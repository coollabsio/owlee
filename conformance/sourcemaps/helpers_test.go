package sourcemaps

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/coollabsio/owlee/conformance/harness"
)

var (
	sentryCLI  = fixture("sentry-cli-bundle.zip")
	vitePlugin = fixture("vite-plugin-bundle.zip")
	// Two Vite builds of one TypeScript file, with sentry-cli debug IDs. Build A
	// names `parseOrderTotal` `e`, build B names it `n`.
	buildA = fixture("orders-build-a.zip")
	buildB = fixture("orders-build-b.zip")
)

const (
	buildADebugID     = "971cadad-44a3-576f-bcc6-11293df3f9dc"
	buildBDebugID     = "8e17cb61-443e-56f4-bdfa-10e2634b4154"
	sentryCLIDebugID  = "509dc9fd-13b2-57ff-8986-96d65da9f299"
	vitePluginDebugID = "00ba5e44-f25a-4edb-a538-524d0b462113"
	chunkSize         = 8 * 1024 * 1024
	chunksPath        = "/api/0/organizations/owlee/chunk-upload/"
	assemblePath      = "/api/0/organizations/owlee/artifactbundle/assemble/"
	day               = int64(86_400_000)
)

func fixture(name string) []byte {
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		panic(err)
	}
	return data
}

func sha1Hex(data []byte) string {
	sum := sha1.Sum(data)
	return hex.EncodeToString(sum[:])
}

func gzipBytes(t testing.TB, data []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	_, _ = w.Write(data)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

type entry struct {
	name string
	data []byte
}

func zipBytes(t testing.TB, entries []entry) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, e := range entries {
		f, err := w.Create(e.name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write(e.data)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func mapBundle(t testing.TB, sourceMap []byte) []byte {
	t.Helper()
	manifest := `{"files":{"files/_/_/x.js.map":{"type":"source_map","url":"~/x.js.map","headers":{"debug-id":"a0000000-0000-4000-8000-000000000001"}}}}`
	return zipBytes(t, []entry{{"manifest.json", []byte(manifest)}, {"files/_/_/x.js.map", sourceMap}})
}

type rig struct {
	t      *testing.T
	s      *harness.Server
	editor *harness.Client
}

func newRig(t *testing.T) *rig {
	t.Helper()
	s := harness.Start(t)
	return &rig{t: t, s: s, editor: s.Editor()}
}

type app struct{ ID, Slug, Key string }

func (r *rig) app(c *harness.Client, name string) app {
	r.t.Helper()
	created := c.Post("/api/error-apps", map[string]any{"name": name, "platform": "javascript", "project_id": c.Project}).Expect(200)
	return app{ID: created.Str("id"), Slug: created.Str("slug"), Key: created.Str("publicKey")}
}

func (r *rig) token(c *harness.Client, scopes, resources any) string {
	r.t.Helper()
	return c.Post("/api/api-tokens", map[string]any{"name": "CI", "scopes": scopes, "expires_in_days": nil, "resources": resources}).
		Expect(201).Str("token")
}

func (r *rig) uploader(c *harness.Client) string {
	r.t.Helper()
	return r.token(c, []string{"sourcemaps:write"}, nil)
}

func (r *rig) bearer(token string) *harness.Client { return r.s.Anon().WithBearer(token) }

// part is one multipart file: form field, file name, bytes.
type part struct {
	field, name string
	data        []byte
}

func (r *rig) upload(token string, parts ...part) *harness.Response {
	r.t.Helper()
	const boundary = "owlee-test-boundary-7f3a"
	var body bytes.Buffer
	for _, p := range parts {
		fmt.Fprintf(&body, "--%s\r\nContent-Disposition: form-data; name=\"%s\"; filename=\"%s\"\r\nContent-Type: application/octet-stream\r\n\r\n", boundary, p.field, p.name)
		body.Write(p.data)
		body.WriteString("\r\n")
	}
	fmt.Fprintf(&body, "--%s--\r\n", boundary)
	return r.bearer(token).Send(harness.Req{
		Method: "POST",
		Path:   chunksPath,
		Body:   body.Bytes(),
		Header: map[string]string{"Content-Type": "multipart/form-data; boundary=" + boundary},
	})
}

// uploadChunk uploads data as one gzip chunk and returns its SHA-1.
func (r *rig) uploadChunk(token string, data []byte) string {
	r.t.Helper()
	name := sha1Hex(data)
	hit := r.upload(token, part{"file_gzip", name, gzipBytes(r.t, data)}).Expect(200)
	if len(hit.Body) != 0 {
		r.t.Fatalf("chunk upload answered %q", hit.Text())
	}
	return name
}

func (r *rig) assemble(token string, body map[string]any) *harness.Response {
	r.t.Helper()
	return r.bearer(token).Post(assemblePath, body)
}

// uploadBundle uploads bundle as one chunk and assembles it for projects.
func (r *rig) uploadBundle(token string, bundle []byte, projects []string) *harness.Response {
	r.t.Helper()
	chunk := r.uploadChunk(token, bundle)
	return r.assemble(token, map[string]any{"checksum": chunk, "chunks": []string{chunk}, "projects": projects}).Expect(200)
}

// ingest sends one event in an envelope with the app's DSN key and returns
// the stored event as the issue page reads it.
func (r *rig) ingest(a app, event map[string]any) *harness.Response {
	r.t.Helper()
	data, err := json.Marshal(event)
	if err != nil {
		r.t.Fatal(err)
	}
	body := fmt.Sprintf("{}\n{\"type\":\"event\",\"length\":%d}\n%s\n", len(data), data)
	sent := r.s.Anon().Send(harness.Req{
		Method: "POST",
		Path:   "/api/" + a.ID + "/envelope/?sentry_key=" + a.Key,
		Body:   body,
		Header: map[string]string{"Content-Type": "application/x-sentry-envelope"},
	}).Expect(200)
	return r.editor.Get("/api/error-events/" + sent.Str("id")).Expect(200)
}

func (r *rig) scalar(dest any, query string, args ...any) {
	r.t.Helper()
	if err := r.s.DB().QueryRow(query, args...).Scan(dest); err != nil {
		r.t.Fatalf("%s: %v", query, err)
	}
}

func (r *rig) count(query string, args ...any) int64 {
	r.t.Helper()
	var n int64
	r.scalar(&n, query, args...)
	return n
}

func (r *rig) lastUsedAt(a app, debugID string) int64 {
	r.t.Helper()
	var at int64
	// hook: sql the last use of a file has no route per debug id
	r.scalar(&at, "SELECT last_used_at FROM sourcemap_files WHERE app_id = $1 AND debug_id = $2", a.ID, debugID)
	return at
}

func (r *rig) setLastUsedAt(a app, debugID string, at int64) {
	r.t.Helper()
	// hook: sql backdate the last use instead of waiting days
	r.s.Exec("UPDATE sourcemap_files SET last_used_at = $1 WHERE app_id = $2 AND debug_id = $3", at, a.ID, debugID)
}

// chunkRows counts the editor workspace's stored chunks with sha1.
func (r *rig) chunkRows(sha string) int64 {
	r.t.Helper()
	// hook: sql stored chunks have no route
	return r.count("SELECT CAST(COUNT(*) AS BIGINT) FROM sourcemap_chunks WHERE sha1 = $1 AND workspace_id = $2", sha, r.editor.Workspace)
}

type bundleRow struct {
	release, dist           sql.NullString
	fileCount, skippedCount int64
}

// bundle reads the editor workspace's bundles with checksum, including
// bundles no app lists any more.
func (r *rig) bundle(checksum string) []bundleRow {
	r.t.Helper()
	// hook: sql a bundle that no app links has no route
	rows, err := r.s.DB().Query("SELECT release, dist, file_count, skipped_count FROM sourcemap_bundles WHERE checksum = $1 AND workspace_id = $2", checksum, r.editor.Workspace)
	if err != nil {
		r.t.Fatal(err)
	}
	defer rows.Close()
	var out []bundleRow
	for rows.Next() {
		var b bundleRow
		if err := rows.Scan(&b.release, &b.dist, &b.fileCount, &b.skippedCount); err != nil {
			r.t.Fatal(err)
		}
		out = append(out, b)
	}
	return out
}

func (r *rig) bundleID(c *harness.Client, bundle []byte) string {
	r.t.Helper()
	var id string
	// hook: sql the list route does not show a bundle's checksum
	r.scalar(&id, "SELECT id FROM sourcemap_bundles WHERE checksum = $1 AND workspace_id = $2", sha1Hex(bundle), c.Workspace)
	return id
}

// bundles is the app's bundle list as the editor reads it.
func (r *rig) bundles(a app) []any {
	r.t.Helper()
	hit := r.editor.Get("/api/error-apps/"+a.ID+"/sourcemaps").Expect(200).Eq("nextCursor", nil)
	return hit.At("items").([]any)
}

func (r *rig) deleteBundle(c *harness.Client, a app, bundleID string) int {
	r.t.Helper()
	return c.Delete("/api/error-apps/" + a.ID + "/sourcemaps/" + bundleID).Status
}

// fileRows is the app's (debug_id, url) pairs, by debug id.
func (r *rig) fileRows(a app) [][2]string {
	r.t.Helper()
	// hook: sql stored files and their URLs have no route
	rows, err := r.s.DB().Query("SELECT debug_id, url FROM sourcemap_files WHERE app_id = $1 ORDER BY debug_id", a.ID)
	if err != nil {
		r.t.Fatal(err)
	}
	defer rows.Close()
	var out [][2]string
	for rows.Next() {
		var row [2]string
		if err := rows.Scan(&row[0], &row[1]); err != nil {
			r.t.Fatal(err)
		}
		out = append(out, row)
	}
	return out
}

// prune restarts the server so the scheduler's first tick prunes, and waits
// until done reports the prune ran.
func (r *rig) prune(done func() bool) {
	r.t.Helper()
	r.s.Stop()
	// hook: sql free the dead process's scheduler lease so the new one prunes at once
	r.s.Exec("UPDATE scheduler_lock SET expires_at = 0")
	r.s.Restart()
	// hook: wait the prune runs on the scheduler's first tick after start
	deadline := time.Now().Add(10 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			r.t.Fatal("the prune did not run")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// browserEvent is a browser event as the JavaScript SDK sends it. frames are
// (line, column, function) from the V8 stack of the build run in Node,
// innermost first.
func browserEvent(url, debugID string, frames ...frame) map[string]any {
	list := make([]any, 0, len(frames))
	for i := len(frames) - 1; i >= 0; i-- {
		f := frames[i]
		list = append(list, map[string]any{"filename": url, "abs_path": url, "function": f.function, "lineno": f.line, "colno": f.column, "in_app": true})
	}
	return map[string]any{
		"platform": "javascript",
		"exception": map[string]any{"values": []any{map[string]any{
			"type":       "TypeError",
			"value":      "Cannot read properties of undefined (reading 'reduce')",
			"stacktrace": map[string]any{"frames": list},
		}}},
		"debug_meta": map[string]any{"images": []any{map[string]any{"type": "sourcemap", "code_file": url, "debug_id": debugID}}},
	}
}

type frame struct {
	line, column int
	function     string
}

// frames is the first exception's frames, innermost first, as the issue page
// reads them.
func frames(event *harness.Response) []any {
	list := event.At("exceptions.0.frames").([]any)
	out := make([]any, len(list))
	for i, f := range list {
		out[len(list)-1-i] = f
	}
	return out
}
