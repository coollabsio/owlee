package strictjson

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

type literal string

func keepLiteral(text string) (any, error) { return literal(text), nil }

// sameTree reports how a decoded value differs from a parsed one, or "".
func sameTree(decoded any, parsed Value) string {
	switch parsed.Kind {
	case Null:
		if decoded != nil {
			return fmt.Sprintf("%#v, want null", decoded)
		}
	case Bool:
		if decoded != parsed.Bool {
			return fmt.Sprintf("%#v, want %v", decoded, parsed.Bool)
		}
	case U64, I64, F64:
		text, ok := decoded.(literal)
		if !ok || !json.Valid([]byte(text)) {
			return fmt.Sprintf("%#v, want a number literal", decoded)
		}
		if parsed.Kind == U64 && string(text) != strconv.FormatUint(parsed.U64, 10) || parsed.Kind == I64 && string(text) != strconv.FormatInt(parsed.I64, 10) {
			return fmt.Sprintf("literal %s of %+v", text, parsed)
		}
	case String:
		if decoded != parsed.Str {
			return fmt.Sprintf("%#v, want %q", decoded, parsed.Str)
		}
	case Array:
		items, ok := decoded.([]any)
		if !ok || items == nil || len(items) != len(parsed.Items) {
			return fmt.Sprintf("%#v, want %d items", decoded, len(parsed.Items))
		}
		for i, item := range items {
			if diff := sameTree(item, parsed.Items[i]); diff != "" {
				return fmt.Sprintf("[%d]: %s", i, diff)
			}
		}
	case Object:
		members, ok := decoded.(map[string]any)
		if !ok || len(members) != len(parsed.Members) {
			return fmt.Sprintf("%#v, want %d members", decoded, len(parsed.Members))
		}
		for _, member := range parsed.Members {
			item, ok := members[member.Key]
			if !ok {
				return fmt.Sprintf("no member %q", member.Key)
			}
			if diff := sameTree(item, member.Value); diff != "" {
				return fmt.Sprintf("%q: %s", member.Key, diff)
			}
		}
	}
	return ""
}

func checkDecodeLikeParse(t *testing.T, input string) (accepted bool) {
	t.Helper()
	parsed, parseErr := Parse([]byte(input))
	decoded, decodeErr := Decode([]byte(input), keepLiteral)
	if (parseErr == nil) != (decodeErr == nil) || parseErr != nil && parseErr.Error() != decodeErr.Error() {
		t.Errorf("%.80q: Decode error %v, Parse error %v", input, decodeErr, parseErr)
		return false
	}
	if parseErr != nil {
		if decoded != nil {
			t.Errorf("%.80q: Decode returned %#v with an error", input, decoded)
		}
		return false
	}
	if diff := sameTree(decoded, parsed); diff != "" {
		t.Errorf("%.80q: Decode differs from Parse: %s", input, diff)
	}
	return true
}

func TestDecodeAgreesWithParse(t *testing.T) {
	accepted, refused := 0, 0
	for _, input := range corpus(40_000) {
		if checkDecodeLikeParse(t, input) {
			accepted++
		} else {
			refused++
		}
	}
	// A corpus of one kind would compare little.
	if accepted < 2000 || refused < 2000 {
		t.Fatalf("corpus: %d accepted, %d refused", accepted, refused)
	}
}

func FuzzDecodeAgreesWithParse(f *testing.F) {
	for _, seed := range corpusSeeds {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) { checkDecodeLikeParse(t, input) })
}

func TestDecodeValues(t *testing.T) {
	value, err := Decode([]byte(` {"b":[1,-2,1.50,1E3,-0],"a":{"x":null},"a":{"y":"é😀"},"t":true,"f":false,"e":[],"o":{}} `), keepLiteral)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"b": []any{literal("1"), literal("-2"), literal("1.50"), literal("1E3"), literal("-0")},
		"a": map[string]any{"y": "é😀"},
		"t": true, "f": false, "e": []any{}, "o": map[string]any{},
	}
	if !reflect.DeepEqual(value, want) {
		t.Fatalf("got %#v\nwant %#v", value, want)
	}
}

func TestDecodeReturnsTheNumberError(t *testing.T) {
	refused := errors.New("refused")
	seen := []string{}
	value, err := Decode([]byte(`[1, 2.5, {"a": 3}, 4]`), func(text string) (any, error) {
		seen = append(seen, text)
		if text == "3" {
			return nil, refused
		}
		return text, nil
	})
	if err != refused || value != nil {
		t.Fatalf("got %#v, %v", value, err)
	}
	if got := strings.Join(seen, " "); got != "1 2.5 3" {
		t.Fatalf("numbers seen: %s", got)
	}
}
