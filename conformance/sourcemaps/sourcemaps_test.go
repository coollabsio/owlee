// Package sourcemaps checks source map uploads over the Sentry chunk-upload and assemble routes.
package sourcemaps

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/coollabsio/owlee/conformance/harness"
)

func eq(t *testing.T, got, want any, why string) {
	t.Helper()
	if !harness.JSONEqual(got, want) {
		t.Fatalf("%s: got %s, want %s", why, harness.Show(got), harness.Show(want))
	}
}

func TestDiscoveryRoutes(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	api := r.bearer(r.uploader(r.editor))
	api.Get("/api/0/organizations/owlee/").Expect(200).Eq("", map[string]any{
		"id":    r.editor.Workspace,
		"slug":  "owlee",
		"name":  "Test workspace",
		"links": map[string]any{"organizationUrl": r.s.URL, "regionUrl": r.s.URL},
	})
	api.Get(chunksPath).Expect(200).Eq("", map[string]any{
		"url":              r.s.URL + chunksPath,
		"chunkSize":        chunkSize,
		"chunksPerRequest": 2,
		"maxRequestSize":   2 * chunkSize,
		"maxFileSize":      100 * 1024 * 1024,
		"maxWait":          60,
		"concurrency":      4,
		"hashAlgorithm":    "sha1",
		"compression":      []string{"gzip"},
		"accept":           []string{"release_files", "artifact_bundles", "artifact_bundles_v2", "proguard"},
	})
}

func TestAuthorization(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	shop := r.app(r.editor, "Shop")
	blog := r.app(r.editor, "Blog")

	r.editor.Get(chunksPath).Expect(401)

	errorsToken := r.bearer(r.token(r.editor, []string{"errors:write"}, nil))
	for _, route := range [][2]string{
		{"GET", "/api/0/organizations/owlee/"},
		{"GET", chunksPath},
		{"POST", chunksPath},
		{"POST", assemblePath},
	} {
		errorsToken.Do(route[0], route[1], nil).
			Problem(403, "missing_scope").
			Eq("detail", "This token needs the sourcemaps:write scope.")
	}

	limited := r.token(r.editor, []string{"sourcemaps:write"}, map[string]any{"projects": []string{}, "error_apps": []string{shop.ID}})
	chunk := r.uploadChunk(limited, sentryCLI)
	for _, project := range []string{blog.Slug, blog.ID, "no-such-app"} {
		r.assemble(limited, map[string]any{"checksum": chunk, "chunks": []string{chunk}, "projects": []string{project}}).Expect(404)
	}
	r.assemble(limited, map[string]any{"checksum": chunk, "chunks": []string{chunk}, "projects": []string{}}).Expect(400)
	r.assemble(limited, map[string]any{"checksum": "xyz", "chunks": []string{}, "projects": []string{shop.Slug}}).Expect(400)
	r.assemble(limited, map[string]any{"checksum": chunk, "chunks": []string{chunk}, "projects": []string{shop.Slug}}).Eq("state", "ok")
}

func TestChunkUpload(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	token := r.uploader(r.editor)
	data := []byte("chunk data")
	right := sha1Hex(data)

	wrong := r.upload(token, part{"file", sha1Hex([]byte("other")), data}).Expect(400)
	if !strings.Contains(wrong.Str("detail"), right) {
		t.Fatalf("the detail names the real checksum: %s", wrong.Text())
	}
	r.upload(token, part{"file", "chunk.bin", data}).Expect(400)

	zeros := make([]byte, chunkSize+1)
	r.upload(token, part{"file_gzip", sha1Hex(zeros), gzipBytes(t, zeros)}).Expect(400)
	if n := r.chunkRows(sha1Hex(zeros)); n != 0 {
		t.Fatalf("the oversized chunk is stored: %d rows", n)
	}

	// Larger than the 512 KiB limit of the other API routes.
	large := make([]byte, 0, 4_000_000)
	for i := uint32(0); i < 1_000_000; i++ {
		large = binary.LittleEndian.AppendUint32(large, i)
	}
	r.upload(token, part{"file", sha1Hex(large), large}, part{"file", right, data}).Expect(200)
	if n := r.chunkRows(sha1Hex(large)); n != 1 {
		t.Fatalf("large chunk rows %d, want 1", n)
	}

	r.upload(token, part{"file_gzip", right, gzipBytes(t, data)}).Expect(200)
	if n := r.chunkRows(right); n != 1 {
		t.Fatalf("chunk rows %d, want 1", n)
	}
}

