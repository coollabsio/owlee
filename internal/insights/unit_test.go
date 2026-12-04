package insights

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/internal/platform"
)

func TestDayIsUTCMidnight(t *testing.T) {
	if got := day(86_400 + 10); got != 86_400 {
		t.Fatalf("day(86410) = %d", got)
	}
	if got := day(-10); got != -86_400 {
		t.Fatalf("day(-10) = %d", got)
	}
}

func TestSessionIDRotatesByMonthAndHidesTheAddress(t *testing.T) {
	left := sessionID("secret", "site", "203.0.113.4", "Mozilla", 1_700_000_000)
	if left != sessionID("secret", "site", "203.0.113.4", "Mozilla", 1_700_000_000) {
		t.Fatal("not deterministic")
	}
	if strings.Contains(left, "203.0.113.4") {
		t.Fatal("contains the address")
	}
	if left == sessionID("secret", "site", "203.0.113.5", "Mozilla", 1_700_000_000) {
		t.Fatal("another address gave the same id")
	}
}

// The Rust binary's values for these inputs: SHA-256 of the unpadded month
// ("2023-11", "2026-3") and the little-endian start time.
func TestIdentityBytes(t *testing.T) {
	for _, test := range []struct{ got, want string }{
		{sessionID("secret", "site", "203.0.113.4", "Mozilla", 1_700_000_000), sha32("secret" + "2023-11" + "site" + "203.0.113.4" + "Mozilla")},
		{sessionID("s", "id", "ip", "ua", 1_772_323_200), sha32("s" + "2026-3" + "id" + "ip" + "ua")},
		{visitID("abc", 1), sha32("abc\x01\x00\x00\x00\x00\x00\x00\x00")},
	} {
		if test.got != test.want {
			t.Fatalf("got %s, want %s", test.got, test.want)
		}
	}
}

func TestParsesAPageAndDropsTheSitesOwnReferrer(t *testing.T) {
	page, ok := parsePage("https://coolify.io/docs?utm_source=github#install")
	if !ok || page.path != "/docs#install" || page.utm[0] == nil || *page.utm[0] != "github" {
		t.Fatalf("%+v", page)
	}
	if host, ok := referrerDomain("https://www.Google.com/search"); !ok || host != "google.com" {
		t.Fatalf("referrer %q", host)
	}
	if !sameSite("docs.coolify.io", "coolify.io") || sameSite("coolify.io.evil.test", "coolify.io") {
		t.Fatal("sameSite")
	}
}

func TestDecodesAnEscapeAtTheEndOfThePath(t *testing.T) {
	for raw, want := range map[string]string{"/a%20": "/a ", "/a%2": "/a%2", "/caf%C3%A9": "/café", "/%+41": "/\x041", "/%C3": "/�", "/%E2%82": "/�", "/%C3%C3": "/��"} {
		page, ok := parsePage(raw)
		if !ok || page.path != want {
			t.Fatalf("%s: %q", raw, page.path)
		}
	}
}

func TestLinkSlugsCannotStartWithAServerPath(t *testing.T) {
	for raw, want := range map[string][2]string{
		"api":        {"", "That slug is reserved."},
		"/Login/now": {"", "That slug is reserved."},
		"docs/api":   {"docs/api", ""},
	} {
		value, message := cleanLinkSlug(raw)
		if [2]string{value, message} != want {
			t.Fatalf("%s: %q %q", raw, value, message)
		}
	}
}

func TestHostsMatchSubdomains(t *testing.T) {
	allowed := []string{"example.com"}
	if !HostAllowed("example.com", allowed, false) || !HostAllowed("app.example.com", allowed, false) ||
		HostAllowed("badexample.com", allowed, false) || HostAllowed("localhost", allowed, false) ||
		!HostAllowed("localhost", allowed, true) {
		t.Fatal("hostAllowed")
	}
}

