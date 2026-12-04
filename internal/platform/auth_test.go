package platform

import "testing"

// The expected values trim white space and apply the SpecialCasing rules for
// U+0130 and Σ.
func TestNormalizeEmailAppliesSpecialCasing(t *testing.T) {
	cases := map[string]string{
		" İSTANBUL@X.COM ": "i̇stanbul@x.com",
		"ΣΑΣ@x.com":        "σας@x.com",
		"ΟΔΟΣ":             "οδος",
		"Σ":                "σ",
		"aΣb":              "aσb",
		"aΣ'":              "aς'",
		"a'Σ":              "a'ς",
		"aΣ.b":             "aσ.b",
		"ÀΣ́":              "àς́",
		" ΜΆΣ@EX.GR\t":     "μάς@ex.gr",
		"ǅ":                "ǆ",
		"ẞ":                "ß",
		"K":                "k",
		"ⅫΣ":               "ⅻς",
		"Ann@Example.COM":  "ann@example.com",
	}
	for input, want := range cases {
		if got := NormalizeEmail(input); got != want {
			t.Errorf("NormalizeEmail(%q) = %q, want %q", input, got, want)
		}
	}
}
