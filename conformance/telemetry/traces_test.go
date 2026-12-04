package telemetry

import (
	"fmt"
	"net/url"
	"sort"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
)

// hook: sql the rollup sums are not exposed per operation over HTTP.
func (e *env) rollup(src source, operation string) [2]int64 {
	e.t.Helper()
	var n, errs int64
	err := e.s.DB().QueryRow(
		"SELECT COALESCE(CAST(SUM(count) AS BIGINT), 0), COALESCE(CAST(SUM(errors) AS BIGINT), 0) FROM span_rollups WHERE source_id = $1 AND operation = $2",
		src.ID, operation,
	).Scan(&n, &errs)
	if err != nil {
		e.t.Fatal(err)
	}
	return [2]int64{n, errs}
}

func (e *env) errorEvent(appID, key, traceID string) string {
	e.t.Helper()
	event := map[string]any{
		"event_id":  harness.RandomHex(16),
		"level":     "error",
		"platform":  "node",
		"exception": map[string]any{"values": []any{map[string]any{"type": "Error", "value": "card declined"}}},
	}
	if traceID != "" {
		event["contexts"] = map[string]any{"trace": map[string]any{"trace_id": traceID, "span_id": hexOf(1, 8)}}
	}
	return e.s.Anon().Send(harness.Req{
		Method: "POST",
		Path:   "/api/" + appID + "/store/",
		Body:   string(mustJSON(event)),
		Header: map[string]string{
			"Content-Type":  jsonType,
			"X-Sentry-Auth": "Sentry sentry_key=" + key + ", sentry_version=7",
		},
	}).Expect(200).Str("id")
}

func TestSpansAreStoredOnceAndCountedOnce(t *testing.T) {
	t.Parallel()
	e := start(t)
	src := e.source("api")
	spans := func() []span {
		return []span{
			serverSpan(1, 1, "GET /checkout").route("GET", "/checkout").attr("tenant", "acme").failed(),
			serverSpan(1, 2, "SELECT orders").childOf(1, 3),
		}
	}
	first := e.spans(src, "checkout", spans())
	eqBytes(t, "response", first.Body, []byte{})
	count := "SELECT COUNT(*) FROM spans WHERE source_id = $1"
	attributes := "SELECT COUNT(*) FROM span_attributes WHERE source_id = $1"
	check := func(spans, attrs int64, total, op [2]int64) {
		t.Helper()
		if n := e.count(count, src.ID); n != spans {
			t.Fatalf("spans = %d, want %d", n, spans)
		}
		if n := e.count(attributes, src.ID); n != attrs {
			t.Fatalf("span_attributes = %d, want %d", n, attrs)
		}
		if got := e.rollup(src, ""); got != total {
			t.Fatalf("service rollup = %v, want %v", got, total)
		}
		if got := e.rollup(src, "GET /checkout"); got != op {
			t.Fatalf("operation rollup = %v, want %v", got, op)
		}
	}
	check(2, 3, [2]int64{1, 1}, [2]int64{1, 1})

	e.spans(src, "checkout", spans())
	e.spans(src, "checkout", []span{
		serverSpan(1, 1, "GET /checkout").route("GET", "/checkout"),
		serverSpan(2, 1, "GET /checkout").route("GET", "/checkout"),
		serverSpan(2, 1, "GET /checkout").route("GET", "/checkout"),
	})
	check(3, 5, [2]int64{2, 1}, [2]int64{2, 1})

	var kind, status, environment string
	var isEntry, duration int64
	var method *string
	// hook: sql kind, status and is_entry of a child span are only visible as stored columns.
	err := e.s.DB().QueryRow(
		"SELECT kind, status, is_entry, http_method, duration_us, environment FROM spans WHERE source_id = $1 AND span_id = $2",
		src.ID, hexOf(2, 8),
	).Scan(&kind, &status, &isEntry, &method, &duration, &environment)
	if err != nil {
		t.Fatal(err)
	}
	if kind != "client" || status != "unset" || isEntry != 0 || method != nil || duration != 10_000 || environment != "production" {
		t.Fatalf("child row: kind=%s status=%s is_entry=%d method=%v duration=%d env=%s", kind, status, isEntry, method, duration, environment)
	}

	now := nowMS()
	body := fmt.Sprintf(`{"resourceSpans":[{"scopeSpans":[{"spans":[
        {"traceId":"%s","spanId":"%s","name":"from json","kind":2,"startTimeUnixNano":"%d","endTimeUnixNano":"%d"},
        {"traceId":"nothex","spanId":"0101010101010101","name":"lost"}]}]}]}`,
		hexOf(3, 16), hexOf(3, 8), now*1_000_000, now*1_000_000+5_000_000)
	hit := e.otlp("traces", src.Token, jsonType, []byte(body)).Expect(200)
	eqBytes(t, "json partial", hit.Body, []byte(`{"partialSuccess":{"errorMessage":"invalid trace or span id","rejectedSpans":"1"}}`))
	if n := e.count(count, src.ID); n != 4 {
		t.Fatalf("spans = %d, want 4", n)
	}
	intake := harness.At(e.sourceView(src.ID), "intake.traces")
	eqJSON(t, "stored", harness.At(intake, "stored"), 8)
	eqJSON(t, "dropped", harness.At(intake, "dropped"), 1)
	eqJSON(t, "reason", harness.At(intake, "last_drop.reason"), "malformed")
	e.otlp("traces", src.Token, jsonType, []byte("{")).Expect(400)
}

