// Differential check of the error-tracking port: the same requests go to the
// Rust binary (OWLEE_RUST_BIN) and the Go binary (OWLEE_GO_BIN), each on a
// fresh database, and every stored row and response must be the same bytes.
// It skips unless both are set.
package errors

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
)

const stamp = `"timestamp":1700000000.5,`

// Each event has a fixed id and timestamp unless the case is about their absence.
var events = []string{
	`{"event_id":"00000000000000000000000000000001",` + stamp + `"message":"plain message 123 with   spaces\tand\nlines"}`,
	`{"event_id":"00000000000000000000000000000002",` + stamp + `"logentry":{"formatted":"formatted wins","message":"template %s"}}`,
	`{"event_id":"00000000000000000000000000000003",` + stamp + `"logentry":{"message":"only template"},"level":"WARNING","logger":" app.log ","server_name":"web-1","transaction":"GET /pay"}`,
	`{"event_id":"00000000000000000000000000000004",` + stamp + `"message":"","logentry":"fallback is not used"}`,
	`{"event_id":"00000000000000000000000000000005",` + stamp + `"exception":{"type":"Bare","value":"no values list","mechanism":"plain"}}`,
	`{"event_id":"00000000000000000000000000000006",` + stamp + `"exception":{"values":[{"type":"Inner","value":"first"},{"value":"only value","mechanism":{"type":"generic","handled":0}}]}}`,
	`{"event_id":"00000000000000000000000000000007",` + stamp + `"exception":{"values":[{"type":"TypeOnly","mechanism":{"handled":true}}]},"level":"fatal"}`,
	`{"event_id":"00000000000000000000000000000008",` + stamp + `"exception":{"values":[{}]},"message":"empty exception uses the message"}`,
	`{"event_id":"00000000000000000000000000000009",` + stamp + `"exception":{"values":[{"type":"E","value":"frames","stacktrace":{"frames":[
		{"filename":"/vendor/lib.php","function":"boot","lineno":10,"colno":"7","in_app":false},
		{"abs_path":"C:\\app\\src\\Store.php","module":"Store","lineno":-1,"in_app":1,"pre_context":["a",1,null,"b"],"post_context":"x"},
		{"function":"sentry_core::capture","filename":"lib.rs","in_app":true},
		{"function":"app::main::{{closure#12}}::{{closure#3}}","filename":"src/main.rs","lineno":4294967296,"in_app":true,"context_line":"panic!()"},
		{"function":"?"},{"lineno":3}]}}]}}`,
	`{"event_id":"0000000000000000000000000000000a",` + stamp + `"exception":{"values":[{"type":"ExampleError","value":"thread stack"}]},
		"threads":{"values":[{"id":1,"stacktrace":{"frames":[{"function":"other"}]}},{"current":1,"stacktrace":{"frames":[{"filename":"main.rs","function":"checkout::main","in_app":true}]}}]}}`,
	`{"event_id":"0000000000000000000000000000000b",` + stamp + `"message":"custom","fingerprint":["{{ default }}","tenant-7",42,true,null,["x"],{"k":1.50},""]}`,
	`{"event_id":"0000000000000000000000000000000c",` + stamp + `"message":"only default","fingerprint":["{{ default }}"]}`,
	`{"event_id":"0000000000000000000000000000000d",` + stamp + `"message":"empty fingerprint","fingerprint":[]}`,
	`{"event_id":"0000000000000000000000000000000e",` + stamp + `"message":"tags object","tags":{"b":"x","a":1,"float":1.50,"big":100000000000000000000,"exp":1e3,"small":0.000001,"e15":1e15,"e16":1e16,"m5":0.00001234,"m6":1.5e-7,"max":1.7976931348623157e308,"min":5e-324,"u64":18446744073709551615,"over":18446744073709551616,"i64":-9223372036854775808,"under":-9223372036854775809,"frac":123456.789e3,"neg":-0,"t":true,"n":null,"o":{"z":1,"a":[1,2]},"replayId":"0123456789ABCDEF0123456789ABCDEF"}}`,
	`{"event_id":"0000000000000000000000000000000f",` + stamp + `"message":"tags array","tags":[["k","v"],["n",5],[7],[],"skip",["nul",null],[{"a":1},[2]]]}`,
	`{"event_id":"00000000000000000000000000000010",` + stamp + `"message":"breadcrumbs array","breadcrumbs":[{"timestamp":1700000000,"type":"http","category":"xhr","level":"info","message":"GET /","data":{"status":200}},{"timestamp":"2023-11-14T22:13:20+02:00","data":"not an object"},{"timestamp":"1700000000.123"}]}`,
	`{"event_id":"00000000000000000000000000000011",` + stamp + `"message":"breadcrumbs object","breadcrumbs":{"values":[{"timestamp":"2023-11-14T22:13:20.123456","message":"naive"}]}}`,
	`{"event_id":"00000000000000000000000000000012",` + stamp + `"message":"sdk and contexts","sdk":{"name":"sentry.javascript.browser"},"contexts":{"trace":{"trace_id":"ABCDEF0123456789ABCDEF0123456789","span_id":"1"},"os":{"name":"Linux"}},"platform":"  javascript  ","environment":"prod","release":"web@1.2.3","extra":{"a":1,"big":100000000000000000000,"e16":1e16,"max":-1.7976931348623157e308,"tiny":1.5e-7,"zero":0.0,"negzero":-0.0,"int":-5,"exp":2E2}}`,
	`{"event_id":"00000000000000000000000000000013",` + stamp + `"message":"zero trace","contexts":{"trace":{"trace_id":"00000000000000000000000000000000"}},"sdk":{"version":"1"},"user":"not an object","request":[1]}`,
	`{"event_id":"00000000000000000000000000000014",` + stamp + `"message":"user identities","user":{"id":" 42 ","email":"Ada@Example.COM","username":"ΌΔΟΣ","ip_address":"{{auto}}"}}`,
	`{"event_id":"00000000000000000000000000000015",` + stamp + `"message":"same person","user":{"email":"ada@example.com","username":"ada@example.com","id":7}}`,
	`{"event_id":"00000000000000000000000000000016",` + stamp + `"message":"secrets: Bearer sk_live_9fA2b7Qx, card 4111 1111 1111 1111, key AKIAIOSFODNN7EXAMPLE, jwt eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.c2lnbmF0dXJlLXZhbHVl",
		"user":{"id":"1","ip_address":"203.0.113.7"},
		"request":{"url":"https://app.example/pay?id=4&access_token=abc&x=1","query_string":"page=2&api-key=k1","cookies":{"sid":"s"},"env":{"REMOTE_ADDR":"1.2.3.4","SERVER_NAME":"app"},
			"headers":[["Authorization","Bearer x"],["Accept","text/html"],["X-Forwarded-For","1.2.3.4"],["User-Agent","Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/128.0.0.0 Safari/537.36"]],
			"data":{"password":"hunter2","card":{"card_number":"4111"},"author":"Ada","auth":"a","nested":[{"sessionId":"s1"}]}},
		"extra":{"pem":"-----BEGIN RSA PRIVATE KEY-----\nMIIB\n-----END RSA PRIVATE KEY----- tail","basic":"Basic dXNlcjpwYXNz and basic support"}}`,
	`{"event_id":"00000000000000000000000000000017",` + stamp + `"message":"` + strings.Repeat("m", 9000) + `","extra":{"deep":{"1":{"2":{"3":{"4":{"5":{"6":{"7":{"8":{"9":1}}}}}}}}},"list":[` + strings.Repeat("1,", 150) + `1],"long":"` + strings.Repeat("é", 9000) + `"},
		"tags":{"` + strings.Repeat("k", 40) + `":"` + strings.Repeat("v", 300) + `"}}`,
	`{"event_id":"00000000000000000000000000000018",` + stamp + wide(60) + `"message":"wide object"}`,
	`{"event_id":"00000000000000000000000000000019",` + stamp + `"message":"many frames","exception":{"values":[{"type":"Deep","value":"` + strings.Repeat("e", 9000) + `","stacktrace":{"frames":[` + frames(70) + `]}}]},"breadcrumbs":{"values":[` + crumbs(70) + `]},"tags":{` + tags(40) + `}}`,
	`{"event_id":"0000000000000000000000000000001a","timestamp":"2023-11-14T22:13:20Z","message":"rfc3339 time","level":"Debug"}`,
	`{"event_id":"0000000000000000000000000000001b","timestamp":"1700000000","message":"numeric text time","level":"info"}`,
	`{"event_id":"0000000000000000000000000000001c","timestamp":1700000000,"message":"integer time","level":"nonsense"}`,
	`{"event_id":"0000000000000000000000000000001d","timestamp":1700000000.9996,"message":"rounding time","level":5}`,
	`{"event_id":"9EC79C33-EC99-42AB-8353-589FCB2E04DC",` + stamp + `"message":"hyphenated id"}`,
	`{"event_id":"0000000000000000000000000000001e",` + stamp + `"message":"unicode \u00e9\u4e2d\ud83d\ude00 <b>&amp;</b> \u2028\u2029 \u0001\b\f\u001f\u007f \"quoted\" \\ \\u2028 back","platform":"` + strings.Repeat("p", 80) + `"}`,
	`{"event_id":"0000000000000000000000000000001f",` + stamp + `"exception":{"values":[{"type":"RuntimeException","value":"disk full on volume 3","stacktrace":{"frames":[{"filename":"/app/src/Store.php","function":"save","in_app":true}]}}]}}`,
	`{"event_id":"00000000000000000000000000000020",` + stamp + `"exception":{"values":[{"type":"RuntimeException","value":"disk full on volume 99","stacktrace":{"frames":[{"filename":"/app/src/Store.php","function":"save","in_app":true}]}}]}}`,
	`{"event_id":"00000000000000000000000000000021",` + stamp + `"message":"request 500 failed after 30 ms"}`,
	`{"event_id":"00000000000000000000000000000022",` + stamp + `"message":"request 404 failed after 9 ms"}`,
}

