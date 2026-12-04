package telemetry

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode"
)

// The search language of the logs and traces pages, parsed into a typed
// filter. The server turns the filter into SQL with bound values.
//
//	timeout, "connection reset"      the log body or span name contains the text, any case
//	service:api, env:, host:, trace: the column equals the value
//	level:error, level:>=warn        logs: the level, or the level and above
//	duration:>500ms                  traces: also >=, <, <=, and us, ms, s
//	status:error, kind:server        traces: the span status or kind
//	http.route:/checkout             an attribute equals the value
//	-env:dev                         not
//
// Terms are joined with AND.

// dataset is what a query searches. Each has terms the other refuses.
type dataset int

const (
	datasetLogs dataset = iota
	datasetTraces
)

// maxTerms keeps one search from building a huge statement.
const maxTerms = 20

type termKind int

const (
	termText termKind = iota
	termField
	termLevel
	termLevelAtLeast
	termDuration
	termStatus
	termSpanKind
	termAttribute
)

// field is a text column a `key:value` term can name.
type field string

const (
	fieldService     field = "service"
	fieldEnvironment field = "environment"
	fieldHost        field = "host"
	fieldTrace       field = "trace_id"
)

type term struct {
	negated bool
	kind    termKind
	// Text, a field value, or an attribute value.
	text  string
	field field
	// An attribute key.
	key   string
	level Level
	// A `duration:` comparison as SQL, and the bound in microseconds.
	compare    string
	durationUs int64
	status     spanStatus
	spanKind   spanKind
}

type queryError struct {
	// The term as the user typed it.
	token string
	// Names the term, so the search box can show it as is.
	message string
}

func (e *queryError) Error() string { return e.message }

func badTerm(token, message string) *queryError {
	return &queryError{token: token, message: fmt.Sprintf("%s in `%s`.", message, token)}
}

func parseQuery(input string, data dataset) ([]term, *queryError) {
	tokens, err := tokenize(input)
	if err != nil {
		return nil, err
	}
	if len(tokens) > maxTerms {
		return nil, &queryError{token: tokens[maxTerms], message: fmt.Sprintf("Use at most %d search terms.", maxTerms)}
	}
	terms := make([]term, 0, len(tokens))
	for _, token := range tokens {
		parsed, err := parseTerm(token, data)
		if err != nil {
			return nil, err
		}
		terms = append(terms, parsed)
	}
	return terms, nil
}

// tokenize splits on whitespace outside double quotes.
func tokenize(input string) ([]string, *queryError) {
	var tokens []string
	start := -1
	quoted := false
	for index, character := range input {
		switch {
		case character == '"':
			quoted = !quoted
			if start < 0 {
				start = index
			}
		case unicode.IsSpace(character) && !quoted:
			if start >= 0 {
				tokens = append(tokens, input[start:index])
				start = -1
			}
		default:
			if start < 0 {
				start = index
			}
		}
	}
	if start >= 0 {
		if quoted {
			return nil, badTerm(input[start:], "Close the quote")
		}
		tokens = append(tokens, input[start:])
	}
	return tokens, nil
}

func parseTerm(token string, data dataset) (term, *queryError) {
	rest, negated := strings.CutPrefix(token, "-")
	if rest == "" {
		return term{}, badTerm(token, "Add a term after `-`")
	}
	if key, value, found := strings.Cut(rest, ":"); found && !strings.HasPrefix(rest, `"`) && isKey(key) {
		value, err := unquote(token, value)
		if err != nil {
			return term{}, err
		}
		if value == "" {
			return term{}, badTerm(token, "Add a value after `:`")
		}
		parsed, err := fieldTerm(token, key, value, data)
		parsed.negated = negated
		return parsed, err
	}
	text, err := unquote(token, rest)
	if err != nil {
		return term{}, err
	}
	if text == "" {
		return term{}, badTerm(token, "Add text between the quotes")
	}
	return term{negated: negated, kind: termText, text: text}, nil
}

