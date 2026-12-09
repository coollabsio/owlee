package load

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	mrand "math/rand/v2"
	"strings"
	"time"
)

var (
	userAgents = []string{
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 14_5) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/128.0.0.0 Safari/537.36",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/127.0.0.0 Safari/537.36",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/128.0.0.0 Safari/537.36 Edg/128.0.0.0",
		"Mozilla/5.0 (X11; Linux x86_64; rv:130.0) Gecko/20100101 Firefox/130.0",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:129.0) Gecko/20100101 Firefox/129.0",
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 14_6) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.6 Safari/605.1.15",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 17_6 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.6 Mobile/15E148 Safari/604.1",
		"Mozilla/5.0 (iPad; CPU OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Mobile/15E148 Safari/604.1",
		"Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/128.0.0.0 Mobile Safari/537.36",
		"Mozilla/5.0 (Linux; Android 13; SM-S918B) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Mobile Safari/537.36",
		"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36",
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; rv:128.0) Gecko/20100101 Firefox/128.0",
	}
	referrers = []string{
		"", "", "https://www.google.com/", "https://www.google.com/search?q=owlee", "https://duckduckgo.com/",
		"https://news.ycombinator.com/item?id=1", "https://github.com/coollabsio", "https://www.reddit.com/r/selfhosted/",
		"https://t.co/abc", "https://www.bing.com/search?q=monitoring", "https://www.linkedin.com/feed/", "https://lobste.rs/",
		"https://www.youtube.com/watch?v=1", "https://dev.to/post", "https://mastodon.social/@a", "https://www.facebook.com/",
	}
	screens   = []string{"1920x1080", "2560x1440", "1440x900", "1366x768", "390x844", "412x915", "820x1180", "3840x2160"}
	languages = []string{"en-US", "en-GB", "de-DE", "fr-FR", "hu-HU", "es-ES", "ja-JP", "pt-BR"}
	sections  = []string{"docs", "blog", "pricing", "features", "changelog", "guides", "api", "integrations", "customers", "about"}
	utms      = []string{"", "", "", "?utm_source=newsletter&utm_medium=email&utm_campaign=launch", "?utm_source=twitter&utm_medium=social&utm_campaign=v2&utm_content=thread", "?utm_source=google&utm_medium=cpc&utm_campaign=brand&utm_term=owlee", "?ref=footer&page=2"}
	services  = []string{"api", "checkout", "auth", "billing", "search", "worker", "gateway", "notifier"}
	routes    = []string{"/users/{id}", "/orders", "/orders/{id}", "/cart", "/cart/items", "/login", "/logout", "/search", "/products", "/products/{id}", "/invoices/{id}", "/health", "/webhooks/stripe", "/teams/{id}/members", "/settings", "/reports/daily"}
	words     = strings.Fields("request user order payment invoice session token cache queue worker retry timeout connection database " +
		"query result response handler middleware router service client server config value index buffer stream batch record " +
		"account team project monitor check event issue trace span metric upload download render template parse validate")
)

