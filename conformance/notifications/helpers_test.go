package notifications

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coollabsio/owlee/conformance/harness"
)

// delivery is one request the webhook receiver got.
type delivery struct {
	Header http.Header
	Body   []byte
	At     time.Time
}

// receiver answers with the queued statuses, then 204.
type receiver struct {
	URL string
	got chan delivery

	mu       sync.Mutex
	statuses []int
}

func newReceiver(t *testing.T, statuses ...int) *receiver {
	t.Helper()
	r := &receiver{got: make(chan delivery, 64), statuses: statuses}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		if req.Method != http.MethodPost || req.URL.Path != "/hook" {
			t.Errorf("webhook got %s %s", req.Method, req.URL.Path)
		}
		r.got <- delivery{Header: req.Header.Clone(), Body: body, At: time.Now()}
		r.mu.Lock()
		status := 204
		if len(r.statuses) > 0 {
			status, r.statuses = r.statuses[0], r.statuses[1:]
		}
		r.mu.Unlock()
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	r.URL = srv.URL + "/hook"
	return r
}

func (r *receiver) next(t *testing.T) delivery {
	t.Helper()
	select {
	case d := <-r.got:
		return d
	case <-time.After(10 * time.Second):
		t.Fatal("the webhook was not called")
		return delivery{}
	}
}

// quiet asserts that no request arrives within wait.
func (r *receiver) quiet(t *testing.T, wait time.Duration, why string) {
	t.Helper()
	select {
	case d := <-r.got:
		t.Fatalf("%s, but the webhook got %s", why, d.Body)
	case <-time.After(wait):
	}
}

func addChannel(t *testing.T, c *harness.Client, url, secret string) string {
	t.Helper()
	r := c.Post("/api/notifications", map[string]any{
		"name": "Hooks", "provider": "webhook", "monitor_ids": []string{},
		"config": map[string]any{"url": url, "secret": secret},
	}).Expect(201).Eq("error_issues", true)
	return r.Str("id")
}

type errorApp struct{ ID, Key string }

func createErrorApp(t *testing.T, c *harness.Client) errorApp {
	t.Helper()
	r := c.Post("/api/error-apps", map[string]any{"name": "Checkout", "platform": "php", "project_id": c.Project}).Expect(200)
	return errorApp{r.Str("id"), r.Str("publicKey")}
}

func sendError(t *testing.T, s *harness.Server, app errorApp, kind string) {
	t.Helper()
	s.Anon().Send(harness.Req{
		Method: "POST",
		Path:   "/api/" + app.ID + "/store/",
		Body: map[string]any{
			"event_id": harness.RandomHex(16),
			"level":    "error",
			"platform": "php",
			"exception": map[string]any{"values": []any{map[string]any{
				"type":  kind,
				"value": "disk full on volume 3",
				"stacktrace": map[string]any{"frames": []any{map[string]any{
					"filename": "/app/src/Store.php", "function": "save", "lineno": 42, "in_app": true,
				}}},
			}}},
			"user":    map[string]any{"id": "9", "email": "ada@example.com"},
			"request": map[string]any{"method": "POST", "url": "http://app/pay?card=4242"},
		},
		Header: map[string]string{"x-sentry-auth": "Sentry sentry_key=" + app.Key + ", sentry_version=7"},
	}).Expect(200)
}

