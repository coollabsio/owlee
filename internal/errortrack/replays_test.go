package errortrack_test

import (
	"bytes"
	"compress/zlib"
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/apptest"
	"github.com/coollabsio/owlee/internal/errortrack"
)

var recording = []byte(`[{"type":4,"data":{"href":"https://shop.example/cart"},"timestamp":1800000000000}]`)

func zlibBytes(body []byte) []byte {
	var buffer bytes.Buffer
	writer := zlib.NewWriter(&buffer)
	writer.Write(body)
	writer.Close()
	return buffer.Bytes()
}

type segment struct {
	replayID   string
	segmentID  int
	replayType string
	timestamp  float64
	recording  []byte
	url        string
}

func newSegment(replayID string, segmentID int) segment {
	return segment{
		replayID:   replayID,
		segmentID:  segmentID,
		replayType: "session",
		timestamp:  float64(time.Now().Unix()),
		recording:  zlibBytes(recording),
		url:        "https://shop.example/cart?token=secret",
	}
}

func (s segment) replayEvent() []byte {
	return encode(map[string]any{
		"type":                   "replay_event",
		"replay_id":              s.replayID,
		"event_id":               s.replayID,
		"replay_type":            s.replayType,
		"segment_id":             s.segmentID,
		"timestamp":              s.timestamp,
		"replay_start_timestamp": s.timestamp - 1,
		"urls":                   []any{s.url},
		"release":                "shop@2.0",
		"environment":            "production",
		"user":                   map[string]any{"id": "42", "email": "ada@example.com", "ip_address": "203.0.113.9"},
		"request": map[string]any{"url": s.url, "headers": map[string]any{
			"User-Agent": "Mozilla/5.0 (X11; Linux x86_64; rv:130.0) Gecko/20100101 Firefox/130.0",
		}},
	})
}

// envelope is the segment's two items, after an error event when one is given.
func (s segment) envelope(event map[string]any) []byte {
	body := []byte(fmt.Sprintf("{\"event_id\":%q}\n", s.replayID))
	if event != nil {
		payload := encode(event)
		body = append(body, fmt.Sprintf("{\"type\":\"event\",\"length\":%d}\n%s\n", len(payload), payload)...)
	}
	replayEvent := s.replayEvent()
	body = append(body, fmt.Sprintf("{\"type\":\"replay_event\",\"length\":%d}\n%s\n", len(replayEvent), replayEvent)...)
	item := append([]byte(fmt.Sprintf("{\"segment_id\":%d}\n", s.segmentID)), s.recording...)
	body = append(body, fmt.Sprintf("{\"type\":\"replay_recording\",\"length\":%d}\n", len(item))...)
	return append(append(body, item...), '\n')
}

func errorEvent(replayID string) map[string]any {
	return map[string]any{
		"event_id":  hexID(),
		"level":     "error",
		"platform":  "javascript",
		"tags":      map[string]any{"replayId": replayID},
		"exception": map[string]any{"values": []any{map[string]any{"type": "TypeError", "value": "cart is undefined " + replayID}}},
	}
}

// lone is an envelope with one event item and no replay items.
func lone(event map[string]any) []byte {
	return []byte("{}\n{\"type\":\"event\"}\n" + string(encode(event)) + "\n")
}

type replays struct {
	t       *testing.T
	env     *apptest.Env
	session apptest.Session
}

func replayHarness(t *testing.T, env *apptest.Env) replays {
	return replays{t, env, env.EditorSession(t)}
}

func (h replays) app(enabled bool) errorApp {
	h.t.Helper()
	created := sendJSON(h.t, h.env, &h.session, "POST", "/api/error-apps",
		fmt.Sprintf(`{"name":"Shop","platform":"javascript","project_id":%q}`, h.session.ProjectID))
	equal(h.t, created.status, 200)
	view := created.json(h.t)
	same(h.t, at(view, "replays"), `{"enabled":false,"dailyBytes":536870912,"hourlyLimit":1000,"todayBytes":0,"hourReplays":0,"totalBytes":0}`)
	target := errorApp{id: text(view, "id"), key: text(view, "publicKey"), view: view}
	if enabled {
		equal(h.t, h.settings(target, `{"enabled":true,"dailyBytes":536870912,"hourlyLimit":1000}`).status, 200)
	}
	return target
}

func (h replays) settings(target errorApp, body string) reply {
	h.t.Helper()
	return sendJSON(h.t, h.env, &h.session, "PUT", "/api/error-apps/"+target.id+"/replays-settings", body)
}