func TestServicesAndPercentiles(t *testing.T) {
	t.Parallel()
	e := start(t)
	src := e.source("api")
	var spans []span
	for i := byte(0); i < 5; i++ {
		spans = append(spans, serverSpan(10+i, 1, "GET /checkout").route("GET", "/checkout").took(8_000))
	}
	for i := byte(0); i < 5; i++ {
		s := serverSpan(20+i, 1, "GET /checkout").route("GET", "/checkout").took(80_000)
		if i == 0 {
			s = s.failed()
		}
		spans = append(spans, s)
	}
	spans = append(spans,
		serverSpan(30, 1, "pay").route("POST", "/pay").took(300_000),
		serverSpan(31, 1, "pay").route("POST", "/pay").took(300_000),
		serverSpan(31, 2, "charge").childOf(1, 3).took(290_000),
	)
	e.spans(src, "checkout", spans)
	e.spans(src, "billing", []span{serverSpan(40, 1, "invoice")})

	list := e.editor.Get("/api/services?project=" + e.editor.Project).Expect(200)
	if list.Len("items") != 2 {
		t.Fatalf("services: %s", list.Text())
	}
	list.Eq("items.0.service", "checkout").Eq("items.0.sourceId", src.ID).Eq("items.0.sourceName", "api").
		Eq("items.0.requests", 12).Eq("items.0.errors", 1)
	near(t, "errorRate", list.At("items.0.errorRate"), 1.0/12.0)
	near(t, "p50", list.At("items.0.p50Ms"), 60)
	near(t, "p95", list.At("items.0.p95Ms"), 425)
	near(t, "p99", list.At("items.0.p99Ms"), 485)
	list.Eq("items.1.service", "billing").Eq("items.1.requests", 1)

	to := nowMS() + 60_000
	from := to - 30*60_000
	detail := e.editor.Get(fmt.Sprintf("/api/services/checkout?from=%d&to=%d", from, to)).Expect(200)
	detail.Eq("service", "checkout").Eq("sourceId", src.ID).Eq("bucketMs", 60_000)
	if detail.Len("series") != 31 {
		t.Fatalf("series: %d", detail.Len("series"))
	}
	detail.Eq("series.0.t", (from/60_000)*60_000)
	var requests float64
	for i := 0; i < 31; i++ {
		requests += detail.Num(fmt.Sprintf("series.%d.requests", i))
	}
	if requests != 12 {
		t.Fatalf("series requests = %v", requests)
	}
	if detail.Len("operations") != 2 {
		t.Fatalf("operations: %s", harness.Show(detail.At("operations")))
	}
	detail.Eq("operations.0.operation", "GET /checkout").Eq("operations.0.requests", 10).Eq("operations.1.operation", "POST /pay")
	near(t, "op errorRate", detail.At("operations.0.errorRate"), 0.1)
	near(t, "op p50", detail.At("operations.1.p50Ms"), 375)

	wide := e.editor.Get("/api/services/checkout").Expect(200).Eq("bucketMs", 5*60_000)
	if n := wide.Len("series"); n > 300 {
		t.Fatalf("wide series: %d", n)
	}

	other := e.source("edge")
	e.spans(other, "checkout", []span{serverSpan(50, 1, "GET /")})
	e.editor.Get("/api/services/checkout").Expect(422).Str("fields.source")
	e.editor.Get("/api/services/checkout?source="+other.ID).Expect(200).Eq("operations.0.requests", 1)
	e.editor.Get("/api/services/nothing").Expect(404)
	e.editor.Get(fmt.Sprintf("/api/services?from=%d&to=%d", to-91*dayMS, to)).Expect(422)

	stranger := e.s.Editor()
	stranger.Get("/api/services").Expect(200).Eq("items", []any{})
	for _, uri := range []string{
		"/api/services/checkout",
		"/api/services/checkout?source=" + src.ID,
		"/api/services?project=" + e.editor.Project,
	} {
		stranger.Get(uri).Expect(404)
	}
}