// title makes the first letter a capital.
func title(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

func pick[T any](rng *mrand.Rand, list []T) T { return list[rng.IntN(len(list))] }

func sentence(rng *mrand.Rand, n int) string {
	parts := make([]string, n)
	for i := range parts {
		parts[i] = pick(rng, words)
	}
	return strings.Join(parts, " ")
}

func randomHex(rng *mrand.Rand, n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(rng.UintN(256))
	}
	return hex.EncodeToString(b)
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func gzipBytes(data []byte) []byte {
	var b bytes.Buffer
	w, _ := gzip.NewWriterLevel(&b, gzip.BestSpeed)
	_, _ = w.Write(data)
	_ = w.Close()
	return b.Bytes()
}

func zlibBytes(data []byte) []byte {
	var b bytes.Buffer
	w := zlib.NewWriter(&b)
	_, _ = w.Write(data)
	_ = w.Close()
	return b.Bytes()
}

// visitorIP is the address of visitor n, sent as X-Forwarded-For.
func visitorIP(n int) string {
	return fmt.Sprintf("203.%d.%d.%d", n>>16&0xff, n>>8&0xff, n&0xff)
}

// The placeholders an error template carries. Each event replaces them, so events of one issue
// differ in id and user without a second JSON encoding.
const (
	eventIDSlot = "EVENTIDEVENTIDEVENTIDEVENTIDEVEN"
	userIDSlot  = "USERIDSLOT"
)

// errorTemplate is the event JSON of issue k: 30 to 50 frames with context lines, 50 breadcrumbs,
// tags, request data and contexts, as a server SDK sends them.
func errorTemplate(k int) []byte {
	rng := mrand.New(mrand.NewPCG(uint64(k), 7))
	platform := []string{"node", "python", "php"}[k%3]
	ext := map[string]string{"node": "js", "python": "py", "php": "php"}[platform]
	kind := []string{"Timeout", "Validation", "Connection", "NotFound", "Permission", "Conflict", "Parse", "Quota"}[k%8]
	code := func() string { return "    " + sentence(rng, 6+rng.IntN(8)) + ";" }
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
			dir = "src/" + pick(rng, sections)
		}
		f := map[string]any{
			"filename":     fmt.Sprintf("/app/%s/%s_%d.%s", dir, pick(rng, words), (k+i)%97, ext),
			"abs_path":     fmt.Sprintf("/app/%s/%s_%d.%s", dir, pick(rng, words), (k+i)%97, ext),
			"module":       dir,
			"function":     fmt.Sprintf("%s%s", pick(rng, words), title(pick(rng, words))),
			"lineno":       10 + rng.IntN(900),
			"colno":        1 + rng.IntN(80),
			"in_app":       inApp,
			"context_line": code(),
			"pre_context":  lines(5),
			"post_context": lines(5),
		}
		if i >= count-3 {
			f["vars"] = map[string]any{"id": k, "attempt": i, "payload": sentence(rng, 12), "options": map[string]any{"retry": true, "timeout": 3000}}
		}
		frames[i] = f
	}
	// The innermost frame names the issue, so every k is its own group.
	frames[count-1].(map[string]any)["function"] = fmt.Sprintf("handle%s%d", kind, k)
	frames[count-1].(map[string]any)["filename"] = fmt.Sprintf("/app/src/handlers/%s_%d.%s", strings.ToLower(kind), k, ext)

	crumbs := make([]any, 50)
	for i := range crumbs {
		crumbs[i] = map[string]any{
			"timestamp": 1.7e9 + float64(i),
			"type":      []string{"default", "http", "query", "navigation"}[i%4],
			"category":  []string{"console", "fetch", "db.query", "navigation", "ui.click"}[i%5],
			"level":     []string{"info", "info", "warning", "debug"}[i%4],
			"message":   sentence(rng, 8+rng.IntN(10)),
			"data":      map[string]any{"url": "https://api.load.test/v1/" + pick(rng, words), "method": "GET", "status_code": 200 + i%3*100, "duration_ms": rng.IntN(900)},
		}
	}
	tags := map[string]any{"runtime": platform, "region": pick(rng, []string{"eu-central", "us-east", "ap-south"}), "tenant": fmt.Sprintf("t%d", k%40)}
	for i := 0; i < 8; i++ {
		tags[fmt.Sprintf("%s_%d", pick(rng, words), i)] = pick(rng, words)
	}
	modules := map[string]any{}
	for i := 0; i < 40; i++ {
		modules[fmt.Sprintf("%s-%s", pick(rng, words), pick(rng, words))] = fmt.Sprintf("%d.%d.%d", rng.IntN(9), rng.IntN(20), rng.IntN(30))
	}
	return mustJSON(map[string]any{
		"event_id":    eventIDSlot,
		"level":       "error",
		"platform":    platform,
		"logger":      "app." + pick(rng, words),
		"server_name": fmt.Sprintf("web-%d", k%6),
		"environment": []string{"production", "production", "staging", "development"}[k%4],
		"release":     fmt.Sprintf("load@1.%d.0", k%12),
		"transaction": "POST " + pick(rng, routes),
		"sdk":         map[string]any{"name": "sentry." + platform, "version": "8.30.0"},
		"exception": map[string]any{"values": []any{map[string]any{
			"type":       fmt.Sprintf("%sError%d", kind, k),
			"value":      fmt.Sprintf("%s failed: %s", strings.ToLower(kind), sentence(rng, 9)),
			"module":     "app.errors",
			"mechanism":  map[string]any{"type": "generic", "handled": false},
			"stacktrace": map[string]any{"frames": frames},
		}}},
		"breadcrumbs": map[string]any{"values": crumbs},
		"tags":        tags,
		"modules":     modules,
		"user":        map[string]any{"id": userIDSlot, "email": userIDSlot + "@load.test", "ip_address": "203.0.113.9"},
		"request": map[string]any{
			"method": "POST", "url": "https://api.load.test/v1/" + pick(rng, words), "query_string": "page=2&sort=created",
			"data": map[string]any{"name": sentence(rng, 3), "items": []any{1, 2, 3}, "note": sentence(rng, 25)},
			"headers": map[string]any{
				"Accept": "application/json", "Content-Type": "application/json", "User-Agent": userAgents[k%len(userAgents)],
				"X-Request-Id": randomHex(rng, 16), "Accept-Language": "en-US,en;q=0.9", "Host": "api.load.test",
				"Referer": "https://load.test/" + pick(rng, sections), "Accept-Encoding": "gzip, br",
			},
		},
		"contexts": map[string]any{
			"runtime": map[string]any{"name": platform, "version": "22.4.0"},
			"os":      map[string]any{"name": "Linux", "version": "6.8.0", "kernel_version": "6.8.0-45-generic"},
			"device":  map[string]any{"arch": "x64", "memory_size": 16_000_000_000, "processor_count": 8},
			"trace":   map[string]any{"trace_id": randomHex(rng, 16), "span_id": randomHex(rng, 8), "op": "http.server"},
		},
		"extra": map[string]any{"job": sentence(rng, 4), "attempts": k % 5, "queue": pick(rng, words), "arguments": []any{sentence(rng, 10), k}},
	})
}

