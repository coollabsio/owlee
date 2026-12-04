package errortrack

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/coollabsio/owlee/internal/errortrack/sourcemap"
)

// Ports of the tests in crates/errors/src/artifact_bundle.rs and
// sourcemap_resolve.rs, and the source map test of event.rs.

const testMap = `{"version":3,"sources":["a.ts"],"names":[],"mappings":"AAAA"}`

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

type zipEntry struct {
	name string
	data []byte
}

func zipOf(t *testing.T, entries ...zipEntry) []byte {
	t.Helper()
	var out bytes.Buffer
	writer := zip.NewWriter(&out)
	for _, entry := range entries {
		file, err := writer.Create(entry.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write(entry.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func manifestOf(files string) []byte { return []byte(`{"files":` + files + `}`) }

func mustGunzip(t *testing.T, data []byte) []byte {
	t.Helper()
	out, err := gunzip(data)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func parseTestBundle(data []byte) (*parsedBundle, error) {
	return parseBundle(data, limitsForBundle(len(data)))
}

// sameJSON compares two values as serde_json Values print.
func sameJSON(t *testing.T, got any, want string) {
	t.Helper()
	if printed, expected := marshalValue(got), marshalValue(mustValue(t, want)); printed != expected {
		t.Fatalf("got  %s\nwant %s", printed, expected)
	}
}

func TestReadsRealToolBundles(t *testing.T) {
	for _, test := range []struct{ file, debugID, url string }{
		{"sentry-cli-bundle.zip", "509dc9fd-13b2-57ff-8986-96d65da9f299", "~/assets/index-DuDTLoMF.js"},
		{"vite-plugin-bundle.zip", "00ba5e44-f25a-4edb-a538-524d0b462113", "~/00ba5e44-f25a-4edb-a538-524d0b462113-0.js"},
	} {
		parsed, err := parseTestBundle(fixture(t, test.file))
		if err != nil {
			t.Fatal(err)
		}
		equal(t, parsed.skipped, int64(0))
		equal(t, len(parsed.files), 1)
		file := parsed.files[0]
		equal(t, file.debugID.String(), test.debugID)
		equal(t, file.url, test.url)
		equal(t, strings.Contains(string(mustGunzip(t, file.mapGz)), "parseOrderTotal"), true)
		equal(t, strings.Contains(string(mustGunzip(t, file.minifiedGz)), test.debugID), true)
	}
}

func TestPairsByDebugIDAndCountsSkippedFiles(t *testing.T) {
	id := "B4A1F2C3-0000-4000-8000-000000000001"
	data := zipOf(t,
		zipEntry{"manifest.json", manifestOf(`{
			"a.js.map": {"type": "source_map", "url": "~/a.js.map", "headers": {"Debug-Id": "` + id + `"}},
			"b.js.map": {"type": "source_map", "url": "~/b.js.map", "headers": {"debug-id": "not-a-uuid"}},
			"c.js": {"type": "minified_source", "url": "~/c.js", "headers": {"debug-id": "c0000000-0000-4000-8000-000000000003"}},
			"d.js.map": {"type": "source_map", "url": "~/d.js.map", "headers": {"debug-id": "d0000000-0000-4000-8000-000000000004"}},
			"e.js": {"type": "source", "url": "~/e.js", "headers": {}}
		}`)},
		zipEntry{"a.js.map", []byte(testMap)},
		zipEntry{"d.js.map", []byte(testMap)},
	)
	parsed, err := parseTestBundle(data)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, parsed.skipped, int64(2))
	var found []string
	for _, file := range parsed.files {
		found = append(found, fmt.Sprintf("%s %s %v", file.debugID, file.url, file.minifiedGz != nil))
	}
	equal(t, strings.Join(found, "\n"), "b4a1f2c3-0000-4000-8000-000000000001 ~/a.js.map false\n"+
		"d0000000-0000-4000-8000-000000000004 ~/d.js.map false")
}

func TestAnInvalidMapNamesItsPath(t *testing.T) {
	data := zipOf(t,
		zipEntry{"manifest.json", manifestOf(`{
			"files/x.js.map": {"type": "source_map", "url": "~/x.js.map", "headers": {"debug-id": "a0000000-0000-4000-8000-000000000001"}}
		}`)},
		zipEntry{"files/x.js.map", []byte(`{"version":3,"mappings":`)},
	)
	_, err := parseTestBundle(data)
	if err == nil || !strings.HasPrefix(err.Error(), "files/x.js.map is not a valid source map") {
		t.Fatalf("got %v", err)
	}
}

func TestRefusesTooManyEntries(t *testing.T) {
	entries := make([]zipEntry, 10_001)
	for index := range entries {
		entries[index] = zipEntry{fmt.Sprintf("%d.txt", index), nil}
	}
	_, err := parseTestBundle(zipOf(t, entries...))
	equal(t, fmt.Sprint(err), "The bundle has more than 10000 files.")
}

func TestCountsInflatedBytesWhileReading(t *testing.T) {
	data := zipOf(t,
		zipEntry{"manifest.json", manifestOf(`{
			"x.js.map": {"type": "source_map", "url": "~/x.js.map", "headers": {"debug-id": "a0000000-0000-4000-8000-000000000001"}}
		}`)},
		zipEntry{"x.js.map", bytes.Repeat([]byte(" "), 2048)},
	)
	_, err := parseBundle(data, bundleLimits{maxEntries: 10, maxFileBytes: 1024, maxTotalBytes: 1 << 20})
	equal(t, fmt.Sprint(err), "x.js.map is larger than 1024 bytes uncompressed.")
	_, err = parseBundle(data, bundleLimits{maxEntries: 10, maxFileBytes: 1 << 20, maxTotalBytes: 1024})
	equal(t, fmt.Sprint(err), "The files in the bundle are larger than 1024 bytes uncompressed.")
}

const (
	urlA = "https://shop.example/assets/index-DG_4suBc.js"
	urlB = "https://shop.example/assets/index-C76C13nd.js"
)

var mainTS = []string{
	`import { sumPrices } from "order-lib";`,
	``,
	`function parseOrderTotal(text: string): number {`,
	`  const order = JSON.parse(text);`,
	`  return sumPrices(order.items);`,
	`}`,
	``,
	`document.body.textContent = String(parseOrderTotal(location.hash.slice(1)));`,
}

// bundleCache is the debug ID and cache of the one file in a bundle.
func bundleCache(t *testing.T, name string) (uuid.UUID, *sourcemap.Cache) {
	t.Helper()
	parsed, err := parseTestBundle(fixture(t, name))
	if err != nil {
		t.Fatal(err)
	}
	file := parsed.files[0]
	cache, err := sourcemap.Build(mustGunzip(t, file.minifiedGz), mustGunzip(t, file.mapGz))
	if err != nil {
		t.Fatal(err)
	}
	return file.debugID, cache
}

type testFrame struct {
	line, column uint32
	function     string
}

func toJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// browserEvent is an event with one exception. frames are innermost first, as
// a V8 stack prints them.
func browserEvent(t *testing.T, images map[string]uuid.UUID, order []string, url string, frames []testFrame) map[string]any {
	t.Helper()
	list := []any{}
	for index := len(frames) - 1; index >= 0; index-- {
		frame := frames[index]
		list = append(list, map[string]any{"filename": url, "abs_path": url, "function": frame.function,
			"lineno": frame.line, "colno": frame.column, "in_app": true})
	}
	imageList := []any{}
	for _, codeFile := range order {
		imageList = append(imageList, map[string]any{"type": "sourcemap", "code_file": codeFile, "debug_id": images[codeFile].String()})
	}
	return mustValue(t, toJSON(t, map[string]any{
		"platform": "javascript",
		"exception": map[string]any{"values": []any{map[string]any{
			"type": "TypeError", "value": "Cannot read properties of undefined (reading 'reduce')",
			"stacktrace": map[string]any{"frames": list},
		}}},
		"debug_meta": map[string]any{"images": imageList},
	})).(map[string]any)
}

func buildAEvent(t *testing.T, debugID uuid.UUID) map[string]any {
	return browserEvent(t, map[string]uuid.UUID{urlA: debugID}, []string{urlA}, urlA,
		[]testFrame{{3, 775, "t"}, {3, 846, "e"}, {3, 902, "?"}, {3, 23, "?"}, {3, 931, "?"}})
}

func buildBEvent(t *testing.T, debugID uuid.UUID) map[string]any {
	return browserEvent(t, map[string]uuid.UUID{urlB: debugID}, []string{urlB}, urlB,
		[]testFrame{{3, 775, "t"}, {3, 879, "n"}, {3, 961, "?"}, {3, 23, "?"}, {3, 990, "?"}})
}

func rawFrames(raw map[string]any) []any {
	return firstException(raw)["stacktrace"].(map[string]any)["frames"].([]any)
}

// innermost is the frames innermost first.
func innermost(raw map[string]any) []map[string]any {
	frames := rawFrames(raw)
	out := make([]map[string]any, len(frames))
	for index, frame := range frames {
		out[len(frames)-1-index] = frame.(map[string]any)
	}
	return out
}

func resolveWith(raw map[string]any, caches map[uuid.UUID]*sourcemap.Cache) bool {
	return resolveJSFrames(raw, func(id uuid.UUID) *sourcemap.Cache { return caches[id] })
}

// handCache: generated column 0 of line 1 maps to `a.ts` line 1, column 1 to
// line 6, and line 2 to line 11. Line 6 is 200 characters long.
func handCache(t *testing.T) *sourcemap.Cache {
	t.Helper()
	lines := make([]string, 14)
	for index := range lines {
		lines[index] = fmt.Sprintf("line %d", index+1)
	}
	lines[5] = strings.Repeat("x", 200)
	sourceMap := toJSON(t, map[string]any{
		"version":        3,
		"sources":        []string{"webpack://shop/./src/a.ts"},
		"sourcesContent": []string{strings.Join(lines, "\n")},
		"names":          []string{},
		"mappings":       "AAAA,CAKA;AAKA",
	})
	cache, err := sourcemap.Build(nil, []byte(sourceMap))
	if err != nil {
		t.Fatal(err)
	}
	return cache
}

func testID(index uint32) uuid.UUID {
	return uuid.MustParse(fmt.Sprintf("a0000000-0000-4000-8000-%012x", index))
}

func TestResolvesARealViteBuild(t *testing.T) {
	debugID, cache := bundleCache(t, "orders-build-a.zip")
	raw := buildAEvent(t, debugID)
	equal(t, fmt.Sprint(sourcemapDebugIDs(raw)), fmt.Sprint([]uuid.UUID{debugID}))
	equal(t, resolveWith(raw, map[uuid.UUID]*sourcemap.Cache{debugID: cache}), true)
	frames := innermost(raw)

	parse := frames[1]
	sameJSON(t, parse["filename"], `"../../src/main.ts"`)
	sameJSON(t, parse["abs_path"], `"https://shop.example/src/main.ts"`)
	sameJSON(t, parse["function"], `"parseOrderTotal"`)
	sameJSON(t, []any{parse["lineno"], parse["colno"]}, `[5, 10]`)
	sameJSON(t, parse["pre_context"], toJSON(t, mainTS[0:4]))
	sameJSON(t, parse["context_line"], toJSON(t, mainTS[4]))
	sameJSON(t, parse["post_context"], toJSON(t, mainTS[5:8]))
	sameJSON(t, parse["in_app"], `true`)
	sameJSON(t, parse["data"], `{"sourcemap": "`+urlA+`", "resolved_with": "debug_id", "orig_lineno": 3, "orig_colno": 846, "orig_function": "e", "orig_abs_path": "`+urlA+`"}`)

	library := frames[0]
	sameJSON(t, library["filename"], `"../../node_modules/order-lib/index.js"`)
	sameJSON(t, library["function"], `"sumPrices"`)
	sameJSON(t, library["in_app"], `false`)

	sameJSON(t, frames[2]["function"], `"<anonymous>"`)
	sameJSON(t, []any{frames[2]["lineno"], frames[2]["colno"]}, `[8, 36]`)

	for _, runtime := range frames[3:] {
		sameJSON(t, runtime["abs_path"], `"`+urlA+`"`)
		sameJSON(t, runtime["in_app"], `true`)
		if _, ok := runtime["data"]; ok {
			t.Fatal("a runtime frame has data")
		}
	}
	sameJSON(t, raw["errors"], `[{"type": "js_invalid_source", "url": "`+urlA+`", "debug_id": "`+debugID.String()+`"}]`)
}

// `@sentry/browser` 11.22 sends `filename` and no `abs_path`.
func TestResolvesFramesThatHaveOnlyAFilename(t *testing.T) {
	debugID, cache := bundleCache(t, "orders-build-a.zip")
	raw := buildAEvent(t, debugID)
	forEachFrame(raw, func(frame map[string]any) { delete(frame, "abs_path") })
	equal(t, resolveWith(raw, map[uuid.UUID]*sourcemap.Cache{debugID: cache}), true)
	parse := innermost(raw)[1]
	sameJSON(t, parse["function"], `"parseOrderTotal"`)
	sameJSON(t, parse["abs_path"], `"https://shop.example/src/main.ts"`)
	sameJSON(t, parse["data"].(map[string]any)["orig_abs_path"], `"`+urlA+`"`)
}

func TestTwoBuildsOfTheSameSourceGroupTogether(t *testing.T) {
	idA, cacheA := bundleCache(t, "orders-build-a.zip")
	idB, cacheB := bundleCache(t, "orders-build-b.zip")
	a, b := buildAEvent(t, idA), buildBEvent(t, idB)
	if normalizeEvent(cloneValue(a)).Fingerprint == normalizeEvent(cloneValue(b)).Fingerprint {
		t.Fatal("minified builds already group together")
	}
	resolveWith(a, map[uuid.UUID]*sourcemap.Cache{idA: cacheA})
	resolveWith(b, map[uuid.UUID]*sourcemap.Cache{idB: cacheB})
	equal(t, normalizeEvent(a).Fingerprint, normalizeEvent(b).Fingerprint)
}

func TestFirstPositionMapsToTheFirstToken(t *testing.T) {
	cache := handCache(t)
	raw := browserEvent(t, map[string]uuid.UUID{urlA: testID(0)}, []string{urlA}, urlA, []testFrame{{1, 1, "t"}})
	resolveWith(raw, map[uuid.UUID]*sourcemap.Cache{testID(0): cache})
	frame := innermost(raw)[0]
	sameJSON(t, []any{frame["lineno"], frame["colno"]}, `[1, 1]`)
	sameJSON(t, frame["context_line"], `"line 1"`)
	sameJSON(t, frame["pre_context"], `[]`)
	sameJSON(t, frame["filename"], `"./src/a.ts"`)
	sameJSON(t, frame["abs_path"], `"webpack://shop/./src/a.ts"`)
	// No minified source, so no scope.
	sameJSON(t, frame["function"], `"t"`)
}

func TestContextIsFiveLinesEachWayAndCut(t *testing.T) {
	cache := handCache(t)
	raw := browserEvent(t, map[string]uuid.UUID{urlA: testID(0)}, []string{urlA}, urlA, []testFrame{{1, 2, "t"}})
	resolveWith(raw, map[uuid.UUID]*sourcemap.Cache{testID(0): cache})
	frame := innermost(raw)[0]
	sameJSON(t, frame["lineno"], `6`)
	sameJSON(t, frame["context_line"], `"`+strings.Repeat("x", 150)+`"`)
	sameJSON(t, frame["pre_context"], `["line 1", "line 2", "line 3", "line 4", "line 5"]`)
	sameJSON(t, frame["post_context"], `["line 7", "line 8", "line 9", "line 10", "line 11"]`)
}

func TestUnmatchedFramesStayAndUnknownDebugIDsAddOneError(t *testing.T) {
	cache := handCache(t)
	raw := browserEvent(t, map[string]uuid.UUID{urlA: testID(0), urlB: testID(1)}, []string{urlA, urlB}, urlA,
		[]testFrame{{1, 1, "t"}})
	other := `{"abs_path": "https://shop.example/vendor.js", "function": "v", "lineno": 1, "colno": 1}`
	missing := `{"abs_path": "async ` + urlB + `", "function": "m", "lineno": 1, "colno": 5}`
	stack := firstException(raw)["stacktrace"].(map[string]any)
	stack["frames"] = append(rawFrames(raw), mustValue(t, other), mustValue(t, missing), mustValue(t, missing))

	equal(t, resolveWith(raw, map[uuid.UUID]*sourcemap.Cache{testID(0): cache}), true)
	frames := innermost(raw)
	sameJSON(t, frames[2], other)
	sameJSON(t, frames[0], missing)
	sameJSON(t, raw["errors"], `[{"type": "js_no_source", "url": "`+urlB+`", "debug_id": "`+testID(1).String()+`"}]`)
}

func TestResolvesTenDebugIDsAtMost(t *testing.T) {
	cache := handCache(t)
	images := map[string]uuid.UUID{}
	var order []string
	frames := []any{}
	for index := range 11 {
		url := fmt.Sprintf("https://shop.example/%d.js", index)
		images[url] = testID(uint32(index))
		order = append(order, url)
		frames = append(frames, mustValue(t, `{"abs_path": "`+url+`", "function": "t", "lineno": 1, "colno": 1}`))
	}
	raw := browserEvent(t, images, order, order[0], nil)
	firstException(raw)["stacktrace"].(map[string]any)["frames"] = frames

	var first10 []uuid.UUID
	for index := range 10 {
		first10 = append(first10, testID(uint32(index)))
	}
	equal(t, fmt.Sprint(sourcemapDebugIDs(raw)), fmt.Sprint(first10))
	resolveJSFrames(raw, func(uuid.UUID) *sourcemap.Cache { return cache })
	resolved := 0
	for _, frame := range rawFrames(raw) {
		if data, ok := frame.(map[string]any)["data"].(map[string]any); ok && data["resolved_with"] == "debug_id" {
			resolved++
		}
	}
	equal(t, resolved, 10)
	sameJSON(t, raw["errors"], `[{"type": "js_too_many_sources", "url": "`+order[10]+`", "debug_id": "`+testID(10).String()+`"}]`)
}

func TestEventsWithoutImagesDoNoLookup(t *testing.T) {
	raw := browserEvent(t, nil, nil, urlA, []testFrame{{3, 846, "e"}})
	before := marshalValue(raw)
	equal(t, len(sourcemapDebugIDs(raw)), 0)
	changed := resolveJSFrames(raw, func(uuid.UUID) *sourcemap.Cache { panic("no lookup expected") })
	equal(t, changed, false)
	equal(t, marshalValue(raw), before)
}

func TestJoinsSourcePathsToTheMinifiedURL(t *testing.T) {
	for _, test := range []struct{ base, path, joined string }{
		{"https://a.example/assets/x.js", "../../src/main.ts", "https://a.example/src/main.ts"},
		{"https://a.example/assets/x.js", "./y.ts", "https://a.example/assets/y.ts"},
		{"https://a.example/assets/x.js", "~/z.ts", "https://a.example/z.ts"},
		{"https://a.example/assets/x.js", "/z.ts", "https://a.example/z.ts"},
		{"app:///main.js", "../src/a.ts", "app:///src/a.ts"},
		{"/srv/app/dist/x.js", "../src/a.ts", "/srv/app/src/a.ts"},
		{"https://a.example/x.js", "webpack://shop/./src/a.ts", "webpack://shop/./src/a.ts"},
	} {
		equal(t, joinPaths(test.base, test.path), test.joined)
	}
	for _, test := range []struct{ name, filename string }{
		{"webpack://shop/./src/a.ts", "./src/a.ts"},
		{"webpack:///../node_modules/x/y.js", "../node_modules/x/y.js"},
		{"webpack://shop/~/lodash/index.js", "~/lodash/index.js"},
	} {
		equal(t, webpackFilename(test.name), test.filename)
	}
}

func TestReadsSourceMapOriginAndErrorsWithoutChangingTheFingerprint(t *testing.T) {
	raw := sample(t)
	frames := firstException(raw)["stacktrace"].(map[string]any)["frames"].([]any)
	frames[1].(map[string]any)["data"] = mustValue(t, `{
		"sourcemap": "https://shop.example/assets/index.js",
		"resolved_with": "debug_id",
		"orig_lineno": 3,
		"orig_colno": 846,
		"orig_function": "e",
		"orig_abs_path": "https://shop.example/assets/index.js"
	}`)
	raw["errors"] = mustValue(t, `[
		{"type": "js_no_source", "url": "https://shop.example/assets/vendor.js", "debug_id": "c0ffee"},
		{"type": "native_missing_dsym", "url": "x", "debug_id": "y"}
	]`)
	event := normalizeEvent(raw)
	minified := event.Exceptions[0].Frames[1].Minified
	equal(t, minified.URL, "https://shop.example/assets/index.js")
	equal(t, *minified.Lineno, uint32(3))
	equal(t, *minified.Colno, uint32(846))
	equal(t, str(minified.Function), "e")
	equal(t, event.Exceptions[0].Frames[0].Minified == nil, true)
	equal(t, len(event.ProcessingErrors), 1)
	equal(t, event.ProcessingErrors[0].Type, "js_no_source")
	equal(t, event.Fingerprint, normalizeEvent(sample(t)).Fingerprint)
}
