package telemetry_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	logscollector "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	tracecollector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/apptest"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/telemetry"
)

const (
	protobufType = "application/x-protobuf"
	jsonType     = "application/json"
	dayMs        = 86_400_000
)

func nowMs() int64 { return time.Now().UnixMilli() }

type hit struct {
	status int
	header http.Header
	body   []byte
}

func (h hit) json(t *testing.T) any {
	t.Helper()
	var value any
	if err := json.Unmarshal(h.body, &value); err != nil {
		t.Fatalf("not JSON (%d): %s", h.status, h.body)
	}
	return value
}

type harness struct {
	t      *testing.T
	env    *apptest.Env
	editor apptest.Session
}

func newHarness(t *testing.T, env *apptest.Env) *harness {
	return &harness{t: t, env: env, editor: env.EditorSession(t)}
}

func (h *harness) send(method, path string, body []byte, headers map[string]string) hit {
	h.t.Helper()
	request, err := http.NewRequest(method, h.env.URL+path, bytes.NewReader(body))
	if err != nil {
		h.t.Fatal(err)
	}
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		h.t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		h.t.Fatal(err)
	}
	return hit{response.StatusCode, response.Header, data}
}

func (h *harness) api(session *apptest.Session, method, path, body string) hit {
	h.t.Helper()
	status, text, header := h.env.Do(h.t, session, method, path, body)
	return hit{status, header, []byte(text)}
}

func (h *harness) editorDo(method, path, body string) hit {
	h.t.Helper()
	return h.api(&h.editor, method, path, body)
}

type source struct{ id, token string }

func (h *harness) source(name string) source {
	h.t.Helper()
	created := h.editorDo("POST", "/api/telemetry-sources",
		fmt.Sprintf(`{"project_id":%q,"name":%q}`, h.editor.ProjectID, name))
	if created.status != 200 {
		h.t.Fatalf("create source: %d %s", created.status, created.body)
	}
	body := created.json(h.t).(map[string]any)
	token := body["token"].(string)
	if !strings.HasPrefix(token, "otlp_") || body["tokenHint"] != token[len(token)-4:] {
		h.t.Fatalf("token %q hint %v", token, body["tokenHint"])
	}
	return source{body["id"].(string), token}
}

func (h *harness) otlp(signal, token, contentType string, body []byte) hit {
	h.t.Helper()
	return h.send("POST", "/otlp/v1/"+signal, body, map[string]string{
		"Authorization": "Bearer " + token,
		"Content-Type":  contentType,
	})
}

func (h *harness) logs(query string) hit {
	h.t.Helper()
	return h.editorDo("GET", fmt.Sprintf("/api/logs?project=%s&%s", h.editor.ProjectID, query), "")
}

func (h *harness) bodies(q string) []string {
	h.t.Helper()
	page := h.logs("q=" + url.QueryEscape(q))
	if page.status != 200 {
		h.t.Fatalf("%s: %d %s", q, page.status, page.body)
	}
	return field(h.t, page.json(h.t), "items", "body")
}

func (h *harness) traces(query string) hit {
	h.t.Helper()
	return h.editorDo("GET", fmt.Sprintf("/api/traces?project=%s&%s", h.editor.ProjectID, query), "")
}

func (h *harness) traceNames(q string) []string {
	h.t.Helper()
	page := h.traces("q=" + url.QueryEscape(q))
	if page.status != 200 {
		h.t.Fatalf("%s: %d %s", q, page.status, page.body)
	}
	return field(h.t, page.json(h.t), "items", "name")
}

func (h *harness) count(query, id string) int64 {
	h.t.Helper()
	var n int64
	if err := h.env.App.DB.QueryRowContext(context.Background(), query, id).Scan(&n); err != nil {
		h.t.Fatal(err)
	}
	return n
}

func (h *harness) sourceView(id string) any {
	h.t.Helper()
	list := h.editorDo("GET", "/api/telemetry-sources?project="+h.editor.ProjectID.String(), "")
	if list.status != 200 {
		h.t.Fatalf("list: %d", list.status)
	}
	for _, item := range list.json(h.t).([]any) {
		if item.(map[string]any)["id"] == id {
			return item
		}
	}
	return nil
}

func (h *harness) prune(spansBeforeMs, rollupsBeforeMs int64) {
	h.t.Helper()
	if err := telemetry.Prune(context.Background(), h.env.App.DB, telemetry.Cutoffs{
		LogsBeforeMs:        spansBeforeMs,
		SpansBeforeUs:       spansBeforeMs * 1000,
		RollupsBeforeMinute: int64(math.Floor(float64(rollupsBeforeMs) / 60_000)),
	}); err != nil {
		h.t.Fatal(err)
	}
}

// field lists one string field of each item of an array at key.
func field(t *testing.T, value any, key, name string) []string {
	t.Helper()
	out := []string{}
	for _, item := range value.(map[string]any)[key].([]any) {
		out = append(out, item.(map[string]any)[name].(string))
	}
	return out
}

func get(value any, path ...any) any {
	for _, step := range path {
		switch key := step.(type) {
		case string:
			object, _ := value.(map[string]any)
			value = object[key]
		case int:
			array, _ := value.([]any)
			if key >= len(array) {
				return nil
			}
			value = array[key]
		}
	}
	return value
}

func mustJSON(t *testing.T, text string) any {
	t.Helper()
	var value any
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func equal(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %#v\nwant %#v", got, want)
	}
}

func near(t *testing.T, got any, want float64) {
	t.Helper()
	number, ok := got.(float64)
	if !ok || math.Abs(number-want) > 1e-6 {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func sorted(items []string) []string {
	items = slices.Clone(items)
	slices.Sort(items)
	return items
}

func str(text string) *commonpb.AnyValue {
	return &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: text}}
}

func integer(n int64) *commonpb.AnyValue {
	return &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: n}}
}

func boolean(b bool) *commonpb.AnyValue {
	return &commonpb.AnyValue{Value: &commonpb.AnyValue_BoolValue{BoolValue: b}}
}

func kv(key string, value *commonpb.AnyValue) *commonpb.KeyValue {
	return &commonpb.KeyValue{Key: key, Value: value}
}

func repeated(b byte, n int) []byte { return bytes.Repeat([]byte{b}, n) }

func hexOf(b byte, n int) string { return strings.Repeat(fmt.Sprintf("%02x", b), n) }

// record is one log record: severity number, body, attributes, and time in Unix milliseconds.
type record struct {
	severity   int32
	body       string
	attributes []*commonpb.KeyValue
	timeMs     int64
	traceID    []byte
}

func newRecord(severity int32, body string, attributes ...*commonpb.KeyValue) record {
	return record{severity: severity, body: body, attributes: attributes, timeMs: nowMs()}
}

