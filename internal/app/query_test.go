package app_test

import (
	"errors"
	"testing"

	"github.com/coollabsio/owlee/internal/app"
)

// The expected texts are what the Rust server's axum Query<T> answers.
func TestQueryDecode(t *testing.T) {
	type fields struct {
		q      string
		after  *string
		from   *int64
		to     *int64
		status string
	}
	decode := func(raw string) (fields, error) {
		var f fields
		err := app.ParseQuery(raw).Decode(
			app.StringField("q", &f.q),
			app.OptionalString("after", &f.after),
			app.IntField("from", &f.from),
			app.IntField("to", &f.to),
			app.FuncField("status", func(value string) error {
				if value != "open" && value != "closed" {
					return app.UnknownVariant(value, "open", "closed")
				}
				f.status = value
				return nil
			}),
		)
		return f, err
	}
	for raw, want := range map[string]string{
		"from=1&from=2":              "duplicate field `from`",
		"q=a&q=b":                    "duplicate field `q`",
		"q=a&%71=b":                  "duplicate field `q`",
		"from=1;to=2":                "from: invalid digit found in string",
		"to=abc;":                    "to: invalid digit found in string",
		"from=":                      "from: cannot parse integer from empty string",
		"from":                       "from: cannot parse integer from empty string",
		"from=9223372036854775808":   "from: number too large to fit in target type",
		"to=-9223372036854775809":    "to: number too small to fit in target type",
		"from=99999999999999999999x": "from: number too large to fit in target type",
		"from=-":                     "from: invalid digit found in string",
		"from=+":                     "from: invalid digit found in string",
		"from=%201":                  "from: invalid digit found in string",
		"from=1+":                    "from: invalid digit found in string",
		"status=gone":                "status: unknown variant `gone`, expected one of `open`, `closed`",
		// Query order decides which error comes first.
		"to=x&from=1&from=2": "to: invalid digit found in string",
		"from=1&from=2&to=x": "duplicate field `from`",
		"from=x&from=1":      "from: invalid digit found in string",
	} {
		_, err := decode(raw)
		var bad *app.Error
		if !errors.As(err, &bad) || bad.Error() != "Failed to deserialize query string: "+want {
			t.Errorf("%q: got %v, want %q", raw, err, want)
		}
	}

	f, err := decode("q=a+b%2Bc;d&from=-9223372036854775808&to=%2B7&after=&other=1&other=2&&=x&q%zz=1")
	if err != nil {
		t.Fatal(err)
	}
	if f.q != "a b+c;d" || *f.from != -9223372036854775808 || *f.to != 7 || f.after == nil || *f.after != "" {
		t.Fatalf("got %+v", f)
	}
	if f, err := decode(""); err != nil || f.after != nil || f.from != nil {
		t.Fatalf("an empty query string: %+v, %v", f, err)
	}
}

func TestParseQueryDecoding(t *testing.T) {
	for raw, want := range map[string]string{
		"q=%":         "%",
		"q=%4":        "%4",
		"q=%zz%41":    "%zzA",
		"q=a=b":       "a=b",
		"q=%E2%82":    "�",
		"q=%E2%82x":   "�x",
		"q=%FF%FE":    "��",
		"q=%C3%A9":    "é",
		"q=%ED%A0%80": "���",
		"q=%F0%9F%98": "�",
	} {
		var got string
		if err := app.ParseQuery(raw).Decode(app.StringField("q", &got)); err != nil || got != want {
			t.Errorf("%q: got %q, %v, want %q", raw, got, err, want)
		}
	}
}
