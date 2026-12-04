package telemetry

import (
	"encoding/hex"
	"strings"

	logscollector "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	tracecollector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"

	"github.com/coollabsio/owlee/internal/scrub"
)

// Level is a stored log level. The order is the severity order.
type Level int

const (
	LevelTrace Level = iota
	LevelDebug
	LevelInfo
	LevelWarn
	LevelError
	LevelFatal
)

var levelNames = [...]string{"trace", "debug", "info", "warn", "error", "fatal"}

func (l Level) String() string { return levelNames[l] }

// parseLevel takes the stored names only, as the search language does.
func parseLevel(text string) (Level, bool) {
	for index, name := range levelNames {
		if name == text {
			return Level(index), true
		}
	}
	return 0, false
}

// levelOf uses the severity_number ranges of the OTLP log data model, else the text.
func levelOf(number int32, text string) Level {
	switch {
	case number >= 1 && number <= 4:
		return LevelTrace
	case number >= 5 && number <= 8:
		return LevelDebug
	case number >= 9 && number <= 12:
		return LevelInfo
	case number >= 13 && number <= 16:
		return LevelWarn
	case number >= 17 && number <= 20:
		return LevelError
	case number >= 21 && number <= 24:
		return LevelFatal
	}
	switch asciiLower(strings.TrimSpace(text)) {
	case "trace":
		return LevelTrace
	case "debug":
		return LevelDebug
	case "warn", "warning":
		return LevelWarn
	case "error", "err":
		return LevelError
	case "fatal", "critical", "crit", "emerg", "emergency", "alert", "panic":
		return LevelFatal
	}
	return LevelInfo
}

type logRow struct {
	timeMs       int64
	level        Level
	severityText string
	service      string
	environment  string
	host         string
	body         string
	// 32 lowercase hex characters, or nil when absent or invalid.
	traceID *string
	// 16 lowercase hex characters, or nil when absent or invalid.
	spanID         *string
	attributes     []attributePair
	attributesJSON string
	resourceJSON   string
}

type resource struct {
	service, environment, host, json string
}

func resourceOf(list []*commonpb.KeyValue) resource {
	text := func(key string) (string, bool) {
		value, ok := stringAttribute(list, key)
		return cutBytes(value, MaxValueBytes), ok
	}
	r := resource{service: "unknown_service", json: jsonText(attributes(list).json)}
	if service, ok := text("service.name"); ok {
		r.service = service
	}
	if environment, ok := text("deployment.environment.name"); ok {
		r.environment = environment
	} else if environment, ok := text("deployment.environment"); ok {
		r.environment = environment
	}
	r.host, _ = text("host.name")
	return r
}

// normalizeLogs makes one row for each log record. A record is never dropped:
// what is above a limit is cut. receivedMs is the time of a record with no timestamp.
func normalizeLogs(request *logscollector.ExportLogsServiceRequest, receivedMs int64) []logRow {
	var rows []logRow
	for _, resourceLogs := range request.GetResourceLogs() {
		res := resourceOf(resourceLogs.GetResource().GetAttributes())
		for _, scope := range resourceLogs.GetScopeLogs() {
			for _, record := range scope.GetLogRecords() {
				set := attributes(record.GetAttributes())
				nanos := record.GetTimeUnixNano()
				if nanos == 0 {
					nanos = record.GetObservedTimeUnixNano()
				}
				timeMs := receivedMs
				if nanos > 0 {
					timeMs = int64(nanos / 1_000_000)
				}
				rows = append(rows, logRow{
					timeMs:         timeMs,
					level:          levelOf(int32(record.GetSeverityNumber()), record.GetSeverityText()),
					severityText:   cutChars(record.GetSeverityText(), MaxKeyChars),
					service:        res.service,
					environment:    res.environment,
					host:           res.host,
					body:           bodyText(record.GetBody()),
					traceID:        hexID(record.GetTraceId(), 16),
					spanID:         hexID(record.GetSpanId(), 8),
					attributes:     set.pairs,
					attributesJSON: jsonText(set.json),
					resourceJSON:   res.json,
				})
			}
		}
	}
	return rows
}

// hexID is nil for an id of the wrong length or of all zeroes, which OTLP calls invalid.
func hexID(id []byte, length int) *string {
	if len(id) != length {
		return nil
	}
	for _, b := range id {
		if b != 0 {
			text := hex.EncodeToString(id)
			return &text
		}
	}
	return nil
}