// eventEnvelope is one Sentry envelope with the template's slots filled.
func eventEnvelope(template []byte, rng *mrand.Rand, users int) []byte {
	id := randomHex(rng, 16)
	event := bytes.Replace(template, []byte(eventIDSlot), []byte(id), 1)
	event = bytes.ReplaceAll(event, []byte(userIDSlot), []byte(fmt.Sprintf("u%09d", rng.IntN(users))))
	var b bytes.Buffer
	b.Grow(len(event) + 128)
	fmt.Fprintf(&b, `{"event_id":"%s","sdk":{"name":"sentry.load","version":"1.0.0"}}`+"\n", id)
	fmt.Fprintf(&b, `{"type":"event","length":%d}`+"\n", len(event))
	b.Write(event)
	b.WriteByte('\n')
	return b.Bytes()
}

// minifiedTemplate is a browser event whose frames point into the minified bundle, so the
// server resolves each frame with the uploaded source map.
func minifiedTemplate(k int, url, debugID string, columns []int) []byte {
	rng := mrand.New(mrand.NewPCG(uint64(k), 11))
	frames := make([]any, 15)
	for i := range frames {
		frames[i] = map[string]any{
			"filename": url, "abs_path": url, "function": string(rune('a' + (k+i)%26)),
			"lineno": 1, "colno": pick(rng, columns) + 1, "in_app": true,
		}
	}
	// One fixed innermost frame for each k keeps the issue count at the number of templates.
	frames[len(frames)-1].(map[string]any)["colno"] = columns[k*997%len(columns)] + 1
	return mustJSON(map[string]any{
		"event_id":    eventIDSlot,
		"platform":    "javascript",
		"level":       "error",
		"environment": "production",
		"release":     "web@3.1.0",
		"user":        map[string]any{"id": userIDSlot},
		"request":     map[string]any{"url": "https://load.test/" + pick(rng, sections), "headers": map[string]any{"User-Agent": userAgents[k%len(userAgents)]}},
		"exception": map[string]any{"values": []any{map[string]any{
			"type":       fmt.Sprintf("TypeError%d", k),
			"value":      "Cannot read properties of undefined (reading 'reduce')",
			"stacktrace": map[string]any{"frames": frames},
		}}},
		"debug_meta": map[string]any{"images": []any{map[string]any{"type": "sourcemap", "code_file": url, "debug_id": debugID}}},
	})
}

