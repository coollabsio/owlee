// Package scrub removes secrets from text before it is stored: sensitive
// keys, tokens, private keys, card numbers. It imports nothing from Owlee, because errortrack, telemetry, and insights
// all call it.
//
// Values under a sensitive key are replaced. Every other string is searched
// for secrets that do not need a key to be found: bearer and basic
// credentials, JWTs, AWS access key ids, PEM private keys, and payment card
// numbers that pass the Luhn check.
//
// `user.id`, `user.email`, and `user.username` stay. The operator chooses to
// send them through the SDK, and privacy requests find events by them.
package scrub

import (
	"bytes"
	"slices"
	"strings"
)

const filtered = "[Filtered]"

// Matched anywhere in a key after lowercasing and mapping `-` to `_`.
var sensitive = []string{
	"password",
	"passwd",
	"secret",
	"token",
	"api_key",
	"apikey",
	"authorization",
	"cookie",
	"session",
	"csrf",
	"xsrf",
	"credit_card",
	"card_number",
	"private_key",
	"access_key",
	"credential",
	"signature",
}

// Words too short to match inside a key, as `pass` would match `bypass`. They
// match a whole part of the key between `_`, `-` and `.`, as in `db_pass`.
var sensitiveParts = []string{"pass", "pwd", "sig"}

// Parts of a key that hold a sensitive word but no secret, such as
// `gen_ai.usage.input_tokens`. They match only as a whole part.
var countParts = []string{"tokens", "tokenizer"}

// OpenTelemetry keys of a session id, which groups the telemetry of a user
// session and grants nothing. Matched exactly.
var notSecretKeys = []string{"session.id", "session.previous_id"}

// withoutCountParts is the key with each part in countParts left empty, so
// the parts between `_` and `.` around it stay apart.
func withoutCountParts(key string) string {
	if !strings.Contains(key, "token") {
		return key
	}
	out := key
	for end := len(key); end >= 0; end-- {
		if end != len(key) && key[end] != '_' && key[end] != '.' {
			continue
		}
		start := strings.LastIndexAny(key[:end], "_.") + 1
		if slices.Contains(countParts, key[start:end]) {
			out = out[:start] + out[end:]
		}
		end = start
	}
	return out
}

// Request headers that carry the client address. Matched exactly.
var addressHeaders = []string{
	"x_forwarded_for",
	"x_real_ip",
	"forwarded",
	"cf_connecting_ip",
	"true_client_ip",
}

// RawEvent scrubs a decoded Sentry event in place. Objects are
// map[string]any, arrays are []any.
func RawEvent(raw any) {
	if root, ok := raw.(map[string]any); ok {
		if user, ok := root["user"].(map[string]any); ok {
			delete(user, "ip_address")
		}
		if request, ok := root["request"].(map[string]any); ok {
			delete(request, "cookies")
			if env, ok := request["env"].(map[string]any); ok {
				delete(env, "REMOTE_ADDR")
			}
			if query, ok := request["query_string"].(string); ok {
				request["query_string"] = Query(query)
			}
			if url, ok := request["url"].(string); ok {
				if base, query, found := strings.Cut(url, "?"); found {
					request["url"] = base + "?" + Query(query)
				}
			}
		}
	}
	scrubValue(raw)
}

// IsSensitive reports whether a key names a secret, such as `password` or `authorization`.
func IsSensitive(key string) bool {
	key = normalKey(key)
	// `auth` alone, because as a substring it would match `author`.
	if key == "auth" || slices.Contains(addressHeaders, key) {
		return true
	}
	if !matches(key) || slices.Contains(notSecretKeys, key) {
		return false
	}
	if kept := withoutCountParts(key); kept != key {
		return matches(kept)
	}
	return true
}

// matches reports whether a normal key holds a sensitive word or part.
func matches(key string) bool {
	for i := 0; i < len(key); i++ {
		for _, word := range sensitiveFrom[key[i]] {
			if strings.HasPrefix(key[i:], word) {
				return true
			}
		}
	}
	start := 0
	for end := 0; end <= len(key); end++ {
		if end == len(key) || key[end] == '_' || key[end] == '.' {
			if slices.Contains(sensitiveParts, key[start:end]) {
				return true
			}
			start = end + 1
		}
	}
	return false
}