// Events and links kept for each span.
const (
	maxEvents = 32
	maxLinks  = 32
)

type spanKind int

const (
	kindInternal spanKind = iota
	kindServer
	kindClient
	kindProducer
	kindConsumer
)

var kindNames = [...]string{"internal", "server", "client", "producer", "consumer"}

func (k spanKind) String() string { return kindNames[k] }

func parseKind(text string) (spanKind, bool) {
	for index, name := range kindNames {
		if name == text {
			return spanKind(index), true
		}
	}
	return 0, false
}

// kindOf reads the OTLP enum. Unspecified is internal, as the specification allows.
func kindOf(number int32) spanKind {
	switch number {
	case 2:
		return kindServer
	case 3:
		return kindClient
	case 4:
		return kindProducer
	case 5:
		return kindConsumer
	}
	return kindInternal
}

type spanStatus int

const (
	statusUnset spanStatus = iota
	statusOK
	statusError
)

var statusNames = [...]string{"unset", "ok", "error"}

func (s spanStatus) String() string { return statusNames[s] }

func parseStatus(text string) (spanStatus, bool) {
	for index, name := range statusNames {
		if name == text {
			return spanStatus(index), true
		}
	}
	return 0, false
}

func statusOf(code int32) spanStatus {
	switch code {
	case 1:
		return statusOK
	case 2:
		return statusError
	}
	return statusUnset
}

type spanRow struct {
	traceID string
	spanID  string
	// Empty for a root span.
	parentSpanID  string
	service       string
	environment   string
	host          string
	name          string
	kind          spanKind
	startUs       int64
	durationUs    int64
	status        spanStatus
	statusMessage string
	// A root span, or a server or consumer span: one request into the service.
	isEntry        bool
	httpMethod     *string
	httpRoute      *string
	httpStatus     *int64
	attributes     []attributePair
	attributesJSON string
	// `[{"name", "timeMs", "attributes"}]`, as the trace page shows them.
	eventsJSON string
	// `[{"traceId", "spanId", "attributes"}]`.
	linksJSON    string
	resourceJSON string
}

func (s *spanRow) operation() string { return operation(s.name, s.httpMethod, s.httpRoute) }

// operation is `GET /checkout` from the method and route, the route alone, else the span name.
func operation(name string, method, route *string) string {
	switch {
	case method != nil && route != nil:
		return *method + " " + *route
	case method == nil && route != nil:
		return *route
	}
	return name
}

// normalizeSpans returns span rows, and how many spans were dropped for an
// invalid trace or span id. Nothing else drops a span: what is above a limit is cut.
func normalizeSpans(request *tracecollector.ExportTraceServiceRequest, receivedMs int64) ([]spanRow, uint64) {
	var rows []spanRow
	var invalid uint64
	for _, resourceSpans := range request.GetResourceSpans() {
		res := resourceOf(resourceSpans.GetResource().GetAttributes())
		for _, scope := range resourceSpans.GetScopeSpans() {
			for _, span := range scope.GetSpans() {
				if row, ok := makeSpanRow(span, &res, receivedMs); ok {
					rows = append(rows, row)
				} else {
					invalid++
				}
			}
		}
	}
	return rows, invalid
}

