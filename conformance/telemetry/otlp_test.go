package telemetry

import (
	"fmt"
	"strconv"
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
)

// variant is one OTLP/HTTP wire form a collector may send.
type variant struct {
	name        string
	contentType string
	gzip        bool
}

var variants = []variant{
	{"json", jsonType, false},
	{"json-gzip", jsonType, true},
	{"protobuf", protobufType, false},
	{"protobuf-gzip", protobufType, true},
}

// emptyResponse is an Export*ServiceResponse with no partial_success.
func (v variant) emptyResponse() []byte {
	if v.contentType == jsonType {
		return []byte("{}")
	}
	return []byte{}
}

func (v variant) send(t *testing.T, e *env, signal, token string, jsonBody, protobufBody []byte) *harness.Response {
	t.Helper()
	body := protobufBody
	if v.contentType == jsonType {
		body = jsonBody
	}
	h := map[string]string{"Authorization": "Bearer " + token, "Content-Type": v.contentType}
	if v.gzip {
		body = gzipped(t, body)
		h["Content-Encoding"] = "gzip"
	}
	return e.otlpWith(signal, body, h)
}

func TestOTLPLogsWireForms(t *testing.T) {
	t.Parallel()
	e := start(t)
	for _, v := range variants {
		src := e.source("logs-" + v.name)
		service := "svc-" + v.name
		at := nowMS() - 5000
		observedOnly := nowMS() - 3000
		batch := logBatch{
			Resource: []attr{
				{"service.name", service},
				{"deployment.environment.name", "staging"},
				{"host.name", "box-1"},
				{"client.address", "203.0.113.9"},
			},
			ScopeName:    "my.library",
			ScopeVersion: "1.0.0",
			Records: []record{
				{
					Severity:     13,
					SeverityText: "WARNING",
					Body:         "disk almost full",
					TimeMS:       at,
					ObservedMS:   at + 7,
					TraceID:      repeat(0x5b, 16),
					SpanID:       repeat(0xee, 8),
					Attributes: []attr{
						{"string.attribute", "some string"},
						{"int.attribute", 10},
						{"negative", -3},
						{"bool.attribute", true},
						{"double.attribute", 0.25},
						{"password", "hunter2"},
						{"source.address", "198.51.100.1"},
					},
				},
				{SeverityText: "error", Body: "no timestamp", ObservedMS: observedOnly},
			},
		}
		stored := v.send(t, e, "logs", src.Token, batch.json(), batch.protobuf()).Expect(200)
		header(t, stored, "Content-Type", v.contentType)
		eqBytes(t, v.name+" response", stored.Body, v.emptyResponse())

		page := e.logs("q=service%3A" + service).Expect(200)
		if page.Len("items") != 2 {
			t.Fatalf("%s: items %s", v.name, page.Text())
		}
		late, early := page.At("items.0"), page.At("items.1")
		lateID, _ := harness.At(late, "id").(string)
		earlyID, _ := harness.At(early, "id").(string)
		eqJSON(t, v.name+" observed-time row", late, map[string]any{
			"id": lateID, "timeMs": observedOnly, "level": "error", "severityText": "error",
			"service": service, "environment": "staging", "host": "box-1", "body": "no timestamp",
			"traceId": nil, "spanId": nil, "sourceId": src.ID, "sourceName": "logs-" + v.name,
		})
		eqJSON(t, v.name+" full row", early, map[string]any{
			"id": earlyID, "timeMs": at, "level": "warn", "severityText": "WARNING",
			"service": service, "environment": "staging", "host": "box-1", "body": "disk almost full",
			"traceId": hexOf(0x5b, 16), "spanId": hexOf(0xee, 8), "sourceId": src.ID, "sourceName": "logs-" + v.name,
		})
		detail := e.editor.Get("/api/logs/" + earlyID).Expect(200)
		detail.Eq("attributes", map[string]any{
			"string.attribute": "some string",
			"int.attribute":    10,
			"negative":         -3,
			"bool.attribute":   true,
			"double.attribute": 0.25,
			"password":         "[Filtered]",
		})
		detail.Eq("resource", map[string]any{
			"service.name":                service,
			"deployment.environment.name": "staging",
			"host.name":                   "box-1",
		})
		eqJSON(t, v.name+" stored", harness.At(e.sourceView(src.ID), "intake.logs.stored"), 2)
	}
}