// sensitiveFrom is the sensitive words by their first byte, so a key is read
// once and not once for each word.
var sensitiveFrom = func() (words [256][]string) {
	for _, word := range sensitive {
		words[word[0]] = append(words[word[0]], word)
	}
	return words
}()

// normalKey is the key in ASCII lowercase with `_` for `-`. Most keys are in
// that form already and come back as they are.
func normalKey(key string) string {
	for i := 0; i < len(key); i++ {
		if b := key[i]; 'A' <= b && b <= 'Z' || b == '-' {
			return strings.ReplaceAll(asciiLower(key), "-", "_")
		}
	}
	return key
}

func asciiLower(text string) string {
	out := []byte(text)
	for i, b := range out {
		if 'A' <= b && b <= 'Z' {
			out[i] = b + ('a' - 'A')
		}
	}
	return string(out)
}

func scrubValue(value any) {
	switch value := value.(type) {
	case map[string]any:
		for key, item := range value {
			if IsSensitive(key) {
				value[key] = filtered
			} else if text, ok := item.(string); ok {
				// Most text holds no secret and stays in place.
				if cleaned := Text(text); cleaned != text {
					value[key] = cleaned
				}
			} else {
				scrubValue(item)
			}
		}
	case []any:
		for i, item := range value {
			if pair, ok := item.([]any); ok && len(pair) == 2 {
				if key, ok := pair[0].(string); ok && IsSensitive(key) {
					pair[1] = filtered
					continue
				}
			}
			if text, ok := item.(string); ok {
				if cleaned := Text(text); cleaned != text {
					value[i] = cleaned
				}
			} else {
				scrubValue(item)
			}
		}
	}
}

// Query replaces the values of sensitive keys in a URL query string, for
// example `token=[Filtered]`.
func Query(query string) string {
	pairs := strings.Split(query, "&")
	for i, pair := range pairs {
		if key, _, found := strings.Cut(pair, "="); found && IsSensitive(key) {
			pairs[i] = key + "=" + filtered
		}
	}
	return strings.Join(pairs, "&")
}

// Text replaces secrets found by their shape, for example `Bearer [Filtered]`,
// the values of sensitive keys, as in `password=[Filtered]`, and the password
// of a URL, as in `postgres://admin:[Filtered]@db`.
func Text(text string) string {
	i := nextStart(text, 0)
	if i < 0 {
		return text
	}
	data := []byte(text)
	scan := scanner{data: data}
	var out strings.Builder
	copied := 0
	for ; i >= 0; i = nextStart(text, i) {
		start, end, found := i, 0, false
		switch data[i] {
		case '-':
			end, found = scan.privateKey(i)
		case 'e':
			end, found = scan.jwt(i)
		case 'A':
			end, found = awsKey(data, i)
		case 'b', 'B':
			start, end, found = authScheme(data, i)
		case 'g', 'r', 's', 'x':
			end, found = prefixedToken(data, i)
		case '=', ':':
			start, end, found = keyValue(data, i, copied)
		default:
			end, found = card(data, i)
		}
		if !found {
			i++
			continue
		}
		out.WriteString(text[copied:start])
		out.WriteString(filtered)
		copied = end
		i = end
	}
	if copied == 0 {
		return text
	}
	out.WriteString(text[copied:])
	return out.String()
}

// nextStart is the first index at or after from where a secret can start, or
// -1. Each shape has its own first byte: `-` a private key, `e` a JWT, `A` an
// AWS key id, `b` or `B` an auth scheme, `g`, `r`, `s` or `x` a token with a
// known prefix, `=` or `:` the value of a key or the password of a URL, and a
// digit from 2 to 6 a card number. All but the private key and the value
// start a word, and the byte after the first rules out most of the rest, so
// text without a secret costs one pass and no copy.
func nextStart(text string, from int) int {
	for i := from; i+1 < len(text); i++ {
		first, second := text[i], text[i+1]
		if startPairs[first][second>>6]&(1<<(second&63)) == 0 {
			continue
		}
		switch first {
		case '-':
			return i
		case '=', ':':
			if i > 0 && (keyByte(text[i-1]) || text[i-1] == '"' || text[i-1] == '\'') {
				return i
			}
			continue
		}
		if i == 0 || !alphanumeric(text[i-1]) {
			return i
		}
	}
	return -1
}