func makeSpanRow(span *tracepb.Span, res *resource, receivedMs int64) (spanRow, bool) {
	traceID := hexID(span.GetTraceId(), 16)
	spanID := hexID(span.GetSpanId(), 8)
	if traceID == nil || spanID == nil {
		return spanRow{}, false
	}
	parentSpanID := ""
	if parent := hexID(span.GetParentSpanId(), 8); parent != nil {
		parentSpanID = *parent
	}
	set := attributes(span.GetAttributes())
	text := func(keys ...string) *string {
		for _, key := range keys {
			if value, ok := set.json[key].(string); ok {
				return &value
			}
		}
		return nil
	}
	httpMethod := text("http.request.method", "http.method")
	httpRoute := text("http.route")
	var httpStatus *int64
	for _, key := range []string{"http.response.status_code", "http.status_code"} {
		switch v := set.json[key].(type) {
		case int64:
			httpStatus = &v
		case string:
			if number, ok := parseI64(v); ok {
				httpStatus = &number
			}
		}
		if httpStatus != nil {
			break
		}
	}
	kind := kindOf(int32(span.GetKind()))
	startUs := receivedMs * 1000
	if start := span.GetStartTimeUnixNano(); start > 0 {
		startUs = int64(start / 1000)
	}
	var durationUs int64
	if end, start := span.GetEndTimeUnixNano(), span.GetStartTimeUnixNano(); end > start {
		durationUs = int64((end - start) / 1000)
	}
	events := []any{}
	for index, event := range span.GetEvents() {
		if index == maxEvents {
			break
		}
		events = append(events, map[string]any{
			"name":       scrubbed(event.GetName()),
			"timeMs":     float64(event.GetTimeUnixNano()/1000) / 1000.0,
			"attributes": attributes(event.GetAttributes()).json,
		})
	}
	links := []any{}
	for index, link := range span.GetLinks() {
		if index == maxLinks {
			break
		}
		linkTrace, linkSpan := hexID(link.GetTraceId(), 16), hexID(link.GetSpanId(), 8)
		if linkTrace == nil || linkSpan == nil {
			continue
		}
		links = append(links, map[string]any{
			"traceId":    *linkTrace,
			"spanId":     *linkSpan,
			"attributes": attributes(link.GetAttributes()).json,
		})
	}
	return spanRow{
		traceID:        *traceID,
		spanID:         *spanID,
		parentSpanID:   parentSpanID,
		service:        res.service,
		environment:    res.environment,
		host:           res.host,
		name:           scrubbed(span.GetName()),
		kind:           kind,
		startUs:        startUs,
		durationUs:     durationUs,
		status:         statusOf(int32(span.GetStatus().GetCode())),
		statusMessage:  scrubbed(span.GetStatus().GetMessage()),
		isEntry:        parentSpanID == "" || kind == kindServer || kind == kindConsumer,
		httpMethod:     httpMethod,
		httpRoute:      httpRoute,
		httpStatus:     httpStatus,
		attributes:     set.pairs,
		attributesJSON: jsonText(set.json),
		eventsJSON:     jsonText(events),
		linksJSON:      jsonText(links),
		resourceJSON:   res.json,
	}, true
}

func scrubbed(text string) string { return cutBytes(scrub.Text(text), MaxValueBytes) }

// bucketBoundsUs are the upper bounds of the rollup buckets b00 to b18, in
// microseconds. b19 is above the last.
var bucketBoundsUs = [...]int64{
	1_000, 2_000, 5_000, 10_000, 25_000, 50_000, 100_000, 250_000, 500_000,
	1_000_000, 2_500_000, 5_000_000, 10_000_000, 25_000_000, 50_000_000,
	100_000_000, 250_000_000, 500_000_000, 1_000_000_000,
}

const buckets = len(bucketBoundsUs) + 1

// bucketIndex is the bucket of a duration. A bound belongs to the bucket below it.
func bucketIndex(durationUs int64) int {
	for index, bound := range bucketBoundsUs {
		if durationUs <= bound {
			return index
		}
	}
	return buckets - 1
}

// percentileMs is the quantile (0 to 1) of a histogram in milliseconds, or 0
// for an empty one. The value is interpolated linearly inside its bucket, from
// 0 for the first bucket. The last bucket has no upper bound, so a value in it
// is its lower bound, 1000 s.
func percentileMs(histogram *[buckets]int64, quantile float64) float64 {
	var total int64
	for _, count := range histogram {
		total += count
	}
	if total <= 0 {
		return 0
	}
	rank := min(max(quantile, 0), 1) * float64(total)
	below := 0.0
	for index, n := range histogram {
		count := float64(n)
		if count > 0 && below+count >= rank {
			lower := 0.0
			if index > 0 {
				lower = float64(bucketBoundsUs[index-1])
			}
			if index >= len(bucketBoundsUs) {
				return lower / 1000
			}
			fraction := min(max((rank-below)/count, 0), 1)
			return (lower + (float64(bucketBoundsUs[index])-lower)*fraction) / 1000
		}
		below += count
	}
	return 0
}

func asciiLower(text string) string {
	out := []byte(text)
	for i, c := range out {
		if c >= 'A' && c <= 'Z' {
			out[i] = c + 'a' - 'A'
		}
	}
	return string(out)
}
