package ingestguard

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coollabsio/owlee/conformance/harness"
)

func TestOversizedBody(t *testing.T) {
	t.Parallel()
	const errorMax, replayMax, analyticsMax = 16 * 1024, 64 * 1024, 4 * 1024
	// hook: env small caps keep the oversized bodies small
	s := harness.Start(t,
		harness.Env("OWLEE_ERROR_MAX_BODY_BYTES", strconv.Itoa(errorMax)),
		harness.Env("OWLEE_REPLAY_MAX_BODY_BYTES", strconv.Itoa(replayMax)),
		harness.Env("OWLEE_ANALYTICS_MAX_BODY_BYTES", strconv.Itoa(analyticsMax)))
	owner := s.Owner()
	id, key := errorApp(owner)
	// The envelope read limit is the replay limit. The event item keeps the error limit.
	// The server answers 413 from Content-Length and closes without reading,
	// so the client waits for that answer instead of writing into a closed socket.
	s.Anon().Send(harness.Req{
		Method: "POST",
		Path:   "/api/" + id + "/envelope/?sentry_key=" + key,
		Body:   strings.Repeat(" ", replayMax+8),
		Header: map[string]string{
			"content-type":  "application/x-sentry-envelope",
			"x-sentry-auth": "Sentry sentry_key=" + key + ", sentry_version=7",
			"expect":        "100-continue",
			"connection":    "close",
		},
	}).Expect(413)
	item := fmt.Sprintf(`{"message":"%s"}`, strings.Repeat("x", errorMax))
	postEvent(owner, id, key, []byte("{}\n{\"type\":\"event\"}\n"+item+"\n")).Expect(413)

	created := createSite(owner, siteHost())
	publicID := created.Str("public_id")
	fat := strings.Repeat("y", analyticsMax+8)
	body := fmt.Sprintf(`{"site":"%s","type":"pageview","url":"https://docs.example/","pad":"%s"}`, publicID, fat)
	s.Anon().Send(harness.Req{
		Method: "POST",
		Path:   "/api/receive",
		Body:   body,
		Header: map[string]string{"content-type": "application/json", "origin": "https://docs.example", "user-agent": browser, "expect": "100-continue"},
	}).Expect(413)

	// A chunked body has no Content-Length. The read must stop at the limit,
	// so an endless stream is answered 413 instead of being buffered forever.
	if status := endlessPost(t, s, "/api/receive", map[string]string{
		"content-type": "application/json",
		"origin":       "https://docs.example",
		"user-agent":   browser,
	}); status != 413 {
		t.Fatalf("endless body: status %d, want 413", status)
	}
}

func TestBurstIs429(t *testing.T) {
	t.Parallel()
	// hook: env a two-request IP bucket
	s := harness.Start(t,
		harness.Env("OWLEE_ERROR_RATE_IP_BURST", "2"),
		harness.Env("OWLEE_ERROR_RATE_IP_PER_MIN", "2"),
		harness.Env("OWLEE_ERROR_RATE_PROJECT_BURST", "100"))
	owner := s.Owner()
	id, key := errorApp(owner)
	for i := 0; i < 2; i++ {
		postEvent(owner, id, key, envelope(mustJSON(t, event(eventID(), "disk full")))).Expect(200)
	}
	blocked := postEvent(owner, id, key, envelope(mustJSON(t, event(eventID(), "disk full")))).Expect(429)
	if retry := header(blocked, "retry-after"); retry == "" || retry == "0" {
		t.Fatalf("retry-after = %q", retry)
	}
	contains(t, header(blocked, "x-sentry-rate-limits"), ":error;replay:ip")
	intakeOf(owner, id).
		Eq("intake.stored", 2).
		Eq("intake.dropped", 1).
		Eq("intake.last_drop.reason", "client_rate_limit")
}

