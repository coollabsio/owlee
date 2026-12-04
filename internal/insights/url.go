package insights

import (
	"strings"
	"unicode/utf8"
)

// pageURL is a page URL split the way Umami does: path (with hash), query string, UTM parameters.
type pageURL struct {
	path  string
	query *string
	utm   [5]*string
}

var utmKeys = [5]string{"utm_source", "utm_medium", "utm_campaign", "utm_content", "utm_term"}

func parsePage(raw string) (pageURL, bool) {
	raw = strings.TrimSpace(raw)
	rest := raw
	if _, after, ok := strings.Cut(raw, "://"); ok {
		rest = "/"
		if index := strings.IndexByte(after, '/'); index >= 0 {
			rest = after[index:]
		}
	}
	if !strings.HasPrefix(rest, "/") {
		return pageURL{}, false
	}
	rest, hash, hasHash := strings.Cut(rest, "#")
	pathPart, rawQuery, hasQuery := strings.Cut(rest, "?")
	path := percentDecode(pathPart)
	if hasHash && hash != "" {
		path += "#" + percentDecode(hash)
	}
	var page pageURL
	if hasQuery && rawQuery != "" {
		query := clip(rawQuery, 500)
		page.query = &query
	}
	queryText := ""
	if page.query != nil {
		queryText = *page.query
	}
	for pair := range strings.SplitSeq(queryText, "&") {
		key, value, _ := strings.Cut(pair, "=")
		for index, name := range utmKeys {
			if name != key {
				continue
			}
			decoded := percentDecode(strings.ReplaceAll(value, "+", " "))
			if decoded != "" {
				clipped := clip(decoded, 255)
				page.utm[index] = &clipped
			}
			break
		}
	}
	page.path = clip(path, 500)
	return page, true
}

func percentDecode(value string) string {
	out := make([]byte, 0, len(value))
	for index := 0; index < len(value); {
		if value[index] == '%' && index+3 <= len(value) {
			if decoded, ok := hexByte(value[index+1], value[index+2]); ok {
				out = append(out, decoded)
				index += 3
				continue
			}
		}
		out = append(out, value[index])
		index++
	}
	return lossyUTF8(out)
}

// hexByte parses two characters as u8::from_str_radix(_, 16) does, which
// also takes a leading `+`.
func hexByte(high, low byte) (byte, bool) {
	if !isHex(low) {
		return 0, false
	}
	if high == '+' {
		return hexValue(low), true
	}
	if !isHex(high) {
		return 0, false
	}
	return hexValue(high)<<4 | hexValue(low), true
}

func hexValue(b byte) byte {
	switch {
	case b >= 'a':
		return b - 'a' + 10
	case b >= 'A':
		return b - 'A' + 10
	}
	return b - '0'
}

// lossyUTF8 is String::from_utf8_lossy: each maximal invalid subsequence
// becomes one U+FFFD.
func lossyUTF8(data []byte) string {
	if utf8.Valid(data) {
		return string(data)
	}
	var out strings.Builder
	for index := 0; index < len(data); {
		r, size := utf8.DecodeRune(data[index:])
		if r != utf8.RuneError || size > 1 {
			out.Write(data[index : index+size])
			index += size
			continue
		}
		out.WriteRune(utf8.RuneError)
		index += invalidPrefix(data[index:])
	}
	return out.String()
}

// invalidPrefix is the length of the maximal prefix of a UTF-8 sequence that
// data starts with, at least 1.
func invalidPrefix(data []byte) int {
	first := data[0]
	var need int
	low, high := byte(0x80), byte(0xBF)
	switch {
	case first >= 0xC2 && first <= 0xDF:
		need = 1
	case first == 0xE0:
		need, low = 2, 0xA0
	case first >= 0xE1 && first <= 0xEC, first == 0xEE, first == 0xEF:
		need = 2
	case first == 0xED:
		need, high = 2, 0x9F
	case first == 0xF0:
		need, low = 3, 0x90
	case first >= 0xF1 && first <= 0xF3:
		need = 3
	case first == 0xF4:
		need, high = 3, 0x8F
	default:
		return 1
	}
	length := 1
	for i := 1; i <= need && i < len(data); i++ {
		if data[i] < low || data[i] > high {
			break
		}
		low, high = 0x80, 0xBF
		length++
	}
	return length
}

// referrerDomain is the lowercase host without scheme, port, or a leading `www.`.
func referrerDomain(value string) (string, bool) {
	_, rest, ok := strings.Cut(value, "://")
	if !ok {
		return "", false
	}
	host, _, _ := strings.Cut(rest, "/")
	host, _, _ = strings.Cut(host, ":")
	host = strings.ToLower(host)
	host = strings.TrimPrefix(host, "www.")
	if host == "" || len(host) > 253 {
		return "", false
	}
	return host, true
}

// sameSite: host is the site's domain or one of its subdomains.
func sameSite(host, domain string) bool {
	if host == domain {
		return true
	}
	prefix, ok := strings.CutSuffix(host, domain)
	return ok && strings.HasSuffix(prefix, ".")
}