// startPairs holds, for each first byte of a secret, the bytes that can
// follow it, as a set of 256 bits. Bytes that start no secret have none.
var startPairs = func() (pairs [256][4]uint64) {
	add := func(first byte, seconds string) {
		for _, second := range []byte(seconds) {
			pairs[first][second>>6] |= 1 << (second & 63)
		}
	}
	add('-', "-")
	add('e', "y")
	add('A', "KS")
	// The `e` of bearer or the `a` of basic, in either case.
	add('b', "eEaA")
	add('B', "eEaA")
	add('g', "hi")
	add('r', "k")
	add('s', "k")
	add('x', "o")
	for _, first := range []byte("23456") {
		add(first, "0123456789 -")
	}
	pairs['='] = [4]uint64{^uint64(0), ^uint64(0), ^uint64(0), ^uint64(0)}
	pairs[':'] = pairs['=']
	return pairs
}()

func alphanumeric(b byte) bool {
	return '0' <= b && b <= '9' || 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z'
}

func digit(b byte) bool { return '0' <= b && b <= '9' }

func run(data []byte, from int, allowed func(byte) bool) int {
	for i := from; i < len(data); i++ {
		if !allowed(data[i]) {
			return i
		}
	}
	return len(data)
}

func endsWord(data []byte, end int) bool {
	return end >= len(data) || !alphanumeric(data[end])
}

// scanner remembers what earlier positions of one text already searched, so
// that text made of many unfinished secrets costs one pass and not one pass
// per secret. Text asks at rising positions, which is what makes the memory valid.
type scanner struct {
	data        []byte
	endMarker   lookahead
	endDashes   lookahead
	jwtSegments [3]span
}

// lookahead is the answer to "where is the next needle at or after from".
type lookahead struct {
	asked    bool
	from, at int
}

// next is the index of the first needle at or after from, or -1.
func (l *lookahead) next(data []byte, from int, needle string) int {
	if l.asked && from >= l.from && (l.at < 0 || from <= l.at) {
		return l.at
	}
	at := bytes.Index(data[from:], []byte(needle))
	if at >= 0 {
		at += from
	}
	*l = lookahead{asked: true, from: from, at: at}
	return at
}

// span is a run of allowed bytes that was already walked from `from` to `end`.
type span struct{ from, end int }

func (s *span) run(data []byte, from int, allowed func(byte) bool) int {
	if s.from <= from && from < s.end {
		return s.end
	}
	*s = span{from, run(data, from, allowed)}
	return s.end
}

// A whole `-----BEGIN ... PRIVATE KEY-----` block, up to its END line.
func (s *scanner) privateKey(at int) (int, bool) {
	data := s.data
	begin := []byte("-----BEGIN ")
	if !bytes.HasPrefix(data[at:], begin) {
		return 0, false
	}
	offset := bytes.Index(data[at+len(begin):], []byte("-----"))
	if offset < 0 {
		return 0, false
	}
	lineEnd := at + len(begin) + offset
	if !bytes.HasSuffix(data[at:lineEnd], []byte("PRIVATE KEY")) {
		return 0, false
	}
	endMarker := s.endMarker.next(data, lineEnd, "-----END ")
	if endMarker < 0 {
		return 0, false
	}
	dashes := s.endDashes.next(data, endMarker+9, "-----")
	if dashes < 0 {
		return 0, false
	}
	return dashes + 5, true
}

// Three base64url segments, the first a JSON header (`eyJ`).
func (s *scanner) jwt(at int) (int, bool) {
	data := s.data
	if !bytes.HasPrefix(data[at:], []byte("eyJ")) {
		return 0, false
	}
	base64url := func(b byte) bool { return alphanumeric(b) || b == '-' || b == '_' }
	end := at
	for segment := range 3 {
		next := s.jwtSegments[segment].run(data, end, base64url)
		if next-end < 4 {
			return 0, false
		}
		end = next
		if segment < 2 {
			if end >= len(data) || data[end] != '.' {
				return 0, false
			}
			end++
		}
	}
	return end, true
}

