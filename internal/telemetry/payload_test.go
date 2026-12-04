package telemetry

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	logscollector "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	tracecollector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"
)

const received int64 = 1_700_000_000_000

func str(text string) *commonpb.AnyValue {
	return &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: text}}
}

func kv(key string, value *commonpb.AnyValue) *commonpb.KeyValue {
	return &commonpb.KeyValue{Key: key, Value: value}
}

func ptr[T any](value T) *T { return &value }

func logRequest(res []*commonpb.KeyValue, records ...*logspb.LogRecord) *logscollector.ExportLogsServiceRequest {
	return &logscollector.ExportLogsServiceRequest{ResourceLogs: []*logspb.ResourceLogs{{
		Resource:  &resourcepb.Resource{Attributes: res},
		ScopeLogs: []*logspb.ScopeLogs{{LogRecords: records}},
	}}}
}

// logsFromProtobuf normalizes the request after a round trip through protobuf bytes, as intake does.
func logsFromProtobuf(t *testing.T, request *logscollector.ExportLogsServiceRequest) []logRow {
	t.Helper()
	body, err := proto.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := decodeLogs(body, Protobuf)
	if err != nil {
		t.Fatal(err)
	}
	return normalizeLogs(decoded, received)
}

func equal(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %#v\nwant %#v", got, want)
	}
}

func TestContentTypes(t *testing.T) {
	for _, c := range []struct {
		header string
		want   Encoding
		ok     bool
	}{
		{"application/x-protobuf", Protobuf, true},
		{"Application/JSON; charset=utf-8", JSON, true},
		{"application/protobuf", Protobuf, true},
		{"text/plain", 0, false},
	} {
		got, ok := encodingOf(c.header)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: %v %v", c.header, got, ok)
		}
	}
}

func TestCountsPointsAndDecodesSpansInJSON(t *testing.T) {
	traces := []byte(`{"resourceSpans":[{"scopeSpans":[{"spans":[
		{"traceId":"5b8efff798038103d269b633813fc60c","spanId":"eee19b7ec3c1b174","name":"a"},
		{"traceId":"not hex","spanId":"","name":"b"}]}]}]}`)
	decoded, err := decodeTraces(traces, JSON)
	if err != nil {
		t.Fatal(err)
	}
	spans := decoded.ResourceSpans[0].ScopeSpans[0].Spans
	equal(t, len(spans), 2)
	equal(t, len(spans[1].TraceId), 0)
	equal(t, fmt.Sprintf("%x", spans[0].TraceId), "5b8efff798038103d269b633813fc60c")
	metrics := []byte(`{"resourceMetrics":[{"scopeMetrics":[{"metrics":[
		{"name":"a","gauge":{"dataPoints":[{"asDouble":1.5},{"asInt":"2"}]}},
		{"name":"b","sum":{"dataPoints":[{"asInt":3}],"isMonotonic":true,"aggregationTemporality":2}}]}]}]}`)
	count, err := countPoints(metrics, JSON)
	equal(t, count, uint64(3))
	equal(t, err, nil)
	if _, err := decodeTraces([]byte("{"), JSON); err == nil || !strings.HasPrefix(err.Error(), "the body is not valid OTLP JSON: ") {
		t.Fatalf("bad JSON: %v", err)
	}
	if _, err := decodeTraces([]byte{0xff, 0xff, 0xff}, Protobuf); err == nil || !strings.HasPrefix(err.Error(), "the body is not a valid OTLP protobuf message: ") {
		t.Fatalf("bad protobuf: %v", err)
	}
}