func (h replays) ingest(target errorApp, body []byte) reply {
	h.t.Helper()
	return send(h.t, h.env, nil, "POST", "/api/"+target.id+"/envelope/?sentry_key="+target.key, body,
		"Content-Type", "application/x-sentry-envelope")
}

func (h replays) replay(target errorApp, replayID string) reply {
	h.t.Helper()
	return get(h.t, h.env, &h.session, "/api/error-apps/"+target.id+"/replays/"+replayID)
}

func (h replays) usage(target errorApp) (dayBytes, hourReplays int64) {
	h.t.Helper()
	return count(h.t, h.env, "SELECT CAST(COALESCE(SUM(bytes), 0) AS BIGINT) FROM replay_daily_usage WHERE app_id = $1", target.id),
		count(h.t, h.env, "SELECT CAST(COALESCE(SUM(replays), 0) AS BIGINT) FROM replay_hourly_usage WHERE app_id = $1", target.id)
}

func (h replays) lastDrop(target errorApp) string {
	h.t.Helper()
	return text(intake(h.t, h.env, &h.session, target.id), "last_drop", "reason")
}

func TestReplayStoresASegmentOnce(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		h := replayHarness(t, env)
		target := h.app(true)
		id := hexID()
		first := newSegment(id, 0)
		size := int64(len(first.recording))
		stored := h.ingest(target, first.envelope(nil))
		equal(t, stored.status, 200)
		equal(t, stored.body, "{}")
		equal(t, stored.header.Get("X-Sentry-Rate-Limits"), "")
		before := h.replay(target, id).json(t)
		dayBytes, hourReplays := h.usage(target)
		equal(t, dayBytes, size)
		equal(t, hourReplays, 1)

		equal(t, h.ingest(target, first.envelope(nil)).status, 200)
		after := h.replay(target, id).json(t)
		same(t, at(after, "segmentCount"), `1`)
		equal(t, int64(at(after, "bytes").(float64)), size)
		same(t, at(after, "segments"), `[0]`)
		same(t, at(after, "errors"), `[]`)
		equal(t, at(after, "lastReceivedMs").(float64), at(before, "lastReceivedMs").(float64))
		dayBytes, hourReplays = h.usage(target)
		equal(t, dayBytes, size)
		equal(t, hourReplays, 1)
		same(t, at(after, "urls"), `["https://shop.example/cart?token=[Filtered]"]`)
		equal(t, text(after, "firstUrl"), "https://shop.example/cart?token=[Filtered]")
		same(t, at(after, "urlCount"), `1`)
		equal(t, text(after, "browser"), "Firefox")
		equal(t, text(after, "os"), "Linux")
		equal(t, text(after, "userLabel"), "ada@example.com")
		equal(t, text(after, "release"), "shop@2.0")
		equal(t, text(after, "environment"), "production")
		equal(t, text(after, "replayType"), "session")
		same(t, at(after, "hasStart"), `true`)
		same(t, at(after, "durationMs"), `1000`)
		same(t, at(after, "errorCount"), `0`)
		same(t, at(after, "live"), `true`)

		served := get(t, env, &h.session, "/api/error-apps/"+target.id+"/replays/"+id+"/segments/0")
		equal(t, served.status, 200)
		equal(t, served.header.Get("Content-Encoding"), "deflate")
		equal(t, served.header.Get("Content-Type"), "application/json")
		equal(t, served.header.Get("Cache-Control"), "no-store")
		equal(t, served.body, string(first.recording))

		plain := newSegment(id, 1)
		plain.recording = recording
		equal(t, h.ingest(target, plain.envelope(nil)).status, 200)
		servedPlain := get(t, env, &h.session, "/api/error-apps/"+target.id+"/replays/"+id+"/segments/1")
		equal(t, servedPlain.header.Get("Content-Encoding"), "")
		equal(t, servedPlain.body, string(recording))
		problem(t, get(t, env, &h.session, "/api/error-apps/"+target.id+"/replays/"+id+"/segments/2"), 404, "not_found")
		problem(t, get(t, env, &h.session, "/api/error-apps/"+target.id+"/replays/"+id+"/segments/first"), 404, "not_found")

		view := get(t, env, &h.session, "/api/error-apps/"+target.id).json(t)
		total := fmt.Sprint(size + int64(len(recording)))
		same(t, at(view, "replays", "totalBytes"), total)
		same(t, at(view, "replays", "todayBytes"), total)
		same(t, at(view, "replays", "hourReplays"), `1`)
		// The id and the email are hashed. The IP address is not.
		equal(t, count(t, env, "SELECT CAST(COUNT(*) AS BIGINT) FROM replay_users WHERE app_id = $1", target.id), 2)
	})
}

