package telemetry

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// Services, the service page, the trace list, and the trace page. The service
// numbers come from span_rollups; percentiles are read from its buckets.

const (
	dayMs             = 86_400_000
	traceRangeMs      = 15 * 60 * 1000
	maxTraceRangeMs   = 7 * dayMs
	maxServiceRangeMs = 90 * dayMs
	tracePage         = 200
	maxPoints         = 300
	maxSpans          = 2000
	traceLogs         = 200
	traceErrors       = 200
)

// stats are the request counts and latency percentiles of some rollup rows.
type stats struct {
	Requests  int64     `json:"requests"`
	Errors    int64     `json:"errors"`
	ErrorRate jsonFloat `json:"errorRate"`
	P50Ms     jsonFloat `json:"p50Ms"`
	P95Ms     jsonFloat `json:"p95Ms"`
	P99Ms     jsonFloat `json:"p99Ms"`
}

func statsOf(requests, errors int64, histogram *[buckets]int64) stats {
	s := stats{
		Requests: requests,
		Errors:   errors,
		P50Ms:    jsonFloat(percentileMs(histogram, 0.50)),
		P95Ms:    jsonFloat(percentileMs(histogram, 0.95)),
		P99Ms:    jsonFloat(percentileMs(histogram, 0.99)),
	}
	if requests > 0 {
		s.ErrorRate = jsonFloat(float64(errors) / float64(requests))
	}
	return s
}

// sums are requests, errors, and b00 .. b19 summed over the grouped rows of r.
// SUM of a BIGINT is NUMERIC on Postgres, so it is cast back.
var sums = func() string {
	columns := []string{
		"CAST(SUM(r.count) AS BIGINT) AS requests",
		"CAST(SUM(r.errors) AS BIGINT) AS errors",
	}
	for index := range buckets {
		columns = append(columns, fmt.Sprintf("CAST(SUM(r.b%02d) AS BIGINT) AS b%02d", index, index))
	}
	return strings.Join(columns, ", ")
}()

// scanStats scans the sums after the leading columns in dest.
func scanStats(row scanner, dest ...any) (stats, error) {
	var requests, errors int64
	var histogram [buckets]int64
	dest = append(dest, &requests, &errors)
	for index := range histogram {
		dest = append(dest, &histogram[index])
	}
	if err := row.Scan(dest...); err != nil {
		return stats{}, err
	}
	return statsOf(requests, errors, &histogram), nil
}

func minutes(f *filter, fromMs, toMs int64) {
	from := f.int(floorDiv(fromMs, 60_000))
	to := f.int(floorDiv(toMs, 60_000))
	f.push("r.minute >= " + from + " AND r.minute <= " + to)
}

func serviceRows(f *filter, sourceID, service string, from, to int64) {
	source := f.text(sourceID)
	name := f.text(service)
	f.push("r.source_id = " + source + " AND r.service = " + name)
	minutes(f, from, to)
}

func floorDiv(value, divisor int64) int64 {
	quotient := value / divisor
	if value%divisor != 0 && (value < 0) != (divisor < 0) {
		quotient--
	}
	return quotient
}

type serviceItem struct {
	Service    string `json:"service"`
	SourceID   string `json:"sourceId"`
	SourceName string `json:"sourceName"`
	stats
}

type rangeQuery struct {
	from, to *int64
	project  app.ProjectFilter
}

// parseRange decodes the route's query struct, `from` and `to` and its other
// fields, then its Query<ProjectFilter>.
func parseRange(query app.Query, fields ...app.QueryField) (rangeQuery, error) {
	var params rangeQuery
	fields = append(fields, app.IntField("from", &params.from), app.IntField("to", &params.to))
	if err := query.Decode(fields...); err != nil {
		return params, err
	}
	var err error
	params.project, err = app.QueryProject(query)
	return params, err
}

