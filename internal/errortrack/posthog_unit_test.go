package errortrack

import (
	"net/http"
	"testing"
)

func mappedPosthog(t *testing.T, event string) map[string]any {
	t.Helper()
	value, err := decodeValue([]byte(event))
	if err != nil {
		t.Fatal(err)
	}
	return posthogToSentry(&http.Request{Header: http.Header{}}, value.(map[string]any), 1_800_000_000)
}

func TestAnAndroidExceptionKeepsItsFramesAndFingerprint(t *testing.T) {
	event := normalizeEvent(mappedPosthog(t, `{"event":"$exception","distinct_id":"u1","properties":{
		"$lib":"posthog-android","$exception_fingerprint":"checkout-crash","$exception_list":[
		{"type":"java.lang.IllegalStateException","value":"no cart","stacktrace":{"frames":[
			{"platform":"java","module":"com.shop.Cart","function":"open","filename":"Cart.java","lineno":12,"in_app":true}]}}]}}`))
	equal(t, deref(event.Platform, ""), "java")
	equal(t, event.Title, "java.lang.IllegalStateException: no cart")
	equal(t, deref(event.Exceptions[0].Frames[0].Module, ""), "com.shop.Cart")
	equal(t, event.User["id"].(string), "u1")
	equal(t, event.Fingerprint, fingerprintOf(map[string]any{"fingerprint": []any{"checkout-crash"}}, nil, nil))
}

func TestAnAppleFrameKeepsItsAddresses(t *testing.T) {
	raw := mappedPosthog(t, `{"event":"$exception","properties":{"$exception_list":[{"type":"NSRangeException",
		"stacktrace":{"frames":[{"platform":"apple","instruction_addr":"0x1000","image_addr":"0x0","in_app":true}]}}],
		"$debug_images":[{"type":"macho","debug_id":"x","image_addr":"0x0"}]}}`)
	equal(t, raw["platform"].(string), "cocoa")
	frame := get(get(get(raw, "exception"), "values").([]any)[0], "stacktrace").(map[string]any)["frames"].([]any)[0].(map[string]any)
	equal(t, frame["instruction_addr"].(string), "0x1000")
	equal(t, frame["image_addr"].(string), "0x0")
	images, _ := getArray(raw["debug_meta"], "images")
	equal(t, len(images), 1)
}

func TestAChunkIDNamesTheSourceMapOfItsFile(t *testing.T) {
	raw := mappedPosthog(t, `{"event":"$exception","properties":{"$exception_list":[{"type":"Error",
		"stacktrace":{"frames":[{"platform":"web:javascript","filename":"https://shop.test/app.js","lineno":1,"colno":5,
		"chunk_id":"8b5c5e6f-1d1e-4d3b-9b8a-1f7a3c6f9e01"}]}}]}}`)
	images := imagesOf(raw)
	equal(t, images["https://shop.test/app.js"].String(), "8b5c5e6f-1d1e-4d3b-9b8a-1f7a3c6f9e01")
	equal(t, len(sourcemapDebugIDs(raw)), 1)
}

func TestAMapIDThatIsAUUIDNamesAProguardMapping(t *testing.T) {
	raw := mappedPosthog(t, `{"event":"$exception","properties":{"$exception_list":[{"type":"c","module":"a.b",
		"stacktrace":{"frames":[
			{"platform":"java","module":"a.b.d","function":"a","lineno":3,"map_id":"c1bb4b30-c7f3-567b-8570-7b842517b44c"},
			{"platform":"java","module":"a.b.d","function":"b","lineno":4,"map_id":"c1bb4b30-c7f3-567b-8570-7b842517b44c"},
			{"platform":"java","module":"a.b.e","function":"b","lineno":4,"map_id":"com.shop@1.0+1"}]}}]}}`)
	ids := proguardImageIDs(raw)
	equal(t, len(ids), 1)
	equal(t, ids[0].String(), "c1bb4b30-c7f3-567b-8570-7b842517b44c")
}

func TestAnOldEventWithoutAListKeepsItsTypeAndMessage(t *testing.T) {
	event := normalizeEvent(mappedPosthog(t, `{"event":"$exception","properties":{"$exception_type":"Error","$exception_message":"boom"}}`))
	equal(t, event.Title, "Error: boom")
	equal(t, event.Level, "error")
}
