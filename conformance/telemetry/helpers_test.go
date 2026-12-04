package telemetry

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/coollabsio/owlee/conformance/harness"
)

const (
	protobufType = "application/x-protobuf"
	jsonType     = "application/json"
	dayMS        = int64(86_400_000)
)

func nowMS() int64 { return time.Now().UnixMilli() }

// pb is a protobuf message under construction. Fields are appended in the
// order written, which is how protobuf encoders write declared fields.
type pb []byte

func (m *pb) tag(field, wire int) { m.uvarint(uint64(field)<<3 | uint64(wire)) }

func (m *pb) uvarint(v uint64) { *m = binary.AppendUvarint(*m, v) }

// varint writes an int32/int64/enum/bool field, skipping the zero default.
func (m *pb) varint(field int, v int64) {
	if v == 0 {
		return
	}
	m.tag(field, 0)
	m.uvarint(uint64(v))
}

func (m *pb) fixed64(field int, v uint64) {
	if v == 0 {
		return
	}
	m.tag(field, 1)
	*m = binary.LittleEndian.AppendUint64(*m, v)
}

func (m *pb) bytes(field int, b []byte) {
	if len(b) == 0 {
		return
	}
	m.tag(field, 2)
	m.uvarint(uint64(len(b)))
	*m = append(*m, b...)
}

func (m *pb) str(field int, s string) { m.bytes(field, []byte(s)) }

// msg writes an embedded message, even an empty one.
func (m *pb) msg(field int, sub pb) {
	m.tag(field, 2)
	m.uvarint(uint64(len(sub)))
	*m = append(*m, sub...)
}

// attr is one OTLP KeyValue. Value is a string, int64, int, bool, or float64.
type attr struct {
	Key   string
	Value any
}

func anyValuePB(v any) pb {
	var m pb
	switch x := v.(type) {
	case string:
		m.tag(1, 2)
		m.uvarint(uint64(len(x)))
		m = append(m, x...)
	case bool:
		m.tag(2, 0)
		if x {
			m.uvarint(1)
		} else {
			m.uvarint(0)
		}
	case int:
		m.tag(3, 0)
		m.uvarint(uint64(int64(x)))
	case int64:
		m.tag(3, 0)
		m.uvarint(uint64(x))
	case float64:
		m.tag(4, 1)
		m = binary.LittleEndian.AppendUint64(m, math.Float64bits(x))
	default:
		panic(fmt.Sprintf("unsupported attribute value %T", v))
	}
	return m
}

func anyValueJSON(v any) map[string]any {
	switch x := v.(type) {
	case string:
		return map[string]any{"stringValue": x}
	case bool:
		return map[string]any{"boolValue": x}
	case int:
		return map[string]any{"intValue": fmt.Sprint(x)}
	case int64:
		return map[string]any{"intValue": fmt.Sprint(x)}
	case float64:
		return map[string]any{"doubleValue": x}
	}
	panic(fmt.Sprintf("unsupported attribute value %T", v))
}

func keyValuesPB(m *pb, field int, attrs []attr) {
	for _, a := range attrs {
		var kv pb
		kv.str(1, a.Key)
		kv.msg(2, anyValuePB(a.Value))
		m.msg(field, kv)
	}
}

func keyValuesJSON(attrs []attr) []any {
	out := []any{}
	for _, a := range attrs {
		out = append(out, map[string]any{"key": a.Key, "value": anyValueJSON(a.Value)})
	}
	return out
}

// record is one OTLP LogRecord.
type record struct {
	Severity     int
	SeverityText string
	Body         string
	Attributes   []attr
	TimeMS       int64
	ObservedMS   int64
	TraceID      []byte
	SpanID       []byte
}

func newRecord(severity int, body string) record {
	return record{Severity: severity, Body: body, TimeMS: nowMS()}
}

func (r record) attr(key string, value any) record {
	r.Attributes = append(append([]attr{}, r.Attributes...), attr{key, value})
	return r
}

// logBatch is one ExportLogsServiceRequest with a single resource and scope.
type logBatch struct {
	Resource     []attr
	ScopeName    string
	ScopeVersion string
	Records      []record
}

func serviceResource(service string) []attr {
	return []attr{
		{"service.name", service},
		{"deployment.environment.name", "production"},
		{"host.name", "web-1"},
	}
}

func protobufLogs(service string, records []record) []byte {
	return logBatch{Resource: serviceResource(service), Records: records}.protobuf()
}

func ms2ns(ms int64) uint64 { return uint64(ms) * 1_000_000 }