func TestReplaySegmentsOutOfOrderAndBufferToSession(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		h := replayHarness(t, env)
		target := h.app(true)
		id := hexID()
		third := newSegment(id, 3)
		third.replayType = "buffer"
		h.ingest(target, third.envelope(nil))
		early := h.replay(target, id).json(t)
		same(t, at(early, "hasStart"), `false`)
		same(t, at(early, "startedMs"), `null`)
		same(t, at(early, "durationMs"), `null`)
		equal(t, text(early, "replayType"), "buffer")

		first := newSegment(id, 0)
		first.replayType = "buffer"
		first.timestamp = third.timestamp - 10
		h.ingest(target, first.envelope(nil))
		started := h.replay(target, id).json(t)
		same(t, at(started, "hasStart"), `true`)
		equal(t, at(started, "startedMs").(float64), (first.timestamp-1)*1000)
		same(t, at(started, "segments"), `[0,3]`)
		equal(t, text(started, "replayType"), "buffer")
		equal(t, at(started, "lastMs").(float64), third.timestamp*1000)
		same(t, at(started, "durationMs"), `11000`)

		h.ingest(target, newSegment(id, 4).envelope(nil))
		equal(t, text(h.replay(target, id).json(t), "replayType"), "session")
		laterBuffer := newSegment(id, 5)
		laterBuffer.replayType = "buffer"
		h.ingest(target, laterBuffer.envelope(nil))
		done := h.replay(target, id).json(t)
		equal(t, text(done, "replayType"), "session")
		same(t, at(done, "segmentCount"), `4`)
		_, hourReplays := h.usage(target)
		equal(t, hourReplays, 1)
	})
}

func TestReplayClampsFutureTimesAndRetentionUsesTheServerClock(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		h := replayHarness(t, env)
		target := h.app(true)
		id := hexID()
		future := newSegment(id, 0)
		future.timestamp = 4_102_444_800
		h.ingest(target, future.envelope(nil))
		replay := h.replay(target, id).json(t)
		received := int64(at(replay, "lastReceivedMs").(float64))
		equal(t, int64(at(replay, "lastMs").(float64)), received+5*60*1000)
		equal(t, int64(at(replay, "startedMs").(float64)), received+5*60*1000)

		ctx := context.Background()
		if _, err := errortrack.PruneReplays(ctx, env.App.DB, received-14*86_400_000); err != nil {
			t.Fatal(err)
		}
		equal(t, h.replay(target, id).status, 200)
		// 14 days later, by the server clock, the replay is due.
		if _, err := errortrack.PruneReplays(ctx, env.App.DB, received+1); err != nil {
			t.Fatal(err)
		}
		equal(t, h.replay(target, id).status, 404)
		equal(t, count(t, env, "SELECT CAST(COUNT(*) AS BIGINT) FROM replay_segments WHERE app_id = $1", target.id), 0)
		equal(t, count(t, env, "SELECT CAST(COUNT(*) AS BIGINT) FROM replay_urls WHERE app_id = $1", target.id), 0)

		// Usage rows go by their own cutoff, in Unix seconds.
		h.ingest(target, newSegment(hexID(), 0).envelope(nil))
		now := time.Now().Unix()
		if err := errortrack.PruneReplayUsage(ctx, env.App.DB, now-8*86_400); err != nil {
			t.Fatal(err)
		}
		_, hourReplays := h.usage(target)
		equal(t, hourReplays, 2)
		exec(t, env, "UPDATE replay_hourly_usage SET hour = $1 WHERE app_id = $2", now-9*86_400, target.id)
		exec(t, env, "UPDATE replay_daily_usage SET day = $1 WHERE app_id = $2", now-9*86_400, target.id)
		if err := errortrack.PruneReplayUsage(ctx, env.App.DB, now-8*86_400); err != nil {
			t.Fatal(err)
		}
		dayBytes, hourReplays := h.usage(target)
		equal(t, dayBytes, 0)
		equal(t, hourReplays, 0)
	})
}