func TestAssembleInParts(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	shop := r.app(r.editor, "Shop")
	token := r.uploader(r.editor)
	checksum := sha1Hex(sentryCLI)
	first, second := sentryCLI[:len(sentryCLI)/2], sentryCLI[len(sentryCLI)/2:]
	chunks := []string{sha1Hex(first), sha1Hex(second)}
	body := map[string]any{"checksum": checksum, "chunks": chunks, "projects": []string{shop.Slug}, "version": "1.0.0", "dist": "web"}

	r.assemble(token, body).Expect(200).Eq("", map[string]any{"state": "not_found", "missingChunks": chunks})
	r.assemble(token, map[string]any{"checksum": checksum, "chunks": []string{}, "projects": []string{shop.Slug}}).
		Eq("", map[string]any{"state": "not_found", "missingChunks": []string{}})

	r.uploadChunk(token, second)
	r.assemble(token, body).Eq("", map[string]any{"state": "not_found", "missingChunks": []string{sha1Hex(first)}})

	r.uploadChunk(token, first)
	reversed := r.assemble(token, map[string]any{"checksum": checksum, "chunks": []string{sha1Hex(second), sha1Hex(first)}, "projects": []string{shop.Slug}}).
		Eq("state", "error")
	if !strings.Contains(reversed.Str("detail"), checksum) {
		t.Fatalf("the detail names the checksum: %s", reversed.Text())
	}

	r.assemble(token, body).Eq("", map[string]any{"state": "ok", "missingChunks": []string{}})
	eq(t, r.fileRows(shop), [][2]string{{sentryCLIDebugID, "~/assets/index-DuDTLoMF.js"}}, "file rows")
	bundles := r.bundle(checksum)
	if len(bundles) != 1 {
		t.Fatalf("%d bundles, want 1", len(bundles))
	}
	b := bundles[0]
	if b.release.String != "1.0.0" || !b.release.Valid || b.dist.String != "web" || !b.dist.Valid || b.fileCount != 1 || b.skippedCount != 0 {
		t.Fatalf("bundle %+v", b)
	}
	if n := r.chunkRows(sha1Hex(first)); n != 0 {
		t.Fatalf("first chunk rows %d, want 0", n)
	}
	if n := r.chunkRows(sha1Hex(second)); n != 0 {
		t.Fatalf("second chunk rows %d, want 0", n)
	}
}

func TestKnownChecksumLinksNewApps(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	shop := r.app(r.editor, "Shop")
	admin := r.app(r.editor, "Admin")
	token := r.uploader(r.editor)
	checksum := sha1Hex(sentryCLI)
	r.uploadBundle(token, sentryCLI, []string{shop.Slug}).Eq("state", "ok")

	// The chunks are gone, so only the known checksum can answer `ok`.
	r.assemble(token, map[string]any{"checksum": checksum, "chunks": []string{checksum}, "projects": []string{shop.Slug}}).Eq("state", "ok")
	if n := len(r.bundle(checksum)); n != 1 {
		t.Fatalf("%d bundles, want 1", n)
	}
	if rows := r.fileRows(admin); len(rows) != 0 {
		t.Fatalf("admin has files %v", rows)
	}

	r.assemble(token, map[string]any{"checksum": checksum, "chunks": []string{checksum}, "projects": []string{shop.Slug, admin.ID}}).Eq("state", "ok")
	if n := len(r.bundle(checksum)); n != 1 {
		t.Fatalf("%d bundles, want 1", n)
	}
	eq(t, r.fileRows(admin), r.fileRows(shop), "admin's files are the shop's")
	if n := len(r.fileRows(admin)); n != 1 {
		t.Fatalf("admin has %d files, want 1", n)
	}
	// hook: sql the links of a bundle to apps have no route
	if n := r.count("SELECT CAST(COUNT(*) AS BIGINT) FROM sourcemap_bundle_apps WHERE app_id = $1", admin.ID); n != 1 {
		t.Fatalf("admin bundle links %d, want 1", n)
	}
}

