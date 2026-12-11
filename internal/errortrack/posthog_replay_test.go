package errortrack_test

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coollabsio/owlee/internal/apptest"
)

// packed is a value as posthog-js's event compression `cv: "2024-10"` writes
// it: gzip JSON, one latin1 character per byte.
func packed(value any) string {
	var buffer bytes.Buffer
	writer := gzip.NewWriter(&buffer)
	writer.Write(encode(value))
	writer.Close()
	runes := make([]rune, 0, buffer.Len())
	for _, b := range buffer.Bytes() {
		runes = append(runes, rune(b))
	}
	return string(runes)
}

// snapshot is one `$snapshot` event as posthog-js 1.457 sends it to `/s/`:
// a Meta event, a packed full snapshot, a packed mutation, a console plugin
// event and a `$pageview` custom event.
func snapshot(token, session, domain string, at int64) map[string]any {
	fullSnapshot := map[string]any{
		"node": map[string]any{"type": 0, "id": 1, "childNodes": []any{
			map[string]any{"type": 2, "id": 2, "tagName": "html", "attributes": map[string]any{}, "childNodes": []any{}},
		}},
		"initialOffset": map[string]any{"left": 0, "top": 0},
	}
	data := []any{
		map[string]any{"type": 4, "timestamp": at, "data": map[string]any{"href": "https://" + domain + "/cart?token=secret", "width": 1280, "height": 720}},
		map[string]any{"type": 2, "timestamp": at + 1, "cv": "2024-10", "data": packed(fullSnapshot)},
		map[string]any{"type": 3, "timestamp": at + 500, "cv": "2024-10", "data": map[string]any{
			"source":     0,
			"texts":      packed([]any{}),
			"attributes": packed([]any{map[string]any{"id": 2, "attributes": map[string]any{"class": "open"}}}),
			"removes":    packed([]any{}),
			"adds":       packed([]any{map[string]any{"parentId": 2, "nextId": nil, "node": map[string]any{"type": 3, "id": 3, "textContent": "Cart"}}}),
		}},
		map[string]any{"type": 6, "timestamp": at + 700, "data": map[string]any{"plugin": "rrweb/console@1", "payload": map[string]any{"level": "log", "payload": []any{"\"hi\""}}}},
		map[string]any{"type": 5, "timestamp": at + 800, "data": map[string]any{"tag": "$pageview", "payload": map[string]any{"href": "https://" + domain + "/checkout"}}},
	}
	return map[string]any{
		"uuid":  newUUID(),
		"event": "$snapshot",
		"properties": map[string]any{
			"$snapshot_bytes": 4096,
			"$snapshot_data":  data,
			"$session_id":     session,
			"$window_id":      "0193a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b",
			"$lib":            "web",
			"$lib_version":    "1.457.10",
			"$snapshot_host":  domain,
			"token":           token,
			"distinct_id":     "user-7",
		},
		"sent_at": time.Now().UTC().Format(time.RFC3339),
	}
}

func gzipped(body []byte) []byte {
	var buffer bytes.Buffer
	writer := gzip.NewWriter(&buffer)
	writer.Write(body)
	writer.Close()
	return buffer.Bytes()
}

// record posts the events as posthog-js does with gzip-js: a gzip body as text/plain.
func record(t *testing.T, env *apptest.Env, domain string, events ...any) reply {
	t.Helper()
	return send(t, env, nil, "POST", "/api/posthog/s/?ver=1.457.10", gzipped(encode(events)),
		"Content-Type", "text/plain", "Origin", "https://"+domain,
		"User-Agent", "Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0")
}

// recordingSite is a site linked to an app that stores replays, or not.
func recordingSite(t *testing.T, h replays, replaysOn bool) (errorApp, string, string, string) {
	t.Helper()
	target := h.app(replaysOn)
	siteID, publicID, domain := posthogSite(t, h.env, &h.session)
	equal(t, linkErrors(t, h.env, &h.session, siteID, fmt.Sprintf(`{"posthog_error_app_id":%q}`, target.id)).status, 200)
	return target, siteID, publicID, domain
}

func segmentBody(t *testing.T, h replays, target errorApp, replayID string, segment int) string {
	t.Helper()
	got := get(t, h.env, &h.session, fmt.Sprintf("/api/error-apps/%s/replays/%s/segments/%d", target.id, replayID, segment))
	equal(t, got.status, 200)
	equal(t, got.header.Get("Content-Encoding"), "deflate")
	reader, err := zlib.NewReader(strings.NewReader(got.body))
	if err != nil {
		t.Fatal(err)
	}
	inflated, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	return string(inflated)
}

