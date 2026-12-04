package errortrack

import (
	"fmt"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/internal/platform"
)

func withUserAgent(t *testing.T, agent string) *normalizedEvent {
	return normalizeEvent(map[string]any{
		"message": "boom",
		"request": map[string]any{"url": "https://shop.example.com/", "headers": map[string]any{"User-Agent": agent}},
	})
}

func TestFilterListRoundTripsAndSkipsUnknownIDs(t *testing.T) {
	filters := parseFilterList("web_crawlers, gone,browser_extensions")
	equal(t, filterList(filters), "browser_extensions,web_crawlers")
	equal(t, len(parseFilterList("")), 0)
	filter, known := filterFromID("localhost")
	equal(t, filter, filterLocalhost)
	equal(t, known, true)
	_, known = filterFromID("nope")
	equal(t, known, false)
}

func TestBrowserExtensionFilter(t *testing.T) {
	frame := normalizeEvent(mustValue(t, `{"exception": {"values": [{"type": "TypeError", "value": "x is undefined",
		"stacktrace": {"frames": [
			{"filename": "https://shop.example.com/app.js"},
			{"abs_path": "chrome-extension://abcdef/content.js"}
		]}}]}}`))
	equal(t, filterBrowserExtensions.matches(frame), true)
	appFrame := normalizeEvent(mustValue(t, `{"exception": {"values": [{"type": "TypeError", "value": "x is undefined",
		"stacktrace": {"frames": [
			{"abs_path": "chrome-extension://abcdef/content.js"},
			{"filename": "https://shop.example.com/app.js"}
		]}}]}}`))
	equal(t, filterBrowserExtensions.matches(appFrame), false)
	known := normalizeEvent(mustValue(t, `{"exception": {"values": [{"type": "ReferenceError", "value": "jigsaw is not defined"}]}}`))
	equal(t, filterBrowserExtensions.matches(known), true)
	message := normalizeEvent(mustValue(t, `{"message": "Can't find variable: ZiteReader"}`))
	equal(t, filterBrowserExtensions.matches(message), true)
	equal(t, filterBrowserExtensions.matches(withUserAgent(t, "Mozilla/5.0")), false)
}

