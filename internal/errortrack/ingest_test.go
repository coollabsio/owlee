package errortrack_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/andybalholm/brotli"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/apptest"
	"github.com/coollabsio/owlee/internal/errortrack"
)

func TestSentryKeyComesFromHeaderQueryOrDSN(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		target := createApp(t, env, &session, "Keys")
		path := "/api/" + target.id + "/envelope/"
		// Each event is its own issue, so sampling keeps every payload.
		event := func() []byte {
			unique := failure(hexID(), "key check")
			unique["fingerprint"] = []any{hexID()}
			return encode(unique)
		}
		body := func() []byte { return envelope(event()) }
		withDSN := func(key string) []byte {
			payload := event()
			return []byte(fmt.Sprintf("{\"dsn\":\"http://%s@127.0.0.1/%s\"}\n{\"type\":\"event\",\"length\":%d}\n%s\n", key, target.id, len(payload), payload))
		}

		refusal(t, send(t, env, nil, "POST", path, body()), 401, "missing sentry public key")
		refusal(t, send(t, env, nil, "POST", path+"?sentry_key=", body()), 401, "missing sentry public key")
		refusal(t, send(t, env, nil, "POST", path+"?sentry_key=wrong", body(), "X-Sentry-Auth", target.auth()), 401, "sentry public key mismatch")
		refusal(t, send(t, env, nil, "POST", path, withDSN("other"), "X-Sentry-Auth", target.auth()), 401, "dsn public key does not match sentry auth")
		refusal(t, send(t, env, nil, "POST", path+"?sentry_key=wrong", body()), 401, "invalid sentry public key")
		refusal(t, send(t, env, nil, "POST", "/api/999999999/envelope/?sentry_key="+target.key, body()), 404, "unknown app")
		refusal(t, send(t, env, nil, "POST", "/api/999999999/envelope/?sentry_key=wrong", body()), 404, "unknown app")
		refusal(t, send(t, env, nil, "POST", "/api/"+target.id+"/store/", event(), "X-Sentry-Auth", "Bearer "+target.key), 401, "missing sentry public key")
		equal(t, storedEvents(t, env, target.id), 0)

		for name, hit := range map[string]reply{
			"x-sentry-auth":        send(t, env, nil, "POST", path, body(), "X-Sentry-Auth", `Sentry sentry_version=7, sentry_key="`+target.key+`"`),
			"authorization":        send(t, env, nil, "POST", path, body(), "Authorization", "Sentry sentry_key:"+target.key),
			"query":                send(t, env, nil, "POST", path+"?sentry_key="+target.key+"&sentry_version=7", body()),
			"envelope dsn":         send(t, env, nil, "POST", path, withDSN(target.key)),
			"percent-encoded dsn":  send(t, env, nil, "POST", path, withDSN("%"+fmt.Sprintf("%x", target.key[0])+target.key[1:]+":secret")),
			"no trailing slash":    send(t, env, nil, "POST", "/api/"+target.id+"/envelope?sentry_key="+target.key, body()),
			"store, no slash":      send(t, env, nil, "POST", "/api/"+target.id+"/store?sentry_key="+target.key, event()),
			"header and dsn agree": send(t, env, nil, "POST", path, withDSN(target.key), "X-Sentry-Auth", target.auth()),
		} {
			if hit.status != 200 || len(text(hit.json(t), "id")) != 32 {
				t.Fatalf("%s: %d %s", name, hit.status, hit.body)
			}
		}
		equal(t, storedEvents(t, env, target.id), 8)
		// The legacy store route never reads a DSN, so a body that names one is still refused.
		refusal(t, send(t, env, nil, "POST", "/api/"+target.id+"/store/", []byte(`{"dsn":"http://`+target.key+`@h/1","message":"x"}`)), 401, "missing sentry public key")
	})
}

// sentry-python sends brotli whenever the brotli module is installed.
func TestBrotliEnvelopeIsStored(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		target := createApp(t, env, &session, "Brotli")
		var compressed bytes.Buffer
		writer := brotli.NewWriter(&compressed)
		writer.Write(envelope(encode(failure(hexID(), "disk full"))))
		writer.Close()
		hit := send(t, env, nil, "POST", "/api/"+target.id+"/envelope/?sentry_key="+target.key, compressed.Bytes(),
			"Content-Type", "application/x-sentry-envelope", "Content-Encoding", "br")
		equal(t, hit.status, 200)
		equal(t, storedEvents(t, env, target.id), 1)
	})
}