const base64Chars = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"

// vlq appends one base64 VLQ value of a source map's mappings.
func vlq(b []byte, v int) []byte {
	u := v << 1
	if v < 0 {
		u = -v<<1 | 1
	}
	for {
		digit := u & 31
		u >>= 5
		if u > 0 {
			digit |= 32
		}
		b = append(b, base64Chars[digit])
		if u == 0 {
			return b
		}
	}
}

// sourceMap builds a source map of about 9 MB for a one-line minified bundle: `sources` files with
// their content, and a mapping every 12 columns. columns lists the generated columns that have one.
func sourceMap(sources, segments int) (data []byte, columns []int) {
	rng := mrand.New(mrand.NewPCG(42, 42))
	names := make([]string, 2000)
	for i := range names {
		names[i] = fmt.Sprintf("%s%s%d", pick(rng, words), title(pick(rng, words)), i)
	}
	const linesPerSource = 300
	paths := make([]string, sources)
	contents := make([]string, sources)
	for i := range paths {
		paths[i] = fmt.Sprintf("webpack:///src/modules/%s_%03d.ts", pick(rng, words), i)
		var b strings.Builder
		for line := 0; line < linesPerSource; line++ {
			fmt.Fprintf(&b, "  const %s = %s(%s); // %s\n", pick(rng, names), pick(rng, names), pick(rng, names), sentence(rng, 3))
		}
		contents[i] = b.String()
	}
	perSource := segments / sources
	mappings := make([]byte, 0, segments*8)
	var prevCol, prevSource, prevLine, prevSrcCol, prevName int
	for i := 0; i < segments; i++ {
		col, source := i*12, min(i/perSource, sources-1)
		line, srcCol, name := i%perSource%linesPerSource, i*7%60, i%len(names)
		if i > 0 {
			mappings = append(mappings, ',')
		}
		mappings = vlq(mappings, col-prevCol)
		mappings = vlq(mappings, source-prevSource)
		mappings = vlq(mappings, line-prevLine)
		mappings = vlq(mappings, srcCol-prevSrcCol)
		mappings = vlq(mappings, name-prevName)
		prevCol, prevSource, prevLine, prevSrcCol, prevName = col, source, line, srcCol, name
		columns = append(columns, col)
	}
	return mustJSON(map[string]any{
		"version": 3, "file": "app.min.js", "sources": paths, "sourcesContent": contents,
		"names": names, "mappings": string(mappings),
	}), columns
}

// artifactBundle is the zip sentry-cli uploads: a manifest and the source map under its debug id.
func artifactBundle(sourceMap []byte, debugID string) []byte {
	manifest := mustJSON(map[string]any{
		"files": map[string]any{"files/_/_/assets/app.min.js.map": map[string]any{
			"type": "source_map", "url": "~/assets/app.min.js.map", "headers": map[string]any{"debug-id": debugID},
		}},
		"debug_id": "b0000000-0000-4000-8000-000000000002", "org": "owlee", "project": "load-web",
	})
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, e := range []struct {
		name string
		data []byte
	}{{"manifest.json", manifest}, {"files/_/_/assets/app.min.js.map", sourceMap}} {
		f, err := w.Create(e.name)
		if err != nil {
			panic(err)
		}
		_, _ = f.Write(e.data)
	}
	if err := w.Close(); err != nil {
		panic(err)
	}
	return b.Bytes()
}

