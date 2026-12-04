package telemetry

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coollabsio/owlee/conformance/harness"
)

func TestStoresProtobufJSONAndGzip(t *testing.T) {
	t.Parallel()
	e := start(t)
	src := e.source("api")
	view := e.sourceView(src.ID)
	eqJSON(t, "firstLogAt", harness.At(view, "firstLogAt"), nil)
	eqJSON(t, "dailyQuota", harness.At(view, "dailyQuota"), nil)
	empty := map[string]any{"stored": 0, "dropped": 0, "last_drop": nil}
	eqJSON(t, "intake", harness.At(view, "intake"), map[string]any{"logs": empty, "traces": empty, "metrics": empty})

	timeMS := nowMS() - 1000
	rec := newRecord(17, "payment failed").attr("http.route", "/checkout").attr("http.status_code", 502)
	rec.TimeMS = timeMS
	for i := 1; i <= 16; i++ {
		rec.TraceID = append(rec.TraceID, byte(i))
	}
	stored := e.otlp("logs", src.Token, protobufType, protobufLogs("checkout", []record{rec})).Expect(200)
	header(t, stored, "Content-Type", protobufType)
	eqBytes(t, "protobuf response", stored.Body, []byte{})

	jsonTime := nowMS() - 2000
	stored = e.otlp("logs", src.Token, jsonType, jsonLogs(jsonTime)).Expect(200)
	header(t, stored, "Content-Type", jsonType)
	eqBytes(t, "json response", stored.Body, []byte("{}"))

	e.otlpWith("logs", gzipped(t, protobufLogs("worker", []record{newRecord(9, "gzip body")})), map[string]string{
		"Authorization":    "bearer " + src.Token,
		"Content-Type":     protobufType,
		"Content-Encoding": "gzip",
	}).Expect(200)

	page := e.logs("").Expect(200)
	if page.Len("items") != 3 {
		t.Fatalf("items: %s", page.Text())
	}
	page.Eq("nextCursor", nil)
	page.Str("tailCursor")
	page.Eq("items.0.body", "gzip body")
	var first, fromJSON any
	for _, item := range page.At("items").([]any) {
		switch harness.At(item, "service") {
		case "checkout":
			first = item
		case "my.service":
			fromJSON = item
		}
	}
	id, _ := harness.At(first, "id").(string)
	eqJSON(t, "protobuf row", first, map[string]any{
		"id":           id,
		"timeMs":       timeMS,
		"level":        "error",
		"severityText": "",
		"service":      "checkout",
		"environment":  "production",
		"host":         "web-1",
		"body":         "payment failed",
		"traceId":      "0102030405060708090a0b0c0d0e0f10",
		"spanId":       nil,
		"sourceId":     src.ID,
		"sourceName":   "api",
	})
	detail := e.editor.Get("/api/logs/" + id).Expect(200)
	detail.Eq("attributes", map[string]any{"http.route": "/checkout", "http.status_code": 502})
	detail.Eq("resource", map[string]any{"deployment.environment.name": "production", "host.name": "web-1", "service.name": "checkout"})

	eqJSON(t, "json timeMs", harness.At(fromJSON, "timeMs"), jsonTime)
	eqJSON(t, "json level", harness.At(fromJSON, "level"), "info")
	eqJSON(t, "json traceId", harness.At(fromJSON, "traceId"), "5b8efff798038103d269b633813fc60c")
	eqJSON(t, "json spanId", harness.At(fromJSON, "spanId"), "eee19b7ec3c1b174")
	detail = e.editor.Get(fmt.Sprintf("/api/logs/%s", harness.At(fromJSON, "id"))).Expect(200)
	detail.Eq("attributes", map[string]any{"int.attribute": 10, "password": "[Filtered]", "string.attribute": "some string"})
	detail.Eq("resource", map[string]any{"service.name": "my.service"})

	view = e.sourceView(src.ID)
	eqJSON(t, "stored", harness.At(view, "intake.logs.stored"), 3)
	if _, ok := harness.At(view, "firstLogAt").(string); !ok {
		t.Fatalf("firstLogAt: %s", harness.Show(view))
	}
	if n := e.count("SELECT COUNT(*) FROM log_attributes a JOIN logs l ON l.id = a.log_id WHERE l.source_id = $1", src.ID); n != 5 {
		t.Fatalf("log_attributes = %d, want 5", n)
	}
}