func TestResponsesInBothEncodings(t *testing.T) {
	equal(t, string(exportResponse(Logs, JSON, 0, "")), "{}")
	equal(t, string(exportResponse(Traces, JSON, 4, "traces are not stored yet")),
		`{"partialSuccess":{"errorMessage":"traces are not stored yet","rejectedSpans":"4"}}`)
	decoded := &logscollector.ExportLogsServiceResponse{}
	if err := proto.Unmarshal(exportResponse(Logs, Protobuf, 2, "daily quota"), decoded); err != nil {
		t.Fatal(err)
	}
	equal(t, decoded.PartialSuccess.RejectedLogRecords, int64(2))
	equal(t, decoded.PartialSuccess.ErrorMessage, "daily quota")
	equal(t, len(exportResponse(Logs, Protobuf, 0, "x")), 0)
	equal(t, string(statusBody(JSON, 3, "bad")), `{"code":3,"message":"bad"}`)
	// google.rpc.Status: code 16 (field 1 varint), message "no" (field 2).
	equal(t, statusBody(Protobuf, 16, "no"), []byte{0x08, 0x10, 0x12, 0x02, 'n', 'o'})
}

func TestAProtobufRecordBecomesOneRow(t *testing.T) {
	traceID := make([]byte, 16)
	for i := range traceID {
		traceID[i] = byte(i + 1)
	}
	rows := logsFromProtobuf(t, logRequest(
		[]*commonpb.KeyValue{
			kv("service.name", str("checkout")),
			kv("deployment.environment.name", str("production")),
			kv("deployment.environment", str("ignored")),
			kv("host.name", str("web-1")),
			kv("client.address", str("203.0.113.9")),
		},
		&logspb.LogRecord{
			TimeUnixNano:         1_700_000_123_456_789_000,
			ObservedTimeUnixNano: 1_700_000_999_000_000_000,
			SeverityNumber:       17,
			SeverityText:         "ERROR",
			Body:                 str("payment failed for order 42"),
			Attributes: []*commonpb.KeyValue{
				kv("http.route", str("/checkout")),
				kv("http.status_code", &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: 502}}),
				kv("retry", &commonpb.AnyValue{Value: &commonpb.AnyValue_BoolValue{BoolValue: false}}),
				kv("ratio", &commonpb.AnyValue{Value: &commonpb.AnyValue_DoubleValue{DoubleValue: 0.25}}),
				kv("tags", &commonpb.AnyValue{Value: &commonpb.AnyValue_ArrayValue{ArrayValue: &commonpb.ArrayValue{Values: []*commonpb.AnyValue{str("a"), str("b")}}}}),
				kv("net.peer.ip", str("10.0.0.1")),
				kv("api_key", str("sk_live_123")),
			},
			TraceId: traceID,
			SpanId:  []byte{0xab, 0xab, 0xab, 0xab, 0xab, 0xab, 0xab, 0xab},
		},
	))
	equal(t, rows, []logRow{{
		timeMs:       1_700_000_123_456,
		level:        LevelError,
		severityText: "ERROR",
		service:      "checkout",
		environment:  "production",
		host:         "web-1",
		body:         "payment failed for order 42",
		traceID:      ptr("0102030405060708090a0b0c0d0e0f10"),
		spanID:       ptr("abababababababab"),
		attributes: []attributePair{
			{"http.route", "/checkout"},
			{"http.status_code", "502"},
			{"retry", "false"},
			{"ratio", "0.25"},
			{"api_key", "[Filtered]"},
		},
		attributesJSON: `{"api_key":"[Filtered]","http.route":"/checkout","http.status_code":502,"ratio":0.25,"retry":false,"tags":["a","b"]}`,
		resourceJSON:   `{"deployment.environment":"ignored","deployment.environment.name":"production","host.name":"web-1","service.name":"checkout"}`,
	}})
}