func TestOperationsPastTheCapGoToOther(t *testing.T) {
	t.Parallel()
	e := start(t)
	src := e.source("api")
	var spans []span
	for i := 0; i < 205; i++ {
		spans = append(spans, serverSpan(byte(i+1), 1, fmt.Sprintf("op %03d", i)))
	}
	e.spans(src, "api", spans)
	detail := e.editor.Get("/api/services/api").Expect(200)
	if n := detail.Len("operations"); n != 201 {
		t.Fatalf("operations: %d", n)
	}
	var other any
	for _, op := range detail.At("operations").([]any) {
		if harness.At(op, "operation") == "(other)" {
			other = op
		}
	}
	eqJSON(t, "(other) requests", harness.At(other, "requests"), 5)
	if got := e.rollup(src, ""); got != [2]int64{205, 0} {
		t.Fatalf("service rollup = %v", got)
	}
}

func TestTraceListFilters(t *testing.T) {
	t.Parallel()
	e := start(t)
	src := e.source("api")
	slow := serverSpan(1, 1, "GET /slow").route("GET", "/slow").attr("tenant", "acme").took(800_000).failed()
	slow.StartMS -= 2_000
	fast := serverSpan(2, 1, "GET /fast").route("GET", "/fast").attr("tenant", "beta").took(20_000)
	child := serverSpan(2, 2, "SELECT").childOf(1, 3)
	worker := serverSpan(3, 1, "process job").childOf(9, 5)
	worker.StartMS -= 1_000
	e.spans(src, "api", []span{slow, fast, child, worker})

	all := e.traces("").Expect(200)
	all.Eq("items.0.traceId", hexOf(2, 16)).Eq("items.0.spanId", hexOf(1, 8)).Eq("items.0.service", "api").
		Eq("items.0.operation", "GET /fast").Eq("items.0.status", "unset").Eq("items.0.httpMethod", "GET").
		Eq("items.0.httpRoute", "/fast").Eq("items.0.httpStatus", nil).Eq("items.0.sourceId", src.ID).
		Eq("items.0.sourceName", "api").Eq("nextCursor", nil)
	near(t, "durationMs", all.At("items.0.durationMs"), 20)
	if all.Num("items.0.startMs") <= 0 {
		t.Fatalf("startMs: %v", all.At("items.0.startMs"))
	}
	eqStrings(t, "all", e.traceNames(""), []string{"GET /fast", "process job", "GET /slow"})
	for _, c := range []struct {
		q    string
		want []string
	}{
		{"duration:>500ms", []string{"GET /slow"}},
		{"duration:<=20ms", []string{"GET /fast", "process job"}},
		{"duration:>=0.8s", []string{"GET /slow"}},
		{"-duration:<1s", []string{}},
		{"status:error", []string{"GET /slow"}},
		{"-status:error", []string{"GET /fast", "process job"}},
		{"tenant:acme", []string{"GET /slow"}},
		{"-tenant:acme", []string{"GET /fast", "process job"}},
		{"kind:consumer", []string{"process job"}},
		{"-kind:server service:api", []string{"process job"}},
		{`"get /"`, []string{"GET /fast", "GET /slow"}},
		{"trace:" + hexOf(1, 16), []string{"GET /slow"}},
	} {
		eqStrings(t, c.q, e.traceNames(c.q), c.want)
	}
	e.traces("q=level:error").Expect(422).Eq("fields.q", "Spans have no level. Use `status:error` in `level:error`.")
	e.logs("q=" + url.QueryEscape("duration:>1s")).Expect(422)

	page := e.traces("limit=2").Expect(200)
	if page.Len("items") != 2 {
		t.Fatalf("page: %s", page.Text())
	}
	next := e.traces("limit=2&cursor=" + url.QueryEscape(page.Str("nextCursor"))).Expect(200)
	if next.Len("items") != 1 {
		t.Fatalf("next: %s", next.Text())
	}
	next.Eq("items.0.name", "GET /slow").Eq("nextCursor", nil)

	now := nowMS()
	e.traces(fmt.Sprintf("from=%d&to=%d", now-dayMS, now-dayMS+1000)).Expect(200).Eq("items", []any{})
	e.s.Editor().Get("/api/traces").Expect(200).Eq("items", []any{})
}