func TestInflatingBodyIs413(t *testing.T) {
	t.Parallel()
	const errorMax = 64 * 1024
	// hook: env a known error cap to size the decompressed body against
	s := harness.Start(t, harness.Env("OWLEE_ERROR_MAX_BODY_BYTES", strconv.Itoa(errorMax)))
	owner := s.Owner()
	id, key := errorApp(owner)
	bomb := event(eventID(), "bomb")
	bomb["extra"] = map[string]any{"pad": strings.Repeat("a", errorMax*2)}
	var buf bytes.Buffer
	gz, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	_, _ = gz.Write(envelope(mustJSON(t, bomb)))
	_ = gz.Close()
	small := buf.Bytes()
	if len(small) >= 16*1024 {
		t.Fatalf("compressed body is %d bytes", len(small))
	}
	for _, path := range []string{
		"/api/" + id + "/envelope/?sentry_key=" + key,
		"/api/" + id + "/store/?sentry_key=" + key,
	} {
		s.Anon().Send(harness.Req{Method: "POST", Path: path, Body: small, Header: map[string]string{"content-encoding": "gzip"}}).Expect(413)
	}
	if n := storedEvents(t, s, id); n != 0 {
		t.Fatalf("stored %d events", n)
	}
}

func TestWrongKeysSpendTheIPLimit(t *testing.T) {
	t.Parallel()
	// hook: env a two-request IP bucket
	s := harness.Start(t,
		harness.Env("OWLEE_ERROR_RATE_IP_BURST", "2"),
		harness.Env("OWLEE_ERROR_RATE_IP_PER_MIN", "2"))
	owner := s.Owner()
	id, key := errorApp(owner)
	body := func() []byte { return envelope(mustJSON(t, event(eventID(), "guess"))) }
	postEvent(owner, id, "not-the-key", body()).Expect(401)
	s.Anon().Send(harness.Req{Method: "POST", Path: "/api/" + id + "/store/?sentry_key=" + key, Body: "not json"}).Expect(400)
	for _, path := range []string{
		"/api/" + id + "/envelope/?sentry_key=not-the-key",
		"/api/" + id + "/store/?sentry_key=not-the-key",
		"/api/" + id + "/envelope/?sentry_key=" + key,
	} {
		s.Anon().Send(harness.Req{Method: "POST", Path: path, Body: body()}).Expect(429)
	}
	if n := storedEvents(t, s, id); n != 0 {
		t.Fatalf("stored %d events", n)
	}
	// Nothing was accepted for this app, so the refusals made before the key
	// check are not counted against it.
	intakeOf(owner, id).Eq("intake.dropped", 0)
}

func TestEnvelopeStoresOneEvent(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Owner()
	id, key := errorApp(owner)
	first := eventID()
	body := []byte("{}\n")
	for _, e := range []struct{ id, message string }{
		{first, "first failure"},
		{eventID(), "second failure"},
		{eventID(), "third failure"},
	} {
		payload := mustJSON(t, event(e.id, e.message))
		body = append(body, fmt.Sprintf("{\"type\":\"event\",\"length\":%d}\n%s\n", len(payload), payload)...)
	}
	postEvent(owner, id, key, body).Expect(200).Eq("id", first)
	if n := storedEvents(t, s, id); n != 1 {
		t.Fatalf("stored %d events, want 1", n)
	}
	// hook: sql issue rows, as the Rust test counts them
	if n := count(t, s, "SELECT COUNT(*) FROM issues WHERE app_id = $1", id); n != 1 {
		t.Fatalf("%d issues, want 1", n)
	}
	intakeOf(owner, id).
		Eq("intake.stored", 1).
		Eq("intake.dropped", 2).
		Eq("intake.last_drop.reason", "malformed")
}