func TestMalformedBodiesAreRefusedInSentryShape(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		target := createApp(t, env, &session, "Bodies")
		envelopePath := "/api/" + target.id + "/envelope/?sentry_key=" + target.key
		storePath := "/api/" + target.id + "/store/?sentry_key=" + target.key

		refusal(t, send(t, env, nil, "POST", storePath, []byte("not json")), 400, "store body is not JSON")
		refusal(t, send(t, env, nil, "POST", envelopePath, []byte("not json\n")), 400, "envelope header is not valid JSON")
		refusal(t, send(t, env, nil, "POST", envelopePath, []byte("{}\nnot json\n{}\n")), 400, "envelope item header is not valid JSON")
		refusal(t, send(t, env, nil, "POST", envelopePath, []byte("{}\n{\"type\":\"event\",\"length\":50}\n{}\n")), 400, "envelope item length exceeds the body")
		refusal(t, send(t, env, nil, "POST", envelopePath, envelope(encode(failure(hexID(), "x"))), "Content-Encoding", "zstd"), 400, "unsupported content encoding: zstd")
		garbled := send(t, env, nil, "POST", envelopePath, []byte("plain"), "Content-Encoding", "gzip")
		equal(t, garbled.status, 400)
		if !strings.HasPrefix(text(garbled.json(t), "detail"), "failed to decompress body: ") {
			t.Fatalf("got %s", garbled.body)
		}

		// An event item that is not JSON is dropped, and the SDK still gets 200.
		skipped := send(t, env, nil, "POST", envelopePath, []byte("{}\n{\"type\":\"event\"}\nnot json\n"))
		equal(t, skipped.status, 200)
		equal(t, skipped.body, "{}")
		same(t, at(intake(t, env, &session, target.id), "last_drop", "reason"), `"malformed"`)
		equal(t, storedEvents(t, env, target.id), 0)

		// An event that is JSON but not an object is stored as an unparsed event.
		odd := send(t, env, nil, "POST", storePath, []byte(`[1,2]`))
		equal(t, odd.status, 200)
		event := get(t, env, &session, "/api/error-events/"+text(odd.json(t), "id")).json(t)
		equal(t, text(event, "title"), "Unparsed event")
		same(t, at(event, "extra"), `{"payload":[1,2]}`)
	})
}

func TestOversizedAndInflatingBodiesAre413(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		target := createApp(t, env, &session, "Size")
		ingest := env.App.Config.Ingest
		// The envelope read limit is the replay limit. The event item keeps the error limit.
		refusal(t, postEvent(t, env, target, bytes.Repeat([]byte(" "), ingest.ReplayMaxBodyBytes+8)), 413, "payload too large")
		fat := `{"message":"` + strings.Repeat("x", ingest.ErrorMaxBodyBytes) + `"}`
		refusal(t, postEvent(t, env, target, []byte("{}\n{\"type\":\"event\"}\n"+fat+"\n")), 413, "payload too large")
		refusal(t, send(t, env, nil, "POST", "/api/"+target.id+"/store/?sentry_key="+target.key, []byte(fat)), 413, "payload too large")

		bomb := failure(hexID(), "bomb")
		bomb["extra"] = map[string]any{"pad": strings.Repeat("a", ingest.ErrorMaxBodyBytes*2)}
		var small bytes.Buffer
		writer, _ := gzip.NewWriterLevel(&small, gzip.BestCompression)
		writer.Write(envelope(encode(bomb)))
		writer.Close()
		if small.Len() >= 16*1024 {
			t.Fatalf("the bomb is %d bytes", small.Len())
		}
		var smallBr bytes.Buffer
		brWriter := brotli.NewWriter(&smallBr)
		brWriter.Write(envelope(encode(bomb)))
		brWriter.Close()
		if smallBr.Len() >= 16*1024 {
			t.Fatalf("the brotli bomb is %d bytes", smallBr.Len())
		}
		for _, path := range []string{"/envelope/", "/store/"} {
			hit := send(t, env, nil, "POST", "/api/"+target.id+path+"?sentry_key="+target.key, small.Bytes(), "Content-Encoding", "gzip")
			refusal(t, hit, 413, "payload too large")
			hit = send(t, env, nil, "POST", "/api/"+target.id+path+"?sentry_key="+target.key, smallBr.Bytes(), "Content-Encoding", "br")
			refusal(t, hit, 413, "payload too large")
		}
		equal(t, storedEvents(t, env, target.id), 0)
	})
}