func TestTraceDetailWithLogsAndErrors(t *testing.T) {
	t.Parallel()
	e := start(t)
	src := e.source("api")
	trace := hexOf(0xa7, 16)
	base := nowMS()
	root := serverSpan(0xa7, 1, "GET /checkout").route("GET", "/checkout").took(50_000)
	root.StartMS = base - 100
	child := serverSpan(0xa7, 2, "SELECT").childOf(1, 3)
	child.StartMS = base
	orphan := serverSpan(0xa7, 3, "late").childOf(9, 1)
	orphan.StartMS = base - 50
	e.spans(src, "checkout", []span{root, child, orphan})
	log := newRecord(17, "payment failed")
	log.TraceID = repeat(0xa7, 16)
	e.otlp("logs", src.Token, protobufType, protobufLogs("checkout", []record{log, newRecord(9, "other")})).Expect(200)

	app := e.editor.Post("/api/error-apps", map[string]any{"name": "Shop", "platform": "node", "project_id": e.editor.Project}).Expect(200)
	appID, key := app.Str("id"), app.Str("publicKey")
	eventID := e.errorEvent(appID, key, trace)
	plainID := e.errorEvent(appID, key, "")
	upperID := e.errorEvent(appID, key, strings.ToUpper(trace))

	body := e.editor.Get("/api/traces/" + trace).Expect(200)
	body.Eq("traceId", trace).Eq("truncated", false)
	near(t, "startMs", body.At("startMs"), float64(base-100))
	near(t, "durationMs", body.At("durationMs"), 110)
	var ids []string
	for i := 0; i < body.Len("spans"); i++ {
		ids = append(ids, body.Str(fmt.Sprintf("spans.%d.spanId", i)))
	}
	eqStrings(t, "span order", ids, []string{hexOf(1, 8), hexOf(3, 8), hexOf(2, 8)})
	body.Eq("spans.0.parentSpanId", "").Eq("spans.0.parentMissing", false).Eq("spans.0.kind", "server").
		Eq("spans.0.status", "unset").Eq("spans.0.statusMessage", "").Eq("spans.0.httpRoute", "/checkout")
	if harness.At(body.At("spans.0"), "attributes").(map[string]any)["http.route"] != "/checkout" {
		t.Fatalf("root attributes: %s", harness.Show(body.At("spans.0.attributes")))
	}
	if harness.At(body.At("spans.0"), "resource").(map[string]any)["service.name"] != "checkout" {
		t.Fatalf("root resource: %s", harness.Show(body.At("spans.0.resource")))
	}
	body.Eq("spans.0.events", []any{}).Eq("spans.0.links", []any{}).Eq("spans.0.sourceName", "api")
	body.Eq("spans.2.parentMissing", false).Eq("spans.2.parentSpanId", hexOf(1, 8)).Eq("spans.1.parentMissing", true)
	if body.Len("logs") != 1 {
		t.Fatalf("logs: %s", harness.Show(body.At("logs")))
	}
	body.Eq("logs.0.body", "payment failed").Eq("logs.0.traceId", trace).Eq("logs.0.sourceName", "api")

	var linked []string
	var issueID string
	for i := 0; i < body.Len("errors"); i++ {
		id := body.Str(fmt.Sprintf("errors.%d.eventId", i))
		linked = append(linked, id)
		if id == eventID {
			p := fmt.Sprintf("errors.%d.", i)
			body.Eq(p+"title", "Error: card declined").Eq(p+"level", "error").Eq(p+"appId", appID)
			issueID = body.Str(p + "issueId")
			body.Str(p + "timestamp")
		}
	}
	want := []string{eventID, upperID}
	sort.Strings(want)
	eqStrings(t, "linked errors", sorted(linked), want)

	e.editor.Get("/api/error-events/"+eventID).Expect(200).Eq("traceSpans", true)
	e.editor.Get("/api/error-events/"+upperID).Expect(200).Eq("traceSpans", true)
	e.editor.Get("/api/error-events/"+plainID).Expect(200).Eq("traceSpans", false)
	issue := e.editor.Get("/api/error-issues/" + issueID).Expect(200)
	if _, ok := issue.At("latest.traceSpans").(bool); !ok {
		t.Fatalf("latest.traceSpans: %s", harness.Show(issue.At("latest")))
	}

	other := hexOf(8, 16)
	e.errorEvent(appID, key, other)
	errorsOnly := e.editor.Get("/api/traces/"+other).Expect(200).Eq("spans", []any{})
	if errorsOnly.Len("errors") != 1 {
		t.Fatalf("errors: %s", errorsOnly.Text())
	}
	e.editor.Get("/api/error-events/"+errorsOnly.Str("errors.0.eventId")).Expect(200).Eq("traceSpans", false)
	e.editor.Get("/api/traces/" + hexOf(9, 16)).Expect(404)
	e.editor.Get("/api/traces/nothex").Expect(404)

	stranger := e.s.Editor()
	for _, uri := range []string{"/api/traces/" + trace, "/api/traces/" + other, "/api/traces?project=" + e.editor.Project} {
		stranger.Get(uri).Expect(404)
	}
	e.s.Member(e.editor).Get("/api/traces/" + trace).Expect(200)

	e.editor.Delete("/api/telemetry-sources/" + src.ID).Expect(204)
	e.editor.Get("/api/error-events/"+eventID).Expect(200).Eq("traceSpans", false)
	after := e.editor.Get("/api/traces/"+trace).Expect(200).Eq("spans", []any{}).Eq("logs", []any{})
	if after.Len("errors") != 2 {
		t.Fatalf("errors after delete: %s", after.Text())
	}
}

