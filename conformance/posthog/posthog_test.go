// Package posthog checks the PostHog intake: PostHog SDKs send analytics to
// /api/posthog.
package posthog

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
)

const browser = "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_5) AppleWebKit/537.36 Chrome/128.0.0.0 Safari/537.36"

func send(s *harness.Server, path string, header map[string]string, body []byte) *harness.Response {
	return s.Anon().Send(harness.Req{Method: "POST", Path: path, Header: header, Body: body})
}

func gzipJSON(t *testing.T, v any) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// events lists the stored events of a site as [event_type, pathname, os, device].
func events(t *testing.T, s *harness.Server, siteID string) [][4]any {
	t.Helper()
	// hook: sql the stored event rows have no HTTP reader that shows the os and device per event
	rows, err := s.DB().Query("SELECT event_type, pathname, os, device FROM insight_events WHERE site_id = $1 ORDER BY event_type, pathname", siteID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := [][4]any{}
	for rows.Next() {
		var kind string
		var path, os, device *string
		if err := rows.Scan(&kind, &path, &os, &device); err != nil {
			t.Fatal(err)
		}
		out = append(out, [4]any{kind, path, os, device})
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func wantEvents(t *testing.T, got [][4]any, want [][4]any) {
	t.Helper()
	if !harness.JSONEqual(got, want) {
		t.Fatalf("events = %s, want %s", harness.Show(got), harness.Show(want))
	}
}

func TestPosthogJsSendsAGzipBatchFromTheSitesOrigin(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	site := editor.Post("/api/sites", map[string]any{"project_id": editor.Project, "name": "Shop", "domain": "shop.test"}).Expect(201).
		Eq("posthog_host", s.URL+"/api/posthog")
	token := site.Str("public_id")
	props := func(extra map[string]any) map[string]any {
		base := map[string]any{"token": token, "distinct_id": "$posthog_cookieless", "$lib": "web", "$current_url": "https://shop.test/cart"}
		for k, v := range extra {
			base[k] = v
		}
		return base
	}
	batch := []any{
		map[string]any{"event": "$pageview", "properties": props(nil)},
		map[string]any{"event": "$autocapture", "properties": props(nil)},
		map[string]any{"event": "added to cart", "properties": props(map[string]any{"sku": "A1"})},
		map[string]any{"event": "$pageview", "properties": map[string]any{"token": "pub_someone_else", "$current_url": "https://shop.test/x"}},
	}
	header := map[string]string{"Content-Type": "text/plain", "Origin": "https://shop.test", "User-Agent": browser}
	send(s, "/api/posthog/e/?compression=gzip-js&ver=1.200.0", header, gzipJSON(t, batch)).Expect(200).Eq("status", 1)
	wantEvents(t, events(t, s, site.Str("id")), [][4]any{
		{"added_to_cart", "/cart", "macOS", "Desktop"},
		{"pageview", "/cart", "macOS", "Desktop"},
	})

	other := map[string]string{"Content-Type": "text/plain", "Origin": "https://evil.test", "User-Agent": browser}
	send(s, "/api/posthog/e/", other, gzipJSON(t, batch)).Expect(403)
}

func TestAnAppWithoutOriginNeedsTheSiteSwitch(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	site := editor.Post("/api/sites", map[string]any{"project_id": editor.Project, "name": "App", "domain": "app.test"}).Expect(201).
		Eq("accept_without_origin", false)
	siteID, token := site.Str("id"), site.Str("public_id")
	batch := map[string]any{
		"api_key": token,
		"batch": []any{map[string]any{
			"event":       "$screen",
			"distinct_id": "device-1",
			"properties":  map[string]any{"$screen_name": "Settings", "$lib": "posthog-android", "$os_name": "Android", "$device_type": "Tablet"},
		}},
	}
	header := map[string]string{"Content-Type": "application/json", "Content-Encoding": "gzip", "User-Agent": "posthog-android/3.20.0"}
	send(s, "/api/posthog/batch", header, gzipJSON(t, batch)).Expect(403)
	editor.Put("/api/sites/"+siteID+"/origin", map[string]any{"accept_without_origin": true}).Expect(200).
		Eq("accept_without_origin", true)
	send(s, "/api/posthog/batch", header, gzipJSON(t, batch)).Expect(200)

	// Capture v1, as the iOS and Python SDKs send it, with the token in the header.
	v1, err := json.Marshal(map[string]any{
		"created_at": "2026-12-02T10:00:00Z",
		"batch": []any{map[string]any{
			"event":      "$screen",
			"properties": map[string]any{"$screen_name": "Home", "$os_name": "iOS", "$device_type": "Mobile"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	bearer := map[string]string{"Content-Type": "application/json", "Authorization": "Bearer " + token, "User-Agent": "posthog-ios/3.30.0"}
	send(s, "/api/posthog/i/v1/analytics/events", bearer, v1).Expect(200)
	wantEvents(t, events(t, s, siteID), [][4]any{
		{"pageview", "/Home", "iOS", "Mobile"},
		{"pageview", "/Settings", "Android", "Tablet"},
	})

	unknown := send(s, "/api/posthog/batch/", map[string]string{"Content-Type": "application/json"}, []byte(`{"api_key":"pub_nope","batch":[]}`))
	if unknown.Status/100 != 4 {
		t.Fatalf("unknown token: status %d\n%s", unknown.Status, unknown.Text())
	}
	send(s, "/api/posthog/flags/?v=2", nil, []byte(`{"token":"`+token+`","distinct_id":"u1"}`)).Expect(200).Eq("featureFlags", map[string]any{})
}

// TestANativeSDKIsHashedByItsDeviceProperties: an app SDK's user agent is the
// same on every device, so two phones behind one address must still be two
// visitors. A server SDK sends no device properties and keeps the user agent.
func TestANativeSDKIsHashedByItsDeviceProperties(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	site := editor.Post("/api/sites", map[string]any{"project_id": editor.Project, "name": "App", "domain": "app.test"}).Expect(201)
	siteID, token := site.Str("id"), site.Str("public_id")
	editor.Put("/api/sites/"+siteID+"/origin", map[string]any{"accept_without_origin": true}).Expect(200)
	screen := func(ua, name string, props map[string]any) {
		t.Helper()
		props["$screen_name"] = name
		body, err := json.Marshal(map[string]any{"api_key": token, "batch": []any{map[string]any{"event": "$screen", "properties": props}}})
		if err != nil {
			t.Fatal(err)
		}
		send(s, "/api/posthog/batch", map[string]string{"Content-Type": "application/json", "User-Agent": ua}, body).Expect(200)
	}
	iPhone := func(model string) map[string]any {
		return map[string]any{
			"$lib": "posthog-ios", "$device_manufacturer": "Apple", "$device_model": model, "$os_name": "iOS",
			"$os_version": "18.1", "$screen_width": 393, "$screen_height": 852, "$locale": "en-US", "$timezone": "Europe/Berlin",
		}
	}
	screen("posthog-ios/3.0.0", "Home", iPhone("iPhone15,2"))
	screen("posthog-ios/3.0.0", "Other", iPhone("iPhone16,1"))
	screen("posthog-ios/3.0.0", "Settings", iPhone("iPhone15,2"))
	screen("posthog-python/3.0.0", "Server", map[string]any{"$lib": "posthog-python"})
	screen("posthog-python/3.0.0", "Server2", map[string]any{"$lib": "posthog-python"})
	screen("posthog-python/4.0.0", "Server3", map[string]any{"$lib": "posthog-python"})

	// hook: sql the visitor id of each event has no HTTP reader
	rows, err := s.DB().Query("SELECT pathname, session_id FROM insight_events WHERE site_id = $1", siteID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	visitor := map[string]string{}
	for rows.Next() {
		var path, session string
		if err := rows.Scan(&path, &session); err != nil {
			t.Fatal(err)
		}
		visitor[path] = session
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(visitor) != 6 {
		t.Fatalf("visitors = %v", visitor)
	}
	if visitor["/Home"] != visitor["/Settings"] || visitor["/Home"] == visitor["/Other"] {
		t.Fatalf("iPhones are not told apart: %v", visitor)
	}
	distinct := map[string]bool{}
	for _, session := range visitor {
		distinct[session] = true
	}
	// Two iPhones, posthog-python/3.0.0 (twice) and posthog-python/4.0.0.
	if visitor["/Server"] != visitor["/Server2"] || len(distinct) != 4 {
		t.Fatalf("visitors = %v", visitor)
	}
}

// TestBodiesTokensAndAnswers pins the parts of the intake that an SDK sees:
// base64 and form bodies, where the token comes from, the exact answers, and
// CORS.
func TestBodiesTokensAndAnswers(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	site := editor.Post("/api/sites", map[string]any{"project_id": editor.Project, "name": "Web", "domain": "web.test"}).Expect(201)
	siteID, token := site.Str("id"), site.Str("public_id")
	header := map[string]string{"Content-Type": "text/plain", "Origin": "https://web.test", "User-Agent": browser}
	pageview := func(path string) string {
		return `[{"event":"$pageview","properties":{"token":"` + token + `","$current_url":"https://web.test` + path + `"}}]`
	}

	sent := send(s, "/api/posthog/e", header, []byte(base64.StdEncoding.EncodeToString([]byte(pageview("/b64"))))).Expect(200)
	if sent.Text() != `{"results":{},"status":1}` || sent.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("answer = %s, CORS = %q", sent.Text(), sent.Header.Get("Access-Control-Allow-Origin"))
	}
	form := "ver=1&data=" + url.QueryEscape(base64.StdEncoding.EncodeToString([]byte(pageview("/form"))))
	send(s, "/api/posthog/i/v0/e/", header, []byte(form)).Expect(200)
	single := `{"api_key":"` + token + `","event":"$pageview","properties":{"$current_url":"https://web.test/single"}}`
	send(s, "/api/posthog/capture/", header, []byte(single)).Expect(200)
	// Nothing to keep is still delivered.
	send(s, "/api/posthog/e", header, []byte(`{"api_key":"`+token+`","event":"$identify"}`)).Expect(200)
	wantEvents(t, events(t, s, siteID), [][4]any{
		{"pageview", "/b64", "macOS", "Desktop"},
		{"pageview", "/form", "macOS", "Desktop"},
		{"pageview", "/single", "macOS", "Desktop"},
	})

	send(s, "/api/posthog/e", header, []byte("not json")).Problem(422, "validation_failed").Eq("fields.body", "Event JSON is invalid.")
	send(s, "/api/posthog/e", header, []byte(`[{"event":"$pageview"}]`)).Problem(422, "validation_failed").
		Eq("fields.api_key", "Project token is missing.")
	send(s, "/api/posthog/batch", header, []byte(`{"api_key":"pub_nope","batch":[]}`)).Problem(422, "validation_failed").
		Eq("fields.api_key", "Unknown project token.")
	send(s, "/api/posthog/e", map[string]string{"Content-Encoding": "br"}, []byte(pageview("/x"))).Problem(422, "validation_failed")

	s.Anon().Get("/api/posthog/flags").Problem(422, "validation_failed").Eq("fields.api_key", "Project token is missing.")
	flags := send(s, "/api/posthog/flags", header, []byte(`{"token":"`+token+`","distinct_id":"$posthog_cookieless"}`)).Expect(200)
	if flags.Text() != `{"errorsWhileComputingFlags":false,"featureFlagPayloads":{},"featureFlags":{},"flags":{}}` {
		t.Fatalf("flags = %s", flags.Text())
	}
	config := s.Anon().Get("/api/posthog/array/" + token + "/config").Expect(200)
	if config.Text() != `{"autocaptureExceptions":false,"autocapture_opt_out":true,"captureDeadClicks":false,"capturePerformance":false,`+
		`"hasFeatureFlags":false,"heatmaps":false,"sessionRecording":false,"supportedCompression":["gzip","gzip-js"],"surveys":false}` ||
		config.Header.Get("Access-Control-Allow-Origin") != "*" || config.Header.Get("Cache-Control") != "public, max-age=300" {
		t.Fatalf("config = %s, headers = %v", config.Text(), config.Header)
	}
	unknown := s.Anon().Get("/api/posthog/array/pub_nope/config").Expect(404)
	if unknown.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("unknown config headers = %v", unknown.Header)
	}
	preflight := s.Anon().Send(harness.Req{Method: "OPTIONS", Path: "/api/posthog/i/v1/analytics/events"}).Expect(204)
	if preflight.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("preflight headers = %v", preflight.Header)
	}
	s.Anon().Get("/api/posthog/e").Expect(405)
}