func TestPluginBundleWithoutRelease(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	shop := r.app(r.editor, "Shop")
	token := r.uploader(r.editor)
	chunk := r.uploadChunk(token, vitePlugin)
	r.assemble(token, map[string]any{"checksum": chunk, "chunks": []string{chunk}, "projects": []string{shop.ID}, "version": "undefined"}).Eq("state", "ok")
	eq(t, r.fileRows(shop), [][2]string{{vitePluginDebugID, "~/" + vitePluginDebugID + "-0.js"}}, "file rows")
	if b := r.bundle(chunk)[0]; b.release.Valid {
		t.Fatalf("release %q, want NULL", b.release.String)
	}
}

func TestChunksArePerWorkspace(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	shop := r.app(r.editor, "Shop")
	token := r.uploader(r.editor)
	other := r.s.Editor()
	chunk := r.uploadChunk(r.uploader(other), sentryCLI)
	r.assemble(token, map[string]any{"checksum": chunk, "chunks": []string{chunk}, "projects": []string{shop.Slug}}).
		Eq("", map[string]any{"state": "not_found", "missingChunks": []string{chunk}})
	otherApp := r.app(other, "Theirs")
	r.assemble(token, map[string]any{"checksum": chunk, "chunks": []string{chunk}, "projects": []string{otherApp.Slug}}).Expect(404)
}

func TestRefusedBundles(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	shop := r.app(r.editor, "Shop")
	token := r.uploader(r.editor)
	projects := []string{shop.Slug}

	entries := make([]entry, 10_001)
	for i := range entries {
		entries[i] = entry{fmt.Sprintf("%d.js", i), nil}
	}
	r.uploadBundle(token, zipBytes(t, entries), projects).
		Eq("state", "error").
		Eq("detail", "The bundle has more than 10000 files.")

	bomb := r.uploadBundle(token, mapBundle(t, bytes.Repeat([]byte(" "), 51*1024*1024)), projects).Eq("state", "error")
	if !strings.Contains(bomb.Str("detail"), "uncompressed") {
		t.Fatalf("detail %s", bomb.Text())
	}

	invalid := r.uploadBundle(token, mapBundle(t, []byte(`{"version":3,`)), projects).Eq("state", "error")
	if !strings.HasPrefix(invalid.Str("detail"), "files/_/_/x.js.map is not a valid source map") {
		t.Fatalf("detail %s", invalid.Text())
	}
	if rows := r.fileRows(shop); len(rows) != 0 {
		t.Fatalf("files stored %v", rows)
	}
}

func TestStaleChunksArePruned(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	token := r.uploader(r.editor)
	stale := r.uploadChunk(token, []byte("stale"))
	fresh := r.uploadChunk(token, []byte("fresh"))
	// The pruner runs on the scheduler's first tick, so a restart with a
	// backdated chunk stands in for a day passing.
	r.s.Stop()
	// hook: sql backdate the chunk instead of waiting a day
	r.s.Exec("UPDATE sourcemap_chunks SET created_at = $1 WHERE sha1 = $2", time.Now().UnixMilli()-day-1000, stale)
	r.prune(func() bool { return r.chunkRows(stale) == 0 })
	if n := r.chunkRows(fresh); n != 1 {
		t.Fatalf("fresh chunk rows %d, want 1", n)
	}
}