func TestAJSONRequestFromTheOTLPExampleBecomesRows(t *testing.T) {
	body := []byte(`{
	  "resourceLogs": [{
		"resource": { "attributes": [
		  { "key": "service.name", "value": { "stringValue": "my.service" } },
		  { "key": "deployment.environment", "value": { "stringValue": "staging" } }
		] },
		"scopeLogs": [{
		  "scope": { "name": "my.library", "version": "1.0.0" },
		  "logRecords": [{
			"timeUnixNano": "1544712660300000000",
			"observedTimeUnixNano": "1544712660300000000",
			"severityNumber": 10,
			"severityText": "Information",
			"traceId": "5B8EFFF798038103D269B633813FC60C",
			"spanId": "EEE19B7EC3C1B174",
			"body": { "stringValue": "Example log record" },
			"attributes": [
			  { "key": "string.attribute", "value": { "stringValue": "some string" } },
			  { "key": "boolean.attribute", "value": { "boolValue": true } },
			  { "key": "int.attribute", "value": { "intValue": "10" } },
			  { "key": "double.attribute", "value": { "doubleValue": 637.704 } },
			  { "key": "array.attribute", "value": { "arrayValue": { "values": [
				{ "stringValue": "many" }, { "stringValue": "values" } ] } } },
			  { "key": "map.attribute", "value": { "kvlistValue": { "values": [
				{ "key": "some.map.key", "value": { "stringValue": "some value" } },
				{ "key": "password", "value": { "stringValue": "hunter2" } } ] } } }
			]
		  }, {
			"observedTimeUnixNano": 1544712661000000000,
			"severityText": "warning",
			"traceId": "zz",
			"spanId": "",
			"body": { "kvlistValue": { "values": [
			  { "key": "msg", "value": { "stringValue": "Authorization: Bearer abc.def.ghi" } } ] } }
		  }]
		}]
	  }]
	}`)
	request, err := decodeLogs(body, JSON)
	if err != nil {
		t.Fatal(err)
	}
	resource := `{"deployment.environment":"staging","service.name":"my.service"}`
	equal(t, normalizeLogs(request, received), []logRow{
		{
			timeMs:       1_544_712_660_300,
			level:        LevelInfo,
			severityText: "Information",
			service:      "my.service",
			environment:  "staging",
			body:         "Example log record",
			traceID:      ptr("5b8efff798038103d269b633813fc60c"),
			spanID:       ptr("eee19b7ec3c1b174"),
			attributes: []attributePair{
				{"string.attribute", "some string"},
				{"boolean.attribute", "true"},
				{"int.attribute", "10"},
				{"double.attribute", "637.704"},
			},
			attributesJSON: `{"array.attribute":["many","values"],"boolean.attribute":true,"double.attribute":637.704,"int.attribute":10,"map.attribute":{"password":"[Filtered]","some.map.key":"some value"},"string.attribute":"some string"}`,
			resourceJSON:   resource,
		},
		{
			timeMs:         1_544_712_661_000,
			level:          LevelWarn,
			severityText:   "warning",
			service:        "my.service",
			environment:    "staging",
			body:           `{"msg":"Authorization: Bearer [Filtered]"}`,
			attributesJSON: "{}",
			resourceJSON:   resource,
		},
	})
}

func TestSeverityNumbersAndTexts(t *testing.T) {
	for _, c := range []struct {
		number int32
		text   string
		want   Level
	}{
		{1, "", LevelTrace}, {4, "", LevelTrace}, {5, "", LevelDebug}, {9, "", LevelInfo},
		{13, "", LevelWarn}, {16, "", LevelWarn}, {17, "", LevelError}, {21, "", LevelFatal},
		{24, "", LevelFatal}, {0, "WARN", LevelWarn}, {0, "err", LevelError}, {0, "CRITICAL", LevelFatal},
		{0, "debug", LevelDebug}, {0, "", LevelInfo}, {0, "verbose", LevelInfo}, {9, "error", LevelInfo},
	} {
		if got := levelOf(c.number, c.text); got != c.want {
			t.Errorf("%d %q: %v", c.number, c.text, got)
		}
	}
}

func TestFallbacksForTimeServiceAndIDs(t *testing.T) {
	rows := logsFromProtobuf(t, logRequest(nil, &logspb.LogRecord{TraceId: make([]byte, 16), SpanId: []byte{1, 1, 1, 1}}))
	equal(t, len(rows), 1)
	row := rows[0]
	equal(t, row.timeMs, received)
	equal(t, row.service, "unknown_service")
	equal(t, row.environment, "")
	equal(t, row.traceID, (*string)(nil))
	equal(t, row.spanID, (*string)(nil))
	equal(t, row.body, "")
	equal(t, row.resourceJSON, "{}")
}