func TestRefusesBadTokensBodiesAndTypes(t *testing.T) {
	t.Parallel()
	e := start(t, harness.Env("OWLEE_OTLP_MAX_BODY_BYTES", "2048"))
	src := e.source("api")
	body := protobufLogs("api", []record{newRecord(9, "hello")})

	e.otlp("logs", "otlp_wrong", protobufType, body).Expect(401)
	e.otlpWith("logs", body, map[string]string{"Content-Type": protobufType}).Expect(401)

	e.otlp("logs", src.Token, protobufType, []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}).Expect(400)
	e.otlp("logs", src.Token, jsonType, []byte(`{"resourceLogs": 5}`)).Expect(400).Eq("code", 3)
	e.otlpWith("logs", []byte("not gzip"), map[string]string{
		"Authorization":    "Bearer " + src.Token,
		"Content-Type":     protobufType,
		"Content-Encoding": "gzip",
	}).Expect(400)

	e.otlp("logs", src.Token, "text/plain", body).Expect(415)

	spaces := func(n int) []byte {
		b := make([]byte, n)
		for i := range b {
			b[i] = ' '
		}
		return b
	}
	e.otlp("logs", src.Token, jsonType, spaces(4096)).Expect(413)
	e.otlpWith("logs", gzipped(t, spaces(64*1024)), map[string]string{
		"Authorization":    "Bearer " + src.Token,
		"Content-Type":     jsonType,
		"Content-Encoding": "gzip",
	}).Expect(413)
	if n := e.count("SELECT COUNT(*) FROM logs WHERE source_id = $1", src.ID); n != 0 {
		t.Fatalf("logs = %d, want 0", n)
	}
}

func TestOtherWorkspacesAndMembers(t *testing.T) {
	t.Parallel()
	e := start(t)
	src := e.source("api")
	e.otlp("logs", src.Token, protobufType, protobufLogs("api", []record{newRecord(9, "mine")})).Expect(200)
	id := e.logs("").Expect(200).Str("items.0.id")
	project := e.editor.Project

	stranger := e.s.Editor()
	for _, uri := range []string{
		"/api/logs/" + id,
		"/api/logs?project=" + project,
		"/api/logs/facets?project=" + project,
		"/api/telemetry-sources?project=" + project,
	} {
		stranger.Get(uri).Expect(404)
	}
	stranger.Get("/api/logs").Expect(200).Eq("items", []any{})
	stranger.Get("/api/telemetry-sources").Expect(200).Eq("", []any{})
	stranger.Send(harness.Req{Method: "PATCH", Path: "/api/telemetry-sources/" + src.ID, Body: map[string]any{"name": "x"}}).Expect(404)
	stranger.Delete("/api/telemetry-sources/" + src.ID).Expect(404)
	stranger.Post("/api/telemetry-sources/"+src.ID+"/rotate", nil).Expect(404)
	stranger.Post("/api/telemetry-sources", map[string]any{"project_id": project, "name": "intruder"}).Expect(404)

	member := e.s.Member(e.editor)
	listed := member.Get("/api/telemetry-sources?project=" + project).Expect(200)
	listed.Eq("0.id", src.ID).Missing("0.token")
	member.Get("/api/logs/" + id).Expect(200)
	member.Post("/api/telemetry-sources", map[string]any{"project_id": project, "name": "member"}).Expect(403)
	member.Delete("/api/telemetry-sources/" + src.ID).Expect(403)
}

func TestQuotaGivesPartialSuccessThen429(t *testing.T) {
	t.Parallel()
	e := start(t)
	src := e.source("api")
	uri := "/api/telemetry-sources/" + src.ID
	e.editor.Send(harness.Req{Method: "PATCH", Path: uri, Body: map[string]any{"dailyQuota": 3}}).Expect(200).Eq("dailyQuota", 3)
	five := []record{}
	for i := 0; i < 5; i++ {
		five = append(five, newRecord(9, "line"))
	}
	partial := e.otlp("logs", src.Token, protobufType, protobufLogs("api", five)).Expect(200)
	eqBytes(t, "partial success", partial.Body, partialSuccess(2, "daily log quota reached"))

	full := e.otlp("logs", src.Token, jsonType, jsonLogs(nowMS())).Expect(429)
	retry, err := strconv.Atoi(full.Header.Get("Retry-After"))
	if err != nil || retry < 1 || retry > 86_400 {
		t.Fatalf("retry-after %q", full.Header.Get("Retry-After"))
	}
	full.Eq("code", 8)
	if n := e.count("SELECT COUNT(*) FROM logs WHERE source_id = $1", src.ID); n != 3 {
		t.Fatalf("logs = %d, want 3", n)
	}
	intake := harness.At(e.sourceView(src.ID), "intake.logs")
	eqJSON(t, "stored", harness.At(intake, "stored"), 3)
	eqJSON(t, "dropped", harness.At(intake, "dropped"), 3)
	eqJSON(t, "reason", harness.At(intake, "last_drop.reason"), "daily_quota")

	e.editor.Send(harness.Req{Method: "PATCH", Path: uri, Body: map[string]any{"dailyQuota": nil}}).Expect(200).Eq("dailyQuota", nil)
	e.otlp("logs", src.Token, jsonType, jsonLogs(nowMS())).Expect(200)
}

