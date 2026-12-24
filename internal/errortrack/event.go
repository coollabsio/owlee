package errortrack

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/coollabsio/owlee/internal/platform"

	"github.com/coollabsio/owlee/internal/scrub"
)

// normalizedEvent is what the issue feed and the event page read from a
// Sentry event.
type normalizedEvent struct {
	EventID     string          `json:"eventId"`
	Timestamp   string          `json:"timestamp"`
	Level       string          `json:"level"`
	Title       string          `json:"title"`
	Message     *string         `json:"message"`
	Culprit     *string         `json:"culprit"`
	Platform    *string         `json:"platform"`
	Environment *string         `json:"environment"`
	Release     *string         `json:"release"`
	ServerName  *string         `json:"serverName"`
	Transaction *string         `json:"transaction"`
	Logger      *string         `json:"logger"`
	Fingerprint string          `json:"fingerprint"`
	SDK         *sdkInfo        `json:"sdk"`
	Exceptions  []exceptionInfo `json:"exceptions"`
	// Always a list, never null.
	ProcessingErrors []processingError `json:"processingErrors"`
	Breadcrumbs      []breadcrumbInfo  `json:"breadcrumbs"`
	Tags             []eventTag        `json:"tags"`
	Contexts         map[string]any    `json:"contexts"`
	User             map[string]any    `json:"user"`
	Request          map[string]any    `json:"request"`
	Extra            map[string]any    `json:"extra"`
	Raw              map[string]any    `json:"raw"`
}

type sdkInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type exceptionInfo struct {
	Type      *string     `json:"type"`
	Value     *string     `json:"value"`
	Mechanism *string     `json:"mechanism"`
	Handled   *bool       `json:"handled"`
	Frames    []frameInfo `json:"frames"`
}

type frameInfo struct {
	Filename    *string        `json:"filename"`
	AbsPath     *string        `json:"absPath"`
	Function    *string        `json:"function"`
	Module      *string        `json:"module"`
	Lineno      *uint32        `json:"lineno"`
	Colno       *uint32        `json:"colno"`
	ContextLine *string        `json:"contextLine"`
	PreContext  []string       `json:"preContext"`
	PostContext []string       `json:"postContext"`
	InApp       bool           `json:"inApp"`
	Minified    *minifiedFrame `json:"minified"`
}

// minifiedFrame is where a frame pointed before a source map or a ProGuard
// mapping resolved it, from the frame's `data`.
type minifiedFrame struct {
	// `sourcemap` or `proguard`.
	Kind string `json:"kind"`
	// The minified file, or the obfuscated class.
	URL      string  `json:"url"`
	AbsPath  *string `json:"absPath"`
	Function *string `json:"function"`
	Lineno   *uint32 `json:"lineno"`
	Colno    *uint32 `json:"colno"`
}

// processingError is a source map or ProGuard problem that ingest wrote to
// the event's `errors` list. A ProGuard entry has no URL, and its debug ID is
// the mapping's UUID.
type processingError struct {
	Type    string `json:"type"`
	URL     string `json:"url"`
	DebugID string `json:"debugId"`
}

type breadcrumbInfo struct {
	Timestamp *string        `json:"timestamp"`
	Type      *string        `json:"type"`
	Category  *string        `json:"category"`
	Level     *string        `json:"level"`
	Message   *string        `json:"message"`
	Data      map[string]any `json:"data"`
}

type eventTag struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// Character caps for the fields that become `issues` and `events` columns.
const (
	maxLabel = 64
	maxName  = 200
)

// Events dated further ahead than this are stamped with the receive time.
const maxClockSkew = 24 * time.Hour

const rfc3339Millis = "2006-01-02T15:04:05.000Z"