func TestEventIDsDoNotCollideAcrossApps(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Owner()
	firstApp, firstKey := errorApp(owner)
	secondApp, secondKey := errorApp(owner)
	shared := eventID()
	body := func() []byte { return envelope(mustJSON(t, event(shared, "same id"))) }

	postEvent(owner, firstApp, firstKey, body()).Expect(200).Eq("id", shared)
	postEvent(owner, firstApp, firstKey, body()).Eq("id", shared)

	other := postEvent(owner, secondApp, secondKey, body()).Expect(200)
	otherID := other.Str("id")
	if otherID == shared || len(otherID) != 32 {
		t.Fatalf("second app id = %q, shared %q", otherID, shared)
	}
	postEvent(owner, secondApp, secondKey, body()).Eq("id", otherID)

	if n := storedEvents(t, s, firstApp); n != 1 {
		t.Fatalf("first app stored %d", n)
	}
	if n := storedEvents(t, s, secondApp); n != 1 {
		t.Fatalf("second app stored %d", n)
	}
	var appID string
	// hook: sql which app owns the shared event id
	if err := s.DB().QueryRow("SELECT app_id FROM events WHERE id = $1", shared).Scan(&appID); err != nil {
		t.Fatal(err)
	}
	if appID != firstApp {
		t.Fatalf("shared id belongs to %s, want %s", appID, firstApp)
	}
}

func TestRetentionDropsIssuesWithoutEvents(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Owner()
	id, key := errorApp(owner)
	for _, message := range []string{"expired failure", "erased failure", "live failure"} {
		e := event(eventID(), message)
		e["fingerprint"] = []any{message}
		postEvent(owner, id, key, envelope(mustJSON(t, e))).Expect(200)
	}
	// hook: sql backdate past the 30-day error retention instead of time travel
	for _, q := range []string{
		"UPDATE events SET timestamp = '2000-01-01T00:00:00.000Z' WHERE app_id = $1 AND title = 'Error: expired failure'",
		"UPDATE issues SET last_seen = '2000-01-01T00:00:00.000Z' WHERE app_id = $1 AND title = 'Error: expired failure'",
		// Seen recently, events removed some other way: stays.
		"DELETE FROM events WHERE app_id = $1 AND title = 'Error: erased failure'",
	} {
		res, err := s.DB().Exec(q, id)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		if n, _ := res.RowsAffected(); n != 1 {
			t.Fatalf("%s changed %d rows", q, n)
		}
	}
	titles := func() []string {
		rows, err := s.DB().Query("SELECT title FROM issues WHERE app_id = $1 ORDER BY title", id)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var title string
			_ = rows.Scan(&title)
			out = append(out, title)
		}
		return out
	}
	rerunRetention(t, s, func() bool { return len(titles()) == 2 })
	if got := titles(); !harness.JSONEqual(got, []string{"Error: erased failure", "Error: live failure"}) {
		t.Fatalf("issues left: %v", got)
	}
	if n := count(t, s, "SELECT COUNT(*) FROM events WHERE app_id = $1 AND timestamp < '2020'", id); n != 0 {
		t.Fatalf("%d expired events left", n)
	}
	if n := count(t, s, "SELECT COUNT(*) FROM event_users WHERE event_id IN (SELECT id FROM events WHERE app_id = $1 AND timestamp < '2020')", id); n != 0 {
		t.Fatalf("%d event_users left", n)
	}
}

func TestWrongOrigin(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Owner()
	created := createSite(owner, siteHost())
	publicID, siteID, domain := created.Str("public_id"), created.Str("id"), created.Str("domain")
	receiveBody(s, map[string]any{"site": publicID, "type": "pageview", "url": "https://evil.example/"}, "https://evil.example").Expect(403)
	receiveBody(s, map[string]any{"site": publicID, "type": "pageview", "url": "https://" + domain + "/guide"}, "https://"+domain).Expect(202)
	// hook: sql raw analytics rows, as the Rust test counts them
	if n := count(t, s, "SELECT COUNT(*) FROM insight_events WHERE site_id = $1", siteID); n != 1 {
		t.Fatalf("%d analytics events, want 1 (the rejected origin was not stored)", n)
	}
	owner.Get("/api/sites/"+siteID).Expect(200).
		Eq("intake.stored", 1).
		Eq("intake.dropped", 1).
		Eq("intake.last_drop.reason", "origin_not_allowed")
}