func awsKey(data []byte, at int) (int, bool) {
	if !bytes.HasPrefix(data[at:], []byte("AKIA")) && !bytes.HasPrefix(data[at:], []byte("ASIA")) {
		return 0, false
	}
	end := run(data, at+4, func(b byte) bool { return 'A' <= b && b <= 'Z' || digit(b) })
	return end, end-at == 20 && endsWord(data, end)
}

// 13 to 19 digits, with single spaces or dashes between them, that pass the
// Luhn check. The first digit is 2 to 6, so millisecond timestamps, which
// start with 1, are not cards.
func card(data []byte, at int) (int, bool) {
	if data[at] < '2' || data[at] > '6' {
		return 0, false
	}
	var buffer [19]byte
	digits := buffer[:0]
	end := at
	for i := at; i < len(data) && len(digits) < 19; {
		b := data[i]
		if digit(b) {
			digits = append(digits, b-'0')
			i++
			end = i
		} else if (b == ' ' || b == '-') && i+1 < len(data) && digit(data[i+1]) && end == i {
			i++
		} else {
			break
		}
	}
	return end, len(digits) >= 13 && len(digits) <= 19 && endsWord(data, end) && luhn(digits)
}

func luhn(digits []byte) bool {
	sum := 0
	for index := range digits {
		value := int(digits[len(digits)-1-index])
		if index%2 == 1 {
			value *= 2
			if value > 9 {
				value -= 9
			}
		}
		sum += value
	}
	return sum%10 == 0
}

// `Bearer <token>` or `Basic <credentials>`. The word stays and the value is
// filtered. A value of only lowercase letters is prose, as in "basic support".
func authScheme(data []byte, at int) (start, end int, found bool) {
	for _, scheme := range []string{"bearer ", "basic "} {
		if at+len(scheme) > len(data) || !strings.EqualFold(string(data[at:at+len(scheme)]), scheme) {
			continue
		}
		start = at + len(scheme)
		end = run(data, start, func(b byte) bool { return alphanumeric(b) || strings.IndexByte("-._~+/=", b) >= 0 })
		token := data[start:end]
		allLower := true
		for _, b := range token {
			if b < 'a' || b > 'z' {
				allLower = false
				break
			}
		}
		return start, end, len(token) >= 8 && !allLower
	}
	return 0, 0, false
}

var tokenPrefixes = []string{
	"ghp_", "gho_", "ghu_", "ghs_", "ghr_", "github_pat_",
	"sk_live_", "rk_live_", "sk_test_", "rk_test_",
	"xoxb-", "xoxp-", "xoxa-", "xoxr-", "xoxs-", "xoxe-",
}

// A GitHub, Stripe or Slack token, known by its prefix and at least 10 more
// bytes, so that the prefix alone in prose stays.
func prefixedToken(data []byte, at int) (int, bool) {
	for _, prefix := range tokenPrefixes {
		if bytes.HasPrefix(data[at:], []byte(prefix)) {
			end := run(data, at+len(prefix), func(b byte) bool { return alphanumeric(b) || b == '_' || b == '-' })
			return end, end-at-len(prefix) >= 10
		}
	}
	return 0, false
}

func keyByte(b byte) bool { return alphanumeric(b) || b == '_' || b == '-' || b == '.' }