func TestHostComesFromOriginThenReferer(t *testing.T) {
	origin, referer := "https://Shop.Example.com:8443", "http://[::1]:3000/page?x=1"
	if host, ok := RequestHost(&origin, nil); !ok || host != "shop.example.com" {
		t.Fatalf("%q", host)
	}
	if host, ok := RequestHost(nil, &referer); !ok || host != "::1" {
		t.Fatalf("%q", host)
	}
	if _, ok := RequestHost(nil, nil); ok {
		t.Fatal("no headers gave a host")
	}
	if originAllowed(nil, nil, []string{"example.com"}, true) {
		t.Fatal("no headers allowed")
	}
}

func TestPrecisionDropsFinerFields(t *testing.T) {
	headers := http.Header{}
	headers.Set("cf-ipcountry", "nl")
	headers.Set("cf-region", "North Holland")
	headers.Set("cf-ipcity", "Amsterdam")
	fields := func(precision platform.GeoPrecision) [3]string {
		where := locate(nil, headers, 2, "203.0.113.7", precision)
		text := func(value *string) string {
			if value == nil {
				return "<none>"
			}
			return *value
		}
		return [3]string{text(where.country), text(where.region), text(where.city)}
	}
	for precision, want := range map[platform.GeoPrecision][3]string{
		platform.GeoCity:    {"NL", "North Holland", "Amsterdam"},
		platform.GeoRegion:  {"NL", "North Holland", "<none>"},
		platform.GeoCountry: {"NL", "<none>", "<none>"},
		platform.GeoOff:     {"<none>", "<none>", "<none>"},
	} {
		if got := fields(precision); got != want {
			t.Fatalf("%s: %v", precision, got)
		}
	}
	if where := locate(nil, headers, 1, "203.0.113.7", platform.GeoCity); where.country != nil {
		t.Fatal("Cloudflare headers trusted with one proxy hop")
	}
}

// The isbot crate's own fixtures: every bot matches, and a sample of real browsers does not.
func TestBotPatterns(t *testing.T) {
	for file, want := range map[string]bool{"testdata/bots.txt": true, "testdata/browsers.txt": false} {
		handle, err := os.Open(file)
		if err != nil {
			t.Fatal(err)
		}
		scanner := bufio.NewScanner(handle)
		scanner.Buffer(nil, 1<<20)
		for scanner.Scan() {
			if IsBot(scanner.Text()) != want {
				t.Errorf("%s: IsBot(%q) = %v", file, scanner.Text(), !want)
			}
		}
		handle.Close()
	}
	if IsBot("") {
		t.Fatal("empty user agent is a bot")
	}
}

func TestHostOf(t *testing.T) {
	for raw, want := range map[string]string{"": "", "https://A.example.com:1/x": "a.example.com", "example.com.": "example.com", "https://host/": "host", "[::1]": "::1"} {
		got, ok := HostOf(raw)
		if got != want || ok != (want != "") {
			t.Fatalf("%q: %q %v", raw, got, ok)
		}
	}
}

func TestFloatsPrintAsSerde(t *testing.T) {
	for value, want := range map[float64]string{
		1: "1.0", 0.1: "0.1", 100: "100.0", 1e16: "1e+16", 1e15: "1000000000000000.0", 1.5e-7: "1.5e-7",
		0.0001: "0.0001", 1e-5: "0.00001", 1e-6: "1e-6", 1234.5: "1234.5", 1.234e20: "1.234e+20", -2.5: "-2.5", 1800: "1800.0",
	} {
		if got := platform.FormatF64(value); got != want {
			t.Errorf("%v: got %s, want %s", value, got, want)
		}
	}
	for literal, want := range map[string]string{"5": "5", "-5": "-5", "-0": "-0.0", "1.50": "1.5", "1e2": "100.0",
		"18446744073709551615": "18446744073709551615", "18446744073709551616": "1.8446744073709552e+19",
		"-9223372036854775808": "-9223372036854775808", "-9223372036854775809": "-9.223372036854776e+18"} {
		if got, _, err := serdeNumber(literal); err != nil || got != want {
			t.Errorf("%s: got %s %v, want %s", literal, got, err, want)
		}
	}
	if _, _, err := serdeNumber("1e400"); err == nil {
		t.Fatal("1e400 parsed")
	}
}

