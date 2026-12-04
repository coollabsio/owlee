package ops

import (
	"bytes"
	"encoding/json"
	"errors"
	"github.com/coollabsio/owlee/internal/platform"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// serdeFloat prints an f64 as serde_json does (the zmij crate): the shortest
// round-trip digits, `1.0` rather than `1`, and an exponent with its sign,
// such as `1e+16` or `1.5e-7`, only outside 1e-5..1e16.
type serdeFloat float64

func (f serdeFloat) MarshalJSON() ([]byte, error) {
	return []byte(platform.FormatF64(float64(f))), nil
}

// A decoded JSON value is nil, bool, json.Number, string, []any, or
// map[string]any, as a serde_json::Value: app.MarshalJSON prints its object
// keys sorted, and each number holds the text serde_json prints for it.

var errNotJSON = errors.New("not valid JSON")

// serde_json refuses input nested this deep.
const maxJSONDepth = 128

// decodeValue parses one JSON document as serde_json::from_slice::<Value>
// does: valid UTF-8, nothing after the value, and a bounded depth.
func decodeValue(data []byte) (any, error) {
	if !utf8.Valid(data) || tooDeep(data) {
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
	return serdeNumbers(value)
}

func tooDeep(data []byte) bool {
	depth, inString, escaped := 0, false, false
	for _, b := range data {
		switch {
		case escaped:
			escaped = false
		case inString:
			if b == '\\' {
				escaped = true
			} else if b == '"' {
				inString = false
			}
		case b == '"':
			inString = true
		case b == '[' || b == '{':
			depth++
			if depth >= maxJSONDepth {
				return true
			}
		case b == ']' || b == '}':
			depth--
		}
	}
	return false
}

// serdeNumbers rewrites every number of value to the text serde_json prints:
// an integer that fits u64 or i64 as it is, anything else, `-0` included, as
// the shortest f64.
func serdeNumbers(value any) (any, error) {
	switch value := value.(type) {
	case json.Number:
		literal := string(value)
		if !strings.ContainsAny(literal, ".eE") {
			if !strings.HasPrefix(literal, "-") {
				if _, err := strconv.ParseUint(literal, 10, 64); err == nil {
					return value, nil
				}
			} else if number, err := strconv.ParseInt(literal, 10, 64); err == nil && number != 0 {
				return value, nil
			}
		}
		float, ok := parseF64(literal)
		if !ok {
			return nil, errNotJSON
		}
		return json.Number(platform.FormatF64(float)), nil
	case []any:
		for index, item := range value {
			item, err := serdeNumbers(item)
			if err != nil {
				return nil, err
			}
			value[index] = item
		}
	case map[string]any:
		for key, item := range value {
			item, err := serdeNumbers(item)
			if err != nil {
				return nil, err
			}
			value[key] = item
		}
	}
	return value, nil
}

// parseF64 reads a valid JSON number literal as the owlee binary's
// serde_json does. Nothing in its build enables the float_roundtrip feature,
// so it scales the first 19 or 20 digits by a power of ten, which can land
// one step away from the nearest f64 that strconv.ParseFloat finds. It fails
// where serde_json reports a number out of range.
func parseF64(literal string) (float64, bool) {
	positive := !strings.HasPrefix(literal, "-")
	text := strings.TrimPrefix(literal, "-")
	digit := func(at int) (uint64, bool) {
		if at < len(text) && '0' <= text[at] && text[at] <= '9' {
			return uint64(text[at] - '0'), true
		}
		return 0, false
	}
	const maxU64 = ^uint64(0)
	overflows := func(significand, d uint64) bool {
		return significand >= maxU64/10 && (significand > maxU64/10 || d > maxU64%10)
	}
	var significand uint64
	exponent, at := 0, 0
	// The integer part. Digits past u64 only scale the value.
	for ; ; at++ {
		d, ok := digit(at)
		if !ok {
			break
		}
		if overflows(significand, d) {
			for ; at < len(text) && '0' <= text[at] && text[at] <= '9'; at++ {
				exponent++
			}
			break
		}
		significand = significand*10 + d
	}
	// The fraction. Digits past u64 are dropped.
	if at < len(text) && text[at] == '.' {
		for at++; ; at++ {
			d, ok := digit(at)
			if !ok {
				break
			}
			if overflows(significand, d) {
				for ; at < len(text) && '0' <= text[at] && text[at] <= '9'; at++ {
				}
				break
			}
			significand = significand*10 + d
			exponent--
		}
	}
	if at < len(text) && (text[at] == 'e' || text[at] == 'E') {
		at++
		positiveExp := true
		if text[at] == '+' || text[at] == '-' {
			positiveExp = text[at] == '+'
			at++
		}
		const maxI32 = 1<<31 - 1
		exp := 0
		for ; at < len(text); at++ {
			d := int(text[at] - '0')
			if exp >= maxI32/10 && (exp > maxI32/10 || d > maxI32%10) {
				if significand != 0 && positiveExp {
					return 0, false
				}
				return math.Copysign(0, sign(positive)), true
			}
			exp = exp*10 + d
		}
		if positiveExp {
			exponent = min(exponent+exp, maxI32)
		} else {
			exponent = max(exponent-exp, -maxI32-1)
		}
	}
	// f64_from_parts
	f := float64(significand)
	for {
		if power := abs(exponent); power <= 308 {
			if exponent >= 0 {
				f *= pow10[power]
				if math.IsInf(f, 0) {
					return 0, false
				}
			} else {
				f /= pow10[power]
			}
			break
		}
		if f == 0 {
			break
		}
		if exponent >= 0 {
			return 0, false
		}
		f /= 1e308
		exponent += 308
	}
	return f * sign(positive), true
}

func sign(positive bool) float64 {
	if positive {
		return 1
	}
	return -1
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// pow10 holds the literals 1e0 through 1e308 of serde_json's POW10 table.
var pow10 = func() [309]float64 {
	var table [309]float64
	for power := range table {
		table[power], _ = strconv.ParseFloat("1e"+strconv.Itoa(power), 64)
	}
	return table
}()

// field is serde_json's `value[key]`: nil for a missing key and for a value
// that is not an object.
func field(value any, key string) any {
	object, _ := value.(map[string]any)
	return object[key]
}

// lookup is Value::get: false for a missing key and for a value that is not
// an object. A present null is (nil, true).
func lookup(value any, key string) (any, bool) {
	object, _ := value.(map[string]any)
	item, ok := object[key]
	return item, ok
}