// The password in `scheme://user:password@host` when at is the `:` of `://`,
// or else the value after the `=` or `:` at at when the key right before it is
// sensitive: `password=hunter2`, `token: abc123`, `"secret": "x"`. The key is
// not read before floor, the end of what Text already replaced.
//
// After `key:` without quotes a value of only lowercase letters is prose and
// stays, as in "invalid token: expected 3 parts". So does `Bearer` or `Basic`,
// whose credentials authScheme filters.
func keyValue(data []byte, at, floor int) (start, end int, found bool) {
	if bytes.HasPrefix(data[at:], []byte("://")) {
		return userinfo(data, at+3)
	}
	keyEnd := at
	quoted := keyEnd > floor && (data[keyEnd-1] == '"' || data[keyEnd-1] == '\'')
	if quoted {
		keyEnd--
		// The closing quote of a key in JSON inside a string, as in `{\"password\":`.
		if keyEnd > floor && data[keyEnd-1] == '\\' {
			keyEnd--
		}
	}
	keyStart := keyEnd
	for keyStart > floor && keyByte(data[keyStart-1]) {
		keyStart--
	}
	if keyStart == keyEnd {
		return 0, 0, false
	}
	sensitive, authorization := textKey(string(data[keyStart:keyEnd]))
	if !sensitive {
		return 0, 0, false
	}
	start = at + 1
	if data[at] == ':' {
		start = run(data, start, func(b byte) bool { return b == ' ' || b == '\t' })
	}
	if start+1 < len(data) && data[start] == '\\' && data[start+1] == '"' {
		start++
	}
	if start < len(data) && (data[start] == '"' || data[start] == '\'') {
		quote := data[start]
		start++
		end = run(data, start, func(b byte) bool { return b != quote && b != '\n' })
		if end > start && end < len(data) && data[end-1] == '\\' {
			end--
		}
		return start, end, end > start && string(data[start:end]) != filtered
	}
	end = run(data, start, valueByte)
	value := data[start:end]
	if len(value) == 0 || string(value) == filtered {
		return 0, 0, false
	}
	if authorization {
		// `Authorization: Token abc`: the scheme stays and its credential goes.
		if end < len(data) && data[end] == ' ' && bytes.HasPrefix(data[end+1:], []byte(filtered)) {
			return 0, 0, false
		}
		if credential := run(data, end+1, valueByte); end < len(data) && data[end] == ' ' && credential > end+1 &&
			!bytes.ContainsFunc(value, func(r rune) bool { return !('a' <= r|0x20 && r|0x20 <= 'z') }) {
			start, end = end+1, credential
			return start, end, string(data[start:end]) != filtered
		}
	}
	if data[at] == ':' && !quoted {
		if end < len(data) && data[end] == ' ' && (strings.EqualFold(string(value), "bearer") || strings.EqualFold(string(value), "basic")) {
			return 0, 0, false
		}
		if !bytes.ContainsFunc(value, func(r rune) bool { return r < 'a' || r > 'z' }) {
			return 0, 0, false
		}
	}
	return start, end, true
}

func valueByte(b byte) bool { return b > ' ' && strings.IndexByte("&;,\"'\\`|()[]{}<>", b) < 0 }

// Last parts of a key in text that name a secret, as in `access_token` or
// `db_pass`. Narrower than IsSensitive, because a key in text is often prose
// or a count: `input_tokens=123`, `session=expired`, `tokenizer=cl100k`.
var textKeyEnds = []string{
	"token", "secret", "password", "passwd", "pass", "pwd", "key", "sig", "signature", "credential", "credentials",
}

// textKey reports whether a key in text names a secret, and whether it is an
// Authorization header, whose scheme stays.
func textKey(key string) (sensitive, authorization bool) {
	key = normalKey(key)
	if key == "authorization" || key == "proxy_authorization" {
		return true, true
	}
	if key == "apikey" || key == "auth" {
		return true, false
	}
	last := key[strings.LastIndexAny(key, "_.")+1:]
	// `key` alone is a cache or map key, as in `key=users:42`.
	return slices.Contains(textKeyEnds, last) && (last != "key" || last != key), false
}

// The password between the first `:` and the `@` of the userinfo that starts
// at from.
func userinfo(data []byte, from int) (start, end int, found bool) {
	end = run(data, from, func(b byte) bool { return b > ' ' && strings.IndexByte("/?#@\"'<>\\", b) < 0 })
	if end >= len(data) || data[end] != '@' {
		return 0, 0, false
	}
	colon := bytes.IndexByte(data[from:end], ':')
	if colon < 0 {
		return 0, 0, false
	}
	start = from + colon + 1
	return start, end, end > start && string(data[start:end]) != filtered
}