func TestBurstIs429WithSentryRateLimitHeaders(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		env.App.Limits.ErrorIP = app.PerMinute(2, 2)
		session := env.EditorSession(t)
		target := createApp(t, env, &session, "Burst")
		for range 2 {
			equal(t, postEvent(t, env, target, envelope(encode(failure(hexID(), "disk full")))).status, 200)
		}
		blocked := postEvent(t, env, target, envelope(encode(failure(hexID(), "disk full"))))
		refusal(t, blocked, 429, "rate limit exceeded")
		retry, err := strconv.Atoi(blocked.header.Get("Retry-After"))
		if err != nil || retry < 1 {
			t.Fatalf("Retry-After %q", blocked.header.Get("Retry-After"))
		}
		equal(t, blocked.header.Get("X-Sentry-Rate-Limits"), blocked.header.Get("Retry-After")+":error;replay:ip")
		equal(t, blocked.header.Get("Access-Control-Expose-Headers"), "Retry-After, X-Sentry-Rate-Limits, X-Sentry-Error")
		same(t, intake(t, env, &session, target.id), `{"stored":2,"dropped":1,"last_drop":{"at":"`+text(intake(t, env, &session, target.id), "last_drop", "at")+`","reason":"client_rate_limit"}}`)
	})
}

func TestAppBucketIs429PerKey(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		env.App.Limits.ErrorProject = app.PerMinute(1, 1)
		session := env.EditorSession(t)
		target := createApp(t, env, &session, "Bucket")
		equal(t, postEvent(t, env, target, envelope(encode(failure(hexID(), "one")))).status, 200)
		blocked := postEvent(t, env, target, envelope(encode(failure(hexID(), "two"))))
		refusal(t, blocked, 429, "rate limit exceeded")
		equal(t, blocked.header.Get("X-Sentry-Rate-Limits"), blocked.header.Get("Retry-After")+":error:key")
		same(t, at(intake(t, env, &session, target.id), "last_drop", "reason"), `"source_rate_limit"`)
		// Another app has its own bucket.
		equal(t, postEvent(t, env, createApp(t, env, &session, "Bucket 2"), envelope(encode(failure(hexID(), "three")))).status, 200)
	})
}

func TestWrongKeysSpendTheIPLimit(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		env.App.Limits.ErrorIP = app.PerMinute(2, 2)
		session := env.EditorSession(t)
		target := createApp(t, env, &session, "Guess")
		body := func() []byte { return envelope(encode(failure(hexID(), "guess"))) }
		wrong := errorApp{id: target.id, key: "not-the-key"}
		refusal(t, postEvent(t, env, wrong, body()), 401, "invalid sentry public key")
		refusal(t, send(t, env, nil, "POST", "/api/"+target.id+"/store/?sentry_key="+target.key, []byte("not json")), 400, "store body is not JSON")
		for _, path := range []string{"/envelope/?sentry_key=not-the-key", "/store/?sentry_key=not-the-key", "/envelope/?sentry_key=" + target.key} {
			equal(t, send(t, env, nil, "POST", "/api/"+target.id+path, body()).status, 429)
		}
		equal(t, storedEvents(t, env, target.id), 0)
		// Nothing was accepted for this app, so the refusals made before the
		// key check are not counted against it.
		same(t, at(intake(t, env, &session, target.id), "dropped"), `0`)
	})
}

func TestEnvelopeStoresOneEvent(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		target := createApp(t, env, &session, "One")
		first := hexID()
		body := []byte("{}\n")
		for index, message := range []string{"first failure", "second failure", "third failure"} {
			id := hexID()
			if index == 0 {
				id = first
			}
			payload := encode(failure(id, message))
			body = append(body, fmt.Sprintf("{\"type\":\"event\",\"length\":%d}\n%s\n", len(payload), payload)...)
		}
		hit := postEvent(t, env, target, body)
		equal(t, hit.status, 200)
		equal(t, hit.body, `{"id":"`+first+`"}`)
		equal(t, storedEvents(t, env, target.id), 1)
		equal(t, count(t, env, "SELECT CAST(COUNT(*) AS BIGINT) FROM issues WHERE app_id = $1", target.id), 1)
		counts := intake(t, env, &session, target.id)
		same(t, at(counts, "stored"), `1`)
		same(t, at(counts, "dropped"), `2`)
		same(t, at(counts, "last_drop", "reason"), `"malformed"`)
	})
}