func (b logBatch) protobuf() []byte {
	var resource pb
	keyValuesPB(&resource, 1, b.Resource)
	var scopeLogs pb
	if b.ScopeName != "" || b.ScopeVersion != "" {
		var scope pb
		scope.str(1, b.ScopeName)
		scope.str(2, b.ScopeVersion)
		scopeLogs.msg(1, scope)
	}
	for _, r := range b.Records {
		var rec pb
		rec.fixed64(1, ms2ns(r.TimeMS))
		rec.varint(2, int64(r.Severity))
		rec.str(3, r.SeverityText)
		rec.msg(5, anyValuePB(r.Body))
		keyValuesPB(&rec, 6, r.Attributes)
		rec.bytes(9, r.TraceID)
		rec.bytes(10, r.SpanID)
		rec.fixed64(11, ms2ns(r.ObservedMS))
		scopeLogs.msg(2, rec)
	}
	var resourceLogs pb
	resourceLogs.msg(1, resource)
	resourceLogs.msg(2, scopeLogs)
	var req pb
	req.msg(1, resourceLogs)
	return req
}

// json is the OTLP/JSON mapping: camelCase names, hex ids, int64 as strings.
func (b logBatch) json() []byte {
	records := []any{}
	for _, r := range b.Records {
		rec := map[string]any{
			"timeUnixNano":   fmt.Sprint(ms2ns(r.TimeMS)),
			"severityNumber": r.Severity,
			"body":           anyValueJSON(r.Body),
			"attributes":     keyValuesJSON(r.Attributes),
		}
		if r.ObservedMS != 0 {
			rec["observedTimeUnixNano"] = fmt.Sprint(ms2ns(r.ObservedMS))
		}
		if r.SeverityText != "" {
			rec["severityText"] = r.SeverityText
		}
		if len(r.TraceID) > 0 {
			rec["traceId"] = hex.EncodeToString(r.TraceID)
		}
		if len(r.SpanID) > 0 {
			rec["spanId"] = hex.EncodeToString(r.SpanID)
		}
		records = append(records, rec)
	}
	scope := map[string]any{"logRecords": records}
	if b.ScopeName != "" {
		scope["scope"] = map[string]any{"name": b.ScopeName, "version": b.ScopeVersion}
	}
	return mustJSON(map[string]any{"resourceLogs": []any{map[string]any{
		"resource":  map[string]any{"attributes": keyValuesJSON(b.Resource)},
		"scopeLogs": []any{scope},
	}}})
}

// jsonLogs is the logs example of the OTLP specification, with the time set.
func jsonLogs(timeMS int64) []byte {
	ns := fmt.Sprint(timeMS * 1_000_000)
	return []byte(`{"resourceLogs":[{"resource":{"attributes":[` +
		`{"key":"service.name","value":{"stringValue":"my.service"}},` +
		`{"key":"client.address","value":{"stringValue":"203.0.113.9"}}]},` +
		`"scopeLogs":[{"scope":{"name":"my.library","version":"1.0.0"},"logRecords":[{` +
		`"timeUnixNano":"` + ns + `","observedTimeUnixNano":"` + ns + `",` +
		`"severityNumber":10,"severityText":"Information",` +
		`"traceId":"5B8EFFF798038103D269B633813FC60C","spanId":"EEE19B7EC3C1B174",` +
		`"body":{"stringValue":"Example log record"},"attributes":[` +
		`{"key":"string.attribute","value":{"stringValue":"some string"}},` +
		`{"key":"int.attribute","value":{"intValue":"10"}},` +
		`{"key":"password","value":{"stringValue":"hunter2"}}]}]}]}]}`)
}

// span is one OTLP Span. Ids are one byte repeated: trace 7 is 0707...07.
type span struct {
	Trace, Span byte
	Parent      byte // 0 for none
	Name        string
	Kind        int
	StartMS     int64
	DurationUS  uint64
	Error       bool
	Attributes  []attr
	Events      []spanEvent
}

type spanEvent struct {
	Name       string
	TimeMS     int64
	Attributes []attr
}

func serverSpan(trace, id byte, name string) span {
	return span{Trace: trace, Span: id, Name: name, Kind: 2, StartMS: nowMS(), DurationUS: 10_000}
}

func (s span) route(method, route string) span {
	return s.attr("http.request.method", method).attr("http.route", route)
}

func (s span) attr(key string, value any) span {
	s.Attributes = append(append([]attr{}, s.Attributes...), attr{key, value})
	return s
}

func (s span) took(us uint64) span { s.DurationUS = us; return s }

