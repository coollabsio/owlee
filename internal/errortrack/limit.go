package errortrack

import (
	"slices"
	"sort"
)

// Caps on a stored Sentry payload, so one event cannot fill the database.
// Fingerprinting runs on the original event first. This pass then clips the
// JSON that is written to `events.payload`.
const (
	maxMessage      = 8 * 1024
	maxFrames       = 50
	maxBreadcrumbs  = 50
	maxTags         = 30
	maxTagKey       = 32
	maxTagValue     = 200
	maxLine         = 500
	maxContextLines = 5
	maxString       = 8 * 1024
	maxArray        = 100
	maxKeys         = 40
	maxDepth        = 8
)

func limitRawEvent(raw map[string]any) {
	clipMessage(raw, "message")
	clipMessage(raw, "logentry")
	if exception, ok := raw["exception"]; ok {
		clipException(exception)
	}
	if threads, ok := getArray(raw["threads"], "values"); ok {
		for _, thread := range threads {
			clipFrames(get(thread, "stacktrace"))
		}
	}
	clipBreadcrumbs(raw)
	clipTags(raw)
	clipMap(raw, 0)
}

func clipException(exception any) {
	values, ok := exception.([]any)
	if !ok {
		values, ok = getArray(exception, "values")
	}
	if ok {
		for _, value := range values {
			clipField(value, "value", maxMessage)
			clipFrames(get(value, "stacktrace"))
		}
		return
	}
	clipField(exception, "value", maxMessage)
	clipFrames(get(exception, "stacktrace"))
}

func clipFrames(stack any) {
	frames, ok := getArray(stack, "frames")
	if !ok {
		return
	}
	if len(frames) > maxFrames {
		frames = frames[len(frames)-maxFrames:]
		stack.(map[string]any)["frames"] = frames
	}
	for _, frame := range frames {
		clipField(frame, "filename", maxLine)
		clipField(frame, "abs_path", maxLine)
		clipField(frame, "function", 300)
		clipField(frame, "module", 300)
		clipField(frame, "context_line", maxLine)
		clipStringArray(frame, "pre_context")
		clipStringArray(frame, "post_context")
	}
}

func clipStringArray(frame any, key string) {
	lines, ok := getArray(frame, key)
	if !ok {
		return
	}
	if len(lines) > maxContextLines {
		lines = lines[:maxContextLines]
		frame.(map[string]any)[key] = lines
	}
	for i, line := range lines {
		if text, ok := line.(string); ok {
			if clipped := truncate(text, 300); clipped != text {
				lines[i] = clipped
			}
		}
	}
}

func clipBreadcrumbs(raw map[string]any) {
	values, ok := raw["breadcrumbs"].([]any)
	holder, key := raw, "breadcrumbs"
	if !ok {
		if values, ok = getArray(raw["breadcrumbs"], "values"); !ok {
			return
		}
		holder, key = raw["breadcrumbs"].(map[string]any), "values"
	}
	if len(values) > maxBreadcrumbs {
		values = values[len(values)-maxBreadcrumbs:]
		holder[key] = values
	}
	for _, crumb := range values {
		clipField(crumb, "message", 1024)
		clipField(crumb, "category", 200)
		if object, ok := crumb.(map[string]any); ok {
			if data, ok := object["data"]; ok {
				object["data"] = clipValue(data, 0)
			}
		}
	}
}

func clipTags(raw map[string]any) {
	switch tags := raw["tags"].(type) {
	case map[string]any:
		dropKeysPast(tags, maxTags)
		// Clipped in sorted key order, so of two keys that clip to the same
		// text the later one wins.
		for _, key := range sortedKeys(tags) {
			value := tags[key]
			delete(tags, key)
			tags[truncate(key, maxTagKey)] = truncate(clipScalar(value), maxTagValue)
		}
	case []any:
		if len(tags) > maxTags {
			tags = tags[:maxTags]
			raw["tags"] = tags
		}
		for _, item := range tags {
			clipField(item, "key", maxTagKey)
			clipField(item, "value", maxTagValue)
			pair, ok := item.([]any)
			if !ok {
				continue
			}
			if len(pair) > 0 {
				if key, ok := pair[0].(string); ok {
					pair[0] = truncate(key, maxTagKey)
				}
			}
			if len(pair) > 1 {
				pair[1] = truncate(clipScalar(pair[1]), maxTagValue)
			}
		}
	}
}

func clipMessage(raw map[string]any, key string) {
	switch value := raw[key].(type) {
	case string:
		raw[key] = truncate(value, maxMessage)
	case map[string]any:
		for _, key := range []string{"formatted", "message"} {
			if text, ok := value[key].(string); ok {
				value[key] = truncate(text, maxMessage)
			}
		}
	}
}

// clipField writes the text back only when it cut it: most text is under its
// cap, and a write would allocate the same string again.
func clipField(value any, key string, max int) {
	if text, ok := getString(value, key); ok {
		if clipped := truncate(text, max); clipped != text {
			value.(map[string]any)[key] = clipped
		}
	}
}

// clipValue returns the clipped value, because a Go slice cannot be shortened
// in place.
func clipValue(value any, depth int) any {
	if depth > maxDepth {
		return nil
	}
	switch typed := value.(type) {
	case string:
		if clipped := truncate(typed, maxString); clipped != typed {
			return clipped
		}
	case []any:
		if len(typed) > maxArray {
			typed = typed[:maxArray]
			value = typed
		}
		for i, item := range typed {
			typed[i] = clipValue(item, depth+1)
		}
	case map[string]any:
		clipMap(typed, depth)
	}
	return value
}

func clipMap(object map[string]any, depth int) {
	dropKeysPast(object, maxKeys)
	for key, child := range object {
		object[key] = clipValue(child, depth+1)
	}
}

func dropKeysPast(object map[string]any, max int) {
	if len(object) <= max {
		return
	}
	for _, key := range sortedKeys(object)[max:] {
		delete(object, key)
	}
}

func sortedKeys(object map[string]any) []string {
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return slices.Clip(keys)
}

// clipScalar is the text of a tag value: a string as it is, null as the empty
// string, anything else as its JSON.
func clipScalar(value any) string {
	switch value := value.(type) {
	case string:
		return value
	case nil:
		return ""
	}
	return marshalValue(value)
}