// protobufLogs is an ExportLogsServiceRequest built with the generated types, as an SDK sends it.
func protobufLogs(t *testing.T, service string, records ...record) []byte {
	t.Helper()
	var list []*logspb.LogRecord
	for _, r := range records {
		list = append(list, &logspb.LogRecord{
			TimeUnixNano:   uint64(r.timeMs) * 1_000_000,
			SeverityNumber: logspb.SeverityNumber(r.severity),
			Body:           str(r.body),
			Attributes:     r.attributes,
			TraceId:        r.traceID,
		})
	}
	body, err := proto.Marshal(&logscollector.ExportLogsServiceRequest{ResourceLogs: []*logspb.ResourceLogs{{
		Resource: &resourcepb.Resource{Attributes: []*commonpb.KeyValue{
			kv("service.name", str(service)),
			kv("deployment.environment.name", str("production")),
			kv("host.name", str("web-1")),
		}},
		ScopeLogs: []*logspb.ScopeLogs{{LogRecords: list}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// jsonLogs is the logs example of the OTLP specification, with the time set to timeMs.
func jsonLogs(timeMs int64) []byte {
	nanos := strconv.FormatInt(timeMs*1_000_000, 10)
	return []byte(`{"resourceLogs":[{"resource":{"attributes":[
	  {"key":"service.name","value":{"stringValue":"my.service"}},
	  {"key":"client.address","value":{"stringValue":"203.0.113.9"}}]},
	 "scopeLogs":[{"scope":{"name":"my.library","version":"1.0.0"},"logRecords":[{
	  "timeUnixNano":"` + nanos + `","observedTimeUnixNano":"` + nanos + `",
	  "severityNumber":10,"severityText":"Information",
	  "traceId":"5B8EFFF798038103D269B633813FC60C","spanId":"EEE19B7EC3C1B174",
	  "body":{"stringValue":"Example log record"},
	  "attributes":[
	   {"key":"string.attribute","value":{"stringValue":"some string"}},
	   {"key":"int.attribute","value":{"intValue":"10"}},
	   {"key":"password","value":{"stringValue":"hunter2"}}]}]}]}]}`)
}

func gzipped(t *testing.T, body []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	writer := gzip.NewWriter(&out)
	writer.Write(body)
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestStoresProtobufJSONAndGzip(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		h := newHarness(t, env)
		src := h.source("api")
		view := h.sourceView(src.id)
		equal(t, get(view, "firstLogAt"), nil)
		equal(t, get(view, "dailyQuota"), nil)
		equal(t, get(view, "intake"), mustJSON(t, `{
			"logs": {"stored":0,"dropped":0,"last_drop":null},
			"traces": {"stored":0,"dropped":0,"last_drop":null},
			"metrics": {"stored":0,"dropped":0,"last_drop":null}}`))

		timeMs := nowMs() - 1000
		rec := newRecord(17, "payment failed", kv("http.route", str("/checkout")), kv("http.status_code", integer(502)))
		rec.timeMs = timeMs
		rec.traceID = []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
		stored := h.otlp("logs", src.token, protobufType, protobufLogs(t, "checkout", rec))
		equal(t, stored.status, 200)
		equal(t, stored.header.Get("Content-Type"), protobufType)
		equal(t, len(stored.body), 0)

		jsonTime := nowMs() - 2000
		stored = h.otlp("logs", src.token, jsonType, jsonLogs(jsonTime))
		equal(t, stored.status, 200)
		equal(t, stored.header.Get("Content-Type"), jsonType)
		equal(t, string(stored.body), "{}")

		zipped := h.send("POST", "/otlp/v1/logs", gzipped(t, protobufLogs(t, "worker", newRecord(9, "gzip body"))), map[string]string{
			"Authorization":    "bearer " + src.token,
			"Content-Type":     protobufType,
			"Content-Encoding": "gzip",
		})
		equal(t, zipped.status, 200)

		page := h.logs("")
		equal(t, page.status, 200)
		body := page.json(t)
		items := get(body, "items").([]any)
		equal(t, len(items), 3)
		equal(t, get(body, "nextCursor"), nil)
		if _, ok := get(body, "tailCursor").(string); !ok {
			t.Fatal("no tailCursor")
		}
		var first map[string]any
		for _, item := range items {
			if get(item, "service") == "checkout" {
				first = item.(map[string]any)
			}
		}
		id := first["id"].(string)
		equal(t, any(first), mustJSON(t, fmt.Sprintf(`{"id":%q,"timeMs":%d,"level":"error","severityText":"","service":"checkout",
			"environment":"production","host":"web-1","body":"payment failed","traceId":"0102030405060708090a0b0c0d0e0f10",
			"spanId":null,"sourceId":%q,"sourceName":"api"}`, id, timeMs, src.id)))
		equal(t, get(items, 0, "body"), "gzip body")

		detail := h.editorDo("GET", "/api/logs/"+id, "")
		equal(t, detail.status, 200)
		equal(t, get(detail.json(t), "attributes"), mustJSON(t, `{"http.route":"/checkout","http.status_code":502}`))
		equal(t, get(detail.json(t), "resource"), mustJSON(t, `{"deployment.environment.name":"production","host.name":"web-1","service.name":"checkout"}`))

		var fromJSON map[string]any
		for _, item := range items {
			if get(item, "service") == "my.service" {
				fromJSON = item.(map[string]any)
			}
		}
		equal(t, fromJSON["timeMs"], float64(jsonTime))
		equal(t, fromJSON["level"], "info")
		equal(t, fromJSON["traceId"], "5b8efff798038103d269b633813fc60c")
		equal(t, fromJSON["spanId"], "eee19b7ec3c1b174")
		detail = h.editorDo("GET", "/api/logs/"+fromJSON["id"].(string), "")
		equal(t, get(detail.json(t), "attributes"), mustJSON(t, `{"int.attribute":10,"password":"[Filtered]","string.attribute":"some string"}`))
		equal(t, get(detail.json(t), "resource"), mustJSON(t, `{"service.name":"my.service"}`))

		view = h.sourceView(src.id)
		equal(t, get(view, "intake", "logs", "stored"), 3.0)
		if _, ok := get(view, "firstLogAt").(string); !ok {
			t.Fatal("firstLogAt not set")
		}
		equal(t, h.count("SELECT COUNT(*) FROM log_attributes a JOIN logs l ON l.id = a.log_id WHERE l.source_id = $1", src.id), int64(5))
	})
}

func TestRefusesBadTokensBodiesAndTypes(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		env.App.Config.Ingest.OTLPMaxBodyBytes = 2048
		h := newHarness(t, env)
		src := h.source("api")
		body := protobufLogs(t, "api", newRecord(9, "hello"))

		wrong := h.otlp("logs", "otlp_wrong", protobufType, body)
		equal(t, wrong.status, 401)
		equal(t, wrong.body, append([]byte{0x08, 0x10, 0x12, 0x1f}, "invalid or missing bearer token"...))
		missing := h.send("POST", "/otlp/v1/logs", body, map[string]string{"Content-Type": protobufType})
		equal(t, missing.status, 401)
		noScheme := h.send("POST", "/otlp/v1/logs", body, map[string]string{"Content-Type": jsonType, "Authorization": src.token})
		equal(t, noScheme.status, 401)
		equal(t, string(noScheme.body), `{"code":16,"message":"invalid or missing bearer token"}`)

		equal(t, h.otlp("logs", src.token, protobufType, bytes.Repeat([]byte{0xff}, 16)).status, 400)
		bad := h.otlp("logs", src.token, jsonType, []byte(`{"resourceLogs": 5}`))
		equal(t, bad.status, 400)
		equal(t, get(bad.json(t), "code"), 3.0)
		badGzip := h.send("POST", "/otlp/v1/logs", []byte("not gzip"), map[string]string{
			"Authorization": "Bearer " + src.token, "Content-Type": protobufType, "Content-Encoding": "gzip",
		})
		equal(t, badGzip.status, 400)

		textType := h.otlp("logs", src.token, "text/plain", body)
		equal(t, textType.status, 415)
		equal(t, string(textType.body), `{"code":3,"message":"use Content-Type application/x-protobuf or application/json"}`)
		equal(t, textType.header.Get("Content-Type"), jsonType)

		large := h.otlp("logs", src.token, jsonType, bytes.Repeat([]byte{' '}, 4096))
		equal(t, large.status, 413)
		equal(t, string(large.body), `{"code":3,"message":"body is above the size limit"}`)
		// A small gzip body that inflates past the limit.
		bomb := h.send("POST", "/otlp/v1/logs", gzipped(t, bytes.Repeat([]byte{' '}, 64*1024)), map[string]string{
			"Authorization": "Bearer " + src.token, "Content-Type": jsonType, "Content-Encoding": "gzip",
		})
		equal(t, bomb.status, 413)
		equal(t, h.count("SELECT COUNT(*) FROM logs WHERE source_id = $1", src.id), int64(0))
		equal(t, get(h.sourceView(src.id), "intake", "logs", "dropped"), 5.0)
	})
}

func TestRefusesMoreThan16384LogRecordsOrSpansWith413(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		h := newHarness(t, env)
		src := h.source("api")
		const over = 16_385
		records := make([]*logspb.LogRecord, over)
		for i := range records {
			records[i] = &logspb.LogRecord{}
		}
		logs, err := proto.Marshal(&logscollector.ExportLogsServiceRequest{ResourceLogs: []*logspb.ResourceLogs{
			{ScopeLogs: []*logspb.ScopeLogs{{LogRecords: records[:over/2]}}},
			{ScopeLogs: []*logspb.ScopeLogs{{LogRecords: records[over/2:]}}},
		}})
		if err != nil {
			t.Fatal(err)
		}
		spans := make([]*tracepb.Span, over)
		for i := range spans {
			spans[i] = &tracepb.Span{}
		}
		traces, err := proto.Marshal(&tracecollector.ExportTraceServiceRequest{ResourceSpans: []*tracepb.ResourceSpans{
			{ScopeSpans: []*tracepb.ScopeSpans{{Spans: spans}}},
		}})
		if err != nil {
			t.Fatal(err)
		}
		empty := strings.TrimSuffix(strings.Repeat("{},", over), ",")
		// A struct can also be an array of its fields: [resource, scopeLogs].
		jsonLogs := []byte(`{"resourceLogs":[[null,[{"logRecords":[` + empty + `]}]]]}`)
		jsonSpans := []byte(`{"resourceSpans":[{"scopeSpans":[{"spans":[` + empty + `]}]}]}`)

		for _, refused := range []hit{
			h.otlp("logs", src.token, protobufType, logs),
			h.otlp("logs", src.token, jsonType, jsonLogs),
			h.otlp("traces", src.token, protobufType, traces),
			h.otlp("traces", src.token, jsonType, jsonSpans),
		} {
			equal(t, refused.status, 413)
		}
		equal(t, h.count("SELECT COUNT(*) FROM logs WHERE source_id = $1", src.id), int64(0))
		equal(t, h.count("SELECT COUNT(*) FROM spans WHERE source_id = $1", src.id), int64(0))

		// One item less is accepted.
		accepted := h.otlp("logs", src.token, jsonType, []byte(`{"resourceLogs":[{"scopeLogs":[{"logRecords":[`+empty[3:]+`]}]}]}`))
		equal(t, accepted.status, 200)
	})
}

// A few bytes on the wire become a whole message in memory, so a 4 MB body
// of empty attributes, array values, events or links takes hundreds of MB to
// decode.
func TestRefusesABodyOfTinyAttributesWith413(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		h := newHarness(t, env)
		src := h.source("api")
		const many = 600_000
		attributes := make([]*commonpb.KeyValue, many)
		for i := range attributes {
			attributes[i] = &commonpb.KeyValue{}
		}
		logs, err := proto.Marshal(&logscollector.ExportLogsServiceRequest{ResourceLogs: []*logspb.ResourceLogs{
			{ScopeLogs: []*logspb.ScopeLogs{{LogRecords: []*logspb.LogRecord{{Attributes: attributes}}}}},
		}})
		if err != nil {
			t.Fatal(err)
		}
		values := make([]*commonpb.AnyValue, many)
		for i := range values {
			values[i] = &commonpb.AnyValue{}
		}
		array := &commonpb.AnyValue{Value: &commonpb.AnyValue_ArrayValue{ArrayValue: &commonpb.ArrayValue{Values: values}}}
		traces, err := proto.Marshal(&tracecollector.ExportTraceServiceRequest{ResourceSpans: []*tracepb.ResourceSpans{
			{ScopeSpans: []*tracepb.ScopeSpans{{Spans: []*tracepb.Span{{Attributes: []*commonpb.KeyValue{{Key: "k", Value: array}}}}}}},
		}})
		if err != nil {
			t.Fatal(err)
		}
		jsonAttributes := strings.TrimSuffix(strings.Repeat(`{"key":""},`, many), ",")
		jsonLogs := []byte(`{"resourceLogs":[{"scopeLogs":[{"logRecords":[{"attributes":[` + jsonAttributes + `]}]}]}]}`)

		for _, refused := range []hit{
			h.otlp("logs", src.token, protobufType, logs),
			h.otlp("traces", src.token, protobufType, traces),
			h.otlp("logs", src.token, jsonType, jsonLogs),
		} {
			equal(t, refused.status, 413)
		}
		equal(t, h.count("SELECT COUNT(*) FROM logs WHERE source_id = $1", src.id), int64(0))
		equal(t, h.count("SELECT COUNT(*) FROM spans WHERE source_id = $1", src.id), int64(0))
	})
}