// listServices has one row for each (source, service) with entry spans in the range, most requests first.
func listServices(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		member, err := a.RequireMember(r)
		if err != nil {
			return err
		}
		params, err := parseRange(app.QueryOf(r))
		if err != nil {
			return err
		}
		from, to, err := timeRange(params.from, params.to, dayMs, maxServiceRangeMs)
		if err != nil {
			return err
		}
		sources, err := visibleSources(r.Context(), a, member, params.project)
		if err != nil {
			return err
		}
		type list struct {
			Items []serviceItem `json:"items"`
		}
		items := []serviceItem{}
		if len(sources) == 0 {
			app.WriteJSON(w, http.StatusOK, list{items})
			return nil
		}
		f := &filter{}
		f.sources("r.source_id", sources)
		f.push("r.operation = ''")
		minutes(f, from, to)
		rows, err := a.DB.QueryContext(r.Context(), "SELECT r.source_id, r.service, "+sums+
			" FROM span_rollups r WHERE "+f.clause()+" GROUP BY r.source_id, r.service", f.binds...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var item serviceItem
			if item.stats, err = scanStats(rows, &item.SourceID, &item.Service); err != nil {
				return err
			}
			item.SourceName = sources[item.SourceID]
			items = append(items, item)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		sort.Slice(items, func(i, j int) bool {
			a, b := items[i], items[j]
			if a.Requests != b.Requests {
				return a.Requests > b.Requests
			}
			if a.Service != b.Service {
				return a.Service < b.Service
			}
			return a.SourceID < b.SourceID
		})
		app.WriteJSON(w, http.StatusOK, list{items})
		return nil
	}
}

type point struct {
	// The start of the bucket, Unix milliseconds.
	T int64 `json:"t"`
	stats
}

type operationItem struct {
	Operation string `json:"operation"`
	stats
}

type serviceDetail struct {
	Service    string          `json:"service"`
	SourceID   string          `json:"sourceId"`
	BucketMs   int64           `json:"bucketMs"`
	Series     []point         `json:"series"`
	Operations []operationItem `json:"operations"`
}

// serviceView has the charts and operations of one service. A bucket is one
// minute, or more so that the series has at most 300 points. A bucket with no
// requests has zeroes.
func serviceView(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		member, err := a.RequireMember(r)
		if err != nil {
			return err
		}
		service := r.PathValue("service")
		var source *string
		params, err := parseRange(app.QueryOf(r), app.OptionalString("source", &source))
		if err != nil {
			return err
		}
		from, to, err := timeRange(params.from, params.to, dayMs, maxServiceRangeMs)
		if err != nil {
			return err
		}
		ctx := r.Context()
		sources, err := visibleSources(ctx, a, member, params.project)
		if err != nil {
			return err
		}
		sourceID := ""
		if source != nil {
			sourceID = *source
		}
		switch _, known := sources[sourceID]; {
		case sourceID != "" && known:
		case sourceID != "":
			return app.NotFound()
		case len(sources) == 0:
			return app.NotFound()
		default:
			if sourceID, err = soleSource(ctx, a, sources, service); err != nil {
				return err
			}
		}
		firstMinute := floorDiv(from, 60_000)
		span := floorDiv(to, 60_000) - firstMinute + 1
		bucket := max((span+maxPoints-1)/maxPoints, 1)

		f := &filter{}
		start := f.int(firstMinute)
		size := f.int(bucket)
		serviceRows(f, sourceID, service, from, to)
		f.push("r.operation = ''")
		slots := map[int64]stats{}
		if err := eachRow(ctx, a.DB, "SELECT (r.minute - "+start+") / "+size+" AS slot, "+sums+
			" FROM span_rollups r WHERE "+f.clause()+" GROUP BY slot", f.binds, func(rows *sql.Rows) error {
			var slot int64
			s, err := scanStats(rows, &slot)
			slots[slot] = s
			return err
		}); err != nil {
			return err
		}
		count := (span + bucket - 1) / bucket
		series := make([]point, 0, count)
		for slot := range count {
			series = append(series, point{T: (firstMinute + slot*bucket) * 60_000, stats: slots[slot]})
		}

		f = &filter{}
		serviceRows(f, sourceID, service, from, to)
		f.push("r.operation <> ''")
		operations := []operationItem{}
		if err := eachRow(ctx, a.DB, "SELECT r.operation, "+sums+" FROM span_rollups r WHERE "+f.clause()+
			" GROUP BY r.operation", f.binds, func(rows *sql.Rows) error {
			var item operationItem
			var err error
			item.stats, err = scanStats(rows, &item.Operation)
			operations = append(operations, item)
			return err
		}); err != nil {
			return err
		}
		sort.Slice(operations, func(i, j int) bool {
			a, b := operations[i], operations[j]
			if a.Requests != b.Requests {
				return a.Requests > b.Requests
			}
			return a.Operation < b.Operation
		})
		app.WriteJSON(w, http.StatusOK, serviceDetail{
			Service:    service,
			SourceID:   sourceID,
			BucketMs:   bucket * 60_000,
			Series:     series,
			Operations: operations,
		})
		return nil
	}
}