func TestReplayHourlyCapDropsNewReplaysOnly(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		h := replayHarness(t, env)
		target := h.app(true)
		known := hexID()
		h.ingest(target, newSegment(known, 0).envelope(nil))
		now := time.Now().Unix()
		exec(t, env, "UPDATE replay_hourly_usage SET replays = 1000 WHERE app_id = $1 AND hour = $2", target.id, now-now%3600)

		fresh := hexID()
		refused := h.ingest(target, newSegment(fresh, 0).envelope(errorEvent(fresh)))
		equal(t, refused.status, 200)
		equal(t, len(text(refused.json(t), "id")), 32)
		limits := refused.header.Get("X-Sentry-Rate-Limits")
		if !strings.HasSuffix(limits, ":replay:project:replay_hourly_limit") || strings.Contains(limits, ":error:") {
			t.Fatalf("X-Sentry-Rate-Limits %q", limits)
		}
		equal(t, refused.header.Get("Access-Control-Expose-Headers"), "Retry-After, X-Sentry-Rate-Limits, X-Sentry-Error")
		equal(t, refused.header.Get("Retry-After"), "")
		equal(t, h.replay(target, fresh).status, 404)
		equal(t, h.lastDrop(target), "replay_hourly_limit")

		next := h.ingest(target, newSegment(known, 1).envelope(nil))
		equal(t, next.header.Get("X-Sentry-Rate-Limits"), "")
		same(t, at(h.replay(target, known).json(t), "segmentCount"), `2`)
		_, hourReplays := h.usage(target)
		equal(t, hourReplays, 1000)
	})
}

func TestReplayDailyBytesCap(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		h := replayHarness(t, env)
		target := h.app(false)
		saved := h.settings(target, `{"enabled":true,"dailyBytes":1048576,"hourlyLimit":10}`)
		equal(t, saved.status, 200)
		equal(t, text(saved.json(t), "id"), target.id)
		same(t, at(saved.json(t), "replays", "dailyBytes"), `1048576`)
		first := hexID()
		h.ingest(target, newSegment(first, 0).envelope(nil))
		exec(t, env, "UPDATE replay_daily_usage SET bytes = $1 WHERE app_id = $2", int64(1_048_576-5), target.id)

		refused := h.ingest(target, newSegment(first, 1).envelope(errorEvent(first)))
		equal(t, refused.status, 200)
		equal(t, len(text(refused.json(t), "id")), 32)
		if limits := refused.header.Get("X-Sentry-Rate-Limits"); !strings.HasSuffix(limits, ":replay:organization:quota_exceeded") {
			t.Fatalf("X-Sentry-Rate-Limits %q", limits)
		}
		equal(t, h.lastDrop(target), "replay_quota")
		replay := h.replay(target, first).json(t)
		same(t, at(replay, "segments"), `[0]`)
		same(t, at(replay, "errorCount"), `1`)
		dayBytes, _ := h.usage(target)
		equal(t, dayBytes, 1_048_576-5)
	})
}

func TestReplayDisabledUnsupportedMalformedAndFiltered(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		h := replayHarness(t, env)
		off := h.app(false)
		id := hexID()
		hit := h.ingest(off, newSegment(id, 0).envelope(nil))
		equal(t, hit.status, 200)
		equal(t, hit.header.Get("X-Sentry-Rate-Limits"), "86400:replay:project:replays_disabled")
		equal(t, h.lastDrop(off), "replays_disabled")
		equal(t, h.replay(off, id).status, 404)

		on := h.app(true)
		video := "{}\n{\"type\":\"replay_event\"}\n" + string(newSegment(id, 0).replayEvent()) + "\n{\"type\":\"replay_video\",\"length\":3}\nabc\n"
		hit = h.ingest(on, []byte(video))
		equal(t, hit.status, 200)
		equal(t, hit.header.Get("X-Sentry-Rate-Limits"), "")
		equal(t, h.lastDrop(on), "unsupported")

		gzipped := newSegment(id, 0)
		gzipped.recording = []byte{0x1f, 0x8b, 0x08, 0x00}
		equal(t, h.ingest(on, gzipped.envelope(nil)).status, 200)
		equal(t, h.lastDrop(on), "malformed")
		bigSegment := newSegment(id, 1000)
		bigSegment.recording = recording
		h.ingest(on, bigSegment.envelope(nil))
		equal(t, h.lastDrop(on), "malformed")
		// Half a segment: the event without its recording.
		h.ingest(on, []byte("{}\n{\"type\":\"replay_event\"}\n"+string(newSegment(id, 0).replayEvent())+"\n"))
		equal(t, h.lastDrop(on), "malformed")
		equal(t, h.replay(on, id).status, 404)

		local := newSegment(id, 0)
		local.url = "http://localhost:3000/"
		saved := sendJSON(t, env, &h.session, "PUT", "/api/error-apps/"+on.id+"/protection",
			`{"allowedDomains":[],"inboundFilters":["localhost"],"spikeProtection":true}`)
		equal(t, saved.status, 200)
		h.ingest(on, local.envelope(nil))
		equal(t, h.lastDrop(on), "filtered")
		equal(t, h.replay(on, id).status, 404)
		equal(t, count(t, env, "SELECT CAST(COUNT(*) AS BIGINT) FROM replays WHERE app_id = $1", on.id), 0)
	})
}