func TestFloodIsCapped(t *testing.T) {
	t.Parallel()
	const keep = 3
	// hook: env a known keep-first cap
	s := harness.Start(t, harness.Env("OWLEE_ERROR_KEEP_FIRST", strconv.Itoa(keep)))
	owner := s.Owner()
	id, key := errorApp(owner)
	for i := 0; i < 8; i++ {
		postEvent(owner, id, key, envelope(mustJSON(t, event(eventID(), "disk full on volume 3")))).Expect(200)
	}
	feed := owner.Get("/api/error-issues?app_id=" + id).Expect(200)
	if n := feed.Len("issues"); n != 1 {
		t.Fatalf("%d issues", n)
	}
	feed.Eq("issues.0.eventCount", 8)
	detail := owner.Get("/api/error-issues/" + feed.Str("issues.0.id") + "/events").Expect(200)
	if stored := detail.Len("items"); stored < 1 || stored > keep {
		t.Fatalf("stored %d payloads, cap is %d", stored, keep)
	}
}

func TestRetentionKeepsRollups(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Owner()
	id, key := errorApp(owner)
	first := postEvent(owner, id, key, envelope(mustJSON(t, event(eventID(), "old failure")))).Expect(200)
	postEvent(owner, id, key, envelope(mustJSON(t, event(eventID(), "old failure")))).Expect(200)
	created := createSite(owner, siteHost())
	publicID, siteID, domain := created.Str("public_id"), created.Str("id"), created.Str("domain")
	origin := "https://" + domain
	receiveBody(s, map[string]any{"site": publicID, "type": "pageview", "url": origin + "/"}, origin).Expect(202)
	receiveBody(s, map[string]any{"site": publicID, "type": "signup", "url": origin + "/", "data": map[string]any{"plan": "pro"}}, origin).Expect(202)
	// hook: sql raw analytics rows, as the Rust test counts them
	rawRows := []string{
		"SELECT COUNT(*) FROM insight_events WHERE site_id = $1",
		"SELECT COUNT(*) FROM insight_event_data WHERE site_id = $1",
		"SELECT COUNT(*) FROM insight_visits WHERE site_id = $1",
		"SELECT COUNT(*) FROM insight_site_sessions WHERE site_id = $1",
	}
	counts := func() []int {
		var out []int
		for _, q := range rawRows {
			out = append(out, count(t, s, q, siteID))
		}
		return out
	}
	if got := counts(); !harness.JSONEqual(got, []int{2, 1, 1, 1}) {
		t.Fatalf("raw rows %v, want [2 1 1 1]", got)
	}
	// hook: sql backdate past both retention windows instead of time travel
	s.Exec("UPDATE events SET timestamp = '2000-01-01T00:00:00.000Z' WHERE id = $1", first.Str("id"))
	s.Exec("UPDATE insight_events SET timestamp = 10 WHERE site_id = $1", siteID)
	s.Exec("UPDATE insight_visits SET started_at = 10, last_at = 10 WHERE site_id = $1", siteID)
	s.Exec("UPDATE insight_site_sessions SET day = 0 WHERE site_id = $1", siteID)
	rerunRetention(t, s, func() bool {
		return storedEvents(t, s, id) == 1 && harness.JSONEqual(counts(), []int{0, 0, 0, 0})
	})
	feed := owner.Get("/api/error-issues?app_id="+id).Expect(200).Eq("issues.0.eventCount", 2)
	if n := owner.Get("/api/error-issues/" + feed.Str("issues.0.id") + "/events").Expect(200).Len("items"); n != 1 {
		t.Fatalf("%d stored payloads, want 1", n)
	}
	owner.Get("/api/sites/"+siteID+"/overview").Expect(200).Eq("pageviews", 1)
}