func sha1Hex(data []byte) string {
	sum := sha1.Sum(data)
	return hex.EncodeToString(sum[:])
}

// multipartFile is a multipart/form-data body with one file part.
func multipartFile(field, name string, data []byte) (body []byte, contentType string) {
	const boundary = "owlee-load-boundary-51c2"
	var b bytes.Buffer
	fmt.Fprintf(&b, "--%s\r\nContent-Disposition: form-data; name=\"%s\"; filename=\"%s\"\r\nContent-Type: application/octet-stream\r\n\r\n", boundary, field, name)
	b.Write(data)
	fmt.Fprintf(&b, "\r\n--%s--\r\n", boundary)
	return b.Bytes(), "multipart/form-data; boundary=" + boundary
}

// rrwebRecording is a zlib-compressed rrweb recording: a meta event, a full snapshot of `nodes`
// elements, and incremental mutations and mouse moves.
func rrwebRecording(seed uint64, nodes int) []byte {
	rng := mrand.New(mrand.NewPCG(seed, 3))
	id := 1
	var element func(depth int) map[string]any
	element = func(depth int) map[string]any {
		id++
		node := map[string]any{
			"type": 2, "id": id, "tagName": pick(rng, []string{"div", "span", "section", "li", "a", "p", "button"}),
			"attributes": map[string]any{"class": sentence(rng, 3), "data-id": randomHex(rng, 6), "style": "display:flex;padding:" + fmt.Sprint(rng.IntN(32)) + "px"},
		}
		children := []any{}
		if depth < 6 {
			for i := 0; i < 2+rng.IntN(3) && id < nodes; i++ {
				children = append(children, element(depth+1))
			}
		}
		id++
		children = append(children, map[string]any{"type": 3, "id": id, "textContent": sentence(rng, 6+rng.IntN(12))})
		node["childNodes"] = children
		return node
	}
	body := []any{}
	for id < nodes {
		body = append(body, element(0))
	}
	events := []any{
		map[string]any{"type": 4, "timestamp": 1, "data": map[string]any{"href": "https://load.test/cart", "width": 1920, "height": 1080}},
		map[string]any{"type": 2, "timestamp": 2, "data": map[string]any{
			"node":          map[string]any{"type": 0, "id": 1, "childNodes": []any{map[string]any{"type": 2, "id": 0, "tagName": "html", "attributes": map[string]any{}, "childNodes": body}}},
			"initialOffset": map[string]any{"left": 0, "top": 0},
		}},
	}
	for i := 0; i < 400; i++ {
		positions := make([]any, 20)
		for j := range positions {
			positions[j] = map[string]any{"x": rng.IntN(1920), "y": rng.IntN(1080), "id": 1 + rng.IntN(nodes), "timeOffset": -j * 20}
		}
		events = append(events,
			map[string]any{"type": 3, "timestamp": 3 + i*2, "data": map[string]any{"source": 1, "positions": positions}},
			map[string]any{"type": 3, "timestamp": 4 + i*2, "data": map[string]any{"source": 0, "texts": []any{map[string]any{"id": 1 + rng.IntN(nodes), "value": sentence(rng, 10)}}, "attributes": []any{}, "removes": []any{}, "adds": []any{}}},
		)
	}
	return zlibBytes(mustJSON(events))
}