func TestReplayOnlyEnvelopesUseTheirOwnBuckets(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		env.App.Limits.ErrorProject = app.PerMinute(1, 2)
		env.App.Limits.ErrorIP = app.PerMinute(1, 2)
		h := replayHarness(t, env)
		target := h.app(true)
		id := hexID()
		for index := range 10 {
			hit := h.ingest(target, newSegment(id, index).envelope(nil))
			if hit.status != 200 || hit.header.Get("X-Sentry-Rate-Limits") != "" {
				t.Fatalf("segment %d: %d %q", index, hit.status, hit.header.Get("X-Sentry-Rate-Limits"))
			}
		}
		same(t, at(h.replay(target, id).json(t), "segmentCount"), `10`)
		hit := h.ingest(target, lone(errorEvent(id)))
		equal(t, hit.status, 200)
		equal(t, len(text(hit.json(t), "id")), 32)
	})
}

func TestReplayBucketsRefuseOnlyTheReplay(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		env.App.Limits.ReplayApp = app.PerMinute(1, 1)
		h := replayHarness(t, env)
		target := h.app(true)
		id := hexID()
		equal(t, h.ingest(target, newSegment(id, 0).envelope(nil)).header.Get("X-Sentry-Rate-Limits"), "")
		refused := h.ingest(target, newSegment(id, 1).envelope(errorEvent(id)))
		equal(t, refused.status, 200)
		equal(t, len(text(refused.json(t), "id")), 32)
		if limits := refused.header.Get("X-Sentry-Rate-Limits"); !strings.HasSuffix(limits, ":replay:key") {
			t.Fatalf("X-Sentry-Rate-Limits %q", limits)
		}
		equal(t, h.lastDrop(target), "source_rate_limit")

		env.App.Limits.ReplayApp = app.PerMinute(1200, 300)
		env.App.Limits.ReplayIP = app.PerMinute(1, 1)
		equal(t, h.ingest(target, newSegment(id, 2).envelope(nil)).header.Get("X-Sentry-Rate-Limits"), "")
		refused = h.ingest(target, newSegment(id, 3).envelope(nil))
		equal(t, refused.status, 200)
		if limits := refused.header.Get("X-Sentry-Rate-Limits"); !strings.HasSuffix(limits, ":replay:ip") {
			t.Fatalf("X-Sentry-Rate-Limits %q", limits)
		}
		equal(t, h.lastDrop(target), "client_rate_limit")
		same(t, at(h.replay(target, id).json(t), "segments"), `[0,2]`)
	})
}

func TestIPRefusalBeforeTheBodyNamesBothCategories(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		env.App.Limits.ErrorIP = app.PerMinute(1, 1)
		h := replayHarness(t, env)
		target := h.app(true)
		body := lone(errorEvent(hexID()))
		equal(t, h.ingest(target, body).status, 200)
		refused := h.ingest(target, body)
		equal(t, refused.status, 429)
		if limits := refused.header.Get("X-Sentry-Rate-Limits"); !strings.HasSuffix(limits, ":error;replay:ip") {
			t.Fatalf("X-Sentry-Rate-Limits %q", limits)
		}
	})
}

func TestReplayBodyLimits(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		h := replayHarness(t, env)
		target := h.app(true)
		id := hexID()
		large := newSegment(id, 0)
		large.recording = []byte(`["` + strings.Repeat("a", 2*1024*1024) + `"]`)
		// A replay item may pass the event limit.
		equal(t, h.ingest(target, large.envelope(nil)).status, 200)
		same(t, at(h.replay(target, id).json(t), "segmentCount"), `1`)

		event := errorEvent(id)
		event["extra"] = map[string]any{"pad": strings.Repeat("x", env.App.Config.Ingest.ErrorMaxBodyBytes)}
		equal(t, h.ingest(target, lone(event)).status, 413)
		equal(t, h.ingest(target, bytes.Repeat([]byte(" "), env.App.Config.Ingest.ReplayMaxBodyBytes+1)).status, 413)
	})
}