func normalizeEvent(raw any) *normalizedEvent {
	event, ok := raw.(map[string]any)
	if !ok {
		event = map[string]any{"message": "Unparsed event", "extra": map[string]any{"payload": raw}}
	}
	wrapValues(event, "exception", "threads")
	exceptions := parseExceptions(event)
	attachThreadStack(event, exceptions)
	message := messageOf(event)
	culprit := culpritOf(event, exceptions)
	if culprit != nil {
		*culprit = truncate(*culprit, maxName)
	}
	timestamp, present := lookup(event, "timestamp")
	level, ok := getString(event, "level")
	if !ok {
		level = "error"
	}
	return &normalizedEvent{
		EventID:          eventIDOf(event),
		Timestamp:        timestampOf(timestamp, present, time.Now()),
		Level:            levelOf(level),
		Title:            makeTitle(exceptions, message),
		Message:          message,
		Culprit:          culprit,
		Platform:         cappedField(event, "platform", maxLabel),
		Environment:      cappedField(event, "environment", maxLabel),
		Release:          cappedField(event, "release", maxName),
		ServerName:       cappedField(event, "server_name", maxName),
		Transaction:      cappedField(event, "transaction", maxName),
		Logger:           cappedField(event, "logger", maxName),
		Fingerprint:      fingerprintOf(event, exceptions, message),
		SDK:              parseSDK(event),
		Exceptions:       exceptions,
		ProcessingErrors: parseProcessingErrors(event),
		Breadcrumbs:      parseBreadcrumbs(event),
		Tags:             parseTags(event),
		Contexts:         objectField(event, "contexts"),
		User:             objectField(event, "user"),
		Request:          objectField(event, "request"),
		Extra:            objectField(event, "extra"),
		Raw:              event,
	}
}

// sorted is the event as a decoded JSON value, so every object prints with
// sorted keys.
func (e *normalizedEvent) sorted() map[string]any {
	value, _ := toValue(e).(map[string]any)
	return value
}

// Always 32 lowercase hex characters. Anything else from the client is replaced.
func eventIDOf(event map[string]any) string {
	if text, ok := getString(event, "event_id"); ok {
		if id, err := uuid.Parse(text); err == nil {
			return hex.EncodeToString(id[:])
		}
	}
	id := uuid.New()
	return hex.EncodeToString(id[:])
}

// Always RFC 3339 UTC with milliseconds, because retention compares these as
// text. A time that cannot be read, or one in the future, becomes `now`.
func timestampOf(value any, present bool, now time.Time) string {
	stamp := now
	if present {
		if parsed, ok := parseEventTime(value); ok && !parsed.After(now.Add(maxClockSkew)) {
			stamp = parsed
		}
	}
	return stamp.UTC().Format(rfc3339Millis)
}

func parseEventTime(value any) (time.Time, bool) {
	if seconds, ok := asF64(value); ok {
		return unixTime(seconds)
	}
	text, ok := value.(string)
	if !ok {
		return time.Time{}, false
	}
	text = strings.TrimSpace(text)
	if parsed, ok := parseRFC3339(text); ok {
		return parsed, true
	}
	if parsed, err := time.Parse("2006-01-02T15:04:05", text); err == nil {
		return parsed, true
	}
	// ParseFloat also reads hex floats and digit separators, which are not
	// timestamps.
	if strings.ContainsAny(text, "xXpP_") {
		return time.Time{}, false
	}
	seconds, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return time.Time{}, false
	}
	return unixTime(seconds)
}

func parseRFC3339(text string) (time.Time, bool) {
	parsed, err := platform.ParseRFC3339(text)
	return parsed.UTC(), err == nil
}

func unixTime(seconds float64) (time.Time, bool) {
	// The upper bound is chrono's last representable year.
	if math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds < 0 || seconds > 8.2e12 {
		return time.Time{}, false
	}
	whole, fraction := math.Modf(seconds)
	nanos := min(int64(math.Round(fraction*1e9)), 999_999_999)
	return time.Unix(int64(whole), nanos).UTC(), true
}