func TestQuotaIsEnforced(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Owner()
	id, key := errorApp(owner)
	before := owner.Get("/api/admin/settings").Expect(200)
	errorQuota := before.Num("error_daily_quota")
	analyticsQuota := before.Num("analytics_daily_quota")
	owner.Put("/api/admin/settings/quotas", map[string]any{"error_daily": errorQuota, "analytics_daily": analyticsQuota + 1}).
		Expect(200).Eq("analytics_daily_quota", analyticsQuota+1)
	owner.Put("/api/admin/settings/quotas", map[string]any{"error_daily": errorQuota, "analytics_daily": analyticsQuota}).Expect(200)

	appQuota := int64(owner.Get("/api/error-apps/" + id).Expect(200).Num("dailyQuota"))
	// hook: sql fill today's usage to the cap instead of sending that many events
	s.Exec("INSERT INTO ingest_usage (kind, subject_id, day, count) VALUES ('error', $1, $2, $3) "+
		"ON CONFLICT (kind, subject_id, day) DO UPDATE SET count = $3",
		id, time.Now().UTC().Format("2006-01-02"), appQuota)
	blocked := postEvent(owner, id, key, envelope(mustJSON(t, event(eventID(), "over quota")))).Expect(429)
	if header(blocked, "retry-after") == "" {
		t.Fatal("no retry-after")
	}
	contains(t, header(blocked, "x-sentry-rate-limits"), "quota_exceeded")
	listed := owner.Get("/api/error-apps").Expect(200)
	found := false
	for i := 0; i < listed.Len(""); i++ {
		if listed.At(fmt.Sprintf("%d.id", i)) == id {
			listed.Eq(fmt.Sprintf("%d.quotaExceeded", i), true)
			found = true
		}
	}
	if !found {
		t.Fatalf("app %s not listed", id)
	}
}

func TestOverrideReplacesTheGlobalCap(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Owner()
	id, key := errorApp(owner)
	first := owner.Get("/api/error-apps/"+id).Expect(200).Eq("quotaOverride", nil)
	inherited := first.Num("dailyQuota")
	if inherited <= 1 {
		t.Fatalf("global cap %v should be above the override", inherited)
	}
	if first.Str("resetsAt") == "" {
		t.Fatal("empty resetsAt")
	}
	owner.Put("/api/error-apps/"+id+"/quota", map[string]any{"daily_quota": 1}).Expect(200).
		Eq("dailyQuota", 1).Eq("quotaOverride", 1)
	postEvent(owner, id, key, envelope(mustJSON(t, event(eventID(), "over the app cap")))).Expect(200)
	blocked := postEvent(owner, id, key, envelope(mustJSON(t, event(eventID(), "over the app cap")))).Expect(429)
	contains(t, header(blocked, "x-sentry-rate-limits"), "quota_exceeded")

	home := owner.Get("/api/dashboard").Expect(200)
	if !hasHit(home, "error", id) {
		t.Fatalf("no error quota hit for %s: %s", id, home.Text())
	}
	if home.Str("quota_hits.0.resets_at") == "" {
		t.Fatal("empty resets_at")
	}
	owner.Put("/api/error-apps/"+id+"/quota", map[string]any{"daily_quota": nil}).Expect(200).
		Eq("quotaOverride", nil).Eq("dailyQuota", inherited)

	domain := siteHost()
	created := createSite(owner, domain).Eq("quota_override", nil)
	if created.Num("daily_quota") <= 1 {
		t.Fatalf("site cap %v", created.Num("daily_quota"))
	}
	siteID, publicID := created.Str("id"), created.Str("public_id")
	owner.Put("/api/sites/"+siteID+"/quota", map[string]any{"daily_quota": 1}).Expect(200).
		Eq("daily_quota", 1).Eq("quota_override", 1)
	origin := "https://" + domain
	receive(s, publicID, origin).Expect(202)
	if header(receive(s, publicID, origin).Expect(429), "retry-after") == "" {
		t.Fatal("no retry-after")
	}
	again := owner.Get("/api/dashboard").Expect(200)
	if !hasHit(again, "analytics", siteID) {
		t.Fatalf("no analytics quota hit for %s: %s", siteID, again.Text())
	}
}