func TestResolvesFramesAtIngest(t *testing.T) {
	t.Parallel()
	const urlA = "https://shop.example/assets/index-DG_4suBc.js"
	const urlB = "https://shop.example/assets/index-C76C13nd.js"
	r := newRig(t)
	a := r.app(r.editor, "Shop")
	token := r.uploader(r.editor)
	r.uploadBundle(token, buildA, []string{a.Slug})
	r.uploadBundle(token, buildB, []string{a.Slug})
	twoDaysAgo := time.Now().UnixMilli() - 2*day
	r.setLastUsedAt(a, buildADebugID, twoDaysAgo)

	first := r.ingest(a, browserEvent(urlA, buildADebugID,
		frame{3, 775, "t"}, frame{3, 846, "e"}, frame{3, 902, "?"}, frame{3, 23, "?"}, frame{3, 931, "?"}))
	framesA := frames(first)
	parse := framesA[1]
	eq(t, harness.At(parse, "filename"), "../../src/main.ts", "filename")
	eq(t, harness.At(parse, "absPath"), "https://shop.example/src/main.ts", "absPath")
	eq(t, harness.At(parse, "function"), "parseOrderTotal", "function")
	eq(t, []any{harness.At(parse, "lineno"), harness.At(parse, "colno")}, []int{5, 10}, "line and column")
	eq(t, harness.At(parse, "contextLine"), "  return sumPrices(order.items);", "contextLine")
	eq(t, harness.At(parse, "preContext.3"), "  const order = JSON.parse(text);", "preContext")
	eq(t, harness.At(parse, "postContext.0"), "}", "postContext")
	eq(t, harness.At(parse, "inApp"), true, "inApp")
	eq(t, harness.At(framesA[0], "function"), "sumPrices", "inner function")
	eq(t, harness.At(framesA[0], "inApp"), false, "inner inApp")
	first.Eq("raw.exception.values.0.stacktrace.frames.3.data", map[string]any{
		"sourcemap": urlA, "resolved_with": "debug_id", "orig_lineno": 3, "orig_colno": 846, "orig_function": "e", "orig_abs_path": urlA,
	})
	first.Eq("raw.errors", []any{map[string]any{"type": "js_invalid_source", "url": urlA, "debug_id": buildADebugID}})
	eq(t, harness.At(parse, "minified"), map[string]any{"kind": "sourcemap", "url": urlA, "absPath": urlA, "function": "e", "lineno": 3, "colno": 846}, "minified")
	first.Eq("processingErrors", []any{map[string]any{"type": "js_invalid_source", "url": urlA, "debugId": buildADebugID}})

	if usedAt := r.lastUsedAt(a, buildADebugID); usedAt <= twoDaysAgo+day {
		t.Fatalf("a lookup marks the file used: last_used_at %d", usedAt)
	}
	r.setLastUsedAt(a, buildADebugID, twoDaysAgo)

	second := r.ingest(a, browserEvent(urlB, buildBDebugID,
		frame{3, 775, "t"}, frame{3, 879, "n"}, frame{3, 961, "?"}, frame{3, 23, "?"}, frame{3, 990, "?"}))
	eq(t, harness.At(frames(second)[1], "function"), "parseOrderTotal", "build B function")
	eq(t, second.At("fingerprint"), first.At("fingerprint"), "fingerprint")
	r.editor.Get("/api/error-apps/"+a.ID).Expect(200).Eq("issueCount", 1)

	again := r.ingest(a, browserEvent(urlA, buildADebugID, frame{3, 846, "e"}))
	eq(t, harness.At(frames(again)[0], "function"), "parseOrderTotal", "function")
	if usedAt := r.lastUsedAt(a, buildADebugID); usedAt != twoDaysAgo {
		t.Fatalf("a file is marked used at most once a day: last_used_at %d, want %d", usedAt, twoDaysAgo)
	}

	unknown := "c0000000-0000-4000-8000-00000000000c"
	missing := r.ingest(a, browserEvent(urlA, unknown, frame{3, 846, "e"}, frame{3, 775, "t"}))
	eq(t, harness.At(frames(missing)[0], "function"), "e", "unresolved function")
	missing.Eq("raw.errors", []any{map[string]any{"type": "js_no_source", "url": urlA, "debug_id": unknown}})
	missing.Eq("processingErrors", []any{map[string]any{"type": "js_no_source", "url": urlA, "debugId": unknown}})
	eq(t, harness.At(frames(missing)[0], "minified"), nil, "minified")
	if f := frames(missing)[0].(map[string]any); !harness.Exists(f, "minified") {
		t.Fatalf("minified is printed as null: %s", harness.Show(f))
	}

	other := r.app(r.editor, "Other")
	elsewhere := r.ingest(other, browserEvent(urlA, buildADebugID, frame{3, 846, "e"}))
	eq(t, harness.At(frames(elsewhere)[0], "function"), "e", "maps of another app are not used")
}

