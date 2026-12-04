package ops

import (
	"encoding/json"
	"github.com/coollabsio/owlee/internal/platform"
	"math"
	"testing"
)

func TestFloatsPrintAsSerdeJSON(t *testing.T) {
	for value, want := range map[float64]string{
		0:                    "0.0",
		1:                    "1.0",
		0.5:                  "0.5",
		-2.25:                "-2.25",
		1.0 / 3:              "0.3333333333333333",
		0.00001:              "0.00001",
		0.000001:             "1e-6",
		0.0000012:            "1.2e-6",
		1e15:                 "1000000000000000.0",
		1e16:                 "1e+16",
		1.5e20:               "1.5e+20",
		-1.5e-7:              "-1.5e-7",
		math.Copysign(0, -1): "-0.0",
		123456.789:           "123456.789",
		9007199254740993.0:   "9007199254740992.0",
	} {
		if got := platform.FormatF64(value); got != want {
			t.Errorf("%v: %s, want %s", value, got, want)
		}
	}
}

// The literals and what the Rust binary's serde_json makes of them, taken
// from JSON-RPC ids it echoed. Without float_roundtrip some land one step
// away from the nearest f64, and some that strconv takes are out of range.
func TestNumbersParseAsTheRustBinary(t *testing.T) {
	for _, test := range []struct{ literal, want string }{
		{"0.12345678901234568", "0.12345678901234568"},
		{"2.2250738585072011e-308", "2.2250738585072014e-308"},
		{"1.7976931348623157e308", "1.7976931348623157e+308"},
		{"9007199254740993.5", "9007199254740994.0"},
		{"1e-400", "0.0"},
		{"-1e-400", "-0.0"},
		{"123.456e-300", "1.23456e-298"},
		{"0.30000000000000004", "0.30000000000000004"},
		{"4.9e-324", "5e-324"},
		{"123456789012345678901234", "1.2345678901234567e+23"},
		{"123456789012345678901234.5678e-5", "1.2345678901234568e+18"},
		{"18446744073709551615", "18446744073709551615"},
		{"18446744073709551616", "1.8446744073709552e+19"},
		{"-9223372036854775808", "-9223372036854775808"},
		{"-9223372036854775809", "-9.223372036854776e+18"},
		{"-18446744073709551616", "-1.8446744073709552e+19"},
		{"1844674407370955161.6", "1.8446744073709553e+18"},
		{"-0", "-0.0"},
		{"0.000001", "1e-6"},
		{"1e16", "1e+16"},
		{"1E+2", "100.0"},
		{"0e2147483648", "0.0"},
		{"1e-2147483649", "0.0"},
		{"3.141592653589793238462643383279", "3.141592653589793"},
		{"7.0e-10", "7e-10"},
		{"2.5e-310", "2.5e-310"},
		{"98765432109876543210987654321e-30", "0.09876543210987655"},
		{"1e2147483648", ""},
		{"1.7976931348623158e308", ""},
		{"1.8e308", ""},
	} {
		value, err := decodeValue([]byte(test.literal))
		got := ""
		if err == nil {
			got = string(value.(json.Number))
		}
		if got != test.want {
			t.Errorf("%s: %q, want %q", test.literal, got, test.want)
		}
	}
}

func TestToolArgumentsArePercentEncodedLikeNonAlphanumeric(t *testing.T) {
	for value, want := range map[string]string{
		"APP-12":     "APP%2D12",
		"../a_b c":   "%2E%2E%2Fa%5Fb%20c",
		"é?&=":       "%C3%A9%3F%26%3D",
		"abcXYZ0129": "abcXYZ0129",
	} {
		if got := percentEncode(value); got != want {
			t.Errorf("%q: %s, want %s", value, got, want)
		}
	}
}