func (s span) childOf(parent byte, kind int) span { s.Parent, s.Kind = parent, kind; return s }

func (s span) failed() span { s.Error = true; return s }

func repeat(b byte, n int) []byte { return bytes.Repeat([]byte{b}, n) }

func hexOf(b byte, n int) string { return hex.EncodeToString(repeat(b, n)) }

func protobufSpans(service string, spans []span) []byte {
	return spanBatch{Resource: []attr{
		{"service.name", service},
		{"deployment.environment.name", "production"},
	}, Spans: spans}.protobuf()
}

type spanBatch struct {
	Resource []attr
	Spans    []span
}

func (b spanBatch) protobuf() []byte {
	var resource pb
	keyValuesPB(&resource, 1, b.Resource)
	var scopeSpans pb
	for _, s := range b.Spans {
		start := ms2ns(s.StartMS)
		var m pb
		m.bytes(1, repeat(s.Trace, 16))
		m.bytes(2, repeat(s.Span, 8))
		if s.Parent != 0 {
			m.bytes(4, repeat(s.Parent, 8))
		}
		m.str(5, s.Name)
		m.varint(6, int64(s.Kind))
		m.fixed64(7, start)
		m.fixed64(8, start+s.DurationUS*1000)
		keyValuesPB(&m, 9, s.Attributes)
		for _, e := range s.Events {
			var ev pb
			ev.fixed64(1, ms2ns(e.TimeMS))
			ev.str(2, e.Name)
			keyValuesPB(&ev, 3, e.Attributes)
			m.msg(11, ev)
		}
		if s.Error {
			var status pb
			status.str(2, "boom")
			status.varint(3, 2)
			m.msg(15, status)
		}
		scopeSpans.msg(2, m)
	}
	var resourceSpans pb
	resourceSpans.msg(1, resource)
	resourceSpans.msg(2, scopeSpans)
	var req pb
	req.msg(1, resourceSpans)
	return req
}

func (b spanBatch) json() []byte {
	spans := []any{}
	for _, s := range b.Spans {
		start := ms2ns(s.StartMS)
		m := map[string]any{
			"traceId":           hex.EncodeToString(repeat(s.Trace, 16)),
			"spanId":            hex.EncodeToString(repeat(s.Span, 8)),
			"name":              s.Name,
			"kind":              s.Kind,
			"startTimeUnixNano": fmt.Sprint(start),
			"endTimeUnixNano":   fmt.Sprint(start + s.DurationUS*1000),
			"attributes":        keyValuesJSON(s.Attributes),
		}
		if s.Parent != 0 {
			m["parentSpanId"] = hex.EncodeToString(repeat(s.Parent, 8))
		}
		events := []any{}
		for _, e := range s.Events {
			events = append(events, map[string]any{
				"timeUnixNano": fmt.Sprint(ms2ns(e.TimeMS)),
				"name":         e.Name,
				"attributes":   keyValuesJSON(e.Attributes),
			})
		}
		if len(events) > 0 {
			m["events"] = events
		}
		if s.Error {
			m["status"] = map[string]any{"code": 2, "message": "boom"}
		}
		spans = append(spans, m)
	}
	return mustJSON(map[string]any{"resourceSpans": []any{map[string]any{
		"resource":   map[string]any{"attributes": keyValuesJSON(b.Resource)},
		"scopeSpans": []any{map[string]any{"spans": spans}},
	}}})
}

// partialSuccess is the protobuf Export*ServiceResponse with partial_success
// set: rejected count in field 1, message in field 2.
func partialSuccess(rejected int64, message string) []byte {
	var inner pb
	inner.varint(1, rejected)
	inner.str(2, message)
	var out pb
	out.msg(1, inner)
	return out
}

// rpcStatus is the protobuf google.rpc.Status error body.
func rpcStatus(code int, message string) []byte {
	var m pb
	m.varint(1, int64(code))
	m.str(2, message)
	return m
}