func TestSpanQuotaGivesPartialSuccessThen429(t *testing.T) {
	t.Parallel()
	e := start(t, harness.Env("OWLEE_SPAN_DAILY_QUOTA", "3"))
	src := e.source("api")
	var five []span
	for i := byte(1); i <= 5; i++ {
		five = append(five, serverSpan(1, i, "GET /"))
	}
	partial := e.spans(src, "api", five)
	eqBytes(t, "partial success", partial.Body, partialSuccess(2, "daily span quota reached"))
	full := e.otlp("traces", src.Token, protobufType, protobufSpans("api", []span{serverSpan(2, 1, "GET /")})).Expect(429)
	if full.Header.Get("Retry-After") == "" {
		t.Fatal("no retry-after")
	}
	if n := e.count("SELECT COUNT(*) FROM spans WHERE source_id = $1", src.ID); n != 3 {
		t.Fatalf("spans = %d", n)
	}
	intake := harness.At(e.sourceView(src.ID), "intake.traces")
	eqJSON(t, "stored", harness.At(intake, "stored"), 3)
	eqJSON(t, "dropped", harness.At(intake, "dropped"), 3)
	eqJSON(t, "reason", harness.At(intake, "last_drop.reason"), "daily_quota")
	logs := e.otlp("logs", src.Token, protobufType, protobufLogs("api", []record{newRecord(9, "x")})).Expect(200)
	eqBytes(t, "logs response", logs.Body, []byte{})
}

func TestSpanRetentionKeepsRollups(t *testing.T) {
	t.Parallel()
	e := start(t)
	src := e.source("api")
	old := serverSpan(1, 1, "GET /old").attr("k", "v")
	old.StartMS = nowMS() - 10*dayMS
	e.spans(src, "api", []span{old, serverSpan(2, 1, "GET /fresh").attr("k", "v")})
	spans := "SELECT COUNT(*) FROM spans WHERE source_id = $1"
	attributes := "SELECT COUNT(*) FROM span_attributes WHERE source_id = $1"
	rollups := "SELECT COUNT(*) FROM span_rollups WHERE source_id = $1"
	if n := e.count(spans, src.ID); n != 2 {
		t.Fatalf("spans = %d", n)
	}
	if n := e.count(rollups, src.ID); n != 4 {
		t.Fatalf("rollups = %d", n)
	}

	e.prune(func() bool { return e.count(spans, src.ID) == 1 })
	if n := e.count(attributes, src.ID); n != 1 {
		t.Fatalf("attributes = %d", n)
	}
	if n := e.count(rollups, src.ID); n != 4 {
		t.Fatalf("rollups = %d", n)
	}
	e.editor.Get(fmt.Sprintf("/api/services?from=%d", nowMS()-11*dayMS)).Expect(200).Eq("items.0.requests", 2)

	// hook: env a 9-day rollup retention stands in for the Rust test's explicit cutoff.
	e.s.SetEnv("OWLEE_ROLLUP_RETENTION_DAYS", "9")
	operations := "SELECT COUNT(*) FROM span_operations WHERE source_id = $1"
	e.prune(func() bool { return e.count(rollups, src.ID) == 2 && e.count(operations, src.ID) == 1 })

	e.s.SetEnv("OWLEE_ROLLUP_RETENTION_DAYS", "90")
	e.editor.Delete("/api/telemetry-sources/" + src.ID).Expect(204)
	e.prune(func() bool {
		return e.count("SELECT COUNT(*) FROM telemetry_sources WHERE id = $1", src.ID) == 0
	})
	if n := e.count(spans, src.ID); n != 0 {
		t.Fatalf("spans = %d", n)
	}
	if n := e.count(rollups, src.ID); n != 0 {
		t.Fatalf("rollups = %d", n)
	}
}