func TestAcceptsALargeBatchWithManyAttributes(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		h := newHarness(t, env)
		src := h.source("api")
		attributes := make([]*commonpb.KeyValue, telemetry.MaxAttributes)
		var jsonAttributes []string
		for i := range attributes {
			key := fmt.Sprintf("app.attribute_%d", i)
			attributes[i] = &commonpb.KeyValue{Key: key, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "on"}}}
			jsonAttributes = append(jsonAttributes, `{"key":"`+key+`","value":{"stringValue":"on"}}`)
		}
		records := make([]*logspb.LogRecord, 2048)
		for i := range records {
			records[i] = &logspb.LogRecord{TimeUnixNano: uint64(time.Now().UnixNano()), Attributes: attributes}
		}
		logs, err := proto.Marshal(&logscollector.ExportLogsServiceRequest{ResourceLogs: []*logspb.ResourceLogs{
			{ScopeLogs: []*logspb.ScopeLogs{{LogRecords: records}}},
		}})
		if err != nil {
			t.Fatal(err)
		}
		jsonRecord := `{"attributes":[` + strings.Join(jsonAttributes, ",") + `]}`
		jsonLogs := []byte(`{"resourceLogs":[{"scopeLogs":[{"logRecords":[` + strings.TrimSuffix(strings.Repeat(jsonRecord+",", 1024), ",") + `]}]}]}`)

		equal(t, h.otlp("logs", src.token, protobufType, logs).status, 200)
		equal(t, h.otlp("logs", src.token, jsonType, jsonLogs).status, 200)
		equal(t, h.count("SELECT COUNT(*) FROM logs WHERE source_id = $1", src.id), int64(2048+1024))
	})
}

func TestOtherWorkspacesAndMembers(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		h := newHarness(t, env)
		src := h.source("api")
		h.otlp("logs", src.token, protobufType, protobufLogs(t, "api", newRecord(9, "mine")))
		id := get(h.logs("").json(t), "items", 0, "id").(string)

		stranger := env.EditorSession(t)
		project := h.editor.ProjectID.String()
		for _, path := range []string{
			"/api/logs/" + id,
			"/api/logs?project=" + project,
			"/api/logs/facets?project=" + project,
			"/api/telemetry-sources?project=" + project,
			"/api/services?project=" + project,
			"/api/traces?project=" + project,
		} {
			equal(t, h.api(&stranger, "GET", path, "").status, 404)
		}
		equal(t, get(h.api(&stranger, "GET", "/api/logs", "").json(t), "items"), []any{})
		equal(t, string(h.api(&stranger, "GET", "/api/telemetry-sources", "").body), "[]")
		for _, c := range []struct{ method, path, body string }{
			{"PATCH", "/api/telemetry-sources/" + src.id, `{"name":"x"}`},
			{"DELETE", "/api/telemetry-sources/" + src.id, ""},
			{"POST", "/api/telemetry-sources/" + src.id + "/rotate", ""},
		} {
			equal(t, h.api(&stranger, c.method, c.path, c.body).status, 404)
		}
		created := h.api(&stranger, "POST", "/api/telemetry-sources", fmt.Sprintf(`{"project_id":%q,"name":"intruder"}`, project))
		equal(t, created.status, 404)

		member := env.MemberSession(t, h.editor.WorkspaceID)
		listed := h.api(&member, "GET", "/api/telemetry-sources?project="+project, "")
		equal(t, listed.status, 200)
		equal(t, get(listed.json(t), 0, "id"), src.id)
		if _, has := get(listed.json(t), 0).(map[string]any)["token"]; has {
			t.Fatal("token listed")
		}
		equal(t, h.api(&member, "GET", "/api/logs/"+id, "").status, 200)
		equal(t, h.api(&member, "POST", "/api/telemetry-sources", fmt.Sprintf(`{"project_id":%q,"name":"member"}`, project)).status, 403)
		equal(t, h.api(&member, "DELETE", "/api/telemetry-sources/"+src.id, "").status, 403)
		equal(t, h.api(&member, "POST", "/api/telemetry-sources/"+src.id+"/rotate", "").status, 403)
		equal(t, h.api(nil, "GET", "/api/logs", "").status, 401)
	})
}

func TestQuotaGivesPartialSuccessThen429(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		h := newHarness(t, env)
		src := h.source("api")
		patched := h.editorDo("PATCH", "/api/telemetry-sources/"+src.id, `{"dailyQuota":3}`)
		equal(t, patched.status, 200)
		equal(t, get(patched.json(t), "dailyQuota"), 3.0)
		five := []record{newRecord(9, "line"), newRecord(9, "line"), newRecord(9, "line"), newRecord(9, "line"), newRecord(9, "line")}
		partial := h.otlp("logs", src.token, protobufType, protobufLogs(t, "api", five...))
		equal(t, partial.status, 200)
		response := &logscollector.ExportLogsServiceResponse{}
		if err := proto.Unmarshal(partial.body, response); err != nil {
			t.Fatal(err)
		}
		equal(t, response.PartialSuccess.RejectedLogRecords, int64(2))
		equal(t, response.PartialSuccess.ErrorMessage, "daily log quota reached")

		full := h.otlp("logs", src.token, jsonType, jsonLogs(nowMs()))
		equal(t, full.status, 429)
		retry, err := strconv.ParseUint(full.header.Get("Retry-After"), 10, 64)
		if err != nil || retry < 1 || retry > 86_400 {
			t.Fatalf("Retry-After %q", full.header.Get("Retry-After"))
		}
		equal(t, string(full.body), `{"code":8,"message":"daily log quota reached"}`)
		equal(t, h.count("SELECT COUNT(*) FROM logs WHERE source_id = $1", src.id), int64(3))
		intake := get(h.sourceView(src.id), "intake", "logs")
		equal(t, get(intake, "stored"), 3.0)
		equal(t, get(intake, "dropped"), 3.0)
		equal(t, get(intake, "last_drop", "reason"), "daily_quota")

		// null goes back to the instance default of 1,000,000.
		patched = h.editorDo("PATCH", "/api/telemetry-sources/"+src.id, `{"dailyQuota":null}`)
		equal(t, get(patched.json(t), "dailyQuota"), nil)
		equal(t, h.otlp("logs", src.token, jsonType, jsonLogs(nowMs())).status, 200)
	})
}