func TestSentryGoListExceptionIsStored(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		target := createApp(t, env, &session, "Go")
		event := []byte(`{"event_id":"` + hexID() + `","platform":"go","exception":[{"type":"T","value":"msg"}]}`)
		equal(t, postEvent(t, env, target, envelope(event)).status, 200)
		equal(t, text(firstIssue(t, env, &session, target.id), "title"), "T: msg")
	})
}

func TestEventIDsDoNotCollideAcrossApps(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		firstApp := createApp(t, env, &session, "First")
		secondApp := createApp(t, env, &session, "Second")
		shared := hexID()
		body := func() []byte { return envelope(encode(failure(shared, "same id"))) }

		equal(t, postEvent(t, env, firstApp, body()).body, `{"id":"`+shared+`"}`)
		equal(t, postEvent(t, env, firstApp, body()).body, `{"id":"`+shared+`"}`)

		other := text(postEvent(t, env, secondApp, body()).json(t), "id")
		if other == shared || len(other) != 32 {
			t.Fatalf("the second app got id %q", other)
		}
		// UUIDv5 of the OID namespace and "{app_id}:{event_id}".
		equal(t, other, derivedID(secondApp.id+":"+shared))
		equal(t, text(postEvent(t, env, secondApp, body()).json(t), "id"), other)

		equal(t, storedEvents(t, env, firstApp.id), 1)
		equal(t, storedEvents(t, env, secondApp.id), 1)
		var owner string
		env.App.DB.QueryRowContext(context.Background(), "SELECT app_id FROM events WHERE id = $1", shared).Scan(&owner)
		equal(t, owner, firstApp.id)
		// A resend counts neither against the quota nor as a new event of the issue.
		equal(t, usedToday(t, env, firstApp.id), 1)
		same(t, at(firstIssue(t, env, &session, firstApp.id), "eventCount"), `1`)
	})
}

func TestEventIDsAre32HexWhateverTheClientSends(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		target := createApp(t, env, &session, "Ids")
		id := hexID()
		hyphenated := strings.ToUpper(id[:8] + "-" + id[8:12] + "-" + id[12:16] + "-" + id[16:20] + "-" + id[20:])
		equal(t, store(t, env, target, failure(hyphenated, "a")), id)
		for _, bad := range []any{"abc", 7, nil} {
			event := failure("", "b")
			event["event_id"] = bad
			id := store(t, env, target, event)
			if len(id) != 32 || strings.Trim(id, "0123456789abcdef") != "" {
				t.Fatalf("event_id %v was stored as %q", bad, id)
			}
		}
	})
}

func TestTimestampsAreStoredAsRFC3339Text(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		target := createApp(t, env, &session, "Times")
		stamp := func(value any) string {
			event := failure(hexID(), "t")
			event["timestamp"] = value
			var stored string
			env.App.DB.QueryRowContext(context.Background(), "SELECT timestamp FROM events WHERE id = $1", store(t, env, target, event)).Scan(&stored)
			return stored
		}
		equal(t, stamp(1_700_000_000.5), "2023-11-14T22:13:20.500Z")
		equal(t, stamp("2026-01-02T05:04:05+02:00"), "2026-01-02T03:04:05.000Z")
		equal(t, stamp("2026-01-02T03:04:05.123456"), "2026-01-02T03:04:05.123Z")
		future := stamp("2999-01-01T00:00:00Z")
		parsed, err := time.Parse("2006-01-02T15:04:05.000Z", future)
		if err != nil || time.Since(parsed) > time.Minute || time.Since(parsed) < -time.Minute {
			t.Fatalf("a future time was stored as %q, want the receive time", future)
		}
		issue := firstIssue(t, env, &session, target.id)
		equal(t, text(issue, "lastSeen"), future)
	})
}

