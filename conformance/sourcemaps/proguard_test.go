package sourcemaps

import (
	"strings"
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
)

// Two R8 builds of one Android app with different obfuscated names and line
// ranges. The UUIDs are what `sentry-cli proguard uuid` prints for them.
var (
	proguardA = fixture("proguard-a.txt")
	proguardB = fixture("proguard-b.txt")
)

const (
	proguardAUUID = "c1bb4b30-c7f3-567b-8570-7b842517b44c"
	proguardBUUID = "2bf75850-46e9-5acf-8089-69e02e3a6cd4"
)

func difsPath(project string) string {
	return "/api/0/projects/owlee/" + project + "/files/difs/assemble/"
}

// assembleDifs is sentry-cli's assemble call for one file.
func (r *rig) assembleDifs(token, project, name string, data []byte, chunks ...string) *harness.Response {
	r.t.Helper()
	return r.bearer(token).Post(difsPath(project), map[string]any{
		sha1Hex(data): map[string]any{"name": name, "chunks": chunks},
	})
}

// uploadMapping uploads a mapping as sentry-cli does: assemble, the missing
// chunk, assemble again.
func (r *rig) uploadMapping(token, project, uuid string, data []byte) {
	r.t.Helper()
	name := "/proguard/" + uuid + ".txt"
	checksum := sha1Hex(data)
	r.assembleDifs(token, project, name, data, checksum).Expect(200).
		Eq(checksum, map[string]any{"state": "not_found", "missingChunks": []string{checksum}})
	r.uploadChunk(token, data)
	r.assembleDifs(token, project, name, data, checksum).Expect(200).
		Eq(checksum, map[string]any{"state": "ok", "missingChunks": []string{}})
}

// androidEvent is a sentry-android event: frames caller first, R8's
// `SourceFile`, and the mapping UUID in debug_meta.
func androidEvent(mappingUUID, exception, activity string, line int) map[string]any {
	module, name := exception[:strings.LastIndexByte(exception, '.')], exception[strings.LastIndexByte(exception, '.')+1:]
	return map[string]any{
		"platform": "java",
		"exception": map[string]any{"values": []any{map[string]any{
			"type": name, "module": module, "value": "Total is not a number",
			"stacktrace": map[string]any{"frames": []any{
				map[string]any{"module": "android.app.Activity", "function": "performCreate", "filename": "Activity.java", "lineno": 8000},
				map[string]any{"module": activity, "function": "onCreate", "filename": "SourceFile", "lineno": line, "in_app": true},
			}},
		}}},
		"debug_meta": map[string]any{"images": []any{map[string]any{"type": "proguard", "uuid": mappingUUID}}},
	}
}

func TestProguardMappingsResolveAndroidFrames(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	shop := r.app(r.editor, "Shop")
	other := r.app(r.editor, "Other")
	token := r.uploader(r.editor)
	r.uploadMapping(token, shop.Slug, proguardAUUID, proguardA)
	r.uploadMapping(token, shop.ID, proguardBUUID, proguardB)

	// Build A at obfuscated line 3: an inlined `PriceKt.format` in `onCreate`.
	first := r.ingest(shop, androidEvent(proguardAUUID, "com.example.shop.c", "com.example.shop.a", 3))
	first.Eq("exceptions.0.type", "OrderException").Eq("processingErrors", []any{})
	got := frames(first)
	if len(got) != 3 {
		t.Fatalf("frames %s", harness.Show(got))
	}
	eq(t, []any{harness.At(got[0], "module"), harness.At(got[0], "function"), harness.At(got[0], "filename"), harness.At(got[0], "lineno")},
		[]any{"com.example.shop.PriceKt", "format", "Price.kt", 9}, "inlined frame")
	eq(t, []any{harness.At(got[1], "module"), harness.At(got[1], "function"), harness.At(got[1], "filename"), harness.At(got[1], "lineno")},
		[]any{"com.example.shop.CheckoutActivity", "onCreate", "CheckoutActivity.kt", 21}, "outer frame")
	eq(t, harness.At(got[1], "minified"), map[string]any{
		"kind": "proguard", "url": "com.example.shop.a", "absPath": "SourceFile", "function": "onCreate", "lineno": 3, "colno": nil,
	}, "minified")
	eq(t, harness.At(got[2], "module"), "android.app.Activity", "a class the mapping does not name")
	eq(t, harness.At(got[2], "minified"), nil, "unchanged frame")

	// Build B names everything differently, and groups into the same issue.
	second := r.ingest(shop, androidEvent(proguardBUUID, "x.s", "x.q", 9))
	eq(t, second.At("fingerprint"), first.At("fingerprint"), "fingerprint")
	eq(t, harness.At(frames(second)[0], "function"), "format", "build B inlined frame")
	// hook: sql the event page does not name its issue
	if n := r.count("SELECT CAST(COUNT(*) AS BIGINT) FROM issues WHERE app_id = $1", shop.ID); n != 1 {
		t.Fatalf("%d issues, want 1", n)
	}

	// An unknown UUID leaves the frames and says so.
	unknown := "0a0a0a0a-0000-5000-8000-000000000001"
	missing := r.ingest(shop, androidEvent(unknown, "x.s", "x.q", 9))
	missing.Eq("exceptions.0.type", "s").
		Eq("processingErrors", []any{map[string]any{"type": "proguard_missing_mapping", "url": "", "debugId": unknown}})
	eq(t, harness.At(frames(missing)[0], "module"), "x.q", "obfuscated frame")

	// Another app of the workspace does not use the shop's mappings.
	foreign := r.ingest(other, androidEvent(proguardAUUID, "com.example.shop.c", "com.example.shop.a", 3))
	foreign.Eq("exceptions.0.type", "c").
		Eq("processingErrors", []any{map[string]any{"type": "proguard_missing_mapping", "url": "", "debugId": proguardAUUID}})

	// The list shows the mappings, and a deleted mapping no longer resolves.
	listed := r.bundles(shop)
	if len(listed) != 2 {
		t.Fatalf("%d bundles, want 2", len(listed))
	}
	eq(t, []any{harness.At(listed, "0.kind"), harness.At(listed, "0.debugId"), harness.At(listed, "0.fileCount"), harness.At(listed, "0.release")},
		[]any{"proguard", proguardBUUID, 1, nil}, "newest mapping")
	eq(t, harness.At(listed, "1.debugId"), proguardAUUID, "older mapping")
	eq(t, r.deleteBundle(r.editor, shop, harness.At(listed, "1.id").(string)), 204, "delete")
	r.ingest(shop, androidEvent(proguardAUUID, "com.example.shop.c", "com.example.shop.a", 3)).Eq("exceptions.0.type", "c")
}

