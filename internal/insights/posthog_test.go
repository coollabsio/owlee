package insights

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/coollabsio/owlee/internal/app"
)

func mapped(t *testing.T, event string) (eventPayload, sdkPlatform, bool) {
	t.Helper()
	value, ok := parseJSON([]byte(event))
	if !ok {
		t.Fatalf("not JSON: %s", event)
	}
	return mapPosthogEvent("pub_x", value)
}

func text(value *string) string {
	if value == nil {
		return "<nil>"
	}
	return *value
}

func TestAPageviewKeepsThePageAndDropsADirectReferrer(t *testing.T) {
	payload, sdk, ok := mapped(t, `{"event":"$pageview","properties":{
		"$current_url":"https://shop.example.com/cart?utm_source=x","$referrer":"$direct",
		"$screen_width":1440,"$screen_height":900,"$browser_language":"en-US",
		"$lib":"web","$os":"Mac OS X","title":"Cart"}}`)
	if !ok || payload.kind != "pageview" || text(payload.url) != "https://shop.example.com/cart?utm_source=x" ||
		text(payload.hostname) != "shop.example.com" || payload.referrer != nil || text(payload.screen) != "1440x900" ||
		text(payload.language) != "en-US" || text(payload.title) != "Cart" || sdk != (sdkPlatform{}) {
		t.Fatalf("payload = %+v, platform = %+v", payload, sdk)
	}
}

func TestAScreenIsAPageAndANativeSDKNamesTheDevice(t *testing.T) {
	payload, sdk, ok := mapped(t, `{"event":"$screen","properties":{
		"$screen_name":"Settings?tab#1","$lib":"posthog-ios","$os_name":"iOS","$device_type":"Mobile",
		"$screen_width":393.0,"$screen_height":852.0,"$locale":"de-DE"}}`)
	if !ok || payload.kind != "pageview" || text(payload.screen) != "393x852" || text(payload.language) != "de-DE" ||
		text(sdk.os) != "iOS" || text(sdk.device) != "Mobile" {
		t.Fatalf("payload = %+v, platform = %+v", payload, sdk)
	}
	page, ok := parsePage(*payload.url)
	if !ok || page.path != "/Settings?tab#1" || page.query != nil {
		t.Fatalf("page = %+v", page)
	}
	if _, _, ok := mapped(t, `{"event":"$screen","properties":{}}`); ok {
		t.Fatal("a screen without a name is kept")
	}
}

func TestWebVitalsBecomeAPerformanceEvent(t *testing.T) {
	payload, _, ok := mapped(t, `{"event":"$web_vitals","properties":{"$web_vitals_LCP_value":1800.5,"$web_vitals_CLS_value":0.02}}`)
	if !ok || payload.kind != "performance" || payload.vitals == nil || payload.vitals.LCP == nil || *payload.vitals.LCP != 1800.5 ||
		payload.vitals.CLS == nil || *payload.vitals.CLS != 0.02 || payload.vitals.INP != nil {
		t.Fatalf("payload = %+v", payload)
	}
	if _, _, ok := mapped(t, `{"event":"$web_vitals","properties":{}}`); ok {
		t.Fatal("vitals without a value are kept")
	}
}

func TestACustomEventKeepsOnlyItsOwnProperties(t *testing.T) {
	payload, _, ok := mapped(t, `{"event":"plan upgraded","properties":{"plan":"pro","seats":3,"token":"pub_x","distinct_id":"u1","$lib":"posthog-node"}}`)
	if !ok || payload.kind != "plan_upgraded" || jsonString(payload.data) != `{"plan":"pro","seats":3}` {
		t.Fatalf("payload = %+v", payload)
	}
}

func TestOtherDollarEventsAndAppOpensAreDropped(t *testing.T) {
	for _, name := range []string{"$autocapture", "$pageleave", "$set", "$identify", "$create_alias", "Application Opened", "Application Backgrounded"} {
		if _, _, ok := mapped(t, `{"event":"`+name+`","properties":{}}`); ok {
			t.Errorf("%s is kept", name)
		}
	}
	payload, _, ok := mapped(t, `{"event":"Application Installed","properties":{"version":"2.1","$lib":"posthog-ios"}}`)
	if !ok || payload.kind != "Application_Installed" || jsonString(payload.data) != `{"version":"2.1"}` {
		t.Fatalf("Application Installed = %+v", payload)
	}
}

func TestTheTokenComesFromTheHeaderTheBodyOrTheFirstEvent(t *testing.T) {
	parse := func(body string) any {
		value, ok := parseJSON([]byte(body))
		if !ok {
			t.Fatalf("not JSON: %s", body)
		}
		return value
	}
	batch := `{"api_key":"pub_a","batch":[{"event":"a"},{"event":"b"}]}`
	if token, events := unpackPosthog(parse(batch), nil); text(token) != "pub_a" || len(events) != 2 {
		t.Fatalf("batch: token = %s, events = %d", text(token), len(events))
	}
	bearer := "pub_b"
	if token, _ := unpackPosthog(parse(batch), &bearer); text(token) != "pub_b" {
		t.Fatalf("bearer: token = %s", text(token))
	}
	if token, _ := unpackPosthog(parse(`[{"event":"$pageview","properties":{"token":"pub_c"}}]`), nil); text(token) != "pub_c" {
		t.Fatalf("browser: token = %s", text(token))
	}
	token, events := unpackPosthog(parse(`{"api_key":"pub_d","event":"$pageview"}`), nil)
	if text(token) != "pub_d" || len(events) != 1 || events[0].(map[string]any)["event"] != "$pageview" {
		t.Fatalf("single: token = %s, events = %v", text(token), events)
	}
}