func TestSearchFilters(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		h := newHarness(t, env)
		src := h.source("api")
		traced := newRecord(9, "Checkout started", kv("http.route", str("/checkout")))
		traced.traceID = repeated(0xab, 16)
		h.otlp("logs", src.token, protobufType, protobufLogs(t, "api",
			traced,
			newRecord(13, "slow query took 900ms", kv("db.system", str("postgres")), kv("retry", boolean(true))),
			newRecord(17, "connection RESET by peer", kv("http.route", str("/pay"))),
			newRecord(21, "out of memory"),
			newRecord(5, "100% done"),
		))
		h.otlp("logs", src.token, protobufType, protobufLogs(t, "worker", newRecord(17, "job failed: timeout"), newRecord(9, "100 jobs done")))

		equal(t, len(h.bodies("")), 7)
		equal(t, sorted(h.bodies("service:worker")), []string{"100 jobs done", "job failed: timeout"})
		equal(t, sorted(h.bodies("level:>=warn")), []string{"connection RESET by peer", "job failed: timeout", "out of memory", "slow query took 900ms"})
		equal(t, sorted(h.bodies("level:error")), []string{"connection RESET by peer", "job failed: timeout"})
		equal(t, h.bodies("http.route:/checkout"), []string{"Checkout started"})
		equal(t, h.bodies("retry:true"), []string{"slow query took 900ms"})
		equal(t, h.bodies("reset"), []string{"connection RESET by peer"})
		equal(t, h.bodies(`"connection reset"`), []string{"connection RESET by peer"})
		// % is a literal, not a wildcard.
		equal(t, h.bodies("100%"), []string{"100% done"})
		equal(t, h.bodies("_"), []string{})
		equal(t, sorted(h.bodies("level:>=error -service:worker")), []string{"connection RESET by peer", "out of memory"})
		equal(t, sorted(h.bodies("-http.route:/checkout service:api level:>=info")), []string{"connection RESET by peer", "out of memory", "slow query took 900ms"})
		traceID := strings.Repeat("ab", 16)
		equal(t, h.bodies("trace:"+traceID), []string{"Checkout started"})
		equal(t, len(h.bodies("-trace:"+traceID)), 6)
		equal(t, len(h.bodies("env:production host:web-1 service:api")), 5)
		equal(t, h.bodies("env:dev"), []string{})

		bad := h.logs("q=level%3Aloud")
		equal(t, bad.status, 422)
		equal(t, get(bad.json(t), "fields"), mustJSON(t, "{\"q\":\"Use a level of trace, debug, info, warn, error, or fatal, optionally after `>=` in `level:loud`.\"}"))
		now := nowMs()
		wide := h.logs(fmt.Sprintf("from=%d&to=%d", now-8*dayMs, now))
		equal(t, wide.status, 422)
		equal(t, get(wide.json(t), "fields", "to"), "Use a time range of at most 7 days.")
		backwards := h.logs(fmt.Sprintf("from=%d&to=%d", now, now-1))
		equal(t, get(backwards.json(t), "fields", "to"), "The end must be after the start.")
		equal(t, h.logs("from=abc").status, 400)
		old := h.logs(fmt.Sprintf("from=%d&to=%d", now-3*dayMs, now-2*dayMs))
		equal(t, get(old.json(t), "items"), []any{})

		first := h.logs("limit=4").json(t)
		equal(t, len(get(first, "items").([]any)), 4)
		cursor := get(first, "nextCursor").(string)
		second := h.logs("limit=4&cursor=" + cursor).json(t)
		equal(t, len(get(second, "items").([]any)), 3)
		equal(t, get(second, "nextCursor"), nil)
		ids := append(field(t, first, "items", "id"), field(t, second, "items", "id")...)
		equal(t, len(slices.Compact(sorted(ids))), 7)
		equal(t, h.logs("cursor=nope").status, 400)

		facets := h.editorDo("GET", fmt.Sprintf("/api/logs/facets?project=%s&q=-level%%3Adebug", h.editor.ProjectID), "")
		equal(t, facets.status, 200)
		equal(t, string(facets.body), `{"levels":[{"level":"trace","count":0},{"level":"debug","count":0},{"level":"info","count":2},`+
			`{"level":"warn","count":1},{"level":"error","count":2},{"level":"fatal","count":1}],`+
			`"services":[{"service":"api","count":4},{"service":"worker","count":2}],"capped":false}`)
		badFacets := h.editorDo("GET", "/api/logs/facets?q=%22open", "")
		equal(t, badFacets.status, 422)
		equal(t, get(badFacets.json(t), "fields", "q"), "Close the quote in `\"open`.")
	})
}

func TestLiveTailReturnsOnlyNewerRows(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		h := newHarness(t, env)
		src := h.source("api")
		h.otlp("logs", src.token, protobufType, protobufLogs(t, "api", newRecord(9, "before")))
		page := h.logs("").json(t)
		equal(t, len(get(page, "items").([]any)), 1)
		cursor := get(page, "tailCursor").(string)
		empty := h.logs("after=" + cursor).json(t)
		equal(t, get(empty, "items"), []any{})
		equal(t, get(empty, "tailCursor"), cursor)

		time.Sleep(5 * time.Millisecond)
		h.otlp("logs", src.token, protobufType, protobufLogs(t, "api", newRecord(9, "after one"), newRecord(17, "after two")))
		tail := h.logs("after=" + cursor)
		equal(t, tail.status, 200)
		equal(t, sorted(field(t, tail.json(t), "items", "body")), []string{"after one", "after two"})
		equal(t, get(tail.json(t), "nextCursor"), nil)
		next := get(tail.json(t), "tailCursor").(string)
		if next <= cursor {
			t.Fatalf("%s is not after %s", next, cursor)
		}
		equal(t, len(get(h.logs("after="+cursor+"&q=level%3Aerror").json(t), "items").([]any)), 1)
		equal(t, get(h.logs("after="+next).json(t), "items"), []any{})
		equal(t, h.logs("after=nope").status, 400)
	})
}

func TestLiveTailCatchesUpOnABurst(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		h := newHarness(t, env)
		src := h.source("api")
		cursor := get(h.logs("").json(t), "tailCursor").(string)
		time.Sleep(5 * time.Millisecond)
		records := []record{}
		for i := range 300 {
			r := newRecord(9, fmt.Sprintf("burst %03d", i))
			r.timeMs += int64(i)
			records = append(records, r)
		}
		h.otlp("logs", src.token, protobufType, protobufLogs(t, "api", records...))

		seen := []string{}
		for polls := 0; ; polls++ {
			if polls == 5 {
				t.Fatalf("the tail did not catch up: %d rows seen", len(seen))
			}
			page := h.logs("after=" + cursor).json(t)
			bodies := field(t, page, "items", "body")
			// Newest first within a page, as the first page.
			newestFirst := sorted(bodies)
			slices.Reverse(newestFirst)
			equal(t, bodies, newestFirst)
			seen = append(seen, bodies...)
			cursor = get(page, "tailCursor").(string)
			if get(page, "more") != true {
				break
			}
		}
		equal(t, len(seen), 300)
		equal(t, len(slices.Compact(sorted(seen))), 300)
	})
}

func TestMetricsAreRejectedInPartialSuccess(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		h := newHarness(t, env)
		src := h.source("api")
		empty := h.otlp("traces", src.token, protobufType, nil)
		equal(t, empty.status, 200)
		equal(t, len(empty.body), 0)
		metrics := []byte(`{"resourceMetrics":[{"scopeMetrics":[{"metrics":[
			{"name":"cpu","gauge":{"dataPoints":[{"asDouble":0.5,"timeUnixNano":"1"}]}}]}]}]}`)
		got := h.otlp("metrics", src.token, jsonType, metrics)
		equal(t, string(got.body), `{"partialSuccess":{"errorMessage":"metrics are not stored yet","rejectedDataPoints":"1"}}`)
		equal(t, h.otlp("metrics", "otlp_nope", jsonType, metrics).status, 401)
		intake := get(h.sourceView(src.id), "intake")
		equal(t, get(intake, "traces", "dropped"), 0.0)
		equal(t, get(intake, "metrics", "dropped"), 1.0)
		equal(t, get(intake, "metrics", "last_drop", "reason"), "unsupported")
		equal(t, get(intake, "logs", "dropped"), 0.0)
	})
}