func TestWebCrawlerFilter(t *testing.T) {
	equal(t, filterWebCrawlers.matches(withUserAgent(t, "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)")), true)
	equal(t, filterWebCrawlers.matches(withUserAgent(t,
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 14_5) AppleWebKit/537.36 Chrome/128.0.0.0 Safari/537.36")), false)
	pairs := normalizeEvent(mustValue(t, `{"request": {"headers": [["accept", "*/*"], ["user-agent", "Googlebot/2.1"]]}}`))
	equal(t, filterWebCrawlers.matches(pairs), true)
	equal(t, filterWebCrawlers.matches(normalizeEvent(mustValue(t, `{"message": "from curl"}`))), false)
}

func TestLocalhostFilter(t *testing.T) {
	equal(t, filterLocalhost.matches(normalizeEvent(mustValue(t, `{"request": {"url": "http://localhost:3000/cart"}}`))), true)
	equal(t, filterLocalhost.matches(normalizeEvent(mustValue(t, `{"user": {"ip_address": "::1"}}`))), true)
	equal(t, filterLocalhost.matches(normalizeEvent(mustValue(t,
		`{"request": {"url": "https://shop.example.com/"}, "user": {"ip_address": "203.0.113.9"}}`))), false)
}

func TestLegacyBrowserFilter(t *testing.T) {
	for _, old := range []string{
		"Mozilla/5.0 (Windows NT 6.1; Trident/7.0; rv:11.0) like Gecko",
		"Mozilla/4.0 (compatible; MSIE 8.0; Windows NT 6.1)",
		"Opera/9.80 (Windows NT 6.1) Presto/2.12.388 Version/12.16",
		"Mozilla/5.0 (Windows NT 10.0) AppleWebKit/537.36 Chrome/70.0.3538.102 Safari/537.36 Edge/18.19582",
		"Mozilla/5.0 (Windows NT 10.0) AppleWebKit/537.36 Chrome/79.0.3945.88 Safari/537.36",
		"Mozilla/5.0 (Windows NT 10.0; rv:77.0) Gecko/20100101 Firefox/77.0",
		"Mozilla/5.0 (Macintosh) AppleWebKit/605.1.15 Version/13.1.2 Safari/605.1.15",
	} {
		if !filterLegacyBrowsers.matches(withUserAgent(t, old)) {
			t.Fatalf("not legacy: %s", old)
		}
	}
	for _, current := range []string{
		"Mozilla/5.0 (Windows NT 10.0) AppleWebKit/537.36 Chrome/128.0.0.0 Safari/537.36 Edg/128.0.0.0",
		"Mozilla/5.0 (Windows NT 10.0; rv:128.0) Gecko/20100101 Firefox/128.0",
		"Mozilla/5.0 (Macintosh) AppleWebKit/605.1.15 Version/17.4 Safari/605.1.15",
		"Mozilla/5.0 (Linux; Android 14) AppleWebKit/537.36 Version/4.0 Chrome/128.0.0.0 Mobile Safari/537.36",
	} {
		if filterLegacyBrowsers.matches(withUserAgent(t, current)) {
			t.Fatalf("legacy: %s", current)
		}
	}
}

func TestClientTimesAreClampedToTheReceiveWindow(t *testing.T) {
	received := int64(1_800_000_000_000)
	ms := func(value int64) *int64 { return &value }
	equal(t, clampMs(ms(4_102_444_800_000), received), received+clampAfterMs)
	equal(t, clampMs(ms(0), received), received-clampBeforeMs)
	equal(t, clampMs(ms(received-1000), received), received-1000)
	equal(t, clampMs(nil, received), received)
	equal(t, hourStart(received+3_599_999), 1_800_000_000-1_800_000_000%3600)
	equal(t, dayStart(-1), -86_400)
}

func TestReplayURLsAreScrubbedDeduplicatedAndCapped(t *testing.T) {
	urls := []string{
		"https://shop.example/cart?token=abc&page=2",
		"https://shop.example/cart?token=xyz&page=2",
	}
	for index := range 200 {
		urls = append(urls, fmt.Sprintf("https://shop.example/%d", index))
	}
	cleaned := cleanURLs(urls)
	equal(t, cleaned[0], "https://shop.example/cart?token=[Filtered]&page=2")
	equal(t, cleaned[1], "https://shop.example/0")
	equal(t, len(cleaned), 99)
	equal(t, len([]rune(cleanURLs([]string{strings.Repeat("é", 3000)})[0])), maxURLChars)
}

func TestTheUserHashMatchesTheRustServer(t *testing.T) {
	// The values the Rust tests pin for the development key.
	equal(t, hashUserKey(platform.DevelopmentAppKey, "ada@example.com"), "957c08a814973a92f58c6fde7b473f56")
	equal(t, hashUserKey(platform.DevelopmentAppKey, "203.0.113.9"), "3175967edba216098b979bd5862a67fb")
	equal(t, hashUserKey(platform.DevelopmentAppKey, "  Ada@Example.COM "), "957c08a814973a92f58c6fde7b473f56")
	// Rust lowercases a final sigma to `ς` and the dotted capital I to `i̇`.
	equal(t, lowercase("ΌΔΟΣ ΣΑΣ İ"), "όδος σας i̇")
	hashes := identityHashes(platform.DevelopmentAppKey,
		map[string]any{"id": " 9 ", "email": "{{auto}}", "username": "9", "ip_address": ""}, "id", "email", "username", "ip_address")
	equal(t, len(hashes), 1)
}

func TestSentryKeysAreReadAsTheRustServerReadsThem(t *testing.T) {
	for header, key := range map[string]string{
		"Sentry sentry_key=abc, sentry_version=7":    "abc",
		"Sentry sentry_version=7,sentry_key=\"abc\"": "abc",
		"sentry_key: abc ":                           "abc",
		"SentrySentry sentry_key=abc":                "abc",
		"sentry sentry_key=abc":                      "",
		"Sentry sentry_key=, sentry_key=def":         "def",
		"Bearer abc":                                 "",
	} {
		equal(t, sentryKeyFromHeader(header), key)
	}
	for dsn, key := range map[string]string{
		"https://abc@owlee.example/1":      "abc",
		"https://abc:secret@owlee.example": "abc",
		"https://a%62c@owlee.example/1":    "abc",
		"https://ab%63@owlee.example/1":    "abc",
		"https://ab%6@owlee.example/1":     "ab%6",
		"https://a%+fc@owlee.example/1":    "a\x0fc",
		"https://%ff@owlee.example/1":      "%ff",
		"https://@owlee.example/1":         "",
		"abc@owlee.example/1":              "",
	} {
		equal(t, publicKeyFromDSN(dsn), key)
	}
	resolved := func(header, query, dsn string) string {
		key, err := resolveKey(header, query, dsn)
		if err != nil {
			return err.Error()
		}
		return key
	}
	equal(t, resolved("a", "a", "a"), "a")
	equal(t, resolved("", "", "d"), "d")
	equal(t, resolved("", "q", ""), "q")
	equal(t, resolved("a", "b", ""), "sentry public key mismatch")
	equal(t, resolved("a", "", "d"), "dsn public key does not match sentry auth")
	equal(t, resolved("", "", ""), "missing sentry public key")
}

func TestSlugsPrefixesAndDSN(t *testing.T) {
	for name, slug := range map[string]string{
		"Checkout":       "checkout",
		"  My  -_ App! ": "my-app",
		"Ünïcödé":        "ncd",
		"---":            "app",
		"a_b":            "a-b",
	} {
		equal(t, slugify(name), slug)
	}
	equal(t, shortPrefix("my-app-2"), "MYAPP2")
	equal(t, shortPrefix("a-very-long-slug-with-many-parts"), "AVERYLONGSLUGWIT")
	equal(t, shortPrefix("---"), "ISSUE")
	equal(t, buildDSN("https://owlee.example/base/", "key", "7"), "https://key@owlee.example/base/7")
	equal(t, buildDSN("owlee.example", "key", "7"), "http://key@owlee.example/7")
	equal(t, statement(`a = ? AND b LIKE ? ESCAPE '\' AND c = '?' AND d = ?`), `a = $1 AND b LIKE $2 ESCAPE '\' AND c = '?' AND d = $3`)
	equal(t, likePattern(" 50%_Off\\ "), `%50\%\_off\\%`)
}