func TestAllowedDomains(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		target := createApp(t, env, &session, "Origins")
		saved := sendJSON(t, env, &session, "PUT", "/api/error-apps/"+target.id+"/protection",
			`{"allowedDomains":["example.com"],"inboundFilters":[],"spikeProtection":true}`)
		equal(t, saved.status, 200)
		body := func() []byte { return envelope(encode(failure(hexID(), "origin check"))) }

		refusal(t, postEvent(t, env, target, body(), "Origin", "https://evil.test"), 403, "origin is not allowed for this app")
		refusal(t, postEvent(t, env, target, body(), "Referer", "https://evil.test/page"), 403, "origin is not allowed for this app")
		refusal(t, postEvent(t, env, target, body(), "Origin", "https://badexample.com"), 403, "origin is not allowed for this app")
		equal(t, storedEvents(t, env, target.id), 0)
		same(t, at(intake(t, env, &session, target.id), "last_drop", "reason"), `"origin_not_allowed"`)

		equal(t, postEvent(t, env, target, body(), "Origin", "https://app.example.com").status, 200)
		equal(t, postEvent(t, env, target, body(), "Referer", "https://EXAMPLE.com:8443/cart").status, 200)
		equal(t, postEvent(t, env, target, body()).status, 200)
		equal(t, storedEvents(t, env, target.id), 3)

		sendJSON(t, env, &session, "PUT", "/api/error-apps/"+target.id+"/protection",
			`{"allowedDomains":["example.com","*"],"inboundFilters":[],"spikeProtection":true}`)
		equal(t, postEvent(t, env, target, body(), "Origin", "https://evil.test").status, 200)
	})
}

func TestProtectionSettings(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		target := createApp(t, env, &session, "Protection")
		same(t, at(target.view, "allowedDomains"), `[]`)
		same(t, at(target.view, "inboundFilters"), `["browser_extensions","web_crawlers"]`)
		same(t, at(target.view, "spikeProtection"), `true`)
		same(t, at(target.view, "usedThisHour"), `0`)
		same(t, at(target.view, "filterOptions"), `[
			{"id":"browser_extensions","label":"Browser extension errors","description":"Errors thrown by browser extensions, not by your code."},
			{"id":"web_crawlers","label":"Web crawlers","description":"Errors from search engine bots and other crawlers."},
			{"id":"localhost","label":"Localhost","description":"Errors from localhost, 127.0.0.1, and ::1."},
			{"id":"legacy_browsers","label":"Legacy browsers","description":"Internet Explorer, Opera Presto, Edge Legacy, Chrome below 80, Firefox below 78, and Safari below 14."}]`)
		put := func(body string) reply {
			return sendJSON(t, env, &session, "PUT", "/api/error-apps/"+target.id+"/protection", body)
		}

		saved := put(`{"allowedDomains":["https://Shop.Example.com/path","shop.example.com"," ","*"],"inboundFilters":["localhost","localhost"],"spikeProtection":false}`)
		equal(t, saved.status, 200)
		same(t, at(saved.json(t), "allowedDomains"), `["shop.example.com","*"]`)
		same(t, at(saved.json(t), "inboundFilters"), `["localhost"]`)
		same(t, at(saved.json(t), "spikeProtection"), `false`)

		unknown := put(`{"allowedDomains":[],"inboundFilters":["nope"],"spikeProtection":true}`)
		equal(t, unknown.status, 422)
		same(t, at(unknown.json(t), "fields"), `{"inbound_filters":"Unknown inbound filter."}`)
		var many []string
		for n := range 51 {
			many = append(many, fmt.Sprintf(`"d%d.example.com"`, n))
		}
		tooMany := put(`{"allowedDomains":[` + strings.Join(many, ",") + `],"inboundFilters":[],"spikeProtection":true}`)
		same(t, at(tooMany.json(t), "fields"), `{"allowed_domains":"Use at most 50 allowed domains."}`)
		badHost := put(`{"allowedDomains":["shop example.com"],"inboundFilters":[],"spikeProtection":true}`)
		equal(t, badHost.status, 422)
		same(t, at(badHost.json(t), "fields"), `{"allowed_domains":"Enter a hostname without a scheme or path."}`)
		equal(t, put(`{"allowedDomains":[]}`).status, 422)
		same(t, at(get(t, env, &session, "/api/error-apps/"+target.id).json(t), "inboundFilters"), `["localhost"]`)
	})
}

