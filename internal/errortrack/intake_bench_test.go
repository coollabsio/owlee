package errortrack

import (
	"bytes"
	"encoding/json"
	"fmt"
	mrand "math/rand/v2"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/internal/scrub"
)

var benchWords = strings.Fields("request user order payment invoice session token cache queue worker retry timeout connection database " +
	"query result response handler middleware router service client server config value index buffer stream batch record " +
	"account team project monitor check event issue trace span metric upload download render template parse validate")

// benchEvent is an event of the shape the load test sends (`errorTemplate` in
// conformance/load): 30 to 50 frames with context lines, 50 breadcrumbs, tags,
// modules, request data and contexts, about 45 KB.
func benchEvent(k int) []byte {
	rng := mrand.New(mrand.NewPCG(uint64(k), 7))
	pick := func(list []string) string { return list[rng.IntN(len(list))] }
	sentence := func(n int) string {
		parts := make([]string, n)
		for i := range parts {
			parts[i] = pick(benchWords)
		}
		return strings.Join(parts, " ")
	}
	code := func() string { return "    " + sentence(6+rng.IntN(8)) + ";" }
	lines := func(n int) []any {
		out := make([]any, n)
		for i := range out {
			out[i] = code()
		}
		return out
	}
	count := 30 + k%21
	frames := make([]any, count)
	for i := range frames {
		inApp := i >= count/2
		dir := "node_modules/framework/lib"
		if inApp {
			dir = "src/" + pick([]string{"docs", "blog", "pricing", "features", "api"})
		}
		frame := map[string]any{
			"filename":     fmt.Sprintf("/app/%s/%s_%d.js", dir, pick(benchWords), (k+i)%97),
			"abs_path":     fmt.Sprintf("/app/%s/%s_%d.js", dir, pick(benchWords), (k+i)%97),
			"module":       dir,
			"function":     pick(benchWords) + "Of" + pick(benchWords),
			"lineno":       10 + rng.IntN(900),
			"colno":        1 + rng.IntN(80),
			"in_app":       inApp,
			"context_line": code(),
			"pre_context":  lines(5),
			"post_context": lines(5),
		}
		if i >= count-3 {
			frame["vars"] = map[string]any{"id": k, "attempt": i, "payload": sentence(12), "options": map[string]any{"retry": true, "timeout": 3000}}
		}
		frames[i] = frame
	}
	crumbs := make([]any, 50)
	for i := range crumbs {
		crumbs[i] = map[string]any{
			"timestamp": 1.7e9 + float64(i),
			"type":      []string{"default", "http", "query", "navigation"}[i%4],
			"category":  []string{"console", "fetch", "db.query", "navigation", "ui.click"}[i%5],
			"level":     []string{"info", "info", "warning", "debug"}[i%4],
			"message":   sentence(8 + rng.IntN(10)),
			"data":      map[string]any{"url": "https://api.load.test/v1/" + pick(benchWords), "method": "GET", "status_code": 200 + i%3*100, "duration_ms": rng.IntN(900)},
		}
	}
	tags := map[string]any{"runtime": "node", "region": "eu-central", "tenant": fmt.Sprintf("t%d", k%40)}
	for i := 0; i < 8; i++ {
		tags[fmt.Sprintf("%s_%d", pick(benchWords), i)] = pick(benchWords)
	}
	modules := map[string]any{}
	for i := 0; i < 40; i++ {
		modules[pick(benchWords)+"-"+pick(benchWords)] = fmt.Sprintf("%d.%d.%d", rng.IntN(9), rng.IntN(20), rng.IntN(30))
	}
	encoded, err := json.Marshal(map[string]any{
		"event_id":    fmt.Sprintf("%032x", k+1),
		"level":       "error",
		"platform":    "node",
		"logger":      "app." + pick(benchWords),
		"server_name": fmt.Sprintf("web-%d", k%6),
		"environment": "production",
		"release":     fmt.Sprintf("load@1.%d.0", k%12),
		"transaction": "POST /orders/{id}",
		"sdk":         map[string]any{"name": "sentry.node", "version": "8.30.0"},
		"exception": map[string]any{"values": []any{map[string]any{
			"type":       fmt.Sprintf("TimeoutError%d", k),
			"value":      "timeout failed: " + sentence(9),
			"module":     "app.errors",
			"mechanism":  map[string]any{"type": "generic", "handled": false},
			"stacktrace": map[string]any{"frames": frames},
		}}},
		"breadcrumbs": map[string]any{"values": crumbs},
		"tags":        tags,
		"modules":     modules,
		"user":        map[string]any{"id": "u000000042", "email": "u000000042@load.test", "ip_address": "203.0.113.9"},
		"request": map[string]any{
			"method": "POST", "url": "https://api.load.test/v1/" + pick(benchWords), "query_string": "page=2&sort=created",
			"data": map[string]any{"name": sentence(3), "items": []any{1, 2, 3}, "note": sentence(25)},
			"headers": map[string]any{
				"Accept": "application/json", "Content-Type": "application/json",
				"User-Agent":   "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36",
				"X-Request-Id": "5f3c9a1d2b4e6f708192a3b4c5d6e7f8", "Accept-Language": "en-US,en;q=0.9", "Host": "api.load.test",
				"Referer": "https://load.test/docs", "Accept-Encoding": "gzip, br",
			},
		},
		"contexts": map[string]any{
			"runtime": map[string]any{"name": "node", "version": "22.4.0"},
			"os":      map[string]any{"name": "Linux", "version": "6.8.0", "kernel_version": "6.8.0-45-generic"},
			"device":  map[string]any{"arch": "x64", "memory_size": 16_000_000_000, "processor_count": 8},
			"trace":   map[string]any{"trace_id": "5f3c9a1d2b4e6f708192a3b4c5d6e7f8", "span_id": "0192a3b4c5d6e7f8", "op": "http.server"},
		},
		"extra": map[string]any{"job": sentence(4), "attempts": k % 5, "queue": pick(benchWords), "arguments": []any{sentence(10), k}},
	})
	if err != nil {
		panic(err)
	}
	return encoded
}