// replayEnvelope is one replay segment as the Sentry browser SDK sends it.
func replayEnvelope(replayID string, segment int, startS float64, recording []byte, rng *mrand.Rand) []byte {
	url := "https://load.test/" + pick(rng, sections) + "/" + pick(rng, words)
	event := mustJSON(map[string]any{
		"type": "replay_event", "replay_id": replayID, "event_id": replayID, "replay_type": "session",
		"segment_id": segment, "timestamp": startS + float64(segment)*5 + 5, "replay_start_timestamp": startS,
		"urls": []string{url}, "release": "web@3.1.0", "environment": "production",
		"user":    map[string]any{"id": fmt.Sprint(rng.IntN(5000)), "email": "ada@load.test"},
		"request": map[string]any{"url": url, "headers": map[string]any{"User-Agent": pick(rng, userAgents)}},
	})
	var b bytes.Buffer
	b.Grow(len(recording) + len(event) + 256)
	fmt.Fprintf(&b, `{"event_id":"%s"}`+"\n", replayID)
	fmt.Fprintf(&b, `{"type":"replay_event","length":%d}`+"\n%s\n", len(event), event)
	head := fmt.Sprintf(`{"segment_id":%d}`+"\n", segment)
	fmt.Fprintf(&b, `{"type":"replay_recording","length":%d}`+"\n%s", len(head)+len(recording), head)
	b.Write(recording)
	b.WriteByte('\n')
	return b.Bytes()
}

// trackerEvent is one /api/receive body of the Owlee tracker: mostly pageviews, some custom
// events with data and some web vitals.
func trackerEvent(i int, site, domain string, rng *mrand.Rand) []byte {
	path := fmt.Sprintf("/%s/%s-%d", pick(rng, sections), pick(rng, words), rng.IntN(60))
	body := map[string]any{
		"site": site, "type": "pageview", "url": "https://" + domain + path + pick(rng, utms),
		"title": title(sentence(rng, 4)), "hostname": domain,
		"screen": pick(rng, screens), "language": pick(rng, languages),
	}
	if ref := pick(rng, referrers); ref != "" {
		body["referrer"] = ref
	}
	switch {
	case i%25 == 24:
		body["type"] = "performance"
		body["vitals"] = map[string]any{"ttfb": 50 + rng.Float64()*400, "fcp": 300 + rng.Float64()*900, "lcp": 600 + rng.Float64()*2500, "cls": rng.Float64() / 4, "inp": 20 + rng.Float64()*300}
	case i%10 == 9:
		body["type"] = pick(rng, []string{"signup", "purchase", "download", "search", "share"})
		body["data"] = map[string]any{"plan": pick(rng, []string{"free", "pro", "team"}), "seats": 1 + rng.IntN(20), "value": rng.IntN(500), "source": pick(rng, words)}
	}
	return mustJSON(body)
}

// posthogBatch is one gzip /api/posthog/batch body of size events: pageviews and custom events.
func posthogBatch(token, domain string, size, visitors int, rng *mrand.Rand) []byte {
	batch := make([]any, size)
	for i := range batch {
		path := fmt.Sprintf("/app/%s/%s-%d", pick(rng, sections), pick(rng, words), rng.IntN(40))
		props := map[string]any{
			"token": token, "$lib": "web", "$lib_version": "1.200.0", "$current_url": "https://" + domain + path,
			"$pathname": path, "$host": domain, "$browser": "Chrome", "$browser_version": 128, "$os": "Mac OS X",
			"$device_type": "Desktop", "$screen_width": 1920, "$screen_height": 1080, "$referrer": pick(rng, referrers),
			"$session_id": randomHex(rng, 8), "$title": sentence(rng, 4),
		}
		name := "$pageview"
		if i%5 == 4 {
			name = pick(rng, []string{"added to cart", "checkout started", "plan changed", "invite sent"})
			props["sku"] = fmt.Sprintf("A%d", rng.IntN(300))
			props["amount"] = rng.IntN(900)
		}
		// Spread over the last 6 days, so the daily totals hold many days. PostHog accepts 7 days late.
		at := time.Now().Add(-time.Duration(rng.Int64N(int64(6 * 24 * time.Hour)))).UTC().Format(time.RFC3339)
		batch[i] = map[string]any{"event": name, "distinct_id": fmt.Sprintf("ph-%d", rng.IntN(visitors)), "properties": props, "timestamp": at}
	}
	return gzipBytes(mustJSON(map[string]any{"api_key": token, "batch": batch}))
}

