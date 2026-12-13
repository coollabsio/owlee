package insights

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// reservedSlugs holds the paths of the web app and the first segment of every
// route registered with Routes.Root (decide, go, otlp; data.js is no slug),
// which the router answers before a link on a custom host.
var reservedSlugs = [...]string{"api", "assets", "decide", "go", "health", "images", "links", "login", "otlp", "public"}

func reserved(slug string) bool {
	for _, name := range reservedSlugs {
		if name == slug {
			return true
		}
	}
	return false
}

// The clean functions return the value, or the message of a 422 field error.

func cleanName(value string) (string, string) {
	value = strings.TrimSpace(value)
	if value == "" || utf8.RuneCountInString(value) > 80 {
		return "", "Use 1 to 80 characters."
	}
	return value, ""
}

func cleanSlug(value string) (string, string) {
	value = strings.ToLower(strings.Trim(strings.TrimSpace(value), "/"))
	valid := value != "" && len(value) <= 120
	for _, c := range value {
		if !(isASCIIAlphanumeric(c) || c == '-' || c == '_' || c == '/') {
			valid = false
			break
		}
	}
	if !valid {
		return "", "Use letters, numbers, dashes, and slashes."
	}
	return value, ""
}

func cleanPublicSlug(value string) (string, string) {
	value, message := cleanSlug(value)
	switch {
	case message != "":
		return "", message
	case strings.Contains(value, "/"):
		return "", "The public slug is a single path segment."
	case reserved(value):
		return "", "That slug is reserved."
	}
	return value, ""
}

// cleanLinkSlug allows several segments. The first one must not be a path
// this server answers itself.
func cleanLinkSlug(value string) (string, string) {
	value, message := cleanSlug(value)
	if message != "" {
		return "", message
	}
	first, _, _ := strings.Cut(value, "/")
	if reserved(first) {
		return "", "That slug is reserved."
	}
	return value, ""
}

func cleanDestination(value string) (string, string) {
	value = strings.TrimSpace(value)
	if !(strings.HasPrefix(value, "https://") || strings.HasPrefix(value, "http://")) || len(value) > 2000 {
		return "", "Destination must be an http or https URL."
	}
	if strings.ContainsAny(value, "\n\r") {
		return "", "Destination cannot contain a line break."
	}
	// The destination becomes a Location header and a link in the dashboard.
	if strings.ContainsFunc(value, unicode.IsControl) {
		return "", "Destination cannot contain a control character."
	}
	return value, ""
}

func cleanColor(value string) (string, string) {
	value = strings.TrimSpace(value)
	valid := len(value) == 7 && value[0] == '#'
	for i := 1; valid && i < len(value); i++ {
		valid = isHex(value[i])
	}
	if !valid {
		return "", "Use a #rrggbb color."
	}
	return strings.ToLower(value), ""
}

func slugify(value string) string {
	var out strings.Builder
	for _, c := range strings.ToLower(strings.TrimSpace(value)) {
		if isASCIIAlphanumeric(c) {
			out.WriteRune(c)
		} else if out.Len() > 0 && !strings.HasSuffix(out.String(), "-") {
			out.WriteByte('-')
		}
	}
	slug := clip(strings.Trim(out.String(), "-"), 60)
	if slug == "" {
		return "site"
	}
	return slug
}

func isASCIIAlphanumeric(c rune) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z'
}

func isHex(b byte) bool {
	return '0' <= b && b <= '9' || 'a' <= b && b <= 'f' || 'A' <= b && b <= 'F'
}

// clip keeps the first max characters.
func clip(value string, max int) string {
	count := 0
	for index := range value {
		if count == max {
			return value[:index]
		}
		count++
	}
	return value
}
