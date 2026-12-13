package telemetry_test

import (
	"context"
	"encoding/binary"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"

	tracecollector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	"github.com/coollabsio/owlee/internal/apptest"
	"github.com/coollabsio/owlee/internal/platform"
)

// The rows a text or attribute search reads on one page of one source.
const scanRows = 10_000

// pages follows nextCursor from the first page of list and returns the field of every item, page by page.
func pages(t *testing.T, list func(query string) hit, query, name string) [][]string {
	t.Helper()
	var out [][]string
	cursor := ""
	for range 20 {
		page := list(query + cursor)
		if page.status != 200 {
			t.Fatalf("%s: %d %s", query, page.status, page.body)
		}
		out = append(out, field(t, page.json(t), "items", name))
		next, ok := get(page.json(t), "nextCursor").(string)
		if !ok {
			return out
		}
		cursor = "&cursor=" + next
	}
	t.Fatalf("%s: more than 20 pages", query)
	return nil
}

func TestListsMergeTheirSourcesNewestFirst(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		h := newHarness(t, env)
		a, b := h.source("a"), h.source("b")
		now := nowMs()
		var inA, inB []record
		for i := range 7 {
			r := newRecord(9, fmt.Sprintf("log %d", i))
			r.timeMs = now - int64(i)*1000
			if i%3 == 0 {
				inB = append(inB, r)
			} else {
				inA = append(inA, r)
			}
		}
		// Two rows in the same millisecond, one in each source.
		tie := newRecord(9, "tie")
		tie.timeMs = now - 3000
		inB = append(inB, tie)
		h.otlp("logs", a.token, protobufType, protobufLogs(t, "api", inA...))
		h.otlp("logs", b.token, protobufType, protobufLogs(t, "api", inB...))

		all := field(t, h.logs("").json(t), "items", "body")
		equal(t, len(all), 8)
		equal(t, all[:3], []string{"log 0", "log 1", "log 2"})
		equal(t, all[5:], []string{"log 4", "log 5", "log 6"})
		paged := pages(t, h.logs, "limit=3", "body")
		equal(t, len(paged), 3)
		equal(t, slices.Concat(paged...), all)
		equal(t, pages(t, h.logs, "limit=3&q=log", "body"), [][]string{{"log 0", "log 1", "log 2"}, {"log 3", "log 4", "log 5"}, {"log 6"}})

		var spansA, spansB []testSpan
		for i := range 5 {
			s := server(byte(i+1), 1, fmt.Sprintf("GET /%d", i)).at(now - int64(i)*1000)
			if i%2 == 0 {
				spansA = append(spansA, s)
			} else {
				spansB = append(spansB, s)
			}
		}
		h.spans(a, "api", spansA...)
		h.spans(b, "api", spansB...)
		want := []string{"GET /0", "GET /1", "GET /2", "GET /3", "GET /4"}
		equal(t, h.traceNames(""), want)
		equal(t, pages(t, h.traces, "limit=2", "name"), [][]string{want[:2], want[2:4], want[4:]})
		equal(t, pages(t, h.traces, "limit=2&q=get", "name"), [][]string{want[:2], want[2:4], want[4:]})
	})
}

// A text or attribute search reads at most scanRows rows of each source on a
// page. When it finds nothing there, the page is empty and nextCursor goes on
// from the last row read.
func TestSearchReadsABoundedRangeOnEachPage(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		h := newHarness(t, env)
		src := h.source("api")
		now := nowMs()
		filler := make([]record, 0, scanRows)
		for i := range scanRows {
			r := newRecord(9, "filler")
			r.timeMs = now - int64(i/10)
			filler = append(filler, r)
		}
		needle := newRecord(17, "needle", kv("tag", str("needle")))
		needle.timeMs = now - 60_000
		equal(t, h.otlp("logs", src.token, protobufType, protobufLogs(t, "api", filler...)).status, 200)
		equal(t, h.otlp("logs", src.token, protobufType, protobufLogs(t, "worker", needle)).status, 200)

		for _, q := range []string{"needle", "tag:needle", "-filler"} {
			equal(t, pages(t, h.logs, "q="+url.QueryEscape(q), "body"), [][]string{{}, {"needle"}})
		}
		// An index serves these terms, so they read every row, and the bound
		// counts only the rows that match them.
		for _, q := range []string{"service:worker", "level:error", "needle level:error"} {
			equal(t, pages(t, h.logs, "q="+url.QueryEscape(q), "body"), [][]string{{"needle"}})
		}

		spans := make([]*tracepb.Span, 0, scanRows+1)
		for i := range scanRows + 1 {
			name, start := "filler", now-int64(i/10)
			if i == scanRows {
				name, start = "needle", now-60_000
			}
			id := make([]byte, 16)
			binary.BigEndian.PutUint64(id[8:], uint64(i+1))
			nanos := uint64(start) * 1_000_000
			spans = append(spans, &tracepb.Span{TraceId: id, SpanId: id[8:], Name: name, Kind: 2,
				StartTimeUnixNano: nanos, EndTimeUnixNano: nanos + 1_000_000})
		}
		body, err := proto.Marshal(&tracecollector.ExportTraceServiceRequest{ResourceSpans: []*tracepb.ResourceSpans{{
			Resource:   &resourcepb.Resource{Attributes: []*commonpb.KeyValue{kv("service.name", str("api"))}},
			ScopeSpans: []*tracepb.ScopeSpans{{Spans: spans}},
		}}})
		if err != nil {
			t.Fatal(err)
		}
		equal(t, h.otlp("traces", src.token, protobufType, body).status, 200)
		equal(t, pages(t, h.traces, "q=needle", "name"), [][]string{{}, {"needle"}})
	})
}

// A list page of one source reads its newest rows from an index, in order,
// instead of every row of the range.
func TestListQueriesReadAnIndexInOrder(t *testing.T) {
	env := apptest.New(t)
	ctx := context.Background()
	for _, c := range []struct{ query, index string }{
		{"SELECT l.id FROM logs l WHERE l.source_id = 's' AND l.time_ms >= 1 AND l.time_ms <= 2 " +
			"ORDER BY l.time_ms DESC, l.id DESC LIMIT 201", "logs_source_time"},
		{"SELECT s.span_id FROM spans s WHERE s.source_id = 's' AND s.is_entry = 1 AND s.start_us >= 1 AND s.start_us <= 2 " +
			"ORDER BY s.start_us DESC, s.trace_id DESC, s.span_id DESC, s.source_id DESC LIMIT 201", "spans_source_entry_start"},
	} {
		plan := explain(t, ctx, env.App.DB, c.query)
		if !strings.Contains(plan, "INDEX "+c.index+" ") || strings.Contains(plan, "TEMP B-TREE FOR ORDER BY") {
			t.Fatalf("%s\nplan:\n%s", c.query, plan)
		}
	}
}

func explain(t *testing.T, ctx context.Context, db *platform.Database, query string) string {
	t.Helper()
	rows, err := db.QueryContext(ctx, "EXPLAIN QUERY PLAN "+query)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int64
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(plan, "\n")
}
