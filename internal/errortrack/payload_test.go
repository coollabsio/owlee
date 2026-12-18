package errortrack

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func mustValue(t *testing.T, text string) any {
	t.Helper()
	value, err := decodeValue([]byte(text))
	if err != nil {
		t.Fatalf("%v: %s", err, text)
	}
	return value
}

func str(text *string) string {
	if text == nil {
		return "<nil>"
	}
	return *text
}

func equal[T comparable](t *testing.T, got, want T) {
	t.Helper()
	if got != want {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestParsesEventAndIgnorableItems(t *testing.T) {
	event := `{"event_id":"abc","message":"hello"}`
	body := `{"event_id":"abc","dsn":"http://public@localhost/1"}` + "\n" +
		fmt.Sprintf(`{"type":"event","length":%d}`, len(event)) + "\n" + event + "\n" +
		`{"type":"session"}` + "\n" + `{"sid":"s"}` + "\n" +
		`{"type":"client_report","length":2}` + "\n" + `{}` + "\n"
	parsed, err := parseEnvelope([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	equal(t, len(parsed.items), 3)
	equal(t, parsed.items[0].itemType, "event")
	equal(t, string(parsed.items[0].payload), event)
	equal(t, parsed.items[1].itemType, "session")
	equal(t, string(parsed.items[1].payload), `{"sid":"s"}`)
	equal(t, parsed.items[2].itemType, "client_report")
	dsn, _ := getString(parsed.header, "dsn")
	equal(t, dsn, "http://public@localhost/1")
}

func TestItemLengthThatOverflowsIsTruncated(t *testing.T) {
	body := "{}\n{\"type\":\"event\",\"length\":18446744073709551615}\n{}"
	if _, err := parseEnvelope([]byte(body)); err != errEnvelopeTruncated {
		t.Fatalf("got %v", err)
	}
}

func TestEnvelopeAllowsAnEmptyHeaderLineAndCRLF(t *testing.T) {
	parsed, err := parseEnvelope([]byte("\r\n{\"type\":\"event\",\"length\":2}\r\n{}\r\n\r\n{\"type\":\"session\"}\r\n{\"a\":1}"))
	if err != nil {
		t.Fatal(err)
	}
	equal(t, len(parsed.items), 2)
	equal(t, string(parsed.items[0].payload), "{}")
	equal(t, string(parsed.items[1].payload), `{"a":1}`)
	if _, err := parseEnvelope([]byte("not json\n")); err != errEnvelopeHeader {
		t.Fatalf("got %v", err)
	}
	if _, err := parseEnvelope([]byte("{}\nnot json\n")); err != errEnvelopeItemHeader {
		t.Fatalf("got %v", err)
	}
}

func TestNumbersPrintInTheStoredFormat(t *testing.T) {
	for literal, want := range map[string]string{
		"1":                      "1",
		"-7":                     "-7",
		"18446744073709551615":   "18446744073709551615",
		"100000000000000000000":  "1e+20",
		"1.0":                    "1.0",
		"1.50":                   "1.5",
		"1700000000.5":           "1700000000.5",
		"1e3":                    "1000.0",
		"1e16":                   "1e+16",
		"1e15":                   "1000000000000000.0",
		"123456.789e3":           "123456789.0",
		"5e-324":                 "5e-324",
		"1.7976931348623157e308": "1.7976931348623157e+308",
		"0.00001":                "0.00001",
		"0.000001":               "1e-6",
		"1.5e-7":                 "1.5e-7",
		"-0":                     "-0.0",
		"123456789012345680000":  "1.2345678901234568e+20",
	} {
		equal(t, marshalValue(mustValue(t, literal)), want)
	}
	equal(t, marshalValue(mustValue(t, `{"b":"<a&b>","a":[1,null,true]}`)), `{"a":[1,null,true],"b":"<a&b>"}`)
	// marshalValue leaves U+2028 and U+2029 raw. A backslash before `u2028` is not that character.
	equal(t, marshalValue(mustValue(t, `"a\u2028b\u2029c \\u2028 \\\u2029 \b\f\u001f\u007f"`)), "\"a\u2028b\u2029c \\\\u2028 \\\\\u2029 \\b\\f\\u001f\u007f\"")
	for _, bad := range []string{"", "{} x", "[1,]", "\xff", "1e999", strings.Repeat("[", 128) + strings.Repeat("]", 128)} {
		if _, err := decodeValue([]byte(bad)); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	mustValue(t, strings.Repeat("[", 127)+strings.Repeat("]", 127))
}

const sampleEvent = `{
	"event_id": "9EC79C33-EC99-42AB-8353-589FCB2E04DC",
	"timestamp": 1700000000.5,
	"level": "error",
	"platform": "php",
	"environment": "production",
	"release": "php@1",
	"sdk": {"name": "sentry.php", "version": "4.10.0"},
	"exception": {
		"values": [{
			"type": "RuntimeException",
			"value": "disk full on volume 12",
			"mechanism": {"type": "generic", "handled": false},
			"stacktrace": {
				"frames": [
					{"filename": "/vendor/lib.php", "function": "boot", "lineno": 10, "in_app": false},
					{
						"filename": "/app/src/Store.php",
						"function": "save",
						"lineno": 42,
						"in_app": true,
						"context_line": "throw new RuntimeException('disk full');",
						"pre_context": ["$disk->check();"],
						"post_context": ["}"]
					}
				]
			}
		}]
	},
	"breadcrumbs": {"values": [{"category": "query", "message": "insert", "level": "info"}]},
	"tags": {"runtime": "php"},
	"contexts": {"runtime": {"name": "php", "version": "8.3"}},
	"user": {"id": "7"},
	"request": {"method": "POST", "url": "http://app/checkout"}
}`

func sample(t *testing.T) map[string]any {
	return mustValue(t, sampleEvent).(map[string]any)
}

func firstException(raw map[string]any) map[string]any {
	return raw["exception"].(map[string]any)["values"].([]any)[0].(map[string]any)
}

func TestNormalizesExceptionStackAndGroupsWithoutNumbers(t *testing.T) {
	event := normalizeEvent(sample(t))
	equal(t, event.EventID, "9ec79c33ec9942ab8353589fcb2e04dc")
	equal(t, event.Timestamp, "2023-11-14T22:13:20.500Z")
	equal(t, len(event.Exceptions), 1)
	equal(t, str(event.Exceptions[0].Type), "RuntimeException")
	equal(t, *event.Exceptions[0].Handled, false)
	equal(t, len(event.Exceptions[0].Frames), 2)
	equal(t, len(event.Exceptions[0].Frames[1].PreContext), 1)
	equal(t, *event.Exceptions[0].Frames[1].Lineno, uint32(42))
	equal(t, event.SDK.Name, "sentry.php")
	equal(t, event.Tags[0], eventTag{Key: "runtime", Value: "php"})
	equal(t, str(event.Culprit), "save")
	equal(t, event.Title, "RuntimeException: disk full on volume 12")

	other := sample(t)
	firstException(other)["value"] = "disk full on volume 99"
	other["event_id"] = "ffff"
	equal(t, normalizeEvent(other).Fingerprint, event.Fingerprint)
	// The fingerprint is pinned, so stored issues keep grouping new events.
	equal(t, event.Fingerprint, fingerprintHex("RuntimeException\nsave@Store.php"))
}

func fingerprintHex(material string) string {
	return fingerprintOf(map[string]any{"fingerprint": []any{material}}, nil, nil)
}

// sentry-go 0.50 sends `exception` as a list, including the unwrap chain of
// `fmt.Errorf("%w")`. The `{values: [...]}` and single-object forms stay valid.
func TestSentryGoListExceptionKeepsTypeValueAndStack(t *testing.T) {
	event := normalizeEvent(mustValue(t, `{
		"event_id": "3d2efac98c7640f79433f6441636b087",
		"level": "error",
		"platform": "go",
		"sdk": {"name": "sentry.go", "version": "0.50.0", "packages": [{"name": "sentry-go", "version": "0.50.0"}]},
		"contexts": {
			"os": {"name": "linux"},
			"runtime": {"name": "go", "version": "go1.27.5"}
		},
		"exception": [
			{
				"type": "*errors.errorString",
				"value": "payment declined",
				"mechanism": {"type": "chained", "source": "unwrap", "parent_id": 0, "exception_id": 1}
			},
			{
				"type": "*fmt.wrapError",
				"value": "checkout failed: payment declined",
				"stacktrace": {"frames": [
					{"function": "checkout", "module": "shop", "filename": "pay.go", "abs_path": "/app/pay.go", "lineno": 18, "in_app": true},
					{"function": "main.main", "module": "main", "filename": "main.go", "abs_path": "/app/main.go", "lineno": 32, "in_app": true}
				]},
				"mechanism": {"type": "generic", "exception_id": 0}
			}
		]
	}`))
	equal(t, len(event.Exceptions), 2)
	equal(t, str(event.Exceptions[0].Type), "*errors.errorString")
	equal(t, str(event.Exceptions[0].Value), "payment declined")
	equal(t, str(event.Exceptions[0].Mechanism), "chained")
	equal(t, str(event.Exceptions[1].Type), "*fmt.wrapError")
	equal(t, str(event.Exceptions[1].Value), "checkout failed: payment declined")
	equal(t, len(event.Exceptions[1].Frames), 2)
	equal(t, str(event.Exceptions[1].Frames[1].Function), "main.main")
	equal(t, event.Title, "*fmt.wrapError: checkout failed: payment declined")
	equal(t, str(event.Culprit), "main.main")
	equal(t, event.SDK.Name, "sentry.go")

	values := normalizeEvent(mustValue(t, `{"exception": {"values": [{"type": "*fmt.wrapError", "value": "checkout failed: payment declined"}]}}`))
	equal(t, values.Title, event.Title)
	single := normalizeEvent(mustValue(t, `{"exception": {"type": "*fmt.wrapError", "value": "checkout failed: payment declined"}}`))
	equal(t, single.Title, event.Title)
	equal(t, len(single.Exceptions), 1)
}

func TestTheEventPrintsWithSortedKeys(t *testing.T) {
	event := normalizeEvent(mustValue(t, `{"event_id":"9ec79c33ec9942ab8353589fcb2e04dc","timestamp":"2026-01-02T03:04:05Z","message":"boom","tags":[["b",2],["a",null]]}`))
	equal(t, marshalValue(event.sorted()), `{"breadcrumbs":[],"contexts":{},"culprit":null,"environment":null,`+
		`"eventId":"9ec79c33ec9942ab8353589fcb2e04dc","exceptions":[],"extra":{},`+
		`"fingerprint":"`+event.Fingerprint+`","level":"error","logger":null,"message":"boom","platform":null,"processingErrors":[],`+
		`"raw":{"event_id":"9ec79c33ec9942ab8353589fcb2e04dc","message":"boom","tags":[["b",2],["a",null]],"timestamp":"2026-01-02T03:04:05Z"},`+
		`"release":null,"request":{},"sdk":null,"serverName":null,`+
		`"tags":[{"key":"b","value":"2"},{"key":"a","value":""}],"timestamp":"2026-01-02T03:04:05.000Z",`+
		`"title":"boom","transaction":null,"user":{}}`)
}

func TestUsesThreadStackWhenExceptionHasNoFrames(t *testing.T) {
	event := normalizeEvent(mustValue(t, `{
		"exception": {"values": [{"type": "ExampleError", "value": "manual"}]},
		"threads": {"values": [{
			"current": true,
			"stacktrace": {"frames": [
				{"filename": "main.rs", "function": "checkout::main", "lineno": 12, "in_app": true}
			]}
		}]}
	}`))
	equal(t, len(event.Exceptions[0].Frames), 1)
	equal(t, str(event.Exceptions[0].Frames[0].Function), "checkout::main")
	equal(t, str(event.Culprit), "checkout::main")
}

func TestRustGroupingIgnoresSDKFramesAndThreadAttachment(t *testing.T) {
	app := `{"filename": "main.rs", "abs_path": "/workspace/examples/rust/src/main.rs", "function": "owlee_rust_example::main", "lineno": 40, "in_app": true}`
	sentry := func(hash string) string {
		return `{"function": "sentry_backtrace[` + hash + `]::current_stacktrace", "filename": "backtrace.rs", "in_app": true}`
	}
	withStack := normalizeEvent(mustValue(t, `{"exception": {"values": [{
		"type": "ExampleError", "value": "manual error from the Rust example",
		"stacktrace": {"frames": [`+app+`, `+sentry("aaa111")+`]}}]}}`))
	threadOnly := normalizeEvent(mustValue(t, `{
		"exception": {"values": [{"type": "ExampleError", "value": "manual error from the Rust example"}]},
		"threads": {"values": [{"current": true, "stacktrace": {"frames": [`+app+`, `+sentry("bbb222")+`]}}]}}`))
	equal(t, withStack.Fingerprint, threadOnly.Fingerprint)
	equal(t, str(withStack.Culprit), "owlee_rust_example::main")
	equal(t, str(threadOnly.Culprit), "owlee_rust_example::main")
	frames := withStack.Exceptions[0].Frames
	equal(t, frames[0].InApp, true)
	equal(t, frames[1].InApp, false)

	panicEvent := func(closure string) *normalizedEvent {
		return normalizeEvent(mustValue(t, `{"exception": {"values": [{"type": "panic", "value": "panic from the Rust example",
			"stacktrace": {"frames": [{"filename": "main.rs", "function": "owlee_rust_example::main::{{closure#`+closure+`}}", "lineno": 43, "in_app": true}]}}]}}`))
	}
	equal(t, panicEvent("1").Fingerprint, panicEvent("2").Fingerprint)
}

func TestReplacesAnEventIDThatIsNot32Hex(t *testing.T) {
	for _, bad := range []string{"abc", "zzc79c33ec9942ab8353589fcb2e04dc", strings.Repeat("a", 5000)} {
		event := normalizeEvent(map[string]any{"event_id": bad, "message": "x"})
		if event.EventID == bad || len(event.EventID) != 32 || !isLowerHex(event.EventID) {
			t.Fatalf("event id %q", event.EventID)
		}
	}
}

func TestCapsTheFieldsStoredAsColumns(t *testing.T) {
	long := strings.Repeat("é", 5000)
	event := normalizeEvent(map[string]any{
		"message": "x", "platform": long, "environment": long, "release": long,
		"server_name": long, "transaction": long, "logger": long,
	})
	label := strings.Repeat("é", 63) + "…"
	name := strings.Repeat("é", 199) + "…"
	equal(t, str(event.Platform), label)
	equal(t, str(event.Environment), label)
	equal(t, str(event.Release), name)
	equal(t, str(event.ServerName), name)
	equal(t, str(event.Transaction), name)
	equal(t, str(event.Logger), name)
	equal(t, str(event.Culprit), name)

	fromFrame := normalizeEvent(mustValue(t, `{"exception": {"values": [{"type": "E",
		"stacktrace": {"frames": [{"function": "`+strings.Repeat("f", 5000)+`", "in_app": true}]}}]}}`))
	equal(t, str(fromFrame.Culprit), strings.Repeat("f", 199)+"…")
}

func TestTimestampsAreRFC3339AndNeverInTheFuture(t *testing.T) {
	now, _ := time.Parse(time.RFC3339Nano, "2026-11-21T12:00:00.250Z")
	stamp := func(literal string) string {
		return timestampOf(mustValue(t, literal), true, now)
	}
	received := "2026-11-21T12:00:00.250Z"
	for _, literal := range []string{
		`"zzzz"`, `"9999-12-31T23:59:59Z"`, `"2026-11-22T12:00:01Z"`, `253402300799`, `1e300`, `-5`, `{"a": 1}`, `null`,
	} {
		equal(t, stamp(literal), received)
	}
	equal(t, timestampOf(nil, false, now), received)
	equal(t, stamp(`"2026-11-22T12:00:00Z"`), "2026-11-22T12:00:00.000Z")
	equal(t, stamp(`"2026-11-21T14:00:00+02:00"`), "2026-11-21T12:00:00.000Z")
	equal(t, stamp(`"2026-11-20T08:30:00.123456"`), "2026-11-20T08:30:00.123Z")
	equal(t, stamp(`1700000000.5`), "2023-11-14T22:13:20.500Z")
	equal(t, stamp(`"1700000000"`), "2023-11-14T22:13:20.000Z")
}

func TestHonorsSDKFingerprint(t *testing.T) {
	raw := sample(t)
	raw["fingerprint"] = []any{"custom-group"}
	other := sample(t)
	other["fingerprint"] = []any{"custom-group"}
	firstException(other)["type"] = "Other"
	equal(t, normalizeEvent(raw).Fingerprint, normalizeEvent(other).Fingerprint)

	plain := sample(t)
	plain["fingerprint"] = []any{"{{ default }}"}
	equal(t, normalizeEvent(plain).Fingerprint, normalizeEvent(sample(t)).Fingerprint)
}

// A minified browser frame keeps its function but not its hashed URL, and a
// frame with an unknown function and a URL does not count at all.
func TestURLsAndUnknownFunctionsDoNotGroup(t *testing.T) {
	fingerprint := func(file, extra string) string {
		return normalizeEvent(mustValue(t, fmt.Sprintf(`{"exception": {"values": [{"type": "TypeError", "stacktrace": {"frames": [
			{"filename": %q, "function": %q, "lineno": 3, "in_app": true},
			{"filename": %[1]q, "function": "parseOrder", "lineno": 3, "in_app": true}
		]}}]}}`, file, extra))).Fingerprint
	}
	a := fingerprint("https://shop.example/assets/index-4f2a.js", "?")
	equal(t, a, fingerprint("https://shop.example/assets/index-9b1c.js", "<anonymous>"))
	if a == fingerprint("https://shop.example/assets/index-9b1c.js", "boot") {
		t.Fatal("a known function groups apart")
	}
	if fingerprint("src/a.ts", "?") == fingerprint("src/b.ts", "?") {
		t.Fatal("a file that is not a URL groups apart")
	}
}

func TestTruncatesStacksBreadcrumbsTagsAndMessages(t *testing.T) {
	var frames, crumbs []any
	for index := range 80 {
		frames = append(frames, map[string]any{
			"filename":     fmt.Sprintf("/app/file%d.rs", index),
			"function":     "run",
			"context_line": strings.Repeat("x", 800),
			"pre_context":  []any{strings.Repeat("y", 400), "z", "a", "b", "c", "d", "e"},
		})
		crumbs = append(crumbs, map[string]any{"message": fmt.Sprintf("crumb-%d-%s", index, strings.Repeat("b", 2000))})
	}
	tags := map[string]any{}
	for index := range 40 {
		tags[fmt.Sprintf("key%02d", index)] = strings.Repeat("v", 300)
	}
	raw := map[string]any{
		"message": strings.Repeat("m", 20_000),
		"exception": map[string]any{"values": []any{map[string]any{
			"type": "Panic", "value": strings.Repeat("e", 20_000), "stacktrace": map[string]any{"frames": frames},
		}}},
		"breadcrumbs": map[string]any{"values": crumbs},
		"tags":        tags,
	}
	limitRawEvent(raw)
	message := raw["message"].(string)
	equal(t, utf8.RuneCountInString(message), maxMessage)
	equal(t, strings.HasSuffix(message, "…"), true)
	exception := firstException(raw)
	clipped := exception["stacktrace"].(map[string]any)["frames"].([]any)
	equal(t, len(clipped), maxFrames)
	first := clipped[0].(map[string]any)
	equal(t, first["filename"].(string), "/app/file30.rs")
	equal(t, utf8.RuneCountInString(first["context_line"].(string)), maxLine)
	equal(t, len(first["pre_context"].([]any)), maxContextLines)
	equal(t, utf8.RuneCountInString(first["pre_context"].([]any)[0].(string)), 300)
	keptCrumbs := raw["breadcrumbs"].(map[string]any)["values"].([]any)
	equal(t, len(keptCrumbs), maxBreadcrumbs)
	firstCrumb := keptCrumbs[0].(map[string]any)["message"].(string)
	equal(t, strings.HasPrefix(firstCrumb, "crumb-30-"), true)
	equal(t, utf8.RuneCountInString(firstCrumb), 1024)
	keptTags := raw["tags"].(map[string]any)
	equal(t, len(keptTags), maxTags)
	equal(t, utf8.RuneCountInString(keptTags["key00"].(string)), maxTagValue)
	if _, dropped := keptTags["key30"]; dropped {
		t.Fatal("key30 sorts after the 30 kept tags")
	}
	equal(t, utf8.RuneCountInString(exception["value"].(string)), maxMessage)

	var listFrames []any
	for index := range 80 {
		listFrames = append(listFrames, map[string]any{
			"filename": fmt.Sprintf("/app/file%d.go", index),
			"function": "run",
		})
	}
	listed := map[string]any{
		"exception": []any{map[string]any{
			"type": "*fmt.wrapError", "value": strings.Repeat("e", 20_000),
			"stacktrace": map[string]any{"frames": listFrames},
		}},
	}
	limitRawEvent(listed)
	listedException := listed["exception"].([]any)[0].(map[string]any)
	equal(t, utf8.RuneCountInString(listedException["value"].(string)), maxMessage)
	equal(t, len(listedException["stacktrace"].(map[string]any)["frames"].([]any)), maxFrames)
}

func TestClipsDepthArraysAndKeys(t *testing.T) {
	raw := mustValue(t, `{"extra":{"a":{"b":{"c":{"d":{"e":{"f":{"g":{"h":{"i":1}}}}}}}}},"tags":[["k",5],["n",null]]}`).(map[string]any)
	wide := map[string]any{}
	for index := range 60 {
		wide[fmt.Sprintf("k%02d", index)] = index
	}
	raw["wide"] = wide
	raw["list"] = make([]any, 150)
	limitRawEvent(raw)
	equal(t, marshalValue(raw["extra"]), `{"a":{"b":{"c":{"d":{"e":{"f":{"g":{"h":null}}}}}}}}`)
	equal(t, marshalValue(raw["tags"]), `[["k","5"],["n",""]]`)
	equal(t, len(raw["wide"].(map[string]any)), maxKeys)
	equal(t, len(raw["list"].([]any)), maxArray)
}

const replayID = "0123456789abcdef0123456789abcdef"

var rrwebEvents = []byte(`[{"type":4,"data":{"href":"https://shop.example/"},"timestamp":1}]`)

func replayEvent(segment int) map[string]any {
	return map[string]any{
		"type":                   "replay_event",
		"replay_id":              replayID,
		"replay_type":            "buffer",
		"segment_id":             segment,
		"timestamp":              1_800_000_005.5,
		"replay_start_timestamp": 1_800_000_000.0,
		"urls":                   []any{"https://shop.example/cart?token=abc", 7, ""},
		"release":                "shop@1.0",
		"user":                   map[string]any{"id": "42", "email": "ada@example.com"},
		"request":                map[string]any{"url": "https://shop.example/", "headers": map[string]any{"User-Agent": "Firefox/130"}},
	}
}

func recordingItem(segment int, body []byte) []byte {
	return append([]byte(fmt.Sprintf("{\"segment_id\":%d}\n", segment)), body...)
}

func zlibBytes(t *testing.T, body []byte, level int) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer, err := zlib.NewWriterLevel(&buffer, level)
	if err != nil {
		t.Fatal(err)
	}
	writer.Write(body)
	writer.Close()
	return buffer.Bytes()
}

func parseSegment(segment int, body []byte) (*replaySegment, error) {
	event, _ := json.Marshal(replayEvent(segment))
	return parseReplay(event, recordingItem(segment, body), 1024*1024)
}

func refused(t *testing.T, err error, reason string) {
	t.Helper()
	if err == nil || err.Error() != "malformed replay: "+reason {
		t.Fatalf("got %v, want %s", err, reason)
	}
}

func TestAZlibRecordingIsKeptAsSent(t *testing.T) {
	compressed := zlibBytes(t, rrwebEvents, zlib.DefaultCompression)
	equal(t, string(compressed[:2]), "\x78\x9c")
	segment, err := parseSegment(3, compressed)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, segment.replayID, replayID)
	equal(t, segment.segmentID, 3)
	equal(t, segment.replayType, "buffer")
	equal(t, segment.encoding, encodingDeflate)
	equal(t, string(segment.data), string(compressed))
	equal(t, *segment.timestampMs, 1_800_000_005_500)
	equal(t, *segment.startMs, 1_800_000_000_000)
	equal(t, strings.Join(segment.urls, "|"), "https://shop.example/cart?token=abc")
	equal(t, str(segment.release), "shop@1.0")
	equal(t, str(segment.userAgent), "Firefox/130")
	equal(t, str(segment.userLabel()), "ada@example.com")
}

func TestAPlainRecordingIsIdentity(t *testing.T) {
	segment, err := parseSegment(0, rrwebEvents)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, segment.encoding, encodingIdentity)
	equal(t, string(segment.data), string(rrwebEvents))
}

func TestOtherValidZlibHeadersPass(t *testing.T) {
	for _, level := range []int{zlib.NoCompression, zlib.BestSpeed, zlib.BestCompression} {
		compressed := zlibBytes(t, rrwebEvents, level)
		if string(compressed[:2]) == "\x78\x9c" {
			t.Fatalf("level %d has the default header", level)
		}
		segment, err := parseSegment(0, compressed)
		if err != nil {
			t.Fatal(err)
		}
		equal(t, segment.encoding, encodingDeflate)
	}
}

func TestAZlibHeaderWithABadCheckOrADictionaryIsMalformed(t *testing.T) {
	badCheck := zlibBytes(t, rrwebEvents, zlib.DefaultCompression)
	badCheck[1] = 0x9d
	_, err := parseSegment(0, badCheck)
	refused(t, err, "recording has a bad zlib header")
	// 0x78 0xbb passes the check but sets FDICT.
	dictionary := zlibBytes(t, rrwebEvents, zlib.DefaultCompression)
	dictionary[1] = 0xbb
	_, err = parseSegment(0, dictionary)
	refused(t, err, "recording has a bad zlib header")
}

func TestGzipRawDeflateAndJunkAreMalformed(t *testing.T) {
	var gzipped bytes.Buffer
	writer := gzip.NewWriter(&gzipped)
	writer.Write(rrwebEvents)
	writer.Close()
	var raw bytes.Buffer
	deflater, _ := flate.NewWriter(&raw, flate.DefaultCompression)
	deflater.Write(rrwebEvents)
	deflater.Close()
	for _, body := range [][]byte{gzipped.Bytes(), raw.Bytes(), []byte(`{"a":1}`), []byte("hello"), nil} {
		_, err := parseSegment(0, body)
		refused(t, err, "recording is neither zlib nor a JSON array")
	}
}

func TestMismatchedSegmentIDsAreMalformed(t *testing.T) {
	event, _ := json.Marshal(replayEvent(1))
	_, err := parseReplay(event, recordingItem(2, rrwebEvents), 1024)
	refused(t, err, "segment ids of the two items differ")
}

func TestSegment1000IsMalformed(t *testing.T) {
	_, err := parseSegment(1000, rrwebEvents)
	refused(t, err, "segment_id is not an integer from 0 to 999")
	segment, err := parseSegment(999, rrwebEvents)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, segment.segmentID, 999)
}

func TestReplayIDsMustBeLowercaseHex(t *testing.T) {
	for _, id := range []string{"0123456789ABCDEF0123456789ABCDEF", "0123456789abcdef", "0123456789abcdef0123456789abcdeg"} {
		value := replayEvent(0)
		value["replay_id"] = id
		event, _ := json.Marshal(value)
		_, err := parseReplay(event, recordingItem(0, rrwebEvents), 1024)
		refused(t, err, "replay_id is not 32 lowercase hex characters")
	}
}

func TestBytesAfterTheZlibStreamAreMalformed(t *testing.T) {
	compressed := append(zlibBytes(t, rrwebEvents, zlib.DefaultCompression), '\n')
	_, err := parseSegment(0, compressed)
	refused(t, err, "recording has bytes after the zlib stream")
}

func TestATruncatedOrCorruptZlibStreamIsMalformed(t *testing.T) {
	compressed := zlibBytes(t, rrwebEvents, zlib.DefaultCompression)
	_, err := parseSegment(0, compressed[:len(compressed)-2])
	refused(t, err, "recording is not a valid zlib stream")
	compressed[len(compressed)-1] ^= 0xff
	_, err = parseSegment(0, compressed)
	refused(t, err, "recording is not a valid zlib stream")
}

func TestARecordingThatInflatesPastTheLimitIsMalformed(t *testing.T) {
	big := []byte(`["` + strings.Repeat("a", 4*1024*1024) + `"]`)
	compressed := zlibBytes(t, big, zlib.BestCompression)
	if len(compressed) >= 64*1024 {
		t.Fatalf("compressed to %d bytes", len(compressed))
	}
	_, err := parseSegment(0, compressed)
	refused(t, err, "recording exceeds the size limit")
	_, err = parseSegment(0, big)
	refused(t, err, "recording exceeds the size limit")
	event, _ := json.Marshal(replayEvent(0))
	fits, err := parseReplay(event, recordingItem(0, compressed), len(big))
	if err != nil {
		t.Fatal(err)
	}
	equal(t, fits.encoding, encodingDeflate)
}

func TestARecordingThatIsNotAJSONArrayIsMalformed(t *testing.T) {
	for _, body := range [][]byte{
		zlibBytes(t, []byte(`{"type":4}`), zlib.DefaultCompression),
		zlibBytes(t, []byte(`[1,2`), zlib.DefaultCompression),
		zlibBytes(t, []byte(`[1] [2]`), zlib.DefaultCompression),
		[]byte(`[1,2`),
		[]byte(`[1] x`),
		[]byte(`[1 2]`),
		[]byte(`[{"a" 1}]`),
		[]byte(`[01]`),
		[]byte(`[1.]`),
		[]byte(`["\x"]`),
		[]byte(`[tru]`),
		[]byte(`[,]`),
	} {
		_, err := parseSegment(0, body)
		refused(t, err, "recording is not a JSON array")
	}
	for _, body := range []string{`[]`, "[ 1 , 2 ]\n", `[-0.5e+3,{"a":[true,false,null],"b":"é\n"},"x"]`} {
		if _, err := parseSegment(0, []byte(body)); err != nil {
			t.Fatalf("%s: %v", body, err)
		}
	}
}
