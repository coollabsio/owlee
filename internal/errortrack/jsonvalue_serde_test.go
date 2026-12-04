package errortrack

import (
	"strings"
	"testing"
)

func TestDecodeValueRefusesWhatSerdeRefuses(t *testing.T) {
	for _, tc := range []struct {
		input string
		ok    bool
	}{
		{`{"a":"😀"}`, true},
		{`{"a":"\ud800"}`, false},
		{`{"a":"x\udc00"}`, false},
		{strings.Repeat("[", 127) + strings.Repeat("]", 127), true},
		{strings.Repeat("[", 128) + strings.Repeat("]", 128), false},
		{"{\"a\":\"\xff\"}", false},
	} {
		if _, err := decodeValue([]byte(tc.input)); (err == nil) != tc.ok {
			t.Errorf("decodeValue(%.40q) = %v, want ok %v", tc.input, err, tc.ok)
		}
	}
}