func hasHit(r *harness.Response, kind, id string) bool {
	hits, _ := r.At("quota_hits").([]any)
	for _, hit := range hits {
		if harness.At(hit, "kind") == kind && harness.At(hit, "id") == id {
			return true
		}
	}
	return false
}

func TestProtectionSettings(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Owner()
	id, _ := errorApp(owner)
	owner.Get("/api/error-apps/"+id).Expect(200).
		Eq("allowedDomains", []any{}).
		Eq("inboundFilters", []string{"browser_extensions", "web_crawlers"}).
		Eq("spikeProtection", true).
		Eq("usedThisHour", 0).
		Eq("filterOptions.3.id", "legacy_browsers")

	putProtection(owner, id, map[string]any{
		"allowedDomains":  []string{"https://Shop.Example.com/path", "shop.example.com", " ", "*"},
		"inboundFilters":  []string{"localhost", "localhost"},
		"spikeProtection": false,
	}).Expect(200).
		Eq("allowedDomains", []string{"shop.example.com", "*"}).
		Eq("inboundFilters", []string{"localhost"}).
		Eq("spikeProtection", false)

	putProtection(owner, id, map[string]any{"allowedDomains": []string{}, "inboundFilters": []string{"nope"}, "spikeProtection": true}).Expect(422)
	many := make([]string, 51)
	for i := range many {
		many[i] = fmt.Sprintf("d%d.example.com", i)
	}
	putProtection(owner, id, map[string]any{"allowedDomains": many, "inboundFilters": []string{}, "spikeProtection": true}).Expect(422)
	putProtection(owner, id, map[string]any{"allowedDomains": []string{"shop example.com"}, "inboundFilters": []string{}, "spikeProtection": true}).Expect(422)

	reset := map[string]any{"allowedDomains": []string{}, "inboundFilters": []string{}, "spikeProtection": true}
	putProtection(s.Member(owner), id, reset).Expect(403)
	putProtection(s.Editor(), id, reset).Expect(404)
	owner.Get("/api/error-apps/"+id).Expect(200).Eq("inboundFilters", []string{"localhost"})
}

func TestAllowedDomains(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Owner()
	id, key := errorApp(owner)
	putProtection(owner, id, map[string]any{"allowedDomains": []string{"example.com"}, "inboundFilters": []string{}, "spikeProtection": true}).Expect(200)
	body := func() []byte { return envelope(mustJSON(t, event(eventID(), "origin check"))) }

	postFrom(s, id, key, body(), map[string]string{"origin": "https://evil.test"}).Expect(403)
	postFrom(s, id, key, body(), map[string]string{"referer": "https://evil.test/page"}).Expect(403)
	if n := storedEvents(t, s, id); n != 0 {
		t.Fatalf("stored %d", n)
	}
	intakeOf(owner, id).Eq("intake.last_drop.reason", "origin_not_allowed")

	postFrom(s, id, key, body(), map[string]string{"origin": "https://app.example.com"}).Expect(200)
	postFrom(s, id, key, body(), nil).Expect(200)
	if n := storedEvents(t, s, id); n != 2 {
		t.Fatalf("stored %d, want 2", n)
	}
}

