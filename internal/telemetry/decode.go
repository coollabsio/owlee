package telemetry

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	logscollector "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	metricscollector "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	tracecollector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// Encoding is one of the two body encodings OTLP/HTTP defines.
type Encoding int

const (
	Protobuf Encoding = iota
	JSON
)

// encodingOf is false for a type OTLP/HTTP does not define.
func encodingOf(contentType string) (Encoding, bool) {
	mime, _, _ := strings.Cut(contentType, ";")
	mime = strings.TrimSpace(mime)
	switch {
	case strings.EqualFold(mime, "application/x-protobuf"), strings.EqualFold(mime, "application/protobuf"):
		return Protobuf, true
	case strings.EqualFold(mime, "application/json"):
		return JSON, true
	}
	return 0, false
}

func (e Encoding) contentType() string {
	if e == Protobuf {
		return "application/x-protobuf"
	}
	return "application/json"
}

// Signal is the OTLP signal of an intake path.
type Signal int

const (
	Logs Signal = iota
	Traces
	Metrics
)

func (s Signal) name() string {
	switch s {
	case Logs:
		return "logs"
	case Traces:
		return "traces"
	}
	return "metrics"
}

func decodeLogs(body []byte, encoding Encoding) (*logscollector.ExportLogsServiceRequest, error) {
	request := &logscollector.ExportLogsServiceRequest{}
	return request, decode(body, encoding, request)
}

func decodeTraces(body []byte, encoding Encoding) (*tracecollector.ExportTraceServiceRequest, error) {
	request := &tracecollector.ExportTraceServiceRequest{}
	return request, decode(body, encoding, request)
}

// countPoints counts the data points of an ExportMetricsServiceRequest. Owlee does not store metrics yet.
func countPoints(body []byte, encoding Encoding) (uint64, error) {
	request := &metricscollector.ExportMetricsServiceRequest{}
	if err := decode(body, encoding, request); err != nil {
		return 0, err
	}
	var count uint64
	for _, resource := range request.GetResourceMetrics() {
		for _, scope := range resource.GetScopeMetrics() {
			for _, metric := range scope.GetMetrics() {
				switch data := metric.GetData().(type) {
				case *metricspb.Metric_Gauge:
					count += uint64(len(data.Gauge.GetDataPoints()))
				case *metricspb.Metric_Sum:
					count += uint64(len(data.Sum.GetDataPoints()))
				case *metricspb.Metric_Histogram:
					count += uint64(len(data.Histogram.GetDataPoints()))
				case *metricspb.Metric_ExponentialHistogram:
					count += uint64(len(data.ExponentialHistogram.GetDataPoints()))
				case *metricspb.Metric_Summary:
					count += uint64(len(data.Summary.GetDataPoints()))
				}
			}
		}
	}
	return count, nil
}

// maxOTLPItems is the most log records or spans one request can hold. The
// OpenTelemetry SDKs export batches of 512, and the Collector's batch
// processor of about 8192. Each item takes memory before the daily cap is
// checked, so a request above it is refused with 413.
const maxOTLPItems = 16_384

var errTooManyItems = errors.New("the body holds more than " + strconv.Itoa(maxOTLPItems) + " log records or spans")

// maxOTLPElements is the most protobuf messages, or JSON object members and
// array items, one request can hold: attributes, values, events and links as
// well as log records and spans. An empty attribute is 2 bytes on the wire
// and about 120 bytes once decoded, so a 4 MB body of them took 250 MB in
// protobuf and 1 GB in JSON. At 2^19 a decode allocates at most about 65 MB
// in protobuf and 360 MB in JSON (100 MB live). Real data spends more than
// 8 bytes on each element (a key of a few characters and its value), so a
// body within the default 4 MB OWLEE_OTLP_MAX_BODY_BYTES does not reach it:
// a batch of 2048 log records with 64 attributes each is about 270,000
// messages.
const maxOTLPElements = 1 << 19

var errTooManyElements = errors.New("the body holds more than " + strconv.Itoa(maxOTLPElements) + " attributes, values, events, links or other elements")

// tooLarge is an error that refuses the body with 413.
func tooLarge(err error) bool {
	return errors.Is(err, errTooManyItems) || errors.Is(err, errTooManyElements)
}

// otlpItem is a message that maxOTLPItems counts.
func otlpItem(md protoreflect.MessageDescriptor) bool {
	name := md.FullName()
	return name == "opentelemetry.proto.logs.v1.LogRecord" || name == "opentelemetry.proto.trace.v1.Span"
}

// decode reads the body into message. A body with more than maxOTLPItems
// items or maxOTLPElements elements is errTooManyItems or
// errTooManyElements, found before the message is built.
func decode(body []byte, encoding Encoding, message proto.Message) error {
	if encoding == Protobuf {
		err := protoCheck(body, message.ProtoReflect().Descriptor())
		if err == nil {
			err = proto.Unmarshal(body, message)
		}
		if tooLarge(err) {
			return err
		}
		if err != nil {
			return errors.New("the body is not a valid OTLP protobuf message: " + err.Error())
		}
		return nil
	}
	if err := decodeOTLPJSON(body, message); tooLarge(err) {
		return err
	} else if err != nil {
		return errors.New("the body is not valid OTLP JSON: " + err.Error())
	}
	return nil
}

// exportResponse is `Export<Signal>ServiceResponse`, with a partial success when rejected is above 0.
func exportResponse(signal Signal, encoding Encoding, rejected uint64, message string) []byte {
	if encoding == JSON {
		if rejected == 0 {
			return []byte("{}")
		}
		field := map[Signal]string{Logs: "rejectedLogRecords", Traces: "rejectedSpans", Metrics: "rejectedDataPoints"}[signal]
		// int64 is a decimal string in OTLP/JSON.
		return appendJSON(nil, map[string]any{"partialSuccess": map[string]any{
			field:          strconv.FormatUint(rejected, 10),
			"errorMessage": message,
		}})
	}
	count := int64(min(rejected, 1<<63-1))
	var response proto.Message
	switch signal {
	case Logs:
		out := &logscollector.ExportLogsServiceResponse{}
		if rejected > 0 {
			out.PartialSuccess = &logscollector.ExportLogsPartialSuccess{RejectedLogRecords: count, ErrorMessage: message}
		}
		response = out
	case Traces:
		out := &tracecollector.ExportTraceServiceResponse{}
		if rejected > 0 {
			out.PartialSuccess = &tracecollector.ExportTracePartialSuccess{RejectedSpans: count, ErrorMessage: message}
		}
		response = out
	default:
		out := &metricscollector.ExportMetricsServiceResponse{}
		if rejected > 0 {
			out.PartialSuccess = &metricscollector.ExportMetricsPartialSuccess{RejectedDataPoints: count, ErrorMessage: message}
		}
		response = out
	}
	encoded, err := proto.Marshal(response)
	if err != nil {
		panic(err)
	}
	return encoded
}

// statusBody is a `google.rpc.Status`, the OTLP error body. code is a gRPC
// status code, such as 3 for a bad argument.
func statusBody(encoding Encoding, code int32, message string) []byte {
	if encoding == JSON {
		return appendJSON(nil, map[string]any{"code": int64(code), "message": message})
	}
	var out []byte
	if code != 0 {
		out = protowire.AppendTag(out, 1, protowire.VarintType)
		out = protowire.AppendVarint(out, uint64(int64(code)))
	}
	if message != "" {
		out = protowire.AppendTag(out, 2, protowire.BytesType)
		out = protowire.AppendString(out, message)
	}
	return out
}

func validJSON(text string) bool { return json.Valid([]byte(text)) }
