package replays

import (
	"bytes"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/coollabsio/owlee/conformance/harness"
)

func TestStoresASegmentOnce(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	a := r.errorApp(true)
	id := replayID()
	seg := newSegment(t, id, 0)
	first := r.ingest(a, envelope(seg, nil)).Expect(200)
	if got := rateLimits(first); got != "" {
		t.Fatalf("rate limits %q", got)
	}
	before := r.replay(a, id).Expect(200)
	bytes0, replays0 := r.usage(a)
	if bytes0 != int64(len(seg.recording)) || replays0 != 1 {
		t.Fatalf("usage (%d, %d), want (%d, 1)", bytes0, replays0, len(seg.recording))
	}

	r.ingest(a, envelope(seg, nil)).Expect(200)
	r.replay(a, id).Expect(200).
		Eq("segmentCount", 1).
		Eq("bytes", len(seg.recording)).
		Eq("segments", []int{0}).
		Eq("lastReceivedMs", before.At("lastReceivedMs")).
		Eq("urls", []string{"https://shop.example/cart?token=[Filtered]"}).
		Eq("firstUrl", "https://shop.example/cart?token=[Filtered]").
		Eq("browser", "Firefox").
		Eq("userLabel", "ada@example.com").
		Eq("release", "shop@2.0").
		Eq("live", true)
	if b, n := r.usage(a); b != bytes0 || n != replays0 {
		t.Fatalf("a retry changes no counter: (%d, %d)", b, n)
	}

	hit := r.editor.Get("/api/error-apps/" + a.ID + "/replays/" + id + "/segments/0").Expect(200)
	if hit.Header.Get("Content-Encoding") != "deflate" || hit.Header.Get("Content-Type") != "application/json" || hit.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("segment headers %v", hit.Header)
	}
	if !bytes.Equal(hit.Body, seg.recording) {
		t.Fatal("segment bytes differ from the recording sent")
	}

	plain := newSegment(t, id, 1)
	plain.recording = recording
	r.ingest(a, envelope(plain, nil)).Expect(200)
	plainHit := r.editor.Get("/api/error-apps/" + a.ID + "/replays/" + id + "/segments/1").Expect(200)
	if _, ok := plainHit.Header["Content-Encoding"]; ok {
		t.Fatalf("plain segment has Content-Encoding %q", plainHit.Header.Get("Content-Encoding"))
	}
	if !bytes.Equal(plainHit.Body, recording) {
		t.Fatalf("plain segment body %q", plainHit.Body)
	}

	total := len(seg.recording) + len(recording)
	r.editor.Get("/api/error-apps/"+a.ID).Expect(200).
		Eq("replays.totalBytes", total).
		Eq("replays.todayBytes", total).
		Eq("replays.hourReplays", 1)
	// hook: sql user hashes are never served, only matched by privacy requests
	if n := r.count("SELECT CAST(COUNT(*) AS BIGINT) FROM replay_users WHERE app_id = $1", a); n != 2 {
		t.Fatalf("id and email are hashed, the IP address is not: %d rows", n)
	}
}

func TestOutOfOrderAndBufferToSession(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	a := r.errorApp(true)
	id := replayID()
	third := newSegment(t, id, 3)
	third.replayType = "buffer"
	r.ingest(a, envelope(third, nil)).Expect(200)
	r.replay(a, id).Expect(200).
		Eq("hasStart", false).
		Eq("startedMs", nil).
		Eq("durationMs", nil).
		Eq("replayType", "buffer")

	first := newSegment(t, id, 0)
	first.replayType = "buffer"
	first.timestamp = third.timestamp - 10
	r.ingest(a, envelope(first, nil)).Expect(200)
	r.replay(a, id).Expect(200).
		Eq("hasStart", true).
		Eq("startedMs", (first.timestamp-1)*1000).
		Eq("segments", []int{0, 3}).
		Eq("replayType", "buffer").
		Eq("lastMs", third.timestamp*1000)

	r.ingest(a, envelope(newSegment(t, id, 4), nil)).Expect(200)
	r.replay(a, id).Eq("replayType", "session")
	later := newSegment(t, id, 5)
	later.replayType = "buffer"
	r.ingest(a, envelope(later, nil)).Expect(200)
	r.replay(a, id).Expect(200).Eq("replayType", "session").Eq("segmentCount", 4)
	if _, n := r.usage(a); n != 1 {
		t.Fatalf("one new replay, whatever the order: %d", n)
	}
}

