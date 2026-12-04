package telemetry

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
)

// The error texts are those of the Rust server (serde_json, opentelemetry-proto
// 0.33, prost 0.14) for the same bodies.
func TestDecodeLogsJSONLikeSerde(t *testing.T) {
	record := func(fields string) string {
		return `{"resourceLogs":[{"scopeLogs":[{"logRecords":[{` + fields + `}]}]}]}`
	}
	deep := func(levels int) string {
		value := `{"stringValue":"leaf"}`
		for i := 0; i < levels; i++ {
			value = `{"arrayValue":{"values":[` + value + `]}}`
		}
		return record(`"body":` + value)
	}
	for _, tc := range []struct{ name, body, want string }{
		{"enum name", record(`"severityNumber":"SEVERITY_NUMBER_WARN"`), `invalid type: string "SEVERITY_NUMBER_WARN", expected i32`},
		{"quoted int", record(`"severityNumber":"13"`), `invalid type: string "13", expected i32`},
		{"quoted u32", record(`"flags":"1"`), `invalid type: string "1", expected u32`},
		{"float for int", record(`"severityNumber":9.0`), "invalid type: floating point `9.0`, expected i32"},
		{"exponent for int", record(`"severityNumber":1e1`), "invalid type: floating point `10.0`, expected i32"},
		{"i32 range", record(`"severityNumber":3000000000`), "invalid value: integer `3000000000`, expected i32"},
		{"negative u32", record(`"droppedAttributesCount":-1`), "invalid value: integer `-1`, expected u32"},
		{"float nanos", record(`"timeUnixNano":1.5e18`), "invalid type: floating point `1.5e+18`, expected a u64 integer or a string containing a u64 integer"},
		{"negative nanos", record(`"timeUnixNano":-5`), "i64 value -5 is out of range for u64"},
		{"empty nanos", record(`"timeUnixNano":""`), "cannot parse integer from empty string"},
		{"float intValue", record(`"body":{"intValue":4.0}`), "data did not match any variant of untagged enum StringOrInt"},
		{"bad intValue", record(`"body":{"intValue":"abc"}`), "invalid digit found in string"},
		{"string double", record(`"body":{"doubleValue":"1.5"}`), `invalid type: string "1.5", expected f64`},
		{"null list", `{"resourceLogs":null}`, "invalid type: null, expected a sequence"},
		{"null attributes", record(`"attributes":null`), "invalid type: null, expected a sequence"},
		{"null string", record(`"severityText":null`), "invalid type: null, expected a string"},
		{"url-safe base64", record(`"body":{"bytesValue":"-_-_"}`), "Invalid symbol 45, offset 0."},
		{"unpadded base64", record(`"body":{"bytesValue":"aGVsbG8"}`), "Invalid padding"},
		{"trailing bits", record(`"body":{"bytesValue":"aGVsbG9="}`), "Invalid last symbol 57, offset 6."},
		{"body not an object", record(`"body":"plain"`), `invalid type: string "plain", expected struct AnyValue`},
		{"missing values", record(`"body":{"arrayValue":{}}`), "missing field `values`"},
		{"missing key", record(`"attributes":[{"value":{"stringValue":"x"}}]`), "missing field `key`"},
		{"short struct array", record(`"attributes":[["k"]]`), "invalid length 1, expected struct KeyValue with 3 elements"},
		{"long struct array", `[[],1]`, "invalid length 2, expected fewer elements in array"},
		{"long array in AnyValue", record(`"body":{"arrayValue":[[],1]}`), "invalid length 2, expected 1 element in sequence"},
		{"top-level number", `5`, "invalid type: integer `5`, expected struct ExportLogsServiceRequest"},
		{"lone surrogate", record(`"body":{"stringValue":"\ud800"}`), "unexpected end of hex escape at line 1 column 77"},
		{"invalid UTF-8", record("\"body\":{\"stringValue\":\"\xff\"}"), "invalid unicode code point at line 1 column 71"},
		{"depth 40", deep(40), "recursion limit exceeded at line 1 column 1055"},
		{"depth 39", deep(39), ""},
		{"top-level array", `[]`, ""},
		{"snake_case ignored", `{"resource_logs":[{"scope_logs":[]}]}`, ""},
		{"two variants", record(`"body":{"stringValue":"x","intValue":"5"}`), ""},
		{"quoted nanos", record(`"timeUnixNano":"+5"`), ""},
	} {
		_, err := decodeLogs([]byte(tc.body), JSON)
		got := ""
		if err != nil {
			got = strings.TrimPrefix(err.Error(), "the body is not valid OTLP JSON: ")
		}
		if got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestDecodeJSONValuesLikeSerde(t *testing.T) {
	request, err := decodeLogs([]byte(`{"resourceLogs":[{"scopeLogs":[{"logRecords":[
		{"timeUnixNano":"5","traceId":"zz","spanId":"ABCDEF0123456789","body":{"stringValue":"x","intValue":"5"}},
		{"timeUnixNano":6,"body":{"boolValue":true,"stringValue":null}}]}]}]}`), JSON)
	if err != nil {
		t.Fatal(err)
	}
	records := request.GetResourceLogs()[0].GetScopeLogs()[0].GetLogRecords()
	// The keys are read in sorted order and the last variant wins.
	if got := records[0].GetBody().GetStringValue(); got != "x" {
		t.Errorf("body %q, want x", got)
	}
	if len(records[0].GetTraceId()) != 0 || len(records[0].GetSpanId()) != 8 || records[0].GetTimeUnixNano() != 5 {
		t.Errorf("record 0 = %v", records[0])
	}
	if !records[1].GetBody().GetBoolValue() || records[1].GetTimeUnixNano() != 6 {
		t.Errorf("record 1 = %v", records[1])
	}

	// A flattened metric whose variant does not deserialize has no data.
	count, err := countPoints([]byte(`{"resourceMetrics":[{"scopeMetrics":[{"metrics":[
		{"name":"a","sum":{"dataPoints":[{"asInt":3}],"aggregationTemporality":"AGGREGATION_TEMPORALITY_CUMULATIVE"}},
		{"name":"b","gauge":{"dataPoints":[{}]},"sum":{"dataPoints":[{},{}]}}]}]}]}`), JSON)
	if err != nil || count != 1 {
		t.Errorf("count = %d, %v; want 1 (the first variant in sorted order)", count, err)
	}
}

func TestDecodeProtobufLikeProst(t *testing.T) {
	field := func(number protowire.Number, data []byte) []byte {
		return protowire.AppendBytes(protowire.AppendTag(nil, number, protowire.BytesType), data)
	}
	varint := func(number protowire.Number, value uint64) []byte {
		return protowire.AppendVarint(protowire.AppendTag(nil, number, protowire.VarintType), value)
	}
	request := func(record []byte) []byte { return field(1, field(2, field(2, record))) }
	nested := func(levels int) []byte {
		value := field(1, []byte("leaf"))
		for i := 0; i < levels; i++ {
			value = field(5, field(1, value))
		}
		return request(field(5, value))
	}
	const stack = "ScopeLogs.log_records: ResourceLogs.scope_logs: ExportLogsServiceRequest.resource_logs: "
	for _, tc := range []struct {
		name string
		body []byte
		want string
	}{
		{"request field as varint", varint(1, 5), "ExportLogsServiceRequest.resource_logs: invalid wire type: Varint (expected LengthDelimited)"},
		{"fixed64 as varint", request(varint(1, 5)), "LogRecord.time_unix_nano: " + stack + "invalid wire type: Varint (expected SixtyFourBit)"},
		{"fixed32 as varint", request(varint(8, 1)), "LogRecord.flags: " + stack + "invalid wire type: Varint (expected ThirtyTwoBit)"},
		{"enum as bytes", request(field(2, []byte("x"))), "LogRecord.severity_number: " + stack + "invalid wire type: LengthDelimited (expected Varint)"},
		{"oneof member", request(field(5, field(3, []byte("x")))), "AnyValue.value: LogRecord.body: " + stack + "invalid wire type: LengthDelimited (expected Varint)"},
		{"invalid UTF-8", request(field(3, []byte{0xff})), "LogRecord.severity_text: " + stack + "invalid string value: data is not UTF-8 encoded"},
		{"end group", request(protowire.AppendTag(nil, 95, protowire.EndGroupType)), stack + "unexpected end group tag"},
		{"field past its message", append(field(1, field(2, []byte{0x1a, 0x05, 'a', 'b'})), "cdef"...), "ResourceLogs.scope_logs: ExportLogsServiceRequest.resource_logs: delimited length exceeded"},
		{"depth 49", nested(49), "AnyValue.value: " + strings.Repeat("ArrayValue.values: AnyValue.value: ", 48) + "LogRecord.body: " + stack + "recursion limit reached"},
		{"depth 48", nested(48), ""},
		{"unknown fields", request(append(append(append(varint(99, 1), protowire.AppendTag(nil, 95, protowire.StartGroupType)...), varint(1, 1)...), protowire.AppendTag(nil, 95, protowire.EndGroupType)...)), ""},
	} {
		_, err := decodeLogs(tc.body, Protobuf)
		got := ""
		if err != nil {
			got = strings.TrimPrefix(err.Error(), "the body is not a valid OTLP protobuf message: failed to decode Protobuf message: ")
		}
		if got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
