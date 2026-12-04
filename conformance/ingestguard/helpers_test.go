package ingestguard

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coollabsio/owlee/conformance/harness"
)

const browser = "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_5) AppleWebKit/537.36 Chrome/128.0.0.0 Safari/537.36"

func siteHost() string { return "d" + harness.RandomHex(6) + ".example" }

func eventID() string { return harness.RandomHex(16) }

func event(id, message string) map[string]any {
	return map[string]any{
		"event_id": id,
		"level":    "error",
		"platform": "javascript",
		"exception": map[string]any{
			"values": []any{map[string]any{
				"type":  "Error",
				"value": message,
				"stacktrace": map[string]any{"frames": []any{
					map[string]any{"filename": "app.js", "function": "main", "in_app": true},
				}},
			}},
		},
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func envelope(eventJSON string) []byte {
	return []byte(fmt.Sprintf("{}\n{\"type\":\"event\",\"length\":%d}\n%s", len(eventJSON), eventJSON))
}

func errorApp(c *harness.Client) (id, key string) {
	r := c.Post("/api/error-apps", map[string]any{"name": "Checkout", "platform": "javascript", "project_id": c.Project}).Expect(200)
	return r.Str("id"), r.Str("publicKey")
}

func postEvent(c *harness.Client, id, key string, body []byte) *harness.Response {
	return c.S.Anon().Send(harness.Req{
		Method: "POST",
		Path:   "/api/" + id + "/envelope/?sentry_key=" + key,
		Body:   body,
		Header: map[string]string{
			"content-type":  "application/x-sentry-envelope",
			"x-sentry-auth": "Sentry sentry_key=" + key + ", sentry_version=7",
		},
	})
}

// postFrom sends with the key in the auth header only, plus extra headers.
func postFrom(s *harness.Server, id, key string, body []byte, extra map[string]string) *harness.Response {
	header := map[string]string{
		"content-type":  "application/x-sentry-envelope",
		"x-sentry-auth": "Sentry sentry_key=" + key + ", sentry_version=7",
	}
	for k, v := range extra {
		header[k] = v
	}
	return s.Anon().Send(harness.Req{Method: "POST", Path: "/api/" + id + "/envelope/", Body: body, Header: header})
}

func putProtection(c *harness.Client, id string, body map[string]any) *harness.Response {
	return c.Put("/api/error-apps/"+id+"/protection", body)
}

func createSite(c *harness.Client, domain string) *harness.Response {
	return c.Post("/api/sites", map[string]any{"name": "Docs", "domain": domain, "project_id": c.Project}).Expect(201)
}

func receiveBody(s *harness.Server, body any, origin string) *harness.Response {
	var raw string
	switch b := body.(type) {
	case string:
		raw = b
	default:
		data, _ := json.Marshal(b)
		raw = string(data)
	}
	return s.Anon().Send(harness.Req{
		Method: "POST",
		Path:   "/api/receive",
		Body:   raw,
		Header: map[string]string{"content-type": "application/json", "origin": origin, "user-agent": browser},
	})
}

func receive(s *harness.Server, publicID, origin string) *harness.Response {
	return receiveBody(s, map[string]any{"site": publicID, "type": "pageview", "url": origin + "/"}, origin)
}

// count runs a "SELECT COUNT(*) ... $1" query.
func count(t *testing.T, s *harness.Server, query, id string) int {
	t.Helper()
	var n int
	if err := s.DB().QueryRow(query, id).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

func storedEvents(t *testing.T, s *harness.Server, id string) int {
	t.Helper()
	// hook: sql stored rows have no HTTP count that excludes the rollups
	return count(t, s, "SELECT COUNT(*) FROM events WHERE app_id = $1", id)
}

func usedToday(t *testing.T, s *harness.Server, id string) int {
	t.Helper()
	// hook: sql the daily usage counter is read straight from ingest_usage, as in Rust
	return count(t, s, "SELECT CAST(COALESCE(SUM(count), 0) AS BIGINT) FROM ingest_usage WHERE kind = 'error' AND subject_id = $1", id)
}

func intakeOf(c *harness.Client, id string) *harness.Response {
	return c.Get("/api/error-apps/" + id).Expect(200)
}

func header(r *harness.Response, name string) string { return r.Header.Get(name) }

// rerunRetention restarts the server so the scheduler runs retention on its
// first tick, then waits until done reports true.
func rerunRetention(t *testing.T, s *harness.Server, done func() bool) {
	t.Helper()
	s.Stop()
	// hook: sql the stopped process still holds the 30s scheduler lease; the new process has a new owner id
	s.Exec("DELETE FROM scheduler_lock")
	s.Restart()
	// hook: wait the scheduler prunes on its first tick after start, about a second in
	deadline := time.Now().Add(15 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatal("retention did not run within 15s")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func endsWith(t *testing.T, got, suffix string) {
	t.Helper()
	if !strings.HasSuffix(got, suffix) {
		t.Fatalf("%q does not end with %q", got, suffix)
	}
}

func contains(t *testing.T, got, part string) {
	t.Helper()
	if !strings.Contains(got, part) {
		t.Fatalf("%q does not contain %q", got, part)
	}
}

// endlessPost sends a chunked body that never ends and returns the status the
// server answers with. It writes and reads on a raw connection, because the
// server closes mid-body and net/http can report that write error instead of
// the answer that arrived first.
func endlessPost(t *testing.T, s *harness.Server, path string, header map[string]string) int {
	t.Helper()
	conn, err := net.Dial("tcp", s.URL[len("http://"):])
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	head := "POST " + path + " HTTP/1.1\r\nHost: " + s.URL[len("http://"):] + "\r\nTransfer-Encoding: chunked\r\n"
	for k, v := range header {
		head += k + ": " + v + "\r\n"
	}
	go func() {
		if _, err := conn.Write([]byte(head + "\r\n")); err != nil {
			return
		}
		chunk := []byte("400\r\n" + strings.Repeat(" ", 1024) + "\r\n")
		for {
			if _, err := conn.Write(chunk); err != nil {
				return
			}
		}
	}()
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("endless body must be cut off at the limit: %v", err)
	}
	resp.Body.Close()
	return resp.StatusCode
}