func fieldTerm(token, key, value string, data dataset) (term, *queryError) {
	switch {
	case key == "level" && data == datasetTraces:
		return term{}, badTerm(token, "Spans have no level. Use `status:error`")
	case (key == "duration" || key == "status" || key == "kind") && data == datasetLogs:
		return term{}, badTerm(token, "Use this term on traces, not logs")
	}
	switch key {
	case "service":
		return term{kind: termField, field: fieldService, text: value}, nil
	case "env":
		return term{kind: termField, field: fieldEnvironment, text: value}, nil
	case "host":
		return term{kind: termField, field: fieldHost, text: value}, nil
	case "trace":
		id := asciiLower(value)
		if len(id) != 32 || !isHex(id) {
			return term{}, badTerm(token, "A trace id is 32 hexadecimal characters")
		}
		return term{kind: termField, field: fieldTrace, text: id}, nil
	case "level":
		name, atLeast := strings.CutPrefix(value, ">=")
		level, ok := parseLevel(asciiLower(name))
		if !ok {
			return term{}, badTerm(token, "Use a level of trace, debug, info, warn, error, or fatal, optionally after `>=`")
		}
		if atLeast {
			return term{kind: termLevelAtLeast, level: level}, nil
		}
		return term{kind: termLevel, level: level}, nil
	case "duration":
		return durationTerm(token, value)
	case "status":
		status, ok := parseStatus(asciiLower(value))
		if !ok {
			return term{}, badTerm(token, "Use a status of unset, ok, or error")
		}
		return term{kind: termStatus, status: status}, nil
	case "kind":
		kind, ok := parseKind(asciiLower(value))
		if !ok {
			return term{}, badTerm(token, "Use a kind of internal, server, client, producer, or consumer")
		}
		return term{kind: termSpanKind, spanKind: kind}, nil
	}
	return term{kind: termAttribute, key: key, text: value}, nil
}

// durationTerm reads `>500ms`, `>=1.5s`, `<250us`, `<=2s`.
func durationTerm(token, value string) (term, *queryError) {
	bad := badTerm(token, "Use a duration such as `duration:>500ms`, with >, >=, <, or <= and us, ms, or s")
	var compare, rest string
	for _, prefix := range []string{">=", "<=", ">", "<"} {
		if after, ok := strings.CutPrefix(value, prefix); ok {
			compare, rest = prefix, after
			break
		}
	}
	if compare == "" {
		return term{}, bad
	}
	rest = asciiLower(rest)
	var number string
	scale := 0.0
	for _, unit := range []struct {
		suffix string
		scale  float64
	}{{"us", 1}, {"ms", 1_000}, {"s", 1_000_000}} {
		if before, ok := strings.CutSuffix(rest, unit.suffix); ok {
			number, scale = before, unit.scale
			break
		}
	}
	if scale == 0 {
		return term{}, bad
	}
	parsed, ok := parseF64(number)
	if !ok || math.IsNaN(parsed) || math.IsInf(parsed, 0) || parsed < 0 || parsed*scale > 1e15 {
		return term{}, bad
	}
	return term{kind: termDuration, compare: compare, durationUs: int64(math.Round(parsed * scale))}, nil
}

// parseF64 accepts what Rust's f64::from_str accepts: decimal and exponent
// forms, `inf`, and `nan`. Go's hexadecimal floats and digit separators are refused.
func parseF64(text string) (float64, bool) {
	if strings.ContainsAny(text, "xX_pP") {
		return 0, false
	}
	parsed, err := strconv.ParseFloat(text, 64)
	if errors.Is(err, strconv.ErrRange) {
		return parsed, true
	}
	return parsed, err == nil
}

func parseI64(text string) (int64, bool) {
	parsed, err := strconv.ParseInt(text, 10, 64)
	return parsed, err == nil
}

// isKey takes attribute keys such as `http.route` or `user_agent.original`.
func isKey(key string) bool {
	if key == "" || len(key) > MaxKeyChars {
		return false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		alphanumeric := c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
		if !alphanumeric && c != '.' && c != '_' && c != '-' && c != '/' {
			return false
		}
	}
	return true
}

func isHex(text string) bool {
	for i := 0; i < len(text); i++ {
		c := text[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

func unquote(token, text string) (string, *queryError) {
	if !strings.Contains(text, `"`) {
		return text, nil
	}
	if len(text) >= 2 && strings.HasPrefix(text, `"`) && strings.HasSuffix(text, `"`) {
		if inner := text[1 : len(text)-1]; !strings.Contains(inner, `"`) {
			return inner, nil
		}
	}
	return "", badTerm(token, "Put quotes around the whole text or value")
}
