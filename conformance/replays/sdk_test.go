package replays

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/coollabsio/owlee/conformance/harness"
)

const browserUA = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36"

// rrweb is a full snapshot segment as rrweb records it: Meta, FullSnapshot,
// then the SDK's options breadcrumb.
func rrweb(startMs int64) []byte {
	return []byte(fmt.Sprintf(`[{"type":4,"data":{"href":"https://shop.example/cart","width":1280,"height":720},"timestamp":%d},{"type":2,"data":{"node":{"type":0,"childNodes":[{"type":1,"name":"html","publicId":"","systemId":"","id":2},{"type":2,"tagName":"html","attributes":{"lang":"en"},"childNodes":[{"type":2,"tagName":"body","attributes":{},"childNodes":[{"type":3,"textContent":"***","id":5}],"id":4}],"id":3}],"id":1},"initialOffset":{"left":0,"top":0}},"timestamp":%d},{"type":5,"timestamp":%d,"data":{"tag":"options","payload":{"shouldRecordCanvas":false,"sessionSampleRate":1,"errorSampleRate":1,"useCompressionOption":true,"blockAllMedia":true,"maskAllText":true,"maskAllInputs":true,"useCompression":true,"networkDetailHasUrls":false,"networkCaptureBodies":true,"networkRequestHasHeaders":true,"networkResponseHasHeaders":true}}}]`,
		startMs, startMs+1, startMs+2))
}

// browserReplayEnvelope is what @sentry/browser 8.x `sendReplayRequest` posts:
// a replay_event item without `length`, then the recording item whose payload
// is the `{"segment_id":N}` line followed by the zlib-deflated rrweb events.
func browserReplayEnvelope(id string, segmentID int, replayType string, start, at time.Time, payload []byte) []byte {
	startTS := float64(start.UnixMilli()) / 1000
	ts := float64(at.UnixMilli()) / 1000
	header := fmt.Sprintf(`{"event_id":"%s","sent_at":"%s","sdk":{"name":"sentry.javascript.browser","version":"8.40.0"}}`,
		id, at.UTC().Format("2006-01-02T15:04:05.000Z"))
	event := fmt.Sprintf(`{"type":"replay_event","replay_start_timestamp":%.3f,"timestamp":%.3f,"error_ids":[],"trace_ids":["4c79f60c11214eb38604f4ae0781bfb2"],"urls":["https://shop.example/cart?coupon=SPRING&session=abc"],"replay_id":"%s","segment_id":%d,"replay_type":"%s","request":{"url":"https://shop.example/cart?coupon=SPRING&session=abc","headers":{"Referer":"https://shop.example/","User-Agent":"%s"}},"event_id":"%s","environment":"production","release":"web@1.4.2","sdk":{"integrations":["InboundFilters","FunctionToString","BrowserApiErrors","Breadcrumbs","GlobalHandlers","LinkedErrors","Dedupe","HttpContext","BrowserSession","Replay"],"name":"sentry.javascript.browser","version":"8.40.0"},"user":{"id":"u-77","email":"ada@example.com","username":"ada","ip_address":"{{auto}}"},"contexts":{"replay":{"error_sample_rate":1,"session_sample_rate":1}},"platform":"javascript"}`,
		startTS, ts, id, segmentID, replayType, browserUA, id)
	rec := append([]byte(fmt.Sprintf(`{"segment_id":%d}`+"\n", segmentID)), payload...)
	var b bytes.Buffer
	b.WriteString(header + "\n")
	b.WriteString(`{"type":"replay_event"}` + "\n" + event + "\n")
	fmt.Fprintf(&b, `{"type":"replay_recording","length":%d}`+"\n", len(rec))
	b.Write(rec)
	return b.Bytes()
}

func browserIngest(r *rig, a app, body []byte, header map[string]string) *harness.Response {
	r.t.Helper()
	q := url.Values{"sentry_key": {a.Key}, "sentry_version": {"7"}, "sentry_client": {"sentry.javascript.browser/8.40.0"}}
	h := map[string]string{"Content-Type": "text/plain;charset=UTF-8", "Origin": "https://shop.example"}
	for k, v := range header {
		h[k] = v
	}
	return r.s.Anon().Send(harness.Req{Method: "POST", Path: "/api/" + a.ID + "/envelope/?" + q.Encode(), Body: body, Header: h})
}