func TestBodiesCanBeBase64OrAFormField(t *testing.T) {
	json := `[{"event":"$pageview"}]`
	want, _ := parseJSON([]byte(json))
	encoded := base64.StdEncoding.EncodeToString([]byte(json))
	for _, body := range []string{encoded, "data=" + url.QueryEscape(encoded)} {
		if got, ok := parsePosthogBody([]byte(body)); !ok || !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %v, %v", body, got, ok)
		}
	}
	if _, ok := parsePosthogBody([]byte("not json")); ok {
		t.Error("plain text is read")
	}
	var gzipped bytes.Buffer
	writer := gzip.NewWriter(&gzipped)
	writer.Write([]byte(json))
	writer.Close()
	// Without a Content-Encoding header the gzip magic bytes decide.
	decoded, err := app.DecodeBody("", gzipped.Bytes(), posthogMaxBody)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := parsePosthogBody(decoded); !ok {
		t.Error("a gzip body is not read")
	}
}

func TestTheEventTimeFollowsPostHogCapture(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	oldest := now.AddDate(0, 0, -7)
	twoDaysAgo := now.AddDate(0, 0, -2)
	header := func(value string) http.Header {
		headers := http.Header{}
		headers.Set("PostHog-Request-Timestamp", value)
		return headers
	}
	for _, test := range []struct {
		name    string
		headers http.Header
		body    string
		event   string
		want    time.Time
	}{
		{"v1 header removes the clock skew", header("2026-12-04T13:00:00Z"), `{"created_at":"2000-01-01T00:00:00Z"}`,
			`{"timestamp":"2026-12-02T13:00:00.250Z"}`, twoDaysAgo},
		{"v1 created_at without the header", http.Header{}, `{"created_at":"2026-12-04T11:00:00Z"}`,
			`{"timestamp":"2026-12-02T11:00:00Z"}`, twoDaysAgo},
		{"skew correction turned off", header("2026-12-04T13:00:00Z"), `{}`,
			`{"timestamp":"2026-12-02T12:00:00Z","options":{"disable_skew_correction":true}}`, twoDaysAgo},
		{"legacy sent_at", http.Header{}, `{"sent_at":"2026-12-04T12:30:00+00:30"}`,
			`{"timestamp":"2026-12-02T12:30:00+00:30"}`, twoDaysAgo},
		{"no clock keeps the timestamp", http.Header{}, `[]`, `{"timestamp":"2026-12-02T12:00:00Z"}`, twoDaysAgo},
		{"offset wins", http.Header{}, `{"sent_at":"2026-12-04T12:00:00Z"}`,
			`{"timestamp":"2026-12-01T00:00:00Z","offset":172800000}`, twoDaysAgo},
		{"no timestamp is now", http.Header{}, `{}`, `{"event":"$screen"}`, now},
		{"a bad timestamp is now", http.Header{}, `{}`, `{"timestamp":"yesterday"}`, now},
		{"23 hours ahead is kept", http.Header{}, `{}`, `{"timestamp":"2026-12-05T11:00:00Z"}`, now.Add(23 * time.Hour)},
		{"more than 23 hours ahead is now", http.Header{}, `{}`, `{"timestamp":"2026-12-05T11:00:01Z"}`, now},
		{"older than the limit is now", http.Header{}, `{}`, `{"timestamp":"2026-11-27T11:59:59Z"}`, now},
		{"a huge offset is now", http.Header{}, `{}`, `{"offset":99999999999999999}`, now},
	} {
		body, _ := parseJSON([]byte(test.body))
		event, _ := parseJSON([]byte(test.event))
		if got := eventTime(event, sentAt(test.headers, body), now, oldest); got != test.want.Unix() {
			t.Errorf("%s: %v, want %v", test.name, time.Unix(got, 0).UTC(), test.want)
		}
	}
}

func TestAnEventKeepsOnlyAValidUUID(t *testing.T) {
	for event, want := range map[string]string{
		`{"event":"$pageview","uuid":"0193A1B2-C3D4-7E5F-8A9B-0C1D2E3F4A5B"}`: "0193a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b",
		`{"event":"$pageview","uuid":"not-a-uuid"}`:                           "<nil>",
		`{"event":"$pageview","uuid":42}`:                                     "<nil>",
		`{"event":"$pageview"}`:                                               "<nil>",
	} {
		payload, _, ok := mapped(t, event)
		if !ok || text(payload.uuid) != want {
			t.Fatalf("%s: uuid = %s", event, text(payload.uuid))
		}
	}
}

func TestTheEmbeddedArrayJSIsThePinnedRelease(t *testing.T) {
	if !strings.Contains(posthogArrayJS, `"`+posthogJSVersion+`"`) {
		t.Fatalf("array.js is not posthog-js %s", posthogJSVersion)
	}
}
