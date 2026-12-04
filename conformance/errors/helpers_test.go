package errors

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/coollabsio/owlee/conformance/harness"
)

// start boots a server whose error buckets fit the larger tests. The Rust
// suite sets the same two bursts in `fast_ingest`.
func start(t *testing.T) *harness.Server {
	t.Helper()
	// hook: env the feed test ingests 203 events from one address in one burst
	return harness.Start(t,
		harness.Env("OWLEE_ERROR_RATE_IP_BURST", "1000"),
		harness.Env("OWLEE_ERROR_RATE_PROJECT_BURST", "1000"))
}

// hexID is a 32-character id that sorts by creation time, like the Rust
// suite's UUIDv7 ids.
func hexID() string {
	b := make([]byte, 10)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%012x", time.Now().UnixMilli()) + hex.EncodeToString(b)
}

func sample() map[string]any {
	return map[string]any{
		"event_id":    "11111111111111111111111111111111",
		"level":       "error",
		"platform":    "php",
		"environment": "production",
		"release":     "php@1",
		"sdk":         map[string]any{"name": "sentry.php", "version": "4.10.0"},
		"exception": map[string]any{
			"values": []any{map[string]any{
				"type":  "RuntimeException",
				"value": "disk full on volume 3",
				"stacktrace": map[string]any{
					"frames": []any{map[string]any{
						"filename":     "/app/src/Store.php",
						"function":     "save",
						"lineno":       42,
						"in_app":       true,
						"context_line": "throw new RuntimeException('disk full');",
						"pre_context":  []any{"$ok = true;"},
						"post_context": []any{"}"},
					}},
				},
			}},
		},
		"tags":     map[string]any{"runtime": "php"},
		"contexts": map[string]any{"runtime": map[string]any{"name": "php", "version": "8.3"}},
		"user":     map[string]any{"id": "9"},
		"request":  map[string]any{"method": "POST", "url": "http://app/pay"},
	}
}

func setValue(event map[string]any, value string) {
	event["exception"].(map[string]any)["values"].([]any)[0].(map[string]any)["value"] = value
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// envelope wraps an event the way `envelope` in errors.rs does: an empty
// header, the event, then a session and a client report the server ignores.
func envelope(eventJSON string) []byte {
	var b bytes.Buffer
	b.WriteString("{}\n")
	fmt.Fprintf(&b, `{"type":"event","length":%d}`+"\n", len(eventJSON))
	b.WriteString(eventJSON + "\n")
	b.WriteString(`{"type":"session"}` + "\n")
	b.WriteString(`{"sid":"s1","status":"ok"}` + "\n")
	b.WriteString(`{"type":"client_report","length":2}` + "\n")
	b.WriteString("{}\n")
	return b.Bytes()
}

func gzipBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	_, _ = w.Write(data)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// rawDeflate is RFC 1951, what flate2's DeflateEncoder writes.
func rawDeflate(t *testing.T, data []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	w, _ := flate.NewWriter(&b, flate.DefaultCompression)
	_, _ = w.Write(data)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

type errorApp struct {
	ID, Key, Slug, DSN string
	View               *harness.Response
}

func createApp(t *testing.T, c *harness.Client, name string) errorApp {
	t.Helper()
	r := c.Post("/api/error-apps", map[string]any{"name": name, "platform": "php", "project_id": c.Project}).Expect(200)
	return errorApp{ID: r.Str("id"), Key: r.Str("publicKey"), Slug: r.Str("slug"), DSN: r.Str("dsn"), View: r}
}

func auth(key string) string { return "Sentry sentry_key=" + key + ", sentry_version=7" }

func store(t *testing.T, s *harness.Server, app errorApp, event map[string]any) *harness.Response {
	t.Helper()
	return s.Anon().Send(harness.Req{
		Method: "POST",
		Path:   "/api/" + app.ID + "/store/",
		Body:   mustJSON(t, event),
		Header: map[string]string{"Content-Type": "application/json", "X-Sentry-Auth": auth(app.Key)},
	}).Expect(200)
}

func firstIssue(t *testing.T, c *harness.Client, appID string) *harness.Response {
	t.Helper()
	return c.Get("/api/error-issues?app_id=" + appID).Expect(200)
}

// walk follows nextCursor from the first page to the last and returns the ids.
func walk(t *testing.T, c *harness.Client, uri, list string) []string {
	t.Helper()
	var ids []string
	cursor := ""
	for {
		page := c.Get(uri + "&cursor=" + cursor).Expect(200)
		n := page.Len(list)
		for i := 0; i < n; i++ {
			ids = append(ids, page.Str(fmt.Sprintf("%s.%d.id", list, i)))
		}
		next, ok := page.At("nextCursor").(string)
		if !ok {
			return ids
		}
		if n == 0 {
			t.Fatalf("%s: empty page with a next cursor", uri)
		}
		cursor = next
	}
}

func eqStrings(t *testing.T, got, want []string, why string) {
	t.Helper()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("%s:\n got %v\nwant %v", why, got, want)
	}
}
