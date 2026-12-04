package platform

import (
	"strconv"
	"strings"
)

// FormatF64 prints a finite f64 as serde_json 1.0.154 does (the zmij crate),
// both for serialization and for Number::to_string: the shortest round-trip
// digits, `1.0` rather than `1`, and an exponent with its sign, such as
// `1e+16` or `1.5e-7`, only outside 1e-5..1e16. The caller handles NaN and
// infinities, which serde_json prints as null.
func FormatF64(value float64) string {
	sign := ""
	if value < 0 || (value == 0 && 1/value < 0) {
		sign, value = "-", -value
	}
	if value == 0 {
		return sign + "0.0"
	}
	mantissa, exponentText, _ := strings.Cut(strconv.FormatFloat(value, 'e', -1, 64), "e")
	exponent, _ := strconv.Atoi(exponentText)
	digits := strings.Replace(mantissa, ".", "", 1)
	switch {
	case exponent < -5 || exponent > 15:
		if len(digits) > 1 {
			digits = digits[:1] + "." + digits[1:]
		}
		if exponent < 0 {
			return sign + digits + "e-" + strconv.Itoa(-exponent)
		}
		return sign + digits + "e+" + strconv.Itoa(exponent)
	case exponent >= len(digits)-1:
		return sign + digits + strings.Repeat("0", exponent+1-len(digits)) + ".0"
	case exponent >= 0:
		return sign + digits[:exponent+1] + "." + digits[exponent+1:]
	}
	return sign + "0." + strings.Repeat("0", -exponent-1) + digits
}