func TestClampsFutureTimesAndRetentionUsesTheServerClock(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	a := r.errorApp(true)
	id := replayID()
	future := newSegment(t, id, 0)
	future.timestamp = 4102444800
	r.ingest(a, envelope(future, nil)).Expect(200)
	view := r.replay(a, id).Expect(200)
	received := int64(view.Num("lastReceivedMs"))
	view.Eq("lastMs", received+5*60*1000).Eq("startedMs", received+5*60*1000)

	kept := replayID()
	r.ingest(a, envelope(newSegment(t, kept, 0), nil)).Expect(200)

	// The pruner runs on the scheduler's first tick, so a restart with backdated
	// arrival times stands in for 14 days passing. Only last_received_ms moves:
	// the client-side times stay in 2100.
	r.s.Stop()
	day := int64(86_400_000)
	now := time.Now().UnixMilli()
	// hook: sql backdate the server-clock arrival time instead of waiting 14 days
	r.s.Exec("UPDATE replays SET last_received_ms = $1 WHERE replay_id = $2", now-14*day-60_000, id)
	// hook: sql just inside the window, so the same prune keeps it
	r.s.Exec("UPDATE replays SET last_received_ms = $1 WHERE replay_id = $2", now-14*day+3_600_000, kept)
	// hook: sql free the dead process's scheduler lease so the new one prunes at once
	r.s.Exec("UPDATE scheduler_lock SET expires_at = 0")
	r.s.Restart()

	// hook: wait the prune runs on the scheduler's first tick after start
	deadline := time.Now().Add(10 * time.Second)
	for r.replay(a, id).Status != 404 {
		if time.Now().After(deadline) {
			t.Fatal("the expired replay was not pruned")
		}
		time.Sleep(100 * time.Millisecond)
	}
	r.replay(a, kept).Expect(200)
	// hook: sql segments and urls have no route once the replay is gone
	if n := r.count("SELECT CAST(COUNT(*) AS BIGINT) FROM replay_segments WHERE app_id = $1 AND replay_id = '"+id+"'", a); n != 0 {
		t.Fatalf("%d segments left", n)
	}
	if n := r.count("SELECT CAST(COUNT(*) AS BIGINT) FROM replay_urls WHERE app_id = $1 AND replay_id = '"+id+"'", a); n != 0 {
		t.Fatalf("%d urls left", n)
	}
}

func TestHourlyCapDropsNewReplaysOnly(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	a := r.errorApp(true)
	known := replayID()
	r.ingest(a, envelope(newSegment(t, known, 0), nil)).Expect(200)
	now := time.Now().Unix()
	// hook: sql fill this hour's counter instead of sending 1000 replays
	r.s.Exec("UPDATE replay_hourly_usage SET replays = 1000 WHERE app_id = $1 AND hour = $2", a.ID, now-now%3600)

	fresh := replayID()
	refused := r.ingest(a, envelope(newSegment(t, fresh, 0), errorEvent(fresh))).Expect(200)
	if _, ok := refused.At("id").(string); !ok {
		t.Fatalf("the event is stored: %s", refused.Text())
	}
	limits := rateLimits(refused)
	if !strings.Contains(limits, ":replay:project:replay_hourly_limit") || strings.Contains(limits, ":error:") {
		t.Fatalf("rate limits %q", limits)
	}
	r.replay(a, fresh).Expect(404)
	if got := r.intakeDrop(a); got != "replay_hourly_limit" {
		t.Fatalf("last drop %v", got)
	}

	next := r.ingest(a, envelope(newSegment(t, known, 1), nil)).Expect(200)
	if got := rateLimits(next); got != "" {
		t.Fatalf("rate limits %q", got)
	}
	r.replay(a, known).Eq("segmentCount", 2)
	if _, n := r.usage(a); n != 1000 {
		t.Fatalf("hourly replays %d", n)
	}
}

