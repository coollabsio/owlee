package notifications

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/coollabsio/owlee/conformance/harness"
)

// ingestBurst lets one test send a dozen events at once.
var ingestBurst = []harness.Option{
	// hook: env the default ingest burst (20 per IP, 30 per project) is too low for a dozen events at once
	harness.Env("OWLEE_ERROR_RATE_IP_BURST", "1000"),
	harness.Env("OWLEE_ERROR_RATE_PROJECT_BURST", "1000"),
}

func issueBody(sentAt, id, shortID, title, culprit, project, url string) string {
	return fmt.Sprintf(`{"event":"issue.new","sent_at":%s,"issue":{"id":%s,"short_id":%s,"title":%s,"culprit":%s,"project":%s,"url":%s}}`,
		q(sentAt), q(id), q(shortID), q(title), q(culprit), q(project), q(url))
}

func TestNewAndRegressedIssuesAlertOnceEach(t *testing.T) {
	t.Parallel()
	s := harness.Start(t, ingestBurst...)
	c := s.Editor()
	rcv := newReceiver(t)
	addChannel(t, c, rcv.URL, "")
	app := createErrorApp(t, c)

	sendError(t, s, app, "RuntimeException")
	alert := rcv.next(t)
	issueID, _ := field(t, alert.Body, "issue.id").(string)
	url := s.URL + "/errors/" + issueID + "?workspace=" + c.Workspace
	want := issueBody(sentAt(t, alert), issueID, "CHECKOUT-1", "RuntimeException: disk full on volume 3", "save", "Default", url)
	if string(alert.Body) != want {
		t.Fatalf("issue.new body\n got: %s\nwant: %s", alert.Body, want)
	}
	assertHeaders(t, alert, userAgent(t), "")
	c.Get("/api/error-issues/"+issueID).Expect(200).Eq("shortId", "CHECKOUT-1")

	sendError(t, s, app, "RuntimeException")
	c.Send(harness.Req{Method: http.MethodPatch, Path: "/api/error-issues/" + issueID, Body: map[string]any{"status": "resolved"}}).Expect(200)
	sendError(t, s, app, "RuntimeException")
	regressed := rcv.next(t)
	wantRegressed := fmt.Sprintf(`{"event":"issue.regressed","sent_at":%s,"issue":{"id":%s,"short_id":"CHECKOUT-1","title":"RuntimeException: disk full on volume 3","culprit":"save","project":"Default","url":%s}}`,
		q(sentAt(t, regressed)), q(issueID), q(url))
	if string(regressed.Body) != wantRegressed {
		t.Fatalf("issue.regressed body\n got: %s\nwant: %s", regressed.Body, wantRegressed)
	}

	list := deliveries(t, c, 2)
	if got := events(list); got != "issue.regressed:sent issue.new:sent" {
		t.Fatalf("deliveries = %s", got)
	}
	rcv.quiet(t, 1500*time.Millisecond, "a repeat of an open issue sends no alert")
}

func TestIssueAlertsAreCappedPerProject(t *testing.T) {
	t.Parallel()
	s := harness.Start(t, ingestBurst...)
	c := s.Editor()
	rcv := newReceiver(t)
	addChannel(t, c, rcv.URL, "")
	app := createErrorApp(t, c)
	for n := 1; n <= 12; n++ {
		sendError(t, s, app, fmt.Sprintf("Error%d", n))
	}
	seen := map[string]bool{}
	for i := 0; i < 10; i++ {
		id, _ := field(t, rcv.next(t).Body, "issue.short_id").(string)
		seen[id] = true
	}
	want := map[string]bool{}
	for n := 1; n <= 10; n++ {
		want[fmt.Sprintf("CHECKOUT-%d", n)] = true
	}
	if !harness.JSONEqual(seen, want) {
		t.Fatalf("alerted issues = %v, want CHECKOUT-1..10", seen)
	}
	rcv.quiet(t, 1500*time.Millisecond, "the 11th and 12th issues send no alert")
	// The channel view lists the newest 8 deliveries.
	list := deliveries(t, c, 8)
	if n := list.Len("0.deliveries"); n != 8 {
		t.Fatalf("%d deliveries listed, want 8", n)
	}
	for i := 0; i < 8; i++ {
		list.Eq("0.deliveries."+itoa(i)+".status", "sent")
	}
	// hook: sql the channel view stops at 8, so count every delivery in the table
	var total int
	if err := s.DB().QueryRow("SELECT COUNT(*) FROM notification_deliveries").Scan(&total); err != nil || total != 10 {
		t.Fatalf("%d deliveries recorded (err %v), want 10", total, err)
	}
}