func gzipped(t *testing.T, body []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if _, err := w.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func mustJSON(v any) []byte {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return data
}

// env bundles a server, its editor, and the helpers every test uses.
type env struct {
	t      *testing.T
	s      *harness.Server
	editor *harness.Client
}

func start(t *testing.T, opts ...harness.Option) *env {
	t.Helper()
	s := harness.Start(t, opts...)
	return &env{t: t, s: s, editor: s.Editor()}
}

type source struct{ ID, Token string }

func (e *env) source(name string) source {
	e.t.Helper()
	r := e.editor.Post("/api/telemetry-sources", map[string]any{"project_id": e.editor.Project, "name": name}).Expect(200)
	token := r.Str("token")
	if !strings.HasPrefix(token, "otlp_") {
		e.t.Fatalf("token %q has no otlp_ prefix", token)
	}
	r.Eq("tokenHint", token[len(token)-4:])
	return source{ID: r.Str("id"), Token: token}
}

func (e *env) otlp(signal, token, contentType string, body []byte) *harness.Response {
	e.t.Helper()
	return e.otlpWith(signal, body, map[string]string{"Authorization": "Bearer " + token, "Content-Type": contentType})
}

func (e *env) otlpWith(signal string, body []byte, header map[string]string) *harness.Response {
	e.t.Helper()
	if body == nil {
		body = []byte{}
	}
	return e.s.Anon().Send(harness.Req{Method: "POST", Path: "/otlp/v1/" + signal, Body: body, Header: header})
}

func (e *env) spans(src source, service string, spans []span) *harness.Response {
	e.t.Helper()
	return e.otlp("traces", src.Token, protobufType, protobufSpans(service, spans)).Expect(200)
}

func (e *env) logs(query string) *harness.Response {
	e.t.Helper()
	return e.editor.Get("/api/logs?project=" + e.editor.Project + "&" + query)
}

func (e *env) traces(query string) *harness.Response {
	e.t.Helper()
	return e.editor.Get("/api/traces?project=" + e.editor.Project + "&" + query)
}

func (e *env) bodies(q string) []string {
	e.t.Helper()
	return e.column(e.logs("q="+url.QueryEscape(q)).Expect(200), "body")
}

func (e *env) traceNames(q string) []string {
	e.t.Helper()
	return e.column(e.traces("q="+url.QueryEscape(q)).Expect(200), "name")
}

func (e *env) column(r *harness.Response, key string) []string {
	e.t.Helper()
	out := []string{}
	for i := 0; i < r.Len("items"); i++ {
		out = append(out, r.Str(fmt.Sprintf("items.%d.%s", i, key)))
	}
	return out
}

func (e *env) sourceView(id string) any {
	e.t.Helper()
	list := e.editor.Get("/api/telemetry-sources?project=" + e.editor.Project).Expect(200)
	for _, item := range list.JSON.([]any) {
		if harness.At(item, "id") == id {
			return item
		}
	}
	return nil
}

// hook: sql row counts of tables the API does not expose.
func (e *env) count(query string, args ...any) int64 {
	e.t.Helper()
	var n int64
	if err := e.s.DB().QueryRow(query, args...).Scan(&n); err != nil {
		e.t.Fatalf("%s: %v", query, err)
	}
	return n
}

// prune restarts the server so the scheduler's first tick runs retention, and
// waits until done reports true.
func (e *env) prune(done func() bool) {
	e.t.Helper()
	e.s.Stop()
	// hook: sql the stopped process holds the scheduler lease for 30s; a new process has a new owner id.
	e.s.Exec("DELETE FROM scheduler_lock")
	e.s.Restart()
	// hook: wait retention runs on the scheduler's first tick after start.
	deadline := time.Now().Add(15 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			e.t.Fatal("retention did not run")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func sorted(in []string) []string {
	out := append([]string{}, in...)
	sort.Strings(out)
	return out
}

func eqStrings(t *testing.T, label string, got, want []string) {
	t.Helper()
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") || len(got) != len(want) {
		t.Fatalf("%s: got %q, want %q", label, got, want)
	}
}

func eqJSON(t *testing.T, label string, got, want any) {
	t.Helper()
	if !harness.JSONEqual(got, want) {
		t.Fatalf("%s:\n got %s\nwant %s", label, harness.Show(got), harness.Show(want))
	}
}

func eqBytes(t *testing.T, label string, got, want []byte) {
	t.Helper()
	if !bytes.Equal(got, want) {
		t.Fatalf("%s: got %x (%q), want %x (%q)", label, got, got, want, want)
	}
}

func near(t *testing.T, label string, got any, want float64) {
	t.Helper()
	n, ok := got.(json.Number)
	if !ok {
		t.Fatalf("%s: %s is not a number", label, harness.Show(got))
	}
	f, _ := n.Float64()
	if math.Abs(f-want) > 1e-6 {
		t.Fatalf("%s: got %v, want %v", label, f, want)
	}
}

func header(t *testing.T, r *harness.Response, name, want string) {
	t.Helper()
	if got := r.Header.Get(name); got != want {
		t.Fatalf("%s %s: header %s = %q, want %q", r.Method, r.Path, name, got, want)
	}
}