func TestDailyBytesCap(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	a := r.errorApp(false)
	r.settings(a, map[string]any{"enabled": true, "dailyBytes": 1048576, "hourlyLimit": 10}).
		Expect(200).Eq("replays.dailyBytes", 1048576)
	first := replayID()
	r.ingest(a, envelope(newSegment(t, first, 0), nil)).Expect(200)
	// hook: sql fill today's byte counter instead of sending a megabyte
	r.s.Exec("UPDATE replay_daily_usage SET bytes = $1 WHERE app_id = $2", 1048576-5, a.ID)
	refused := r.ingest(a, envelope(newSegment(t, first, 1), errorEvent(first))).Expect(200)
	if _, ok := refused.At("id").(string); !ok {
		t.Fatalf("the event is stored: %s", refused.Text())
	}
	if limits := rateLimits(refused); !strings.Contains(limits, ":replay:organization:quota_exceeded") {
		t.Fatalf("rate limits %q", limits)
	}
	if got := r.intakeDrop(a); got != "replay_quota" {
		t.Fatalf("last drop %v", got)
	}
	r.replay(a, first).Expect(200).Eq("segments", []int{0}).Eq("errorCount", 1)
	if b, _ := r.usage(a); b != 1048576-5 {
		t.Fatalf("daily bytes %d", b)
	}
}

func TestDisabledAndUnsupportedAndMalformed(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	off := r.errorApp(false)
	id := replayID()
	hit := r.ingest(off, envelope(newSegment(t, id, 0), nil)).Expect(200)
	if got := rateLimits(hit); got != "86400:replay:project:replays_disabled" {
		t.Fatalf("rate limits %q", got)
	}
	if got := r.intakeDrop(off); got != "replays_disabled" {
		t.Fatalf("last drop %v", got)
	}
	r.replay(off, id).Expect(404)

	on := r.errorApp(true)
	video := fmt.Sprintf("{}\n{\"type\":\"replay_event\"}\n%s\n{\"type\":\"replay_video\",\"length\":3}\nabc\n", mustJSON(newSegment(t, id, 0).replayEvent()))
	hit = r.ingest(on, []byte(video)).Expect(200)
	if got := rateLimits(hit); got != "" {
		t.Fatalf("rate limits %q", got)
	}
	if got := r.intakeDrop(on); got != "unsupported" {
		t.Fatalf("last drop %v", got)
	}

	gzipped := newSegment(t, id, 0)
	gzipped.recording = []byte{0x1f, 0x8b, 0x08, 0x00}
	r.ingest(on, envelope(gzipped, nil)).Expect(200)
	if got := r.intakeDrop(on); got != "malformed" {
		t.Fatalf("last drop %v", got)
	}
	big := newSegment(t, id, 1000)
	big.recording = recording
	r.ingest(on, envelope(big, nil))
	if got := r.intakeDrop(on); got != "malformed" {
		t.Fatalf("last drop %v", got)
	}
	r.replay(on, id).Expect(404)

	local := newSegment(t, id, 0)
	local.url = "http://localhost:3000/"
	r.editor.Put("/api/error-apps/"+on.ID+"/protection", map[string]any{"allowedDomains": []string{}, "inboundFilters": []string{"localhost"}, "spikeProtection": true}).Expect(200)
	r.ingest(on, envelope(local, nil))
	if got := r.intakeDrop(on); got != "filtered" {
		t.Fatalf("last drop %v", got)
	}
	r.replay(on, id).Expect(404)
}