func TestLimitsCutAttributesKeysValuesAndBodies(t *testing.T) {
	list := []*commonpb.KeyValue{kv(strings.Repeat("x", 200), str(strings.Repeat("é", 600)))}
	for index := range 70 {
		list = append(list, kv(fmt.Sprintf("k%02d", index), str("v")))
	}
	rows := logsFromProtobuf(t, logRequest([]*commonpb.KeyValue{kv("service.name", str("api"))},
		&logspb.LogRecord{Body: str(strings.Repeat("b", 20_000)), Attributes: list}))
	row := rows[0]
	equal(t, len(row.body), 16*1024)
	equal(t, len(row.attributes), 64)
	equal(t, row.attributes[0].key, strings.Repeat("x", 128))
	equal(t, row.attributes[0].value, strings.Repeat("é", 512))
	equal(t, row.attributes[63].key, "k62")
}

func TestNestedValuesAreScrubbed(t *testing.T) {
	rows := logsFromProtobuf(t, logRequest(nil, &logspb.LogRecord{
		Body: &commonpb.AnyValue{Value: &commonpb.AnyValue_KvlistValue{KvlistValue: &commonpb.KeyValueList{Values: []*commonpb.KeyValue{
			kv("session", str("s3cr3t")),
			kv("source.address", str("198.51.100.4")),
			kv("n", &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: -3}}),
		}}}},
		Attributes: []*commonpb.KeyValue{kv("note", str("card 4111 1111 1111 1111 used"))},
	}))
	equal(t, rows[0].body, `{"n":-3,"session":"[Filtered]"}`)
	equal(t, rows[0].attributes, []attributePair{{"note", "card [Filtered] used"}})
}

func spanRequest(res []*commonpb.KeyValue, spans ...*tracepb.Span) *tracecollector.ExportTraceServiceRequest {
	return &tracecollector.ExportTraceServiceRequest{ResourceSpans: []*tracepb.ResourceSpans{{
		Resource:   &resourcepb.Resource{Attributes: res},
		ScopeSpans: []*tracepb.ScopeSpans{{Spans: spans}},
	}}}
}

func spansFromProtobuf(t *testing.T, request *tracecollector.ExportTraceServiceRequest) ([]spanRow, uint64) {
	t.Helper()
	body, err := proto.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := decodeTraces(body, Protobuf)
	if err != nil {
		t.Fatal(err)
	}
	rows, invalid := normalizeSpans(decoded, received)
	return rows, invalid
}

func repeated(b byte, n int) []byte { return []byte(strings.Repeat(string([]byte{b}), n)) }

func TestAProtobufServerSpanBecomesOneRow(t *testing.T) {
	traceID := make([]byte, 16)
	for i := range traceID {
		traceID[i] = byte(i + 1)
	}
	rows, invalid := spansFromProtobuf(t, spanRequest(
		[]*commonpb.KeyValue{
			kv("service.name", str("checkout")),
			kv("deployment.environment", str("production")),
			kv("host.name", str("web-1")),
		},
		&tracepb.Span{
			TraceId:           traceID,
			SpanId:            repeated(0xab, 8),
			ParentSpanId:      repeated(0xcd, 8),
			Name:              "POST /checkout",
			Kind:              2,
			StartTimeUnixNano: 1_700_000_000_123_456_789,
			EndTimeUnixNano:   1_700_000_000_135_456_789,
			Attributes: []*commonpb.KeyValue{
				kv("http.request.method", str("POST")),
				kv("http.route", str("/checkout")),
				kv("http.response.status_code", &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: 502}}),
				kv("client.address", str("203.0.113.9")),
				kv("password", str("hunter2")),
			},
			Events: []*tracepb.Span_Event{{
				TimeUnixNano: 1_700_000_000_130_000_000,
				Name:         "exception",
				Attributes:   []*commonpb.KeyValue{kv("exception.message", str("Bearer abc.def.ghi"))},
			}},
			Links:  []*tracepb.Span_Link{{TraceId: repeated(0x11, 16), SpanId: repeated(0x22, 8)}, {}},
			Status: &tracepb.Status{Message: "upstream failed", Code: 2},
		},
	))
	equal(t, invalid, uint64(0))
	equal(t, rows, []spanRow{{
		traceID:       "0102030405060708090a0b0c0d0e0f10",
		spanID:        "abababababababab",
		parentSpanID:  "cdcdcdcdcdcdcdcd",
		service:       "checkout",
		environment:   "production",
		host:          "web-1",
		name:          "POST /checkout",
		kind:          kindServer,
		startUs:       1_700_000_000_123_456,
		durationUs:    12_000,
		status:        statusError,
		statusMessage: "upstream failed",
		isEntry:       true,
		httpMethod:    ptr("POST"),
		httpRoute:     ptr("/checkout"),
		httpStatus:    ptr(int64(502)),
		attributes: []attributePair{
			{"http.request.method", "POST"},
			{"http.route", "/checkout"},
			{"http.response.status_code", "502"},
			{"password", "[Filtered]"},
		},
		attributesJSON: `{"http.request.method":"POST","http.response.status_code":502,"http.route":"/checkout","password":"[Filtered]"}`,
		eventsJSON:     `[{"attributes":{"exception.message":"Bearer [Filtered]"},"name":"exception","timeMs":1700000000130.0}]`,
		linksJSON:      `[{"attributes":{},"spanId":"2222222222222222","traceId":"11111111111111111111111111111111"}]`,
		resourceJSON:   `{"deployment.environment":"production","host.name":"web-1","service.name":"checkout"}`,
	}})
	equal(t, rows[0].operation(), "POST /checkout")
}

