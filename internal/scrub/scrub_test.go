package scrub

import (
	"encoding/json"
	"reflect"
	"testing"
)

func parse(t *testing.T, text string) any {
	t.Helper()
	var value any
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func assertScrubbed(t *testing.T, raw any, want string) {
	t.Helper()
	if expected := parse(t, want); !reflect.DeepEqual(raw, expected) {
		got, _ := json.Marshal(raw)
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestFiltersSecretsFoundByShapeInAnyString(t *testing.T) {
	jwt := "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.c2lnbmF0dXJlLXZhbHVl"
	pem := `-----BEGIN RSA PRIVATE KEY-----\nMIIBOgIBAAJBAK\n-----END RSA PRIVATE KEY-----`
	raw := parse(t, `{
		"message": "call failed with Authorization: Bearer sk_live_9fA2b7Qx and `+jwt+`.",
		"breadcrumbs": {"values": [
			{"message": "charge card 4111 1111 1111 1111 for order 42"},
			{"message": "key AKIAIOSFODNN7EXAMPLE loaded"},
			{"message": "config `+pem+` end"},
			{"message": "basic support plan, at 1700000000000, card-like 4111111111111112"}
		]}
	}`)
	RawEvent(raw)
	assertScrubbed(t, raw, `{
		"message": "call failed with Authorization: Bearer [Filtered] and [Filtered].",
		"breadcrumbs": {"values": [
			{"message": "charge card [Filtered] for order 42"},
			{"message": "key [Filtered] loaded"},
			{"message": "config [Filtered] end"},
			{"message": "basic support plan, at 1700000000000, card-like 4111111111111112"}
		]}
	}`)
	if got := Text("Basic dXNlcjpwYXNz"); got != "Basic [Filtered]" {
		t.Fatalf("basic: %q", got)
	}
	if got := Text("4111-1111-1111-1111"); got != "[Filtered]" {
		t.Fatalf("card: %q", got)
	}
}

func TestDropsAddressesAndFiltersSecretsButKeepsUserIdentity(t *testing.T) {
	raw := parse(t, `{
		"user": {"id": "9", "email": "ada@example.com", "username": "ada", "ip_address": "203.0.113.7"},
		"request": {
			"url": "https://app.example/pay?id=4&access_token=abc",
			"query_string": "page=2&api-key=k1&Token=t",
			"cookies": {"sid": "s"},
			"env": {"REMOTE_ADDR": "203.0.113.7", "SERVER_NAME": "app"},
			"headers": [["Authorization", "Bearer x"], ["Accept", "text/html"], ["Set-Cookie", "a=b"], ["X-Forwarded-For", "203.0.113.7"]],
			"data": {"email": "ada@example.com", "password": "hunter2", "card": {"card_number": "4111"}}
		},
		"extra": {"X-CSRF-Token": "c", "nested": [{"auth": "a", "author": "Ada", "sessionId": "s1"}]},
		"exception": {"values": [{"stacktrace": {"frames": [{"vars": {"secret_value": {"deep": 1}, "count": 3}}]}}]}
	}`)
	RawEvent(raw)
	assertScrubbed(t, raw, `{
		"user": {"id": "9", "email": "ada@example.com", "username": "ada"},
		"request": {
			"url": "https://app.example/pay?id=4&access_token=[Filtered]",
			"query_string": "page=2&api-key=[Filtered]&Token=[Filtered]",
			"env": {"SERVER_NAME": "app"},
			"headers": [["Authorization", "[Filtered]"], ["Accept", "text/html"], ["Set-Cookie", "[Filtered]"], ["X-Forwarded-For", "[Filtered]"]],
			"data": {"email": "ada@example.com", "password": "[Filtered]", "card": {"card_number": "[Filtered]"}}
		},
		"extra": {"X-CSRF-Token": "[Filtered]", "nested": [{"auth": "[Filtered]", "author": "Ada", "sessionId": "[Filtered]"}]},
		"exception": {"values": [{"stacktrace": {"frames": [{"vars": {"secret_value": "[Filtered]", "count": 3}}]}}]}
	}`)
}

func TestFiltersQueryStringPairsAndIsIdempotent(t *testing.T) {
	raw := parse(t, `{"request": {"query_string": [["q", "owl"], ["xsrf", "z"]]}}`)
	RawEvent(raw)
	once, _ := json.Marshal(raw)
	RawEvent(raw)
	twice, _ := json.Marshal(raw)
	if string(once) != string(twice) {
		t.Fatalf("not idempotent: %s then %s", once, twice)
	}
	assertScrubbed(t, raw, `{"request": {"query_string": [["q", "owl"], ["xsrf", "[Filtered]"]]}}`)
}