func TestReplayRoutesAreScopedToTheAppAndWorkspace(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		h := replayHarness(t, env)
		a, b := h.app(true), h.app(true)
		id := hexID()
		h.ingest(a, newSegment(id, 0).envelope(nil))
		// App B's key cannot write into app A's replay.
		h.ingest(b, newSegment(id, 1).envelope(nil))
		same(t, at(h.replay(a, id).json(t), "segments"), `[0]`)
		same(t, at(h.replay(b, id).json(t), "segments"), `[1]`)
		other := hexID()
		h.ingest(a, newSegment(other, 0).envelope(nil))
		detail := "/replays/" + other
		problem(t, get(t, env, &h.session, "/api/error-apps/"+b.id+detail), 404, "not_found")
		problem(t, get(t, env, &h.session, "/api/error-apps/"+b.id+detail+"/segments/0"), 404, "not_found")
		problem(t, send(t, env, &h.session, "DELETE", "/api/error-apps/"+b.id+detail, nil), 404, "not_found")

		// The list reads every app of the workspace, and `app_id` narrows it.
		idsOf := func(page reply) []string {
			var ids []string
			for _, item := range at(page.json(t), "items").([]any) {
				ids = append(ids, text(item, "appId")+"/"+text(item, "id"))
			}
			slices.Sort(ids)
			return ids
		}
		everything := get(t, env, &h.session, "/api/error-replays")
		equal(t, everything.status, 200)
		want := []string{a.id + "/" + id, a.id + "/" + other, b.id + "/" + id}
		slices.Sort(want)
		equal(t, strings.Join(idsOf(everything), " "), strings.Join(want, " "))
		equal(t, text(everything.json(t), "items", 0, "appName"), "Shop")
		equal(t, strings.Join(idsOf(get(t, env, &h.session, "/api/error-replays?app_id="+b.id)), " "), b.id+"/"+id)

		// A token limited to app B lists only app B.
		limited := token(t, env, &h.session, `["errors:read"]`, `{"projects":[],"error_apps":["`+b.id+`"]}`)
		asLimited := func(path string) reply {
			return send(t, env, nil, "GET", path, nil, "Authorization", "Bearer "+limited)
		}
		equal(t, strings.Join(idsOf(asLimited("/api/error-replays")), " "), b.id+"/"+id)
		same(t, at(asLimited("/api/error-replays?app_id="+a.id).json(t), "items"), `[]`)

		stranger := env.EditorSession(t)
		for _, path := range []string{"/api/error-replays", "/api/error-replays?app_id=" + a.id} {
			foreign := get(t, env, &stranger, path)
			equal(t, foreign.status, 200)
			same(t, at(foreign.json(t), "items"), `[]`)
		}
		for _, path := range []string{detail, detail + "/segments/0"} {
			problem(t, get(t, env, &stranger, "/api/error-apps/"+a.id+path), 404, "not_found")
		}
		problem(t, send(t, env, &stranger, "DELETE", "/api/error-apps/"+a.id+detail, nil), 404, "not_found")

		member := env.MemberSession(t, h.session.WorkspaceID)
		equal(t, get(t, env, &member, "/api/error-apps/"+a.id+detail).status, 200)
		equal(t, get(t, env, &member, "/api/error-apps/"+a.id+detail+"/segments/0").status, 200)
		problem(t, send(t, env, &member, "DELETE", "/api/error-apps/"+a.id+detail, nil), 403, "forbidden")
		problem(t, sendJSON(t, env, &member, "PUT", "/api/error-apps/"+a.id+"/replays-settings",
			`{"enabled":false,"dailyBytes":1048576,"hourlyLimit":1}`), 403, "forbidden")

		deleted := send(t, env, &h.session, "DELETE", "/api/error-apps/"+a.id+detail, nil)
		equal(t, deleted.status, 204)
		equal(t, deleted.body, "")
		equal(t, h.replay(a, other).status, 404)
		equal(t, count(t, env, "SELECT CAST(COUNT(*) AS BIGINT) FROM replay_segments WHERE app_id = $1 AND replay_id = $2", a.id, other), 0)
		equal(t, h.replay(a, id).status, 200)
	})
}