func TestAJSONRequestWithOldHTTPKeys(t *testing.T) {
	body := []byte(`{"resourceSpans":[{"resource":{"attributes":[
		{"key":"service.name","value":{"stringValue":"api"}}]},
	  "scopeSpans":[{"spans":[
		{"traceId":"5B8EFFF798038103D269B633813FC60C","spanId":"EEE19B7EC3C1B174","name":"handler",
		 "kind":3,"startTimeUnixNano":"1544712660000000000","endTimeUnixNano":"1544712660500000000",
		 "attributes":[{"key":"http.method","value":{"stringValue":"GET"}},
					   {"key":"http.status_code","value":{"stringValue":"404"}}]},
		{"traceId":"5b8efff798038103d269b633813fc60c","spanId":"eee19b7ec3c1b175",
		 "parentSpanId":"eee19b7ec3c1b174","name":"SELECT users","kind":3,
		 "startTimeUnixNano":"1544712660100000000","endTimeUnixNano":"1544712660000000000"},
		{"traceId":"","spanId":"eee19b7ec3c1b176","name":"lost"},
		{"traceId":"5b8efff798038103d269b633813fc60c","spanId":"zz","name":"bad id"}
	  ]}]}]}`)
	request, err := decodeTraces(body, JSON)
	if err != nil {
		t.Fatal(err)
	}
	rows, invalid := normalizeSpans(request, received)
	equal(t, invalid, uint64(2))
	type summary struct {
		span, parent string
		kind         spanKind
		start, dur   int64
		entry        bool
		method       *string
		status       *int64
		operation    string
	}
	var got []summary
	for _, row := range rows {
		got = append(got, summary{row.spanID, row.parentSpanID, row.kind, row.startUs, row.durationUs, row.isEntry, row.httpMethod, row.httpStatus, row.operation()})
	}
	equal(t, got, []summary{
		{"eee19b7ec3c1b174", "", kindClient, 1_544_712_660_000_000, 500_000, true, ptr("GET"), ptr(int64(404)), "handler"},
		{"eee19b7ec3c1b175", "eee19b7ec3c1b174", kindClient, 1_544_712_660_100_000, 0, false, nil, nil, "SELECT users"},
	})
	equal(t, rows[0].traceID, "5b8efff798038103d269b633813fc60c")
	equal(t, rows[0].status, statusUnset)
	equal(t, rows[0].eventsJSON, "[]")
}

