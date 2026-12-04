package app

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/coollabsio/owlee/internal/platform"
)

// Query is a request's query string as axum's Query<T> reads it: the decoded
// pairs in order. Pairs split on `&` alone, so a `;` stays in its value, and a
// pair without `=` has an empty value. url.ParseQuery differs on both.
type Query []queryPair

type queryPair struct{ key, value string }

// QueryOf is the request's query string.
func QueryOf(r *http.Request) Query { return ParseQuery(r.URL.RawQuery) }

// ParseQuery decodes a raw query string as form_urlencoded::parse does: `+`
// is a space, a `%` without two hex digits stays as it is, and bytes that are
// not UTF-8 become U+FFFD.
func ParseQuery(raw string) Query {
	var query Query
	for _, piece := range strings.Split(raw, "&") {
		if piece == "" {
			continue
		}
		key, value, _ := strings.Cut(piece, "=")
		query = append(query, queryPair{formDecode(key), formDecode(value)})
	}
	return query
}

func formDecode(text string) string {
	if !strings.ContainsAny(text, "+%") {
		return lossyUTF8(text)
	}
	decoded := make([]byte, 0, len(text))
	for i := 0; i < len(text); i++ {
		switch c := text[i]; {
		case c == '+':
			decoded = append(decoded, ' ')
		case c == '%' && i+2 < len(text) && isHex(text[i+1]) && isHex(text[i+2]):
			decoded = append(decoded, unhex(text[i+1])<<4|unhex(text[i+2]))
			i += 2
		default:
			decoded = append(decoded, c)
		}
	}
	return lossyUTF8(string(decoded))
}

func unhex(c byte) byte {
	switch {
	case c <= '9':
		return c - '0'
	case c >= 'a':
		return c - 'a' + 10
	}
	return c - 'A' + 10
}

// lossyUTF8 is String::from_utf8_lossy: each maximal invalid subpart becomes
// one U+FFFD, where Go's conversions replace each invalid byte.
func lossyUTF8(text string) string {
	if utf8.ValidString(text) {
		return text
	}
	var out strings.Builder
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		if r != utf8.RuneError || size > 1 {
			out.WriteString(text[i : i+size])
			i += size
			continue
		}
		out.WriteRune(utf8.RuneError)
		i += invalidPrefix(text[i:])
	}
	return out.String()
}

// invalidPrefix is the length of the maximal subpart at the start of text, a
// lead byte and the continuation bytes that could still have completed it.
func invalidPrefix(text string) int {
	lead := text[0]
	var need int
	low, high := byte(0x80), byte(0xBF)
	switch {
	case lead >= 0xC2 && lead <= 0xDF:
		need = 1
	case lead >= 0xE0 && lead <= 0xEF:
		need = 2
		if lead == 0xE0 {
			low = 0xA0
		} else if lead == 0xED {
			high = 0x9F
		}
	case lead >= 0xF0 && lead <= 0xF4:
		need = 3
		if lead == 0xF0 {
			low = 0x90
		} else if lead == 0xF4 {
			high = 0x8F
		}
	default:
		return 1
	}
	size := 1
	for size <= need && size < len(text) && text[size] >= low && text[size] <= high {
		size++
		low, high = 0x80, 0xBF
	}
	return size
}

// QueryField is one field of a query struct. Parse returns the message of a
// value the field does not take.
type QueryField struct {
	name  string
	parse func(value string) error
}

// StringField is a `#[serde(default)] String`: any value, empty when absent.
func StringField(name string, dst *string) QueryField {
	return QueryField{name, func(value string) error { *dst = value; return nil }}
}

// OptionalString is an `Option<String>`: nil when absent, "" for `?name=`.
func OptionalString(name string, dst **string) QueryField {
	return QueryField{name, func(value string) error { *dst = &value; return nil }}
}

// IntField is an `Option<i64>`.
func IntField(name string, dst **int64) QueryField {
	return QueryField{name, func(value string) error {
		parsed, err := ParseRustInt(value)
		if err != nil {
			return err
		}
		*dst = &parsed
		return nil
	}}
}

// FuncField is a field with its own parser, such as an enum.
func FuncField(name string, parse func(value string) error) QueryField {
	return QueryField{name, parse}
}

