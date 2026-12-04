package insights

import (
	"bytes"
	"encoding/json"
	"errors"
	"github.com/coollabsio/owlee/internal/platform"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The tracker's `data` object is stored as compact JSON: keys sorted, a float
// always with a fraction or an exponent (`1.0`, `1e+20`), no HTML escaping.
// These helpers produce those bytes.

var errNumberRange = errors.New("number out of range")

// serdeFloat prints with platform.FormatF64. NaN and infinities are null.
type serdeFloat float64

func (f serdeFloat) MarshalJSON() ([]byte, error) {
	value := float64(f)
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return []byte("null"), nil
	}
	return []byte(platform.FormatF64(value)), nil
}

// serdeNumber reads a JSON number literal and returns its printed form and
// its f64 value. An integer that fits u64 or i64, other than -0, prints as it
// is, any other number as a float. A float out of the f64 range is an error,
// which refuses the whole document.
func serdeNumber(literal string) (string, float64, error) {
	if !strings.ContainsAny(literal, ".eE") {
		negative := strings.HasPrefix(literal, "-")
		magnitude, err := strconv.ParseUint(strings.TrimPrefix(literal, "-"), 10, 64)
		if err == nil {
			if !negative {
				return literal, float64(magnitude), nil
			}
			if magnitude != 0 && magnitude <= 1<<63 {
				// Negated as -(m-1)-1, so -2^63 does not overflow.
				value := -int64(magnitude-1) - 1
				return strconv.FormatInt(value, 10), float64(value), nil
			}
			value := -float64(magnitude)
			return platform.FormatF64(value), value, nil
		}
	}
	value, err := strconv.ParseFloat(literal, 64)
	if err != nil || math.IsInf(value, 0) {
		return "", 0, errNumberRange
	}
	return platform.FormatF64(value), value, nil
}

// decodeValue parses JSON into nil, bool, string, json.Number, []any, and
// map[string]any, and refuses a number out of the f64 range.
func decodeValue(raw []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return value, checkNumbers(value)
}

func checkNumbers(value any) error {
	switch value := value.(type) {
	case json.Number:
		_, _, err := serdeNumber(string(value))
		return err
	case []any:
		for _, item := range value {
			if err := checkNumbers(item); err != nil {
				return err
			}
		}
	case map[string]any:
		for _, item := range value {
			if err := checkNumbers(item); err != nil {
				return err
			}
		}
	}
	return nil
}

// serdeString prints a decoded value as compact JSON in the stored form.
func serdeString(value any) string {
	var out strings.Builder
	writeSerde(&out, value)
	return out.String()
}

func writeSerde(out *strings.Builder, value any) {
	switch value := value.(type) {
	case nil:
		out.WriteString("null")
	case bool:
		out.WriteString(strconv.FormatBool(value))
	case json.Number:
		text, _, _ := serdeNumber(string(value))
		out.WriteString(text)
	case string:
		writeSerdeString(out, value)
	case []any:
		out.WriteByte('[')
		for index, item := range value {
			if index > 0 {
				out.WriteByte(',')
			}
			writeSerde(out, item)
		}
		out.WriteByte(']')
	case map[string]any:
		out.WriteByte('{')
		for index, key := range sortedKeys(value) {
			if index > 0 {
				out.WriteByte(',')
			}
			writeSerdeString(out, key)
			out.WriteByte(':')
			writeSerde(out, value[key])
		}
		out.WriteByte('}')
	}
}

func sortedKeys(object map[string]any) []string {
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

const hexDigits = "0123456789abcdef"

func writeSerdeString(out *strings.Builder, text string) {
	out.WriteByte('"')
	for index := 0; index < len(text); {
		c := text[index]
		if c >= utf8.RuneSelf {
			r, size := utf8.DecodeRuneInString(text[index:])
			out.WriteRune(r)
			index += size
			continue
		}
		switch c {
		case '"':
			out.WriteString(`\"`)
		case '\\':
			out.WriteString(`\\`)
		case '\b':
			out.WriteString(`\b`)
		case '\f':
			out.WriteString(`\f`)
		case '\n':
			out.WriteString(`\n`)
		case '\r':
			out.WriteString(`\r`)
		case '\t':
			out.WriteString(`\t`)
		default:
			if c < 0x20 {
				out.WriteString(`\u00`)
				out.WriteByte(hexDigits[c>>4])
				out.WriteByte(hexDigits[c&0xF])
			} else {
				out.WriteByte(c)
			}
		}
		index++
	}
	out.WriteByte('"')
}