func TestOperationsAndDefaults(t *testing.T) {
	equal(t, operation("x", ptr("GET"), ptr("/a")), "GET /a")
	equal(t, operation("x", nil, ptr("/a")), "/a")
	equal(t, operation("x", ptr("GET"), nil), "x")
	var events []*tracepb.Span_Event
	for index := range 40 {
		events = append(events, &tracepb.Span_Event{Name: fmt.Sprintf("e%d", index)})
	}
	var list []*commonpb.KeyValue
	for index := range 70 {
		list = append(list, kv(fmt.Sprintf("k%02d", index), &commonpb.AnyValue{Value: &commonpb.AnyValue_BoolValue{BoolValue: true}}))
	}
	rows, _ := spansFromProtobuf(t, spanRequest(nil, &tracepb.Span{
		TraceId: repeated(1, 16), SpanId: repeated(2, 8), ParentSpanId: make([]byte, 8), Events: events, Attributes: list,
	}))
	row := rows[0]
	equal(t, row.service, "unknown_service")
	equal(t, row.kind, kindInternal)
	equal(t, row.parentSpanID, "")
	equal(t, row.isEntry, true)
	equal(t, row.startUs, received*1000)
	equal(t, len(row.attributes), 64)
	var parsed []any
	if err := json.Unmarshal([]byte(row.eventsJSON), &parsed); err != nil {
		t.Fatal(err)
	}
	equal(t, len(parsed), 32)
}

func TestBucketsAndPercentiles(t *testing.T) {
	for duration, want := range map[int64]int{0: 0, 1_000: 0, 1_001: 1, 500_000: 8, 1_000_000_000: 18, 1_000_000_001: 19} {
		if got := bucketIndex(duration); got != want {
			t.Errorf("bucketIndex(%d) = %d", duration, got)
		}
	}
	var histogram [buckets]int64
	equal(t, percentileMs(&histogram, 0.5), 0.0)
	// 10 spans in 5-10 ms, 10 in 50-100 ms.
	histogram[3], histogram[6] = 10, 10
	equal(t, percentileMs(&histogram, 0.5), 10.0)
	equal(t, percentileMs(&histogram, 0.25), 7.5)
	equal(t, percentileMs(&histogram, 0.95), 95.0)
	equal(t, percentileMs(&histogram, 1.0), 100.0)
	var slow [buckets]int64
	slow[19] = 1
	equal(t, percentileMs(&slow, 0.99), 1_000_000.0)
}

func TestFloatsKeepAFractionOrExponent(t *testing.T) {
	for value, want := range map[float64]string{
		0: "0.0", 1: "1.0", -1.5: "-1.5", 0.25: "0.25", 637.704: "637.704",
		1700000000130: "1700000000130.0", 1e16: "1e+16", 1.5e17: "1.5e+17", 1e15: "1000000000000000.0",
		0.0001: "0.0001", 0.00001: "0.00001", 1e-6: "1e-6", 1.0 / 12: "0.08333333333333333", 1.5e-7: "1.5e-7",
	} {
		if got := formatFloat(value); got != want {
			t.Errorf("formatFloat(%v) = %s, want %s", value, got, want)
		}
	}
	equal(t, jsonText(map[string]any{"b": "\x01\"\\\n<é>", "a": []any{nil, true, int64(-3)}}), `{"a":[null,true,-3],"b":"\u0001\"\\\n<é>"}`)
}

func logTerms(t *testing.T, input string) []term {
	t.Helper()
	terms, err := parseQuery(input, datasetLogs)
	if err != nil {
		t.Fatalf("%s: %v", input, err)
	}
	return terms
}

func TestParsesEveryTermKind(t *testing.T) {
	equal(t, logTerms(t, `timeout "connection reset" service:api level:>=warn http.route:/checkout -env:dev host:"web 1" trace:5B8EFFF798038103D269B633813FC60C level:Error -"health check"`), []term{
		{kind: termText, text: "timeout"},
		{kind: termText, text: "connection reset"},
		{kind: termField, field: fieldService, text: "api"},
		{kind: termLevelAtLeast, level: LevelWarn},
		{kind: termAttribute, key: "http.route", text: "/checkout"},
		{negated: true, kind: termField, field: fieldEnvironment, text: "dev"},
		{kind: termField, field: fieldHost, text: "web 1"},
		{kind: termField, field: fieldTrace, text: "5b8efff798038103d269b633813fc60c"},
		{kind: termLevel, level: LevelError},
		{negated: true, kind: termText, text: "health check"},
	})
}