func TestListsBundlesPerApp(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	shop := r.app(r.editor, "Shop")
	admin := r.app(r.editor, "Admin")
	token := r.uploader(r.editor)
	chunk := r.uploadChunk(token, buildA)
	r.assemble(token, map[string]any{"checksum": chunk, "chunks": []string{chunk}, "projects": []string{shop.Slug, admin.Slug}, "version": "shop@1.0.0", "dist": "web"}).
		Eq("state", "ok")
	r.uploadBundle(token, sentryCLI, []string{shop.Slug})
	built := r.bundleID(r.editor, buildA)
	cli := r.bundleID(r.editor, sentryCLI)
	// hook: sql a fixed creation time for an exact date in the list
	r.s.Exec("UPDATE sourcemap_bundles SET created_at = 1700000000000 WHERE id = $1", built)
	r.setLastUsedAt(shop, buildADebugID, 1_700_000_060_000)
	var size int64
	// hook: sql the stored size of one file has no route
	r.scalar(&size, "SELECT size FROM sourcemap_files WHERE app_id = $1 AND debug_id = $2", shop.ID, buildADebugID)

	listed := r.bundles(shop)
	if len(listed) != 2 {
		t.Fatalf("%d bundles, want 2", len(listed))
	}
	eq(t, []any{harness.At(listed, "0.id"), harness.At(listed, "1.id")}, []string{cli, built}, "newest first")
	eq(t, listed[1], map[string]any{
		"id":           built,
		"kind":         "sourcemap",
		"debugId":      nil,
		"release":      "shop@1.0.0",
		"dist":         "web",
		"fileCount":    1,
		"skippedCount": 0,
		"size":         size,
		"createdAt":    "2023-11-14T22:13:20.000Z",
		"lastUsedAt":   "2023-11-14T22:14:20.000Z",
	}, "build A")
	eq(t, harness.At(listed, "0.fileCount"), 1, "fileCount")
	eq(t, harness.At(listed, "0.release"), nil, "release")

	adminListed := r.bundles(admin)
	if len(adminListed) != 1 {
		t.Fatalf("admin lists %s", harness.Show(adminListed))
	}
	eq(t, harness.At(adminListed, "0.id"), built, "admin bundle")
	if harness.JSONEqual(harness.At(adminListed, "0.lastUsedAt"), harness.At(listed, "1.lastUsedAt")) {
		t.Fatal("last use is per app")
	}
	page := r.editor.Get("/api/error-apps/"+shop.ID+"/sourcemaps?limit=1").Eq("items.0.id", cli)
	r.editor.Get("/api/error-apps/"+shop.ID+"/sourcemaps?limit=1&cursor="+page.Str("nextCursor")).
		Eq("items.0.id", built).
		Eq("nextCursor", nil)

	reader := r.bearer(r.token(r.editor, []string{"errors:read"}, nil))
	if n := reader.Get("/api/error-apps/" + shop.ID + "/sourcemaps").Expect(200).Len("items"); n != 2 {
		t.Fatalf("a reader token lists %d bundles, want 2", n)
	}
	r.s.Editor().Get("/api/error-apps/" + shop.ID + "/sourcemaps").Expect(404)
}