func TestSearchFilters(t *testing.T) {
	t.Parallel()
	e := start(t)
	src := e.source("api")
	traced := newRecord(9, "Checkout started").attr("http.route", "/checkout")
	traced.TraceID = repeat(0xab, 16)
	e.otlp("logs", src.Token, protobufType, protobufLogs("api", []record{
		traced,
		newRecord(13, "slow query took 900ms").attr("db.system", "postgres").attr("retry", true),
		newRecord(17, "connection RESET by peer").attr("http.route", "/pay"),
		newRecord(21, "out of memory"),
		newRecord(5, "100% done"),
	})).Expect(200)
	e.otlp("logs", src.Token, protobufType, protobufLogs("worker", []record{
		newRecord(17, "job failed: timeout"),
		newRecord(9, "100 jobs done"),
	})).Expect(200)

	if n := len(e.bodies("")); n != 7 {
		t.Fatalf("all: %d", n)
	}
	traceID := hexOf(0xab, 16)
	for _, c := range []struct {
		q    string
		sort bool
		want []string
	}{
		{"service:worker", true, []string{"100 jobs done", "job failed: timeout"}},
		{"level:>=warn", true, []string{"connection RESET by peer", "job failed: timeout", "out of memory", "slow query took 900ms"}},
		{"level:error", true, []string{"connection RESET by peer", "job failed: timeout"}},
		{"http.route:/checkout", false, []string{"Checkout started"}},
		{"retry:true", false, []string{"slow query took 900ms"}},
		{"reset", false, []string{"connection RESET by peer"}},
		{`"connection reset"`, false, []string{"connection RESET by peer"}},
		{"100%", false, []string{"100% done"}},
		{"_", false, []string{}},
		{"level:>=error -service:worker", true, []string{"connection RESET by peer", "out of memory"}},
		{"-http.route:/checkout service:api level:>=info", true, []string{"connection RESET by peer", "out of memory", "slow query took 900ms"}},
		{"trace:" + traceID, false, []string{"Checkout started"}},
		{"env:dev", false, []string{}},
	} {
		got := e.bodies(c.q)
		if c.sort {
			got = sorted(got)
		}
		eqStrings(t, c.q, got, c.want)
	}
	if n := len(e.bodies("-trace:" + traceID)); n != 6 {
		t.Fatalf("-trace: %d", n)
	}
	if n := len(e.bodies("env:production host:web-1 service:api")); n != 5 {
		t.Fatalf("env host service: %d", n)
	}

	e.logs("q=level%3Aloud").Expect(422).Eq("fields", map[string]any{
		"q": "Use a level of trace, debug, info, warn, error, or fatal, optionally after `>=` in `level:loud`.",
	})
	now := nowMS()
	e.logs(fmt.Sprintf("from=%d&to=%d", now-8*dayMS, now)).Expect(422).Eq("fields.to", "Use a time range of at most 7 days.")
	e.logs(fmt.Sprintf("from=%d&to=%d", now-3*dayMS, now-2*dayMS)).Expect(200).Eq("items", []any{})

	first := e.logs("limit=4").Expect(200)
	if first.Len("items") != 4 {
		t.Fatalf("first page: %s", first.Text())
	}
	second := e.logs("limit=4&cursor=" + url.QueryEscape(first.Str("nextCursor"))).Expect(200)
	if second.Len("items") != 3 {
		t.Fatalf("second page: %s", second.Text())
	}
	second.Eq("nextCursor", nil)
	ids := map[string]bool{}
	for _, r := range []*harness.Response{first, second} {
		for _, id := range e.column(r, "id") {
			ids[id] = true
		}
	}
	if len(ids) != 7 {
		t.Fatalf("distinct ids across pages: %d", len(ids))
	}

	e.editor.Get("/api/logs/facets?project="+e.editor.Project+"&q=-level%3Adebug").Expect(200).Eq("", map[string]any{
		"levels": []any{
			map[string]any{"level": "trace", "count": 0},
			map[string]any{"level": "debug", "count": 0},
			map[string]any{"level": "info", "count": 2},
			map[string]any{"level": "warn", "count": 1},
			map[string]any{"level": "error", "count": 2},
			map[string]any{"level": "fatal", "count": 1},
		},
		"services": []any{
			map[string]any{"service": "api", "count": 4},
			map[string]any{"service": "worker", "count": 2},
		},
		"capped": false,
	})
	e.editor.Get("/api/logs/facets?q=%22open").Expect(422).Eq("fields.q", "Close the quote in `\"open`.")
}