func TestReplayOnlyEnvelopesUseTheirOwnBuckets(t *testing.T) {
	t.Parallel()
	// hook: env tiny error buckets that ten replay-only envelopes would exhaust
	r := newRig(t,
		harness.Env("OWLEE_ERROR_RATE_PROJECT_PER_MIN", "1"),
		harness.Env("OWLEE_ERROR_RATE_PROJECT_BURST", "2"),
		harness.Env("OWLEE_ERROR_RATE_IP_PER_MIN", "1"),
		harness.Env("OWLEE_ERROR_RATE_IP_BURST", "2"))
	a := r.errorApp(true)
	id := replayID()
	for n := 0; n < 10; n++ {
		hit := r.ingest(a, envelope(newSegment(t, id, n), nil)).Expect(200)
		if got := rateLimits(hit); got != "" {
			t.Fatalf("segment %d: rate limits %q", n, got)
		}
	}
	r.replay(a, id).Eq("segmentCount", 10)
	hit := r.ingest(a, eventOnly(errorEvent(id))).Expect(200)
	if _, ok := hit.At("id").(string); !ok {
		t.Fatalf("event not stored: %s", hit.Text())
	}
}

func TestIpRefusalBeforeTheBodyNamesBothCategories(t *testing.T) {
	t.Parallel()
	// hook: env one-token IP bucket so the second envelope is refused
	r := newRig(t, harness.Env("OWLEE_ERROR_RATE_IP_PER_MIN", "1"), harness.Env("OWLEE_ERROR_RATE_IP_BURST", "1"))
	a := r.errorApp(true)
	body := eventOnly(errorEvent(replayID()))
	r.ingest(a, body).Expect(200)
	refused := r.ingest(a, body).Expect(429)
	if limits := rateLimits(refused); !strings.HasSuffix(limits, ":error;replay:ip") {
		t.Fatalf("rate limits %q", limits)
	}
}

func TestBodyLimits(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	a := r.errorApp(true)
	id := replayID()
	large := newSegment(t, id, 0)
	large.recording = []byte(`["` + strings.Repeat("a", 2*1024*1024) + `"]`)
	r.ingest(a, envelope(large, nil)).Expect(200)
	r.replay(a, id).Eq("segmentCount", 1)

	event := errorEvent(id)
	// The default OWLEE_ERROR_MAX_BODY_BYTES is 1 MiB.
	event["extra"] = map[string]any{"pad": strings.Repeat("x", 1024*1024)}
	r.ingest(a, eventOnly(event)).Expect(413)

	// The default OWLEE_REPLAY_MAX_BODY_BYTES is 10 MiB.
	if got := postOversized(t, r.s, "/api/"+a.ID+"/envelope/?sentry_key="+a.Key, 10*1024*1024+1); got != 413 {
		t.Fatalf("oversized envelope: status %d, want 413", got)
	}
}

