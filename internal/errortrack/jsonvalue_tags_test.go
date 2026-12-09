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

// storedUser must give the `user` member of the full decode, and so the same
// label, for every stored payload.
func TestStoredUserMatchesFullDecode(t *testing.T) {
	payloads := []string{
		`{"exception":{"values":[{"type":"E"}]},"user":{"id":"9","email":"ada@example.com","username":"ada"}}`,
		`{"user":{"id":"9","username":" "},"breadcrumbs":[1,2,3]}`,
		`{"user":{"id":7,"geo":{"city":"Wien"},"n":1.50}}`,
		`{"user":{"email":"😀@example.com","username":"a\"b"}}`,
		`{"user":{}}`,
		`{"user":null}`,
		`{"user":"ada"}`,
		`{"user":["ada"]}`,
		`{"level":"error"}`,
		`{"User":{"id":"upper"},"user":{"id":"lower"}}`,
		`{"user":{"id":"first"},"user":{"id":"second"}}`,
		`{"user":{"id":"first","id":"second"}}`,
		`{"user":{"id":"9"}} trailing`,
		`{"user":{"id":"\ud800"}}`,
		`["user"]`,
		`null`,
		`not json`,
	}
	for _, payload := range payloads {
		var want any
		if raw, err := decodeValue([]byte(payload)); err == nil {
			want = get(raw, "user")
		}
		got := storedUser([]byte(payload))
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: storedUser = %#v, full decode = %#v", payload, got, want)
		}
		if !reflect.DeepEqual(userLabel(got), userLabel(want)) {
			t.Errorf("%s: label = %v, full decode = %v", payload, userLabel(got), userLabel(want))
		}
	}
}