func TestOTLPTracesWireForms(t *testing.T) {
	t.Parallel()
	e := start(t)
	for i, v := range variants {
		src := e.source("traces-" + v.name)
		service := "svc-" + v.name
		traceByte := byte(0x10 + i)
		root := serverSpan(traceByte, 1, "GET /orders/:id").route("GET", "/orders/:id").
			attr("http.response.status_code", 201).attr("tenant", "acme").attr("api_key", "s3cret").failed()
		root.StartMS = nowMS() - 4000
		root.DurationUS = 40_000
		root.Events = []spanEvent{{Name: "retry", TimeMS: root.StartMS + 5, Attributes: []attr{{"attempt", 2}}}}
		child := serverSpan(traceByte, 2, "SELECT orders").childOf(1, 3)
		child.StartMS = root.StartMS + 10
		child.DurationUS = 15_000
		batch := spanBatch{Resource: []attr{{"service.name", service}, {"host.name", "box-1"}}, Spans: []span{root, child}}

		stored := v.send(t, e, "traces", src.Token, batch.json(), batch.protobuf()).Expect(200)
		header(t, stored, "Content-Type", v.contentType)
		eqBytes(t, v.name+" response", stored.Body, v.emptyResponse())

		trace := hexOf(traceByte, 16)
		resource := map[string]any{"service.name": service, "host.name": "box-1"}
		body := e.editor.Get("/api/traces/" + trace).Expect(200)
		body.Eq("traceId", trace).Eq("truncated", false).Eq("logs", []any{}).Eq("errors", []any{})
		near(t, v.name+" startMs", body.At("startMs"), float64(root.StartMS))
		near(t, v.name+" durationMs", body.At("durationMs"), 40)
		eqJSON(t, v.name+" spans", body.At("spans"), []any{
			map[string]any{
				"spanId": hexOf(1, 8), "parentSpanId": "", "parentMissing": false, "service": service,
				"name": "GET /orders/:id", "kind": "server", "startMs": root.StartMS, "durationMs": 40,
				"status": "error", "statusMessage": "boom", "httpMethod": "GET", "httpRoute": "/orders/:id",
				"httpStatus": 201,
				"attributes": map[string]any{
					"http.request.method": "GET", "http.route": "/orders/:id",
					"http.response.status_code": 201, "tenant": "acme", "api_key": "[Filtered]",
				},
				"resource": resource,
				"events": []any{map[string]any{
					"name": "retry", "timeMs": root.StartMS + 5, "attributes": map[string]any{"attempt": 2},
				}},
				"links": []any{}, "sourceId": src.ID, "sourceName": "traces-" + v.name,
			},
			map[string]any{
				"spanId": hexOf(2, 8), "parentSpanId": hexOf(1, 8), "parentMissing": false, "service": service,
				"name": "SELECT orders", "kind": "client", "startMs": child.StartMS, "durationMs": 15,
				"status": "unset", "statusMessage": "", "httpMethod": nil, "httpRoute": nil, "httpStatus": nil,
				"attributes": map[string]any{}, "resource": resource, "events": []any{}, "links": []any{},
				"sourceId": src.ID, "sourceName": "traces-" + v.name,
			},
		})
		e.traces("q=service%3A"+service).Expect(200).Eq("items", []any{map[string]any{
			"traceId": trace, "spanId": hexOf(1, 8), "service": service, "name": "GET /orders/:id",
			"operation": "GET /orders/:id", "startMs": root.StartMS, "durationMs": 40, "status": "error",
			"httpMethod": "GET", "httpRoute": "/orders/:id", "httpStatus": 201,
			"sourceId": src.ID, "sourceName": "traces-" + v.name,
		}}).Eq("nextCursor", nil)
		eqJSON(t, v.name+" stored", harness.At(e.sourceView(src.ID), "intake.traces.stored"), 2)
	}
}

func TestOTLPPartialSuccessWireForms(t *testing.T) {
	t.Parallel()
	e := start(t, harness.Env("OWLEE_SPAN_DAILY_QUOTA", "4"))
	for _, v := range variants {
		src := e.source("quota-" + v.name)
		uri := "/api/telemetry-sources/" + src.ID
		e.editor.Send(harness.Req{Method: "PATCH", Path: uri, Body: map[string]any{"dailyQuota": 1}}).Expect(200)
		logs := logBatch{Resource: serviceResource("api"), Records: []record{newRecord(9, "a"), newRecord(9, "b")}}
		partial := v.send(t, e, "logs", src.Token, logs.json(), logs.protobuf()).Expect(200)
		header(t, partial, "Content-Type", v.contentType)
		wantLogs := partialSuccess(1, "daily log quota reached")
		if v.contentType == jsonType {
			wantLogs = []byte(`{"partialSuccess":{"errorMessage":"daily log quota reached","rejectedLogRecords":"1"}}`)
		}
		eqBytes(t, v.name+" logs partial", partial.Body, wantLogs)

		spans := spanBatch{Resource: []attr{{"service.name", "api"}}, Spans: []span{
			serverSpan(1, 1, "a"), serverSpan(1, 2, "b"), serverSpan(1, 3, "c"),
		}}
		spans.Spans[2].Trace = 0
		partial = v.send(t, e, "traces", src.Token, spans.json(), spans.protobuf()).Expect(200)
		wantSpans := partialSuccess(1, "invalid trace or span id")
		if v.contentType == jsonType {
			wantSpans = []byte(`{"partialSuccess":{"errorMessage":"invalid trace or span id","rejectedSpans":"1"}}`)
		}
		eqBytes(t, v.name+" traces partial", partial.Body, wantSpans)
	}
}