func TestRoutesAreScopedToTheAppAndWorkspace(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	a := r.errorApp(true)
	b := r.errorApp(true)
	id := replayID()
	r.ingest(a, envelope(newSegment(t, id, 0), nil)).Expect(200)
	// App B's key cannot write into app A's replay.
	r.ingest(b, envelope(newSegment(t, id, 1), nil)).Expect(200)
	r.replay(a, id).Eq("segments", []int{0})
	r.replay(b, id).Eq("segments", []int{1})
	other := replayID()
	r.ingest(a, envelope(newSegment(t, other, 0), nil)).Expect(200)
	r.editor.Get("/api/error-apps/" + b.ID + "/replays/" + other).Expect(404)
	r.editor.Get("/api/error-apps/" + b.ID + "/replays/" + other + "/segments/0").Expect(404)
	r.editor.Delete("/api/error-apps/" + b.ID + "/replays/" + other).Expect(404)

	// The list reads every app of the workspace, and `app_id` narrows it.
	idsOf := func(page *harness.Response) []string {
		var ids []string
		for i := 0; i < page.Len("items"); i++ {
			ids = append(ids, page.Str(fmt.Sprintf("items.%d.appId", i))+"/"+page.Str(fmt.Sprintf("items.%d.id", i)))
		}
		sort.Strings(ids)
		return ids
	}
	everything := r.editor.Get("/api/error-replays").Expect(200)
	expected := []string{a.ID + "/" + id, a.ID + "/" + other, b.ID + "/" + id}
	sort.Strings(expected)
	eqStrings(t, idsOf(everything), expected, "the list of every app")
	everything.Eq("items.0.appName", "Shop")
	eqStrings(t, idsOf(r.editor.Get("/api/error-replays?app_id="+b.ID).Expect(200)), []string{b.ID + "/" + id}, "app_id narrows the list")

	// A token limited to app B lists only app B.
	limited := r.editor.Post("/api/api-tokens", map[string]any{
		"name": "B only", "scopes": []string{"errors:read"}, "expires_in_days": nil,
		"resources": map[string]any{"projects": []string{}, "error_apps": []string{b.ID}},
	}).Expect(201).Str("token")
	byToken := r.s.Anon().WithBearer(limited)
	eqStrings(t, idsOf(byToken.Get("/api/error-replays").Expect(200)), []string{b.ID + "/" + id}, "a token limited to app B")
	byToken.Get("/api/error-replays?app_id="+a.ID).Expect(200).Eq("items", []any{})

	stranger := r.s.Editor()
	stranger.Get("/api/error-replays").Expect(200).Eq("items", []any{})
	stranger.Get("/api/error-replays?app_id="+a.ID).Expect(200).Eq("items", []any{})
	for _, path := range []string{
		"/api/error-apps/" + a.ID + "/replays/" + other,
		"/api/error-apps/" + a.ID + "/replays/" + other + "/segments/0",
	} {
		stranger.Get(path).Expect(404)
	}

	member := r.s.Member(r.editor)
	path := "/api/error-apps/" + a.ID + "/replays/" + other
	member.Get(path).Expect(200)
	member.Delete(path).Expect(403)
	member.Put("/api/error-apps/"+a.ID+"/replays-settings", map[string]any{"enabled": false, "dailyBytes": 1048576, "hourlyLimit": 1}).Expect(403)

	deleted := r.editor.Delete(path).Expect(204)
	if len(deleted.Body) != 0 {
		t.Fatalf("delete body %q", deleted.Body)
	}
	r.replay(a, other).Expect(404)
}

func TestApiTokenScopes(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	a := r.errorApp(true)
	id := replayID()
	r.ingest(a, envelope(newSegment(t, id, 0), nil)).Expect(200)
	var tokens []string
	for _, scope := range []string{"errors:read", "replays:read"} {
		created := r.editor.Post("/api/api-tokens", map[string]any{"name": "Replay", "scopes": []string{scope}, "expires_in_days": nil}).Expect(201)
		tokens = append(tokens, created.Str("token"))
	}
	list := "/api/error-replays"
	detail := "/api/error-apps/" + a.ID + "/replays/" + id
	seg := detail + "/segments/0"

	errorsRead := r.s.Anon().WithBearer(tokens[0])
	errorsRead.Get(list).Expect(200)
	errorsRead.Get(detail).Expect(200)
	errorsRead.Get(seg).Problem(403, "missing_scope")

	replaysRead := r.s.Anon().WithBearer(tokens[1])
	replaysRead.Get(seg).Expect(200)
	replaysRead.Get(list).Expect(403)
}

func TestErrorsLinkToReplays(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	a := r.errorApp(true)
	id := replayID()
	eventID := r.ingest(a, envelope(newSegment(t, id, 0), errorEvent(id))).Expect(200).Str("id")
	event := r.editor.Get("/api/error-events/" + eventID).Expect(200)
	replay := r.replay(a, id).Expect(200)
	event.Eq("replay", map[string]any{"id": id, "startedMs": replay.At("startedMs")})
	replay.Eq("errorCount", 1).Eq("errors.0.eventId", eventID)
	issueID := replay.Str("errors.0.issueId")
	r.editor.Get("/api/error-issues/"+issueID).Expect(200).
		Eq("replayEventCount", 1).
		// The issue page shows its newest event from `latest`, so it needs the link too.
		Eq("latest.replay", event.At("replay"))

	// A replay that was never stored is not linked.
	loneID := r.ingest(a, eventOnly(errorEvent(replayID()))).Expect(200).Str("id")
	r.editor.Get("/api/error-events/"+loneID).Expect(200).Eq("replay", nil)
}

