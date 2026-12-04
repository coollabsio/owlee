package telemetry

import (
	"github.com/coollabsio/owlee/internal/platform"
	"math"
	"slices"
	"strconv"
)

// The stored attribute, event, and link JSON is byte for byte what serde_json
// wrote: object keys sorted, floats in serde_json's form ("1.0", "1e+16"),
// and only `"`, `\`, and control characters escaped. A value is nil, bool,
// string, int64, float64, []any, or map[string]any.
func appendJSON(out []byte, value any) []byte {
	switch v := value.(type) {
	case nil:
		return append(out, "null"...)
	case bool:
		return strconv.AppendBool(out, v)
	case string:
		return appendJSONString(out, v)
	case int64:
		return strconv.AppendInt(out, v, 10)
	case float64:
		return append(out, formatFloat(v)...)
	case []any:
		out = append(out, '[')
		for i, item := range v {
			if i > 0 {
				out = append(out, ',')
			}
			out = appendJSON(out, item)
		}
		return append(out, ']')
	case map[string]any:
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		out = append(out, '{')
		for i, key := range keys {
			if i > 0 {
				out = append(out, ',')
			}
			out = appendJSONString(out, key)
			out = append(out, ':')
			out = appendJSON(out, v[key])
		}
		return append(out, '}')
	}
	panic("telemetry: unsupported JSON value")
}

func jsonText(value any) string { return string(appendJSON(nil, value)) }

func appendJSONString(out []byte, text string) []byte {
	const hexDigits = "0123456789abcdef"
	out = append(out, '"')
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch c {
		case '"':
			out = append(out, '\\', '"')
		case '\\':
			out = append(out, '\\', '\\')
		case '\b':
			out = append(out, '\\', 'b')
		case '\f':
			out = append(out, '\\', 'f')
		case '\n':
			out = append(out, '\\', 'n')
		case '\r':
			out = append(out, '\\', 'r')
		case '\t':
			out = append(out, '\\', 't')
		default:
			if c < 0x20 {
				out = append(out, '\\', 'u', '0', '0', hexDigits[c>>4], hexDigits[c&0xf])
			} else {
				out = append(out, c)
			}
		}
	}
	return append(out, '"')
}

// formatFloat prints a float as serde_json does; NaN and infinities are null.
func formatFloat(value float64) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return "null"
	}
	return platform.FormatF64(value)
}

// jsonFloat is an f64 field of an API response, printed as serde_json prints it.
type jsonFloat float64

func (f jsonFloat) MarshalJSON() ([]byte, error) { return []byte(formatFloat(float64(f))), nil }

// storedJSON is a JSON text column as serde_json re-reads it: the value, or null when it does not parse.
type storedJSON string

func (s storedJSON) MarshalJSON() ([]byte, error) {
	if !validJSON(string(s)) {
		return []byte("null"), nil
	}
	return []byte(s), nil
}