func TestProguardUploadRefusals(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	shop := r.app(r.editor, "Shop")
	token := r.uploader(r.editor)
	checksum := sha1Hex(proguardA)

	r.editor.Post(difsPath(shop.Slug), map[string]any{}).Expect(401)
	r.bearer(r.token(r.editor, []string{"errors:write"}, nil)).Post(difsPath(shop.Slug), map[string]any{}).Problem(403, "missing_scope")
	r.assembleDifs(token, "no-such-app", "/proguard/"+proguardAUUID+".txt", proguardA, checksum).Expect(404)

	// Other debug files are refused before their chunks are sent.
	r.assembleDifs(token, shop.Slug, "libapp.so", proguardA, checksum).Expect(200).Eq(checksum, map[string]any{
		"state": "error", "missingChunks": []string{},
		"detail": "Owlee stores only ProGuard mappings as debug files. Upload JavaScript source maps with `sentry-cli sourcemaps upload`.",
	})

	notMapping := []byte("hello\nworld\n")
	chunk := r.uploadChunk(token, notMapping)
	r.assembleDifs(token, shop.Slug, "/proguard/"+proguardAUUID+".txt", notMapping, chunk).Expect(200).Eq(chunk, map[string]any{
		"state": "error", "missingChunks": []string{},
		"detail": "The file is not a valid ProGuard mapping: it has no class line, so it is not a ProGuard mapping.",
	})

	many := map[string]any{}
	for i := range 33 {
		many[sha1Hex([]byte{byte(i)})] = map[string]any{"name": "/proguard/x.txt", "chunks": []string{}}
	}
	r.bearer(token).Post(difsPath(shop.Slug), many).Expect(400)

	// A name with no UUID: the UUID is computed from the content, as sentry-cli does.
	r.uploadChunk(token, proguardA)
	r.assembleDifs(token, shop.Slug, "mapping.txt", proguardA, checksum).Expect(200).Eq(checksum+".state", "ok")
	eq(t, harness.At(r.bundles(shop), "0.debugId"), proguardAUUID, "computed UUID")
}

func TestProguardMappingsHaveACapPerApp(t *testing.T) {
	t.Parallel()
	s := harness.Start(t, harness.Env("OWLEE_PROGUARD_MAX_APP_BYTES", "800"))
	r := &rig{t: t, s: s, editor: s.Editor()}
	shop := r.app(r.editor, "Shop")
	token := r.uploader(r.editor)
	r.uploadMapping(token, shop.Slug, proguardAUUID, proguardA)
	checksum := r.uploadChunk(token, proguardB)
	hit := r.assembleDifs(token, shop.Slug, "/proguard/"+proguardBUUID+".txt", proguardB, checksum).Expect(200)
	eq(t, hit.At(checksum+".state"), "error", "state")
	if detail := hit.Str(checksum + ".detail"); !strings.Contains(detail, "would pass its cap of 800 bytes") {
		t.Fatalf("detail %q", detail)
	}
}