// pb is a protobuf message under construction, with the fields in the order written.
type pb []byte

func (m *pb) tag(field, wire int) { *m = binary.AppendUvarint(*m, uint64(field)<<3|uint64(wire)) }

func (m *pb) varint(field int, v int64) {
	if v != 0 {
		m.tag(field, 0)
		*m = binary.AppendUvarint(*m, uint64(v))
	}
}

func (m *pb) fixed64(field int, v uint64) {
	m.tag(field, 1)
	*m = binary.LittleEndian.AppendUint64(*m, v)
}

func (m *pb) bytes(field int, b []byte) {
	m.tag(field, 2)
	*m = binary.AppendUvarint(*m, uint64(len(b)))
	*m = append(*m, b...)
}

func (m *pb) str(field int, s string) { m.bytes(field, []byte(s)) }

// attr writes one OTLP KeyValue. value is a string, int or float64.
func (m *pb) attr(field int, key string, value any) {
	var v pb
	switch x := value.(type) {
	case string:
		v.str(1, x)
	case int:
		v.tag(3, 0)
		v = binary.AppendUvarint(v, uint64(int64(x)))
	case float64:
		v.fixed64(4, math.Float64bits(x))
	default:
		panic(fmt.Sprintf("unsupported attribute value %T", value))
	}
	var kv pb
	kv.str(1, key)
	kv.bytes(2, v)
	m.bytes(field, kv)
}

func otlpResource(service string, host int) pb {
	var resource pb
	resource.attr(1, "service.name", service)
	resource.attr(1, "service.version", "1.42.0")
	resource.attr(1, "deployment.environment.name", "production")
	resource.attr(1, "host.name", fmt.Sprintf("%s-%d", service, host))
	resource.attr(1, "telemetry.sdk.language", "go")
	return resource
}

func randomBytes(rng *mrand.Rand, n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(rng.UintN(256))
	}
	return b
}

// spreadMS is the window the log records and spans are spread over, ending now.
const spreadMS = 3 * 3600 * 1000

// otlpLogs is one ExportLogsServiceRequest of size records for one service.
func otlpLogs(batch, size int, nowMS int64, rng *mrand.Rand) []byte {
	service := services[batch%len(services)]
	var scopeLogs pb
	var scope pb
	scope.str(1, "app.logger")
	scope.str(2, "1.0.0")
	scopeLogs.bytes(1, scope)
	for i := 0; i < size; i++ {
		severity, text := 9, "INFO"
		switch roll := rng.IntN(100); {
		case roll < 3:
			severity, text = 17, "ERROR"
		case roll < 10:
			severity, text = 13, "WARN"
		case roll < 25:
			severity, text = 5, "DEBUG"
		}
		route, status := pick(rng, routes), pick(rng, []int{200, 200, 200, 201, 204, 302, 400, 404, 500})
		var rec pb
		rec.fixed64(1, uint64(nowMS-rng.Int64N(spreadMS))*1_000_000)
		rec.varint(2, int64(severity))
		rec.str(3, text)
		var body pb
		body.str(1, fmt.Sprintf("%s %s finished with %d in %dms: %s", pick(rng, []string{"GET", "POST", "PUT", "DELETE"}), route, status, rng.IntN(2000), sentence(rng, 8+rng.IntN(14))))
		rec.bytes(5, body)
		rec.attr(6, "http.request.method", "GET")
		rec.attr(6, "http.route", route)
		rec.attr(6, "http.response.status_code", status)
		rec.attr(6, "user.id", fmt.Sprintf("u%d", rng.IntN(20000)))
		rec.attr(6, "duration_ms", rng.Float64()*2000)
		rec.attr(6, "request.id", randomHex(rng, 8))
		rec.attr(6, "thread", rng.IntN(64))
		if i%5 == 0 {
			rec.bytes(9, randomBytes(rng, 16))
			rec.bytes(10, randomBytes(rng, 8))
		}
		scopeLogs.bytes(2, rec)
	}
	var resourceLogs pb
	resourceLogs.bytes(1, otlpResource(service, batch%4))
	resourceLogs.bytes(2, scopeLogs)
	var req pb
	req.bytes(1, resourceLogs)
	return req
}