func TestAFailingEndpointIsRetriedWithBackoffUntilItAnswers(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	c := s.Editor()
	rcv := newReceiver(t, 500, 503)
	addChannel(t, c, rcv.URL, "")
	app := createErrorApp(t, c)

	sendError(t, s, app, "RuntimeException")
	first := rcv.next(t)
	list := deliveries(t, c, 1)
	list.Eq("0.deliveries.0.status", "pending").
		Eq("0.deliveries.0.attempts", 1).
		Eq("0.deliveries.0.error", "webhook returned HTTP 500 Internal Server Error")
	if wait := millis(t, list, "0.deliveries.0.next_attempt_at") - millis(t, list, "0.deliveries.0.created_at"); wait != 60_000 {
		t.Fatalf("first retry waits %dms, want 60000", wait)
	}
	rcv.quiet(t, 1500*time.Millisecond, "the retry is not due yet")
	id := list.Str("0.deliveries.0.id")

	backdate(t, s, id)
	second := rcv.next(t)
	if string(second.Body) != string(first.Body) {
		t.Fatalf("the retry sent a different body\nfirst: %s\nretry: %s", first.Body, second.Body)
	}
	list = deliveryWhere(t, c, "0.deliveries.0.error", "webhook returned HTTP 503 Service Unavailable")
	list.Eq("0.deliveries.0.status", "pending").
		Eq("0.deliveries.0.attempts", 2).
		Eq("0.deliveries.0.error", "webhook returned HTTP 503 Service Unavailable")
	if wait := millis(t, list, "0.deliveries.0.next_attempt_at") - second.At.UnixMilli(); wait < 298_000 || wait > 300_500 {
		t.Fatalf("second retry waits %dms after the attempt, want 300000", wait)
	}
	rcv.quiet(t, 1500*time.Millisecond, "the second retry is not due yet")

	backdate(t, s, id)
	if third := rcv.next(t); string(third.Body) != string(first.Body) {
		t.Fatalf("the third attempt sent a different body: %s", third.Body)
	}
	list = deliveryWhere(t, c, "0.deliveries.0.status", "sent")
	if n := list.Len("0.deliveries"); n != 1 {
		t.Fatalf("%d deliveries, want 1", n)
	}
	list.Eq("0.deliveries.0.status", "sent").
		Eq("0.deliveries.0.attempts", 3).
		Eq("0.deliveries.0.next_attempt_at", nil).
		Eq("0.deliveries.0.error", nil)
	rcv.quiet(t, 1500*time.Millisecond, "no send after success")
}

func TestARejectedDeliveryIsNotRetried(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	c := s.Editor()
	rcv := newReceiver(t, 400)
	addChannel(t, c, rcv.URL, "")
	app := createErrorApp(t, c)

	sendError(t, s, app, "RuntimeException")
	if event := field(t, rcv.next(t).Body, "event"); event != "issue.new" {
		t.Fatalf("event = %v", event)
	}
	deliveries(t, c, 1).
		Eq("0.deliveries.0.status", "failed").
		Eq("0.deliveries.0.attempts", 1).
		Eq("0.deliveries.0.next_attempt_at", nil).
		Eq("0.deliveries.0.error", "webhook returned HTTP 400 Bad Request")
	rcv.quiet(t, 2500*time.Millisecond, "a 4xx answer is not retried")
}

