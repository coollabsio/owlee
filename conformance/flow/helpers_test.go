package flow

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coollabsio/owlee/conformance/harness"
)

// captured is one request a mock server received.
type captured struct {
	Method string
	Path   string
	Header http.Header
	Body   string
}

// recorder is a mock HTTP endpoint that answers every request with status
// and body, and hands each request to the test.
type recorder struct {
	*httptest.Server
	got chan captured
}

func newRecorder(t *testing.T, status int, body string) *recorder {
	t.Helper()
	r := &recorder{got: make(chan captured, 64)}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		data, _ := io.ReadAll(req.Body)
		r.got <- captured{Method: req.Method, Path: req.URL.Path, Header: req.Header.Clone(), Body: string(data)}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(r.Close)
	return r
}

// host is the server's "127.0.0.1:port" address.
func (r *recorder) host() string { return strings.TrimPrefix(r.URL, "http://") }

func (r *recorder) next(t *testing.T) captured {
	t.Helper()
	select {
	case c := <-r.got:
		return c
	case <-time.After(5 * time.Second):
		t.Fatal("the mock server received no request")
		return captured{}
	}
}

// healthServer answers "ok" on /health, like the Rust tests' local_health.
func healthServer(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/health" {
			http.NotFound(w, req)
			return
		}
		_, _ = io.WriteString(w, "ok")
	}))
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://")
}

func create(t *testing.T, c *harness.Client, path string, body any) string {
	t.Helper()
	r := c.Post(path, body)
	if r.Status < 200 || r.Status > 299 {
		t.Fatalf("POST %s: status %d\n%s", path, r.Status, r.Text())
	}
	return r.Str("id")
}

func hook(name, url string) map[string]any {
	return map[string]any{
		"name": name, "provider": "webhook", "monitor_ids": []any{},
		"config": map[string]any{"url": url},
	}
}

// strs collects the string at key of every element of the array at path.
func strs(t *testing.T, r *harness.Response, path, key string) []string {
	t.Helper()
	items, ok := r.At(path).([]any)
	if !ok {
		t.Fatalf("%q is %s, not an array", path, harness.Show(r.At(path)))
	}
	out := []string{}
	for _, item := range items {
		s, _ := harness.At(item, key).(string)
		out = append(out, s)
	}
	return out
}

func eqStrings(t *testing.T, what string, got, want []string) {
	t.Helper()
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") || len(got) != len(want) {
		t.Fatalf("%s = %q, want %q", what, got, want)
	}
}

// iso renders a millisecond timestamp the way the API does.
func iso(ms int64) string {
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z")
}

func nowMS() int64 { return time.Now().UnixMilli() }

func count(t *testing.T, s *harness.Server, table string) int {
	t.Helper()
	var n int
	if err := s.DB().QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func agentChecks(names ...string) map[string]any {
	checks := []any{}
	for _, name := range names {
		checks = append(checks, map[string]any{
			"name": name, "check_type": "postgres", "target": "10.0.0.5:5432",
			"interval_seconds": 30, "timeout_ms": 10000, "failure_threshold": 1,
		})
	}
	return map[string]any{"checks": checks}
}

// agentWithChecks creates an agent and registers checks through its token.
func agentWithChecks(t *testing.T, c *harness.Client, name string, checks ...string) (id, token string, monitors []string) {
	t.Helper()
	agent := c.Post("/api/agents", map[string]any{"project_id": c.Project, "name": name}).Expect(201)
	token = agent.Str("token")
	registered := c.WithBearer(token).Post("/api/agent/checks", agentChecks(checks...)).Expect(200)
	return agent.Str("id"), token, strs(t, registered, "checks", "monitor_id")
}

func agentSuccess(c *harness.Client, token, monitorID string) {
	c.WithBearer(token).Post("/api/agent/results", map[string]any{
		"monitor_id": monitorID, "status": "success", "status_code": nil,
		"latency_ms": 4, "error": nil,
	}).Expect(204)
}

func failingMonitor(t *testing.T, c *harness.Client, name string) string {
	t.Helper()
	return c.Post("/api/monitors", map[string]any{
		"project_id": c.Project, "name": name, "job_type": "http",
		"url": "http://127.0.0.1:9/health", "timeout_ms": 2000, "failure_threshold": 1,
	}).Expect(201).Eq("state", "down").Str("id")
}

// eventually polls check until it returns true or the timeout passes.
func eventually(t *testing.T, timeout time.Duration, what string, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting: %s", what)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