func TestDeletesBundlesPerApp(t *testing.T) {
	t.Parallel()
	const urlA = "https://shop.example/assets/index-DG_4suBc.js"
	event := browserEvent(urlA, buildADebugID, frame{3, 846, "e"})
	r := newRig(t)
	resolved := func(a app) bool {
		t.Helper()
		return harness.At(frames(r.ingest(a, event))[0], "function") == "parseOrderTotal"
	}
	shop := r.app(r.editor, "Shop")
	admin := r.app(r.editor, "Admin")
	token := r.uploader(r.editor)
	r.uploadBundle(token, buildA, []string{shop.Slug, admin.Slug})
	r.uploadBundle(token, sentryCLI, []string{shop.Slug})
	built := r.bundleID(r.editor, buildA)
	cli := r.bundleID(r.editor, sentryCLI)
	if !resolved(shop) || !resolved(admin) {
		t.Fatal("both apps resolve with build A")
	}

	reader := r.bearer(r.token(r.editor, []string{"errors:read"}, nil))
	path := "/api/error-apps/" + shop.ID + "/sourcemaps/" + built
	reader.Delete(path).Problem(403, "missing_scope")
	member := r.s.Member(r.editor)
	if status := r.deleteBundle(member, shop, built); status != 403 {
		t.Fatalf("member delete: status %d, want 403", status)
	}
	other := r.s.Editor()
	if status := r.deleteBundle(other, shop, built); status != 404 {
		t.Fatalf("other workspace delete: status %d, want 404", status)
	}
	if status := r.deleteBundle(r.editor, shop, "no-such-bundle"); status != 404 {
		t.Fatalf("unknown bundle: status %d, want 404", status)
	}
	if status := r.deleteBundle(r.editor, admin, cli); status != 404 {
		t.Fatalf("a bundle of another app: status %d, want 404", status)
	}
	otherApp := r.app(other, "Other")
	r.uploadBundle(r.uploader(other), vitePlugin, []string{otherApp.Slug})
	otherBundle := r.bundleID(other, vitePlugin)
	if status := r.deleteBundle(r.editor, shop, otherBundle); status != 404 {
		t.Fatalf("a bundle of another workspace: status %d, want 404", status)
	}
	if n := len(r.bundles(shop)); n != 2 {
		t.Fatalf("shop lists %d bundles, want 2", n)
	}

	deleter := r.bearer(r.token(r.editor, []string{"errors:delete"}, nil))
	deleted := deleter.Delete(path).Expect(204)
	if len(deleted.Body) != 0 {
		t.Fatalf("delete answered %q", deleted.Text())
	}
	left := r.bundles(shop)
	if len(left) != 1 {
		t.Fatalf("shop lists %d bundles, want 1", len(left))
	}
	eq(t, harness.At(left, "0.id"), cli, "shop keeps sentry-cli")
	eq(t, harness.At(r.bundles(admin), "0.id"), built, "admin keeps build A")
	if n := len(r.bundle(sha1Hex(buildA))); n != 1 {
		t.Fatalf("admin still uses it: %d bundles", n)
	}
	if resolved(shop) {
		t.Fatal("the shop's cached map is gone")
	}
	if !resolved(admin) {
		t.Fatal("admin still resolves")
	}
	if status := r.deleteBundle(r.editor, shop, built); status != 404 {
		t.Fatalf("second delete: status %d, want 404", status)
	}

	if status := r.deleteBundle(r.editor, admin, built); status != 204 {
		t.Fatalf("admin delete: status %d, want 204", status)
	}
	if n := len(r.bundles(admin)); n != 0 {
		t.Fatalf("admin lists %d bundles", n)
	}
	if n := len(r.bundle(sha1Hex(buildA))); n != 0 {
		t.Fatalf("%d bundles left", n)
	}
	if resolved(admin) {
		t.Fatal("admin no longer resolves")
	}
}

func TestUnusedSourceMapsArePruned(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	shop := r.app(r.editor, "Shop")
	admin := r.app(r.editor, "Admin")
	token := r.uploader(r.editor)
	r.uploadBundle(token, buildA, []string{shop.Slug})
	r.uploadBundle(token, buildB, []string{shop.Slug})
	r.uploadBundle(token, sentryCLI, []string{admin.Slug})
	r.editor.Delete("/api/error-apps/" + admin.ID).Expect(200)
	if n := len(r.bundle(sha1Hex(sentryCLI))); n != 1 {
		t.Fatalf("%d sentry-cli bundles before the prune, want 1", n)
	}

	// The pruner runs on the scheduler's first tick, so a restart with
	// backdated last uses stands in for 90 days passing.
	r.s.Stop()
	now := time.Now().UnixMilli()
	r.setLastUsedAt(shop, buildADebugID, now-91*day)
	r.setLastUsedAt(shop, buildBDebugID, now-day)
	r.prune(func() bool { return len(r.bundle(sha1Hex(sentryCLI))) == 0 })

	var kept []string
	for _, row := range r.fileRows(shop) {
		kept = append(kept, row[0])
	}
	eq(t, kept, []string{buildBDebugID}, "kept files")
	if n := len(r.bundle(sha1Hex(buildA))); n != 0 {
		t.Fatalf("%d build A bundles, want 0", n)
	}
	if n := len(r.bundle(sha1Hex(buildB))); n != 1 {
		t.Fatalf("%d build B bundles, want 1", n)
	}
}