func TestOTLPErrorBodies(t *testing.T) {
	t.Parallel()
	e := start(t, harness.Env("OWLEE_OTLP_MAX_BODY_BYTES", "1024"))
	src := e.source("api")
	jsonStatus := func(code int, message string) []byte {
		return []byte(fmt.Sprintf(`{"code":%d,"message":%q}`, code, message))
	}
	check := func(label string, r *harness.Response, status int, contentType string, body []byte) {
		t.Helper()
		r.Expect(status)
		header(t, r, "Content-Type", contentType)
		eqBytes(t, label, r.Body, body)
	}
	logs := protobufLogs("api", []record{newRecord(9, "x")})
	big := make([]byte, 2048)
	for _, encoding := range []struct {
		contentType string
		status      func(int, string) []byte
	}{
		{jsonType, jsonStatus},
		{protobufType, func(code int, message string) []byte { return rpcStatus(code, message) }},
	} {
		ct := encoding.contentType
		check(ct+" wrong token", e.otlp("logs", "otlp_wrong", ct, logs), 401, ct, encoding.status(16, "invalid or missing bearer token"))
		check(ct+" no token", e.otlpWith("logs", logs, map[string]string{"Content-Type": ct, "Authorization": "Basic abc"}), 401, ct, encoding.status(16, "invalid or missing bearer token"))
		check(ct+" too large", e.otlp("logs", src.Token, ct, big), 413, ct, encoding.status(3, "body is above the size limit"))
		check(ct+" bad gzip", e.otlpWith("logs", []byte("not gzip"), map[string]string{
			"Authorization": "Bearer " + src.Token, "Content-Type": ct, "Content-Encoding": "gzip",
		}), 400, ct, encoding.status(3, "body could not be read or decompressed"))
	}
	check("text type", e.otlp("logs", src.Token, "text/plain", logs), 415, jsonType,
		jsonStatus(3, "use Content-Type application/x-protobuf or application/json"))
	e.otlp("logs", src.Token, "application/protobuf", logs).Expect(200)
	header(t, e.otlp("logs", src.Token, "Application/JSON; charset=utf-8", jsonLogs(nowMS())).Expect(200), "Content-Type", jsonType)

	bad := e.otlp("traces", src.Token, jsonType, []byte("{")).Expect(400)
	header(t, bad, "Content-Type", jsonType)
	bad.Eq("code", 3)
	if msg := bad.Str("message"); len(msg) < 32 || msg[:32] != "the body is not valid OTLP JSON:" {
		t.Fatalf("json decode message %q", msg)
	}
}

func TestOTLPRateLimits(t *testing.T) {
	t.Parallel()
	limited := func(t *testing.T, r *harness.Response) {
		t.Helper()
		r.Expect(429)
		header(t, r, "Content-Type", jsonType)
		eqBytes(t, "429 body", r.Body, []byte(`{"code":8,"message":"rate limit exceeded"}`))
		retry, err := strconv.Atoi(r.Header.Get("Retry-After"))
		if err != nil || retry < 1 || retry > 60 {
			t.Fatalf("retry-after %q", r.Header.Get("Retry-After"))
		}
	}
	t.Run("ip", func(t *testing.T) {
		t.Parallel()
		e := start(t, harness.Env("OWLEE_OTLP_RATE_IP_BURST", "2"), harness.Env("OWLEE_OTLP_RATE_IP_PER_MIN", "1"))
		src := e.source("api")
		body := jsonLogs(nowMS())
		e.otlp("logs", src.Token, jsonType, body).Expect(200)
		e.otlp("logs", "otlp_wrong", jsonType, body).Expect(401)
		limited(t, e.otlp("logs", src.Token, jsonType, body))
		limited(t, e.otlp("traces", "otlp_wrong", jsonType, body))
		eqJSON(t, "dropped", harness.At(e.sourceView(src.ID), "intake.logs.dropped"), 0)
	})
	t.Run("source", func(t *testing.T) {
		t.Parallel()
		e := start(t, harness.Env("OWLEE_OTLP_RATE_SOURCE_BURST", "2"), harness.Env("OWLEE_OTLP_RATE_SOURCE_PER_MIN", "1"))
		src := e.source("api")
		other := e.source("other")
		body := jsonLogs(nowMS())
		e.otlp("logs", src.Token, jsonType, body).Expect(200)
		e.otlp("traces", src.Token, protobufType, nil).Expect(200)
		limited(t, e.otlp("logs", src.Token, jsonType, body))
		e.otlp("logs", other.Token, jsonType, body).Expect(200)
		intake := harness.At(e.sourceView(src.ID), "intake.logs")
		eqJSON(t, "stored", harness.At(intake, "stored"), 1)
		eqJSON(t, "dropped", harness.At(intake, "dropped"), 1)
		eqJSON(t, "reason", harness.At(intake, "last_drop.reason"), "source_rate_limit")
	})
}