func TestLiveTailReturnsOnlyNewerRows(t *testing.T) {
	t.Parallel()
	e := start(t)
	src := e.source("api")
	e.otlp("logs", src.Token, protobufType, protobufLogs("api", []record{newRecord(9, "before")})).Expect(200)
	page := e.logs("").Expect(200)
	if page.Len("items") != 1 {
		t.Fatalf("items: %s", page.Text())
	}
	cursor := page.Str("tailCursor")
	e.logs("after="+url.QueryEscape(cursor)).Expect(200).Eq("items", []any{}).Eq("tailCursor", cursor)

	// hook: wait the tail cursor is time-ordered; a later millisecond keeps the new rows after it.
	time.Sleep(5 * time.Millisecond)
	e.otlp("logs", src.Token, protobufType, protobufLogs("api", []record{newRecord(9, "after one"), newRecord(17, "after two")})).Expect(200)
	tail := e.logs("after=" + url.QueryEscape(cursor)).Expect(200)
	eqStrings(t, "tail", sorted(e.column(tail, "body")), []string{"after one", "after two"})
	tail.Eq("nextCursor", nil)
	next := tail.Str("tailCursor")
	if next <= cursor {
		t.Fatalf("tail cursor %q is not after %q", next, cursor)
	}
	if n := e.logs("after=" + url.QueryEscape(cursor) + "&q=level%3Aerror").Expect(200).Len("items"); n != 1 {
		t.Fatalf("filtered tail: %d", n)
	}
	e.logs("after="+url.QueryEscape(next)).Expect(200).Eq("items", []any{})
	e.logs("after=nope").Expect(400)
}

func TestMetricsAreRejectedInPartialSuccess(t *testing.T) {
	t.Parallel()
	e := start(t)
	src := e.source("api")
	empty := e.otlp("traces", src.Token, protobufType, nil).Expect(200)
	eqBytes(t, "empty traces", empty.Body, []byte{})
	metrics := []byte(`{"resourceMetrics":[{"scopeMetrics":[{"metrics":[
        {"name":"cpu","gauge":{"dataPoints":[{"asDouble":0.5,"timeUnixNano":"1"}]}}]}]}]}`)
	hit := e.otlp("metrics", src.Token, jsonType, metrics).Expect(200)
	eqBytes(t, "metrics", hit.Body, []byte(`{"partialSuccess":{"errorMessage":"metrics are not stored yet","rejectedDataPoints":"1"}}`))
	e.otlp("metrics", "otlp_nope", jsonType, metrics).Expect(401)
	intake := harness.At(e.sourceView(src.ID), "intake")
	eqJSON(t, "traces dropped", harness.At(intake, "traces.dropped"), 0)
	eqJSON(t, "metrics dropped", harness.At(intake, "metrics.dropped"), 1)
	eqJSON(t, "metrics reason", harness.At(intake, "metrics.last_drop.reason"), "unsupported")
	eqJSON(t, "logs dropped", harness.At(intake, "logs.dropped"), 0)
}

