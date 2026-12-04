package insights

import (
	"strings"
	"testing"
)

// Unpaired surrogate escapes and nesting past 128 levels are refused in the
// values that are read. The values of unknown keys are skipped unchecked.
func TestEventJSONLikeSerde(t *testing.T) {
	body := func(extra string) string { return `{"site":"s","type":"pageview"` + extra + `}` }
	nest := func(levels int) string { return strings.Repeat("[", levels) + strings.Repeat("]", levels) }
	for _, tc := range []struct {
		name, body string
		ok         bool
	}{
		{"plain", body(`,"title":"t","data":{"k":"v"}`), true},
		{"pair", body(`,"title":"😀"`), true},
		{"lone high in title", body(`,"title":"a\ud800b"`), false},
		{"lone low in data", body(`,"data":{"t":"\udc00"}`), false},
		{"lone in data key", body(`,"data":{"\ud800":1}`), false},
		{"lone in unknown value", body(`,"x":"\ud800"`), true},
		{"invalid UTF-8 in unknown value", body(",\"x\":\"\xff\""), true},
		{"data at 127 levels", body(`,"data":{"x":` + nest(125) + `}`), true},
		{"data at 128 levels", body(`,"data":{"x":` + nest(126) + `}`), false},
		{"deep unknown value", body(`,"x":` + nest(300)), true},
	} {
		_, err := parsePayload([]byte(tc.body))
		if (err == nil) != tc.ok {
			t.Errorf("%s: err %v, want ok %v", tc.name, err, tc.ok)
		}
	}
	for _, tc := range []struct {
		name, body string
		ok         bool
	}{
		{"plain", `{"event":"e","properties":{"t":"x"}}`, true},
		{"lone surrogate", `{"event":"e","properties":{"t":"\udc00"}}`, false},
		{"127 levels", nest(127), true},
		{"128 levels", nest(128), false},
	} {
		if _, ok := parsePosthogBody([]byte(tc.body)); ok != tc.ok {
			t.Errorf("posthog %s: ok %v, want %v", tc.name, ok, tc.ok)
		}
	}
}