const spansPerTrace = 10

// otlpSpans is one ExportTraceServiceRequest of traces*spansPerTrace spans for one service: each
// trace is a server span with database, HTTP client and internal children.
func otlpSpans(batch, traces int, nowMS int64, rng *mrand.Rand) []byte {
	service := services[batch%len(services)]
	var scopeSpans pb
	span := func(trace, id, parent []byte, name string, kind int, startNS, durationNS uint64, failed bool, attrs func(m *pb)) {
		var m pb
		m.bytes(1, trace)
		m.bytes(2, id)
		if parent != nil {
			m.bytes(4, parent)
		}
		m.str(5, name)
		m.varint(6, int64(kind))
		m.fixed64(7, startNS)
		m.fixed64(8, startNS+durationNS)
		attrs(&m)
		if failed {
			var status pb
			status.str(2, "upstream answered 500")
			status.varint(3, 2)
			m.bytes(15, status)
		}
		scopeSpans.bytes(2, m)
	}
	for t := 0; t < traces; t++ {
		trace, root := randomBytes(rng, 16), randomBytes(rng, 8)
		start := uint64(nowMS-rng.Int64N(spreadMS)) * 1_000_000
		total := uint64(1+rng.IntN(800)) * 1_000_000
		failed := rng.IntN(20) == 0
		method, route := pick(rng, []string{"GET", "POST", "PUT"}), pick(rng, routes)
		status := 200
		if failed {
			status = 500
		}
		span(trace, root, nil, method+" "+route, 2, start, total, failed, func(m *pb) {
			m.attr(9, "http.request.method", method)
			m.attr(9, "http.route", route)
			m.attr(9, "http.response.status_code", status)
			m.attr(9, "url.path", strings.ReplaceAll(route, "{id}", fmt.Sprint(rng.IntN(100000))))
			m.attr(9, "user_agent.original", pick(rng, userAgents))
			m.attr(9, "client.address", visitorIP(rng.IntN(60000)))
		})
		parent := root
		for c := 1; c < spansPerTrace; c++ {
			id := randomBytes(rng, 8)
			offset, duration := total*uint64(c)/spansPerTrace, total/spansPerTrace/2+1
			switch c % 3 {
			case 0:
				span(trace, id, parent, "SELECT "+pick(rng, words), 3, start+offset, duration, false, func(m *pb) {
					m.attr(9, "db.system.name", "postgresql")
					m.attr(9, "db.query.text", "SELECT * FROM "+pick(rng, words)+" WHERE id = $1 AND "+pick(rng, words)+" > $2 ORDER BY created_at DESC LIMIT 50")
					m.attr(9, "db.namespace", "app")
				})
			case 1:
				span(trace, id, parent, "GET", 3, start+offset, duration, failed && c == 1, func(m *pb) {
					m.attr(9, "http.request.method", "GET")
					m.attr(9, "url.full", "https://"+pick(rng, services)+".internal/v1/"+pick(rng, words))
					m.attr(9, "http.response.status_code", status)
					m.attr(9, "server.address", pick(rng, services)+".internal")
				})
			default:
				span(trace, id, parent, pick(rng, words)+"."+pick(rng, words), 1, start+offset, duration, false, func(m *pb) {
					m.attr(9, "code.function.name", pick(rng, words))
					m.attr(9, "items", rng.IntN(500))
				})
				parent = id
			}
		}
	}
	var resourceSpans pb
	resourceSpans.bytes(1, otlpResource(service, batch%4))
	resourceSpans.bytes(2, scopeSpans)
	var req pb
	req.bytes(1, resourceSpans)
	return req
}
