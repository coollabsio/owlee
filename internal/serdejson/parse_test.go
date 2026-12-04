package serdejson

import (
	"math"
	"strings"
	"testing"
)

// The messages are those serde_json 1.0.154 prints for the same input.
func TestParseErrors(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{``, "EOF while parsing a value at line 1 column 0"},
		{`{"a":`, "EOF while parsing a value at line 1 column 5"},
		{`{} x`, "trailing characters at line 1 column 4"},
		{`{"a":[1,]}`, "trailing comma at line 1 column 9"},
		{`{"a":1,}`, "trailing comma at line 1 column 8"},
		{"{\n \"a\": [1,\n 2 3]}", "expected `,` or `]` at line 3 column 4"},
		{`{"a":01}`, "invalid number at line 1 column 7"},
		{`{"a":1.}`, "invalid number at line 1 column 8"},
		{`{"a":1e}`, "invalid number at line 1 column 8"},
		{`{"a":1e999}`, "number out of range at line 1 column 10"},
		{`{1:2}`, "key must be a string at line 1 column 2"},
		{`{"a" 1}`, "expected `:` at line 1 column 6"},
		{`{"a":nul}`, "expected ident at line 1 column 9"},
		{`{"a":"\x"}`, "invalid escape at line 1 column 8"},
		{"{\"a\":\"\x01\"}", "control character (\\u0000-\\u001F) found while parsing a string at line 1 column 7"},
		{`"\ud800"`, "unexpected end of hex escape at line 1 column 8"},
		{`"a\udc00"`, "lone leading surrogate in hex escape at line 1 column 8"},
		{`"\ud800\u0041"`, "lone leading surrogate in hex escape at line 1 column 13"},
		{"\"\xff\"", "invalid unicode code point at line 1 column 2"},
		{strings.Repeat("[", 128) + strings.Repeat("]", 128), "recursion limit exceeded at line 1 column 128"},
	} {
		_, err := Parse([]byte(tc.input))
		if err == nil || err.Error() != tc.want {
			t.Errorf("Parse(%q) = %v, want %q", tc.input, err, tc.want)
		}
	}
	if _, err := Parse([]byte(strings.Repeat("[", 127) + strings.Repeat("]", 127))); err != nil {
		t.Errorf("127 levels: %v", err)
	}
}

func TestParseValues(t *testing.T) {
	value, err := Parse([]byte(`{"b":1,"a":-2,"c":1.5,"d":-0,"e":18446744073709551616,"a":"x","s":"😀é"}`))
	if err != nil {
		t.Fatal(err)
	}
	keys := []string{}
	for _, member := range value.Members {
		keys = append(keys, member.Key)
	}
	if got := strings.Join(keys, ","); got != "a,b,c,d,e,s" {
		t.Fatalf("keys %s: want sorted, the last duplicate kept", got)
	}
	get := func(key string) Value {
		for _, member := range value.Members {
			if member.Key == key {
				return member.Value
			}
		}
		return Value{}
	}
	if v := get("a"); v.Kind != String || v.Str != "x" {
		t.Errorf("a = %+v", v)
	}
	if v := get("b"); v.Kind != U64 || v.U64 != 1 {
		t.Errorf("b = %+v", v)
	}
	if v := get("d"); v.Kind != F64 || !math.Signbit(v.F64) {
		t.Errorf("-0 = %+v, want the float -0.0", v)
	}
	if v := get("e"); v.Kind != F64 || v.F64 != 18446744073709551616 {
		t.Errorf("e = %+v", v)
	}
	if v := get("s"); v.Str != "😀é" {
		t.Errorf("s = %q", v.Str)
	}
	if v, _ := Parse([]byte(`-9223372036854775808`)); v.Kind != I64 || v.I64 != math.MinInt64 {
		t.Errorf("min i64 = %+v", v)
	}
}

func TestCheckStruct(t *testing.T) {
	fields := Fields{"site": nil, "data": nil, "vitals": {"lcp": nil}}
	deep := strings.Repeat("[", 300) + strings.Repeat("]", 300)
	for _, tc := range []struct {
		input string
		ok    bool
	}{
		{`{"site":"a"}`, true},
		// serde_json skips unknown keys without checking UTF-8, surrogates, numbers, or depth.
		{`{"site":"a","x":"\ud800","y":1e999,"z":` + deep + "}", true},
		{"{\"x\":\"\xff\"}", true},
		{`{"vitals":{"lcp":1,"x":` + deep + `}}`, true},
		{`{"x":"\x"}`, false},
		{`{"x":[1,]}`, false},
		{`{"\ud800":1}`, false},
		{`{"site":"\ud800"}`, false},
		{`{"data":{"k":"\udc00"}}`, false},
		{`{"data":` + strings.Repeat("[", 126) + strings.Repeat("]", 126) + "}", true},
		{`{"data":` + strings.Repeat("[", 127) + strings.Repeat("]", 127) + "}", false},
		{`{"site":"a"} x`, false},
	} {
		if err := CheckStruct([]byte(tc.input), fields); (err == nil) != tc.ok {
			t.Errorf("CheckStruct(%.60q) = %v, want ok %v", tc.input, err, tc.ok)
		}
	}
}
