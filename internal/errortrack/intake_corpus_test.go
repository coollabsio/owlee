package errortrack

import (
	"fmt"
	mrand "math/rand/v2"
	"strings"
)

func nestedJSON(open, close string, depth int) string {
	return strings.Repeat(open, depth) + strings.Repeat(close, depth)
}

func repeatJSON(item func(i int) string, count int) string {
	items := make([]string, count)
	for i := range items {
		items[i] = item(i)
	}
	return strings.Join(items, ",")
}

// intakeSeeds are bodies an SDK can send: every number form, escapes and
// surrogates, invalid UTF-8, duplicate keys, nesting at the limit, secrets
// that scrub filters, and events over each cap of limitRawEvent.
func intakeSeeds() []string {
	jwt := "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.c2lnbmF0dXJlLXZhbHVl"
	pem := `-----BEGIN RSA PRIVATE KEY-----\nMIIBOgIBAAJBAK\n-----END RSA PRIVATE KEY-----`
	long := strings.Repeat("é long text 😀 ", 900)
	seeds := []string{
		``, `null`, `true`, `"text"`, `3`, `[1,2]`, `{}`, `{} x`, `{"a":1,}`, `{"a":01}`, `{"a":nul}`, `[1 2]`, `{"a":"\x"}`,
		`{"n":[0,-0,0.0,-0.0,1,1.0,1.50,1e3,1E3,1e+3,1e-3,-1.25e-7,1e15,1e16,1e-5,1e-6,123456789.125,0.1,100]}`,
		`{"n":[18446744073709551615,18446744073709551616,9223372036854775807,9223372036854775808,-9223372036854775808,-9223372036854775809]}`,
		`{"n":[123456789012345678901234567890,0.1234567890123456789012345678901234567890,1e308,4.9e-324,1e-400,-1e-400,0e999999999999]}`,
		`{"n":1e309}`, `{"n":-1e309}`, `{"n":1.7976931348623159e308}`, `{"n":17976931348623159e292}`, `{"n":1e999999999999}`,
		`{"timestamp":1700000000.5,"level":"warning","message":"dated"}`, `{"timestamp":"2024-05-01T10:00:00Z","message":"dated"}`,
		`{"s":"Aé  ￿😀 <b>&amp;</b> \u0000\u001f\u007f \"q\" \\ \/ \b\f\n\r\t"}`,
		`{"s":"\ud800"}`, `{"s":"\ud800A"}`, `{"s":"x\udc00"}`, `{"\ud800":1}`,
		"{\"s\":\"\xff\"}", "{\"s\":\"ab\xc3\"}", "{\"s\":\"\xed\xa0\x80\"}", "{\"\xff\":1}", "{\"s\":\"\x01\"}", "{\"s\":\"\x7f é 😀 \xe2\x80\xa8\"}",
		`{"a":1,"a":2}`, `{"a":{"x":1},"a":{"y":2}}`, `{"tags":{"k":"1"},"tags":[["k","2"]],"":1,"":2}`, `{"a":1,"a":2,"A":3}`,
		`{"😀":1,"￿":2,"z":3,"A":4,"é":5,"a\u0000":6,"<":7," ":8}`,
		nestedJSON("[", "]", 126), nestedJSON("[", "]", 127), nestedJSON("[", "]", 128),
		strings.Repeat(`{"a":`, 127) + `1` + strings.Repeat(`}`, 127), strings.Repeat(`{"a":`, 128) + `1` + strings.Repeat(`}`, 128),
		`{"extra":` + strings.Repeat(`{"a":[`, 12) + `"deep"` + strings.Repeat(`]}`, 12) + `}`,
		// Secrets by key and by shape.
		`{"message":"call failed with Authorization: Bearer sk_live_9fA2b7Qx and ` + jwt + `.",
		  "logentry":{"formatted":"basic dXNlcjpwYXNz then BEARER abcDEF123456 then basic support","message":"key AKIAIOSFODNN7EXAMPLE and ASIAIOSFODNN7EXAMPLE1 and ASIAIOSFODNN7EXAMPLE, Basic QWxhZGRpbjpvcGVu"},
		  "breadcrumbs":{"values":[{"message":"charge card 4111 1111 1111 1111 for order 42","category":"pay"},
		    {"message":"config ` + pem + ` end","data":{"api_key":"k","url":"https://x.test/?token=abc","n":4111111111111111,"card":"4111-1111-1111-1111"}},
		    {"message":"at 1700000000000, card-like 4111111111111112, x` + jwt + `, 5500 0000 0000 0004."}]},
		  "user":{"id":"9","email":"ada@example.com","username":"ada","ip_address":"203.0.113.7","Password":"p"},
		  "request":{"url":"https://app.example/pay?id=4&access_token=abc","query_string":"page=2&api-key=k1&Token=t",
		    "cookies":{"sid":"s"},"env":{"REMOTE_ADDR":"203.0.113.7","SERVER_NAME":"app"},
		    "headers":[["Authorization","Bearer x"],["Accept","text/html"],["Set-Cookie","a=b"],["X-Forwarded-For","203.0.113.7"],["auth",1],["a","b","c"]],
		    "data":{"email":"ada@example.com","password":"hunter2","card":{"card_number":"4111"},"author":"Ada","AUTH":"x","X-Real-IP":"1.2.3.4"}},
		  "extra":{"X-CSRF-Token":"c","nested":[{"auth":"a","author":"Ada","sessionId":"s1"},"Bearer abcdefgh1",["secret",{"a":1}]],"private-key":{"deep":[1,2]}},
		  "exception":{"values":[{"type":"E","value":"token ` + jwt + `","stacktrace":{"frames":[{"filename":"a.js","vars":{"secret_value":{"deep":1},"count":3,"line":"Basic QWxhZGRpbjpvcGVu"}}]}}]},
		  "contexts":{"trace":{"trace_id":"5F3C9A1D2B4E6F708192A3B4C5D6E7F8"}},"tags":{"replayId":"0123456789abcdef0123456789abcdef","session":"s"}}`,
		`{"request":{"url":"https://a.test/p?x=1&password=p&y","query_string":[["q","owl"],["xsrf","z"]],"headers":{"Cookie":"a=b","User-Agent":"Mozilla/5.0 Chrome/125.0.0.0","Forwarded":"for=1.2.3.4"}}}`,
		`{"request":"not an object","user":"u","exception":"e","breadcrumbs":"b","tags":"t","message":{"formatted":"m"}}`,
		`{"request":{"url":"?","query_string":"=&a&token="},"user":{"ip_address":"{{auto}}","email":"  Ada@Example.com "}}`,
		// Over each cap of the stored payload.
		`{"message":"` + long + `","logentry":{"formatted":"` + long + `","message":"` + long + `","params":["` + long + `"]},
		  "exception":{"values":[{"type":"TypeError","value":"` + long + `","mechanism":{"type":"generic","handled":false},"stacktrace":{"frames":[` +
			repeatJSON(func(i int) string {
				return fmt.Sprintf(`{"filename":"%s/f%d.js","abs_path":"/app/f%d.js","function":"fn%d%s","module":"m","lineno":%d,"colno":%d.0,"in_app":%t,
				  "context_line":"%s","pre_context":["1","2","3","4","5","6","7",8],"post_context":["%s"],"vars":{"i":%d}}`,
					strings.Repeat("d/", 300), i, i, i, strings.Repeat("x", 400), i, i, i%2 == 0, strings.Repeat("c é", 300), strings.Repeat("p", 400), i)
			}, 60) + `]}}]},
		  "threads":{"values":[{"current":true,"stacktrace":{"frames":[` + repeatJSON(func(i int) string { return fmt.Sprintf(`{"function":"t%d","lineno":%d}`, i, i) }, 55) + `]}}]},
		  "breadcrumbs":[` + repeatJSON(func(i int) string {
			return fmt.Sprintf(`{"timestamp":%d.5,"category":"%s","message":"%s","data":{"k":[%s],"deep":%s}}`,
				1700000000+i, strings.Repeat("c", 250), strings.Repeat("m", 1100), repeatJSON(func(j int) string { return fmt.Sprint(j) }, 120),
				strings.Repeat(`{"a":`, 10)+`1`+strings.Repeat(`}`, 10))
		}, 70) + `],
		  "tags":{` + repeatJSON(func(i int) string {
			return fmt.Sprintf(`"%s%02d":%s`, strings.Repeat("k", 31), i, []string{`"v"`, `1.0`, `null`, `true`, `{"a":1}`, `"` + strings.Repeat("v", 250) + `"`}[i%6])
		}, 40) + `},
		  "extra":{` + repeatJSON(func(i int) string { return fmt.Sprintf(`"key%02d":[%d,"%s"]`, i, i, strings.Repeat("e", i*300)) }, 50) + `}}`,
		`{"breadcrumbs":{"values":[` + repeatJSON(func(i int) string { return fmt.Sprintf(`{"message":"crumb %d","level":"info"}`, i) }, 60) + `]},
		  "tags":[` + repeatJSON(func(i int) string {
			return []string{`["key","value"]`, `["` + strings.Repeat("k", 40) + `",1e3]`, `{"key":"k","value":"v"}`, `["only"]`, `"text"`, `[null,null]`, `["token","t"]`}[i%7]
		}, 35) + `],
		  "exception":{"type":"Plain","value":"single exception object","stacktrace":{"frames":[{"function":"main","lineno":1}]}}}`,
	}
	for _, k := range []int{0, 7, 20, 33} {
		seeds = append(seeds, string(benchEvent(k)))
	}
	return seeds
}