// UnknownVariant is serde's error for an enum value that names no variant.
func UnknownVariant(value string, variants ...string) error {
	return errors.New("unknown variant `" + value + "`, expected one of `" + strings.Join(variants, "`, `") + "`")
}

// Decode fills the fields as a derived Deserialize does, pair by pair in
// query order: the first value that does not parse or the second value of a
// field is 400, and keys the struct does not name are ignored. Each axum
// Query<T> extractor of a handler is one Decode, in the extractors' order.
func (q Query) Decode(fields ...QueryField) error {
	seen := make([]bool, len(fields))
	for _, pair := range q {
		for i, field := range fields {
			if field.name != pair.key {
				continue
			}
			if seen[i] {
				return BadQuery("duplicate field `" + field.name + "`")
			}
			seen[i] = true
			if err := field.parse(pair.value); err != nil {
				return BadQuery(field.name + ": " + err.Error())
			}
			break
		}
	}
	return nil
}

// ParseRustInt is `str::parse::<i64>` with the Display texts of Rust's
// ParseIntError. Like Rust it reads digits left to right and stops at the
// first problem, so "99999999999999999999x" is too large, not invalid.
func ParseRustInt(text string) (int64, error) {
	if text == "" {
		return 0, errors.New("cannot parse integer from empty string")
	}
	invalid := errors.New("invalid digit found in string")
	digits, negative := text, false
	switch text[0] {
	case '+', '-':
		if len(text) == 1 {
			return 0, invalid
		}
		digits, negative = text[1:], text[0] == '-'
	}
	overflow := errors.New("number too large to fit in target type")
	if negative {
		overflow = errors.New("number too small to fit in target type")
	}
	var result int64
	for i := 0; i < len(digits); i++ {
		c := digits[i]
		if c < '0' || c > '9' {
			return 0, invalid
		}
		digit := int64(c - '0')
		if negative {
			if result < (minInt64+digit)/10 {
				return 0, overflow
			}
			result = result*10 - digit
		} else {
			if result > (maxInt64-digit)/10 {
				return 0, overflow
			}
			result = result*10 + digit
		}
	}
	return result, nil
}

const (
	maxInt64 = 1<<63 - 1
	minInt64 = -1 << 63
)

// ProjectFilter is the optional `?project=<id>` of a list route, its own
// Query<ProjectFilter> extractor next to the route's other query structs.
type ProjectFilter struct{ project *string }

// QueryProject decodes the ProjectFilter.
func QueryProject(q Query) (ProjectFilter, error) {
	var filter ProjectFilter
	return filter, q.Decode(OptionalString("project", &filter.project))
}

// Requested is the filter alone, without the token's limit: nil lists the
// whole workspace. A malformed, unknown, or foreign id is 404. Errors uses
// it, whose limit also names apps; every other list takes Resolve.
// (ProjectFilter::requested)
func (f ProjectFilter) Requested(ctx context.Context, db platform.Querier, workspaceID platform.ID) (*platform.ID, error) {
	if f.project == nil {
		return nil, nil
	}
	projectID, err := platform.ParseID(*f.project)
	if err != nil {
		return nil, NotFound()
	}
	if err := RequireProject(ctx, db, workspaceID, projectID); err != nil {
		return nil, err
	}
	return &projectID, nil
}

// Resolve is the filter within the member's limit. A malformed, unknown,
// foreign, or hidden id is 404. (ProjectFilter::resolve)
func (f ProjectFilter) Resolve(ctx context.Context, db platform.Querier, member *Member) (Projects, error) {
	requested, err := f.Requested(ctx, db, member.WorkspaceID)
	if err != nil {
		return Projects{}, err
	}
	if requested == nil {
		return member.VisibleProjects(), nil
	}
	if err := member.RequireVisible(*requested); err != nil {
		return Projects{}, err
	}
	return OnlyProjects(*requested), nil
}

// ProjectsOf decodes `?project=` and resolves it, for a handler whose only
// query struct is ProjectFilter and whose body resolves it first.
func ProjectsOf(r *http.Request, db platform.Querier, member *Member) (Projects, error) {
	filter, err := QueryProject(QueryOf(r))
	if err != nil {
		return Projects{}, err
	}
	return filter.Resolve(r.Context(), db, member)
}
