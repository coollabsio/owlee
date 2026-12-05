package insights

import (
	_ "embed"
	"regexp"
	"strings"
	"sync"

	"github.com/coollabsio/owlee/internal/accounts"
)

// The default bot patterns of isbot 0.1.3 (MIT, Bryan Morgan).
//
//go:embed bot_patterns.txt
var botPatterns string

var botRegexp = sync.OnceValue(func() *regexp.Regexp {
	var lines []string
	for line := range strings.Lines(strings.ToLower(botPatterns)) {
		line = strings.TrimRight(line, "\r\n")
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	return regexp.MustCompile(strings.Join(lines, "|"))
})

func isBot(userAgent string) bool {
	return botRegexp().MatchString(asciiLower(userAgent))
}

// asciiLower lowercases A-Z only and leaves every other byte as it is.
func asciiLower(value string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, value)
}

// originAllowed refuses a request with neither Origin nor Referer, as analytics needs a page.
func originAllowed(origin, referer *string, allowed []string, allowLocalhost bool) bool {
	host, ok := RequestHost(origin, referer)
	return ok && HostAllowed(host, allowed, allowLocalhost)
}

// RequestHost is the host of Origin, else of Referer. (request_host)
func RequestHost(origin, referer *string) (string, bool) {
	if origin != nil {
		if host, ok := hostOf(*origin); ok {
			return host, true
		}
	}
	if referer != nil {
		return hostOf(*referer)
	}
	return "", false
}

// HostAllowed: an entry allows its own host and every subdomain of it.
// (host_allowed)
func HostAllowed(host string, allowed []string, allowLocalhost bool) bool {
	if allowLocalhost && IsLocalHost(host) {
		return true
	}
	for _, domain := range allowed {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}
	return false
}

func hostOf(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", false
	}
	if _, rest, ok := strings.Cut(value, "://"); ok {
		value = rest
	}
	hostport := value
	if index := strings.IndexAny(value, "/?#"); index >= 0 {
		hostport = value[:index]
	}
	if host, ok := strings.CutPrefix(hostport, "["); ok {
		host, _, _ = strings.Cut(host, "]")
		return asciiLower(host), true
	}
	host, err := accounts.CleanHost(hostport)
	return host, err == ""
}
