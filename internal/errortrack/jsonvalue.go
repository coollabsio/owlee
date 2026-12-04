package errortrack

import (
	"bytes"
	"encoding/json"
	"errors"
	"github.com/coollabsio/owlee/internal/platform"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/serdejson"
)

// A decoded JSON value is nil, bool, json.Number, string, []any, or
// map[string]any. Numbers keep the text serde_json would print, so a stored
// payload has the same bytes as one the Rust server wrote.

var errNotJSON = errors.New("not valid JSON")

// serde_json refuses input nested deeper than this.
const maxJSONDepth = 128

// decodeValue parses one JSON document the way serde_json::from_slice does:
// valid UTF-8, paired surrogate escapes, nothing after the value, and a
// bounded depth.
func decodeValue(data []byte) (any, error) {
	if _, err := serdejson.Parse(data); err != nil {
		return nil, errNotJSON
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, errNotJSON
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errNotJSON
	}
	return canonical(value)
}

func canonical(value any) (any, error) {
	switch value := value.(type) {
	case json.Number:
		return canonicalNumber(string(value))
	case []any:
		for i, item := range value {
			item, err := canonical(item)
			if err != nil {
				return nil, err
			}
			value[i] = item
		}
	case map[string]any:
		for key, item := range value {
			item, err := canonical(item)
			if err != nil {
				return nil, err
			}
			value[key] = item
		}
	}
	return value, nil
}

// canonicalNumber prints a number literal as serde_json does: an integer that
// fits u64 or i64 as it is, anything else as the shortest float.
func canonicalNumber(literal string) (json.Number, error) {
	if !strings.ContainsAny(literal, ".eE") {
		if !strings.HasPrefix(literal, "-") {
			if _, err := strconv.ParseUint(literal, 10, 64); err == nil {
				return json.Number(literal), nil
			}
		} else if number, err := strconv.ParseInt(literal, 10, 64); err == nil && number != 0 {
			return json.Number(literal), nil
		}
	}
	float, err := strconv.ParseFloat(literal, 64)
	if err != nil {
		return "", errNotJSON
	}
	return json.Number(platform.FormatF64(float)), nil
}

// marshalValue prints compact JSON with sorted object keys, as
// serde_json::to_string prints a Value.
func marshalValue(value any) string {
	encoded, err := app.MarshalJSON(value)
	if err != nil {
		return "null"
	}
	return string(encoded)
}

// toValue is serde_json::to_value: the JSON of value as a decoded value, so
// that it prints with sorted keys.
func toValue(value any) any {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	var decoded any
	if err := decoder.Decode(&decoded); err != nil {
		return nil
	}
	return decoded
}

func cloneValue(value any) any {
	switch value := value.(type) {
	case []any:
		out := make([]any, len(value))
		for i, item := range value {
			out[i] = cloneValue(item)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(value))
		for key, item := range value {
			out[key] = cloneValue(item)
		}
		return out
	}
	return value
}

// lookup is Value::get with a key: false for a missing key and for a value
// that is not an object. A present null is (nil, true).
func lookup(value any, key string) (any, bool) {
	object, ok := value.(map[string]any)
	if !ok {
		return nil, false
	}
	item, ok := object[key]
	return item, ok
}

func get(value any, key string) any {
	item, _ := lookup(value, key)
	return item
}

func getString(value any, key string) (string, bool) {
	text, ok := get(value, key).(string)
	return text, ok
}

func optString(value any, key string) *string {
	if text, ok := getString(value, key); ok {
		return &text
	}
	return nil
}

func getArray(value any, key string) ([]any, bool) {
	items, ok := get(value, key).([]any)
	return items, ok
}

func asU64(value any) (uint64, bool) {
	number, ok := value.(json.Number)
	if !ok || strings.ContainsAny(string(number), ".eE-") {
		return 0, false
	}
	parsed, err := strconv.ParseUint(string(number), 10, 64)
	return parsed, err == nil
}

func asI64(value any) (int64, bool) {
	number, ok := value.(json.Number)
	if !ok || strings.ContainsAny(string(number), ".eE") {
		return 0, false
	}
	parsed, err := strconv.ParseInt(string(number), 10, 64)
	return parsed, err == nil
}

func asF64(value any) (float64, bool) {
	number, ok := value.(json.Number)
	if !ok {
		return 0, false
	}
	parsed, err := strconv.ParseFloat(string(number), 64)
	return parsed, err == nil
}

// scalarString is the text of a tag value or a fingerprint part.
func scalarString(value any) string {
	switch value := value.(type) {
	case string:
		return value
	case json.Number:
		return string(value)
	case bool:
		return strconv.FormatBool(value)
	case nil:
		return ""
	}
	return marshalValue(value)
}

// truncate keeps max characters, the last one an ellipsis when it cuts.
func truncate(value string, max int) string {
	if utf8.RuneCountInString(value) <= max {
		return value
	}
	runes := []rune(value)
	return string(runes[:max-1]) + "…"
}

// lowercase is Rust's str::to_lowercase: the full Unicode mapping, with the
// final sigma and the dotted capital I that strings.ToLower gets wrong.
func lowercase(text string) string {
	return cases.Lower(language.Und).String(text)
}

func number(value int64) json.Number {
	return json.Number(strconv.FormatInt(value, 10))
}

func asciiLower(text string) string {
	out := []byte(text)
	for i, b := range out {
		if 'A' <= b && b <= 'Z' {
			out[i] = b + ('a' - 'A')
		}
	}
	return string(out)
}

func isASCIIAlphanumeric(r rune) bool {
	return '0' <= r && r <= '9' || 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z'
}

func isLowerHex(text string) bool {
	for i := 0; i < len(text); i++ {
		if b := text[i]; !('0' <= b && b <= '9' || 'a' <= b && b <= 'f') {
			return false
		}
	}
	return true
}