func TestListFiltersAndPages(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	a := r.errorApp(true)
	var ids []string
	for i := 0; i < 3; i++ {
		id := replayID()
		seg := newSegment(t, id, 0)
		seg.url = fmt.Sprintf("https://shop.example/page-%d", i)
		var event map[string]any
		if i == 1 {
			event = errorEvent(id)
		}
		r.ingest(a, envelope(seg, event)).Expect(200)
		ids = append(ids, id)
		time.Sleep(3 * time.Millisecond)
	}
	list := func(q string) string { return "/api/error-replays?app_id=" + a.ID + "&" + q }
	page := r.editor.Get(list("limit=2")).Expect(200).Eq("items.0.id", ids[2]).Eq("items.1.id", ids[1])
	rest := r.editor.Get(list("limit=2&cursor=" + page.Str("nextCursor"))).Expect(200)
	rest.Eq("items.0.id", ids[0]).Missing("items.1").Eq("nextCursor", nil)

	r.editor.Get(list("url=PAGE-2")).Expect(200).Eq("items.0.id", ids[2]).Missing("items.1")
	r.editor.Get(list("hasErrors=true")).Expect(200).Eq("items.0.id", ids[1]).Missing("items.1")
	r.editor.Get(list("release=other&environment=production")).Expect(200).Eq("items", []any{})
	if n := r.editor.Get(list("release=shop%402.0&environment=production")).Expect(200).Len("items"); n != 3 {
		t.Fatalf("%d replays", n)
	}
}

func TestSettingsAreValidated(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	a := r.errorApp(false)
	for _, tc := range []struct {
		body  map[string]any
		field string
	}{
		{map[string]any{"enabled": true, "dailyBytes": 1048575, "hourlyLimit": 10}, "daily_bytes"},
		{map[string]any{"enabled": true, "dailyBytes": int64(107374182401), "hourlyLimit": 10}, "daily_bytes"},
		{map[string]any{"enabled": true, "dailyBytes": 1048576, "hourlyLimit": 0}, "hourly_limit"},
		{map[string]any{"enabled": true, "dailyBytes": 1048576, "hourlyLimit": 100001}, "hourly_limit"},
	} {
		hit := r.settings(a, tc.body).Expect(422)
		if _, ok := hit.At("fields." + tc.field).(string); !ok {
			t.Fatalf("no message for %s: %s", tc.field, hit.Text())
		}
	}
	r.settings(a, map[string]any{"enabled": true, "dailyBytes": int64(107374182400), "hourlyLimit": 100000}).
		Expect(200).Eq("replays.enabled", true)
}

func TestPrivacyRequestsFindReplays(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	a := r.errorApp(true)
	id := replayID()
	r.ingest(a, envelope(newSegment(t, id, 0), nil)).Expect(200)
	export := r.editor.Get("/api/privacy/errors?user=Ada%40Example.com").Expect(200)
	if n := export.Len("replays"); n != 1 {
		t.Fatalf("%d replays", n)
	}
	export.Eq("replays.0.id", id).
		Eq("replays.0.appId", a.ID).
		Eq("replays.0.segments", []string{"/api/error-apps/" + a.ID + "/replays/" + id + "/segments/0"})
	r.editor.Get("/api/privacy/errors?user=203.0.113.9").Expect(200).Eq("replays", []any{})

	r.editor.Delete("/api/privacy/errors?user=42").Expect(200)
	r.replay(a, id).Expect(404)
}
