package telemetry

import (
	"encoding/base64"
	"math"
	"slices"
	"strconv"
	"unicode/utf8"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"

	"github.com/coollabsio/owlee/internal/scrub"
)

// OTLP attribute values become JSON and filterable key-value pairs, cut to
// these limits and scrubbed of secrets and client addresses.
const (
	MaxAttributes = 64
	MaxKeyChars   = 128
	MaxValueBytes = 1024
	MaxBodyBytes  = 16 * 1024
	maxDepth      = 8
	filtered      = "[Filtered]"
)

// Client addresses, removed as `user.ip_address` is for errors.
var removedKeys = []string{"client.address", "source.address", "net.peer.ip"}

type attributePair struct{ key, value string }

type attributeSet struct {
	json map[string]any
	// String, number, and bool values, for the key-value table.
	pairs []attributePair
}

func attributes(list []*commonpb.KeyValue) attributeSet {
	set := attributeSet{json: map[string]any{}}
	for _, pair := range list {
		if slices.Contains(removedKeys, pair.GetKey()) {
			continue
		}
		if len(set.json) == MaxAttributes {
			break
		}
		key := cutChars(pair.GetKey(), MaxKeyChars)
		if _, taken := set.json[key]; taken {
			continue
		}
		var value any
		if scrub.IsSensitive(pair.GetKey()) {
			value = filtered
		} else {
			value = toJSON(pair.GetValue(), 0)
		}
		if text, ok := scalarText(value); ok {
			set.pairs = append(set.pairs, attributePair{key, text})
		}
		set.json[key] = value
	}
	return set
}

// bodyText is a string body as it is, and any other body as JSON text.
func bodyText(body *commonpb.AnyValue) string {
	var text string
	switch v := body.GetValue().(type) {
	case nil:
	case *commonpb.AnyValue_StringValue:
		text = scrub.Text(v.StringValue)
	default:
		text = jsonText(toJSON(body, 0))
	}
	return cutBytes(text, MaxBodyBytes)
}

// stringAttribute is the string value of the first pair named key, unscrubbed:
// service and host names.
func stringAttribute(list []*commonpb.KeyValue, key string) (string, bool) {
	for _, pair := range list {
		if pair.GetKey() != key {
			continue
		}
		if v, ok := pair.GetValue().GetValue().(*commonpb.AnyValue_StringValue); ok && v.StringValue != "" {
			return v.StringValue, true
		}
		return "", false
	}
	return "", false
}

func toJSON(value *commonpb.AnyValue, depth int) any {
	switch v := value.GetValue().(type) {
	case *commonpb.AnyValue_StringValue:
		return clip(scrub.Text(v.StringValue))
	case *commonpb.AnyValue_BoolValue:
		return v.BoolValue
	case *commonpb.AnyValue_IntValue:
		return v.IntValue
	case *commonpb.AnyValue_DoubleValue:
		if math.IsNaN(v.DoubleValue) || math.IsInf(v.DoubleValue, 0) {
			return nil
		}
		return v.DoubleValue
	case *commonpb.AnyValue_BytesValue:
		return clip(base64.StdEncoding.EncodeToString(v.BytesValue))
	case *commonpb.AnyValue_ArrayValue:
		if depth >= maxDepth {
			return nil
		}
		items := []any{}
		for i, item := range v.ArrayValue.GetValues() {
			if i == MaxAttributes {
				break
			}
			items = append(items, toJSON(item, depth+1))
		}
		return items
	case *commonpb.AnyValue_KvlistValue:
		if depth >= maxDepth {
			return nil
		}
		object := map[string]any{}
		taken := 0
		for _, pair := range v.KvlistValue.GetValues() {
			if slices.Contains(removedKeys, pair.GetKey()) {
				continue
			}
			if taken == MaxAttributes {
				break
			}
			taken++
			var item any
			if scrub.IsSensitive(pair.GetKey()) {
				item = filtered
			} else {
				item = toJSON(pair.GetValue(), depth+1)
			}
			object[cutChars(pair.GetKey(), MaxKeyChars)] = item
		}
		return object
	}
	return nil
}

func scalarText(value any) (string, bool) {
	switch v := value.(type) {
	case string:
		return v, true
	case int64:
		return strconv.FormatInt(v, 10), true
	case float64:
		return formatFloat(v), true
	case bool:
		return strconv.FormatBool(v), true
	}
	return "", false
}

func clip(text string) string { return cutBytes(text, MaxValueBytes) }

// cutBytes cuts at a character boundary at or below max bytes.
func cutBytes(text string, max int) string {
	if len(text) <= max {
		return text
	}
	end := max
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end]
}

func cutChars(text string, max int) string {
	count := 0
	for index := range text {
		if count == max {
			return text[:index]
		}
		count++
	}
	return text
}
