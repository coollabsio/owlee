package app

import (
	"cmp"
	"encoding"
	"encoding/json"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// This file reads a request body the way the Rust server's axum Json<T>
// extractor does: serde_json 1.0 with float_roundtrip, through
// serde_path_to_error, into a type with derived Deserialize. checkSerde finds
// the first error in document order and words it as serde does, with the
// path of the value and serde_json's line and column. It only checks; the
// value is decoded afterwards by encoding/json.
//
// A Go type stands for the Rust type as follows:
//
//   - A pointer is an Option. A struct field that is a pointer, or whose json
//     tag has omitempty or omitzero (#[serde(default)]), may be absent.
//   - An embedded struct without a json name is #[serde(flatten)].
//   - A struct is named after its Go type with the first letter in upper case,
//     or by the serde tag of a blank field: `_ struct{} serde:"ProjectBody"`.
//   - int is i64 and uint is u64; the other integer types keep their size. A
//     serde tag on a field names another integer type: `serde:"u32"`.
//   - any and json.RawMessage are serde_json::Value.
//   - Present[T] is Option<Option<T>>, absent apart from null.
//   - A type with SerdeVariants is an enum of unit variants.
//   - A type with SerdeTag is an enum with #[serde(tag = ...)].
//   - Any other type with UnmarshalJSON or UnmarshalText reads a string and
//     then parses it; the parse error is serde's custom error.

// Present is a field that tells an absent value from null, Rust's
// Option<Option<T>> with #[serde(default)]: Set is false when the key is
// absent, Value is nil for null. Tag the field omitzero.
type Present[T any] struct {
	Set   bool
	Value *T
}

func (p *Present[T]) UnmarshalJSON(data []byte) error {
	*p = Present[T]{Set: true}
	if string(data) == "null" {
		return nil
	}
	p.Value = new(T)
	return json.Unmarshal(data, p.Value)
}

// serdeAs reads as Option<T>.
func (Present[T]) serdeAs() reflect.Type { return reflect.TypeFor[*T]() }

// SerdeEnum is a Rust enum of unit variants, read from a string. The walk
// checks the variant; UnmarshalJSON then only maps it.
type SerdeEnum interface {
	SerdeVariants() []string
}

// TaggedVariant is one variant of an internally tagged enum. Fields is a
// struct value whose fields are the variant's fields.
type TaggedVariant struct {
	Name   string
	Fields any
}

// SerdeTagged is a Rust enum with #[serde(tag = "...")]: an object whose tag
// key names the variant, with the variant's fields beside it.
type SerdeTagged interface {
	SerdeTag() (tag string, variants []TaggedVariant)
}

// serdeError is a serde_json error and the path serde_path_to_error recorded.
type serdeError struct {
	message string
	// syntax is serde_json's Syntax and Eof categories, which axum answers
	// with 400. Data errors are 422.
	syntax bool
	// offset is the byte index serde_json reports the position of, or -1
	// until the nearest enclosing serde_json container fills it in.
	offset  int
	chain   *serdeChain
	tracked bool
}

// serdeChain is the path to a value, innermost segment first.
type serdeChain struct {
	parent *serdeChain
	// kind is 's' for a sequence index, 'k' for a map key, '?' for a key that
	// did not parse.
	kind  byte
	key   string
	index int
}

func (c *serdeChain) seq(index int) *serdeChain {
	return &serdeChain{parent: c, kind: 's', index: index}
}

func (c *serdeChain) field(key string) *serdeChain {
	return &serdeChain{parent: c, kind: 'k', key: key}
}

func (c *serdeChain) unknown() *serdeChain {
	return &serdeChain{parent: c, kind: '?'}
}

// String prints the path as serde_path_to_error does, or "" when it has only
// unknown segments, which it leaves out.
func (c *serdeChain) String() string {
	var segments []*serdeChain
	known := false
	for link := c; link != nil; link = link.parent {
		segments = append(segments, link)
		known = known || link.kind != '?'
	}
	if !known {
		return ""
	}
	var out strings.Builder
	for i := len(segments) - 1; i >= 0; i-- {
		segment := segments[i]
		if segment.kind != 's' && out.Len() > 0 {
			out.WriteByte('.')
		}
		switch segment.kind {
		case 's':
			out.WriteString("[" + strconv.Itoa(segment.index) + "]")
		case 'k':
			out.WriteString(segment.key)
		default:
			out.WriteByte('?')
		}
	}
	return out.String()
}

// track records the path where serde_path_to_error first sees the error.
func (e *serdeError) track(chain *serdeChain) *serdeError {
	if e != nil && !e.tracked {
		e.chain, e.tracked = chain, true
	}
	return e
}

// Error prints the text after axum's prefix: the path, the message, and the
// position.
func (e *serdeError) text(data []byte) string {
	text := e.message
	if path := e.chain.String(); path != "" {
		text = path + ": " + text
	}
	if e.offset < 0 {
		return text
	}
	start := strings.LastIndexByte(string(data[:e.offset]), '\n') + 1
	line := 1 + strings.Count(string(data[:start]), "\n")
	return text + " at line " + strconv.Itoa(line) + " column " + strconv.Itoa(e.offset-start)
}

// The messages of serde_json's syntax error codes.
const (
	codeEOFList          = "EOF while parsing a list"
	codeEOFObject        = "EOF while parsing an object"
	codeEOFString        = "EOF while parsing a string"
	codeEOFValue         = "EOF while parsing a value"
	codeColon            = "expected `:`"
	codeListCommaOrEnd   = "expected `,` or `]`"
	codeObjectCommaOrEnd = "expected `,` or `}`"
	codeIdent            = "expected ident"
	codeValue            = "expected value"
	codeInvalidEscape    = "invalid escape"
	codeInvalidNumber    = "invalid number"
	codeOutOfRange       = "number out of range"
	codeCodePoint        = "invalid unicode code point"
	codeControl          = "control character (\\u0000-\\u001F) found while parsing a string"
	codeKeyNotString     = "key must be a string"
	codeLoneSurrogate    = "lone leading surrogate in hex escape"
	codeTrailingComma    = "trailing comma"
	codeTrailingChars    = "trailing characters"
	codeHexEscapeEnd     = "unexpected end of hex escape"
	codeRecursion        = "recursion limit exceeded"
)

func dataError(message string) *serdeError {
	return &serdeError{message: message, offset: -1}
}

// checkSerde reads body into t as axum's Json<T> does and returns the error
// text with the status axum answers, or 0 when serde accepts the body. An
// accepted body comes back in the spelling encoding/json reads: serde also
// takes a struct as an array of its fields and a unit variant as
// {"variant": null}.
func checkSerde(body []byte, t reflect.Type) (int, string, []byte) {
	r := &serdeReader{data: body, depth: 128}
	err := r.value(t, nil)
	if err == nil {
		if _, ok := r.whitespace(); ok {
			err = r.peekError(codeTrailingChars)
		}
	}
	if err == nil {
		return 0, "", r.rewritten()
	}
	if err.syntax {
		return 400, "Failed to parse the request body as JSON: " + err.text(body), nil
	}
	return 422, "Failed to deserialize the JSON body into the target type: " + err.text(body), nil
}

// serdeEdit replaces data[start:end] with text.
type serdeEdit struct {
	start, end int
	text       string
}

func (r *serdeReader) rewritten() []byte {
	if len(r.edits) == 0 {
		return r.data
	}
	slices.SortStableFunc(r.edits, func(a, b serdeEdit) int { return cmp.Compare(a.start, b.start) })
	var out []byte
	at := 0
	for _, edit := range r.edits {
		out = append(append(out, r.data[at:edit.start]...), edit.text...)
		at = edit.end
	}
	return append(out, r.data[at:]...)
}

// serdeReader is serde_json's Deserializer over a slice.
type serdeReader struct {
	data  []byte
	index int
	// depth is serde_json's remaining_depth: 128 levels of arrays and
	// objects, less one.
	depth int
	edits []serdeEdit
}

// errorAt is serde_json's error: the position of the last byte read.
func (r *serdeReader) errorAt(code string) *serdeError {
	return &serdeError{message: code, syntax: true, offset: r.index}
}

// peekError is serde_json's peek_error: the position of the next byte.
func (r *serdeReader) peekError(code string) *serdeError {
	return &serdeError{message: code, syntax: true, offset: min(len(r.data), r.index+1)}
}

// fix is serde_json's fix_position: an error without a position gets the
// position of the last byte read.
func (r *serdeReader) fix(err *serdeError) *serdeError {
	if err != nil && err.offset < 0 {
		err.offset = r.index
	}
	return err
}

func (r *serdeReader) peek() (byte, bool) {
	if r.index < len(r.data) {
		return r.data[r.index], true
	}
	return 0, false
}

func (r *serdeReader) peekOrNull() byte {
	b, _ := r.peek()
	return b
}

func (r *serdeReader) whitespace() (byte, bool) {
	for r.index < len(r.data) {
		switch b := r.data[r.index]; b {
		case ' ', '\n', '\t', '\r':
			r.index++
		default:
			return b, true
		}
	}
	return 0, false
}

func (r *serdeReader) ident(rest string) *serdeError {
	for i := 0; i < len(rest); i++ {
		if r.index >= len(r.data) {
			return r.errorAt(codeEOFValue)
		}
		r.index++
		if r.data[r.index-1] != rest[i] {
			return r.errorAt(codeIdent)
		}
	}
	return nil
}

// enter and leave are serde_json's check_recursion around an array or object.
func (r *serdeReader) enter() *serdeError {
	r.depth--
	if r.depth == 0 {
		return r.peekError(codeRecursion)
	}
	r.index++
	return nil
}

func (r *serdeReader) leave() { r.depth++ }

// serdeNumber is serde_json's ParserNumber.
type serdeNumber struct {
	kind byte // 'u' for u64, 'i' for i64, 'f' for f64
	u    uint64
	i    int64
	f    float64
}

// unexpected is the number as serde's Unexpected prints it in serde_json.
func (n serdeNumber) unexpected() string {
	switch n.kind {
	case 'u':
		return "integer `" + strconv.FormatUint(n.u, 10) + "`"
	case 'i':
		return "integer `" + strconv.FormatInt(n.i, 10) + "`"
	}
	return "floating point `" + formatSerdeFloat(n.f) + "`"
}

// formatSerdeFloat prints f as zmij does for serde_json: the shortest digits,
// in plain notation for decimal exponents -5 to 15, else as 1.5e+20.
func formatSerdeFloat(f float64) string {
	scientific := strconv.FormatFloat(f, 'e', -1, 64)
	mantissa, exponentText, _ := strings.Cut(scientific, "e")
	exponent, _ := strconv.Atoi(exponentText)
	if f == 0 || (exponent >= -5 && exponent <= 15) {
		plain := strconv.FormatFloat(f, 'f', -1, 64)
		if !strings.Contains(plain, ".") {
			plain += ".0"
		}
		return plain
	}
	sign := "+"
	if exponent < 0 {
		sign, exponent = "-", -exponent
	}
	return mantissa + "e" + sign + strconv.Itoa(exponent)
}

// parseInteger is serde_json's parse_integer, after any minus sign.
func (r *serdeReader) parseInteger(positive bool) (serdeNumber, *serdeError) {
	start := r.index
	if !positive {
		start--
	}
	if r.index >= len(r.data) {
		return serdeNumber{}, r.errorAt(codeEOFValue)
	}
	c := r.data[r.index]
	r.index++
	switch {
	case c == '0':
		if isDigit(r.peekOrNull()) {
			return serdeNumber{}, r.peekError(codeInvalidNumber)
		}
		return r.parseNumber(positive, 0, start)
	case c >= '1' && c <= '9':
		significand := uint64(c - '0')
		for {
			c := r.peekOrNull()
			if !isDigit(c) {
				return r.parseNumber(positive, significand, start)
			}
			digit := uint64(c - '0')
			if significand > (math.MaxUint64-digit)/10 {
				return r.parseFloat(start)
			}
			r.index++
			significand = significand*10 + digit
		}
	}
	return serdeNumber{}, r.errorAt(codeInvalidNumber)
}

func (r *serdeReader) parseNumber(positive bool, significand uint64, start int) (serdeNumber, *serdeError) {
	switch r.peekOrNull() {
	case '.', 'e', 'E':
		return r.parseFloat(start)
	}
	if positive {
		return serdeNumber{kind: 'u', u: significand}, nil
	}
	negative := -int64(significand)
	if negative >= 0 {
		return serdeNumber{kind: 'f', f: -float64(significand)}, nil
	}
	return serdeNumber{kind: 'i', i: negative}, nil
}

// parseFloat reads the rest of a number with a fraction, an exponent, or
// more digits than a u64 holds, from the integer digits on. The value is
// correctly rounded, as with serde_json's float_roundtrip.
func (r *serdeReader) parseFloat(start int) (serdeNumber, *serdeError) {
	for isDigit(r.peekOrNull()) {
		r.index++
	}
	if r.peekOrNull() == '.' {
		r.index++
		digits := 0
		for isDigit(r.peekOrNull()) {
			r.index++
			digits++
		}
		if digits == 0 {
			if _, ok := r.peek(); ok {
				return serdeNumber{}, r.peekError(codeInvalidNumber)
			}
			return serdeNumber{}, r.peekError(codeEOFValue)
		}
	}
	if c := r.peekOrNull(); c == 'e' || c == 'E' {
		mantissa := string(r.data[start:r.index])
		r.index++
		positiveExponent := true
		switch r.peekOrNull() {
		case '+':
			r.index++
		case '-':
			r.index++
			positiveExponent = false
		}
		if r.index >= len(r.data) {
			return serdeNumber{}, r.errorAt(codeEOFValue)
		}
		r.index++
		if !isDigit(r.data[r.index-1]) {
			return serdeNumber{}, r.errorAt(codeInvalidNumber)
		}
		exponent := int32(r.data[r.index-1] - '0')
		for isDigit(r.peekOrNull()) {
			r.index++
			digit := int32(r.data[r.index-1] - '0')
			if exponent > (math.MaxInt32-digit)/10 {
				// The exponent overflows an i32: serde_json errors for a
				// nonzero significand with a positive exponent, else reads 0.
				zero := strings.Trim(mantissa, "-0.") == ""
				if !zero && positiveExponent {
					return serdeNumber{}, r.errorAt(codeOutOfRange)
				}
				for isDigit(r.peekOrNull()) {
					r.index++
				}
				if r.data[start] == '-' {
					return serdeNumber{kind: 'f', f: math.Copysign(0, -1)}, nil
				}
				return serdeNumber{kind: 'f'}, nil
			}
			exponent = exponent*10 + digit
		}
	}
	value, _ := strconv.ParseFloat(string(r.data[start:r.index]), 64)
	if math.IsInf(value, 0) {
		return serdeNumber{}, r.errorAt(codeOutOfRange)
	}
	return serdeNumber{kind: 'f', f: value}, nil
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isHex(c byte) bool {
	return isDigit(c) || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

// parseString is serde_json's parse_str after the opening quote: escapes are
// checked, surrogates must pair, and the text must be UTF-8.
func (r *serdeReader) parseString() (string, *serdeError) {
	var out []byte
	start := r.index
	for {
		for r.index < len(r.data) && r.data[r.index] != '"' && r.data[r.index] != '\\' && r.data[r.index] >= 0x20 {
			r.index++
		}
		if r.index >= len(r.data) {
			return "", r.errorAt(codeEOFString)
		}
		switch r.data[r.index] {
		case '"':
			out = append(out, r.data[start:r.index]...)
			r.index++
			if !utf8.Valid(out) {
				valid := 0
				for valid < len(out) {
					rune, size := utf8.DecodeRune(out[valid:])
					if rune == utf8.RuneError && size <= 1 {
						break
					}
					valid += size
				}
				lineStart := strings.LastIndexByte(string(r.data[:r.index]), '\n') + 1
				return "", &serdeError{message: codeCodePoint, syntax: true, offset: max(lineStart, r.index-(len(out)-valid))}
			}
			return string(out), nil
		case '\\':
			out = append(out, r.data[start:r.index]...)
			r.index++
			var err *serdeError
			if out, err = r.escape(out); err != nil {
				return "", err
			}
			start = r.index
		default:
			r.index++
			return "", r.errorAt(codeControl)
		}
	}
}

func (r *serdeReader) escape(out []byte) ([]byte, *serdeError) {
	if r.index >= len(r.data) {
		return nil, r.errorAt(codeEOFString)
	}
	c := r.data[r.index]
	r.index++
	switch c {
	case '"', '\\', '/':
		return append(out, c), nil
	case 'b':
		return append(out, '\b'), nil
	case 'f':
		return append(out, '\f'), nil
	case 'n':
		return append(out, '\n'), nil
	case 'r':
		return append(out, '\r'), nil
	case 't':
		return append(out, '\t'), nil
	case 'u':
	default:
		return nil, r.errorAt(codeInvalidEscape)
	}
	n, err := r.hexEscape()
	if err != nil {
		return nil, err
	}
	if n >= 0xDC00 && n <= 0xDFFF {
		return nil, r.errorAt(codeLoneSurrogate)
	}
	if n < 0xD800 || n > 0xDBFF {
		return utf8.AppendRune(out, rune(n)), nil
	}
	for _, want := range []byte{'\\', 'u'} {
		if r.index >= len(r.data) {
			return nil, r.errorAt(codeEOFString)
		}
		r.index++
		if r.data[r.index-1] != want {
			return nil, r.errorAt(codeHexEscapeEnd)
		}
	}
	n2, err := r.hexEscape()
	if err != nil {
		return nil, err
	}
	if n2 < 0xDC00 || n2 > 0xDFFF {
		return nil, r.errorAt(codeLoneSurrogate)
	}
	return utf8.AppendRune(out, rune((n-0xD800)<<10|(n2-0xDC00)+0x10000)), nil
}

func (r *serdeReader) hexEscape() (uint32, *serdeError) {
	if len(r.data)-r.index < 4 {
		r.index = len(r.data)
		return 0, r.errorAt(codeEOFString)
	}
	digits := r.data[r.index : r.index+4]
	r.index += 4
	var n uint32
	for _, c := range digits {
		if !isHex(c) {
			return 0, r.errorAt(codeInvalidEscape)
		}
		value, _ := strconv.ParseUint(string(c), 16, 8)
		n = n<<4 | uint32(value)
	}
	return n, nil
}

// ignoreString is serde_json's ignore_str: escapes are checked, but neither
// surrogates nor UTF-8.
func (r *serdeReader) ignoreString() *serdeError {
	for {
		for r.index < len(r.data) && r.data[r.index] != '"' && r.data[r.index] != '\\' && r.data[r.index] >= 0x20 {
			r.index++
		}
		if r.index >= len(r.data) {
			return r.errorAt(codeEOFString)
		}
		switch r.data[r.index] {
		case '"':
			r.index++
			return nil
		case '\\':
			r.index++
			if r.index >= len(r.data) {
				return r.errorAt(codeEOFString)
			}
			r.index++
			switch r.data[r.index-1] {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
			case 'u':
				if _, err := r.hexEscape(); err != nil {
					return err
				}
			default:
				return r.errorAt(codeInvalidEscape)
			}
		default:
			return r.errorAt(codeControl)
		}
	}
}

// ignoreValue is serde_json's ignore_value, for a key the struct does not
// have. It has no depth limit and no number range.
func (r *serdeReader) ignoreValue() *serdeError {
	var frames []byte
	for {
		b, ok := r.whitespace()
		if !ok {
			return r.peekError(codeEOFValue)
		}
		var opened byte
		switch {
		case b == 'n':
			r.index++
			if err := r.ident("ull"); err != nil {
				return err
			}
		case b == 't':
			r.index++
			if err := r.ident("rue"); err != nil {
				return err
			}
		case b == 'f':
			r.index++
			if err := r.ident("alse"); err != nil {
				return err
			}
		case b == '-' || isDigit(b):
			if b == '-' {
				r.index++
			}
			if err := r.ignoreNumber(); err != nil {
				return err
			}
		case b == '"':
			r.index++
			if err := r.ignoreString(); err != nil {
				return err
			}
		case b == '[' || b == '{':
			r.index++
			opened = b
		default:
			return r.peekError(codeValue)
		}

		var frame byte
		acceptComma := false
		if opened != 0 {
			frame = opened
		} else if len(frames) > 0 {
			frame, frames = frames[len(frames)-1], frames[:len(frames)-1]
			acceptComma = true
		} else {
			return nil
		}
		for {
			b, ok := r.whitespace()
			if !ok {
				if frame == '[' {
					return r.peekError(codeEOFList)
				}
				return r.peekError(codeEOFObject)
			}
			if b == ',' && acceptComma {
				r.index++
				break
			}
			if !(b == ']' && frame == '[') && !(b == '}' && frame == '{') {
				if acceptComma {
					if frame == '[' {
						return r.peekError(codeListCommaOrEnd)
					}
					return r.peekError(codeObjectCommaOrEnd)
				}
				break
			}
			r.index++
			if len(frames) == 0 {
				return nil
			}
			frame, frames = frames[len(frames)-1], frames[:len(frames)-1]
			acceptComma = true
		}
		if frame == '{' {
			b, ok := r.whitespace()
			if !ok {
				return r.peekError(codeEOFObject)
			}
			if b != '"' {
				return r.peekError(codeKeyNotString)
			}
			r.index++
			if err := r.ignoreString(); err != nil {
				return err
			}
			b, ok = r.whitespace()
			if !ok {
				return r.peekError(codeEOFObject)
			}
			if b != ':' {
				return r.peekError(codeColon)
			}
			r.index++
		}
		frames = append(frames, frame)
	}
}

// ignoreNumber is serde_json's ignore_integer, after any minus sign.
func (r *serdeReader) ignoreNumber() *serdeError {
	switch c := r.nextOrNull(); {
	case c == '0':
		if isDigit(r.peekOrNull()) {
			return r.peekError(codeInvalidNumber)
		}
	case c >= '1' && c <= '9':
		for isDigit(r.peekOrNull()) {
			r.index++
		}
	default:
		return r.errorAt(codeInvalidNumber)
	}
	if r.peekOrNull() == '.' {
		r.index++
		digits := 0
		for isDigit(r.peekOrNull()) {
			r.index++
			digits++
		}
		if digits == 0 {
			return r.peekError(codeInvalidNumber)
		}
	}
	if c := r.peekOrNull(); c == 'e' || c == 'E' {
		r.index++
		if c := r.peekOrNull(); c == '+' || c == '-' {
			r.index++
		}
		if !isDigit(r.nextOrNull()) {
			return r.errorAt(codeInvalidNumber)
		}
		for isDigit(r.peekOrNull()) {
			r.index++
		}
	}
	return nil
}

// nextOrNull reads a byte, or returns 0 without moving at the end.
func (r *serdeReader) nextOrNull() byte {
	if r.index >= len(r.data) {
		return 0
	}
	r.index++
	return r.data[r.index-1]
}

// invalidType is serde_json's peek_invalid_type: it reads the value that is
// there to name it.
func (r *serdeReader) invalidType(expected string) *serdeError {
	var unexpected string
	switch b := r.peekOrNull(); {
	case b == 'n':
		r.index++
		if err := r.ident("ull"); err != nil {
			return err
		}
		unexpected = "null"
	case b == 't':
		r.index++
		if err := r.ident("rue"); err != nil {
			return err
		}
		unexpected = "boolean `true`"
	case b == 'f':
		r.index++
		if err := r.ident("alse"); err != nil {
			return err
		}
		unexpected = "boolean `false`"
	case b == '-' || isDigit(b):
		if b == '-' {
			r.index++
		}
		number, err := r.parseInteger(b != '-')
		if err != nil {
			return err
		}
		unexpected = number.unexpected()
	case b == '"':
		r.index++
		text, err := r.parseString()
		if err != nil {
			return err
		}
		unexpected = "string " + rustDebugString(text)
	case b == '[':
		unexpected = "sequence"
	case b == '{':
		unexpected = "map"
	default:
		return r.peekError(codeValue)
	}
	return r.fix(dataError("invalid type: " + unexpected + ", expected " + expected))
}

// rustDebugString quotes s as Rust's Debug for str does. Go's tables stand
// in for Rust's printable and grapheme-extend tables.
func rustDebugString(s string) string {
	var out strings.Builder
	out.WriteByte('"')
	for _, c := range s {
		switch {
		case c == '\t':
			out.WriteString(`\t`)
		case c == '\r':
			out.WriteString(`\r`)
		case c == '\n':
			out.WriteString(`\n`)
		case c == '\\':
			out.WriteString(`\\`)
		case c == '"':
			out.WriteString(`\"`)
		case c == 0:
			out.WriteString(`\0`)
		case c == ' ' || (unicode.IsPrint(c) && !unicode.In(c, unicode.Mn, unicode.Me) && c != 0x200C):
			out.WriteRune(c)
		default:
			out.WriteString(`\u{` + strconv.FormatInt(int64(c), 16) + `}`)
		}
	}
	out.WriteByte('"')
	return out.String()
}

// value is a Deserialize call on the value at chain.
func (r *serdeReader) value(t reflect.Type, chain *serdeChain) *serdeError {
	return r.value1(serdeShapeOf(t), chain).track(chain)
}

func (r *serdeReader) value1(shape *serdeShape, chain *serdeChain) *serdeError {
	switch shape.kind {
	case shapeOption:
		if b, ok := r.whitespace(); ok && b == 'n' {
			r.index++
			return r.ident("ull")
		}
		return r.value1(shape.elem, chain)
	case shapeAny:
		_, err := r.content(chain)
		return err
	case shapeBool:
		b, ok := r.whitespace()
		switch {
		case !ok:
			return r.peekError(codeEOFValue)
		case b == 't':
			r.index++
			return r.ident("rue")
		case b == 'f':
			r.index++
			return r.ident("alse")
		}
		return r.invalidType(shape.expected)
	case shapeString, shapeCustom:
		b, ok := r.whitespace()
		if !ok {
			return r.peekError(codeEOFValue)
		}
		if b != '"' {
			return r.invalidType(shape.expected)
		}
		r.index++
		text, err := r.parseString()
		if err != nil || shape.kind == shapeString {
			return err
		}
		if message := shape.parse(text); message != "" {
			return dataError(message)
		}
		return nil
	case shapeInt, shapeFloat:
		b, ok := r.whitespace()
		if !ok {
			return r.peekError(codeEOFValue)
		}
		if b != '-' && !isDigit(b) {
			return r.invalidType(shape.expected)
		}
		if b == '-' {
			r.index++
		}
		number, err := r.parseInteger(b != '-')
		if err != nil {
			return err
		}
		if message := shape.number(number); message != "" {
			return r.fix(dataError(message))
		}
		return nil
	case shapeEnum:
		return r.enum(shape, chain)
	case shapeTagged:
		return r.tagged(shape, chain)
	case shapeSeq:
		b, ok := r.whitespace()
		if !ok {
			return r.peekError(codeEOFValue)
		}
		if b != '[' {
			return r.invalidType(shape.expected)
		}
		return r.sequence(chain, func(more func() (bool, *serdeError)) *serdeError {
			for i := 0; ; i++ {
				ok, err := more()
				if err != nil || !ok {
					return err
				}
				if err := r.value1(shape.elem, chain.seq(i)).track(chain.seq(i)); err != nil {
					return err
				}
			}
		})
	case shapeMap:
		b, ok := r.whitespace()
		if !ok {
			return r.peekError(codeEOFValue)
		}
		if b != '{' {
			return r.invalidType(shape.expected)
		}
		return r.object(chain, func(key string) *serdeError {
			if err := r.colon(); err != nil {
				return err.track(chain)
			}
			return r.value1(shape.elem, chain.field(key)).track(chain.field(key))
		}, nil)
	case shapeStruct:
		return r.structValue(shape, chain)
	}
	return nil
}

// sequence reads an array as serde_json's deserialize_seq does, from the
// opening bracket, with visit for the visitor. more is SeqAccess's check for
// a next element.
func (r *serdeReader) sequence(chain *serdeChain, visit func(more func() (bool, *serdeError)) *serdeError) *serdeError {
	if err := r.enter(); err != nil {
		return err
	}
	first := true
	more := func() (bool, *serdeError) {
		b, ok := r.whitespace()
		switch {
		case !ok:
			return false, r.peekError(codeEOFList)
		case b == ']':
			return false, nil
		case first:
			first = false
			return true, nil
		case b == ',':
			r.index++
			b, ok := r.whitespace()
			switch {
			case !ok:
				return false, r.peekError(codeEOFValue)
			case b == ']':
				return false, r.peekError(codeTrailingComma)
			}
			return true, nil
		}
		return false, r.peekError(codeListCommaOrEnd)
	}
	err := visit(more)
	r.leave()
	endErr := r.endSeq()
	if err != nil {
		return r.fix(err)
	}
	return endErr
}

func (r *serdeReader) endSeq() *serdeError {
	b, ok := r.whitespace()
	switch {
	case !ok:
		return r.peekError(codeEOFList)
	case b == ']':
		r.index++
		return nil
	case b == ',':
		r.index++
		if b, ok := r.whitespace(); ok && b == ']' {
			return r.peekError(codeTrailingComma)
		}
	}
	return r.peekError(codeTrailingChars)
}

// object reads an object as serde_json's deserialize_map does, from the
// opening brace. entry reads the value after the colon. after runs once the
// keys are read, inside the visitor.
func (r *serdeReader) object(chain *serdeChain, entry func(key string) *serdeError, after func() *serdeError) *serdeError {
	if err := r.enter(); err != nil {
		return err
	}
	err := r.entries(chain, entry)
	if err == nil && after != nil {
		err = after()
	}
	r.leave()
	endErr := r.endMap()
	if err != nil {
		return r.fix(err)
	}
	return endErr
}

func (r *serdeReader) entries(chain *serdeChain, entry func(key string) *serdeError) *serdeError {
	for first := true; ; first = false {
		b, ok := r.whitespace()
		switch {
		case !ok:
			return r.peekError(codeEOFObject).track(chain.unknown())
		case b == '}':
			return nil
		case first:
			if b != '"' {
				return r.peekError(codeKeyNotString).track(chain.unknown())
			}
		case b == ',':
			r.index++
			b, ok := r.whitespace()
			switch {
			case !ok:
				return r.peekError(codeEOFValue).track(chain.unknown())
			case b == '}':
				return r.peekError(codeTrailingComma).track(chain.unknown())
			case b != '"':
				return r.peekError(codeKeyNotString).track(chain.unknown())
			}
		default:
			return r.peekError(codeObjectCommaOrEnd).track(chain.unknown())
		}
		r.index++
		key, err := r.parseString()
		if err != nil {
			return err.track(chain.unknown())
		}
		if err := entry(key); err != nil {
			return err
		}
	}
}

// colon is serde_json's parse_object_colon, before a value.
func (r *serdeReader) colon() *serdeError {
	b, ok := r.whitespace()
	switch {
	case !ok:
		return r.peekError(codeEOFObject)
	case b != ':':
		return r.peekError(codeColon)
	}
	r.index++
	return nil
}

func (r *serdeReader) endMap() *serdeError {
	b, ok := r.whitespace()
	switch {
	case !ok:
		return r.peekError(codeEOFObject)
	case b == '}':
		r.index++
		return nil
	case b == ',':
		return r.peekError(codeTrailingComma)
	}
	return r.peekError(codeTrailingChars)
}

// structValue is a derived Deserialize for a struct: serde_json's
// deserialize_struct, or deserialize_map for a struct with a flattened field.
func (r *serdeReader) structValue(shape *serdeShape, chain *serdeChain) *serdeError {
	b, ok := r.whitespace()
	switch {
	case !ok:
		return r.peekError(codeEOFValue)
	case b == '[' && !shape.flattens:
		open, edits := r.index, len(r.edits)
		err := r.sequence(chain, func(more func() (bool, *serdeError)) *serdeError {
			for i, field := range shape.fields {
				ok, err := more()
				if err != nil {
					return err
				}
				if !ok {
					if field.defaults {
						continue
					}
					return dataError(shape.invalidLength(i))
				}
				key, _ := json.Marshal(field.key)
				r.edits = append(r.edits, serdeEdit{r.index, r.index, string(key) + ":"})
				if err := r.value1(field.shape, chain.seq(i)).track(chain.seq(i)); err != nil {
					return err
				}
			}
			return nil
		})
		if err == nil {
			r.edits = slices.Insert(r.edits, edits, serdeEdit{open, open + 1, "{"})
			r.edits = append(r.edits, serdeEdit{r.index - 1, r.index, "}"})
		}
		return err
	case b == '{':
		seen := make([]bool, len(shape.fields))
		var collected []contentEntry
		entry := func(key string) *serdeError {
			at := chain.field(key)
			i := shape.field(key)
			switch {
			case i >= 0:
				if seen[i] {
					return dataError("duplicate field `" + key + "`")
				}
				seen[i] = true
				if err := r.colon(); err != nil {
					return err.track(chain)
				}
				return r.value1(shape.fields[i].shape, at).track(at)
			case shape.flattens:
				if err := r.colon(); err != nil {
					return err.track(chain)
				}
				value, err := r.content(at)
				collected = append(collected, contentEntry{key: key, value: value})
				return err.track(at)
			}
			if err := r.colon(); err != nil {
				return err.track(chain)
			}
			return r.ignoreValue().track(at)
		}
		return r.object(chain, entry, func() *serdeError {
			for i, field := range shape.fields {
				if field.flatten {
					if message := checkFlattened(field.shape, collected); message != "" {
						return dataError(message)
					}
				} else if !seen[i] && !field.optional() {
					return dataError("missing field `" + field.key + "`")
				}
			}
			return nil
		})
	}
	return r.invalidType(shape.expected)
}

// enum is serde_json's deserialize_enum for an enum of unit variants.
func (r *serdeReader) enum(shape *serdeShape, chain *serdeChain) *serdeError {
	b, ok := r.whitespace()
	switch {
	case !ok:
		return r.peekError(codeEOFValue)
	case b == '"':
		r.index++
		text, err := r.parseString()
		if err != nil {
			return err
		}
		if message := shape.variant(text); message != "" {
			return r.fix(dataError(message))
		}
		return nil
	case b != '{':
		return r.peekError(codeValue)
	}
	open := r.index
	if err := r.enter(); err != nil {
		return err
	}
	b, ok = r.whitespace()
	switch {
	case !ok:
		return r.peekError(codeEOFObject)
	case b == '}':
		return r.peekError(codeValue)
	case b != '"':
		return r.peekError(codeKeyNotString)
	}
	r.index++
	variant, err := r.parseString()
	if err != nil {
		return err
	}
	if message := shape.variant(variant); message != "" {
		return r.fix(dataError(message))
	}
	if err := r.colon(); err != nil {
		return err
	}
	at := chain.field(variant)
	b, ok = r.whitespace()
	switch {
	case !ok:
		return r.peekError(codeEOFValue).track(at)
	case b != 'n':
		return r.invalidType("unit").track(at)
	}
	r.index++
	if err := r.ident("ull"); err != nil {
		return err.track(at)
	}
	r.leave()
	b, ok = r.whitespace()
	switch {
	case !ok:
		return r.errorAt(codeEOFObject)
	case b != '}':
		return r.errorAt(codeValue)
	}
	r.index++
	quoted, _ := json.Marshal(variant)
	r.edits = append(r.edits, serdeEdit{open, r.index, string(quoted)})
	return nil
}

// tagged is serde's internally tagged enum: serde_json's deserialize_any
// buffers the object, with the tag read as a variant name, and the variant's
// fields are then read from the buffer.
func (r *serdeReader) tagged(shape *serdeShape, chain *serdeChain) *serdeError {
	b, ok := r.whitespace()
	if !ok {
		return r.peekError(codeEOFValue)
	}
	var variant *serdeShape
	var rest contentValue
	switch b {
	case '[':
		err := r.sequence(chain, func(more func() (bool, *serdeError)) *serdeError {
			ok, err := more()
			if err != nil {
				return err
			}
			if !ok {
				return dataError("missing field `" + shape.tag + "`")
			}
			at := chain.seq(0)
			if variant, err = r.variantName(shape, at); err != nil {
				return err.track(at)
			}
			rest = contentValue{kind: 'a'}
			for i := 1; ; i++ {
				ok, err := more()
				if err != nil || !ok {
					return err
				}
				item, err := r.content(chain.seq(i))
				if err != nil {
					return err.track(chain.seq(i))
				}
				rest.items = append(rest.items, item)
			}
		})
		if err != nil {
			return err
		}
	case '{':
		rest = contentValue{kind: 'o'}
		err := r.object(chain, func(key string) *serdeError {
			at := chain.field(key)
			if key == shape.tag {
				if variant != nil {
					return dataError("duplicate field `" + key + "`")
				}
				if err := r.colon(); err != nil {
					return err.track(chain)
				}
				var err *serdeError
				variant, err = r.variantName(shape, at)
				return err.track(at)
			}
			if err := r.colon(); err != nil {
				return err.track(chain)
			}
			value, err := r.content(at)
			rest.entries = append(rest.entries, contentEntry{key: key, value: value})
			return err.track(at)
		}, func() *serdeError {
			if variant == nil {
				return dataError("missing field `" + shape.tag + "`")
			}
			return nil
		})
		if err != nil {
			return err
		}
	default:
		value, err := r.content(chain)
		if err != nil {
			return err
		}
		return r.fix(dataError("invalid type: " + value.unexpected() + ", expected " + shape.expected))
	}
	if message := checkContent(variant, rest); message != "" {
		return dataError(message)
	}
	return nil
}

// variantName reads the tag of an internally tagged enum.
func (r *serdeReader) variantName(shape *serdeShape, chain *serdeChain) (*serdeShape, *serdeError) {
	b, ok := r.whitespace()
	if !ok {
		return nil, r.peekError(codeEOFValue)
	}
	if b != '"' {
		return nil, r.invalidType("variant identifier")
	}
	r.index++
	name, err := r.parseString()
	if err != nil {
		return nil, err
	}
	for i, variant := range shape.variants {
		if variant == name {
			return shape.variantShapes[i], nil
		}
	}
	return nil, r.fix(dataError(unknownVariant(name, shape.variants)))
}

// contentValue is serde's Content: a value buffered by deserialize_any.
type contentValue struct {
	kind    byte // 'n' null, 'b' bool, '#' number, 's' string, 'a' array, 'o' object
	boolean bool
	number  serdeNumber
	text    string
	items   []contentValue
	entries []contentEntry
}

type contentEntry struct {
	key   string
	value contentValue
}

func (c contentValue) unexpected() string {
	switch c.kind {
	case 'n':
		return "null"
	case 'b':
		return "boolean `" + strconv.FormatBool(c.boolean) + "`"
	case '#':
		return c.number.unexpected()
	case 's':
		return "string " + rustDebugString(c.text)
	case 'a':
		return "sequence"
	}
	return "map"
}

// content is serde_json's deserialize_any into a Value or a Content.
func (r *serdeReader) content(chain *serdeChain) (contentValue, *serdeError) {
	b, ok := r.whitespace()
	if !ok {
		return contentValue{}, r.peekError(codeEOFValue)
	}
	switch {
	case b == 'n':
		r.index++
		return contentValue{kind: 'n'}, r.ident("ull")
	case b == 't':
		r.index++
		return contentValue{kind: 'b', boolean: true}, r.ident("rue")
	case b == 'f':
		r.index++
		return contentValue{kind: 'b'}, r.ident("alse")
	case b == '-' || isDigit(b):
		if b == '-' {
			r.index++
		}
		number, err := r.parseInteger(b != '-')
		return contentValue{kind: '#', number: number}, err
	case b == '"':
		r.index++
		text, err := r.parseString()
		return contentValue{kind: 's', text: text}, err
	case b == '[':
		value := contentValue{kind: 'a'}
		err := r.sequence(chain, func(more func() (bool, *serdeError)) *serdeError {
			for i := 0; ; i++ {
				ok, err := more()
				if err != nil || !ok {
					return err
				}
				item, err := r.content(chain.seq(i))
				if err != nil {
					return err.track(chain.seq(i))
				}
				value.items = append(value.items, item)
			}
		})
		return value, err
	case b == '{':
		value := contentValue{kind: 'o'}
		err := r.object(chain, func(key string) *serdeError {
			if err := r.colon(); err != nil {
				return err.track(chain)
			}
			item, err := r.content(chain.field(key))
			value.entries = append(value.entries, contentEntry{key: key, value: item})
			return err.track(chain.field(key))
		}, nil)
		return value, err
	}
	return contentValue{}, r.peekError(codeValue)
}

// checkContent is serde's ContentDeserializer: a buffered value read into
// shape. Its errors have no position and no path of their own.
func checkContent(shape *serdeShape, value contentValue) string {
	switch shape.kind {
	case shapeOption:
		if value.kind == 'n' {
			return ""
		}
		return checkContent(shape.elem, value)
	case shapeAny:
		return ""
	case shapeBool:
		if value.kind == 'b' {
			return ""
		}
	case shapeString:
		if value.kind == 's' {
			return ""
		}
	case shapeCustom:
		if value.kind == 's' {
			return shape.parse(value.text)
		}
	case shapeInt, shapeFloat:
		if value.kind == '#' {
			return shape.number(value.number)
		}
	case shapeEnum:
		switch {
		case value.kind == 's':
			return shape.variant(value.text)
		case value.kind == 'o' && len(value.entries) == 1:
			if message := shape.variant(value.entries[0].key); message != "" {
				return message
			}
			if unit := value.entries[0].value; unit.kind != 'n' {
				return "invalid type: " + unit.unexpected() + ", expected unit"
			}
			return ""
		case value.kind == 'o':
			return "invalid value: map, expected map with a single key"
		}
		return "invalid type: " + value.unexpected() + ", expected string or map"
	case shapeTagged:
		return checkTaggedContent(shape, value)
	case shapeSeq:
		if value.kind == 'a' {
			for _, item := range value.items {
				if message := checkContent(shape.elem, item); message != "" {
					return message
				}
			}
			return ""
		}
	case shapeMap:
		if value.kind == 'o' {
			for _, entry := range value.entries {
				if message := checkContent(shape.elem, entry.value); message != "" {
					return message
				}
			}
			return ""
		}
	case shapeStruct:
		switch {
		case value.kind == 'a' && !shape.flattens:
			for i, field := range shape.fields {
				if i >= len(value.items) {
					if field.defaults {
						continue
					}
					return shape.invalidLength(i)
				}
				if message := checkContent(field.shape, value.items[i]); message != "" {
					return message
				}
			}
			if len(value.items) > len(shape.fields) {
				// serde's SeqDeserializer::end
				expected := strconv.Itoa(len(shape.fields)) + " elements in sequence"
				if len(shape.fields) == 1 {
					expected = "1 element in sequence"
				}
				return "invalid length " + strconv.Itoa(len(value.items)) + ", expected " + expected
			}
			return ""
		case value.kind == 'o':
			return checkStructEntries(shape, value.entries)
		}
	}
	return "invalid type: " + value.unexpected() + ", expected " + shape.expected
}

// checkStructEntries is a derived visit_map over buffered entries.
func checkStructEntries(shape *serdeShape, entries []contentEntry) string {
	seen := make([]bool, len(shape.fields))
	var collected []contentEntry
	for _, entry := range entries {
		i := shape.field(entry.key)
		switch {
		case i >= 0:
			if seen[i] {
				return "duplicate field `" + entry.key + "`"
			}
			seen[i] = true
			if message := checkContent(shape.fields[i].shape, entry.value); message != "" {
				return message
			}
		case shape.flattens:
			collected = append(collected, entry)
		}
	}
	for i, field := range shape.fields {
		if field.flatten {
			if message := checkFlattened(field.shape, collected); message != "" {
				return message
			}
		} else if !seen[i] && !field.optional() {
			return "missing field `" + field.key + "`"
		}
	}
	return ""
}

// checkFlattened is serde's FlatMapDeserializer: a flattened struct reads the
// entries its outer struct did not take, in order.
func checkFlattened(shape *serdeShape, entries []contentEntry) string {
	var own []contentEntry
	for _, entry := range entries {
		if shape.flattens || shape.field(entry.key) >= 0 {
			own = append(own, entry)
		}
	}
	return checkStructEntries(shape, own)
}

func checkTaggedContent(shape *serdeShape, value contentValue) string {
	var variant *serdeShape
	var rest contentValue
	variantOf := func(name contentValue) string {
		if name.kind != 's' {
			return "invalid type: " + name.unexpected() + ", expected variant identifier"
		}
		for i, candidate := range shape.variants {
			if candidate == name.text {
				variant = shape.variantShapes[i]
				return ""
			}
		}
		return unknownVariant(name.text, shape.variants)
	}
	switch value.kind {
	case 'a':
		if len(value.items) == 0 {
			return "missing field `" + shape.tag + "`"
		}
		if message := variantOf(value.items[0]); message != "" {
			return message
		}
		rest = contentValue{kind: 'a', items: value.items[1:]}
	case 'o':
		rest = contentValue{kind: 'o'}
		for _, entry := range value.entries {
			if entry.key != shape.tag {
				rest.entries = append(rest.entries, entry)
				continue
			}
			if variant != nil {
				return "duplicate field `" + entry.key + "`"
			}
			if message := variantOf(entry.value); message != "" {
				return message
			}
		}
		if variant == nil {
			return "missing field `" + shape.tag + "`"
		}
	default:
		return "invalid type: " + value.unexpected() + ", expected " + shape.expected
	}
	return checkContent(variant, rest)
}

func unknownVariant(name string, variants []string) string {
	return "unknown variant `" + name + "`, " + expectedOneOf(variants)
}

// expectedOneOf is serde's OneOf.
func expectedOneOf(names []string) string {
	switch len(names) {
	case 0:
		return "there are no variants"
	case 1:
		return "expected `" + names[0] + "`"
	case 2:
		return "expected `" + names[0] + "` or `" + names[1] + "`"
	}
	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = "`" + name + "`"
	}
	return "expected one of " + strings.Join(quoted, ", ")
}

type shapeKind int

const (
	shapeAny shapeKind = iota
	shapeOption
	shapeBool
	shapeString
	shapeInt
	shapeFloat
	shapeSeq
	shapeMap
	shapeStruct
	shapeEnum
	shapeTagged
	shapeCustom
)

// serdeShape is what serde knows of a Rust type: how it reads and the words
// of its errors.
type serdeShape struct {
	kind     shapeKind
	expected string      // serde's Expected, as in "expected a string"
	elem     *serdeShape // Option, Vec, and map values

	// Integers: the range.
	signed   bool
	min, max int64
	umax     uint64

	// Structs.
	fields   []serdeField
	flattens bool
	name     string

	// Enums of unit variants and internally tagged enums.
	variants      []string
	variantShapes []*serdeShape
	tag           string

	// Types that parse a string.
	parser reflect.Type
}

type serdeField struct {
	key      string
	shape    *serdeShape
	option   bool // a pointer: absent is None
	defaults bool // #[serde(default)]: absent is the default
	flatten  bool
}

func (f serdeField) optional() bool { return f.option || f.defaults }

func (s *serdeShape) field(key string) int {
	for i, field := range s.fields {
		if !field.flatten && field.key == key {
			return i
		}
	}
	return -1
}

func (s *serdeShape) invalidLength(n int) string {
	elements := " elements"
	if len(s.fields) == 1 {
		elements = " element"
	}
	return "invalid length " + strconv.Itoa(n) + ", expected struct " + s.name + " with " + strconv.Itoa(len(s.fields)) + elements
}

func (s *serdeShape) variant(name string) string {
	for _, variant := range s.variants {
		if variant == name {
			return ""
		}
	}
	return unknownVariant(name, s.variants)
}

// number is the integer and float visitors of serde for a parsed number.
func (s *serdeShape) number(n serdeNumber) string {
	if s.kind == shapeFloat {
		return ""
	}
	switch n.kind {
	case 'u':
		if n.u <= s.umax {
			return ""
		}
	case 'i':
		if n.i >= s.min {
			return ""
		}
	default:
		return "invalid type: " + n.unexpected() + ", expected " + s.expected
	}
	return "invalid value: " + n.unexpected() + ", expected " + s.expected
}

// parse runs the type's own parser on text, as a Rust Deserialize that reads
// a String and then parses it.
func (s *serdeShape) parse(text string) string {
	target := reflect.New(s.parser).Interface()
	var err error
	if unmarshaler, ok := target.(json.Unmarshaler); ok {
		quoted, _ := json.Marshal(text)
		err = unmarshaler.UnmarshalJSON(quoted)
	} else {
		err = target.(encoding.TextUnmarshaler).UnmarshalText([]byte(text))
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

var (
	serdeShapes          sync.Map // reflect.Type -> *serdeShape
	serdeEnumType        = reflect.TypeFor[SerdeEnum]()
	serdeTaggedType      = reflect.TypeFor[SerdeTagged]()
	jsonUnmarshalerType  = reflect.TypeFor[json.Unmarshaler]()
	textUnmarshalerType  = reflect.TypeFor[encoding.TextUnmarshaler]()
	rawMessageType       = reflect.TypeFor[json.RawMessage]()
	serdeIntegerNames    = map[string]bool{"u8": true, "u16": true, "u32": true, "u64": true, "usize": true, "i8": true, "i16": true, "i32": true, "i64": true, "isize": true}
	serdeShapesBuildLock sync.Mutex
)

func serdeShapeOf(t reflect.Type) *serdeShape {
	if shape, ok := serdeShapes.Load(t); ok {
		return shape.(*serdeShape)
	}
	serdeShapesBuildLock.Lock()
	defer serdeShapesBuildLock.Unlock()
	return buildSerdeShape(t, "", map[reflect.Type]*serdeShape{})
}

// buildSerdeShape describes t. integer names the Rust integer type of a field
// with a serde tag. building holds the structs under construction, for types
// that contain themselves.
func buildSerdeShape(t reflect.Type, integer string, building map[reflect.Type]*serdeShape) *serdeShape {
	if integer == "" {
		if shape, ok := serdeShapes.Load(t); ok {
			return shape.(*serdeShape)
		}
		if shape, ok := building[t]; ok {
			return shape
		}
	}
	shape := &serdeShape{}
	store := func() *serdeShape {
		if integer == "" {
			serdeShapes.Store(t, shape)
		}
		return shape
	}
	pointer := reflect.PointerTo(t)
	if as, ok := reflect.Zero(t).Interface().(interface{ serdeAs() reflect.Type }); ok && t.Kind() != reflect.Pointer {
		as := buildSerdeShape(as.serdeAs(), integer, building)
		if integer == "" {
			serdeShapes.Store(t, as)
		}
		return as
	}
	switch {
	case t.Kind() == reflect.Pointer:
		shape.kind = shapeOption
		shape.elem = buildSerdeShape(t.Elem(), integer, building)
		shape.expected = shape.elem.expected
		return store()
	case t.Implements(serdeEnumType) || pointer.Implements(serdeEnumType):
		shape.kind = shapeEnum
		shape.variants = reflect.New(t).Interface().(SerdeEnum).SerdeVariants()
		return store()
	case t.Implements(serdeTaggedType) || pointer.Implements(serdeTaggedType):
		shape.kind = shapeTagged
		shape.expected = "internally tagged enum " + rustTypeName(t)
		tag, variants := reflect.New(t).Interface().(SerdeTagged).SerdeTag()
		shape.tag = tag
		building[t] = shape
		for _, variant := range variants {
			fields := buildSerdeShape(reflect.TypeOf(variant.Fields), "", building)
			// serde names a variant's struct after the enum and the Rust
			// variant, the name from rename_all = "snake_case" back in
			// upper camel case.
			rustVariant := ""
			for _, word := range strings.Split(variant.Name, "_") {
				rustVariant += strings.ToUpper(word[:1]) + word[1:]
			}
			variantShape := *fields
			variantShape.name = "variant " + rustTypeName(t) + "::" + rustVariant
			variantShape.expected = "struct " + variantShape.name
			shape.variants = append(shape.variants, variant.Name)
			shape.variantShapes = append(shape.variantShapes, &variantShape)
		}
		return store()
	case t == rawMessageType || t.Kind() == reflect.Interface:
		shape.kind = shapeAny
		return store()
	case pointer.Implements(jsonUnmarshalerType) || pointer.Implements(textUnmarshalerType):
		shape.kind = shapeCustom
		shape.expected = "a string"
		shape.parser = t
		return store()
	}
	switch t.Kind() {
	case reflect.Bool:
		shape.kind, shape.expected = shapeBool, "a boolean"
	case reflect.String:
		shape.kind, shape.expected = shapeString, "a string"
	case reflect.Float32:
		shape.kind, shape.expected = shapeFloat, "f32"
	case reflect.Float64:
		shape.kind, shape.expected = shapeFloat, "f64"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		shape.kind = shapeInt
		name := integer
		if name == "" {
			name = map[reflect.Kind]string{
				reflect.Int: "i64", reflect.Int8: "i8", reflect.Int16: "i16", reflect.Int32: "i32", reflect.Int64: "i64",
				reflect.Uint: "u64", reflect.Uint8: "u8", reflect.Uint16: "u16", reflect.Uint32: "u32", reflect.Uint64: "u64", reflect.Uintptr: "u64",
			}[t.Kind()]
		}
		shape.expected = name
		bits, _ := strconv.Atoi(strings.TrimLeft(name, "iu"))
		if strings.HasSuffix(name, "size") {
			bits = 64
		}
		if name[0] == 'i' {
			shape.min, shape.umax = -1<<(bits-1), uint64(1)<<(bits-1)-1
		} else {
			shape.umax = math.MaxUint64 >> (64 - bits)
		}
	case reflect.Slice, reflect.Array:
		shape.kind, shape.expected = shapeSeq, "a sequence"
		shape.elem = buildSerdeShape(t.Elem(), "", building)
	case reflect.Map:
		shape.kind, shape.expected = shapeMap, "a map"
		shape.elem = buildSerdeShape(t.Elem(), "", building)
	case reflect.Struct:
		shape.kind = shapeStruct
		shape.name = rustTypeName(t)
		shape.expected = "struct " + shape.name
		building[t] = shape
		for i := 0; i < t.NumField(); i++ {
			field := t.Field(i)
			tag, tagged := field.Tag.Lookup("json")
			name, options, _ := strings.Cut(tag, ",")
			if field.Anonymous && (!tagged || name == "") && field.Type.Kind() == reflect.Struct {
				shape.flattens = true
				shape.fields = append(shape.fields, serdeField{shape: buildSerdeShape(field.Type, "", building), flatten: true})
				continue
			}
			if !field.IsExported() || tag == "-" {
				continue
			}
			if name == "" {
				name = field.Name
			}
			fieldInteger := field.Tag.Get("serde")
			if !serdeIntegerNames[fieldInteger] {
				fieldInteger = ""
			}
			shape.fields = append(shape.fields, serdeField{
				key:      name,
				shape:    buildSerdeShape(field.Type, fieldInteger, building),
				option:   field.Type.Kind() == reflect.Pointer,
				defaults: strings.Contains(options, "omitempty") || strings.Contains(options, "omitzero"),
			})
		}
		delete(building, t)
	}
	return store()
}

// rustTypeName is the name serde prints for a struct or enum: the serde tag
// of a blank field, or the Go name with the first letter in upper case.
func rustTypeName(t reflect.Type) string {
	if t.Kind() == reflect.Struct {
		for i := 0; i < t.NumField(); i++ {
			if field := t.Field(i); field.Name == "_" {
				if name := field.Tag.Get("serde"); name != "" {
					return name
				}
			}
		}
	}
	name := t.Name()
	if name == "" {
		return "?"
	}
	first, size := utf8.DecodeRuneInString(name)
	return string(unicode.ToUpper(first)) + name[size:]
}
