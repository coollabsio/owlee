package errortrack

import (
	"testing"

	"github.com/google/uuid"

	"github.com/coollabsio/owlee/internal/errortrack/proguard"
)

// Two R8 builds of the same app. Build B obfuscates every name differently,
// and its line ranges differ.
const (
	buildAMapping = `com.example.shop.CheckoutActivity -> com.example.shop.a:
# {"id":"sourceFile","fileName":"CheckoutActivity.kt"}
    1:1:void onCreate(android.os.Bundle):20:20 -> onCreate
    2:3:long com.example.shop.PriceKt.parse(java.lang.String):8:9 -> onCreate
    2:3:void onCreate(android.os.Bundle):21 -> onCreate
com.example.shop.PriceKt -> com.example.shop.b:
# {"id":"sourceFile","fileName":"Price.kt"}
    1:1:long parse(java.lang.String):8:8 -> a
com.example.shop.OrderException -> com.example.shop.c:
`
	buildBMapping = `com.example.shop.CheckoutActivity -> x.q:
# {"id":"sourceFile","fileName":"CheckoutActivity.kt"}
    5:5:void onCreate(android.os.Bundle):20:20 -> onCreate
    6:7:long com.example.shop.PriceKt.parse(java.lang.String):8:9 -> onCreate
    6:7:void onCreate(android.os.Bundle):21 -> onCreate
com.example.shop.PriceKt -> x.r:
# {"id":"sourceFile","fileName":"Price.kt"}
    1:1:long parse(java.lang.String):8:8 -> b
com.example.shop.OrderException -> x.s:
`
	mappingA = "c1bb4b30-c7f3-567b-8570-7b842517b44c"
	mappingB = "0f0f0f0f-0000-5000-8000-00000000000b"
)

func mustMapping(t *testing.T, text string) *proguard.Mapping {
	t.Helper()
	mapping, err := proguard.Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	return mapping
}

// androidEvent is a sentry-android event: frames caller first, with R8's
// `SourceFile` and the mapping UUID in debug_meta.
func androidEvent(t *testing.T, mappingUUID, exceptionPackage, exceptionClass, activity string, line int) map[string]any {
	t.Helper()
	return mustValue(t, `{
		"platform": "java",
		"exception": {"values": [{
			"type": "`+exceptionClass+`", "module": "`+exceptionPackage+`", "value": "bad total",
			"stacktrace": {"frames": [
				{"module": "android.app.Activity", "function": "performCreate", "filename": "Activity.java", "lineno": 8000},
				{"module": "`+activity+`", "function": "onCreate", "filename": "SourceFile", "lineno": `+itoa(line)+`, "in_app": true}
			]}
		}]},
		"debug_meta": {"images": [{"type": "proguard", "uuid": "`+mappingUUID+`"}]}
	}`).(map[string]any)
}

func itoa(n int) string { return string(marshalValue(n)) }

func lookupOf(mappings map[string]*proguard.Mapping) func(uuid.UUID) *proguard.Mapping {
	return func(id uuid.UUID) *proguard.Mapping { return mappings[id.String()] }
}

func TestResolvesJavaFramesAndExpandsInlineChains(t *testing.T) {
	event := androidEvent(t, mappingA, "com.example.shop", "c", "com.example.shop.a", 3)
	lookup := lookupOf(map[string]*proguard.Mapping{mappingA: mustMapping(t, buildAMapping)})
	equal(t, resolveJavaFrames(event, lookup), true)
	sameJSON(t, get(get(event, "exception"), "values"), `[{
		"type": "OrderException", "module": "com.example.shop", "value": "bad total",
		"stacktrace": {"frames": [
			{"module": "android.app.Activity", "function": "performCreate", "filename": "Activity.java", "lineno": 8000},
			{"module": "com.example.shop.CheckoutActivity", "function": "onCreate", "filename": "CheckoutActivity.kt",
			 "abs_path": "CheckoutActivity.kt", "lineno": 21, "in_app": true,
			 "data": {"proguard": "`+mappingA+`", "orig_module": "com.example.shop.a", "orig_function": "onCreate", "orig_lineno": 3, "orig_filename": "SourceFile"}},
			{"module": "com.example.shop.PriceKt", "function": "parse", "filename": "Price.kt",
			 "abs_path": "Price.kt", "lineno": 9, "in_app": true,
			 "data": {"proguard": "`+mappingA+`", "orig_module": "com.example.shop.a", "orig_function": "onCreate", "orig_lineno": 3, "orig_filename": "SourceFile"}}
		]}
	}]`)
	normalized := normalizeEvent(event)
	frames := normalized.Exceptions[0].Frames
	equal(t, frames[2].Minified.Kind, "proguard")
	equal(t, frames[2].Minified.URL, "com.example.shop.a")
	equal(t, *frames[2].Minified.Function, "onCreate")
	equal(t, frames[0].Minified == nil, true)
	equal(t, len(normalized.ProcessingErrors), 0)
}

