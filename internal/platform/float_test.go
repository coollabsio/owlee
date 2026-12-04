package platform

import (
	"math"
	"testing"
)

// The expected texts are serde_json 1.0.154's output for each value.
func TestFormatF64MatchesSerdeJSON(t *testing.T) {
	cases := []struct {
		value float64
		want  string
	}{
		{1e16, "1e+16"}, {1.5e17, "1.5e+17"}, {1e15, "1000000000000000.0"},
		{1700000000130, "1700000000130.0"}, {1e-5, "0.00001"}, {1e-6, "1e-6"},
		{1.5e-7, "1.5e-7"}, {0.1, "0.1"}, {100, "100.0"}, {1e20, "1e+20"},
		{math.Copysign(0, -1), "-0.0"}, {0, "0.0"}, {5e-324, "5e-324"},
		{1.7976931348623157e308, "1.7976931348623157e+308"}, {-2.5e17, "-2.5e+17"},
		{123456789012345680, "1.2345678901234568e+17"}, {1e21, "1e+21"},
	}
	for _, c := range cases {
		if got := FormatF64(c.value); got != c.want {
			t.Errorf("FormatF64(%v) = %q, want %q", c.value, got, c.want)
		}
	}
}