func TestEmptyAndPlainInput(t *testing.T) {
	equal(t, len(logTerms(t, "")), 0)
	equal(t, len(logTerms(t, "   ")), 0)
	equal(t, logTerms(t, `"a:b" 100%_done`), []term{{kind: termText, text: "a:b"}, {kind: termText, text: "100%_done"}})
	equal(t, logTerms(t, "ratio:0.5"), []term{{kind: termAttribute, key: "ratio", text: "0.5"}})
}

func TestBadInputNamesTheTerm(t *testing.T) {
	for _, c := range []struct{ input, token, message string }{
		{"level:loud", "level:loud", "Use a level of trace, debug, info, warn, error, or fatal, optionally after `>=` in `level:loud`."},
		{"ok level:>warn", "level:>warn", "Use a level of trace, debug, info, warn, error, or fatal, optionally after `>=` in `level:>warn`."},
		{"service:", "service:", "Add a value after `:` in `service:`."},
		{"a - b", "-", "Add a term after `-` in `-`."},
		{`x "open`, `"open`, "Close the quote in `\"open`."},
		{`""`, `""`, "Add text between the quotes in `\"\"`."},
		{"trace:abc", "trace:abc", "A trace id is 32 hexadecimal characters in `trace:abc`."},
		{`service:a"b"`, `service:a"b"`, "Put quotes around the whole text or value in `service:a\"b\"`."},
	} {
		_, err := parseQuery(c.input, datasetLogs)
		equal(t, err, &queryError{token: c.token, message: c.message})
	}
	_, err := parseQuery(strings.TrimSpace(strings.Repeat("x ", maxTerms+1)), datasetLogs)
	equal(t, err.message, "Use at most 20 search terms.")
}

func TestTraceTerms(t *testing.T) {
	terms, err := parseQuery("duration:>500ms duration:>=1.5s -duration:<250us duration:<=2S status:error -kind:client kind:Server checkout service:api", datasetTraces)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, terms, []term{
		{kind: termDuration, compare: ">", durationUs: 500_000},
		{kind: termDuration, compare: ">=", durationUs: 1_500_000},
		{negated: true, kind: termDuration, compare: "<", durationUs: 250},
		{kind: termDuration, compare: "<=", durationUs: 2_000_000},
		{kind: termStatus, status: statusError},
		{negated: true, kind: termSpanKind, spanKind: kindClient},
		{kind: termSpanKind, spanKind: kindServer},
		{kind: termText, text: "checkout"},
		{kind: termField, field: fieldService, text: "api"},
	})
}

func TestEachDatasetRefusesTheTermsOfTheOther(t *testing.T) {
	duration := "Use a duration such as `duration:>500ms`, with >, >=, <, or <= and us, ms, or s"
	for _, c := range []struct {
		data           dataset
		input, message string
	}{
		{datasetTraces, "level:error", "Spans have no level. Use `status:error` in `level:error`."},
		{datasetLogs, "duration:>1s", "Use this term on traces, not logs in `duration:>1s`."},
		{datasetLogs, "-status:ok", "Use this term on traces, not logs in `-status:ok`."},
		{datasetLogs, "kind:server", "Use this term on traces, not logs in `kind:server`."},
		{datasetTraces, "duration:500ms", duration + " in `duration:500ms`."},
		{datasetTraces, "duration:>500", duration + " in `duration:>500`."},
		{datasetTraces, "duration:>-1s", duration + " in `duration:>-1s`."},
		{datasetTraces, "duration:>xms", duration + " in `duration:>xms`."},
		{datasetTraces, "duration:>0x1p3s", duration + " in `duration:>0x1p3s`."},
		{datasetTraces, "status:bad", "Use a status of unset, ok, or error in `status:bad`."},
		{datasetTraces, "kind:weird", "Use a kind of internal, server, client, producer, or consumer in `kind:weird`."},
	} {
		_, err := parseQuery(c.input, c.data)
		equal(t, err, &queryError{token: c.input, message: c.message})
	}
}