func TestRetentionAndSourceDeletion(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		h := newHarness(t, env)
		src := h.source("api")
		old := newRecord(9, "ten days old", kv("k", str("v")))
		old.timeMs = nowMs() - 10*dayMs
		h.otlp("logs", src.token, protobufType, protobufLogs(t, "api", old, newRecord(9, "fresh", kv("k", str("v")))))
		logs := "SELECT COUNT(*) FROM logs WHERE source_id = $1"
		attributes := "SELECT COUNT(*) FROM log_attributes a JOIN logs l ON l.id = a.log_id WHERE l.source_id = $1"
		equal(t, h.count(logs, src.id), int64(2))
		h.prune(nowMs()-7*dayMs, nowMs()-90*dayMs)
		equal(t, h.count(logs, src.id), int64(1))
		equal(t, h.count(attributes, src.id), int64(1))
		equal(t, h.bodies(""), []string{"fresh"})

		deleted := h.editorDo("DELETE", "/api/telemetry-sources/"+src.id, "")
		equal(t, deleted.status, 204)
		equal(t, len(deleted.body), 0)
		equal(t, h.otlp("logs", src.token, protobufType, protobufLogs(t, "api", newRecord(9, "late"))).status, 401)
		equal(t, h.bodies(""), []string{})
		equal(t, h.sourceView(src.id), nil)
		// The name is free at once, while the old rows wait for the retention task.
		h.source("api")
		equal(t, h.count(logs, src.id), int64(1))

		h.prune(nowMs()-7*dayMs, nowMs()-90*dayMs)
		equal(t, h.count(logs, src.id), int64(0))
		equal(t, h.count("SELECT COUNT(*) FROM telemetry_sources WHERE id = $1", src.id), int64(0))
	})
}

func TestSourcesAreValidatedAndRotated(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		h := newHarness(t, env)
		src := h.source("api")
		path := "/api/telemetry-sources/" + src.id
		taken := h.editorDo("POST", "/api/telemetry-sources", fmt.Sprintf(`{"project_id":%q,"name":" api "}`, h.editor.ProjectID))
		equal(t, taken.status, 422)
		equal(t, get(taken.json(t), "fields", "name"), "A source with this name exists in the project.")
		blank := h.editorDo("PATCH", path, `{"name":"  "}`)
		equal(t, blank.status, 422)
		equal(t, get(blank.json(t), "fields", "name"), "Use a name of 1 to 120 characters.")
		zero := h.editorDo("PATCH", path, `{"dailyQuota":0}`)
		equal(t, zero.status, 422)
		equal(t, get(zero.json(t), "fields", "dailyQuota"), "Use a daily cap from 1 to 1000000000, or leave it empty to inherit.")
		equal(t, h.editorDo("PATCH", path, `{"dailyQuota":1.5}`).status, 422)
		equal(t, h.editorDo("PATCH", path, `{"dailyQuota":"3"}`).status, 422)
		equal(t, h.editorDo("PATCH", "/api/telemetry-sources/nope", `{}`).status, 404)
		renamed := h.editorDo("PATCH", path, `{"name":"edge"}`)
		equal(t, renamed.status, 200)
		equal(t, get(renamed.json(t), "name"), "edge")
		equal(t, get(renamed.json(t), "dailyQuota"), nil)
		quota := h.editorDo("PATCH", path, `{"dailyQuota":7}`)
		equal(t, get(quota.json(t), "dailyQuota"), 7.0)
		kept := h.editorDo("PATCH", path, `{"name":"edge"}`)
		equal(t, get(kept.json(t), "dailyQuota"), 7.0)

		rotated := h.editorDo("POST", path+"/rotate", "")
		equal(t, rotated.status, 200)
		token := get(rotated.json(t), "token").(string)
		if token == src.token || !strings.HasPrefix(token, "otlp_") {
			t.Fatalf("rotated token %q", token)
		}
		body := protobufLogs(t, "api", newRecord(9, "x"))
		equal(t, h.otlp("logs", src.token, protobufType, body).status, 401)
		equal(t, h.otlp("logs", token, protobufType, body).status, 200)
		equal(t, get(h.sourceView(src.id), "tokenHint"), token[len(token)-4:])
		var hash string
		if err := env.App.DB.QueryRowContext(context.Background(), "SELECT token_hash FROM telemetry_sources WHERE id = $1", src.id).Scan(&hash); err != nil {
			t.Fatal(err)
		}
		equal(t, hash, platform.HashToken(token))
	})
}

// testSpan is one span. Ids are one byte repeated: trace 7 is 0707...07.
type testSpan struct {
	trace, span byte
	parent      *byte
	name        string
	kind        int32
	startMs     int64
	durationUs  uint64
	failed      bool
	attributes  []*commonpb.KeyValue
}

// server is a server span of 10 ms that started now.
func server(trace, span byte, name string) testSpan {
	return testSpan{trace: trace, span: span, name: name, kind: 2, startMs: nowMs(), durationUs: 10_000}
}

func (s testSpan) route(method, route string) testSpan {
	s.attributes = append(s.attributes, kv("http.request.method", str(method)), kv("http.route", str(route)))
	return s
}

func (s testSpan) attribute(key string, value *commonpb.AnyValue) testSpan {
	s.attributes = append(s.attributes, kv(key, value))
	return s
}

func (s testSpan) took(us uint64) testSpan { s.durationUs = us; return s }

func (s testSpan) childOf(parent byte, kind int32) testSpan {
	s.parent, s.kind = &parent, kind
	return s
}

func (s testSpan) fail() testSpan { s.failed = true; return s }

func (s testSpan) at(startMs int64) testSpan { s.startMs = startMs; return s }