func TestInboundFilters(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		target := createApp(t, env, &session, "Filters")
		crawler := failure(hexID(), "crawled")
		crawler["request"] = map[string]any{"url": "https://shop.example.com/", "headers": map[string]any{
			"User-Agent": "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)",
		}}
		extension := failure(hexID(), "x is undefined")
		extension["exception"].(map[string]any)["values"].([]any)[0].(map[string]any)["stacktrace"] =
			map[string]any{"frames": []any{map[string]any{"abs_path": "chrome-extension://abcdef/content.js"}}}

		for _, filtered := range []map[string]any{crawler, extension} {
			hit := postEvent(t, env, target, envelope(encode(filtered)))
			equal(t, hit.status, 200)
			equal(t, hit.body, "{}")
		}
		equal(t, storedEvents(t, env, target.id), 0)
		equal(t, usedToday(t, env, target.id), 0)
		same(t, at(intake(t, env, &session, target.id), "dropped"), `2`)
		same(t, at(intake(t, env, &session, target.id), "last_drop", "reason"), `"filtered"`)

		saved := sendJSON(t, env, &session, "PUT", "/api/error-apps/"+target.id+"/protection",
			`{"allowedDomains":[],"inboundFilters":["localhost","legacy_browsers"],"spikeProtection":true}`)
		equal(t, saved.status, 200)
		crawler["event_id"] = hexID()
		kept := postEvent(t, env, target, envelope(encode(crawler)))
		equal(t, len(text(kept.json(t), "id")), 32)
		equal(t, storedEvents(t, env, target.id), 1)
		equal(t, usedToday(t, env, target.id), 1)

		local := failure(hexID(), "local")
		local["request"] = map[string]any{"url": "http://localhost:3000/cart"}
		equal(t, send(t, env, nil, "POST", "/api/"+target.id+"/store/?sentry_key="+target.key, encode(local)).body, "{}")
		old := failure(hexID(), "old")
		old["request"] = map[string]any{"headers": []any{[]any{"user-agent", "Mozilla/4.0 (compatible; MSIE 8.0; Windows NT 6.1)"}}}
		equal(t, postEvent(t, env, target, envelope(encode(old))).body, "{}")
		equal(t, storedEvents(t, env, target.id), 1)
	})
}

func TestSpikeProtection(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		target := createApp(t, env, &session, "Spike")
		capped := sendJSON(t, env, &session, "PUT", "/api/error-apps/"+target.id+"/quota", `{"daily_quota":48}`)
		equal(t, capped.status, 200)
		same(t, at(capped.json(t), "spikeLimit"), `2`)
		same(t, at(capped.json(t), "dailyQuota"), `48`)
		same(t, at(capped.json(t), "quotaOverride"), `48`)
		body := func() []byte { return envelope(encode(failure(hexID(), "spike"))) }

		for range 2 {
			equal(t, postEvent(t, env, target, body()).status, 200)
		}
		refused := postEvent(t, env, target, body())
		refusal(t, refused, 429, "rate limit exceeded")
		retry, _ := strconv.Atoi(refused.header.Get("Retry-After"))
		if retry < 1 || retry > 3600 {
			t.Fatalf("Retry-After %d", retry)
		}
		equal(t, refused.header.Get("X-Sentry-Rate-Limits"), strconv.Itoa(retry)+":error:project:spike_protection")
		equal(t, usedToday(t, env, target.id), 2)
		equal(t, storedEvents(t, env, target.id), 2)
		view := get(t, env, &session, "/api/error-apps/"+target.id).json(t)
		same(t, at(view, "usedThisHour"), `2`)
		same(t, at(view, "intake", "last_drop", "reason"), `"spike_protection"`)

		off := sendJSON(t, env, &session, "PUT", "/api/error-apps/"+target.id+"/protection",
			`{"allowedDomains":[],"inboundFilters":[],"spikeProtection":false}`)
		equal(t, off.status, 200)
		equal(t, postEvent(t, env, target, body()).status, 200)
		equal(t, usedToday(t, env, target.id), 3)
	})
}