func TestFlattenAndMetadata(t *testing.T) {
	payload, err := parsePayload([]byte(`{"site":"s","type":"signup","data":{"z":1,"plan":{"name":"pro","seats":2.0},"ok":true,"none":null,"tags":["a","<b>",1.0],"text":" "}}`))
	if err != nil {
		t.Fatal(err)
	}
	two, one := 2.0, 1.0
	want := []dataValue{
		{key: "ok", stringValue: "true", dataType: typeBoolean},
		{key: "plan.name", stringValue: "pro", dataType: typeString},
		{key: "plan.seats", stringValue: "2.0", numberValue: &two, dataType: typeNumber},
		{key: "tags", stringValue: `["a","<b>",1.0]`, dataType: typeArray},
		{key: "text", stringValue: " ", dataType: typeString},
		{key: "z", stringValue: "1", numberValue: &one, dataType: typeNumber},
	}
	if got := flatten(payload.data); !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
	if got := serdeString(payload.data); got != `{"none":null,"ok":true,"plan":{"name":"pro","seats":2.0},"tags":["a","<b>",1.0],"text":"`+" "+`","z":1}` {
		t.Fatalf("%s", got)
	}
}

func TestPayloadIsReadAsSerdeReadsIt(t *testing.T) {
	for body, ok := range map[string]bool{
		`{"site":"s","type":"pageview"}`:                    true,
		`{"site":"s","type":"pageview","url":null,"x":[1]}`: true,
		`{"site":"s"}`:                                              false,
		`{"Site":"s","type":"pageview"}`:                            false,
		`{"site":null,"type":"pageview"}`:                           false,
		`{"site":"s","type":"pageview","site":"t"}`:                 false,
		`{"site":"s","type":"pageview","url":5}`:                    false,
		`{"site":"s","type":"pageview","vitals":{"lcp":"1"}}`:       false,
		`{"site":"s","type":"pageview","vitals":{"lcp":1e2}}`:       true,
		`{"site":"s","type":"pageview","data":{"n":1e400}}`:         false,
		`{"site":"s","type":"pageview"} x`:                          false,
		"{\"site\":\"s\",\"type\":\"pageview\",\"title\":\"\xff\"}": false,
	} {
		if _, err := parsePayload([]byte(body)); (err == nil) != ok {
			t.Errorf("%s: err %v", body, err)
		}
	}
}

func TestBounds(t *testing.T) {
	from, to := int64(100), int64(50)
	got := resolveBounds(&from, &to, 1_000_000)
	if got != (bounds{from: 49, to: 50, firstDay: 0, lastDay: 0}) {
		t.Fatalf("%+v", got)
	}
	got = resolveBounds(nil, nil, 10*86_400)
	if got.from != 10*86_400-30*86_400 || got.to != 10*86_400 || got.lastDay != 9*86_400 {
		t.Fatalf("%+v", got)
	}
}

func TestPercentile(t *testing.T) {
	if percentile(nil, 0.75) != nil {
		t.Fatal("empty")
	}
	if got := *percentile([]float64{1, 2, 3, 4}, 0.75); got != 3 {
		t.Fatalf("%v", got)
	}
}

func TestSlugify(t *testing.T) {
	for raw, want := range map[string]string{"  Docs Site! ": "docs-site", "!!!": "site", "Ünïcode a": "n-code-a"} {
		if got := slugify(raw); got != want {
			t.Fatalf("%q: %q", raw, got)
		}
	}
}

func sha32(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:16])
}

func TestCleanHostLowercasesLikeRust(t *testing.T) {
	const message = "Enter a hostname without a scheme or path."
	for value, want := range map[string][2]string{
		" Shop.Example.COM.:8080 ": {"shop.example.com.", ""},
		"Shop.Example.COM..":       {"shop.example.com", ""},
		"İSTANBUL.example":         {"i̇stanbul.example", ""},
		"https://example.com/":     {"", message},
		":443":                     {"", message},
	} {
		host, problem := CleanHost(value)
		if host != want[0] || problem != want[1] {
			t.Errorf("CleanHost(%q) = %q, %q, want %q, %q", value, host, problem, want[0], want[1])
		}
	}
}
