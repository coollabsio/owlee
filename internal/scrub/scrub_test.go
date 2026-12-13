package scrub

import (
	"encoding/json"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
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

func TestIsSensitiveMatchesKeysInAnyCaseAndWithDashes(t *testing.T) {
	// The rule in full: lowercase, `-` as `_`, then the lists.
	reference := func(key string) bool {
		key = strings.ReplaceAll(strings.Map(func(r rune) rune {
			if 'A' <= r && r <= 'Z' {
				return r + ('a' - 'A')
			}
			return r
		}, key), "-", "_")
		if key == "auth" || slices.Contains(addressHeaders, key) {
			return true
		}
		if slices.Contains(notSecretKeys, key) {
			return false
		}
		parts := strings.Split(key, "_")
		for i, part := range parts {
			dotted := strings.Split(part, ".")
			for j, piece := range dotted {
				if slices.Contains(countParts, piece) {
					dotted[j] = ""
				}
			}
			parts[i] = strings.Join(dotted, ".")
		}
		key = strings.Join(parts, "_")
		if slices.ContainsFunc(strings.FieldsFunc(key, func(r rune) bool { return r == '_' || r == '.' }), func(part string) bool {
			return slices.Contains(sensitiveParts, part)
		}) {
			return true
		}
		return slices.ContainsFunc(sensitive, func(word string) bool { return strings.Contains(key, word) })
	}
	parts := []string{"x", "X", "-", "_", ".", "é", "É", "auth", "Auth", "AUTH", "author", "user", "id", " ", "pass", "PWD", "sig", "bypass", "signal", "tokens", "tokenizer", "session.id"}
	for _, word := range append(append([]string{}, sensitive...), addressHeaders...) {
		parts = append(parts, word, strings.ToUpper(word), strings.ReplaceAll(word, "_", "-"), strings.ToUpper(word[:1])+word[1:], word[:len(word)-1])
	}
	random := rand.New(rand.NewPCG(7, 7))
	sensitiveKeys := 0
	for range 50_000 {
		var key strings.Builder
		for range random.IntN(4) {
			key.WriteString(parts[random.IntN(len(parts))])
		}
		// One letter in eight changes its case.
		letters := []byte(key.String())
		for i, b := range letters {
			if ('a' <= b|0x20 && b|0x20 <= 'z') && random.IntN(8) == 0 {
				letters[i] = b ^ 0x20
			}
		}
		want := reference(string(letters))
		if got := IsSensitive(string(letters)); got != want {
			t.Fatalf("IsSensitive(%q) = %v, want %v", letters, got, want)
		}
		if want {
			sensitiveKeys++
		}
	}
	if sensitiveKeys < 5000 || sensitiveKeys > 45_000 {
		t.Fatalf("%d of 50000 keys were sensitive", sensitiveKeys)
	}
	for key, want := range map[string]bool{"auth": true, "AUTH": true, "author": false, "X-Forwarded-For": true, "x_real_ip": true, "My-Api-Key": true, "PassWord": true, "pass": true, "": false} {
		if IsSensitive(key) != want {
			t.Errorf("IsSensitive(%q) = %v, want %v", key, !want, want)
		}
	}
}

func TestTextFiltersValuesOfSensitiveKeysUserinfoAndPrefixedTokens(t *testing.T) {
	for _, tc := range []struct{ text, want string }{
		// The reviewer's log body.
		{"GET /cb?access_token=abcDEF123456&password=hunter2 db=postgres://admin:S3cretPassw0rd@db:5432/app",
			"GET /cb?access_token=[Filtered]&password=[Filtered] db=postgres://admin:[Filtered]@db:5432/app"},
		{"https://app.example/pay?id=4&access_token=abc", "https://app.example/pay?id=4&access_token=[Filtered]"},
		{"login failed password=hunter2, retrying", "login failed password=[Filtered], retrying"},
		{"X-Amz-Signature=0a1b2c3d&X-Amz-Credential=AKID/20261213", "X-Amz-Signature=[Filtered]&X-Amz-Credential=[Filtered]"},
		{"blob?sv=2024&sig=abc%2Fdef", "blob?sv=2024&sig=[Filtered]"},
		{"db_pass=hunter2 pwd='p w'", "db_pass=[Filtered] pwd='[Filtered]'"},
		{`{"password":"hunter2","user":"ada"}`, `{"password":"[Filtered]","user":"ada"}`},
		{`{\"api_key\":\"k-123\"}`, `{\"api_key\":\"[Filtered]\"}`},
		{"secret: s3cr3t-value", "secret: [Filtered]"},
		{"Authorization: Bearer abc.DEF-123456", "Authorization: Bearer [Filtered]"},
		{"redis://:hunter2@cache:6379", "redis://:[Filtered]@cache:6379"},
		{"push with ghp_16C7e42F292c6912E7710c838347Ae178B4a done", "push with [Filtered] done"},
		{"github_pat_11ABCDEFG0123456789_abcdefghijklmnop", "[Filtered]"},
		{"stripe sk_live_51H8abcdefGHIJKL and rk_live_51H8abcdefGHIJKL", "stripe [Filtered] and [Filtered]"},
		{"slack xoxb-123456789012-abcdefghijkl xoxp-123-456-789-abcdef", "slack [Filtered] [Filtered]"},
		{"password=[Filtered]", "password=[Filtered]"},
		{"Authorization: Token abc123def", "Authorization: Token [Filtered]"},
		{"Proxy-Authorization: ApiKey k-123456, next", "Proxy-Authorization: ApiKey [Filtered], next"},
		{"authorization=abc123", "authorization=[Filtered]"},
		{"refresh_token=r1 id_token=i1 client_secret=c1 session_token=s1", "refresh_token=[Filtered] id_token=[Filtered] client_secret=[Filtered] session_token=[Filtered]"},
		// Kept: no sensitive key, no password in the URL, prose, ids.
		{"usage input_tokens=123 output_tokens=45", "usage input_tokens=123 output_tokens=45"},
		{"max_tokens: 4096 tokenizer=cl100k session=expired key=users:42", "max_tokens: 4096 tokenizer=cl100k session=expired key=users:42"},
		{"https://admin@example.com/path?q=owl&page=2", "https://admin@example.com/path?q=owl&page=2"},
		{"postgres://db:5432/app", "postgres://db:5432/app"},
		{"bypass=1 passenger=ada signal=TERM design=flat compass=n", "bypass=1 passenger=ada signal=TERM design=flat compass=n"},
		{"Invalid token: expected 3 parts", "Invalid token: expected 3 parts"},
		{"if token == nil || token != other", "if token == nil || token != other"},
		{"trace 4bf92f3577b34da6a3ce929d0e0e4736 span 00f067aa0ba902b7 id 123e4567-e89b-12d3-a456-426614174000",
			"trace 4bf92f3577b34da6a3ce929d0e0e4736 span 00f067aa0ba902b7 id 123e4567-e89b-12d3-a456-426614174000"},
		{"ghp_short sk_live_x xoxb-1 skeleton xoxo", "ghp_short sk_live_x xoxb-1 skeleton xoxo"},
	} {
		if got := Text(tc.text); got != tc.want {
			t.Errorf("Text(%q)\n got %q\nwant %q", tc.text, got, tc.want)
		}
		if got := Text(tc.want); got != tc.want {
			t.Errorf("Text is not idempotent on %q: %q", tc.want, got)
		}
	}
}

func TestIsSensitiveMatchesShortWordsOnlyAsWholeParts(t *testing.T) {
	for key, want := range map[string]bool{
		"pass": true, "db_pass": true, "DB-PASS": true, "db.pass.file": true, "pwd": true, "mysql_pwd": true,
		"sig": true, "x.sig": true, "signature": true, "X-Amz-Signature": true, "credentials": true, "aws.credential": true,
		"bypass": false, "passenger": false, "compass": false, "pwds_dir": false, "signal": false, "process.signal": false,
		"design": false, "sigma": false, "url.full": false, "user.id": false,
	} {
		if got := IsSensitive(key); got != want {
			t.Errorf("IsSensitive(%q) = %v, want %v", key, got, want)
		}
	}
}

func TestIsSensitiveKeepsTokenCountsAndSessionIds(t *testing.T) {
	for key, want := range map[string]bool{
		"gen_ai.usage.input_tokens": false, "gen_ai.usage.output_tokens": false, "gen_ai.request.max_tokens": false,
		"llm.usage.total_tokens": false, "tokens": false, "tokenizer": false, "llm.tokenizer": false,
		"session.id": false, "session.previous_id": false, "Session.Id": false,
		"token": true, "access_token": true, "x_tokens_secret": true, "tokens_password": true, "session": true,
		"session_id": true, "session.token": true, "sessionid": true, "http.request.header.cookie": true, "tokenx": true,
	} {
		if got := IsSensitive(key); got != want {
			t.Errorf("IsSensitive(%q) = %v, want %v", key, got, want)
		}
	}
}