// intakeCorpus is the seeds and count random edits of them: JSON syntax and
// pieces of secrets inserted, bytes deleted and doubled, the end cut off.
func intakeCorpus(count int) []string {
	alphabet := []string{
		"{", "}", "[", "]", `"`, ",", ":", `\`, `\u`, `\ud83d`, `\ude00`, "0", "1", "9", "-", "+", ".", "e", "E", " ", "\n",
		"\x00", "\xff", "\xc3", "é", "😀", " ", "null", "true", "1e309", "-0", "1.0", `"a":`, `"password":"x",`, `"auth":`,
		"Bearer abcDEF123456", "basic ", "eyJhbGci.eyJzdWIi.c2lnbmF0", "AKIAIOSFODNN7EXAMPLE", "ASIAIOSFODNN7EXAMPLE", "4111 1111 1111 1111", "-----BEGIN PRIVATE KEY-----",
		"-----END PRIVATE KEY-----", "token", "?secret=1&", "5500-0000-0000-0004",
	}
	rng := mrand.New(mrand.NewPCG(3, 4))
	seeds := intakeSeeds()
	out := append([]string(nil), seeds...)
	for range count {
		doc := []byte(seeds[rng.IntN(len(seeds))])
		for range 1 + rng.IntN(3) {
			at := rng.IntN(len(doc) + 1)
			switch rng.IntN(8) {
			case 0, 1, 2, 3:
				doc = append(doc[:at:at], append([]byte(alphabet[rng.IntN(len(alphabet))]), doc[at:]...)...)
			case 4, 5:
				if at < len(doc) {
					doc = append(doc[:at:at], doc[at+1:]...)
				}
			case 6:
				end := min(len(doc), at+1+rng.IntN(8))
				doc = append(doc[:end:end], doc[at:]...)
			case 7:
				doc = doc[:at]
			}
		}
		out = append(out, string(doc))
	}
	return out
}