func protobufSpans(t *testing.T, service string, spans ...testSpan) []byte {
	t.Helper()
	var list []*tracepb.Span
	for _, s := range spans {
		start := uint64(s.startMs) * 1_000_000
		span := &tracepb.Span{
			TraceId:           repeated(s.trace, 16),
			SpanId:            repeated(s.span, 8),
			Name:              s.name,
			Kind:              tracepb.Span_SpanKind(s.kind),
			StartTimeUnixNano: start,
			EndTimeUnixNano:   start + s.durationUs*1000,
			Attributes:        s.attributes,
		}
		if s.parent != nil {
			span.ParentSpanId = repeated(*s.parent, 8)
		}
		if s.failed {
			span.Status = &tracepb.Status{Code: 2, Message: "boom"}
		}
		list = append(list, span)
	}
	body, err := proto.Marshal(&tracecollector.ExportTraceServiceRequest{ResourceSpans: []*tracepb.ResourceSpans{{
		Resource: &resourcepb.Resource{Attributes: []*commonpb.KeyValue{
			kv("service.name", str(service)),
			kv("deployment.environment.name", str("production")),
		}},
		ScopeSpans: []*tracepb.ScopeSpans{{Spans: list}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func (h *harness) spans(src source, service string, spans ...testSpan) hit {
	h.t.Helper()
	got := h.otlp("traces", src.token, protobufType, protobufSpans(h.t, service, spans...))
	if got.status != 200 {
		h.t.Fatalf("spans: %d %s", got.status, got.body)
	}
	return got
}

func (h *harness) rollup(src source, operation string) [2]int64 {
	h.t.Helper()
	var n, e *int64
	if err := h.env.App.DB.QueryRowContext(context.Background(),
		"SELECT CAST(SUM(count) AS BIGINT) AS n, CAST(SUM(errors) AS BIGINT) AS e FROM span_rollups WHERE source_id = $1 AND operation = $2",
		src.id, operation).Scan(&n, &e); err != nil {
		h.t.Fatal(err)
	}
	if n == nil {
		return [2]int64{}
	}
	return [2]int64{*n, *e}
}

func TestSpansAreStoredOnceAndCountedOnce(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		h := newHarness(t, env)
		src := h.source("api")
		spans := func() []testSpan {
			return []testSpan{
				server(1, 1, "GET /checkout").route("GET", "/checkout").attribute("tenant", str("acme")).fail(),
				server(1, 2, "SELECT orders").childOf(1, 3),
			}
		}
		first := h.spans(src, "checkout", spans()...)
		equal(t, len(first.body), 0)
		count := "SELECT COUNT(*) FROM spans WHERE source_id = $1"
		attributes := "SELECT COUNT(*) FROM span_attributes WHERE source_id = $1"
		equal(t, h.count(count, src.id), int64(2))
		equal(t, h.count(attributes, src.id), int64(3))
		equal(t, h.rollup(src, ""), [2]int64{1, 1})
		equal(t, h.rollup(src, "GET /checkout"), [2]int64{1, 1})

		// A retry of the same request, and a request with a known span, a new one, and the new one again.
		h.spans(src, "checkout", spans()...)
		h.spans(src, "checkout",
			server(1, 1, "GET /checkout").route("GET", "/checkout"),
			server(2, 1, "GET /checkout").route("GET", "/checkout"),
			server(2, 1, "GET /checkout").route("GET", "/checkout"),
		)
		equal(t, h.count(count, src.id), int64(3))
		equal(t, h.count(attributes, src.id), int64(5))
		equal(t, h.rollup(src, ""), [2]int64{2, 1})
		equal(t, h.rollup(src, "GET /checkout"), [2]int64{2, 1})
		var kind, status, environment string
		var isEntry, durationUs int64
		var method, route *string
		if err := env.App.DB.QueryRowContext(context.Background(),
			"SELECT kind, status, is_entry, http_method, http_route, duration_us, environment FROM spans WHERE source_id = $1 AND span_id = $2",
			src.id, hexOf(2, 8)).Scan(&kind, &status, &isEntry, &method, &route, &durationUs, &environment); err != nil {
			t.Fatal(err)
		}
		equal(t, []any{kind, status, isEntry, method, durationUs, environment}, []any{"client", "unset", int64(0), (*string)(nil), int64(10_000), "production"})

		// A span with an invalid id is dropped and reported. JSON works too.
		body := fmt.Sprintf(`{"resourceSpans":[{"scopeSpans":[{"spans":[
			{"traceId":"%s","spanId":"%s","name":"from json","kind":2,"startTimeUnixNano":"%d","endTimeUnixNano":"%d"},
			{"traceId":"nothex","spanId":"0101010101010101","name":"lost"}]}]}]}`,
			hexOf(3, 16), hexOf(3, 8), nowMs()*1_000_000, nowMs()*1_000_000+5_000_000)
		got := h.otlp("traces", src.token, jsonType, []byte(body))
		equal(t, got.status, 200)
		equal(t, string(got.body), `{"partialSuccess":{"errorMessage":"invalid trace or span id","rejectedSpans":"1"}}`)
		equal(t, h.count(count, src.id), int64(4))
		intake := get(h.sourceView(src.id), "intake", "traces")
		equal(t, get(intake, "stored"), 8.0)
		equal(t, get(intake, "dropped"), 1.0)
		equal(t, get(intake, "last_drop", "reason"), "malformed")
		equal(t, h.otlp("traces", src.token, jsonType, []byte("{")).status, 400)
	})
}

func TestServicesAndPercentiles(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		h := newHarness(t, env)
		src := h.source("api")
		var spans []testSpan
		for index := range byte(5) {
			spans = append(spans, server(10+index, 1, "GET /checkout").route("GET", "/checkout").took(8_000))
		}
		for index := range byte(5) {
			span := server(20+index, 1, "GET /checkout").route("GET", "/checkout").took(80_000)
			if index == 0 {
				span = span.fail()
			}
			spans = append(spans, span)
		}
		spans = append(spans,
			server(30, 1, "pay").route("POST", "/pay").took(300_000),
			server(31, 1, "pay").route("POST", "/pay").took(300_000),
			// A client span is not a request into the service.
			server(31, 2, "charge").childOf(1, 3).took(290_000),
		)
		h.spans(src, "checkout", spans...)
		h.spans(src, "billing", server(40, 1, "invoice"))

		list := h.editorDo("GET", "/api/services?project="+h.editor.ProjectID.String(), "")
		equal(t, list.status, 200)
		items := get(list.json(t), "items").([]any)
		equal(t, len(items), 2)
		checkout := items[0]
		equal(t, get(checkout, "service"), "checkout")
		equal(t, get(checkout, "sourceId"), src.id)
		equal(t, get(checkout, "sourceName"), "api")
		equal(t, get(checkout, "requests"), 12.0)
		equal(t, get(checkout, "errors"), 1.0)
		near(t, get(checkout, "errorRate"), 1.0/12)
		// 5 in 5-10 ms, 5 in 50-100 ms, 2 in 250-500 ms, interpolated inside the bucket.
		near(t, get(checkout, "p50Ms"), 60)
		near(t, get(checkout, "p95Ms"), 425)
		near(t, get(checkout, "p99Ms"), 485)
		equal(t, get(items, 1, "service"), "billing")
		equal(t, get(items, 1, "requests"), 1.0)
		if !strings.Contains(string(list.body), `"requests":1,"errors":0,"errorRate":0.0,"p50Ms":7.5,"p95Ms":9.75,"p99Ms":9.95}`) {
			t.Fatalf("floats are not printed as FormatF64 prints them: %s", list.body)
		}

		to := nowMs() + 60_000
		from := to - 30*60_000
		detail := h.editorDo("GET", fmt.Sprintf("/api/services/checkout?from=%d&to=%d", from, to), "")
		equal(t, detail.status, 200)
		body := detail.json(t)
		equal(t, get(body, "service"), "checkout")
		equal(t, get(body, "sourceId"), src.id)
		equal(t, get(body, "bucketMs"), 60_000.0)
		series := get(body, "series").([]any)
		equal(t, len(series), 31)
		equal(t, get(series, 0, "t"), float64(from/60_000*60_000))
		var requests float64
		for _, point := range series {
			requests += get(point, "requests").(float64)
		}
		equal(t, requests, 12.0)
		operations := get(body, "operations").([]any)
		equal(t, len(operations), 2)
		equal(t, get(operations, 0, "operation"), "GET /checkout")
		equal(t, get(operations, 0, "requests"), 10.0)
		near(t, get(operations, 0, "errorRate"), 0.1)
		equal(t, get(operations, 1, "operation"), "POST /pay")
		// Both spans are in the 250-500 ms bucket; the median is its middle.
		near(t, get(operations, 1, "p50Ms"), 375)

		wide := h.editorDo("GET", "/api/services/checkout", "").json(t)
		equal(t, get(wide, "bucketMs"), 5*60_000.0)
		if len(get(wide, "series").([]any)) > 300 {
			t.Fatal("more than 300 points")
		}

		// Two sources with the service: the page must name one.
		other := h.source("edge")
		h.spans(other, "checkout", server(50, 1, "GET /"))
		ambiguous := h.editorDo("GET", "/api/services/checkout", "")
		equal(t, ambiguous.status, 422)
		equal(t, get(ambiguous.json(t), "fields", "source"), "More than one source has this service. Choose a source.")
		named := h.editorDo("GET", "/api/services/checkout?source="+other.id, "")
		equal(t, named.status, 200)
		equal(t, get(named.json(t), "operations", 0, "requests"), 1.0)
		equal(t, h.editorDo("GET", "/api/services/nothing", "").status, 404)
		equal(t, h.editorDo("GET", "/api/services/checkout?source=nope", "").status, 404)
		equal(t, h.editorDo("GET", fmt.Sprintf("/api/services?from=%d&to=%d", to-91*dayMs, to), "").status, 422)

		// Another workspace sees none of it.
		stranger := env.EditorSession(t)
		equal(t, get(h.api(&stranger, "GET", "/api/services", "").json(t), "items"), []any{})
		for _, path := range []string{
			"/api/services/checkout",
			"/api/services/checkout?source=" + src.id,
			"/api/services?project=" + h.editor.ProjectID.String(),
		} {
			equal(t, h.api(&stranger, "GET", path, "").status, 404)
		}
	})
}

func TestOperationsPastTheCapGoToOther(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		h := newHarness(t, env)
		src := h.source("api")
		var spans []testSpan
		for index := range 205 {
			spans = append(spans, server(byte(index+1), 1, fmt.Sprintf("op %03d", index)))
		}
		h.spans(src, "api", spans...)
		operations := get(h.editorDo("GET", "/api/services/api", "").json(t), "operations").([]any)
		equal(t, len(operations), 201)
		for _, operation := range operations {
			if get(operation, "operation") == "(other)" {
				equal(t, get(operation, "requests"), 5.0)
			}
		}
		equal(t, h.rollup(src, ""), [2]int64{205, 0})
	})
}

func TestTraceListFilters(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		h := newHarness(t, env)
		src := h.source("api")
		slow := server(1, 1, "GET /slow").route("GET", "/slow").attribute("tenant", str("acme")).took(800_000).fail()
		slow.startMs -= 2_000
		fast := server(2, 1, "GET /fast").route("GET", "/fast").attribute("tenant", str("beta")).took(20_000)
		child := server(2, 2, "SELECT").childOf(1, 3)
		worker := server(3, 1, "process job").childOf(9, 5)
		worker.startMs -= 1_000
		h.spans(src, "api", slow, fast, child, worker)

		all := h.traces("").json(t)
		first := get(all, "items", 0)
		equal(t, get(first, "traceId"), hexOf(2, 16))
		equal(t, get(first, "spanId"), hexOf(1, 8))
		equal(t, get(first, "service"), "api")
		equal(t, get(first, "operation"), "GET /fast")
		equal(t, get(first, "status"), "unset")
		equal(t, get(first, "httpMethod"), "GET")
		equal(t, get(first, "httpRoute"), "/fast")
		equal(t, get(first, "httpStatus"), nil)
		near(t, get(first, "durationMs"), 20)
		if get(first, "startMs").(float64) <= 0 {
			t.Fatal("startMs")
		}
		equal(t, get(first, "sourceId"), src.id)
		equal(t, get(first, "sourceName"), "api")
		equal(t, get(all, "nextCursor"), nil)
		equal(t, h.traceNames(""), []string{"GET /fast", "process job", "GET /slow"})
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
			equal(t, h.traceNames(c.q), c.want)
		}
		level := h.traces("q=level:error")
		equal(t, level.status, 422)
		equal(t, get(level.json(t), "fields", "q"), "Spans have no level. Use `status:error` in `level:error`.")
		equal(t, h.logs("q="+url.QueryEscape("duration:>1s")).status, 422)

		page := h.traces("limit=2").json(t)
		equal(t, len(get(page, "items").([]any)), 2)
		next := h.traces("limit=2&cursor=" + get(page, "nextCursor").(string)).json(t)
		equal(t, len(get(next, "items").([]any)), 1)
		equal(t, get(next, "items", 0, "name"), "GET /slow")
		equal(t, get(next, "nextCursor"), nil)
		short := app.IntCursor(1, "abc").Encode()
		equal(t, h.traces("cursor="+short).status, 400)

		old := h.traces(fmt.Sprintf("from=%d&to=%d", nowMs()-dayMs, nowMs()-dayMs+1000)).json(t)
		equal(t, get(old, "items"), []any{})
		stranger := env.EditorSession(t)
		equal(t, get(h.api(&stranger, "GET", "/api/traces", "").json(t), "items"), []any{})
	})
}