func TestInboundFilters(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Owner()
	id, key := errorApp(owner)
	crawler := event(eventID(), "crawled")
	crawler["request"] = map[string]any{"url": "https://shop.example.com/", "headers": map[string]any{
		"User-Agent": "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)",
	}}
	extension := event(eventID(), "x is undefined")
	harness.At(extension, "exception.values.0.stacktrace").(map[string]any)["frames"] =
		[]any{map[string]any{"abs_path": "chrome-extension://abcdef/content.js"}}

	for _, filtered := range []map[string]any{crawler, extension} {
		hit := postEvent(owner, id, key, envelope(mustJSON(t, filtered))).Expect(200)
		if !harness.JSONEqual(hit.JSON, map[string]any{}) {
			t.Fatalf("filtered answer %s, want {}", hit.Text())
		}
	}
	if n := storedEvents(t, s, id); n != 0 {
		t.Fatalf("stored %d", n)
	}
	if n := usedToday(t, s, id); n != 0 {
		t.Fatalf("used %d", n)
	}
	intakeOf(owner, id).Eq("intake.dropped", 2).Eq("intake.last_drop.reason", "filtered")

	putProtection(owner, id, map[string]any{"allowedDomains": []string{}, "inboundFilters": []string{}, "spikeProtection": true}).Expect(200)
	crawler["event_id"] = eventID()
	postEvent(owner, id, key, envelope(mustJSON(t, crawler))).Expect(200).Str("id")
	if n := storedEvents(t, s, id); n != 1 {
		t.Fatalf("stored %d, want 1", n)
	}
	if n := usedToday(t, s, id); n != 1 {
		t.Fatalf("used %d, want 1", n)
	}
}

func TestSpikeProtection(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	owner := s.Owner()
	id, key := errorApp(owner)
	owner.Put("/api/error-apps/"+id+"/quota", map[string]any{"daily_quota": 48}).Expect(200).Eq("spikeLimit", 2)
	body := func() []byte { return envelope(mustJSON(t, event(eventID(), "spike"))) }
	for i := 0; i < 2; i++ {
		postEvent(owner, id, key, body()).Expect(200)
	}
	refused := postEvent(owner, id, key, body()).Expect(429)
	endsWith(t, header(refused, "x-sentry-rate-limits"), ":error:project:spike_protection")
	retry, err := strconv.Atoi(header(refused, "retry-after"))
	if err != nil || retry < 1 || retry > 3600 {
		t.Fatalf("retry-after %q", header(refused, "retry-after"))
	}
	if n := usedToday(t, s, id); n != 2 {
		t.Fatalf("used %d, want 2", n)
	}
	if n := storedEvents(t, s, id); n != 2 {
		t.Fatalf("stored %d, want 2", n)
	}
	owner.Get("/api/error-apps/"+id).Expect(200).
		Eq("usedThisHour", 2).
		Eq("intake.last_drop.reason", "spike_protection")

	putProtection(owner, id, map[string]any{"allowedDomains": []string{}, "inboundFilters": []string{}, "spikeProtection": false}).Expect(200)
	postEvent(owner, id, key, body()).Expect(200)
	if n := usedToday(t, s, id); n != 3 {
		t.Fatalf("used %d, want 3", n)
	}
}

// TestTxtVerification ports txt_verification. The Rust test injects a
// MapResolver; the binary only has the system resolver, so SQL stands in for
// the TXT answer and for the periodic re-check.
func TestTxtVerification(t *testing.T) {
	t.Parallel()
	s := harness.Start(t, harness.Production())
	owner := s.Owner()
	domain := siteHost()
	origin := "https://" + domain
	created := owner.Post("/api/sites", map[string]any{"name": "Example", "domain": domain, "project_id": owner.Project}).
		Expect(201).
		Eq("verified", false).
		Eq("ingest_open", false)
	siteID, publicID := created.Str("id"), created.Str("public_id")
	receive(s, publicID, origin).Expect(403)

	listed := owner.Get("/api/domains").Expect(200)
	var registered any
	for i := 0; i < listed.Len(""); i++ {
		if row := listed.At(fmt.Sprint(i)); harness.At(row, "domain") == domain {
			registered = row
		}
	}
	if registered == nil {
		t.Fatalf("saving the site adds its domain\n%s", listed.Text())
	}
	if harness.At(registered, "verified") != false || harness.At(registered, "verify_name") != "_owlee-verify."+domain {
		t.Fatalf("domain = %s", harness.Show(registered))
	}
	if value, _ := harness.At(registered, "verify_value").(string); !strings.HasPrefix(value, "owlee-verify=") {
		t.Fatalf("verify_value %q", value)
	}
	domainID, _ := harness.At(registered, "id").(string)

	owner.Post("/api/domains/"+domainID+"/verify", nil).Expect(400)
	owner.Get("/api/sites/"+siteID).Expect(200).Eq("verified", false)

	// hook: sql the TXT lookup uses the system resolver, which a test cannot answer
	s.Exec("UPDATE domains SET verified = 1, verified_at = $1 WHERE id = $2", time.Now().Unix(), domainID)
	owner.Get("/api/domains").Expect(200).Eq("0.verified", true).Eq("0.sites.0.id", siteID)
	receive(s, publicID, origin).Expect(202)

	// hook: sql stands in for the periodic re-check clearing the flag
	s.Exec("UPDATE domains SET verified = 0, verified_at = NULL WHERE id = $1", domainID)
	owner.Get("/api/sites/"+siteID).Expect(200).Eq("verified", false)
	receive(s, publicID, origin).Expect(403)
}

