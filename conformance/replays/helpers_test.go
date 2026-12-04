package replays

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coollabsio/owlee/conformance/harness"
)

var recording = []byte(`[{"type":4,"data":{"href":"https://shop.example/"},"timestamp":1}]`)

func replayID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func zlibBytes(t testing.TB, data []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zlib.NewWriter(&b)
	_, _ = w.Write(data)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

type segment struct {
	replayID   string
	segmentID  int
	replayType string
	timestamp  float64
	recording  []byte
	url        string
}

func newSegment(t testing.TB, id string, n int) *segment {
	return &segment{
		replayID:   id,
		segmentID:  n,
		replayType: "session",
		timestamp:  float64(time.Now().Unix()),
		recording:  zlibBytes(t, recording),
		url:        "https://shop.example/cart?token=secret",
	}
}

func (s *segment) replayEvent() map[string]any {
	return map[string]any{
		"type":                   "replay_event",
		"replay_id":              s.replayID,
		"event_id":               s.replayID,
		"replay_type":            s.replayType,
		"segment_id":             s.segmentID,
		"timestamp":              s.timestamp,
		"replay_start_timestamp": s.timestamp - 1,
		"urls":                   []string{s.url},
		"release":                "shop@2.0",
		"environment":            "production",
		"user":                   map[string]any{"id": "42", "email": "ada@example.com", "ip_address": "203.0.113.9"},
		"request": map[string]any{"url": s.url, "headers": map[string]any{
			"User-Agent": "Mozilla/5.0 (X11; Linux x86_64; rv:130.0) Gecko/20100101 Firefox/130.0",
		}},
	}
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// envelope carries the segment's two items, and an error event when given.
func envelope(s *segment, event map[string]any) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, `{"event_id":"%s"}`+"\n", s.replayID)
	if event != nil {
		e := mustJSON(event)
		fmt.Fprintf(&b, `{"type":"event","length":%d}`+"\n%s\n", len(e), e)
	}
	re := mustJSON(s.replayEvent())
	fmt.Fprintf(&b, `{"type":"replay_event","length":%d}`+"\n%s\n", len(re), re)
	rec := append([]byte(fmt.Sprintf(`{"segment_id":%d}`+"\n", s.segmentID)), s.recording...)
	fmt.Fprintf(&b, `{"type":"replay_recording","length":%d}`+"\n", len(rec))
	b.Write(rec)
	b.WriteByte('\n')
	return b.Bytes()
}

func eventOnly(event map[string]any) []byte {
	return []byte("{}\n{\"type\":\"event\"}\n" + mustJSON(event) + "\n")
}

func errorEvent(replay string) map[string]any {
	return map[string]any{
		"event_id":  replayID(),
		"level":     "error",
		"platform":  "javascript",
		"tags":      map[string]any{"replayId": replay},
		"exception": map[string]any{"values": []any{map[string]any{"type": "TypeError", "value": "cart is undefined " + replay}}},
	}
}

type rig struct {
	t      *testing.T
	s      *harness.Server
	editor *harness.Client
}

func newRig(t *testing.T, opts ...harness.Option) *rig {
	t.Helper()
	s := harness.Start(t, opts...)
	return &rig{t: t, s: s, editor: s.Editor()}
}

type app struct{ ID, Key string }

func (r *rig) errorApp(replays bool) app {
	r.t.Helper()
	created := r.editor.Post("/api/error-apps", map[string]any{"name": "Shop", "platform": "javascript", "project_id": r.editor.Project}).Expect(200)
	created.Eq("replays", map[string]any{"enabled": false, "dailyBytes": 536870912, "hourlyLimit": 1000, "todayBytes": 0, "hourReplays": 0, "totalBytes": 0})
	a := app{ID: created.Str("id"), Key: created.Str("publicKey")}
	if replays {
		r.settings(a, map[string]any{"enabled": true, "dailyBytes": 536870912, "hourlyLimit": 1000}).Expect(200)
	}
	return a
}

func (r *rig) settings(a app, body map[string]any) *harness.Response {
	r.t.Helper()
	hit := r.editor.Put("/api/error-apps/"+a.ID+"/replays-settings", body)
	if hit.Status == 200 {
		hit.Eq("id", a.ID)
	}
	return hit
}

func (r *rig) ingest(a app, body []byte) *harness.Response {
	r.t.Helper()
	return r.s.Anon().Send(harness.Req{
		Method: "POST",
		Path:   "/api/" + a.ID + "/envelope/?sentry_key=" + a.Key,
		Body:   body,
		Header: map[string]string{"Content-Type": "application/x-sentry-envelope"},
	})
}

func (r *rig) replay(a app, id string) *harness.Response {
	r.t.Helper()
	return r.editor.Get("/api/error-apps/" + a.ID + "/replays/" + id)
}

func (r *rig) count(query string, a app) int64 {
	r.t.Helper()
	var n int64
	if err := r.s.DB().QueryRow(query, a.ID).Scan(&n); err != nil {
		r.t.Fatal(err)
	}
	return n
}

// usage reads the cap counters, which no route exposes per day and hour.
func (r *rig) usage(a app) (int64, int64) {
	r.t.Helper()
	// hook: sql the per-day bytes and per-hour replay counters have no route
	bytes := r.count("SELECT CAST(COALESCE(SUM(bytes), 0) AS BIGINT) FROM replay_daily_usage WHERE app_id = $1", a)
	replays := r.count("SELECT CAST(COALESCE(SUM(replays), 0) AS BIGINT) FROM replay_hourly_usage WHERE app_id = $1", a)
	return bytes, replays
}

func (r *rig) intakeDrop(a app) any {
	r.t.Helper()
	return r.editor.Get("/api/error-apps/" + a.ID).Expect(200).At("intake.last_drop.reason")
}

func rateLimits(h *harness.Response) string { return h.Header.Get("X-Sentry-Rate-Limits") }

// postOversized sends a body the server refuses from Content-Length alone. The
// server answers and closes before the upload ends, which net/http's client
// reports as a broken pipe, so this writes the request on a raw connection and
// reads the answer whatever happens to the upload.
func postOversized(t testing.TB, s *harness.Server, path string, size int) int {
	t.Helper()
	conn, err := net.Dial("tcp", strings.TrimPrefix(s.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: %s\r\nContent-Type: application/x-sentry-envelope\r\nContent-Length: %d\r\n\r\n",
		path, strings.TrimPrefix(s.URL, "http://"), size)
	go func() { _, _ = conn.Write(bytes.Repeat([]byte(" "), size)) }()
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func eqStrings(t *testing.T, got, want []string, why string) {
	t.Helper()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("%s:\n got %v\nwant %v", why, got, want)
	}
}