func wide(n int) string {
	var out strings.Builder
	for i := range n {
		fmt.Fprintf(&out, `"w%02d":%d,`, i, i)
	}
	return out.String()
}

func frames(n int) string {
	var parts []string
	for i := range n {
		parts = append(parts, fmt.Sprintf(`{"filename":"/app/file%d.rs","function":"run%d","in_app":true,"context_line":"%s","pre_context":["a","b","c","d","e","f","g"]}`, i, i, strings.Repeat("x", 800)))
	}
	return strings.Join(parts, ",")
}

func crumbs(n int) string {
	var parts []string
	for i := range n {
		parts = append(parts, fmt.Sprintf(`{"timestamp":1700000000,"message":"crumb-%d-%s","category":"%s","data":{"k":"%s"}}`, i, strings.Repeat("b", 2000), strings.Repeat("c", 300), strings.Repeat("d", 9000)))
	}
	return strings.Join(parts, ",")
}

func tags(n int) string {
	var parts []string
	for i := range n {
		parts = append(parts, fmt.Sprintf(`"key%02d":"%s"`, i, strings.Repeat("v", 300)))
	}
	return strings.Join(parts, ",")
}

// Bodies that are not objects, or have no id, get a random id from the server.
var loose = []string{`[1,2]`, `"text"`, `5`, `null`, `{"message":"no id or time"}`, `{"event_id":"abc","message":"bad id"}`}