func TestAPostHogRecordingBecomesAReplayOfTheLinkedApp(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		h := replayHarness(t, env)
		target, siteID, publicID, domain := recordingSite(t, h, true)
		config := get(t, env, nil, "/api/posthog/array/"+publicID+"/config").json(t)
		same(t, at(config, "sessionRecording"), `{"consoleLogRecordingEnabled":true,"endpoint":"/s/"}`)

		session := "0193a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"
		replayID := strings.ReplaceAll(session, "-", "")
		start := time.Now().UnixMilli() - 10_000
		first := record(t, env, domain, snapshot(publicID, session, domain, start))
		equal(t, first.status, 200)
		same(t, first.json(t), `{"status":1}`)

		replay := h.replay(target, replayID).json(t)
		same(t, at(replay, "segments"), `[0]`)
		same(t, at(replay, "hasStart"), `true`)
		same(t, at(replay, "startedMs"), fmt.Sprint(start))
		same(t, at(replay, "durationMs"), `800`)
		equal(t, text(replay, "firstUrl"), "https://"+domain+"/cart?token=[Filtered]")
		same(t, at(replay, "urls"), fmt.Sprintf(`["https://%s/cart?token=[Filtered]","https://%s/checkout"]`, domain, domain))
		equal(t, text(replay, "browser"), "Firefox")
		equal(t, text(replay, "userLabel"), "user-7")

		// The packed fields are plain rrweb events in the store.
		stored := segmentBody(t, h, target, replayID, 0)
		if strings.Contains(stored, `"cv"`) {
			t.Fatalf("packed fields left: %.300s", stored)
		}
		var events any = parse(t, stored)
		same(t, at(events, 1, "data", "node", "childNodes", 0, "tagName"), `"html"`)
		same(t, at(events, 2, "data", "attributes"), `[{"attributes":{"class":"open"},"id":2}]`)
		same(t, at(events, 2, "data", "adds", 0, "node", "textContent"), `"Cart"`)
		same(t, at(events, 2, "data", "texts"), `[]`)
		same(t, at(events, 3, "data", "plugin"), `"rrweb/console@1"`)

		equal(t, record(t, env, domain, snapshot(publicID, session, domain, start+5_000)).status, 200)
		replay = h.replay(target, replayID).json(t)
		same(t, at(replay, "segments"), `[0,1]`)
		same(t, at(replay, "durationMs"), `5800`)
		equal(t, analyticsEvents(t, env, siteID), int64(0))

		// A `$exception` of the session links to the replay.
		failure := exception(newUUID())
		failure["properties"].(map[string]any)["$session_id"] = session
		equal(t, capture(t, env, publicID, domain, failure).status, 200)
		event := get(t, env, &h.session, "/api/error-events/"+strings.ReplaceAll(text(failure, "uuid"), "-", "")).json(t)
		equal(t, text(event, "replay", "id"), replayID)
		replay = h.replay(target, replayID).json(t)
		same(t, at(replay, "errorCount"), `1`)
		equal(t, text(replay, "errors", 0, "title"), "TypeError: cart is undefined")
	})
}

func parse(t *testing.T, body string) any {
	t.Helper()
	return reply{status: 200, body: body}.json(t)
}

func TestPostHogRecordingsNeedALinkedAppThatStoresReplays(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		h := replayHarness(t, env)
		session := newUUID()
		replays := func(target errorApp) int64 {
			return count(t, env, "SELECT CAST(COUNT(*) AS BIGINT) FROM replays WHERE app_id = $1", target.id)
		}

		// A site without a link.
		_, publicID, domain := posthogSite(t, env, &h.session)
		same(t, at(get(t, env, nil, "/api/posthog/array/"+publicID+"/config").json(t), "sessionRecording"), `false`)
		equal(t, record(t, env, domain, snapshot(publicID, session, domain, time.Now().UnixMilli())).status, 200)
		equal(t, count(t, env, "SELECT CAST(COUNT(*) AS BIGINT) FROM replays WHERE replay_id = $1", strings.ReplaceAll(session, "-", "")), int64(0))

		// A linked app that does not store replays.
		off, _, publicID, domain := recordingSite(t, h, false)
		same(t, at(get(t, env, nil, "/api/posthog/array/"+publicID+"/config").json(t), "sessionRecording"), `false`)
		equal(t, record(t, env, domain, snapshot(publicID, session, domain, time.Now().UnixMilli())).status, 200)
		equal(t, replays(off), int64(0))
		equal(t, h.lastDrop(off), "replays_disabled")

		// A session id that is not a UUID.
		on, _, publicID, domain := recordingSite(t, h, true)
		refused := record(t, env, domain, snapshot(publicID, "../../x", domain, time.Now().UnixMilli()))
		problem(t, refused, 400, "bad_request")
		equal(t, text(refused.json(t), "detail"), "malformed replay: $session_id is not a UUID")
		equal(t, replays(on), int64(0))
		// Another origin.
		equal(t, send(t, env, nil, "POST", "/api/posthog/s/", gzipped(encode([]any{snapshot(publicID, session, domain, time.Now().UnixMilli())})),
			"Content-Type", "text/plain", "Origin", "https://elsewhere.test").status, 403)
		equal(t, replays(on), int64(0))
	})
}