func TestRetentionAndSourceDeletion(t *testing.T) {
	t.Parallel()
	e := start(t)
	src := e.source("api")
	old := newRecord(9, "ten days old").attr("k", "v")
	old.TimeMS = nowMS() - 10*dayMS
	e.otlp("logs", src.Token, protobufType, protobufLogs("api", []record{old, newRecord(9, "fresh").attr("k", "v")})).Expect(200)
	logs := "SELECT COUNT(*) FROM logs WHERE source_id = $1"
	attributes := "SELECT COUNT(*) FROM log_attributes a JOIN logs l ON l.id = a.log_id WHERE l.source_id = $1"
	if n := e.count(logs, src.ID); n != 2 {
		t.Fatalf("logs = %d", n)
	}
	e.prune(func() bool { return e.count(logs, src.ID) == 1 })
	if n := e.count(attributes, src.ID); n != 1 {
		t.Fatalf("attributes = %d", n)
	}
	eqStrings(t, "after prune", e.bodies(""), []string{"fresh"})

	e.editor.Delete("/api/telemetry-sources/" + src.ID).Expect(204)
	e.otlp("logs", src.Token, protobufType, protobufLogs("api", []record{newRecord(9, "late")})).Expect(401)
	eqStrings(t, "after delete", e.bodies(""), []string{})
	if v := e.sourceView(src.ID); v != nil {
		t.Fatalf("deleted source still listed: %s", harness.Show(v))
	}
	e.source("api")
	if n := e.count(logs, src.ID); n != 1 {
		t.Fatalf("logs before retention = %d", n)
	}
	e.prune(func() bool {
		return e.count("SELECT COUNT(*) FROM telemetry_sources WHERE id = $1", src.ID) == 0
	})
	if n := e.count(logs, src.ID); n != 0 {
		t.Fatalf("logs = %d", n)
	}
}

func TestSourcesAreValidatedAndRotated(t *testing.T) {
	t.Parallel()
	e := start(t)
	src := e.source("api")
	uri := "/api/telemetry-sources/" + src.ID
	patch := func(body map[string]any) *harness.Response {
		return e.editor.Send(harness.Req{Method: "PATCH", Path: uri, Body: body})
	}
	e.editor.Post("/api/telemetry-sources", map[string]any{"project_id": e.editor.Project, "name": " api "}).
		Expect(422).Eq("fields.name", "A source with this name exists in the project.")
	patch(map[string]any{"name": "  "}).Expect(422)
	zero := patch(map[string]any{"dailyQuota": 0}).Expect(422)
	zero.Str("fields.dailyQuota")
	patch(map[string]any{"name": "edge"}).Expect(200).Eq("name", "edge").Eq("dailyQuota", nil)

	token := e.editor.Post(uri+"/rotate", nil).Expect(200).Str("token")
	if token == src.Token {
		t.Fatal("rotate kept the token")
	}
	body := protobufLogs("api", []record{newRecord(9, "x")})
	e.otlp("logs", src.Token, protobufType, body).Expect(401)
	e.otlp("logs", token, protobufType, body).Expect(200)
	eqJSON(t, "tokenHint", harness.At(e.sourceView(src.ID), "tokenHint"), token[len(token)-4:])
	// hook: sql the token is stored only as its SHA-256 hex digest.
	var stored string
	if err := e.s.DB().QueryRow("SELECT token_hash FROM telemetry_sources WHERE id = $1", src.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(token))
	if stored != hex.EncodeToString(digest[:]) {
		t.Fatalf("token_hash %q is not sha256(token)", stored)
	}
}

// Float attributes print the same text in the stored attribute JSON and in
// the searchable value: an exponent with its sign past 1e16, plain
// digits with `.0` below it.
func TestFloatAttributesPrintOneTextInJSONAndSearch(t *testing.T) {
	t.Parallel()
	e := start(t)
	src := e.source("floats")
	rec := newRecord(9, "floats").attr("big", 1e16).attr("mid", 1e15).attr("small", 1.5e-7)
	e.otlp("logs", src.Token, protobufType, protobufLogs("floats", []record{rec})).Expect(200)
	id, _ := harness.At(e.logs("").At("items").([]any)[0], "id").(string)
	body := e.editor.Get("/api/logs/" + id).Expect(200).Text()
	for _, want := range []string{`"big":1e+16`, `"mid":1000000000000000.0`, `"small":1.5e-7`} {
		if !strings.Contains(body, want) {
			t.Errorf("detail lacks %s: %s", want, body)
		}
	}
	for key, want := range map[string]string{"big": "1e+16", "mid": "1000000000000000.0", "small": "1.5e-7"} {
		if n := e.count("SELECT COUNT(*) FROM log_attributes WHERE key = $1 AND value = $2", key, want); n != 1 {
			t.Errorf("log_attributes %s = %s: %d rows, want 1", key, want, n)
		}
	}
}