func levelOf(value string) string {
	switch level := asciiLower(value); level {
	case "fatal", "warning", "info", "debug":
		return level
	}
	return "error"
}

func stringField(event map[string]any, key string) *string {
	text, ok := getString(event, key)
	if !ok {
		return nil
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	return &text
}

func cappedField(event map[string]any, key string, max int) *string {
	text := stringField(event, key)
	if text != nil {
		*text = truncate(*text, max)
	}
	return text
}

func objectField(event map[string]any, key string) map[string]any {
	if object, ok := event[key].(map[string]any); ok {
		return object
	}
	return map[string]any{}
}

func messageOf(event map[string]any) *string {
	message := textMessage(event["message"])
	if message == nil {
		message = textMessage(event["logentry"])
	}
	if message == nil || *message == "" {
		return nil
	}
	return message
}

func textMessage(value any) *string {
	switch value := value.(type) {
	case string:
		return &value
	case map[string]any:
		if text := optString(value, "formatted"); text != nil {
			return text
		}
		return optString(value, "message")
	}
	return nil
}

func makeTitle(exceptions []exceptionInfo, message *string) string {
	full := "Error"
	if message != nil {
		full = *message
	}
	if len(exceptions) > 0 {
		last := exceptions[len(exceptions)-1]
		switch {
		case last.Type != nil && last.Value != nil:
			full = *last.Type + ": " + *last.Value
		case last.Type != nil:
			full = *last.Type
		case last.Value != nil:
			full = *last.Value
		}
	}
	return truncate(scrub.Text(full), 300)
}

func culpritOf(event map[string]any, exceptions []exceptionInfo) *string {
	if transaction := stringField(event, "transaction"); transaction != nil {
		return transaction
	}
	if len(exceptions) == 0 {
		return nil
	}
	frames := relevantFrames(exceptions[len(exceptions)-1].Frames)
	if len(frames) == 0 {
		return nil
	}
	frame := frames[len(frames)-1]
	for _, candidate := range []*string{frame.Function, frame.Filename, frame.AbsPath, frame.Module} {
		if candidate != nil {
			copied := *candidate
			return &copied
		}
	}
	return nil
}

// wrapValues rewrites a bare list, as sentry-go sends `exception`, to the
// `{"values": [...]}` form that the rest of intake reads. The protocol allows both.
func wrapValues(event map[string]any, keys ...string) {
	for _, key := range keys {
		if list, ok := event[key].([]any); ok {
			event[key] = map[string]any{"values": list}
		}
	}
}

func parseExceptions(event map[string]any) []exceptionInfo {
	exceptions := []exceptionInfo{}
	exception, ok := event["exception"]
	if !ok {
		return exceptions
	}
	if values, ok := getArray(exception, "values"); ok {
		for _, value := range values {
			exceptions = append(exceptions, parseException(value))
		}
		return exceptions
	}
	_, hasType := lookup(exception, "type")
	_, hasValue := lookup(exception, "value")
	if hasType || hasValue {
		exceptions = append(exceptions, parseException(exception))
	}
	return exceptions
}

func parseException(value any) exceptionInfo {
	info := exceptionInfo{
		Type:   optString(value, "type"),
		Value:  optString(value, "value"),
		Frames: []frameInfo{},
	}
	switch mechanism := get(value, "mechanism").(type) {
	case map[string]any:
		info.Mechanism = optString(mechanism, "type")
		info.Handled = boolOf(mechanism["handled"])
	case string:
		info.Mechanism = &mechanism
	}
	if frames, ok := getArray(get(value, "stacktrace"), "frames"); ok {
		info.Frames = parseFrames(frames)
	}
	return info
}

func parseFrames(values []any) []frameInfo {
	frames := make([]frameInfo, 0, len(values))
	for _, value := range values {
		frames = append(frames, parseFrame(value))
	}
	return frames
}

func parseFrame(value any) frameInfo {
	inApp := boolOf(get(value, "in_app"))
	frame := frameInfo{
		Filename:    optString(value, "filename"),
		AbsPath:     optString(value, "abs_path"),
		Function:    optString(value, "function"),
		Module:      optString(value, "module"),
		Lineno:      u32Of(get(value, "lineno")),
		Colno:       u32Of(get(value, "colno")),
		ContextLine: optString(value, "context_line"),
		PreContext:  stringList(get(value, "pre_context")),
		PostContext: stringList(get(value, "post_context")),
		InApp:       inApp != nil && *inApp,
		Minified:    parseMinified(get(value, "data")),
	}
	if isRuntimeFrame(&frame) {
		frame.InApp = false
	}
	return frame
}

func parseMinified(data any) *minifiedFrame {
	if _, ok := getString(data, "proguard"); ok {
		class, _ := getString(data, "orig_module")
		return &minifiedFrame{
			Kind:     "proguard",
			URL:      class,
			AbsPath:  optString(data, "orig_filename"),
			Function: optString(data, "orig_function"),
			Lineno:   u32Of(get(data, "orig_lineno")),
		}
	}
	url, ok := getString(data, "sourcemap")
	if !ok {
		return nil
	}
	return &minifiedFrame{
		Kind:     "sourcemap",
		URL:      url,
		AbsPath:  optString(data, "orig_abs_path"),
		Function: optString(data, "orig_function"),
		Lineno:   u32Of(get(data, "orig_lineno")),
		Colno:    u32Of(get(data, "orig_colno")),
	}
}

func parseProcessingErrors(event map[string]any) []processingError {
	found := []processingError{}
	items, _ := getArray(event, "errors")
	for _, item := range items {
		kind, _ := getString(item, "type")
		url, hasURL := getString(item, "url")
		debugID, hasID := getString(item, "debug_id")
		switch kind {
		case "js_no_source", "js_invalid_source", "js_too_many_sources":
			if hasURL && hasID {
				found = append(found, processingError{kind, url, debugID})
			}
		case "proguard_missing_mapping":
			if mappingUUID, ok := getString(item, "mapping_uuid"); ok {
				found = append(found, processingError{kind, "", mappingUUID})
			}
		}
	}
	return found
}

func attachThreadStack(event map[string]any, exceptions []exceptionInfo) {
	frames := currentThreadFrames(event)
	if len(frames) == 0 {
		return
	}
	for i := len(exceptions) - 1; i >= 0; i-- {
		if len(exceptions[i].Frames) == 0 {
			exceptions[i].Frames = frames
			return
		}
	}
}

func currentThreadFrames(event map[string]any) []frameInfo {
	threads, ok := getArray(event["threads"], "values")
	if !ok || len(threads) == 0 {
		return nil
	}
	thread := threads[0]
	for _, candidate := range threads {
		if current := boolOf(get(candidate, "current")); current != nil && *current {
			thread = candidate
			break
		}
	}
	frames, ok := getArray(get(thread, "stacktrace"), "frames")
	if !ok {
		return nil
	}
	return parseFrames(frames)
}

func parseBreadcrumbs(event map[string]any) []breadcrumbInfo {
	breadcrumbs := []breadcrumbInfo{}
	values, ok := event["breadcrumbs"].([]any)
	if !ok {
		if values, ok = getArray(event["breadcrumbs"], "values"); !ok {
			return breadcrumbs
		}
	}
	for _, crumb := range values {
		info := breadcrumbInfo{
			Type:     optString(crumb, "type"),
			Category: optString(crumb, "category"),
			Level:    optString(crumb, "level"),
			Message:  optString(crumb, "message"),
			Data:     map[string]any{},
		}
		if timestamp, present := lookup(crumb, "timestamp"); present {
			stamp := timestampOf(timestamp, true, time.Now())
			info.Timestamp = &stamp
		}
		if data, ok := get(crumb, "data").(map[string]any); ok {
			info.Data = data
		}
		breadcrumbs = append(breadcrumbs, info)
	}
	return breadcrumbs
}

func parseTags(event map[string]any) []eventTag {
	tags := []eventTag{}
	switch value := event["tags"].(type) {
	case map[string]any:
		for key, item := range value {
			tags = append(tags, eventTag{Key: key, Value: scalarString(item)})
		}
		sort.Slice(tags, func(i, j int) bool { return tags[i].Key < tags[j].Key })
	case []any:
		for _, item := range value {
			pair, ok := item.([]any)
			if !ok || len(pair) == 0 {
				continue
			}
			tag := eventTag{Key: scalarString(pair[0])}
			if len(pair) > 1 {
				tag.Value = scalarString(pair[1])
			}
			tags = append(tags, tag)
		}
	}
	return tags
}

func parseSDK(event map[string]any) *sdkInfo {
	name, ok := getString(event["sdk"], "name")
	if !ok {
		return nil
	}
	version, _ := getString(event["sdk"], "version")
	return &sdkInfo{Name: name, Version: version}
}

func fingerprintOf(event map[string]any, exceptions []exceptionInfo, message *string) string {
	material := defaultFingerprint(exceptions, message)
	if items, ok := event["fingerprint"].([]any); ok && len(items) > 0 {
		if only, isText := items[0].(string); len(items) != 1 || !isText || only != "{{ default }}" {
			var parts []string
			for _, item := range items {
				part := scalarString(item)
				if part == "{{ default }}" {
					if _, isText := item.(string); isText {
						part = material
					}
				}
				if part != "" {
					parts = append(parts, part)
				}
			}
			material = strings.Join(parts, "\n")
		}
	}
	sum := sha256.Sum256([]byte(material))
	return hex.EncodeToString(sum[:])
}

func defaultFingerprint(exceptions []exceptionInfo, message *string) string {
	if len(exceptions) == 0 {
		text := ""
		if message != nil {
			text = *message
		}
		return "message\n" + normalizeMessage(text)
	}
	var parts []string
	for _, exception := range exceptions {
		parts = append(parts, deref(exception.Type, "Error"))
		var keys []string
		for _, frame := range relevantFrames(exception.Frames) {
			if key, ok := frameKey(frame); ok {
				keys = append(keys, key)
			}
		}
		if len(keys) == 0 {
			parts = append(parts, normalizeMessage(deref(exception.Value, "")))
			continue
		}
		parts = append(parts, keys...)
	}
	return strings.Join(parts, "\n")
}

// frameKey is `function@file`, without the parts that change between builds,
// as Sentry groups: an unknown function name, and the file of a frame that
// points to a URL, such as `https://shop.example/assets/index-4f2a.js`. A
// frame with neither part does not count.
func frameKey(frame *frameInfo) (string, bool) {
	function, hasFunction := "", false
	if frame.Function != nil && !isUnknownFunction(*frame.Function) {
		function, hasFunction = groupingFunction(*frame.Function), true
	}
	file, hasFile := "", false
	for _, candidate := range []*string{frame.Filename, frame.AbsPath, frame.Module} {
		if candidate != nil {
			path := *candidate
			if !isURL(path) && path != "<anonymous>" && path != "[native code]" && path != "native" {
				file, hasFile = basename(path), true
			}
			break
		}
	}
	return function + "@" + file, hasFunction || hasFile
}

func isUnknownFunction(name string) bool {
	name = name[strings.LastIndexByte(name, '.')+1:]
	switch name {
	case "", "?", "<unknown>", "<anonymous>", "<anonymous function>", "Anonymous function":
		return true
	}
	return strings.HasSuffix(name, "/<")
}

func isURL(path string) bool {
	return strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") || strings.HasPrefix(path, "blob:")
}

func deref(text *string, fallback string) string {
	if text == nil {
		return fallback
	}
	return *text
}

func relevantFrames(frames []frameInfo) []*frameInfo {
	var usable, inApp []*frameInfo
	for i := range frames {
		frame := &frames[i]
		if isRuntimeFrame(frame) || !frameHasIdentity(frame) {
			continue
		}
		usable = append(usable, frame)
		if frame.InApp {
			inApp = append(inApp, frame)
		}
	}
	if len(inApp) == 0 {
		return usable
	}
	return inApp
}

// Rust closures are numbered per build, so the number is not part of the group.
func groupingFunction(name string) string {
	var output strings.Builder
	rest := name
	for {
		before, after, found := strings.Cut(rest, "closure#")
		if !found {
			break
		}
		output.WriteString(before)
		output.WriteString("closure")
		rest = strings.TrimLeft(after, "0123456789")
	}
	output.WriteString(rest)
	return output.String()
}

func frameHasIdentity(frame *frameInfo) bool {
	return frame.Function != nil || frame.Filename != nil || frame.AbsPath != nil || frame.Module != nil
}

var runtimeNeedles = []string{
	"sentry_backtrace",
	"sentry_core",
	"sentry_panic",
	"sentry_contexts",
	"sentry::",
	"sentry-",
	"/sentry/",
	"@sentry/",
	"sentrywrapped",
	"backtrace::",
	"std::panicking",
	"std::sys::backtrace",
	"std::backtrace",
	"std::rt::lang_start",
	"rust_begin_short_backtrace",
	"__rust_try",
	"core::ops::function::fnonce",
	"core::panic::",
	"current_stacktrace",
}

// SDK and runtime frames are not part of the application stack. The Rust SDK
// often marks its own crates `in_app`, and the symbol hash changes between builds.
func isRuntimeFrame(frame *frameInfo) bool {
	function := deref(frame.Function, "")
	if function == "" || function == "<unknown>" || function == "?" {
		return frame.Filename == nil && frame.AbsPath == nil && frame.Module == nil
	}
	blob := asciiLower(function + " " + deref(frame.Filename, "") + " " + deref(frame.AbsPath, "") + " " + deref(frame.Module, ""))
	return slices.ContainsFunc(runtimeNeedles, func(needle string) bool { return strings.Contains(blob, needle) })
}

// Digits become `0` and whitespace runs one space, so "volume 3" and
// "volume 12" group together.
func normalizeMessage(message string) string {
	var output strings.Builder
	previousSpace := false
	for _, ch := range message {
		if '0' <= ch && ch <= '9' {
			ch = '0'
		}
		if unicode.IsSpace(ch) {
			if !previousSpace && output.Len() > 0 {
				output.WriteByte(' ')
			}
			previousSpace = true
		} else {
			output.WriteRune(ch)
			previousSpace = false
		}
	}
	return truncate(strings.TrimSpace(output.String()), 200)
}

func basename(path string) string {
	return path[strings.LastIndexAny(path, `/\`)+1:]
}

func stringList(value any) []string {
	list := []string{}
	items, _ := value.([]any)
	for _, item := range items {
		if text, ok := item.(string); ok {
			list = append(list, text)
		}
	}
	return list
}

func u32Of(value any) *uint32 {
	if number, ok := asU64(value); ok {
		if number > math.MaxUint32 {
			return nil
		}
		result := uint32(number)
		return &result
	}
	text, ok := value.(string)
	if !ok {
		return nil
	}
	number, err := strconv.ParseUint(strings.TrimPrefix(text, "+"), 10, 32)
	if err != nil {
		return nil
	}
	result := uint32(number)
	return &result
}

func boolOf(value any) *bool {
	if flag, ok := value.(bool); ok {
		return &flag
	}
	if number, ok := asI64(value); ok && (number == 0 || number == 1) {
		flag := number == 1
		return &flag
	}
	return nil
}
