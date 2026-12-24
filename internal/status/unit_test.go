package status

import (
	"context"
	"encoding/json"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

func TestThresholdPreventsFlappingAndRecoveryResolves(t *testing.T) {
	once := ApplyOutcome(StateUp, 0, 3, CheckFailure)
	if once != (Transition{State: StateUp, ConsecutiveFailures: 1}) {
		t.Fatalf("first failure = %+v", once)
	}
	second := ApplyOutcome(StateUp, 2, 3, CheckFailure)
	if second != (Transition{State: StateDown, ConsecutiveFailures: 3, OpenIncident: true}) {
		t.Fatalf("third failure = %+v", second)
	}
	again := ApplyOutcome(StateDown, 3, 3, CheckFailure)
	if again != (Transition{State: StateDown, ConsecutiveFailures: 4}) {
		t.Fatalf("failure while down = %+v", again)
	}
	back := ApplyOutcome(StateDown, 4, 3, CheckSuccess)
	if back != (Transition{State: StateUp, ResolveIncident: true}) {
		t.Fatalf("recovery = %+v", back)
	}
	slow := ApplyOutcome(StateDown, 4, 3, CheckDegraded)
	if slow != (Transition{State: StateDegraded, ResolveIncident: true}) {
		t.Fatalf("degraded recovery = %+v", slow)
	}
	if got := ApplyOutcome(StateUp, math.MaxInt32, 0, CheckFailure); got.ConsecutiveFailures != math.MaxInt32 || got.State != StateDown {
		t.Fatalf("saturated counter = %+v", got)
	}
}

func TestMaintenanceDoesNotMoveState(t *testing.T) {
	got := ApplyOutcome(StateUp, 2, 3, CheckMaintenance)
	if got != (Transition{State: StateUp, ConsecutiveFailures: 2}) {
		t.Fatalf("maintenance = %+v", got)
	}
}

func sampleInput() MonitorInput {
	return MonitorInput{
		Name: "API", JobType: JobHTTP, URL: "https://example.com/health", Method: "GET",
		TimeoutMs: 10_000, IntervalSeconds: 30, FollowRedirects: true, FailureThreshold: 3, Active: true,
	}
}

func TestValidatesHTTPAndTCPTargets(t *testing.T) {
	input := sampleInput()
	if fields := ValidateMonitor(&input); fields != nil {
		t.Fatalf("valid input: %v", fields)
	}
	input.URL = "ftp://example.com"
	if fields := ValidateMonitor(&input); fields["url"] != "Enter an http or https URL, up to 2048 characters." {
		t.Fatalf("ftp url: %v", fields)
	}
	input.JobType, input.URL = JobTCP, "db.internal:5432"
	if fields := ValidateMonitor(&input); fields != nil {
		t.Fatalf("tcp target: %v", fields)
	}
	host, port, ok := ParseTCPTarget("[::1]:443")
	if host != "::1" || port != 443 || !ok {
		t.Fatalf("ipv6 target = %q %d %v", host, port, ok)
	}
	for _, bad := range []string{"host", "host:0", "host:65536", ":80", "a:b:80", "[]:80", "host:-1"} {
		if _, _, ok := ParseTCPTarget(bad); ok {
			t.Errorf("%q parsed as a TCP target", bad)
		}
	}
	if host, port, ok := ParseTCPTarget(" tcp://db:5432 "); host != "db" || port != 5432 || !ok {
		t.Fatalf("tcp:// target = %q %d %v", host, port, ok)
	}
}

func TestValidateMonitorNamesEveryBadField(t *testing.T) {
	bad, slow := int64(99), int64(0)
	input := MonitorInput{
		Name: " ", Description: strings.Repeat("d", 2001), JobType: JobHTTP, URL: "https://x", Method: "TRACE",
		TimeoutMs: 999, IntervalSeconds: 14, FailureThreshold: 21, ExpectedStatus: &bad, DegradedAfterMs: &slow,
		Assertions: make([]Assertion, 21), Headers: make([]HeaderPair, 41), Body: strings.Repeat("b", 65_537),
	}
	want := map[string]string{
		"name":              "Use 1 to 120 characters.",
		"description":       "Keep the description under 2000 characters.",
		"timeout_ms":        "Timeout must be between 1 and 120 seconds.",
		"interval_seconds":  "Interval must be between 15 seconds and 24 hours.",
		"failure_threshold": "Failure threshold must be between 1 and 20.",
		"method":            "Unsupported HTTP method.",
		"expected_status":   "Expected status must be an HTTP status code.",
		"degraded_after_ms": "Degraded latency must be between 1ms and 120 seconds.",
		"assertions":        "A monitor can have at most 20 assertions.",
		"headers":           "Header names and values cannot contain new lines.",
		"body":              "Request body must be at most 64 KiB.",
	}
	got := ValidateMonitor(&input)
	if len(got) != len(want) {
		t.Fatalf("fields = %v", got)
	}
	for field, message := range want {
		if got[field] != message {
			t.Errorf("%s = %q, want %q", field, got[field], message)
		}
	}
}

func httpProbeOf(status int64, body string, latency int64) Probe {
	return Probe{StatusCode: &status, Headers: []Header{{"content-type", "application/json"}}, Body: body, LatencyMs: latency}
}

func TestTwoXXIsSuccessAndSlowIsDegraded(t *testing.T) {
	limit := int64(500)
	rules := Rules{JobType: JobHTTP, DegradedAfterMs: &limit}
	probe := httpProbeOf(204, "", 20)
	if got := Judge(&rules, &probe); got.Status != CheckSuccess || got.Error != nil {
		t.Fatalf("204 = %+v", got)
	}
	probe = httpProbeOf(200, "", 800)
	if got := Judge(&rules, &probe); got.Status != CheckDegraded || *got.Error != "latency 800ms is above the degraded threshold of 500ms" {
		t.Fatalf("slow = %+v", got)
	}
	probe = httpProbeOf(503, "", 10)
	if got := Judge(&rules, &probe); got.Status != CheckFailure || *got.Error != "HTTP 503 is outside the 2xx range" {
		t.Fatalf("503 = %+v", got)
	}
}

func TestAssertionsAndExpectedStatus(t *testing.T) {
	expected := int64(201)
	rules := Rules{JobType: JobHTTP, ExpectedStatus: &expected, Assertions: []Assertion{
		{Type: AssertBody, Compare: string(StrContains), Text: "ok"},
		{Type: AssertHeader, Key: "Content-Type", Compare: string(StrContains), Text: "json"},
		{Type: AssertStatus, Compare: string(NumLt), Number: 300},
	}}
	probe := httpProbeOf(201, "ok", 10)
	if got := Judge(&rules, &probe); got.Status != CheckSuccess {
		t.Fatalf("matching probe = %+v", got)
	}
	probe = httpProbeOf(500, "nope", 10)
	probe.Headers = nil
	got := Judge(&rules, &probe)
	want := "expected HTTP 201, got 500; body failed Contains comparison; header Content-Type failed Contains comparison; status expected 500 Lt 300"
	if got.Status != CheckFailure || *got.Error != want {
		t.Fatalf("failing probe = %q, want %q", *got.Error, want)
	}
}

func TestCertificateAssertionFailsBeforeExpiry(t *testing.T) {
	rules := Rules{JobType: JobHTTP, Assertions: []Assertion{{Type: AssertCertificate, Compare: string(NumGte), Number: 14}}}
	probe := httpProbeOf(200, "", 10)
	for _, c := range []struct {
		days *int64
		want string
	}{
		{new(int64(30)), ""},
		{new(int64(14)), ""},
		{new(int64(9)), "certificate days left expected 9 Gte 14"},
		{nil, "certificate missing, the response did not use TLS"},
	} {
		probe.CertificateDays = c.days
		got := Judge(&rules, &probe)
		if c.want == "" && got.Status != CheckSuccess || c.want != "" && (got.Status != CheckFailure || *got.Error != c.want) {
			t.Errorf("days %v = %+v", c.days, got)
		}
	}
	input := sampleInput()
	input.Assertions = rules.Assertions
	if fields := ValidateMonitor(&input); fields != nil {
		t.Fatalf("https certificate assertion: %v", fields)
	}
	input.URL = "http://example.com"
	if fields := ValidateMonitor(&input); fields["assertions"] != "A certificate assertion needs an https URL." {
		t.Fatalf("http certificate assertion: %v", fields)
	}
}

func TestHTTPProbeReadsTheCertificateExpiry(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer server.Close()
	j := &job{JobType: JobHTTP, URL: server.URL, Method: http.MethodGet, TimeoutMs: 5_000}
	probe := runProbe(context.Background(), app.HTTPClients{Direct: server.Client()}, j)
	want := int64(server.Certificate().NotAfter.Sub(time.Now()) / (24 * time.Hour))
	if probe.TransportError != nil || probe.CertificateDays == nil || *probe.CertificateDays != want {
		t.Fatalf("probe = %+v, want %d days", probe, want)
	}
}

func TestTransportErrorsFailClosed(t *testing.T) {
	refused := "connection refused"
	got := Judge(&Rules{JobType: JobTCP}, &Probe{TransportError: &refused})
	if got.Status != CheckFailure || *got.Error != "connection refused" {
		t.Fatalf("transport error = %+v", got)
	}
}

func TestAssertionJSONKeepsTheStoredBytes(t *testing.T) {
	stored := `[{"type":"status","compare":"eq","target":200},{"type":"body","compare":"not_contains","target":"<err>"},` +
		`{"type":"header","key":"X-A","compare":"empty","target":""},{"type":"latency","compare":"lte","target":900},{"type":"certificate","compare":"gte","target":14}]`
	var assertions []Assertion
	if err := unmarshalStrict(stored, &assertions); err != nil {
		t.Fatal(err)
	}
	if got := jsonText(assertions); got != stored {
		t.Fatalf("round trip = %s", got)
	}
	for _, bad := range []string{
		`[{"type":"status","compare":"contains","target":200}]`,
		`[{"type":"status","compare":"eq","target":"200"}]`,
		`[{"type":"body","compare":"eq","target":1}]`,
		`[{"type":"header","compare":"eq","target":"x"}]`,
		`[{"type":"dns","compare":"eq","target":"x"}]`,
		`[{"compare":"eq","target":1}]`,
	} {
		if err := unmarshalStrict(bad, &assertions); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
}

func TestBannerFollowsTheWorstSignal(t *testing.T) {
	cases := []struct {
		states  []MonitorState
		impacts []IncidentImpact
		want    string
	}{
		{nil, nil, "operational"},
		{[]MonitorState{StateUp, StateDown}, nil, "partial_outage"},
		{[]MonitorState{StateDown, StateDown}, nil, "major_outage"},
		{[]MonitorState{StateUp}, []IncidentImpact{ImpactCritical}, "major_outage"},
		{[]MonitorState{StateDegraded}, nil, "degraded"},
		{[]MonitorState{StateUp}, []IncidentImpact{ImpactNone, ImpactMinor}, "degraded"},
		{[]MonitorState{StateUp}, []IncidentImpact{ImpactMajor}, "partial_outage"},
	}
	for _, c := range cases {
		if got := PageBanner(c.states, c.impacts); got != c.want {
			t.Errorf("PageBanner(%v, %v) = %s, want %s", c.states, c.impacts, got, c.want)
		}
	}
}

func TestResolutionTimestampSticksUntilReopened(t *testing.T) {
	ten := int64(10)
	if got := ResolvedAtAfterUpdate(nil, IncidentInvestigating, 10); got != nil {
		t.Fatalf("open incident resolved at %d", *got)
	}
	if got := ResolvedAtAfterUpdate(nil, IncidentResolved, 10); got == nil || *got != 10 {
		t.Fatalf("first resolution = %v", got)
	}
	if got := ResolvedAtAfterUpdate(&ten, IncidentResolved, 40); got == nil || *got != 10 {
		t.Fatalf("second resolution = %v", got)
	}
	if got := ResolvedAtAfterUpdate(&ten, IncidentMonitoring, 40); got != nil {
		t.Fatalf("reopened incident resolved at %d", *got)
	}
}

func TestSignatureIsHMACSHA256OfTheBody(t *testing.T) {
	// RFC 4231 test case 2.
	got := SignBody("Jefe", []byte("what do ya want for nothing?"))
	if got != "5bdcc146bf60754e6a042426089575c75a003f089d2739839dec58b964ec3843" {
		t.Fatalf("signature = %s", got)
	}
}

func TestAcceptsURLSlugs(t *testing.T) {
	for _, slug := range []string{"coollabs", "coolify-api", "a", strings.Repeat("a", 64)} {
		if err := ValidateSlug(slug); err != nil {
			t.Errorf("%q: %v", slug, err)
		}
	}
	for _, slug := range []string{"Coolify", "-a", "a--b", "a-", "", strings.Repeat("a", 65), "a_b"} {
		if err := ValidateSlug(slug); err != ErrSlug {
			t.Errorf("%q: %v", slug, err)
		}
	}
}

func TestFillsGapsAndExcludesMaintenanceFromTheRatio(t *testing.T) {
	stats := []DailyCount{
		{Day: 10, Success: 9, Degraded: 1, Maintenance: 4, LatencySum: 1000, LatencyCount: 10},
		{Day: 11, Failure: 2, LatencySum: 40, LatencyCount: 2},
	}
	window := Summarize(stats, 12, 3, false)
	if len(window.Days) != 3 || window.Days[0].Status != DayDegraded || window.Days[1].Status != DayDown || window.Days[2].Status != DayEmpty {
		t.Fatalf("days = %+v", window.Days)
	}
	if window.Days[0].Total != 14 || *window.Days[0].UptimeRatio != 1.0 || *window.Days[0].AvgLatencyMs != 100 {
		t.Fatalf("first day = %+v", window.Days[0])
	}
	if math.Abs(*window.UptimeRatio-10.0/12.0) > 1e-9 || *window.AvgLatencyMs != 1040/12 {
		t.Fatalf("window = %v %v", *window.UptimeRatio, *window.AvgLatencyMs)
	}
}

func TestDayWithSomeFailedChecksIsAPartialOutage(t *testing.T) {
	stats := []DailyCount{
		{Day: 10, Success: 1438, Failure: 2},
		{Day: 11, Degraded: 5, Failure: 1},
		{Day: 12, Failure: 3, Maintenance: 2},
	}
	window := Summarize(stats, 13, 4, false)
	want := []DayStatus{DayPartial, DayPartial, DayDown, DayEmpty}
	for index, day := range window.Days {
		if day.Status != want[index] {
			t.Fatalf("day %d = %s, want %s", day.Day, day.Status, want[index])
		}
	}
}

func TestTodayIsDownOnlyWhileTheMonitorIsDown(t *testing.T) {
	for _, test := range []struct {
		name    string
		today   DailyCount
		downNow bool
		want    DayStatus
	}{
		{"down after some good checks", DailyCount{Day: 5, Success: 30, Failure: 4}, true, DayDown},
		{"recovered", DailyCount{Day: 5, Success: 30, Failure: 4}, false, DayPartial},
		{"failed but not down yet", DailyCount{Day: 5, Failure: 1}, false, DayPartial},
		{"down without a check today", DailyCount{Day: 5, Maintenance: 3}, true, DayMaintenance},
		{"up", DailyCount{Day: 5, Success: 30}, false, DayUp},
	} {
		got := Summarize([]DailyCount{test.today}, 5, 1, test.downNow).Days[0].Status
		if got != test.want {
			t.Errorf("%s: today = %s, want %s", test.name, got, test.want)
		}
	}
}

func TestMaintenanceOnlyDayHasNoRatio(t *testing.T) {
	window := Summarize([]DailyCount{{Day: 1, Maintenance: 8}}, 1, 1, false)
	if window.Days[0].Status != DayMaintenance || window.UptimeRatio != nil {
		t.Fatalf("window = %+v", window)
	}
}

func TestSlackTextCannotMention(t *testing.T) {
	if got := string(slackBody("<!channel> & <@U1> a>b")); got != `{"text":"&lt;!channel&gt; &amp; &lt;@U1&gt; a&gt;b"}` {
		t.Fatalf("slack body = %s", got)
	}
}

func TestDiscordContentCannotMention(t *testing.T) {
	if got := string(discordBody("@everyone hi")); got != `{"allowed_mentions":{"parse":[]},"content":"@everyone hi"}` {
		t.Fatalf("discord body = %s", got)
	}
	long := string(discordBody(strings.Repeat("x", 2000)))
	if want := `{"allowed_mentions":{"parse":[]},"content":"` + strings.Repeat("x", 1900) + `"}`; long != want {
		t.Fatalf("long discord body has %d bytes", len(long))
	}
}

func TestTelegramBodyIsPlainTextWithOptionalThread(t *testing.T) {
	if got := string(telegramBody("-1001234", "", "a <b> & c")); got != `{"chat_id":"-1001234","text":"a <b> & c"}` {
		t.Fatalf("telegram body = %s", got)
	}
	if got := string(telegramBody("@ops", "42", "hi")); got != `{"chat_id":"@ops","message_thread_id":42,"text":"hi"}` {
		t.Fatalf("telegram body with thread = %s", got)
	}
	long := string(telegramBody("1", "", strings.Repeat("x", 5000)))
	if want := `{"chat_id":"1","text":"` + strings.Repeat("x", 4000) + `"}`; long != want {
		t.Fatalf("long telegram body has %d bytes", len(long))
	}
}

func TestTelegramFailureHidesTheToken(t *testing.T) {
	const token = "123456:ABC-def_789"
	failed := telegramFailure(&failure{reason: "error sending request: Post https://api.telegram.org/bot" + token + "/sendMessage: EOF", transient: true}, token)
	if strings.Contains(failed.reason, token) || !strings.Contains(failed.reason, "/bot<token>/sendMessage") || !failed.transient {
		t.Fatalf("failure = %+v", failed)
	}
	failed = telegramFailure(httpFailure(http.StatusBadRequest, "Telegram"), token)
	if failed.reason != "Telegram returned HTTP 400 Bad Request. Check the chat ID and the message thread ID." || failed.transient {
		t.Fatalf("failure = %+v", failed)
	}
	if telegramFailure(nil, token) != nil {
		t.Fatal("a sent message has no failure")
	}
}

func TestNtfyBodyMapsTheEventToPriorityTagsAndClick(t *testing.T) {
	down := &NotificationPayload{Event: EventMonitorDown, Monitor: &PayloadMonitor{ID: "m1", Name: "API", URL: "https://api.example.com", State: StateDown}}
	want := `{"click":"https://owlee.example.com/monitors/m1","message":"Monitor: API (https://api.example.com)\nState: down","priority":5,"tags":["rotating_light"],"title":"[Owlee] API is down","topic":"alerts"}`
	if got := string(ntfyBody("alerts", "https://owlee.example.com/monitors/m1", down)); got != want {
		t.Fatalf("down body = %s", got)
	}
	recovered := &NotificationPayload{Event: EventMonitorRecovered, Monitor: down.Monitor}
	if got := string(ntfyBody("alerts", "", recovered)); !strings.Contains(got, `"priority":3,"tags":["white_check_mark"]`) || strings.Contains(got, "click") {
		t.Fatalf("recovered body = %s", got)
	}
	// With no details, the message repeats the title: ntfy sends "triggered" for an empty one.
	if got := string(ntfyBody("alerts", "", &NotificationPayload{Event: EventIncidentUpdated})); !strings.Contains(got, `"message":"[Owlee] Incident update: Owlee","priority":4,`) {
		t.Fatalf("incident body = %s", got)
	}
	long := strings.Repeat("é", 3000)
	var body struct{ Title, Message string }
	if err := json.Unmarshal(ntfyBody("alerts", "", &NotificationPayload{Event: EventTest, Message: &long}), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Message) != 4000 || !utf8.ValidString(body.Message) {
		t.Fatalf("long message has %d bytes, valid %v", len(body.Message), utf8.ValidString(body.Message))
	}
	// An issue title of 300 emoji is 1200 bytes, and ntfy rejects a title over 1024 bytes.
	issue := &NotificationPayload{Event: EventIssueNew, Issue: &PayloadIssue{ShortID: "WEB-1", Title: strings.Repeat("🔥", 300)}}
	if err := json.Unmarshal(ntfyBody("alerts", "", issue), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Title) > 1024 || len(body.Title) < 1021 || !utf8.ValidString(body.Title) {
		t.Fatalf("long title has %d bytes, valid %v", len(body.Title), utf8.ValidString(body.Title))
	}
}

func TestNtfyFailureNamesWhatToCheck(t *testing.T) {
	for status, want := range map[int]string{
		http.StatusUnauthorized: "ntfy returned HTTP 401 Unauthorized. Check the access token and the access rules of the topic.",
		http.StatusNotFound:     "ntfy returned HTTP 404 Not Found. Check the server URL.",
		http.StatusBadRequest:   "ntfy returned HTTP 400 Bad Request",
	} {
		if failed := ntfyFailure(httpFailure(status, "ntfy")); failed.reason != want {
			t.Errorf("%d: %q", status, failed.reason)
		}
	}
	if ntfyFailure(nil) != nil {
		t.Fatal("a sent message has no failure")
	}
}

func TestValidateNtfyChannel(t *testing.T) {
	validate := func(config string) (*Channel, error) {
		return validateChannel(&channelBody{Name: "Push", Provider: "ntfy", Config: []byte(config)}, nil, false)
	}
	channel, err := validate(`{"topic":"owlee-alerts"}`)
	if err != nil || channel.Config["server_url"] != "https://ntfy.sh" || channel.Config["token"] != "" {
		t.Fatalf("default server: %v %v", channel, err)
	}
	for _, config := range []string{
		`{"topic":"has space"}`,
		`{"topic":"` + strings.Repeat("a", 65) + `"}`,
		`{"topic":"a","token":"abc"}`,
		`{"topic":"a","token":"tk_a/b"}`,
		`{"topic":"a","server_url":"ftp://ntfy.sh"}`,
		`{"topic":"a","server_url":"https://user:pw@ntfy.sh"}`,
		`{"topic":"a","server_url":"https://ntfy.sh/?auth=x"}`,
		`{"topic":"a","server_url":"https://ntfy.sh#x"}`,
		`{"topic":"a","server_url":"http://127.0.0.1"}`,
	} {
		if _, err := validate(config); err == nil {
			t.Errorf("%s was accepted", config)
		}
	}
}

func TestPayloadJSONOmitsAbsentPartsAndKeepsNulls(t *testing.T) {
	message := "down <now> & then "
	payload := NotificationPayload{
		Event: EventMonitorDown, SentAt: "2026-01-02T03:04:05.006Z",
		Monitor: &PayloadMonitor{ID: "m", Name: "API", URL: "https://x/", State: StateDown},
		Check:   &PayloadCheck{Status: CheckFailure, LatencyMs: 7},
		Message: &message,
	}
	got, err := app.MarshalJSON(&payload)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"event":"monitor.down","sent_at":"2026-01-02T03:04:05.006Z",` +
		`"monitor":{"id":"m","name":"API","url":"https://x/","state":"down"},` +
		`"check":{"status":"failure","status_code":null,"latency_ms":7,"error":null},` +
		"\"message\":\"down <now> & then \"}"
	if string(got) != want {
		t.Fatalf("payload = %s", got)
	}
	parsed, err := parsePayload(string(got))
	if err != nil || parsed.Monitor.State != StateDown || *parsed.Message != message || parsed.Incident != nil {
		t.Fatalf("parsed = %+v, %v", parsed, err)
	}
	if _, err := parsePayload(`{"event":"x"}`); err == nil || err.Error() != "missing field `sent_at`" {
		t.Fatalf("payload without sent_at: %v", err)
	}
}

func TestPlainTextOfAnIssueAlert(t *testing.T) {
	culprit := "checkout.php"
	subject, text := plain(&NotificationPayload{
		Event: EventIssueNew,
		Issue: &PayloadIssue{ShortID: "SHOP-1", Title: "RuntimeException", Culprit: &culprit, Project: "Shop", URL: "https://o/i/1"},
	})
	if subject != "[Owlee] New error: SHOP-1 RuntimeException" {
		t.Fatalf("subject = %q", subject)
	}
	want := "[Owlee] New error: SHOP-1 RuntimeException\n\nProject: Shop\nIssue: SHOP-1 RuntimeException\nCulprit: checkout.php\nhttps://o/i/1"
	if text != want {
		t.Fatalf("text = %q", text)
	}
}

func TestWithoutSecretsDropsCredentialsAndQuery(t *testing.T) {
	cases := map[string]string{
		"https://example.com/health":                 "https://example.com/health",
		"https://user:pw@Example.com/health?token=1": "https://example.com/health",
		"https://example.com?token=1":                "https://example.com/",
		"https://example.com:443/a?b=1#frag":         "https://example.com/a#frag",
		"http://example.com:8080/a?":                 "http://example.com:8080/a",
		"db.internal:5432":                           "db.internal:5432",
		"redis://user:pw@cache:6379/0":               "redis://cache:6379/0",
		"https://user:pw@example.com/%zz?token=1":    "https://example.com/%zz",
		"not a url": "not a url",
	}
	for raw, want := range cases {
		if got := WithoutSecrets(raw); got != want {
			t.Errorf("WithoutSecrets(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestURLPreviewShowsOnlyTheOrigin(t *testing.T) {
	cases := map[string]string{
		"https://hooks.slack.com/services/T0/B0/x": "https://hooks.slack.com/…",
		"http://127.0.0.1:9000/hook?key=1":         "http://127.0.0.1:9000/…",
		"https://example.com:443/x":                "https://example.com/…",
		"":                                         "…",
		"hooks.slack.com/x":                        "…",
	}
	for raw, want := range cases {
		if got := urlPreview(raw); got != want {
			t.Errorf("urlPreview(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestSameTargetOriginComparesSchemeHostAndPort(t *testing.T) {
	cases := []struct {
		saved, target string
		want          bool
	}{
		{"https://example.com/a", "https://EXAMPLE.com:443/b?x=1", true},
		{"https://example.com/a", "http://example.com/a", false},
		{"https://example.com/a", "https://example.com:8443/a", false},
		{"https://example.com/a", "https://evil.example/a", false},
		{"db.internal:5432", "db.internal:5432", true},
		{"db.internal:5432", "db.internal:5433", false},
		{"https://example.com/a", "db.internal:5432", false},
	}
	for _, c := range cases {
		if got := sameTargetOrigin(c.saved, c.target); got != c.want {
			t.Errorf("sameTargetOrigin(%q, %q) = %v", c.saved, c.target, got)
		}
	}
}

func TestUserinfoIsFoundAndRemoved(t *testing.T) {
	if !hasUserinfo("https://user:pw@example.com/") || !hasUserinfo("https://user@example.com/") || !hasUserinfo("https://u:p@example.com/%zz") {
		t.Fatal("credentials in a URL were not found")
	}
	if hasUserinfo("https://example.com/@x") || hasUserinfo("db.internal:5432") {
		t.Fatal("a URL without credentials was refused")
	}
	if got := withoutUserinfo("postgres://app:secret@db.internal:5432/app?sslmode=require"); got != "postgres://db.internal:5432/app?sslmode=require" {
		t.Fatalf("withoutUserinfo = %q", got)
	}
	if got := withoutUserinfo("db.internal:5432"); got != "db.internal:5432" {
		t.Fatalf("withoutUserinfo = %q", got)
	}
}

func TestRatioKeepsThePointOfAWholeNumber(t *testing.T) {
	cases := map[float64]string{1: "1.0", 0: "0.0", 0.5: "0.5", 10.0 / 12.0: "0.8333333333333334"}
	for value, want := range cases {
		got, _ := ratioJSON(value).MarshalJSON()
		if string(got) != want {
			t.Errorf("%v prints %s, want %s", value, got, want)
		}
	}
}

func TestLatencySummaryUsesNearestRank(t *testing.T) {
	if summarizeLatency(nil) != nil {
		t.Fatal("no samples gave a summary")
	}
	samples := make([]int64, 0, 100)
	for value := int64(100); value >= 1; value-- {
		samples = append(samples, value)
	}
	if got := *summarizeLatency(samples); got != (latencySummary{P50: 50, P95: 95, Max: 100}) {
		t.Fatalf("summary = %+v", got)
	}
	if got := *summarizeLatency([]int64{7}); got != (latencySummary{P50: 7, P95: 7, Max: 7}) {
		t.Fatalf("one sample = %+v", got)
	}
}

func TestErrorsAreCutOnACharacterBoundary(t *testing.T) {
	text := strings.Repeat("a", 1023) + "é" + "tail"
	if got := truncateBytes(text, 1024); got != strings.Repeat("a", 1023) {
		t.Fatalf("cut to %d bytes", len(got))
	}
	if got := truncateBytes("short", 1024); got != "short" {
		t.Fatalf("short text = %q", got)
	}
}

func fakeRedis(t *testing.T, replies ...string) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		buffer := make([]byte, 512)
		for _, reply := range replies {
			if _, err := conn.Read(buffer); err != nil {
				return
			}
			conn.Write([]byte(reply))
		}
	}()
	return listener.Addr().String()
}

func TestRedisPassesOnPongAfterAuth(t *testing.T) {
	secret := "secret"
	probe := databaseProbe(context.Background(), databaseRedis, fakeRedis(t, "+OK\r\n", "+PONG\r\n"), &login{Password: &secret}, 2*time.Second)
	if probe.TransportError != nil {
		t.Fatalf("transport error = %q", *probe.TransportError)
	}
}

func TestRedisReportsTheServerError(t *testing.T) {
	bad := "bad"
	probe := databaseProbe(context.Background(), databaseRedis, fakeRedis(t, "-WRONGPASS invalid username-password pair\r\n"), &login{Password: &bad}, 2*time.Second)
	if probe.TransportError == nil || *probe.TransportError != "WRONGPASS invalid username-password pair" {
		t.Fatalf("transport error = %v", probe.TransportError)
	}
}

func closedPort(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	listener.Close()
	return address
}

func TestTCPProbeWordsARefusedConnectionWithItsOSError(t *testing.T) {
	probe := tcpProbe(context.Background(), app.NewHTTPClients().Dial, &job{JobType: JobTCP, URL: closedPort(t)}, 2*time.Second, time.Now())
	if probe.TransportError == nil || *probe.TransportError != "Connection refused (os error 111)" {
		t.Fatalf("transport error = %v", probe.TransportError)
	}
	probe = tcpProbe(context.Background(), app.NewHTTPClients().Dial, &job{JobType: JobTCP, URL: "nonsense"}, time.Second, time.Now())
	if *probe.TransportError != "TCP target must look like host:port." || probe.LatencyMs != 0 {
		t.Fatalf("bad target = %+v", probe)
	}
}

func TestOnlineWhenAnyTargetAnswers(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	check := &connectivity{targets: []string{closedPort(t), listener.Addr().String()}}
	if !check.online(context.Background()) {
		t.Fatal("offline although one target answers")
	}
}

func TestOfflineWhenNoTargetAnswers(t *testing.T) {
	check := &connectivity{targets: []string{closedPort(t)}}
	if check.online(context.Background()) {
		t.Fatal("online although no target answers")
	}
}

func TestNoTargetsMeansOnline(t *testing.T) {
	if !(&connectivity{}).online(context.Background()) {
		t.Fatal("offline without targets")
	}
}

const agentConfig = `
[[check]]
name = "Main DB"
type = "postgres"
target = "localhost:5432"
user = "status"
password_env = "PG_PASSWORD"
database = "app"
interval = 30

[[check]]
name = "API"
type = "http"
target = "http://api.internal/health"
body_contains = "ok"
`

func lookup(vars ...string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		for _, pair := range vars {
			if key, value, _ := strings.Cut(pair, "="); key == name {
				return value, true
			}
		}
		return "", false
	}
}

func TestReadsChecksAndResolvesPasswordsFromTheEnvironment(t *testing.T) {
	text := agentConfig
	checks, err := parseChecks(&text, nil, lookup("PG_PASSWORD=secret"))
	if err != nil {
		t.Fatal(err)
	}
	first := checks[0]
	if first.Job != nil || first.Database != databasePostgres || *first.Login.Password != "secret" || *first.Login.Database != "app" || *first.Login.User != "status" {
		t.Fatalf("first check = %+v", first)
	}
	if first.Interval != 30*time.Second || checks[1].Interval != 60*time.Second || checks[1].Timeout != 10*time.Second || checks[1].FailureThreshold != 3 {
		t.Fatalf("intervals = %v %v", first.Interval, checks[1].Interval)
	}
	want := Assertion{Type: AssertBody, Compare: "contains", Text: "ok"}
	if len(checks[1].Rules.Assertions) != 1 || checks[1].Rules.Assertions[0] != want || checks[1].Job.TimeoutMs != 10_000 {
		t.Fatalf("second check = %+v", checks[1])
	}
}

func TestRejectsAMissingPasswordVariable(t *testing.T) {
	text := agentConfig
	_, err := parseChecks(&text, nil, lookup())
	if err == nil || err.Error() != `check "Main DB": environment variable PG_PASSWORD is not set` {
		t.Fatalf("error = %v", err)
	}
}

func TestRejectsUnknownKeys(t *testing.T) {
	text := "[[check]]\nname = \"x\"\ntype = \"tcp\"\ntarget = \"a:1\"\npasword_env = \"X\"\n"
	_, err := parseChecks(&text, nil, lookup())
	if err == nil || !strings.Contains(err.Error(), "unknown field `pasword_env`") {
		t.Fatalf("error = %v", err)
	}
}

func TestReadsChecksFromEnvironmentVariablesOnly(t *testing.T) {
	vars := []string{
		"OWLEE_AGENT_CHECK_2_NAME=API",
		"OWLEE_AGENT_CHECK_2_TYPE=http",
		"OWLEE_AGENT_CHECK_2_TARGET=http://api.internal/health",
		"OWLEE_AGENT_CHECK_2_EXPECTED_STATUS=204",
		"OWLEE_AGENT_CHECK_3_NAME=Site",
		"OWLEE_AGENT_CHECK_3_TYPE=http",
		"OWLEE_AGENT_CHECK_3_TARGET=https://site.internal",
		"OWLEE_AGENT_CHECK_3_CERTIFICATE_DAYS=14",
		"OWLEE_AGENT_CHECK_1_NAME=Main DB",
		"OWLEE_AGENT_CHECK_1_TYPE=postgres",
		"OWLEE_AGENT_CHECK_1_TARGET=localhost:5432",
		"OWLEE_AGENT_CHECK_1_USER=status",
		"OWLEE_AGENT_CHECK_1_PASSWORD=secret",
		"OWLEE_AGENT_CHECK_1_DATABASE=app",
		"OWLEE_AGENT_CHECK_1_INTERVAL=30",
		"OWLEE_AGENT_TOKEN=ignored",
	}
	checks, err := parseChecks(nil, vars, lookup(vars...))
	if err != nil {
		t.Fatal(err)
	}
	if checks[0].Name != "Main DB" || checks[0].Database != databasePostgres || *checks[0].Login.Password != "secret" ||
		*checks[0].Login.Database != "app" || checks[0].Interval != 30*time.Second {
		t.Fatalf("first check = %+v", checks[0])
	}
	if checks[1].Name != "API" || *checks[1].Rules.ExpectedStatus != 204 {
		t.Fatalf("second check = %+v", checks[1])
	}
	want := []Assertion{{Type: AssertCertificate, Compare: "gte", Number: 14}}
	if !reflect.DeepEqual(checks[2].Rules.Assertions, want) {
		t.Fatalf("third check assertions = %+v", checks[2].Rules.Assertions)
	}
}

func TestRejectsBadCheckVariables(t *testing.T) {
	message := func(vars ...string) string {
		_, err := parseChecks(nil, vars, lookup())
		if err == nil {
			t.Fatalf("%v was accepted", vars)
		}
		return err.Error()
	}
	if got := message(); !strings.HasPrefix(got, "no checks") {
		t.Errorf("no variables: %s", got)
	}
	if got := message("OWLEE_AGENT_CHECK_X_NAME=a"); got != "OWLEE_AGENT_CHECK_X_NAME: use OWLEE_AGENT_CHECK_<number>_<KEY>" {
		t.Errorf("bad number: %s", got)
	}
	if got := message("OWLEE_AGENT_CHECK_1_INTERVAL=soon"); got != "OWLEE_AGENT_CHECK_1_INTERVAL must be a whole number" {
		t.Errorf("bad interval: %s", got)
	}
	if got := message("OWLEE_AGENT_CHECK_1_NAME=a", "OWLEE_AGENT_CHECK_1_TYPE=tcp"); !strings.Contains(got, "missing field `target`") || !strings.HasPrefix(got, "OWLEE_AGENT_CHECK_1_*: ") {
		t.Errorf("missing target: %s", got)
	}
	if got := message("OWLEE_AGENT_CHECK_1_PASSWORD=a", "OWLEE_AGENT_CHECK_1_PASSWORD_ENV=B"); !strings.HasSuffix(got, "sets a key that another variable already sets") {
		t.Errorf("two passwords: %s", got)
	}
	if got := message("OWLEE_AGENT_CHECK_1_NAME=api", "OWLEE_AGENT_CHECK_1_TYPE=http", "OWLEE_AGENT_CHECK_1_TARGET=http://api.internal",
		"OWLEE_AGENT_CHECK_1_CERTIFICATE_DAYS=14"); got != `check "api": certificate_days needs an http check with an https target` {
		t.Errorf("certificate_days without https: %s", got)
	}
	if got := message("OWLEE_AGENT_CHECK_1_NAME=db", "OWLEE_AGENT_CHECK_1_TYPE=mysql", "OWLEE_AGENT_CHECK_1_TARGET=db:3306"); got != `check "db": set user for a mysql check` {
		t.Errorf("mysql without user: %s", got)
	}
}

func registerAgainst(t *testing.T, status int, body string) error {
	t.Helper()
	listener := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/agent/checks" || r.Header.Get("Authorization") != "Bearer token" {
			t.Errorf("request = %s %s %q", r.Method, r.URL.Path, r.Header.Get("Authorization"))
		}
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	t.Cleanup(listener.Close)
	server := &agentServer{client: listener.Client(), base: listener.URL, token: "token"}
	_, err := server.register(context.Background(), nil)
	return err
}

func TestARateLimitedRegistrationIsRetried(t *testing.T) {
	var final *errFinal
	if err := registerAgainst(t, http.StatusTooManyRequests, ""); err == nil || asFinal(err, &final) {
		t.Fatalf("429 = %v", err)
	}
	if err := registerAgainst(t, http.StatusInternalServerError, ""); err == nil || asFinal(err, &final) {
		t.Fatalf("500 = %v", err)
	}
	err := registerAgainst(t, http.StatusUnprocessableEntity, `{"detail":"d","fields":{"checks":"Check \"a\" is listed twice."}}`)
	if !asFinal(err, &final) || final.reason != `the server rejected the config: Check "a" is listed twice.` {
		t.Fatalf("422 = %v", err)
	}
	err = registerAgainst(t, http.StatusUnauthorized, "")
	if !asFinal(err, &final) || final.reason != "the server rejected the agent token; regenerate it in the dashboard" {
		t.Fatalf("401 = %v", err)
	}
}

func TestHTTPProbeSendsOnlyAcceptAndUserAgent(t *testing.T) {
	var got http.Header
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.Header().Set("Content-Encoding", "gzip")
		w.Write([]byte("not really gzip"))
	}))
	defer server.Close()
	for _, follow := range []bool{false, true} {
		probe := httpProbe(context.Background(), app.NewHTTPClients(), &job{JobType: JobHTTP, URL: server.URL, Method: "GET", FollowRedirects: follow}, 5*time.Second, time.Now())
		if probe.TransportError != nil || probe.Body != "not really gzip" {
			t.Fatalf("follow %v: error %v, body %q", follow, probe.TransportError, probe.Body)
		}
		want := http.Header{"Accept": {"*/*"}, "User-Agent": {app.UserAgent()}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("follow %v: headers %v, want %v", follow, got, want)
		}
	}
}

func TestWithoutSecretsLeavesTextWithoutASchemeAsItIs(t *testing.T) {
	// The first one is a TCP monitor target that the monitor form accepts.
	for _, raw := range []string{"[#://%zz]:5", "#://%zz", "?://x", "://", "a#://%zz", "[::1]:5://%zz", "%zz://x?token=1", "1a://%zz?token=1"} {
		if got := WithoutSecrets(raw); got != raw {
			t.Errorf("WithoutSecrets(%q) = %q", raw, got)
		}
	}
	for raw, want := range map[string]string{
		"tcp://user:pw@%zz:5/x?token=1#frag": "tcp://%zz:5/x#frag",
		"tcp://user:pw@%zz:5?token=1":        "tcp://%zz:5",
		"tcp://%zz:5/a@b?token=1":            "tcp://%zz:5/a@b",
		"tcp://a@b@%zz#x@y?z":                "tcp://%zz#x@y?z",
	} {
		if got := WithoutSecrets(raw); got != want {
			t.Errorf("WithoutSecrets(%q) = %q, want %q", raw, got, want)
		}
	}
}

// Every order of the characters that steer the parsing, up to six of them.
func TestWithoutSecretsTakesAnyText(t *testing.T) {
	pieces := []string{"a", ":", "/", "://", "#", "?", "@", "[", "]", "%zz"}
	var walk func(prefix string, left int)
	walk = func(prefix string, left int) {
		func() {
			defer func() {
				if panicked := recover(); panicked != nil {
					t.Fatalf("WithoutSecrets(%q) panicked: %v", prefix, panicked)
				}
			}()
			WithoutSecrets(prefix)
		}()
		if left == 0 {
			return
		}
		for _, piece := range pieces {
			walk(prefix+piece, left-1)
		}
	}
	walk("", 6)
}

func TestServerChecksRefuseLinkLocalAddresses(t *testing.T) {
	clients := app.MonitorHTTPClients(true)
	for target, address := range map[string]string{
		"169.254.169.254:80":    "169.254.169.254",
		"[fe80::1]:80":          "fe80::1",
		"[fd00:ec2::254]:80":    "fd00:ec2::254",
		"0.0.0.0:80":            "0.0.0.0",
		"[::ffff:a9fe:a9fe]:80": "169.254.169.254",
	} {
		want := "the address " + address + " is not allowed for monitors"
		probe := tcpProbe(context.Background(), clients.Dial, &job{JobType: JobTCP, URL: target}, 2*time.Second, time.Now())
		if probe.TransportError == nil || *probe.TransportError != want {
			t.Errorf("tcp %s: transport error = %v", target, probe.TransportError)
		}
		probe = httpProbe(context.Background(), clients, &job{JobType: JobHTTP, URL: "http://" + target + "/latest/meta-data/", Method: "GET"}, 2*time.Second, time.Now())
		if probe.TransportError == nil || *probe.TransportError != "error sending request: "+want {
			t.Errorf("http %s: transport error = %v", target, probe.TransportError)
		}
	}
}

func TestServerChecksRefuseARedirectToALinkLocalAddress(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	}))
	defer server.Close()
	probe := httpProbe(context.Background(), app.MonitorHTTPClients(true), &job{JobType: JobHTTP, URL: server.URL, Method: "GET", FollowRedirects: true}, 2*time.Second, time.Now())
	if probe.TransportError == nil || !strings.HasSuffix(*probe.TransportError, "the address 169.254.169.254 is not allowed for monitors") {
		t.Fatalf("transport error = %v", probe.TransportError)
	}
}

func TestServerChecksReachLoopbackUnlessPrivateTargetsAreOff(t *testing.T) {
	var hits atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer server.Close()
	target := strings.TrimPrefix(server.URL, "http://")

	allowed := app.MonitorHTTPClients(true)
	if probe := httpProbe(context.Background(), allowed, &job{JobType: JobHTTP, URL: server.URL, Method: "GET"}, 2*time.Second, time.Now()); probe.TransportError != nil {
		t.Fatalf("http: %s", *probe.TransportError)
	}
	if probe := tcpProbe(context.Background(), allowed.Dial, &job{JobType: JobTCP, URL: target}, 2*time.Second, time.Now()); probe.TransportError != nil {
		t.Fatalf("tcp: %s", *probe.TransportError)
	}

	refused := app.MonitorHTTPClients(false)
	want := "the address 127.0.0.1 is not allowed for monitors"
	if probe := httpProbe(context.Background(), refused, &job{JobType: JobHTTP, URL: server.URL, Method: "GET"}, 2*time.Second, time.Now()); probe.TransportError == nil || *probe.TransportError != "error sending request: "+want {
		t.Fatalf("http: transport error = %v", probe.TransportError)
	}
	if probe := tcpProbe(context.Background(), refused.Dial, &job{JobType: JobTCP, URL: target}, 2*time.Second, time.Now()); probe.TransportError == nil || *probe.TransportError != want {
		t.Fatalf("tcp: transport error = %v", probe.TransportError)
	}
	if hits.Load() != 1 {
		t.Fatalf("%d requests reached the server, want 1", hits.Load())
	}
}

func TestOccurrenceIsTheCurrentOrNextRunOfAWindow(t *testing.T) {
	const day = 86_400_000
	daily := Maintenance{StartsAt: platform.FromMillis(10 * day), EndsAt: platform.FromMillis(10*day + 3_600_000), Repeat: RepeatDaily}
	once := daily
	once.Repeat = RepeatNone
	cases := []struct {
		name   string
		window Maintenance
		now    int64
		start  int64
	}{
		{"before the first run", daily, 9 * day, 10 * day},
		{"in the first run", daily, 10*day + 60_000, 10 * day},
		{"at the end of a later run", daily, 13*day + 3_600_000, 13 * day},
		{"between two runs", daily, 13*day + 3_600_001, 14 * day},
		{"a week later", Maintenance{StartsAt: daily.StartsAt, EndsAt: daily.EndsAt, Repeat: RepeatWeekly}, 12 * day, 17 * day},
		{"after a window that does not repeat", once, 20 * day, 10 * day},
	}
	for _, test := range cases {
		start, end := test.window.Occurrence(platform.FromMillis(test.now))
		if start.Millis() != test.start || end.Millis() != test.start+3_600_000 {
			t.Errorf("%s: run = %d to %d, want start %d", test.name, start, end, test.start)
		}
	}
}
