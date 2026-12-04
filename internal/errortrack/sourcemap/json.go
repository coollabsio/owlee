package sourcemap

import (
	"fmt"
	"github.com/coollabsio/owlee/internal/platform"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The source map JSON is read the way serde_json 1.0.154 (with
// float_roundtrip) deserializes sourcemap::jsontypes::RawSourceMap, so that a
// map Rust rejects is rejected here with the same text and position.

type jsonError struct {
	msg       string
	line, col int
}

func (e *jsonError) Error() string {
	if e.line == 0 {
		return e.msg
	}
	return fmt.Sprintf("%s at line %d column %d", e.msg, e.line, e.col)
}

// customError is serde_json's make_error: a message that ends in a position
// keeps it as its position.
func customError(msg string) *jsonError {
	i := strings.LastIndex(msg, " at line ")
	if i < 0 {
		return &jsonError{msg: msg}
	}
	rest := msg[i+len(" at line "):]
	line, rest := cutDigits(rest)
	after, ok := strings.CutPrefix(rest, " column ")
	if !ok {
		return &jsonError{msg: msg}
	}
	col, after := cutDigits(after)
	if after != "" {
		return &jsonError{msg: msg}
	}
	l, err1 := strconv.ParseUint(line, 10, 64)
	c, err2 := strconv.ParseUint(col, 10, 64)
	if err1 != nil || err2 != nil {
		return &jsonError{msg: msg}
	}
	return &jsonError{msg: msg[:i], line: int(l), col: int(c)}
}

func cutDigits(s string) (string, string) {
	n := 0
	for n < len(s) && s[n] >= '0' && s[n] <= '9' {
		n++
	}
	return s[:n], s[n:]
}

const (
	errEOFList        = "EOF while parsing a list"
	errEOFObject      = "EOF while parsing an object"
	errEOFString      = "EOF while parsing a string"
	errEOFValue       = "EOF while parsing a value"
	errColon          = "expected `:`"
	errListComma      = "expected `,` or `]`"
	errObjectComma    = "expected `,` or `}`"
	errIdent          = "expected ident"
	errValue          = "expected value"
	errEscape         = "invalid escape"
	errNumber         = "invalid number"
	errRange          = "number out of range"
	errControl        = "control character (\\u0000-\\u001F) found while parsing a string"
	errKey            = "key must be a string"
	errLoneSurrogate  = "lone leading surrogate in hex escape"
	errTrailingComma  = "trailing comma"
	errTrailing       = "trailing characters"
	errHexEscapeEnd   = "unexpected end of hex escape"
	errRecursionLimit = "recursion limit exceeded"
)

// unexpected is serde_json's JsonUnexpected text of a value.
type unexpected string

func unexpectedNumber(n jsonNumber) unexpected {
	switch n.kind {
	case numU64:
		return unexpected("integer `" + strconv.FormatUint(n.u, 10) + "`")
	case numI64:
		return unexpected("integer `" + strconv.FormatInt(n.i, 10) + "`")
	}
	return unexpected("floating point `" + platform.FormatF64(n.f) + "`")
}

func unexpectedString(s string) unexpected { return unexpected("string " + debugStr(s)) }

func invalidType(u unexpected, exp string) *jsonError {
	return customError(fmt.Sprintf("invalid type: %s, expected %s", u, exp))
}

func invalidValue(u unexpected, exp string) *jsonError {
	return customError(fmt.Sprintf("invalid value: %s, expected %s", u, exp))
}

type numKind uint8

const (
	numU64 numKind = iota
	numI64
	numF64
)

type jsonNumber struct {
	kind numKind
	u    uint64
	i    int64
	f    float64
}

type jsonDecoder struct {
	b     []byte
	i     int
	depth int
}

func (d *jsonDecoder) position(i int) (int, int) {
	start := 0
	line := 1
	for j := 0; j < i; j++ {
		if d.b[j] == '\n' {
			line++
			start = j + 1
		}
	}
	return line, i - start
}

func (d *jsonDecoder) err(msg string) *jsonError {
	line, col := d.position(d.i)
	return &jsonError{msg: msg, line: line, col: col}
}

func (d *jsonDecoder) peekErr(msg string) *jsonError {
	line, col := d.position(min(d.i+1, len(d.b)))
	return &jsonError{msg: msg, line: line, col: col}
}

func (d *jsonDecoder) fix(err *jsonError) *jsonError {
	if err.line == 0 {
		return d.err(err.msg)
	}
	return err
}

func (d *jsonDecoder) peek() (byte, bool) {
	if d.i < len(d.b) {
		return d.b[d.i], true
	}
	return 0, false
}

func (d *jsonDecoder) peekOrNull() byte {
	c, _ := d.peek()
	return c
}

func (d *jsonDecoder) next() (byte, bool) {
	if d.i < len(d.b) {
		d.i++
		return d.b[d.i-1], true
	}
	return 0, false
}

func (d *jsonDecoder) ws() (byte, bool) {
	for d.i < len(d.b) {
		switch c := d.b[d.i]; c {
		case ' ', '\n', '\t', '\r':
			d.i++
		default:
			return c, true
		}
	}
	return 0, false
}

func (d *jsonDecoder) parseIdent(rest string) *jsonError {
	for k := 0; k < len(rest); k++ {
		c, ok := d.next()
		if !ok {
			return d.err(errEOFValue)
		}
		if c != rest[k] {
			return d.err(errIdent)
		}
	}
	return nil
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// parseNumber is parse_integer and the functions it calls. The sign is
// already eaten.
func (d *jsonDecoder) parseNumber(positive bool) (jsonNumber, *jsonError) {
	start := d.i
	c, ok := d.next()
	if !ok {
		return jsonNumber{}, d.err(errEOFValue)
	}
	var sig uint64
	long := false
	switch {
	case c == '0':
		if isDigit(d.peekOrNull()) {
			return jsonNumber{}, d.peekErr(errNumber)
		}
	case c >= '1' && c <= '9':
		sig = uint64(c - '0')
		for isDigit(d.peekOrNull()) {
			digit := uint64(d.peekOrNull() - '0')
			if !long && (sig > (1<<64-1)/10 || sig == (1<<64-1)/10 && digit > (1<<64-1)%10) {
				long = true
			}
			d.i++
			if !long {
				sig = sig*10 + digit
			}
		}
	default:
		return jsonNumber{}, d.err(errNumber)
	}
	float := long
	zero := sig == 0 && !long
	if d.peekOrNull() == '.' {
		float = true
		d.i++
		digits := 0
		for isDigit(d.peekOrNull()) {
			if d.peekOrNull() != '0' {
				zero = false
			}
			d.i++
			digits++
		}
		if digits == 0 {
			if _, ok := d.peek(); ok {
				return jsonNumber{}, d.peekErr(errNumber)
			}
			return jsonNumber{}, d.peekErr(errEOFValue)
		}
	}
	if long {
		zero = true
		for _, c := range d.b[start:d.i] {
			if c != '0' && c != '.' {
				zero = false
			}
		}
	}
	if c := d.peekOrNull(); c == 'e' || c == 'E' {
		float = true
		d.i++
		positiveExp := true
		switch d.peekOrNull() {
		case '+':
			d.i++
		case '-':
			d.i++
			positiveExp = false
		}
		c, ok := d.next()
		if !ok {
			return jsonNumber{}, d.err(errEOFValue)
		}
		if !isDigit(c) {
			return jsonNumber{}, d.err(errNumber)
		}
		exp := int32(c - '0')
		for isDigit(d.peekOrNull()) {
			digit := int32(d.peekOrNull() - '0')
			d.i++
			if exp > (1<<31-1)/10 || exp == (1<<31-1)/10 && digit > (1<<31-1)%10 {
				if !zero && positiveExp {
					return jsonNumber{}, d.err(errRange)
				}
				for isDigit(d.peekOrNull()) {
					d.i++
				}
				if positive {
					return jsonNumber{kind: numF64}, nil
				}
				return jsonNumber{kind: numF64, f: negZero()}, nil
			}
			exp = exp*10 + digit
		}
	}
	if !float {
		if positive {
			return jsonNumber{kind: numU64, u: sig}, nil
		}
		neg := -int64(sig)
		if neg >= 0 {
			return jsonNumber{kind: numF64, f: -float64(sig)}, nil
		}
		return jsonNumber{kind: numI64, i: neg}, nil
	}
	f, _ := strconv.ParseFloat(string(d.b[start:d.i]), 64)
	if f > maxFloat64 {
		return jsonNumber{}, d.err(errRange)
	}
	if !positive {
		f = -f
	}
	return jsonNumber{kind: numF64, f: f}, nil
}

const maxFloat64 = 1.7976931348623157e308

func negZero() float64 {
	z := 0.0
	return -z
}

// parseStr reads a string whose opening quote is eaten.
func (d *jsonDecoder) parseStr() (string, *jsonError) {
	var out []byte
	start := d.i
	for {
		for d.i < len(d.b) && d.b[d.i] != '"' && d.b[d.i] != '\\' && d.b[d.i] >= 0x20 {
			d.i++
		}
		if d.i == len(d.b) {
			return "", d.err(errEOFString)
		}
		switch d.b[d.i] {
		case '"':
			if out == nil {
				s := string(d.b[start:d.i])
				d.i++
				return s, nil
			}
			out = append(out, d.b[start:d.i]...)
			d.i++
			return string(out), nil
		case '\\':
			out = append(out, d.b[start:d.i]...)
			d.i++
			var err *jsonError
			if out, err = d.parseEscape(out); err != nil {
				return "", err
			}
			start = d.i
		default:
			d.i++
			return "", d.err(errControl)
		}
	}
}

func (d *jsonDecoder) nextOrEOF() (byte, *jsonError) {
	c, ok := d.next()
	if !ok {
		return 0, d.err(errEOFString)
	}
	return c, nil
}

func (d *jsonDecoder) parseEscape(out []byte) ([]byte, *jsonError) {
	c, err := d.nextOrEOF()
	if err != nil {
		return out, err
	}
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
		n, err := d.hexEscape()
		if err != nil {
			return out, err
		}
		if n >= 0xDC00 && n <= 0xDFFF {
			return out, d.err(errLoneSurrogate)
		}
		if n < 0xD800 || n > 0xDBFF {
			return utf8.AppendRune(out, rune(n)), nil
		}
		if c, ok := d.peek(); !ok {
			return out, d.err(errEOFString)
		} else if c != '\\' {
			d.i++
			return out, d.err(errHexEscapeEnd)
		}
		d.i++
		if c, ok := d.peek(); !ok {
			return out, d.err(errEOFString)
		} else if c != 'u' {
			d.i++
			return out, d.err(errHexEscapeEnd)
		}
		d.i++
		n2, err := d.hexEscape()
		if err != nil {
			return out, err
		}
		if n2 < 0xDC00 || n2 > 0xDFFF {
			return out, d.err(errLoneSurrogate)
		}
		r := (rune(n)-0xD800)<<10 | (rune(n2) - 0xDC00) + 0x10000
		return utf8.AppendRune(out, r), nil
	}
	return out, d.err(errEscape)
}

func (d *jsonDecoder) hexEscape() (uint16, *jsonError) {
	if len(d.b)-d.i < 4 {
		d.i = len(d.b)
		return 0, d.err(errEOFString)
	}
	var n uint16
	bad := false
	for _, c := range d.b[d.i : d.i+4] {
		var v byte
		switch {
		case c >= '0' && c <= '9':
			v = c - '0'
		case c >= 'a' && c <= 'f':
			v = c - 'a' + 10
		case c >= 'A' && c <= 'F':
			v = c - 'A' + 10
		default:
			bad = true
		}
		n = n<<4 | uint16(v)
	}
	d.i += 4
	if bad {
		return 0, d.err(errEscape)
	}
	return n, nil
}

func (d *jsonDecoder) ignoreStr() *jsonError {
	for {
		for d.i < len(d.b) && d.b[d.i] != '"' && d.b[d.i] != '\\' && d.b[d.i] >= 0x20 {
			d.i++
		}
		if d.i == len(d.b) {
			return d.err(errEOFString)
		}
		switch d.b[d.i] {
		case '"':
			d.i++
			return nil
		case '\\':
			d.i++
			c, err := d.nextOrEOF()
			if err != nil {
				return err
			}
			switch c {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
			case 'u':
				if _, err := d.hexEscape(); err != nil {
					return err
				}
			default:
				return d.err(errEscape)
			}
		default:
			return d.err(errControl)
		}
	}
}

func (d *jsonDecoder) ignoreInteger() *jsonError {
	c, _ := d.next()
	switch {
	case c == '0':
		if isDigit(d.peekOrNull()) {
			return d.peekErr(errNumber)
		}
	case c >= '1' && c <= '9':
		for isDigit(d.peekOrNull()) {
			d.i++
		}
	default:
		return d.err(errNumber)
	}
	if d.peekOrNull() == '.' {
		d.i++
		digits := false
		for isDigit(d.peekOrNull()) {
			d.i++
			digits = true
		}
		if !digits {
			return d.peekErr(errNumber)
		}
	}
	if c := d.peekOrNull(); c == 'e' || c == 'E' {
		d.i++
		if c := d.peekOrNull(); c == '+' || c == '-' {
			d.i++
		}
		if c, _ := d.next(); !isDigit(c) {
			return d.err(errNumber)
		}
		for isDigit(d.peekOrNull()) {
			d.i++
		}
	}
	return nil
}

// ignoreValue is ignore_value, the reader of IgnoredAny.
func (d *jsonDecoder) ignoreValue() *jsonError {
	var stack []byte
	for {
		c, ok := d.ws()
		if !ok {
			return d.peekErr(errEOFValue)
		}
		var frame byte
		opened := false
		switch c {
		case 'n':
			d.i++
			if err := d.parseIdent("ull"); err != nil {
				return err
			}
		case 't':
			d.i++
			if err := d.parseIdent("rue"); err != nil {
				return err
			}
		case 'f':
			d.i++
			if err := d.parseIdent("alse"); err != nil {
				return err
			}
		case '-':
			d.i++
			if err := d.ignoreInteger(); err != nil {
				return err
			}
		case '"':
			d.i++
			if err := d.ignoreStr(); err != nil {
				return err
			}
		case '[', '{':
			d.i++
			frame, opened = c, true
		default:
			if isDigit(c) {
				if err := d.ignoreInteger(); err != nil {
					return err
				}
				break
			}
			return d.peekErr(errValue)
		}
		acceptComma := !opened
		if !opened {
			if len(stack) == 0 {
				return nil
			}
			frame, stack = stack[len(stack)-1], stack[:len(stack)-1]
		}
		for {
			c, ok := d.ws()
			if !ok {
				if frame == '[' {
					return d.peekErr(errEOFList)
				}
				return d.peekErr(errEOFObject)
			}
			if c == ',' && acceptComma {
				d.i++
				break
			}
			if !(c == ']' && frame == '[' || c == '}' && frame == '{') {
				if acceptComma {
					if frame == '[' {
						return d.peekErr(errListComma)
					}
					return d.peekErr(errObjectComma)
				}
				break
			}
			d.i++
			if len(stack) == 0 {
				return nil
			}
			frame, stack = stack[len(stack)-1], stack[:len(stack)-1]
			acceptComma = true
		}
		if frame == '{' {
			c, ok := d.ws()
			if !ok {
				return d.peekErr(errEOFObject)
			}
			if c != '"' {
				return d.peekErr(errKey)
			}
			d.i++
			if err := d.ignoreStr(); err != nil {
				return err
			}
			c, ok = d.ws()
			if !ok {
				return d.peekErr(errEOFObject)
			}
			if c != ':' {
				return d.peekErr(errColon)
			}
			d.i++
		}
		stack = append(stack, frame)
	}
}

func (d *jsonDecoder) enter() *jsonError {
	d.depth--
	if d.depth == 0 {
		return d.peekErr(errRecursionLimit)
	}
	return nil
}

func (d *jsonDecoder) endSeq() *jsonError {
	c, ok := d.ws()
	switch {
	case !ok:
		return d.peekErr(errEOFList)
	case c == ']':
		d.i++
		return nil
	case c == ',':
		d.i++
		if c, ok := d.ws(); ok && c == ']' {
			return d.peekErr(errTrailingComma)
		}
		return d.peekErr(errTrailing)
	}
	return d.peekErr(errTrailing)
}

func (d *jsonDecoder) endMap() *jsonError {
	c, ok := d.ws()
	switch {
	case !ok:
		return d.peekErr(errEOFObject)
	case c == '}':
		d.i++
		return nil
	case c == ',':
		return d.peekErr(errTrailingComma)
	}
	return d.peekErr(errTrailing)
}

// hasNextElement is SeqAccess::next_element_seed before the element.
func (d *jsonDecoder) hasNextElement(first *bool) (bool, *jsonError) {
	c, ok := d.ws()
	if !ok {
		return false, d.peekErr(errEOFList)
	}
	switch {
	case c == ']':
		return false, nil
	case *first:
		*first = false
		return true, nil
	case c == ',':
		d.i++
		c, ok := d.ws()
		switch {
		case !ok:
			return false, d.peekErr(errEOFValue)
		case c == ']':
			return false, d.peekErr(errTrailingComma)
		}
		return true, nil
	}
	return false, d.peekErr(errListComma)
}

// nextKey is MapAccess::next_key_seed. The key is "" and false at the end.
func (d *jsonDecoder) nextKey(first *bool) (string, bool, *jsonError) {
	c, ok := d.ws()
	if !ok {
		return "", false, d.peekErr(errEOFObject)
	}
	switch {
	case c == '}':
		return "", false, nil
	case *first:
		*first = false
		if c != '"' {
			return "", false, d.peekErr(errKey)
		}
	case c == ',':
		d.i++
		c, ok := d.ws()
		switch {
		case !ok:
			return "", false, d.peekErr(errEOFValue)
		case c == '}':
			return "", false, d.peekErr(errTrailingComma)
		case c != '"':
			return "", false, d.peekErr(errKey)
		}
	default:
		return "", false, d.peekErr(errObjectComma)
	}
	d.i++
	key, err := d.parseStr()
	return key, true, err
}

func (d *jsonDecoder) colon() *jsonError {
	c, ok := d.ws()
	switch {
	case !ok:
		return d.peekErr(errEOFObject)
	case c != ':':
		return d.peekErr(errColon)
	}
	d.i++
	return nil
}

// peekInvalidType is peek_invalid_type.
func (d *jsonDecoder) peekInvalidType(exp string) *jsonError {
	var err *jsonError
	switch c := d.peekOrNull(); {
	case c == 'n':
		d.i++
		if e := d.parseIdent("ull"); e != nil {
			return e
		}
		err = invalidType("null", exp)
	case c == 't':
		d.i++
		if e := d.parseIdent("rue"); e != nil {
			return e
		}
		err = invalidType("boolean `true`", exp)
	case c == 'f':
		d.i++
		if e := d.parseIdent("alse"); e != nil {
			return e
		}
		err = invalidType("boolean `false`", exp)
	case c == '-' || isDigit(c):
		positive := c != '-'
		if !positive {
			d.i++
		}
		n, e := d.parseNumber(positive)
		if e != nil {
			return e
		}
		err = invalidType(unexpectedNumber(n), exp)
	case c == '"':
		d.i++
		s, e := d.parseStr()
		if e != nil {
			return e
		}
		err = invalidType(unexpectedString(s), exp)
	case c == '[':
		err = invalidType("sequence", exp)
	case c == '{':
		err = invalidType("map", exp)
	default:
		err = d.peekErr(errValue)
	}
	return d.fix(err)
}

// content is the part of a serde Content value that is read later: a string,
// a number, null, or something else.
type content struct {
	kind   byte // 's', 'n' (number), 'z' (null), 'o' (other)
	str    string
	number jsonNumber
}

func (c content) unexpected() unexpected {
	switch c.kind {
	case 's':
		return unexpectedString(c.str)
	case 'n':
		return unexpectedNumber(c.number)
	case 'z':
		return "null"
	}
	return unexpected(c.str)
}

// anyValue is deserialize_any into a serde_json Value or a serde Content.
func (d *jsonDecoder) anyValue() (content, *jsonError) {
	c, ok := d.ws()
	if !ok {
		return content{}, d.peekErr(errEOFValue)
	}
	var v content
	var err *jsonError
	switch {
	case c == 'n':
		d.i++
		if err := d.parseIdent("ull"); err != nil {
			return v, err
		}
		v.kind = 'z'
	case c == 't':
		d.i++
		if err := d.parseIdent("rue"); err != nil {
			return v, err
		}
		v = content{kind: 'o', str: "boolean `true`"}
	case c == 'f':
		d.i++
		if err := d.parseIdent("alse"); err != nil {
			return v, err
		}
		v = content{kind: 'o', str: "boolean `false`"}
	case c == '-' || isDigit(c):
		if c == '-' {
			d.i++
		}
		n, err := d.parseNumber(c != '-')
		if err != nil {
			return v, err
		}
		v = content{kind: 'n', number: n}
	case c == '"':
		d.i++
		s, err := d.parseStr()
		if err != nil {
			return v, err
		}
		v = content{kind: 's', str: s}
	case c == '[':
		if err := d.enter(); err != nil {
			return v, err
		}
		d.i++
		first := true
		for {
			more, e := d.hasNextElement(&first)
			if e != nil {
				err = e
				break
			}
			if !more {
				break
			}
			if _, e := d.anyValue(); e != nil {
				err = e
				break
			}
		}
		d.depth++
		end := d.endSeq()
		if err == nil {
			err = end
		}
		v = content{kind: 'o', str: "sequence"}
	case c == '{':
		if err := d.enter(); err != nil {
			return v, err
		}
		d.i++
		first := true
		for {
			_, more, e := d.nextKey(&first)
			if e == nil && more {
				e = d.colon()
				if e == nil {
					_, e = d.anyValue()
				}
			}
			if e != nil {
				err = e
				break
			}
			if !more {
				break
			}
		}
		d.depth++
		end := d.endMap()
		if err == nil {
			err = end
		}
		v = content{kind: 'o', str: "map"}
	default:
		err = d.peekErr(errValue)
	}
	if err != nil {
		return v, d.fix(err)
	}
	return v, nil
}

// isNull is the start of deserialize_option: true when it ate a null.
func (d *jsonDecoder) isNull() (bool, *jsonError) {
	if c, ok := d.ws(); ok && c == 'n' {
		d.i++
		return true, d.parseIdent("ull")
	}
	return false, nil
}

// str is deserialize_string.
func (d *jsonDecoder) str() (string, *jsonError) {
	c, ok := d.ws()
	if !ok {
		return "", d.peekErr(errEOFValue)
	}
	if c != '"' {
		return "", d.peekInvalidType("a string")
	}
	d.i++
	return d.parseStr()
}

func (d *jsonDecoder) optStr() (*string, *jsonError) {
	if null, err := d.isNull(); null || err != nil {
		return nil, err
	}
	s, err := d.str()
	return &s, err
}

// u32 is deserialize_u32.
func (d *jsonDecoder) u32() (uint32, *jsonError) {
	c, ok := d.ws()
	if !ok {
		return 0, d.peekErr(errEOFValue)
	}
	if c != '-' && !isDigit(c) {
		return 0, d.peekInvalidType("u32")
	}
	if c == '-' {
		d.i++
	}
	n, err := d.parseNumber(c != '-')
	if err != nil {
		return 0, err
	}
	switch {
	case n.kind == numU64 && n.u <= 1<<32-1:
		return uint32(n.u), nil
	case n.kind == numI64 && n.i >= 0 && n.i <= 1<<32-1:
		return uint32(n.i), nil
	case n.kind == numF64:
		return 0, d.fix(invalidType(unexpectedNumber(n), "u32"))
	}
	return 0, d.fix(invalidValue(unexpectedNumber(n), "u32"))
}

// seq is deserialize_seq of a Vec, calling elem for each element.
func (d *jsonDecoder) seq(elem func() *jsonError) *jsonError {
	c, ok := d.ws()
	if !ok {
		return d.peekErr(errEOFValue)
	}
	if c != '[' {
		return d.peekInvalidType("a sequence")
	}
	if err := d.enter(); err != nil {
		return err
	}
	d.i++
	err := d.elements(elem)
	d.depth++
	end := d.endSeq()
	if err == nil {
		err = end
	}
	if err != nil {
		return d.fix(err)
	}
	return nil
}

func (d *jsonDecoder) elements(elem func() *jsonError) *jsonError {
	first := true
	for {
		more, err := d.hasNextElement(&first)
		if err != nil || !more {
			return err
		}
		if err := elem(); err != nil {
			return err
		}
	}
}

// structFields is a struct of serde derive without flatten: a map with the
// named fields, or a sequence of all of them in order. field reads the value
// of field i; required lists the fields that are not Option.
func (d *jsonDecoder) structFields(name string, fields []string, required []bool, field func(i int) *jsonError) *jsonError {
	c, ok := d.ws()
	if !ok {
		return d.peekErr(errEOFValue)
	}
	if c != '[' && c != '{' {
		return d.peekInvalidType("struct " + name)
	}
	if err := d.enter(); err != nil {
		return err
	}
	d.i++
	var err *jsonError
	if c == '[' {
		first := true
		for i := range fields {
			more, e := d.hasNextElement(&first)
			if e == nil && !more {
				e = customError(fmt.Sprintf("invalid length %d, expected struct %s with %d elements", i, name, len(fields)))
			}
			if e == nil {
				e = field(i)
			}
			if e != nil {
				err = e
				break
			}
		}
	} else {
		err = d.structMap(fields, required, field)
	}
	d.depth++
	var end *jsonError
	if c == '[' {
		end = d.endSeq()
	} else {
		end = d.endMap()
	}
	if err == nil {
		err = end
	}
	if err != nil {
		return d.fix(err)
	}
	return nil
}

func (d *jsonDecoder) structMap(fields []string, required []bool, field func(i int) *jsonError) *jsonError {
	seen := make([]bool, len(fields))
	first := true
	for {
		key, more, err := d.nextKey(&first)
		if err != nil {
			return err
		}
		if !more {
			break
		}
		i := indexOf(fields, key)
		if i >= 0 && seen[i] {
			return customError(fmt.Sprintf("duplicate field `%s`", fields[i]))
		}
		if err := d.colon(); err != nil {
			return err
		}
		if i < 0 {
			if err := d.ignoreValue(); err != nil {
				return err
			}
			continue
		}
		seen[i] = true
		if err := field(i); err != nil {
			return err
		}
	}
	for i := range fields {
		if required[i] && !seen[i] {
			return customError(fmt.Sprintf("missing field `%s`", fields[i]))
		}
	}
	return nil
}

func indexOf(list []string, s string) int {
	for i, v := range list {
		if v == s {
			return i
		}
	}
	return -1
}

// rawSourceMap is sourcemap::jsontypes::RawSourceMap, with the fields the
// decoder reads. A nil pointer is a missing field or null.
type rawSourceMap struct {
	sources         *[]*string
	sourceRoot      *string
	sourcesContent  *[]*string
	sections        *[]rawSection
	names           *[]string
	rangeMappings   *string
	mappings        *string
	facebookSources *[]*[]facebookScopeMapping
}

type rawSection struct {
	line, column uint32
	url          *string
	m            *rawSourceMap
}

type facebookScopeMapping struct {
	names    []string
	mappings string
}

var rawSourceMapFields = []string{
	"version", "file", "sources", "sourceRoot", "sourcesContent", "sections", "names",
	"rangeMappings", "mappings", "ignoreList", "x_facebook_offsets", "x_metro_module_paths",
	"x_facebook_sources",
}

// parseRawSourceMap is serde_json::from_slice::<RawSourceMap>.
func parseRawSourceMap(b []byte) (*rawSourceMap, error) {
	d := &jsonDecoder{b: b, depth: 128}
	m, err := d.rawSourceMap()
	if err != nil {
		return nil, err
	}
	if _, ok := d.ws(); ok {
		return nil, d.peekErr(errTrailing)
	}
	return m, nil
}

// rawSourceMap is the derived Deserialize of RawSourceMap. Its flattened
// DebugIdField makes it a map that keeps the unknown keys for later.
func (d *jsonDecoder) rawSourceMap() (*rawSourceMap, *jsonError) {
	c, ok := d.ws()
	if !ok {
		return nil, d.peekErr(errEOFValue)
	}
	if c != '{' {
		return nil, d.peekInvalidType("struct RawSourceMap")
	}
	if err := d.enter(); err != nil {
		return nil, err
	}
	d.i++
	m := &rawSourceMap{}
	err := d.rawSourceMapFields(m)
	d.depth++
	end := d.endMap()
	if err == nil {
		err = end
	}
	if err != nil {
		return nil, d.fix(err)
	}
	return m, nil
}

func (d *jsonDecoder) rawSourceMapFields(m *rawSourceMap) *jsonError {
	seen := make([]bool, len(rawSourceMapFields))
	var debugIDs []debugIDEntry
	first := true
	for {
		key, more, err := d.nextKey(&first)
		if err != nil {
			return err
		}
		if !more {
			break
		}
		i := indexOf(rawSourceMapFields, key)
		if i >= 0 && seen[i] {
			return customError(fmt.Sprintf("duplicate field `%s`", key))
		}
		if err := d.colon(); err != nil {
			return err
		}
		if i < 0 {
			v, err := d.anyValue()
			if err != nil {
				return err
			}
			if key == "debugId" || key == "debug_id" {
				debugIDs = append(debugIDs, debugIDEntry{key, v})
			}
			continue
		}
		seen[i] = true
		if err := d.rawSourceMapField(m, key); err != nil {
			return err
		}
	}
	return checkDebugIDs(debugIDs)
}

func (d *jsonDecoder) rawSourceMapField(m *rawSourceMap, key string) *jsonError {
	if null, err := d.isNull(); null || err != nil {
		return err
	}
	var err *jsonError
	switch key {
	case "version":
		_, err = d.u32()
	case "file":
		_, err = d.anyValue()
	case "sources":
		m.sources, err = d.optStrings()
	case "sourceRoot":
		m.sourceRoot, err = d.optStr()
	case "sourcesContent":
		m.sourcesContent, err = d.optStrings()
	case "sections":
		var sections []rawSection
		err = d.seq(func() *jsonError {
			s, err := d.section()
			sections = append(sections, s)
			return err
		})
		m.sections = &sections
	case "names":
		var names []string
		err = d.seq(func() *jsonError {
			v, err := d.anyValue()
			switch v.kind {
			case 's':
				names = append(names, v.str)
			case 'n':
				names = append(names, numberText(v.number))
			default:
				names = append(names, "")
			}
			return err
		})
		m.names = &names
	case "rangeMappings":
		m.rangeMappings, err = d.optStr()
	case "mappings":
		m.mappings, err = d.optStr()
	case "ignoreList":
		err = d.seq(func() *jsonError {
			_, err := d.u32()
			return err
		})
	case "x_facebook_offsets":
		err = d.seq(func() *jsonError {
			if null, err := d.isNull(); null || err != nil {
				return err
			}
			_, err := d.u32()
			return err
		})
	case "x_metro_module_paths":
		err = d.seq(func() *jsonError {
			_, err := d.str()
			return err
		})
	case "x_facebook_sources":
		var sources []*[]facebookScopeMapping
		err = d.seq(func() *jsonError {
			if null, err := d.isNull(); null || err != nil {
				sources = append(sources, nil)
				return err
			}
			var list []facebookScopeMapping
			err := d.seq(func() *jsonError {
				f, err := d.facebookScopeMapping()
				list = append(list, f)
				return err
			})
			sources = append(sources, &list)
			return err
		})
		m.facebookSources = &sources
	}
	return err
}

// numberText is the Display of a serde_json Number.
func numberText(n jsonNumber) string {
	switch n.kind {
	case numU64:
		return strconv.FormatUint(n.u, 10)
	case numI64:
		return strconv.FormatInt(n.i, 10)
	}
	return platform.FormatF64(n.f)
}

func (d *jsonDecoder) optStrings() (*[]*string, *jsonError) {
	var list []*string
	err := d.seq(func() *jsonError {
		s, err := d.optStr()
		list = append(list, s)
		return err
	})
	return &list, err
}

func (d *jsonDecoder) section() (rawSection, *jsonError) {
	var s rawSection
	err := d.structFields("RawSection", []string{"offset", "url", "map"}, []bool{true, false, false}, func(i int) *jsonError {
		switch i {
		case 0:
			return d.structFields("RawSectionOffset", []string{"line", "column"}, []bool{true, true}, func(i int) *jsonError {
				var err *jsonError
				if i == 0 {
					s.line, err = d.u32()
				} else {
					s.column, err = d.u32()
				}
				return err
			})
		case 1:
			var err *jsonError
			s.url, err = d.optStr()
			return err
		}
		if null, err := d.isNull(); null || err != nil {
			return err
		}
		var err *jsonError
		s.m, err = d.rawSourceMap()
		return err
	})
	return s, err
}

func (d *jsonDecoder) facebookScopeMapping() (facebookScopeMapping, *jsonError) {
	var f facebookScopeMapping
	err := d.structFields("FacebookScopeMapping", []string{"names", "mappings"}, []bool{true, true}, func(i int) *jsonError {
		var err *jsonError
		if i == 0 {
			f.names = []string{}
			err = d.seq(func() *jsonError {
				s, err := d.str()
				f.names = append(f.names, s)
				return err
			})
		} else {
			f.mappings, err = d.str()
		}
		return err
	})
	return f, err
}

type debugIDEntry struct {
	key   string
	value content
}

// checkDebugIDs is the Deserialize of the flattened DebugIdField over the
// keys RawSourceMap did not know.
func checkDebugIDs(entries []debugIDEntry) *jsonError {
	seen := map[string]bool{}
	for _, e := range entries {
		if seen[e.key] {
			return customError(fmt.Sprintf("duplicate field `%s`", e.key))
		}
		seen[e.key] = true
		switch e.value.kind {
		case 'z':
		case 's':
			if !validDebugID(e.value.str) {
				return invalidValue(unexpectedString(e.value.str), "DebugId")
			}
		default:
			return invalidType(e.value.unexpected(), "DebugId")
		}
	}
	return nil
}

// validDebugID is whether debugid 0.8 DebugId::from_str accepts s.
func validDebugID(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	hyphenated := len(s) > 8 && s[8] == '-'
	minLen, maxLen, uuidLen := 9, 16, 32
	if hyphenated {
		minLen, maxLen, uuidLen = 10, 17, 36
	}
	if len(s) >= minLen && len(s) <= maxLen {
		appendix := s[8:]
		if hyphenated {
			appendix = s[9:]
		}
		return hexU32(s[:8]) && hexU32(appendix)
	}
	if len(s) < uuidLen || !validUUID(s[:uuidLen]) {
		return false
	}
	appendix := s[uuidLen:]
	if appendix == "" {
		return true
	}
	if hyphenated != strings.HasPrefix(appendix, "-") {
		return false
	}
	if hyphenated {
		appendix = appendix[1:]
	}
	if len(appendix) > 8 {
		appendix = appendix[:8]
	}
	return hexU32(appendix)
}

// hexU32 is whether u32::from_str_radix(s, 16) succeeds.
func hexU32(s string) bool {
	s = strings.TrimPrefix(s, "+")
	if s == "" {
		return false
	}
	_, err := strconv.ParseUint(s, 16, 32)
	return err == nil && !strings.ContainsAny(s, "+-_")
}

func validUUID(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if len(s) == 36 && (i == 8 || i == 13 || i == 18 || i == 23) {
			if c != '-' {
				return false
			}
			continue
		}
		if !(isDigit(c) || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}
