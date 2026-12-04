package errortrack

import (
	"testing"

	"github.com/google/uuid"

	"github.com/coollabsio/owlee/internal/errortrack/sourcemap"
)

// testdata/hermes is a React Native release build with Hermes, uploaded by
// `sentry-cli react-native gradle` (see its README). These are the frames of
// its stack.txt, innermost first: Hermes prints `address at
// index.android.bundle:1:<bytecode offset>`.
var hermesStack = []testFrame{
	{1, 2048, "sumPrices"},
	{1, 2122, "parseOrderTotal"},
	{1, 2003, "main"},
	{1, 1962, "anonymous"},
	{1, 1747, "loadModuleImplementation"},
}

// hermesResolved is what metro-symbolicate gives for hermesStack: file, line,
// 1-based column, function and in_app.
const hermesResolved = `[
	["src/orders.js", 2, 22, "sumPrices", true],
	["src/orders.js", 9, 19, "parseOrderTotal", true],
	["index.js", 4, 25, "main", true],
	["index.js", 8, 7, "<global>", true],
	["node_modules/metro-runtime/src/polyfills/require.js", 285, 12, "loadModuleImplementation", false]
]`

func hermesCache(t *testing.T) (uuid.UUID, map[uuid.UUID]*sourcemap.Cache) {
	t.Helper()
	debugID, cache := bundleCache(t, "hermes/sentry-cli-bundle.zip")
	return debugID, map[uuid.UUID]*sourcemap.Cache{debugID: cache}
}

func resolvedHermesFrames(raw map[string]any) []any {
	var out []any
	for _, frame := range innermost(raw) {
		out = append(out, []any{frame["filename"], frame["lineno"], frame["colno"], frame["function"], frame["in_app"]})
	}
	return out
}

// @sentry/react-native names the bundle `app:///index.android.bundle`, drops
// abs_path, and adds 1 to the bytecode offset (rewriteframes.js).
func TestResolvesSentryReactNativeHermesFrames(t *testing.T) {
	debugID, caches := hermesCache(t)
	const bundle = "app:///index.android.bundle"
	frames := make([]testFrame, len(hermesStack))
	for index, frame := range hermesStack {
		frames[index] = testFrame{frame.line, frame.column + 1, frame.function}
	}
	raw := browserEvent(t, map[string]uuid.UUID{bundle: debugID}, []string{bundle}, bundle, frames)
	forEachFrame(raw, func(frame map[string]any) { delete(frame, "abs_path") })

	equal(t, resolveWith(raw, caches), true)
	sameJSON(t, resolvedHermesFrames(raw), hermesResolved)
	sameJSON(t, innermost(raw)[0]["abs_path"], `"app:///src/orders.js"`)
	sameJSON(t, innermost(raw)[0]["context_line"], `"  return items.reduce(function (total, item) {"`)
}

// posthog-react-native sends the bytecode offset as it is, with the platform
// `hermes`, the file name without `address at`, and the bundle's chunk id.
// The map here was uploaded under that id.
func TestResolvesPostHogReactNativeHermesFrames(t *testing.T) {
	debugID, caches := hermesCache(t)
	frames := []any{}
	for index := len(hermesStack) - 1; index >= 0; index-- {
		frame := hermesStack[index]
		frames = append(frames, map[string]any{"platform": "hermes", "filename": "index.android.bundle", "function": frame.function,
			"lineno": frame.line, "colno": frame.column, "in_app": true, "chunk_id": debugID.String()})
	}
	raw := mappedPosthog(t, toJSON(t, map[string]any{"event": "$exception", "properties": map[string]any{
		"$exception_list": []any{map[string]any{"type": "TypeError", "value": "Cannot read property 'reduce' of null",
			"stacktrace": map[string]any{"type": "raw", "frames": frames}}},
	}}))

	equal(t, resolveWith(raw, caches), true)
	sameJSON(t, resolvedHermesFrames(raw), hermesResolved)
}
