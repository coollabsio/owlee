package errortrack

import (
	"reflect"
	"testing"
)

// storedTags must give the tags of the full decode for every stored payload.
func TestStoredTagsMatchFullDecode(t *testing.T) {
	payloads := []string{
		`{"tags":{"b":"2","a":1.50,"c":true,"d":null,"e":{"x":1}},"exception":{"values":[{"type":"E"}]}}`,
		`{"tags":[["k","v"],["n",10],["only"],[],"skip"],"breadcrumbs":[1,2,3]}`,
		`{"level":"error"}`,
		`{"tags":null}`,
		`{"tags":"text"}`,
		`{"Tags":{"upper":"x"},"tags":{"lower":"y"}}`,
		`{"tags":{"a":"1"},"tags":{"b":"2"}}`,
		`{"tags":{"emoji":"😀","esc":"a\"b"}}`,
		`["tags"]`,
		`not json`,
	}
	for _, payload := range payloads {
		want := []eventTag(nil)
		if object, ok := decodeObject([]byte(payload)); ok {
			want = parseTags(object)
		}
		if got := storedTags([]byte(payload)); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: storedTags = %#v, full decode = %#v", payload, got, want)
		}
	}
}