func TestTheLinkedAppsReplayCapsApplyToPostHogRecordings(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		h := replayHarness(t, env)
		target, _, publicID, domain := recordingSite(t, h, true)
		known := "0193a1b2-0000-7000-8000-000000000001"
		equal(t, record(t, env, domain, snapshot(publicID, known, domain, time.Now().UnixMilli())).status, 200)

		// A new replay past the hourly limit is refused, an older one still grows.
		now := time.Now().Unix()
		exec(t, env, "UPDATE replay_hourly_usage SET replays = 1000 WHERE app_id = $1 AND hour = $2", target.id, now-now%3600)
		fresh := "0193a1b2-0000-7000-8000-000000000002"
		equal(t, record(t, env, domain, snapshot(publicID, fresh, domain, time.Now().UnixMilli())).status, 429)
		equal(t, h.replay(target, strings.ReplaceAll(fresh, "-", "")).status, 404)
		equal(t, h.lastDrop(target), "replay_hourly_limit")
		equal(t, record(t, env, domain, snapshot(publicID, known, domain, time.Now().UnixMilli())).status, 200)

		// The daily byte cap.
		exec(t, env, "UPDATE replay_daily_usage SET bytes = $1 WHERE app_id = $2", int64(536_870_912-5), target.id)
		equal(t, record(t, env, domain, snapshot(publicID, known, domain, time.Now().UnixMilli())).status, 429)
		equal(t, h.lastDrop(target), "replay_quota")
		same(t, at(h.replay(target, strings.ReplaceAll(known, "-", "")).json(t), "segments"), `[0,1]`)
	})
}

func TestAPackedSnapshotInflatesWithinTheSegmentLimit(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		h := replayHarness(t, env)
		target, _, publicID, domain := recordingSite(t, h, true)
		env.App.Config.Ingest.ReplayMaxSegmentBytes = 64 * 1024
		event := snapshot(publicID, "0193a1b2-0000-7000-8000-000000000003", domain, time.Now().UnixMilli())
		// About 1 MiB of JSON in a field of about 1 KiB.
		event["properties"].(map[string]any)["$snapshot_data"].([]any)[1].(map[string]any)["data"] = packed(strings.Repeat("a", 1<<20))
		refused := record(t, env, domain, event)
		problem(t, refused, 400, "bad_request")
		equal(t, text(refused.json(t), "detail"), "malformed replay: recording exceeds the size limit")
		equal(t, count(t, env, "SELECT CAST(COUNT(*) AS BIGINT) FROM replays WHERE app_id = $1", target.id), int64(0))
		equal(t, h.lastDrop(target), "malformed")
	})
}

func TestTheSessionsOfOneRequestInflateWithinOneSegmentLimit(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		h := replayHarness(t, env)
		target, _, publicID, domain := recordingSite(t, h, true)
		env.App.Config.Ingest.ReplayMaxSegmentBytes = 64 * 1024
		// Each session inflates to 30 KiB, below the limit. The three together are above it.
		var events []any
		for range 3 {
			event := snapshot(publicID, newUUID(), domain, time.Now().UnixMilli())
			event["properties"].(map[string]any)["$snapshot_data"].([]any)[1].(map[string]any)["data"] = packed(strings.Repeat("a", 30<<10))
			events = append(events, event)
		}
		refused := record(t, env, domain, events...)
		problem(t, refused, 400, "bad_request")
		equal(t, text(refused.json(t), "detail"), "malformed replay: recording exceeds the size limit")
		equal(t, count(t, env, "SELECT CAST(COUNT(*) AS BIGINT) FROM replays WHERE app_id = $1", target.id), int64(0))
	})
}

func TestConcurrentPostHogRecordingsOfOneSessionTakeTheirOwnSegments(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		h := replayHarness(t, env)
		target, _, publicID, domain := recordingSite(t, h, true)
		session := newUUID()
		var wait sync.WaitGroup
		for range 6 {
			wait.Add(1)
			go func() {
				defer wait.Done()
				record(t, env, domain, snapshot(publicID, session, domain, time.Now().UnixMilli()))
			}()
		}
		wait.Wait()
		same(t, at(h.replay(target, strings.ReplaceAll(session, "-", "")).json(t), "segments"), `[0,1,2,3,4,5]`)
	})
}