func TestTwoBuildsGroupIntoOneIssue(t *testing.T) {
	lookup := lookupOf(map[string]*proguard.Mapping{
		mappingA: mustMapping(t, buildAMapping),
		mappingB: mustMapping(t, buildBMapping),
	})
	a := androidEvent(t, mappingA, "com.example.shop", "c", "com.example.shop.a", 2)
	b := androidEvent(t, mappingB, "x", "s", "x.q", 6)
	before := normalizeEvent(b).Fingerprint
	resolveJavaFrames(a, lookup)
	resolveJavaFrames(b, lookup)
	equal(t, normalizeEvent(a).Fingerprint, normalizeEvent(b).Fingerprint)
	equal(t, before != normalizeEvent(b).Fingerprint, true)
	equal(t, normalizeEvent(b).Title, normalizeEvent(a).Title)
}

func TestUnknownMappingLeavesFramesAndNotesIt(t *testing.T) {
	event := androidEvent(t, mappingB, "x", "s", "x.q", 6)
	original := marshalValue(get(event, "exception"))
	equal(t, resolveJavaFrames(event, lookupOf(map[string]*proguard.Mapping{mappingA: mustMapping(t, buildAMapping)})), true)
	equal(t, marshalValue(get(event, "exception")), original)
	sameJSON(t, event["errors"], `[{"type": "proguard_missing_mapping", "mapping_uuid": "`+mappingB+`"}]`)
	errors := normalizeEvent(event).ProcessingErrors
	equal(t, len(errors), 1)
	equal(t, errors[0], processingError{Type: "proguard_missing_mapping", URL: "", DebugID: mappingB})
}

func TestLeavesFramesTheMappingDoesNotName(t *testing.T) {
	event := mustValue(t, `{
		"exception": {"values": [{"type": "IllegalStateException", "module": "java.lang", "stacktrace": {"frames": [
			{"module": "kotlinx.coroutines.Job", "function": "a", "lineno": 3},
			{"module": "com.example.shop.a", "function": "onCreate", "lineno": 1, "platform": "native"},
			{"function": "onCreate", "lineno": 1}
		]}}]},
		"debug_meta": {"images": [{"type": "proguard", "uuid": "`+mappingA+`"}, {"type": "sourcemap", "debug_id": "`+mappingB+`"}]}
	}`)
	original := marshalValue(event)
	equal(t, resolveJavaFrames(event, lookupOf(map[string]*proguard.Mapping{mappingA: mustMapping(t, buildAMapping)})), false)
	equal(t, marshalValue(event), original)
}

func TestProguardImageIDs(t *testing.T) {
	event := mustValue(t, `{"debug_meta": {"images": [
		{"type": "proguard", "uuid": "`+mappingA+`"},
		{"type": "proguard", "uuid": "`+mappingA+`"},
		{"type": "proguard", "debug_id": "`+mappingB+`"},
		{"type": "proguard", "uuid": "../../etc/passwd"},
		{"type": "proguard", "uuid": "00000000-0000-5000-8000-000000000003"},
		{"type": "proguard", "uuid": "00000000-0000-5000-8000-000000000004"},
		{"type": "proguard", "uuid": "00000000-0000-5000-8000-000000000005"},
		{"type": "proguard", "uuid": "00000000-0000-5000-8000-000000000006"}
	]}}`)
	ids := proguardImageIDs(event)
	equal(t, len(ids), maxMappingsPerEvent)
	equal(t, ids[0].String(), mappingA)
	equal(t, ids[1].String(), mappingB)
}

func TestMappingIDFromTheUploadName(t *testing.T) {
	for name, want := range map[string]string{
		"/proguard/" + mappingA + ".txt": mappingA,
		"proguard/" + mappingA + ".txt":  mappingA,
		"mapping.txt":                    "",
		"/proguard/" + mappingA + ".so":  "",
	} {
		id, ok := mappingID(name)
		if got := map[bool]string{true: id.String(), false: ""}[ok]; got != want {
			t.Errorf("%s: got %q, want %q", name, got, want)
		}
	}
}