func TestDailyQuotaIsEnforcedAndOverridden(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		target := createApp(t, env, &session, "Quota")
		quotaPath := "/api/error-apps/" + target.id + "/quota"
		for _, bad := range []string{`{"daily_quota":0}`, `{"daily_quota":100000001}`} {
			refused := sendJSON(t, env, &session, "PUT", quotaPath, bad)
			equal(t, refused.status, 422)
			same(t, at(refused.json(t), "fields"), `{"daily_quota":"Use a daily cap from 1 to 100000000, or leave it empty to inherit."}`)
		}
		equal(t, sendJSON(t, env, &session, "PUT", quotaPath, `{"daily_quota":1.5}`).status, 422)
		global := at(target.view, "dailyQuota").(float64)

		sendJSON(t, env, &session, "PUT", "/api/error-apps/"+target.id+"/protection", `{"allowedDomains":[],"inboundFilters":[],"spikeProtection":false}`)
		equal(t, sendJSON(t, env, &session, "PUT", quotaPath, `{"daily_quota":2}`).status, 200)
		body := func() []byte { return envelope(encode(failure(hexID(), "over quota"))) }
		for range 2 {
			equal(t, postEvent(t, env, target, body()).status, 200)
		}
		blocked := postEvent(t, env, target, body())
		refusal(t, blocked, 429, "rate limit exceeded")
		equal(t, blocked.header.Get("X-Sentry-Rate-Limits"), blocked.header.Get("Retry-After")+":error:organization:quota_exceeded")
		retry, _ := strconv.Atoi(blocked.header.Get("Retry-After"))
		if retry < 1 || retry > 86_400 {
			t.Fatalf("Retry-After %d", retry)
		}
		view := get(t, env, &session, "/api/error-apps/"+target.id).json(t)
		same(t, at(view, "quotaExceeded"), `true`)
		same(t, at(view, "usedToday"), `2`)
		same(t, at(view, "intake", "last_drop", "reason"), `"daily_quota"`)
		// A refused event spends neither counter and makes no issue row.
		equal(t, usedToday(t, env, target.id), 2)
		equal(t, storedEvents(t, env, target.id), 2)

		inherited := sendJSON(t, env, &session, "PUT", quotaPath, `{"daily_quota":null}`).json(t)
		same(t, at(inherited, "quotaOverride"), `null`)
		equal(t, at(inherited, "dailyQuota").(float64), global)
		same(t, at(inherited, "quotaExceeded"), `false`)
		equal(t, postEvent(t, env, target, body()).status, 200)
		equal(t, at(sendJSON(t, env, &session, "PUT", quotaPath, `{}`).json(t), "dailyQuota").(float64), global)
	})
}

func TestFloodIsCappedByKeepFirst(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		keep := env.App.Config.Ingest.ErrorKeepFirst
		session := env.EditorSession(t)
		target := createApp(t, env, &session, "Flood")
		sendJSON(t, env, &session, "PUT", "/api/error-apps/"+target.id+"/protection", `{"allowedDomains":[],"inboundFilters":[],"spikeProtection":false}`)
		for range keep + 3 {
			equal(t, postEvent(t, env, target, envelope(encode(failure(hexID(), "disk full on volume 3")))).status, 200)
		}
		issue := firstIssue(t, env, &session, target.id)
		same(t, at(issue, "eventCount"), strconv.FormatInt(keep+3, 10))
		equal(t, storedEvents(t, env, target.id), keep)
		// The window opened at the keep-first event. Once it is over, one more payload is kept.
		exec(t, env, "UPDATE issues SET sample_window_start = '2000-01-01T00:00:00.000Z' WHERE id = $1", text(issue, "id"))
		for range 2 {
			postEvent(t, env, target, envelope(encode(failure(hexID(), "disk full on volume 3"))))
		}
		equal(t, storedEvents(t, env, target.id), keep+1)
		equal(t, usedToday(t, env, target.id), keep+5)
	})
}