func TestWebhookDeliveryIsSignedAndByteCompatible(t *testing.T) {
	t.Parallel()
	const secret = "s3cret-key"
	s := harness.Start(t)
	c := s.Editor()
	ua := userAgent(t)
	rcv := newReceiver(t)
	channelID := addChannel(t, c, rcv.URL, secret)

	tested := c.Post("/api/notifications/"+channelID+"/test", nil).Expect(200)
	tested.Eq("id", channelID).
		Eq("name", "Hooks").
		Eq("provider", "webhook").
		Eq("config", map[string]any{"has_secret": true, "url_preview": rcv.URL[:len(rcv.URL)-len("/hook")] + "/…"}).
		Eq("enabled", true).
		Eq("error_issues", true).
		Eq("monitor_ids", []any{}).
		Eq("deliveries.0.event", "notification.test").
		Eq("deliveries.0.status", "sent").
		Eq("deliveries.0.error", nil).
		Eq("deliveries.0.attempts", 1).
		Eq("deliveries.0.next_attempt_at", nil)
	test := rcv.next(t)
	wantTest := fmt.Sprintf(`{"event":"notification.test","sent_at":%s,"message":"This is a test notification from Owlee."}`, q(sentAt(t, test)))
	if string(test.Body) != wantTest {
		t.Fatalf("test body\n got: %s\nwant: %s", test.Body, wantTest)
	}
	assertHeaders(t, test, ua, sign(secret, test.Body))

	app := createErrorApp(t, c)
	sendError(t, s, app, "RuntimeException")
	alert := rcv.next(t)
	issueID, _ := field(t, alert.Body, "issue.id").(string)
	want := issueBody(sentAt(t, alert), issueID, "CHECKOUT-1", "RuntimeException: disk full on volume 3", "save", "Default",
		s.URL+"/errors/"+issueID+"?workspace="+c.Workspace)
	if string(alert.Body) != want {
		t.Fatalf("issue.new body\n got: %s\nwant: %s", alert.Body, want)
	}
	assertHeaders(t, alert, ua, sign(secret, alert.Body))
	if sign("wrong", alert.Body) == sign(secret, alert.Body) {
		t.Fatal("the signature does not depend on the secret")
	}
}

func TestMonitorDownAlertBody(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	c := s.Editor()
	rcv := newReceiver(t)
	monitor := c.Post("/api/monitors", map[string]any{
		"name": "Worker", "job_type": "http", "url": "http://127.0.0.1:9/health?token=hidden",
		"interval_seconds": 30, "timeout_ms": 1000, "failure_threshold": 1, "active": false, "project_id": c.Project,
	}).Expect(201).Str("id")
	c.Post("/api/notifications", map[string]any{
		"name": "Ops", "provider": "webhook", "monitor_ids": []string{monitor},
		"config": map[string]any{"url": rcv.URL, "secret": ""},
	}).Expect(201).Eq("monitor_ids", []string{monitor})
	c.Post("/api/monitors/"+monitor+"/active", map[string]any{"active": true}).Expect(200)

	down := rcv.next(t)
	incident := c.Get("/api/incidents").Expect(200).Eq("items.0.monitor_id", monitor).Str("items.0.id")
	checkError, _ := field(t, down.Body, "check.error").(string)
	if checkError == "" {
		t.Fatalf("check.error is empty: %s", down.Body)
	}
	latency := field(t, down.Body, "check.latency_ms")
	want := fmt.Sprintf(`{"event":"monitor.down","sent_at":%s,"monitor":{"id":%s,"name":"Worker","url":"http://127.0.0.1:9/health","state":"down"},`+
		`"check":{"status":"failure","status_code":null,"latency_ms":%v,"error":%s},`+
		`"incident":{"id":%s,"title":"Worker is down","status":"investigating","impact":"major"},`+
		`"message":%s}`,
		q(sentAt(t, down)), q(monitor), latency, q(checkError), q(incident),
		q("Owlee recorded 1 consecutive failed checks for Worker. "+checkError))
	if string(down.Body) != want {
		t.Fatalf("monitor.down body\n got: %s\nwant: %s", down.Body, want)
	}
	assertHeaders(t, down, userAgent(t), "")
}