func TestReplayAPITokenScopes(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		h := replayHarness(t, env)
		target := h.app(true)
		id := hexID()
		h.ingest(target, newSegment(id, 0).envelope(nil))
		list := "/api/error-replays"
		detail := "/api/error-apps/" + target.id + "/replays/" + id
		recordingPath := detail + "/segments/0"
		as := func(secret, path string) reply {
			return send(t, env, nil, "GET", path, nil, "Authorization", "Bearer "+secret)
		}

		errorsRead := token(t, env, &h.session, `["errors:read"]`, "")
		equal(t, as(errorsRead, list).status, 200)
		equal(t, as(errorsRead, detail).status, 200)
		problem(t, as(errorsRead, recordingPath), 403, "missing_scope")

		replaysRead := token(t, env, &h.session, `["replays:read"]`, "")
		equal(t, as(replaysRead, recordingPath).status, 200)
		problem(t, as(replaysRead, list), 403, "missing_scope")

		hidden := h.app(true)
		limited := token(t, env, &h.session, `["errors:read","replays:read"]`, `{"projects":[],"error_apps":["`+hidden.id+`"]}`)
		problem(t, as(limited, recordingPath), 404, "not_found")
		same(t, at(as(limited, list).json(t), "items"), `[]`)
	})
}

func TestErrorsLinkToReplays(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		h := replayHarness(t, env)
		target := h.app(true)
		id := hexID()
		hit := h.ingest(target, newSegment(id, 0).envelope(errorEvent(id)))
		equal(t, hit.status, 200)
		eventID := text(hit.json(t), "id")
		event := get(t, env, &h.session, "/api/error-events/"+eventID).json(t)
		replay := h.replay(target, id).json(t)
		equal(t, text(event, "replay", "id"), id)
		equal(t, at(event, "replay", "startedMs").(float64), at(replay, "startedMs").(float64))
		same(t, at(replay, "errorCount"), `1`)
		equal(t, text(replay, "errors", 0, "eventId"), eventID)
		equal(t, text(replay, "errors", 0, "title"), "TypeError: cart is undefined "+id)
		var storedAt string
		env.App.DB.QueryRowContext(context.Background(), "SELECT timestamp FROM events WHERE id = $1", eventID).Scan(&storedAt)
		stamp, _ := time.Parse("2006-01-02T15:04:05.000Z", storedAt)
		equal(t, int64(at(replay, "errors", 0, "timestampMs").(float64)), stamp.UnixMilli())
		issue := get(t, env, &h.session, "/api/error-issues/"+text(replay, "errors", 0, "issueId")).json(t)
		same(t, at(issue, "replayEventCount"), `1`)
		// The issue page shows its newest event from `latest`, so it needs the link too.
		equal(t, text(issue, "latest", "replay", "id"), id)

		// A replay that was never stored, or that is in another app, is not linked.
		loneID := text(h.ingest(target, lone(errorEvent(hexID()))).json(t), "id")
		same(t, at(get(t, env, &h.session, "/api/error-events/"+loneID).json(t), "replay"), `null`)
		elsewhere := h.app(true)
		foreignID := text(h.ingest(elsewhere, lone(errorEvent(id))).json(t), "id")
		same(t, at(get(t, env, &h.session, "/api/error-events/"+foreignID).json(t), "replay"), `null`)
	})
}