func TestSentryBrowserReplayEnvelope(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	a := r.errorApp(true)
	id := "6f3c1a2b9d8e4f7a8b6c5d4e3f2a1b0c"
	start := time.Now().Add(-30 * time.Second).Truncate(time.Millisecond)
	at := start.Add(5 * time.Second)
	compressed := zlibBytes(t, rrweb(start.UnixMilli()))

	hit := browserIngest(r, a, browserReplayEnvelope(id, 0, "session", start, at, compressed), nil).Expect(200)
	if hit.Text() != "{}" || rateLimits(hit) != "" || hit.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("answer %q headers %v", hit.Text(), hit.Header)
	}

	// The second segment is an incremental snapshot sent with compression off.
	incremental := []byte(fmt.Sprintf(`[{"type":3,"data":{"source":2,"type":2,"id":5,"x":10,"y":20},"timestamp":%d}]`, at.Add(time.Second).UnixMilli()))
	later := at.Add(5 * time.Second)
	browserIngest(r, a, browserReplayEnvelope(id, 1, "session", start, later, incremental), nil).Expect(200).Eq("", map[string]any{})

	view := r.replay(a, id).Expect(200)
	view.Eq("id", id).
		Eq("replayType", "session").
		Eq("segments", []int{0, 1}).
		Eq("segmentCount", 2).
		Eq("bytes", len(compressed)+len(incremental)).
		Eq("hasStart", true).
		Eq("startedMs", start.UnixMilli()).
		Eq("lastMs", later.UnixMilli()).
		Eq("durationMs", later.UnixMilli()-start.UnixMilli()).
		Eq("urls", []string{"https://shop.example/cart?coupon=SPRING&session=[Filtered]"}).
		Eq("firstUrl", "https://shop.example/cart?coupon=SPRING&session=[Filtered]").
		Eq("browser", "Chrome").
		Eq("userLabel", "ada").
		Eq("release", "web@1.4.2").
		Eq("environment", "production").
		Eq("errorCount", 0).
		Eq("live", true)

	seg0 := r.editor.Get("/api/error-apps/" + a.ID + "/replays/" + id + "/segments/0").Expect(200)
	if seg0.Header.Get("Content-Encoding") != "deflate" || !bytes.Equal(seg0.Body, compressed) {
		t.Fatalf("segment 0: encoding %q, %d bytes", seg0.Header.Get("Content-Encoding"), len(seg0.Body))
	}
	seg1 := r.editor.Get("/api/error-apps/" + a.ID + "/replays/" + id + "/segments/1").Expect(200)
	if _, ok := seg1.Header["Content-Encoding"]; ok || !bytes.Equal(seg1.Body, incremental) {
		t.Fatalf("segment 1: encoding %q, body %q", seg1.Header.Get("Content-Encoding"), seg1.Body)
	}

	list := r.editor.Get("/api/error-replays?app_id=" + a.ID).Expect(200)
	list.Eq("items.0.id", id).Eq("items.0.appId", a.ID).Missing("items.1")
}

// A transport that gzips the whole envelope still carries the zlib recording inside.
func TestSentryReplayEnvelopeGzipEncoded(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	a := r.errorApp(true)
	id := "7a3c1a2b9d8e4f7a8b6c5d4e3f2a1b0d"
	start := time.Now().Add(-20 * time.Second).Truncate(time.Millisecond)
	compressed := zlibBytes(t, rrweb(start.UnixMilli()))
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	_, _ = w.Write(browserReplayEnvelope(id, 0, "session", start, start.Add(time.Second), compressed))
	_ = w.Close()
	browserIngest(r, a, gz.Bytes(), map[string]string{"Content-Encoding": "gzip"}).Expect(200).Eq("", map[string]any{})
	r.replay(a, id).Expect(200).Eq("segments", []int{0}).Eq("bytes", len(compressed))
	seg := r.editor.Get("/api/error-apps/" + a.ID + "/replays/" + id + "/segments/0").Expect(200)
	if !bytes.Equal(seg.Body, compressed) {
		t.Fatal("segment bytes differ")
	}
}

// In buffer mode the SDK flushes the replay with the error that triggered it,
// and the error carries the replay id in `contexts.replay` and `tags.replayId`.
func TestSentryBufferedReplayWithError(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	a := r.errorApp(true)
	id := "8b3c1a2b9d8e4f7a8b6c5d4e3f2a1b0e"
	eventID := "9c8a5a8ea2f94ad3a1a5c41c2b7cbe16"
	start := time.Now().Add(-40 * time.Second).Truncate(time.Millisecond)
	at := start.Add(30 * time.Second)
	errEvent := fmt.Sprintf(`{"exception":{"values":[{"type":"Error","value":"checkout failed","mechanism":{"type":"generic","handled":true}}]},"level":"error","event_id":"%s","platform":"javascript","timestamp":%.3f,"environment":"production","release":"web@1.4.2","sdk":{"name":"sentry.javascript.browser","version":"8.40.0"},"tags":{"replayId":"%s"},"contexts":{"replay":{"replay_id":"%s"}},"user":{"id":"u-77"}}`,
		eventID, float64(at.UnixMilli())/1000, id, id)
	errorEnvelope := fmt.Sprintf(`{"event_id":"%s","sent_at":"%s","sdk":{"name":"sentry.javascript.browser","version":"8.40.0"}}`+"\n"+`{"type":"event"}`+"\n%s\n",
		eventID, at.UTC().Format("2006-01-02T15:04:05.000Z"), errEvent)

	browserIngest(r, a, browserReplayEnvelope(id, 0, "buffer", start, at, zlibBytes(t, rrweb(start.UnixMilli()))), nil).Expect(200)
	browserIngest(r, a, []byte(errorEnvelope), nil).Expect(200).Eq("", map[string]any{"id": eventID})

	replay := r.replay(a, id).Expect(200).
		Eq("replayType", "buffer").
		Eq("errorCount", 1).
		Eq("errors.0.eventId", eventID)
	r.editor.Get("/api/error-events/"+eventID).Expect(200).
		Eq("replay", map[string]any{"id": id, "startedMs": start.UnixMilli()})
	r.editor.Get("/api/error-issues/"+replay.Str("errors.0.issueId")).Expect(200).Eq("replayEventCount", 1)
}