func TestStoredPayloadIsScrubbedAndClipped(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		target := createApp(t, env, &session, "Scrub")
		event := failure(hexID(), "call failed with Bearer sk_live_9fA2b7Qx")
		event["timestamp"] = 1_700_000_000.25
		event["message"] = strings.Repeat("m", 9000)
		event["user"] = map[string]any{"id": "9", "ip_address": "203.0.113.7"}
		event["request"] = map[string]any{
			"url": "https://app.example/pay?id=4&access_token=abc", "cookies": map[string]any{"sid": "s"},
			"headers": []any{[]any{"Authorization", "Bearer x"}, []any{"Accept", "text/html"}},
		}
		event["extra"] = map[string]any{"count": 3, "ratio": 1.50, "password": "hunter2"}
		id := store(t, env, target, event)
		var payload, title, userKey string
		env.App.DB.QueryRowContext(context.Background(), "SELECT payload, title, user_key FROM events WHERE id = $1", id).Scan(&payload, &title, &userKey)
		// Compact JSON with sorted keys and canonical number text.
		equal(t, payload, `{"event_id":"`+id+`","exception":{"values":[{"stacktrace":{"frames":[{"filename":"app.js","function":"main","in_app":true}]},`+
			`"type":"Error","value":"call failed with Bearer [Filtered]"}]},"extra":{"count":3,"password":"[Filtered]","ratio":1.5},`+
			`"level":"error","message":"`+strings.Repeat("m", 8191)+`…","platform":"javascript",`+
			`"request":{"headers":[["Authorization","[Filtered]"],["Accept","text/html"]],"url":"https://app.example/pay?id=4&access_token=[Filtered]"},`+
			`"timestamp":1700000000.25,"user":{"id":"9"}}`)
		equal(t, title, "Error: call failed with Bearer [Filtered]")
		equal(t, len(userKey), 32)
		equal(t, count(t, env, "SELECT CAST(COUNT(*) AS BIGINT) FROM event_users WHERE event_id = $1", id), 2)
	})
}

func TestReplayAndTraceLinksAreStoredFromTheEvent(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		target := createApp(t, env, &session, "Links")
		event := failure(hexID(), "linked")
		event["tags"] = map[string]any{"replayId": "0123456789ABCDEF0123456789ABCDEF"}
		event["contexts"] = map[string]any{"trace": map[string]any{"trace_id": "ABCDEF0123456789abcdef0123456789"}}
		id := store(t, env, target, event)
		var replayID, traceID string
		env.App.DB.QueryRowContext(context.Background(), "SELECT replay_id, trace_id FROM events WHERE id = $1", id).Scan(&replayID, &traceID)
		equal(t, replayID, "0123456789abcdef0123456789abcdef")
		equal(t, traceID, "abcdef0123456789abcdef0123456789")
		fetched := get(t, env, &session, "/api/error-events/"+id).json(t)
		same(t, at(fetched, "replay"), `null`)
		same(t, at(fetched, "traceSpans"), `false`)

		unlinked := failure(hexID(), "unlinked")
		unlinked["tags"] = map[string]any{"replayId": "short"}
		unlinked["contexts"] = map[string]any{"trace": map[string]any{"trace_id": strings.Repeat("0", 32)}}
		equal(t, count(t, env, "SELECT CAST(COUNT(*) AS BIGINT) FROM events WHERE id = $1 AND replay_id IS NULL AND trace_id IS NULL",
			store(t, env, target, unlinked)), 1)
	})
}

func TestSeedDemoWritesTwoAppsAndTwoIssues(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		api := project(t, env, &session, "API")
		scope := app.DemoScope{WorkspaceID: session.WorkspaceID, WebsiteProjectID: session.ProjectID, APIProjectID: api}
		// Event ids are global, and the demo ids are fixed, so a reused database may hold them already.
		exec(t, env, "DELETE FROM events WHERE id IN ('aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', 'bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb', 'cccccccccccccccccccccccccccccccc', 'dddddddddddddddddddddddddddddddd')")
		if err := errortrack.SeedDemo(context.Background(), env.App, scope); err != nil {
			t.Fatal(err)
		}
		feed := get(t, env, &session, "/api/error-issues?sort=title").json(t)
		equal(t, len(at(feed, "issues").([]any)), 2)
		equal(t, text(feed, "issues", 0, "title"), "ExampleError: payment provider timed out")
		equal(t, text(feed, "issues", 0, "appName"), "API")
		equal(t, text(feed, "issues", 0, "culprit"), "checkout::charge")
		same(t, at(feed, "issues", 0, "unhandled"), `true`)
		equal(t, text(feed, "issues", 1, "title"), "RuntimeException: disk full on volume 1")
		equal(t, text(feed, "issues", 1, "appName"), "Checkout")
		same(t, at(feed, "issues", 1, "eventCount"), `3`)
		event := get(t, env, &session, "/api/error-events/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa").json(t)
		equal(t, text(event, "breadcrumbs", 0, "timestamp"), "2026-10-21T08:00:00.000Z")
		same(t, at(event, "sdk"), `{"name":"sentry.php","version":"4.10.0"}`)
	})
}