// soleSource is the one visible source with the service. Two or more need a `source`.
func soleSource(ctx context.Context, a *app.App, sources map[string]string, service string) (string, error) {
	f := &filter{}
	f.sources("r.source_id", sources)
	f.push("r.service = " + f.text(service) + " AND r.operation = ''")
	var found []string
	if err := eachRow(ctx, a.DB, "SELECT DISTINCT r.source_id FROM span_rollups r WHERE "+f.clause(), f.binds, func(rows *sql.Rows) error {
		var id string
		err := rows.Scan(&id)
		found = append(found, id)
		return err
	}); err != nil {
		return "", err
	}
	switch len(found) {
	case 0:
		return "", app.NotFound()
	case 1:
		return found[0], nil
	}
	return "", app.Field("source", "More than one source has this service. Choose a source.")
}

func eachRow(ctx context.Context, db platform.Querier, query string, binds []any, each func(*sql.Rows) error) error {
	rows, err := db.QueryContext(ctx, query, binds...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := each(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

type traceItem struct {
	TraceID    string    `json:"traceId"`
	SpanID     string    `json:"spanId"`
	Service    string    `json:"service"`
	Name       string    `json:"name"`
	Operation  string    `json:"operation"`
	StartMs    jsonFloat `json:"startMs"`
	DurationMs jsonFloat `json:"durationMs"`
	Status     string    `json:"status"`
	HTTPMethod *string   `json:"httpMethod"`
	HTTPRoute  *string   `json:"httpRoute"`
	HTTPStatus *int64    `json:"httpStatus"`
	SourceID   string    `json:"sourceId"`
	SourceName string    `json:"sourceName"`
	startUs    int64
}

const spanColumns = "s.source_id, s.trace_id, s.span_id, s.parent_span_id, s.service, " +
	"s.name, s.kind, s.start_us, s.duration_us, s.status, s.status_message, s.http_method, " +
	"s.http_route, s.http_status"

// spanScan holds the spanColumns of one row.
type spanScan struct {
	item          traceItem
	parentSpanID  string
	kind          string
	durationUs    int64
	statusMessage string
}

func scanSpan(row scanner, sources map[string]string, extra ...any) (spanScan, error) {
	var s spanScan
	var method, route sql.NullString
	var status sql.NullInt64
	dest := append([]any{&s.item.SourceID, &s.item.TraceID, &s.item.SpanID, &s.parentSpanID, &s.item.Service,
		&s.item.Name, &s.kind, &s.item.startUs, &s.durationUs, &s.item.Status, &s.statusMessage,
		&method, &route, &status}, extra...)
	if err := row.Scan(dest...); err != nil {
		return spanScan{}, err
	}
	if method.Valid {
		s.item.HTTPMethod = &method.String
	}
	if route.Valid {
		s.item.HTTPRoute = &route.String
	}
	if status.Valid {
		s.item.HTTPStatus = &status.Int64
	}
	s.item.Operation = operation(s.item.Name, s.item.HTTPMethod, s.item.HTTPRoute)
	s.item.StartMs = jsonFloat(float64(s.item.startUs) / 1000)
	s.item.DurationMs = jsonFloat(float64(s.durationUs) / 1000)
	s.item.SourceName = sources[s.item.SourceID]
	return s, nil
}

func spanTerm(f *filter, t term) string {
	var condition string
	switch t.kind {
	case termText:
		condition = "LOWER(s.name) LIKE LOWER(" + f.text(containsPattern(t.text)) + ") ESCAPE '\\'"
	case termField:
		condition = "s." + string(t.field) + " = " + f.text(t.text)
	case termDuration:
		condition = "s.duration_us " + t.compare + " " + f.int(t.durationUs)
	case termStatus:
		condition = "s.status = " + f.text(t.status.String())
	case termSpanKind:
		condition = "s.kind = " + f.text(t.spanKind.String())
	case termAttribute:
		key := f.text(t.key)
		value := f.text(t.text)
		condition = "EXISTS (SELECT 1 FROM span_attributes a WHERE a.source_id = s.source_id " +
			"AND a.trace_id = s.trace_id AND a.span_id = s.span_id " +
			"AND a.key = " + key + " AND a.value = " + value + ")"
	default:
		// The parser refuses `level:` on traces.
		condition = "1 = 0"
	}
	if t.negated {
		return "NOT (" + condition + ")"
	}
	return condition
}

func saturatingMul(value, factor int64) int64 {
	product := value * factor
	if value != 0 && product/value != factor {
		if (value < 0) != (factor < 0) {
			return -1 << 63
		}
		return 1<<63 - 1
	}
	return product
}

func saturatingSub(a, b int64) int64 {
	difference := a - b
	if (b < 0 && difference < a) || (b > 0 && difference > a) {
		if b < 0 {
			return 1<<63 - 1
		}
		return -1 << 63
	}
	return difference
}

func saturatingAdd(a, b int64) int64 {
	sum := a + b
	if (b > 0 && sum < a) || (b < 0 && sum > a) {
		if b > 0 {
			return 1<<63 - 1
		}
		return -1 << 63
	}
	return sum
}

// listTraces lists entry spans, newest first.
func listTraces(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		member, err := a.RequireMember(r)
		if err != nil {
			return err
		}
		query := app.QueryOf(r)
		var search string
		params, err := parseRange(query, app.StringField("q", &search))
		if err != nil {
			return err
		}
		paging, err := app.ParsePaging(query, tracePage)
		if err != nil {
			return err
		}
		terms, bad := parseQuery(search, datasetTraces)
		if bad != nil {
			return app.Field("q", bad.message)
		}
		from, to, err := timeRange(params.from, params.to, traceRangeMs, maxTraceRangeMs)
		if err != nil {
			return err
		}
		sources, err := visibleSources(r.Context(), a, member, params.project)
		if err != nil {
			return err
		}
		type page struct {
			Items      []traceItem `json:"items"`
			NextCursor *string     `json:"nextCursor"`
		}
		if len(sources) == 0 {
			app.WriteJSON(w, http.StatusOK, page{Items: []traceItem{}})
			return nil
		}
		startUs, id, ok, err := paging.IntAfter()
		if err != nil {
			return err
		}
		if ok && len(id) < 48 {
			return app.BadRequest("The cursor is not valid for this list")
		}
		read := func(rows *sql.Rows) (traceItem, error) {
			scanned, err := scanSpan(rows, sources)
			return scanned.item, err
		}
		pages := make([]sourcePage[traceItem], 0, len(sources))
		for sourceID := range sources {
			f := &filter{}
			f.push("s.source_id = " + f.text(sourceID))
			start := f.int(saturatingMul(from, 1000))
			end := f.int(saturatingAdd(saturatingMul(to, 1000), 999))
			f.push("s.is_entry = 1 AND s.start_us >= " + start + " AND s.start_us <= " + end)
			if ok {
				start := f.int(startUs)
				trace := f.text(id[:32])
				span := f.text(id[32:48])
				source := f.text(id[48:])
				f.push("(s.start_us, s.trace_id, s.span_id, s.source_id) < (" + start + ", " + trace + ", " + span + ", " + source + ")")
			}
			page, err := traceList.source(r.Context(), a.DB, f, terms, paging.Fetch(), read)
			if err != nil {
				return err
			}
			pages = append(pages, page)
		}
		paged := mergePages(paging, pages, func(item traceItem) listKey {
			return listKey{item.startUs, item.TraceID + item.SpanID + item.SourceID}
		})
		app.WriteJSON(w, http.StatusOK, page{Items: paged.Items, NextCursor: paged.NextCursor})
		return nil
	}
}

// traceList reads a page of the trace list from one source. The trace and
// span ids have a fixed length, so the id of the listKey sorts as they do.
var traceList = list[traceItem]{
	table:   "spans s",
	alias:   "s",
	columns: spanColumns,
	key:     "s.start_us, s.trace_id || s.span_id || s.source_id",
	order:   "s.start_us DESC, s.trace_id DESC, s.span_id DESC, s.source_id DESC",
	term:    spanTerm,
}

type spanView struct {
	SpanID       string `json:"spanId"`
	ParentSpanID string `json:"parentSpanId"`
	// The parent is named but not stored, so the waterfall shows the span under the root.
	ParentMissing bool       `json:"parentMissing"`
	Service       string     `json:"service"`
	Name          string     `json:"name"`
	Kind          string     `json:"kind"`
	StartMs       jsonFloat  `json:"startMs"`
	DurationMs    jsonFloat  `json:"durationMs"`
	Status        string     `json:"status"`
	StatusMessage string     `json:"statusMessage"`
	HTTPMethod    *string    `json:"httpMethod"`
	HTTPRoute     *string    `json:"httpRoute"`
	HTTPStatus    *int64     `json:"httpStatus"`
	Attributes    storedJSON `json:"attributes"`
	Resource      storedJSON `json:"resource"`
	Events        storedJSON `json:"events"`
	Links         storedJSON `json:"links"`
	SourceID      string     `json:"sourceId"`
	SourceName    string     `json:"sourceName"`
}

type traceError struct {
	EventID   string `json:"eventId"`
	IssueID   string `json:"issueId"`
	Title     string `json:"title"`
	Level     string `json:"level"`
	Timestamp string `json:"timestamp"`
	AppID     string `json:"appId"`
}

type traceDetailView struct {
	TraceID    string    `json:"traceId"`
	StartMs    jsonFloat `json:"startMs"`
	DurationMs jsonFloat `json:"durationMs"`
	// True when the trace has more than 2000 spans and only the first are listed.
	Truncated bool         `json:"truncated"`
	Spans     []spanView   `json:"spans"`
	Logs      []logView    `json:"logs"`
	Errors    []traceError `json:"errors"`
}

// traceDetail has the spans, logs, and error events of a trace in the
// member's workspace, under the project filter. 404 when none of them is visible.
func traceDetail(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		member, err := a.RequireMember(r)
		if err != nil {
			return err
		}
		project, err := app.QueryProject(app.QueryOf(r))
		if err != nil {
			return err
		}
		traceID := asciiLower(r.PathValue("trace_id"))
		if len(traceID) != 32 || !isHex(traceID) {
			return app.NotFound()
		}
		ctx := r.Context()
		// 404 for a `?project=` the member cannot see.
		sources, err := visibleSources(ctx, a, member, project)
		if err != nil {
			return err
		}
		requested, err := project.Requested(ctx, a.DB, member.WorkspaceID)
		if err != nil {
			return err
		}
		views := []spanView{}
		logs := []logView{}
		type timing struct{ startUs, durationUs int64 }
		var timings []timing
		if len(sources) > 0 {
			f := &filter{}
			f.push("s.trace_id = " + f.text(traceID))
			f.sources("s.source_id", sources)
			if err := eachRow(ctx, a.DB, "SELECT "+spanColumns+", s.attributes_json, s.resource_json, s.events_json, s.links_json "+
				"FROM spans s WHERE "+f.clause()+" ORDER BY s.start_us, s.span_id LIMIT "+strconv.Itoa(maxSpans+1),
				f.binds, func(rows *sql.Rows) error {
					var attributesJSON, resourceJSON, eventsJSON, linksJSON string
					s, err := scanSpan(rows, sources, &attributesJSON, &resourceJSON, &eventsJSON, &linksJSON)
					if err != nil {
						return err
					}
					timings = append(timings, timing{s.item.startUs, s.durationUs})
					views = append(views, spanView{
						SpanID:        s.item.SpanID,
						ParentSpanID:  s.parentSpanID,
						Service:       s.item.Service,
						Name:          s.item.Name,
						Kind:          s.kind,
						StartMs:       s.item.StartMs,
						DurationMs:    s.item.DurationMs,
						Status:        s.item.Status,
						StatusMessage: s.statusMessage,
						HTTPMethod:    s.item.HTTPMethod,
						HTTPRoute:     s.item.HTTPRoute,
						HTTPStatus:    s.item.HTTPStatus,
						Attributes:    storedJSON(attributesJSON),
						Resource:      storedJSON(resourceJSON),
						Events:        storedJSON(eventsJSON),
						Links:         storedJSON(linksJSON),
						SourceID:      s.item.SourceID,
						SourceName:    s.item.SourceName,
					})
					return nil
				}); err != nil {
				return err
			}

			f = &filter{}
			f.push("l.trace_id = " + f.text(traceID))
			f.sources("l.source_id", sources)
			if err := eachRow(ctx, a.DB, "SELECT "+logColumns+" FROM logs l WHERE "+f.clause()+
				" ORDER BY l.time_ms, l.id LIMIT "+strconv.Itoa(traceLogs), f.binds, func(rows *sql.Rows) error {
				log, err := scanLog(rows, sources)
				logs = append(logs, log)
				return err
			}); err != nil {
				return err
			}
		}
		errorEvents := []traceError{}
		if member.RequireAccess(app.ProductErrors, app.AccessRead) == nil {
			if errorEvents, err = traceErrorEvents(ctx, a.DB, member, requested, traceID); err != nil {
				return err
			}
		}
		if len(views) == 0 && len(logs) == 0 && len(errorEvents) == 0 {
			return app.NotFound()
		}
		truncated := len(views) > maxSpans
		if truncated {
			views, timings = views[:maxSpans], timings[:maxSpans]
		}
		ids := make(map[string]bool, len(views))
		for _, view := range views {
			ids[view.SpanID] = true
		}
		for index := range views {
			views[index].ParentMissing = views[index].ParentSpanID != "" && !ids[views[index].ParentSpanID]
		}
		detail := traceDetailView{TraceID: traceID, Truncated: truncated, Spans: views, Logs: logs, Errors: errorEvents}
		if len(timings) > 0 {
			startUs, endUs := timings[0].startUs, saturatingAdd(timings[0].startUs, timings[0].durationUs)
			for _, t := range timings[1:] {
				startUs = min(startUs, t.startUs)
				endUs = max(endUs, saturatingAdd(t.startUs, t.durationUs))
			}
			detail.StartMs = jsonFloat(float64(startUs) / 1000)
			detail.DurationMs = jsonFloat(float64(endUs-startUs) / 1000)
		} else if len(logs) > 0 {
			detail.StartMs = jsonFloat(float64(logs[0].TimeMs))
		}
		app.WriteJSON(w, http.StatusOK, detail)
		return nil
	}
}

// traceErrorEvents are the error events of the trace in the apps the member
// can see, in project when given. The caller checks errors:read. A token's limit reaches an app through its
// project or by id, as the error store's visible apps.
func traceErrorEvents(ctx context.Context, db platform.Querier, member *app.Member, project *platform.ID, traceID string) ([]traceError, error) {
	f := &filter{}
	id := f.text(traceID)
	workspace := f.text(member.WorkspaceID.String())
	f.push("e.trace_id = " + id + " AND p.workspace_id = " + workspace)
	if project != nil {
		f.push("a.project_id = " + f.text(project.String()))
	}
	if member.Limit != nil {
		reach := []string{"1 = 0"}
		for _, project := range member.Limit.Projects {
			reach = append(reach, "a.project_id = "+f.text(project.String()))
		}
		for _, errorApp := range member.Limit.ErrorApps {
			reach = append(reach, "a.id = "+f.text(errorApp))
		}
		f.push("(" + strings.Join(reach, " OR ") + ")")
	}
	events := []traceError{}
	err := eachRow(ctx, db, "SELECT e.id, e.issue_id, e.title, e.level, e.timestamp, e.app_id FROM events e "+
		"JOIN error_apps a ON a.id = e.app_id JOIN projects p ON p.id = a.project_id "+
		"WHERE "+f.clause()+" ORDER BY e.timestamp, e.id LIMIT "+strconv.Itoa(traceErrors),
		f.binds, func(rows *sql.Rows) error {
			var e traceError
			err := rows.Scan(&e.EventID, &e.IssueID, &e.Title, &e.Level, &e.Timestamp, &e.AppID)
			events = append(events, e)
			return err
		})
	return events, err
}