// errorEvent stores an error event of a new app in the editor's project and returns its id.
func (h *harness) errorEvent(appID, traceID string) string {
	h.t.Helper()
	ctx := context.Background()
	db := h.env.App.DB
	if appID != "" {
		var exists int64
		db.QueryRowContext(ctx, "SELECT COUNT(*) FROM error_apps WHERE id = $1", appID).Scan(&exists)
		if exists == 0 {
			if _, err := db.ExecContext(ctx, "INSERT INTO error_apps (id, project_id, name, slug, public_key, platform, created_at) VALUES ($1, $2, $3, $4, $5, $6, $7)",
				appID, h.editor.ProjectID.String(), "Shop", "shop-"+appID, "key-"+appID, "node", "2026-11-25T00:00:00.000Z"); err != nil {
				h.t.Fatal(err)
			}
		}
	}
	issueID, eventID := platform.NewID().String(), platform.NewID().String()
	stamp := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	if _, err := db.ExecContext(ctx, "INSERT INTO issues (id, app_id, fingerprint, title, status, level, first_seen, last_seen) VALUES ($1, $2, $3, $4, $5, $6, $7, $7)",
		issueID, appID, issueID, "Error: card declined", "unresolved", "error", stamp); err != nil {
		h.t.Fatal(err)
	}
	var trace any
	if traceID != "" {
		trace = traceID
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO events (id, app_id, issue_id, timestamp, level, title, payload, trace_id) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)",
		eventID, appID, issueID, stamp, "error", "Error: card declined", "{}", trace); err != nil {
		h.t.Fatal(err)
	}
	return eventID
}

func TestTraceDetailWithLogsAndErrors(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		h := newHarness(t, env)
		src := h.source("api")
		trace := hexOf(0xa7, 16)
		base := nowMs()
		h.spans(src, "checkout",
			server(0xa7, 1, "GET /checkout").route("GET", "/checkout").took(50_000).at(base-100),
			server(0xa7, 2, "SELECT").childOf(1, 3).at(base),
			// Its parent never arrives.
			server(0xa7, 3, "late").childOf(9, 1).at(base-50),
		)
		log := newRecord(17, "payment failed")
		log.traceID = repeated(0xa7, 16)
		h.otlp("logs", src.token, protobufType, protobufLogs(t, "checkout", log, newRecord(9, "other")))
		appID := platform.NewID().String()
		eventID := h.errorEvent(appID, trace)
		h.errorEvent(appID, "")

		got := h.editorDo("GET", "/api/traces/"+strings.ToUpper(trace), "")
		equal(t, got.status, 200)
		body := got.json(t)
		equal(t, get(body, "traceId"), trace)
		equal(t, get(body, "truncated"), false)
		near(t, get(body, "startMs"), float64(base-100))
		near(t, get(body, "durationMs"), 110)
		spans := get(body, "spans").([]any)
		equal(t, field(t, body, "spans", "spanId"), []string{hexOf(1, 8), hexOf(3, 8), hexOf(2, 8)})
		root := spans[0]
		equal(t, get(root, "parentSpanId"), "")
		equal(t, get(root, "parentMissing"), false)
		equal(t, get(root, "kind"), "server")
		equal(t, get(root, "status"), "unset")
		equal(t, get(root, "statusMessage"), "")
		equal(t, get(root, "httpRoute"), "/checkout")
		equal(t, get(root, "attributes", "http.route"), "/checkout")
		equal(t, get(root, "resource", "service.name"), "checkout")
		equal(t, get(root, "events"), []any{})
		equal(t, get(root, "links"), []any{})
		equal(t, get(root, "sourceName"), "api")
		equal(t, get(spans, 2, "parentMissing"), false)
		equal(t, get(spans, 2, "parentSpanId"), hexOf(1, 8))
		equal(t, get(spans, 1, "parentMissing"), true)
		logs := get(body, "logs").([]any)
		equal(t, len(logs), 1)
		equal(t, get(logs, 0, "body"), "payment failed")
		equal(t, get(logs, 0, "traceId"), trace)
		equal(t, get(logs, 0, "sourceName"), "api")
		errors := get(body, "errors").([]any)
		equal(t, len(errors), 1)
		equal(t, get(errors, 0, "eventId"), eventID)
		equal(t, get(errors, 0, "title"), "Error: card declined")
		equal(t, get(errors, 0, "level"), "error")
		equal(t, get(errors, 0, "appId"), appID)
		has, err := telemetry.TraceHasSpans(context.Background(), env.App.DB, h.editor.WorkspaceID, app.AllProjects, trace)
		equal(t, []any{has, err}, []any{true, nil})
		has, _ = telemetry.TraceHasSpans(context.Background(), env.App.DB, h.editor.WorkspaceID, app.OnlyProjects(h.editor.ProjectID), trace)
		equal(t, has, true)
		has, _ = telemetry.TraceHasSpans(context.Background(), env.App.DB, h.editor.WorkspaceID, app.OnlyProjects(), trace)
		equal(t, has, false)

		// Errors alone are enough for the page; an unknown trace is 404.
		other := hexOf(8, 16)
		h.errorEvent(appID, other)
		errorsOnly := h.editorDo("GET", "/api/traces/"+other, "")
		equal(t, errorsOnly.status, 200)
		equal(t, get(errorsOnly.json(t), "spans"), []any{})
		equal(t, len(get(errorsOnly.json(t), "errors").([]any)), 1)
		equal(t, get(errorsOnly.json(t), "startMs"), 0.0)
		has, _ = telemetry.TraceHasSpans(context.Background(), env.App.DB, h.editor.WorkspaceID, app.AllProjects, other)
		equal(t, has, false)
		equal(t, h.editorDo("GET", "/api/traces/"+hexOf(9, 16), "").status, 404)
		equal(t, h.editorDo("GET", "/api/traces/nothex", "").status, 404)

		// Another workspace gets 404.
		stranger := env.EditorSession(t)
		for _, path := range []string{"/api/traces/" + trace, "/api/traces/" + other, "/api/traces?project=" + h.editor.ProjectID.String()} {
			equal(t, h.api(&stranger, "GET", path, "").status, 404)
		}
		has, _ = telemetry.TraceHasSpans(context.Background(), env.App.DB, stranger.WorkspaceID, app.AllProjects, trace)
		equal(t, has, false)
		member := env.MemberSession(t, h.editor.WorkspaceID)
		equal(t, h.api(&member, "GET", "/api/traces/"+trace, "").status, 200)
		equal(t, len(get(h.api(&member, "GET", "/api/traces/"+trace, "").json(t), "errors").([]any)), 1)

		// A token sees the error events only with errors:read.
		telemetryOnly := h.bearer(h.token(`["telemetry:read"]`, ""), "GET", "/api/traces/"+trace, "")
		equal(t, telemetryOnly.status, 200)
		equal(t, len(get(telemetryOnly.json(t), "spans").([]any)), 3)
		equal(t, get(telemetryOnly.json(t), "errors"), []any{})
		equal(t, h.bearer(h.token(`["telemetry:read"]`, ""), "GET", "/api/traces/"+other, "").status, 404)
		withErrors := h.bearer(h.token(`["telemetry:read","errors:read"]`, ""), "GET", "/api/traces/"+trace, "")
		equal(t, get(withErrors.json(t), "errors", 0, "eventId"), eventID)

		// A deleted source hides its spans at once.
		h.editorDo("DELETE", "/api/telemetry-sources/"+src.id, "")
		has, _ = telemetry.TraceHasSpans(context.Background(), env.App.DB, h.editor.WorkspaceID, app.AllProjects, trace)
		equal(t, has, false)
		after := h.editorDo("GET", "/api/traces/"+trace, "").json(t)
		equal(t, get(after, "spans"), []any{})
		equal(t, get(after, "logs"), []any{})
		equal(t, len(get(after, "errors").([]any)), 1)
	})
}