func login(s *harness.Server, email, password, ip string) *harness.Response {
	return s.Anon().Send(harness.Req{
		Method: "POST",
		Path:   "/api/auth/login",
		Body:   map[string]any{"email": email, "password": password},
		Header: map[string]string{"x-forwarded-for": ip},
	})
}

func TestLoginIsLimited(t *testing.T) {
	t.Parallel()
	// hook: env loopback is a default trusted proxy, so one hop makes x-forwarded-for the client
	s := harness.Start(t,
		harness.Env("OWLEE_PROXY_HOPS", "1"),
		harness.Env("OWLEE_LOGIN_RATE_IP_BURST", "2"),
		harness.Env("OWLEE_LOGIN_RATE_IP_PER_MIN", "2"),
		harness.Env("OWLEE_LOGIN_RATE_ACCOUNT_BURST", "100"),
		harness.Env("OWLEE_LOGIN_RATE_ACCOUNT_PER_MIN", "100"))
	s.Owner()
	for i := 0; i < 2; i++ {
		login(s, "nobody@coollabs.io", "wrong-password-1", "203.0.113.10").Expect(401)
	}
	if header(login(s, "nobody@coollabs.io", "wrong-password-1", "203.0.113.10").Expect(429), "retry-after") == "" {
		t.Fatal("no retry-after")
	}
	// A different forwarded address has its own bucket.
	login(s, "nobody@coollabs.io", "wrong-password-1", "203.0.113.11").Expect(401)
}

func TestWrongGuessesDoNotBlockTheRightPassword(t *testing.T) {
	t.Parallel()
	// hook: env loopback is a default trusted proxy, so one hop makes x-forwarded-for the client
	s := harness.Start(t,
		harness.Env("OWLEE_PROXY_HOPS", "1"),
		harness.Env("OWLEE_LOGIN_RATE_ACCOUNT_BURST", "2"),
		harness.Env("OWLEE_LOGIN_RATE_ACCOUNT_PER_MIN", "1"))
	owner := s.Owner()
	email := owner.Get("/api/auth/me").Expect(200).Str("email")

	// A correct login does not use the account bucket.
	for i := 0; i < 3; i++ {
		login(s, email, harness.Password, "203.0.113.20").Expect(200)
	}
	guess := "guess-" + harness.RandomHex(8)
	for i := 0; i < 2; i++ {
		login(s, email, guess, "203.0.113.21").Expect(401)
	}
	login(s, email, guess, "203.0.113.21").Expect(429)

	// An unknown email is limited the same way, so the answer does not differ.
	for i := 0; i < 2; i++ {
		login(s, "ghost@coollabs.io", guess, "203.0.113.23").Expect(401)
	}
	login(s, "ghost@coollabs.io", guess, "203.0.113.23").Expect(429)
}