func benchEnvelope(event []byte) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, `{"event_id":"%032x","sdk":{"name":"sentry.load","version":"1.0.0"}}`+"\n", 1)
	fmt.Fprintf(&b, `{"type":"event","length":%d}`+"\n", len(event))
	b.Write(event)
	b.WriteByte('\n')
	return b.Bytes()
}

var benchSink int

// BenchmarkIntakeStages times each step an event takes between the request
// body and the bytes of `events.payload`, on its own.
func BenchmarkIntakeStages(b *testing.B) {
	event := benchEvent(7)
	b.Run("decodeValue", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(event)))
		for b.Loop() {
			if _, err := decodeValue(event); err != nil {
				b.Fatal(err)
			}
		}
	})
	fresh := func(b *testing.B) map[string]any {
		value, err := decodeValue(event)
		if err != nil {
			b.Fatal(err)
		}
		return value.(map[string]any)
	}
	b.Run("normalizeEvent", func(b *testing.B) {
		raw := fresh(b)
		b.ReportAllocs()
		for b.Loop() {
			benchSink += len(normalizeEvent(raw).Title)
		}
	})
	b.Run("cloneValue", func(b *testing.B) {
		raw := fresh(b)
		b.ReportAllocs()
		for b.Loop() {
			benchSink += len(cloneValue(raw).(map[string]any))
		}
	})
	// Scrub and limit change the value in place, and a second pass over the
	// result does the same work as the first: the event holds no secret, and
	// nothing in it is over a limit.
	b.Run("scrub.RawEvent", func(b *testing.B) {
		raw := fresh(b)
		b.ReportAllocs()
		for b.Loop() {
			scrub.RawEvent(raw)
		}
	})
	b.Run("limitRawEvent", func(b *testing.B) {
		raw := fresh(b)
		b.ReportAllocs()
		for b.Loop() {
			limitRawEvent(raw)
		}
	})
	b.Run("marshalValue", func(b *testing.B) {
		raw := fresh(b)
		b.ReportAllocs()
		for b.Loop() {
			benchSink += len(marshalValue(raw))
		}
	})
}

// BenchmarkIntakeEnvelope is the whole path of one envelope without the
// database: the envelope, the event, its normal form, and the stored payload.
func BenchmarkIntakeEnvelope(b *testing.B) {
	body := benchEnvelope(benchEvent(7))
	b.ReportAllocs()
	b.SetBytes(int64(len(body)))
	stored := 0
	for b.Loop() {
		parsed, err := parseEnvelope(body)
		if err != nil || len(parsed.items) != 1 {
			b.Fatal("envelope", err)
		}
		payload, err := decodeValue(parsed.items[0].payload)
		if err != nil {
			b.Fatal(err)
		}
		event := normalizeEvent(payload)
		stored = len(storedPayload(event.Raw))
		benchSink += stored
	}
	if stored < 30_000 {
		b.Fatalf("stored payload is %d bytes", stored)
	}
}

// BenchmarkIntakeStore is the same for the body of the store route.
func BenchmarkIntakeStore(b *testing.B) {
	body := benchEvent(7)
	b.ReportAllocs()
	b.SetBytes(int64(len(body)))
	for b.Loop() {
		payload, err := decodeValue(body)
		if err != nil {
			b.Fatal(err)
		}
		benchSink += len(storedPayload(normalizeEvent(payload).Raw))
	}
}