func TestLogsOnlyTraceStartsAtTheFirstLog(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		h := newHarness(t, env)
		src := h.source("api")
		log := newRecord(9, "alone")
		log.traceID = repeated(0x5c, 16)
		h.otlp("logs", src.token, protobufType, protobufLogs(t, "api", log))
		got := h.editorDo("GET", "/api/traces/"+hexOf(0x5c, 16), "")
		equal(t, got.status, 200)
		if !strings.Contains(string(got.body), fmt.Sprintf(`"startMs":%d.0,"durationMs":0.0,"truncated":false,"spans":[],`, log.timeMs)) {
			t.Fatalf("body %s", got.body)
		}
	})
}

func TestSpanQuotaGivesPartialSuccessThen429(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		env.App.Config.Ingest.SpanDailyQuota = 3
		h := newHarness(t, env)
		src := h.source("api")
		var five []testSpan
		for span := range byte(5) {
			five = append(five, server(1, span+1, "GET /"))
		}
		partial := h.spans(src, "api", five...)
		response := &tracecollector.ExportTraceServiceResponse{}
		if err := proto.Unmarshal(partial.body, response); err != nil {
			t.Fatal(err)
		}
		equal(t, response.PartialSuccess.RejectedSpans, int64(2))
		equal(t, response.PartialSuccess.ErrorMessage, "daily span quota reached")
		full := h.otlp("traces", src.token, protobufType, protobufSpans(t, "api", server(2, 1, "GET /")))
		equal(t, full.status, 429)
		if full.header.Get("Retry-After") == "" {
			t.Fatal("no Retry-After")
		}
		equal(t, h.count("SELECT COUNT(*) FROM spans WHERE source_id = $1", src.id), int64(3))
		intake := get(h.sourceView(src.id), "intake", "traces")
		equal(t, get(intake, "stored"), 3.0)
		equal(t, get(intake, "dropped"), 3.0)
		equal(t, get(intake, "last_drop", "reason"), "daily_quota")
		// Logs have their own quota.
		logs := h.otlp("logs", src.token, protobufType, protobufLogs(t, "api", newRecord(9, "x")))
		equal(t, logs.status, 200)
		equal(t, len(logs.body), 0)
	})
}

func TestSpanRetentionKeepsRollups(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		h := newHarness(t, env)
		src := h.source("api")
		old := server(1, 1, "GET /old").attribute("k", str("v")).at(nowMs() - 10*dayMs)
		h.spans(src, "api", old, server(2, 1, "GET /fresh").attribute("k", str("v")))
		spans := "SELECT COUNT(*) FROM spans WHERE source_id = $1"
		attributes := "SELECT COUNT(*) FROM span_attributes WHERE source_id = $1"
		rollups := "SELECT COUNT(*) FROM span_rollups WHERE source_id = $1"
		equal(t, h.count(spans, src.id), int64(2))
		equal(t, h.count(rollups, src.id), int64(4))

		h.prune(nowMs()-7*dayMs, nowMs()-90*dayMs)
		equal(t, h.count(spans, src.id), int64(1))
		equal(t, h.count(attributes, src.id), int64(1))
		equal(t, h.count(rollups, src.id), int64(4))
		services := h.editorDo("GET", fmt.Sprintf("/api/services?from=%d", nowMs()-11*dayMs), "").json(t)
		equal(t, get(services, "items", 0, "requests"), 2.0)

		h.prune(nowMs()-7*dayMs, nowMs()-9*dayMs)
		equal(t, h.count(rollups, src.id), int64(2))
		equal(t, h.count("SELECT COUNT(*) FROM span_operations WHERE source_id = $1", src.id), int64(1))

		h.editorDo("DELETE", "/api/telemetry-sources/"+src.id, "")
		h.prune(nowMs()-7*dayMs, nowMs()-90*dayMs)
		equal(t, h.count(spans, src.id), int64(0))
		equal(t, h.count(rollups, src.id), int64(0))
		equal(t, h.count("SELECT COUNT(*) FROM telemetry_sources WHERE id = $1", src.id), int64(0))
	})
}

// token stores an API token of the editor and returns its secret. resources
// is the JSON resource limit, or "" for none.
func (h *harness) token(scopes, resources string) string {
	h.t.Helper()
	secret := app.TokenPrefix + platform.GenerateToken()
	var limit any
	if resources != "" {
		limit = resources
	}
	if _, err := h.env.App.DB.ExecContext(context.Background(),
		"INSERT INTO api_tokens (id, workspace_id, user_id, name, token_prefix, token_hash, scopes_json, resources_json, created_at) "+
			"VALUES ($1, $2, $3, 'CI', $4, $5, $6, $7, $8)",
		platform.NewID().String(), h.editor.WorkspaceID.String(), h.editor.UserID.String(), secret[:12],
		platform.HashToken(secret), scopes, limit, platform.Now().Millis()); err != nil {
		h.t.Fatal(err)
	}
	return secret
}

func (h *harness) bearer(secret, method, path, body string) hit {
	h.t.Helper()
	return h.send(method, path, []byte(body), map[string]string{
		"Authorization": "Bearer " + secret,
		"Content-Type":  "application/json",
	})
}

// D13/D14: a token limited to one project sees nothing of another.
func TestLimitedTokensSeeTheirProjectOnly(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		h := newHarness(t, env)
		shop := h.source("shop")
		billingProject := platform.NewID().String()
		if _, err := env.App.DB.ExecContext(context.Background(),
			"INSERT INTO projects (id, workspace_id, name, color, created_at, updated_at) VALUES ($1, $2, 'Billing', '#4f46e5', $3, $3)",
			billingProject, h.editor.WorkspaceID.String(), platform.Now().Millis()); err != nil {
			t.Fatal(err)
		}
		created := h.editorDo("POST", "/api/telemetry-sources", fmt.Sprintf(`{"project_id":%q,"name":"billing"}`, billingProject))
		equal(t, created.status, 200)
		billing := source{get(created.json(t), "id").(string), get(created.json(t), "token").(string)}
		trace := hexOf(0xb1, 16)
		shopLog := newRecord(9, "shop log")
		shopLog.traceID = repeated(0xb1, 16)
		equal(t, h.otlp("logs", shop.token, protobufType, protobufLogs(t, "api", shopLog)).status, 200)
		equal(t, h.otlp("logs", billing.token, protobufType, protobufLogs(t, "api", newRecord(9, "billing log"))).status, 200)
		h.spans(shop, "api", server(0xb1, 1, "GET /"))
		billingApp := h.editorDo("POST", "/api/error-apps", fmt.Sprintf(`{"name":"Billing","platform":"node","project_id":%q}`, billingProject))
		equal(t, billingApp.status, 200)
		h.errorEvent(get(billingApp.json(t), "id").(string), trace)
		billingLog := get(h.editorDo("GET", "/api/logs?project="+billingProject, "").json(t), "items", 0, "id").(string)

		limited := h.token(`["telemetry:read","errors:read","sources:read","sources:write"]`,
			`{"projects":["`+h.editor.ProjectID.String()+`"],"error_apps":[]}`)
		logs := h.bearer(limited, "GET", "/api/logs", "")
		equal(t, logs.status, 200)
		equal(t, field(t, logs.json(t), "items", "body"), []string{"shop log"})
		equal(t, h.bearer(limited, "GET", "/api/logs/"+billingLog, "").status, 404)
		equal(t, h.bearer(limited, "GET", "/api/logs?project="+billingProject, "").status, 404)
		equal(t, h.bearer(limited, "PATCH", "/api/telemetry-sources/"+billing.id, `{"name":"mine"}`).status, 404)
		sources := h.bearer(limited, "GET", "/api/telemetry-sources", "")
		equal(t, field(t, map[string]any{"items": sources.json(t)}, "items", "id"), []string{shop.id})
		refused := h.bearer(limited, "POST", "/api/telemetry-sources", fmt.Sprintf(`{"project_id":%q,"name":"mine"}`, billingProject))
		equal(t, refused.status, 403)
		equal(t, get(refused.json(t), "code"), "resource_not_allowed")

		// The trace page shows the shop's spans and log, not the billing app's error event.
		detail := h.bearer(limited, "GET", "/api/traces/"+trace, "")
		equal(t, detail.status, 200)
		equal(t, len(get(detail.json(t), "spans").([]any)), 1)
		equal(t, get(detail.json(t), "logs", 0, "body"), "shop log")
		equal(t, get(detail.json(t), "errors"), []any{})
		equal(t, len(get(h.editorDo("GET", "/api/traces/"+trace, "").json(t), "errors").([]any)), 1)

		reader := h.token(`["telemetry:read"]`, "")
		denied := h.bearer(reader, "GET", "/api/telemetry-sources", "")
		equal(t, denied.status, 403)
		equal(t, get(denied.json(t), "code"), "missing_scope")
	})
}