func TestReplayListFiltersAndPages(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		h := replayHarness(t, env)
		target := h.app(true)
		var ids []string
		for index := range 3 {
			id := hexID()
			one := newSegment(id, 0)
			one.url = fmt.Sprintf("https://shop.example/page-%d", index)
			var event map[string]any
			if index == 1 {
				event = errorEvent(id)
			}
			h.ingest(target, one.envelope(event))
			ids = append(ids, id)
			time.Sleep(3 * time.Millisecond)
		}
		list := func(query string) any {
			return get(t, env, &h.session, "/api/error-replays?app_id="+target.id+"&"+query).json(t)
		}
		page := list("limit=2")
		equal(t, text(page, "items", 0, "id"), ids[2])
		equal(t, text(page, "items", 1, "id"), ids[1])
		rest := list("limit=2&cursor=" + text(page, "nextCursor"))
		equal(t, len(at(rest, "items").([]any)), 1)
		equal(t, text(rest, "items", 0, "id"), ids[0])
		same(t, at(rest, "nextCursor"), `null`)

		byURL := list("url=PAGE-2")
		equal(t, len(at(byURL, "items").([]any)), 1)
		equal(t, text(byURL, "items", 0, "id"), ids[2])
		withErrors := list("hasErrors=true")
		equal(t, len(at(withErrors, "items").([]any)), 1)
		equal(t, text(withErrors, "items", 0, "id"), ids[1])
		same(t, at(withErrors, "items", 0, "errorCount"), `1`)
		same(t, at(list("release=other&environment=production"), "items"), `[]`)
		equal(t, len(at(list("release=shop%402.0&environment=production&hasErrors=false"), "items").([]any)), 3)
		same(t, at(list("url=100%25"), "items"), `[]`)
		problem(t, get(t, env, &h.session, "/api/error-replays?app_id="+target.id+"&hasErrors=yes"), 400, "bad_request")
		problem(t, get(t, env, &h.session, "/api/error-replays?app_id="+target.id+"&cursor=nope"), 400, "bad_request")
	})
}

func TestReplaySettingsAreValidated(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		h := replayHarness(t, env)
		target := h.app(false)
		for body, fields := range map[string]string{
			`{"enabled":true,"dailyBytes":1048575,"hourlyLimit":10}`:      `{"daily_bytes":"Use a daily limit from 1 MiB to 100 GiB."}`,
			`{"enabled":true,"dailyBytes":107374182401,"hourlyLimit":10}`: `{"daily_bytes":"Use a daily limit from 1 MiB to 100 GiB."}`,
			`{"enabled":true,"dailyBytes":1048576,"hourlyLimit":0}`:       `{"hourly_limit":"Use an hourly limit from 1 to 100000 new replays."}`,
			`{"enabled":true,"dailyBytes":1048576,"hourlyLimit":100001}`:  `{"hourly_limit":"Use an hourly limit from 1 to 100000 new replays."}`,
		} {
			hit := h.settings(target, body)
			equal(t, hit.status, 422)
			same(t, at(hit.json(t), "fields"), fields)
		}
		equal(t, h.settings(target, `{"enabled":true}`).status, 422)
		highest := h.settings(target, `{"enabled":true,"dailyBytes":107374182400,"hourlyLimit":100000}`)
		equal(t, highest.status, 200)
		same(t, at(highest.json(t), "replays"), `{"enabled":true,"dailyBytes":107374182400,"hourlyLimit":100000,"todayBytes":0,"hourReplays":0,"totalBytes":0}`)
	})
}

func TestPrivacyRequestsFindReplays(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		h := replayHarness(t, env)
		target := h.app(true)
		id := hexID()
		h.ingest(target, newSegment(id, 0).envelope(nil))
		export := get(t, env, &h.session, "/api/privacy/errors?user=Ada%40Example.com")
		equal(t, export.status, 200)
		found := at(export.json(t), "replays").([]any)
		equal(t, len(found), 1)
		equal(t, text(found[0], "id"), id)
		equal(t, text(found[0], "appId"), target.id)
		equal(t, text(found[0], "appName"), "Shop")
		same(t, at(found[0], "segments"), `["/api/error-apps/`+target.id+`/replays/`+id+`/segments/0"]`)
		same(t, at(found[0], "urls"), `["https://shop.example/cart?token=[Filtered]"]`)
		// The Rust server prints this body from one JSON value, so its keys are sorted.
		if !strings.HasPrefix(export.body, `{"events":[],"replays":[{"appId":"`+target.id+`","appName":"Shop","browser":"Firefox","bytes":`) {
			t.Fatalf("keys are not sorted: %s", export.body)
		}
		// No IP hash is kept.
		same(t, at(get(t, env, &h.session, "/api/privacy/errors?user=203.0.113.9").json(t), "replays"), `[]`)

		stranger := env.EditorSession(t)
		same(t, at(get(t, env, &stranger, "/api/privacy/errors?user=42").json(t), "replays"), `[]`)
		equal(t, send(t, env, &stranger, "DELETE", "/api/privacy/errors?user=42", nil).status, 200)
		equal(t, h.replay(target, id).status, 200)

		deleted := send(t, env, &h.session, "DELETE", "/api/privacy/errors?user=42", nil)
		equal(t, deleted.status, 200)
		equal(t, deleted.body, `{"deleted":0}`)
		equal(t, h.replay(target, id).status, 404)
	})
}