type probe struct {
	name, method, path, body string
	headers                  []string
}

func snapshot(t *testing.T, bin string) map[string]string {
	t.Setenv("OWLEE_BIN", bin)
	s := harness.Start(t,
		harness.Env("OWLEE_ERROR_KEEP_FIRST", "1000"),
		harness.Env("OWLEE_ERROR_RATE_IP_BURST", "100000"),
		harness.Env("OWLEE_ERROR_RATE_PROJECT_BURST", "100000"),
		harness.Env("OWLEE_PUBLIC_ORIGIN", "http://owlee.test"))
	owner := s.Owner()
	created := owner.Post("/api/error-apps", map[string]any{"name": "Diff App", "platform": "PHP", "project_id": owner.Project}).Expect(200)
	id, key := created.Str("id"), created.Str("publicKey")
	owner.Put("/api/error-apps/"+id+"/protection", map[string]any{"allowedDomains": []string{}, "inboundFilters": []string{}, "spikeProtection": false}).Expect(200)
	owner.Put("/api/error-apps/"+id+"/replays-settings", map[string]any{"enabled": true, "dailyBytes": 536870912, "hourlyLimit": 1000}).Expect(200)

	out := map[string]string{}
	raw := func(method, path, body string, headers ...string) string {
		request, _ := http.NewRequest(method, s.URL+path, strings.NewReader(body))
		for i := 0; i+1 < len(headers); i += 2 {
			request.Header.Set(headers[i], headers[i+1])
		}
		response, err := http.DefaultTransport.RoundTrip(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		data, _ := io.ReadAll(response.Body)
		var kept []string
		for _, name := range []string{"Content-Type", "X-Sentry-Error", "Access-Control-Allow-Origin", "Access-Control-Allow-Methods",
			"Access-Control-Allow-Headers", "Access-Control-Max-Age", "Access-Control-Expose-Headers", "Content-Encoding", "Cache-Control"} {
			if value := response.Header.Get(name); value != "" {
				kept = append(kept, name+": "+value)
			}
		}
		if strings.HasPrefix(response.Header.Get("Content-Type"), "text/plain") {
			// axum's own rejection text. The shared base owns it, and the contract pins only the status.
			data = nil
		}
		return fmt.Sprintf("%d\n%s\n%s", response.StatusCode, strings.Join(kept, "\n"), data)
	}
	storePath := "/api/" + id + "/store/?sentry_key=" + key
	for index, event := range events {
		out[fmt.Sprintf("store %02d", index)] = raw("POST", storePath, event)
	}
	for index, event := range loose {
		answer := raw("POST", storePath, event)
		out[fmt.Sprintf("loose %02d", index)] = regexp.MustCompile(`[0-9a-f]{32}`).ReplaceAllString(answer, "ID")
	}

	replayID := "0123456789abcdef0123456789abcdef"
	recording := `[{"type":4,"data":{"href":"https://shop.example/"},"timestamp":1}]`
	var compressed bytes.Buffer
	writer := zlib.NewWriter(&compressed)
	writer.Write([]byte(recording))
	writer.Close()
	segment := func(n int, data string, extra string) string {
		event := fmt.Sprintf(`{"type":"replay_event","replay_id":%q,"replay_type":"session","segment_id":%d,"timestamp":4102444800.5,"replay_start_timestamp":4102444790,`+
			`"urls":["https://shop.example/cart?token=secret&page=2"," https://shop.example/İ ",7],"release":" shop@2.0 ","environment":"production",`+
			`"user":{"id":"42","email":"ada@example.com","username":"","ip_address":"203.0.113.9"},`+
			`"request":{"headers":{"user-agent":"Mozilla/5.0 (Macintosh; Intel Mac OS X 14_5) AppleWebKit/605.1.15 Version/17.4 Safari/605.1.15"}}%s}`, replayID, n, extra)
		item := fmt.Sprintf("{\"segment_id\":%d}\n%s", n, data)
		return fmt.Sprintf("{}\n{\"type\":\"replay_event\",\"length\":%d}\n%s\n{\"type\":\"replay_recording\",\"length\":%d}\n%s\n", len(event), event, len(item), item)
	}
	envelopePath := "/api/" + id + "/envelope/?sentry_key=" + key
	out["replay segment 0"] = raw("POST", envelopePath, segment(0, compressed.String(), ""))
	out["replay segment 1"] = raw("POST", envelopePath, segment(1, recording, ""))
	out["replay bad segment"] = raw("POST", envelopePath, segment(2, "\x1f\x8b\x08\x00", ""))
	out["replay with event"] = raw("POST", envelopePath, "{}\n{\"type\":\"event\"}\n"+
		`{"event_id":"00000000000000000000000000000030",`+stamp+`"message":"during replay","tags":{"replayId":"`+replayID+`"}}`+"\n")

	for _, p := range []probe{
		{"no key", "POST", "/api/" + id + "/store/", `{}`, nil},
		{"wrong key", "POST", "/api/" + id + "/store/?sentry_key=nope", `{}`, nil},
		{"unknown app", "POST", "/api/424242/envelope/?sentry_key=" + key, "{}\n", nil},
		{"key mismatch", "POST", storePath, `{}`, []string{"X-Sentry-Auth", "Sentry sentry_key=other"}},
		{"dsn mismatch", "POST", "/api/" + id + "/envelope/", "{\"dsn\":\"http://other@h/1\"}\n", []string{"X-Sentry-Auth", "Sentry sentry_key=" + key}},
		{"dsn only", "POST", "/api/" + id + "/envelope/", "{\"dsn\":\"http://" + key + ":pw@h/1\"}\n{\"type\":\"session\"}\n{}\n", nil},
		{"store not json", "POST", storePath, `nope`, nil},
		{"envelope bad header", "POST", envelopePath, "nope\n", nil},
		{"envelope bad item", "POST", envelopePath, "{}\nnope\n", nil},
		{"envelope truncated", "POST", envelopePath, "{}\n{\"type\":\"event\",\"length\":99}\n{}", nil},
		{"envelope bad event", "POST", envelopePath, "{}\n{\"type\":\"event\"}\nnope\n", nil},
		{"envelope empty", "POST", envelopePath, "", nil},
		{"encoding br", "POST", storePath, `{}`, []string{"Content-Encoding", "br"}},
		{"encoding list", "POST", storePath, `{"event_id":"00000000000000000000000000000031",` + stamp + `"message":"identity, gzip"}`, []string{"Content-Encoding", " , gzip"}},
		{"options", "OPTIONS", "/api/" + id + "/envelope/", "", []string{"Access-Control-Request-Headers", "x-sentry-auth"}},
		{"options plain", "OPTIONS", "/api/" + id + "/store", "", nil},
		{"security", "POST", "/api/" + id + "/security/", `{}`, nil},
		{"duplicate", "POST", storePath, events[0], nil},
		{"deep json", "POST", storePath, strings.Repeat("[", 200) + strings.Repeat("]", 200), nil},
		{"number out of range", "POST", storePath, `{"extra":{"n":1e999}}`, nil},
		{"invalid utf8", "POST", storePath, "{\"message\":\"\xff\"}", nil},
	} {
		out["probe "+p.name] = raw(p.method, p.path, p.body, p.headers...)
	}

	uuid := regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	clock := regexp.MustCompile(`"(receivedMs|lastReceivedMs|startedMs|lastMs|timestampMs|durationMs)":\d+`)
	cursor := regexp.MustCompile(`"nextCursor":"[A-Za-z0-9_-]+"`)
	today := regexp.MustCompile(`"20\d\d-\d\d-\d\dT\d\d:\d\d:\d\d\.\d\d\dZ"`)
	// A second app keeps the default filters and checks origins.
	second := owner.Post("/api/error-apps", map[string]any{"name": "Diff App", "platform": "weird/Platform name!", "project_id": owner.Project}).Expect(200)
	id2, key2 := second.Str("id"), second.Str("publicKey")
	store2 := "/api/" + id2 + "/store/?sentry_key=" + key2
	filtered := []string{
		`{"event_id":"00000000000000000000000000000040",` + stamp + `"message":"crawler","request":{"headers":{"USER-AGENT":"Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)"}}}`,
		`{"event_id":"00000000000000000000000000000041",` + stamp + `"message":"crawler pairs","request":{"headers":[["x"],["User-Agent","bingbot/2.0"]]}}`,
		`{"event_id":"00000000000000000000000000000042",` + stamp + `"exception":{"values":[{"type":"TypeError","value":"x","stacktrace":{"frames":[{"filename":"a.js"},{"abs_path":"moz-extension://abc/content.js","filename":"content.js"}]}}]}}`,
		`{"event_id":"00000000000000000000000000000043",` + stamp + `"message":"prefix top.GLOBALS suffix"}`,
		`{"event_id":"00000000000000000000000000000044",` + stamp + `"message":"kept: local url, filter is off","request":{"url":"http://LOCALHOST:3000/x"},"user":{"ip_address":"::1"}}`,
		`{"event_id":"00000000000000000000000000000045",` + stamp + `"message":"kept: old browser, filter is off","request":{"headers":{"User-Agent":"Mozilla/4.0 (compatible; MSIE 8.0; Windows NT 6.1)"}}}`,
		`{"event_id":"00000000000000000000000000000001",` + stamp + `"message":"same id as the first app"}`,
	}
	for index, event := range filtered {
		out[fmt.Sprintf("filters default %02d", index)] = raw("POST", store2, event)
	}
	out["filters default resend"] = raw("POST", store2, filtered[6])
	protection := func(body string) string {
		return raw("PUT", "/api/error-apps/"+id2+"/protection", body, "Content-Type", "application/json", "Cookie", owner.Cookie, "x-owlee-workspace", owner.Workspace)
	}
	appView := regexp.MustCompile(`"(publicKey|dsn|createdAt|resetsAt|lastEventAt|at)":"[^"]*"`)
	view := func(answer string) string {
		return uuid.ReplaceAllString(appView.ReplaceAllString(answer, `"$1":"X"`), "UUID")
	}
	out["protection all filters"] = view(protection(`{"allowedDomains":["https://Shop.Example.com:8443/path?q#f","shop.example.com","  ","EXAMPLE.org."],"inboundFilters":["legacy_browsers","localhost","web_crawlers","localhost"],"spikeProtection":true}`))
	for index, body := range []string{
		`{"allowedDomains":["a b"],"inboundFilters":[],"spikeProtection":true}`,
		`{"allowedDomains":["http://"],"inboundFilters":[],"spikeProtection":true}`,
		`{"allowedDomains":[],"inboundFilters":["nope"],"spikeProtection":true}`,
		`{"allowedDomains":[],"inboundFilters":[]}`,
		`{"allowedDomains":"x","inboundFilters":[],"spikeProtection":true}`,
		`not json`,
	} {
		out[fmt.Sprintf("protection refused %d", index)] = protection(body)
	}
	for index, event := range []string{
		`{"event_id":"00000000000000000000000000000050",` + stamp + `"message":"local","request":{"url":"http://127.0.0.1/x"}}`,
		`{"event_id":"00000000000000000000000000000051",` + stamp + `"message":"local ip","user":{"ip_address":"127.0.0.1"}}`,
		`{"event_id":"00000000000000000000000000000052",` + stamp + `"message":"old","request":{"headers":{"User-Agent":"Mozilla/5.0 (Windows NT 10.0) AppleWebKit/537.36 Chrome/79.0.3945.88 Safari/537.36"}}}`,
		`{"event_id":"00000000000000000000000000000053",` + stamp + `"message":"current","request":{"headers":{"User-Agent":"Mozilla/5.0 (Windows NT 10.0; rv:128.0) Gecko/20100101 Firefox/128.0"}}}`,
	} {
		out[fmt.Sprintf("filters all %02d", index)] = raw("POST", store2, event)
	}
	origin := func(n int, headers ...string) string {
		return raw("POST", store2, fmt.Sprintf(`{"event_id":"000000000000000000000000000000%02x",`+stamp+`"message":"origin %d"}`, 0x60+n, n), headers...)
	}
	out["origin evil"] = origin(0, "Origin", "https://evil.test")
	out["origin referer evil"] = origin(1, "Referer", "https://sub.evil.test/page")
	out["origin subdomain"] = origin(2, "Origin", "https://a.b.Shop.Example.com:444")
	out["origin org"] = origin(3, "Referer", "https://example.org/x?y")
	out["origin none"] = origin(4)
	out["origin localhost"] = origin(5, "Origin", "http://localhost:3000")
	out["origin junk"] = origin(6, "Origin", "null")
	out["origin ipv6"] = origin(7, "Origin", "http://[::1]:3000")
	session := func(method, path, body string) string {
		return raw(method, path, body, "Content-Type", "application/json", "Cookie", owner.Cookie, "x-owlee-workspace", owner.Workspace)
	}
	out["app view"] = view(session("GET", "/api/error-apps/"+id2, ""))
	out["app list"] = view(session("GET", "/api/error-apps", ""))
	for _, call := range [][4]string{
		{"quota low", "PUT", "/api/error-apps/" + id2 + "/quota", `{"daily_quota":0}`},
		{"quota float", "PUT", "/api/error-apps/" + id2 + "/quota", `{"daily_quota":1.5}`},
		{"quota set", "PUT", "/api/error-apps/" + id2 + "/quota", `{"daily_quota":48}`},
		{"quota unknown app", "PUT", "/api/error-apps/999/quota", `{"daily_quota":5}`},
		{"replay settings", "PUT", "/api/error-apps/" + id2 + "/replays-settings", `{"enabled":true,"dailyBytes":1,"hourlyLimit":0}`},
		{"replay hourly", "PUT", "/api/error-apps/" + id2 + "/replays-settings", `{"enabled":true,"dailyBytes":1048576,"hourlyLimit":0}`},
		{"app name empty", "POST", "/api/error-apps", `{"name":" ","project_id":"` + owner.Project + `"}`},
		{"app no project", "POST", "/api/error-apps", `{"name":"x"}`},
		{"app bad project", "POST", "/api/error-apps", `{"name":"x","project_id":"nope"}`},
		{"app other project", "POST", "/api/error-apps", `{"name":"x","project_id":"01a212e9-3975-76f5-ad79-3ad14bdfe541"}`},
		{"issue unknown", "GET", "/api/error-issues/nope", ``},
		{"issue bad status", "PATCH", "/api/error-issues/DIFFAPP-1", `{"status":"closed"}`},
		{"issue resolve", "PATCH", "/api/error-issues/DIFFAPP-1", `{"status":"resolved"}`},
		{"bulk", "POST", "/api/error-issues/bulk", `{"ids":["DIFFAPP-1","DIFFAPP-2","nope","DIFFAPP-2"],"status":"ignored"}`},
		{"bulk bad", "POST", "/api/error-issues/bulk", `{"ids":["DIFFAPP-1"],"status":""}`},
		{"feed bad status", "GET", "/api/error-issues?status=open", ``},
		{"feed bad limit", "GET", "/api/error-issues?limit=x", ``},
		{"feed bad cursor", "GET", "/api/error-issues?cursor=x", ``},
		{"feed bad project", "GET", "/api/error-issues?project=x", ``},
		{"feed counts", "GET", "/api/error-issues?limit=1&status=ignored&sort=users&order=asc&q=formatted", ``}, // q: DIFFAPP-1 and -2 tie on users, and the id breaks the tie at random
		{"events unknown", "GET", "/api/error-events/nope", ``},
		{"neighbors", "GET", "/api/error-issues/DIFFAPP-33/events/0000000000000000000000000000001f/neighbors?range=30d", ``},
		{"neighbors foreign", "GET", "/api/error-issues/DIFFAPP-33/events/00000000000000000000000000000001/neighbors", ``},
		{"replays bad filter", "GET", "/api/error-replays?app_id=" + id + "&hasErrors=1", ``},
		{"replay unknown", "GET", "/api/error-apps/" + id + "/replays/nope", ``},
		{"segment unknown", "GET", "/api/error-apps/" + id + "/replays/" + replayID + "/segments/x", ``},
		{"privacy blank", "GET", "/api/privacy/errors?user=", ``},
		{"privacy delete", "DELETE", "/api/privacy/errors?user=7", ``},
		{"no session", "GET", "/api/error-apps", ``},
	} {
		name := call[0]
		answer := session(call[1], call[2], call[3])
		if name == "no session" {
			answer = raw(call[1], call[2], call[3])
		}
		out["call "+name] = cursor.ReplaceAllString(today.ReplaceAllString(uuid.ReplaceAllString(view(answer), "UUID"), `"NOW"`), `"nextCursor":"CURSOR"`)
	}
	out["delete replay"] = session("DELETE", "/api/error-apps/"+id+"/replays/"+replayID, "")
	out["delete app"] = session("DELETE", "/api/error-apps/"+id2, "")
	out["deleted app ingest"] = raw("POST", store2, `{}`)

	// A row from before the privacy migration is rewritten at boot.
	legacy := `{"event_id":"00000000000000000000000000000003","message":"legacy \u2028 row","user":{"email":"Old@Example.com","ip_address":"198.51.100.4"},"request":{"cookies":{"a":"b"},"data":{"password":"p","n":1.50,"big":1e30}},"timestamp":1700000000.5}`
	s.Exec("UPDATE events SET user_key = NULL, payload = $1 WHERE id = '00000000000000000000000000000003'", legacy)
	s.Exec("UPDATE events SET user_key = NULL, payload = 'not json' WHERE id = '00000000000000000000000000000004'")
	s.Exec("DELETE FROM event_users WHERE event_id IN ('00000000000000000000000000000003', '00000000000000000000000000000004')")
	s.Stop()
	s.Restart()

	db := s.DB()
	dump := func(name, query string) {
		rows, err := db.Query(query)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		columns, _ := rows.Columns()
		var lines []string
		for rows.Next() {
			values := make([]any, len(columns))
			pointers := make([]any, len(columns))
			for i := range values {
				pointers[i] = &values[i]
			}
			rows.Scan(pointers...)
			var cells []string
			for i, value := range values {
				if data, ok := value.([]byte); ok {
					value = string(data)
				}
				cells = append(cells, fmt.Sprintf("%s=%v", columns[i], value))
			}
			lines = append(lines, strings.Join(cells, " | "))
		}
		sort.Strings(lines)
		for index, line := range lines {
			out[fmt.Sprintf("%s row %03d", name, index)] = line
		}
		out[name+" count"] = fmt.Sprint(len(lines))
	}
	fixed := "(SELECT id FROM events WHERE app_id = '1' AND (id LIKE '000000000000000000000000000000%' OR id = '9ec79c33ec9942ab8353589fcb2e04dc'))"
	dump("events", "SELECT id, timestamp, level, title, environment, release, user_key, replay_id, trace_id, payload FROM events WHERE id IN "+fixed)
	dump("loose events", "SELECT level, title, environment, user_key, payload FROM events WHERE app_id = '1' AND id NOT IN "+fixed)
	dump("event users", "SELECT user_hash, event_id FROM event_users WHERE event_id IN "+fixed)
	dump("issues", "SELECT fingerprint, title, culprit, status, level, platform, environment, release, event_count, short_id, unhandled, stored_count FROM issues")
	dump("issue times", "SELECT fingerprint, first_seen, last_seen FROM issues WHERE id IN (SELECT issue_id FROM events WHERE id IN "+fixed+") AND id NOT IN (SELECT issue_id FROM events WHERE id NOT IN "+fixed+")")
	dump("apps", "SELECT id, name, slug, platform, next_issue, daily_quota, allowed_domains, inbound_filters, spike_protection, replays_enabled FROM error_apps")
	dump("replays", "SELECT app_id, replay_id, replay_type, has_start, started_ms - received_ms AS started, last_ms - received_ms AS last, segment_count, bytes, first_url, url_count, release, environment, browser, os, user_label FROM replays")
	hexData := "hex(data)"
	if s.Postgres() {
		hexData = "upper(encode(data, 'hex'))"
	}
	dump("replay segments", "SELECT segment_id, encoding, "+hexData+" AS data FROM replay_segments")
	dump("replay urls", "SELECT url FROM replay_urls")
	dump("replay users", "SELECT user_hash FROM replay_users")
	dump("usage", "SELECT kind, subject_id, count FROM ingest_usage WHERE kind = 'error'")

	api := func(name, path string) {
		body := cursor.ReplaceAllString(owner.Get(path).Text(), `"nextCursor":"CURSOR"`)
		out["api "+name] = today.ReplaceAllStringFunc(clock.ReplaceAllString(uuid.ReplaceAllString(body, "UUID"), `"$1":0`), func(found string) string {
			if strings.HasPrefix(found, `"2023-`) {
				return found
			}
			return `"NOW"`
		})
	}
	for index := range events {
		eventID := fmt.Sprintf("%032x", index+1)
		if index == 30 {
			eventID = "9ec79c33ec9942ab8353589fcb2e04dc"
		} else if index > 30 {
			eventID = fmt.Sprintf("%032x", index)
		}
		if index == 3 {
			// Its payload is replaced below by text that is not JSON, so the id it reads back is random.
			continue
		}
		api("event "+eventID, "/api/error-events/"+eventID)
	}
	api("replay event", "/api/error-events/00000000000000000000000000000030")
	api("feed by title", "/api/error-issues?sort=title&limit=20")
	api("feed by title desc", "/api/error-issues?sort=title&order=desc&limit=7&status=unresolved&q=disk")
	api("feed by priority", "/api/error-issues?sort=priority&limit=5&environment=prod")
	api("feed search", "/api/error-issues?q=100%25_x")
	api("issue by short id", "/api/error-issues/DIFFAPP-33?range=30d")
	api("issue events", "/api/error-issues/DIFFAPP-33/events?range=30d")
	api("privacy by email", "/api/privacy/errors?user=ADA%40example.com")
	api("privacy by id", "/api/privacy/errors?user=42")
	api("replay list", "/api/error-replays?app_id="+id+"&url=CART")
	api("replay detail", "/api/error-apps/"+id+"/replays/"+replayID)
	out["replay segment bytes 0"] = raw("GET", "/api/error-apps/"+id+"/replays/"+replayID+"/segments/0", "", "Cookie", owner.Cookie, "x-owlee-workspace", owner.Workspace)
	out["replay segment bytes 1"] = raw("GET", "/api/error-apps/"+id+"/replays/"+replayID+"/segments/1", "", "Cookie", owner.Cookie, "x-owlee-workspace", owner.Workspace)
	return out
}

func TestGoMatchesRust(t *testing.T) {
	rustBin, goBin := os.Getenv("OWLEE_RUST_BIN"), os.Getenv("OWLEE_GO_BIN")
	if rustBin == "" || goBin == "" {
		t.Skip("set OWLEE_RUST_BIN and OWLEE_GO_BIN to compare the two binaries")
	}
	rust := snapshot(t, rustBin)
	golang := snapshot(t, goBin)
	var names []string
	for name := range rust {
		names = append(names, name)
	}
	for name := range golang {
		if _, ok := rust[name]; !ok {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	different := 0
	for _, name := range names {
		if rust[name] != golang[name] {
			different++
			t.Errorf("%s\n  rust: %s\n  go:   %s", name, clip(rust[name], golang[name]), clip(golang[name], rust[name]))
		}
	}
	t.Logf("%d outputs compared, %d differ", len(names), different)
}

// clip shows the text around the first byte where the two differ.
func clip(text, other string) string {
	at := 0
	for at < len(text) && at < len(other) && text[at] == other[at] {
		at++
	}
	from, to := max(at-80, 0), min(at+200, len(text))
	return fmt.Sprintf("[at %d of %d] …%q…", at, len(text), text[from:to])
}