// deliveries returns the first channel's deliveries, newest first, once count
// exist and none is mid-attempt. An attempt in progress is pending without an
// error; one waiting for a retry keeps the error of the last attempt.
func deliveries(t *testing.T, c *harness.Client, count int) *harness.Response {
	t.Helper()
	for i := 0; i < 250; i++ {
		r := c.Get("/api/notifications").Expect(200)
		n := r.Len("0.deliveries")
		inFlight := false
		for j := 0; j < n; j++ {
			p := "0.deliveries." + itoa(j)
			if r.At(p+".status") == "pending" && r.At(p+".error") == nil {
				inFlight = true
			}
		}
		if n >= count && !inFlight {
			return r
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("deliveries did not settle")
	return nil
}

func events(r *harness.Response) string {
	var out []string
	for j := 0; j < r.Len("0.deliveries"); j++ {
		p := "0.deliveries." + itoa(j)
		out = append(out, r.Str(p+".event")+":"+r.Str(p+".status"))
	}
	return strings.Join(out, " ")
}

func itoa(i int) string { return strconv.Itoa(i) }

// q renders s as a JSON string the way serde_json does: no HTML escaping.
func q(s string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSuffix(b.String(), "\n")
}

var sentAtPattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$`)

// field reads a top-level or nested value from a captured body.
func field(t *testing.T, body []byte, path string) any {
	t.Helper()
	var v any
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("webhook body is not JSON: %v\n%s", err, body)
	}
	return harness.At(v, path)
}

// sentAt checks the sent_at format and that it is the moment of sending.
func sentAt(t *testing.T, d delivery) string {
	t.Helper()
	s, _ := field(t, d.Body, "sent_at").(string)
	if !sentAtPattern.MatchString(s) {
		t.Fatalf("sent_at = %q, want RFC 3339 UTC with milliseconds", s)
	}
	at, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t.Fatal(err)
	}
	if skew := d.At.Sub(at); skew < -time.Second || skew > 5*time.Second {
		t.Fatalf("sent_at %s is %s from receipt", s, skew)
	}
	return s
}

func sign(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// userAgent is "Owlee/<version>", the version that `owlee --version` prints.
func userAgent(t *testing.T) string {
	t.Helper()
	out, err := exec.Command(harness.Bin(t), "--version").Output()
	if err != nil {
		t.Fatal(err)
	}
	fields := strings.Fields(string(out))
	if len(fields) != 2 || fields[0] != "owlee" {
		t.Fatalf("--version printed %q", out)
	}
	return "Owlee/" + fields[1]
}

// assertHeaders checks every header a webhook request carries besides the
// transport ones.
func assertHeaders(t *testing.T, d delivery, ua, signature string) {
	t.Helper()
	want := map[string]string{
		"Content-Type":   "application/json",
		"User-Agent":     ua,
		"Accept":         "*/*",
		"Content-Length": itoa(len(d.Body)),
	}
	if signature != "" {
		want["X-Owlee-Signature"] = signature
	}
	got := map[string]string{}
	for name, values := range d.Header {
		if name == "Accept-Encoding" {
			continue
		}
		got[name] = strings.Join(values, ", ")
	}
	if !harness.JSONEqual(got, want) {
		t.Fatalf("webhook headers = %s, want %s", harness.Show(got), harness.Show(want))
	}
}

// backdate makes a pending delivery due now, in place of waiting out its backoff.
func backdate(t *testing.T, s *harness.Server, id string) {
	t.Helper()
	// hook: sql the backoff is minutes long; move next_attempt_at into the past instead of waiting
	s.Exec("UPDATE notification_deliveries SET next_attempt_at = $1 WHERE id = $2", time.Now().Add(-time.Second).UnixMilli(), id)
}

func millis(t *testing.T, r *harness.Response, path string) int64 {
	t.Helper()
	at, err := time.Parse(time.RFC3339Nano, r.Str(path))
	if err != nil {
		t.Fatal(err)
	}
	return at.UnixMilli()
}

// deliveryWhere polls the channel list until path holds want. A claimed retry
// keeps its previous error and a lease time until the answer is stored, so
// the list alone cannot tell an attempt in flight from one that finished.
func deliveryWhere(t *testing.T, c *harness.Client, path string, want any) *harness.Response {
	t.Helper()
	var r *harness.Response
	for i := 0; i < 250; i++ {
		r = c.Get("/api/notifications").Expect(200)
		if harness.JSONEqual(r.At(path), want) {
			return r
		}
		time.Sleep(20 * time.Millisecond)
	}
	return r.Eq(path, want)
}
