// Package strictjson parses JSON into a Value. It accepts strict UTF-8, paired
// surrogate escapes, and nesting below 128; it keeps three number kinds and
// objects with sorted unique keys (the last duplicate wins); and its errors
// read like "expected value at line 1 column 1". Decode applies the same rules
// and returns maps and slices, for a caller that reads the document as a tree.
package strictjson

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"unicode/utf8"
)

// Kind is the variant of a Value. A number is U64 for a non-negative integer,
// I64 for a negative one, and F64 otherwise.
type Kind uint8

const (
	Null Kind = iota
	Bool
	U64
	I64
	F64
	String
	Array
	Object
)

// Value is a parsed JSON value.
type Value struct {
	Kind    Kind
	Bool    bool
	U64     uint64
	I64     int64
	F64     float64
	Str     string
	Items   []Value
	Members []Member // sorted by key, keys unique
}

// Member is one entry of an object.
type Member struct {
	Key   string
	Value Value
}

// Error is a parse error. Line 0 means no position, as for an error found in a
// value after parsing.
type Error struct {
	Msg          string
	Line, Column int
}

func (e *Error) Error() string {
	if e.Line == 0 {
		return e.Msg
	}
	return fmt.Sprintf("%s at line %d column %d", e.Msg, e.Line, e.Column)
}

// recursionLimit is the nesting depth left at the start.
const recursionLimit = 128

// Parse parses one JSON document, with only whitespace after it.
func Parse(data []byte) (Value, error) {
	p := &parser{data: data, remaining: recursionLimit}
	value, err := p.value()
	if err != nil {
		return Value{}, err
	}
	if _, ok := p.whitespace(); ok {
		return Value{}, p.peekError("trailing characters")
	}
	return value, nil
}

// Decode parses one JSON document as Parse does, with the same errors, and
// returns it as nil, bool, string, []any, or map[string]any. A number is what
// number returns for its literal, and an error of number ends the parse. In an
// object the last duplicate of a key wins.
func Decode(data []byte, number func(literal string) (any, error)) (any, error) {
	p := &parser{data: data, remaining: recursionLimit}
	value, err := p.decoded(number)
	if err != nil {
		return nil, err
	}
	if _, ok := p.whitespace(); ok {
		return nil, p.peekError("trailing characters")
	}
	return value, nil
}

type parser struct {
	data      []byte
	index     int
	remaining int
}

func (p *parser) errorAt(index int, msg string) error {
	data := p.data[:index]
	startOfLine := 0
	line := 1
	for i, b := range data {
		if b == '\n' {
			startOfLine = i + 1
			line++
		}
	}
	return &Error{Msg: msg, Line: line, Column: index - startOfLine}
}

// error positions at the last consumed byte, peekError at the next one.
func (p *parser) error(msg string) error { return p.errorAt(p.index, msg) }

func (p *parser) peekError(msg string) error {
	return p.errorAt(min(len(p.data), p.index+1), msg)
}

func (p *parser) peek() (byte, bool) {
	if p.index < len(p.data) {
		return p.data[p.index], true
	}
	return 0, false
}

func (p *parser) peekOrNull() byte {
	b, _ := p.peek()
	return b
}

func (p *parser) next() (byte, bool) {
	b, ok := p.peek()
	if ok {
		p.index++
	}
	return b, ok
}

func (p *parser) whitespace() (byte, bool) {
	for {
		b, ok := p.peek()
		if !ok {
			return 0, false
		}
		switch b {
		case ' ', '\n', '\t', '\r':
			p.index++
		default:
			return b, true
		}
	}
}

func (p *parser) value() (Value, error) {
	b, ok := p.whitespace()
	if !ok {
		return Value{}, p.peekError("EOF while parsing a value")
	}
	switch {
	case b == 'n':
		p.index++
		return Value{Kind: Null}, p.ident("ull")
	case b == 't':
		p.index++
		return Value{Kind: Bool, Bool: true}, p.ident("rue")
	case b == 'f':
		p.index++
		return Value{Kind: Bool}, p.ident("alse")
	case b == '-':
		p.index++
		return p.integer(false)
	case b >= '0' && b <= '9':
		return p.integer(true)
	case b == '"':
		p.index++
		text, err := p.str()
		return Value{Kind: String, Str: text}, err
	case b == '[':
		if p.remaining--; p.remaining == 0 {
			return Value{}, p.peekError("recursion limit exceeded")
		}
		p.index++
		value, err := p.array()
		p.remaining++
		return value, err
	case b == '{':
		if p.remaining--; p.remaining == 0 {
			return Value{}, p.peekError("recursion limit exceeded")
		}
		p.index++
		value, err := p.object()
		p.remaining++
		return value, err
	}
	return Value{}, p.peekError("expected value")
}

// decoded is value for Decode.
func (p *parser) decoded(number func(string) (any, error)) (any, error) {
	b, ok := p.whitespace()
	if !ok {
		return nil, p.peekError("EOF while parsing a value")
	}
	switch {
	case b == 'n':
		p.index++
		return nil, p.ident("ull")
	case b == 't':
		p.index++
		if err := p.ident("rue"); err != nil {
			return nil, err
		}
		return true, nil
	case b == 'f':
		p.index++
		if err := p.ident("alse"); err != nil {
			return nil, err
		}
		return false, nil
	case b == '-' || b >= '0' && b <= '9':
		start := p.index
		if b == '-' {
			p.index++
		}
		// integer checks the literal and its range. Its value is not used.
		if _, err := p.integer(b != '-'); err != nil {
			return nil, err
		}
		return number(string(p.data[start:p.index]))
	case b == '"':
		p.index++
		text, err := p.str()
		if err != nil {
			return nil, err
		}
		return text, nil
	case b == '[':
		if p.remaining--; p.remaining == 0 {
			return nil, p.peekError("recursion limit exceeded")
		}
		p.index++
		items := []any{}
		for first := true; ; first = false {
			if done, err := p.arrayItem(first); err != nil {
				return nil, err
			} else if done {
				p.remaining++
				return items, nil
			}
			item, err := p.decoded(number)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
	case b == '{':
		if p.remaining--; p.remaining == 0 {
			return nil, p.peekError("recursion limit exceeded")
		}
		p.index++
		members := map[string]any{}
		for first := true; ; first = false {
			key, done, err := p.objectKey(first)
			if err != nil {
				return nil, err
			} else if done {
				p.remaining++
				return members, nil
			}
			item, err := p.decoded(number)
			if err != nil {
				return nil, err
			}
			members[key] = item
		}
	}
	return nil, p.peekError("expected value")
}

func (p *parser) ident(rest string) error {
	for i := 0; i < len(rest); i++ {
		b, ok := p.next()
		if !ok {
			return p.error("EOF while parsing a value")
		}
		if b != rest[i] {
			return p.error("expected ident")
		}
	}
	return nil
}

func (p *parser) array() (Value, error) {
	items := []Value{}
	for first := true; ; first = false {
		if done, err := p.arrayItem(first); err != nil {
			return Value{}, err
		} else if done {
			return Value{Kind: Array, Items: items}, nil
		}
		item, err := p.value()
		if err != nil {
			return Value{}, err
		}
		items = append(items, item)
	}
}

// arrayItem moves to the next item of an array, after its `[`. It reports
// done at the `]`.
func (p *parser) arrayItem(first bool) (done bool, err error) {
	b, ok := p.whitespace()
	if !ok {
		return false, p.peekError("EOF while parsing a list")
	}
	if b == ']' {
		p.index++
		return true, nil
	}
	if !first {
		if b != ',' {
			return false, p.peekError("expected `,` or `]`")
		}
		p.index++
		b, ok = p.whitespace()
		if !ok {
			return false, p.peekError("EOF while parsing a value")
		}
		if b == ']' {
			return false, p.peekError("trailing comma")
		}
	}
	return false, nil
}

func (p *parser) object() (Value, error) {
	members := map[string]Value{}
	for first := true; ; first = false {
		key, done, err := p.objectKey(first)
		if err != nil {
			return Value{}, err
		} else if done {
			return Value{Kind: Object, Members: sortMembers(members)}, nil
		}
		item, err := p.value()
		if err != nil {
			return Value{}, err
		}
		members[key] = item
	}
}

// objectKey reads the next key of an object and its `:`, after the `{`. It
// reports done at the `}`.
func (p *parser) objectKey(first bool) (key string, done bool, err error) {
	b, ok := p.whitespace()
	if !ok {
		return "", false, p.peekError("EOF while parsing an object")
	}
	if b == '}' {
		p.index++
		return "", true, nil
	}
	if first {
		if b != '"' {
			return "", false, p.peekError("key must be a string")
		}
	} else {
		if b != ',' {
			return "", false, p.peekError("expected `,` or `}`")
		}
		p.index++
		b, ok = p.whitespace()
		switch {
		case !ok:
			return "", false, p.peekError("EOF while parsing a value")
		case b == '}':
			return "", false, p.peekError("trailing comma")
		case b != '"':
			return "", false, p.peekError("key must be a string")
		}
	}
	p.index++
	if key, err = p.str(); err != nil {
		return "", false, err
	}
	b, ok = p.whitespace()
	if !ok {
		return "", false, p.peekError("EOF while parsing an object")
	}
	if b != ':' {
		return "", false, p.peekError("expected `:`")
	}
	p.index++
	return key, false, nil
}

func sortMembers(members map[string]Value) []Member {
	out := make([]Member, 0, len(members))
	for key, value := range members {
		out = append(out, Member{key, value})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// str reads a string after its opening quote. A string without an escape is
// read from the input in place.
func (p *parser) str() (string, error) {
	var scratch []byte
	escaped := false
	start := p.index
	for {
		for p.index < len(p.data) {
			b := p.data[p.index]
			if b == '"' || b == '\\' || b < 0x20 {
				break
			}
			p.index++
		}
		if p.index == len(p.data) {
			return "", p.error("EOF while parsing a string")
		}
		switch p.data[p.index] {
		case '"':
			text := p.data[start:p.index]
			if escaped {
				scratch = append(scratch, text...)
				text = scratch
			}
			p.index++
			if !utf8.Valid(text) {
				valid := validPrefix(text)
				line, column := p.position(p.index)
				return "", &Error{Msg: "invalid unicode code point", Line: line, Column: max(0, column-(len(text)-valid))}
			}
			return string(text), nil
		case '\\':
			scratch = append(scratch, p.data[start:p.index]...)
			escaped = true
			p.index++
			var err error
			if scratch, err = p.escape(scratch); err != nil {
				return "", err
			}
			start = p.index
		default:
			p.index++
			return "", p.error("control character (\\u0000-\\u001F) found while parsing a string")
		}
	}
}

func (p *parser) position(index int) (int, int) {
	err := p.errorAt(index, "").(*Error)
	return err.Line, err.Column
}

func validPrefix(data []byte) int {
	valid := 0
	for valid < len(data) {
		r, size := utf8.DecodeRune(data[valid:])
		if r == utf8.RuneError && size <= 1 {
			break
		}
		valid += size
	}
	return valid
}

func (p *parser) escape(scratch []byte) ([]byte, error) {
	b, ok := p.next()
	if !ok {
		return nil, p.error("EOF while parsing a string")
	}
	switch b {
	case '"', '\\', '/':
		return append(scratch, b), nil
	case 'b':
		return append(scratch, '\b'), nil
	case 'f':
		return append(scratch, '\f'), nil
	case 'n':
		return append(scratch, '\n'), nil
	case 'r':
		return append(scratch, '\r'), nil
	case 't':
		return append(scratch, '\t'), nil
	case 'u':
		return p.unicodeEscape(scratch)
	}
	return nil, p.error("invalid escape")
}

func (p *parser) hexEscape() (rune, error) {
	if len(p.data)-p.index < 4 {
		p.index = len(p.data)
		return 0, p.error("EOF while parsing a string")
	}
	digits := p.data[p.index : p.index+4]
	p.index += 4
	value, err := strconv.ParseUint(string(digits), 16, 16)
	if err != nil || digits[0] == '+' || digits[0] == '-' {
		return 0, p.error("invalid escape")
	}
	return rune(value), nil
}

func (p *parser) unicodeEscape(scratch []byte) ([]byte, error) {
	n, err := p.hexEscape()
	if err != nil {
		return nil, err
	}
	if n >= 0xDC00 && n <= 0xDFFF {
		return nil, p.error("lone leading surrogate in hex escape")
	}
	if n < 0xD800 || n > 0xDBFF {
		return utf8.AppendRune(scratch, n), nil
	}
	for _, want := range []byte{'\\', 'u'} {
		b, ok := p.peek()
		if !ok {
			return nil, p.error("EOF while parsing a string")
		}
		p.index++
		if b != want {
			return nil, p.error("unexpected end of hex escape")
		}
	}
	n2, err := p.hexEscape()
	if err != nil {
		return nil, err
	}
	if n2 < 0xDC00 || n2 > 0xDFFF {
		return nil, p.error("lone leading surrogate in hex escape")
	}
	return utf8.AppendRune(scratch, ((n-0xD800)<<10|(n2-0xDC00))+0x10000), nil
}

func overflowsU64(significand, digit uint64) bool {
	return significand >= math.MaxUint64/10 && (significand > math.MaxUint64/10 || digit > math.MaxUint64%10)
}

func (p *parser) integer(positive bool) (Value, error) {
	b, ok := p.next()
	if !ok {
		return Value{}, p.error("EOF while parsing a value")
	}
	switch {
	case b == '0':
		if c := p.peekOrNull(); c >= '0' && c <= '9' {
			return Value{}, p.peekError("invalid number")
		}
		return p.number(positive, 0)
	case b >= '1' && b <= '9':
		significand := uint64(b - '0')
		for {
			c := p.peekOrNull()
			if c < '0' || c > '9' {
				return p.number(positive, significand)
			}
			digit := uint64(c - '0')
			if overflowsU64(significand, digit) {
				return p.float(p.longInteger(positive, significand))
			}
			p.index++
			significand = significand*10 + digit
		}
	}
	return Value{}, p.error("invalid number")
}

func (p *parser) float(value float64, err error) (Value, error) {
	return Value{Kind: F64, F64: value}, err
}

func (p *parser) number(positive bool, significand uint64) (Value, error) {
	switch p.peekOrNull() {
	case '.':
		return p.float(p.decimal(positive, significand, 0))
	case 'e', 'E':
		return p.float(p.exponent(positive, significand, 0))
	}
	if positive {
		return Value{Kind: U64, U64: significand}, nil
	}
	negative := -int64(significand)
	if negative >= 0 {
		// An underflow, or -0.
		return Value{Kind: F64, F64: -float64(significand)}, nil
	}
	return Value{Kind: I64, I64: negative}, nil
}

func (p *parser) longInteger(positive bool, significand uint64) (float64, error) {
	exponent := int32(0)
	for {
		switch c := p.peekOrNull(); {
		case c >= '0' && c <= '9':
			p.index++
			exponent++
		case c == '.':
			return p.decimal(positive, significand, exponent)
		case c == 'e' || c == 'E':
			return p.exponent(positive, significand, exponent)
		default:
			return p.fromParts(positive, significand, exponent)
		}
	}
}

func (p *parser) decimal(positive bool, significand uint64, before int32) (float64, error) {
	p.index++
	after := int32(0)
	for {
		c := p.peekOrNull()
		if c < '0' || c > '9' {
			break
		}
		digit := uint64(c - '0')
		if overflowsU64(significand, digit) {
			for c := p.peekOrNull(); c >= '0' && c <= '9'; c = p.peekOrNull() {
				p.index++
			}
			if c := p.peekOrNull(); c == 'e' || c == 'E' {
				return p.exponent(positive, significand, before+after)
			}
			return p.fromParts(positive, significand, before+after)
		}
		p.index++
		significand = significand*10 + digit
		after--
	}
	if after == 0 {
		if _, ok := p.peek(); ok {
			return 0, p.peekError("invalid number")
		}
		return 0, p.peekError("EOF while parsing a value")
	}
	if c := p.peekOrNull(); c == 'e' || c == 'E' {
		return p.exponent(positive, significand, before+after)
	}
	return p.fromParts(positive, significand, before+after)
}

func (p *parser) exponent(positive bool, significand uint64, start int32) (float64, error) {
	p.index++
	positiveExp := true
	switch p.peekOrNull() {
	case '+':
		p.index++
	case '-':
		p.index++
		positiveExp = false
	}
	b, ok := p.next()
	if !ok {
		return 0, p.error("EOF while parsing a value")
	}
	if b < '0' || b > '9' {
		return 0, p.error("invalid number")
	}
	exp := int32(b - '0')
	for {
		c := p.peekOrNull()
		if c < '0' || c > '9' {
			break
		}
		p.index++
		digit := int32(c - '0')
		if exp >= math.MaxInt32/10 && (exp > math.MaxInt32/10 || digit > math.MaxInt32%10) {
			if significand != 0 && positiveExp {
				return 0, p.error("number out of range")
			}
			for c := p.peekOrNull(); c >= '0' && c <= '9'; c = p.peekOrNull() {
				p.index++
			}
			if positive {
				return 0, nil
			}
			return math.Copysign(0, -1), nil
		}
		exp = exp*10 + digit
	}
	var final int64
	if positiveExp {
		final = int64(start) + int64(exp)
	} else {
		final = int64(start) - int64(exp)
	}
	return p.fromParts(positive, significand, int32(max(math.MinInt32, min(math.MaxInt32, final))))
}

var pow10 = func() [309]float64 {
	var table [309]float64
	for i := range table {
		table[i], _ = strconv.ParseFloat("1e"+strconv.Itoa(i), 64)
	}
	return table
}()

// fromParts scales significand by 10^exponent with one float64 multiply or
// divide, so the result can be off from the correctly rounded value in the
// last bit. Below 1e-308 it divides in steps of 1e308. Overflow is "number out
// of range".
func (p *parser) fromParts(positive bool, significand uint64, exponent int32) (float64, error) {
	f := float64(significand)
	for {
		index := int64(exponent)
		if index < 0 {
			index = -index
		}
		if exponent != math.MinInt32 && index < int64(len(pow10)) {
			if exponent >= 0 {
				f *= pow10[index]
				if math.IsInf(f, 0) {
					return 0, p.error("number out of range")
				}
			} else {
				f /= pow10[index]
			}
			break
		}
		if f == 0 {
			break
		}
		if exponent >= 0 {
			return 0, p.error("number out of range")
		}
		f /= 1e308
		exponent += 308
	}
	if positive {
		return f, nil
	}
	return -f, nil
}

// Fields describes a struct for CheckStruct: its
// known keys, each with the Fields of a nested struct or nil for a value read
// in full.
type Fields map[string]Fields

// CheckStruct returns the syntax error of data read into such a struct. The
// values of known keys are parsed in full; it skips the others without checking their UTF-8, escapes, numbers,
// or depth. Type errors are left to the caller.
func CheckStruct(data []byte, fields Fields) error {
	p := &parser{data: data, remaining: recursionLimit}
	if err := p.structValue(fields); err != nil {
		return err
	}
	if _, ok := p.whitespace(); ok {
		return p.peekError("trailing characters")
	}
	return nil
}

func (p *parser) structValue(fields Fields) error {
	if b, ok := p.whitespace(); !ok || b != '{' {
		_, err := p.value()
		return err
	}
	if p.remaining--; p.remaining == 0 {
		return p.peekError("recursion limit exceeded")
	}
	p.index++
	for first := true; ; first = false {
		key, done, err := p.objectKey(first)
		if err != nil {
			return err
		}
		if done {
			p.remaining++
			return nil
		}
		nested, known := fields[key]
		switch {
		case !known:
			err = p.skip()
		case nested != nil:
			err = p.structValue(nested)
		default:
			_, err = p.value()
		}
		if err != nil {
			return err
		}
	}
}

// skip skips a value without checking its UTF-8, escapes, numbers, or depth.
func (p *parser) skip() error {
	var stack []byte
	for {
		b, ok := p.whitespace()
		if !ok {
			return p.peekError("EOF while parsing a value")
		}
		var opened byte
		switch {
		case b == 'n':
			p.index++
			if err := p.ident("ull"); err != nil {
				return err
			}
		case b == 't':
			p.index++
			if err := p.ident("rue"); err != nil {
				return err
			}
		case b == 'f':
			p.index++
			if err := p.ident("alse"); err != nil {
				return err
			}
		case b == '-':
			p.index++
			if err := p.skipNumber(); err != nil {
				return err
			}
		case b >= '0' && b <= '9':
			if err := p.skipNumber(); err != nil {
				return err
			}
		case b == '"':
			p.index++
			if err := p.skipString(); err != nil {
				return err
			}
		case b == '[' || b == '{':
			p.index++
			opened = b
		default:
			return p.peekError("expected value")
		}
		acceptComma := opened == 0
		var frame byte
		if opened != 0 {
			frame = opened
		} else {
			if len(stack) == 0 {
				return nil
			}
			frame, stack = stack[len(stack)-1], stack[:len(stack)-1]
		}
		for {
			b, ok := p.whitespace()
			if !ok {
				if frame == '[' {
					return p.peekError("EOF while parsing a list")
				}
				return p.peekError("EOF while parsing an object")
			}
			if b == ',' && acceptComma {
				p.index++
				break
			}
			if !(b == ']' && frame == '[' || b == '}' && frame == '{') {
				if acceptComma {
					if frame == '[' {
						return p.peekError("expected `,` or `]`")
					}
					return p.peekError("expected `,` or `}`")
				}
				break
			}
			p.index++
			if len(stack) == 0 {
				return nil
			}
			frame, stack = stack[len(stack)-1], stack[:len(stack)-1]
			acceptComma = true
		}
		if frame == '{' {
			b, ok := p.whitespace()
			switch {
			case !ok:
				return p.peekError("EOF while parsing an object")
			case b != '"':
				return p.peekError("key must be a string")
			}
			p.index++
			if err := p.skipString(); err != nil {
				return err
			}
			b, ok = p.whitespace()
			switch {
			case !ok:
				return p.peekError("EOF while parsing an object")
			case b != ':':
				return p.peekError("expected `:`")
			}
			p.index++
		}
		stack = append(stack, frame)
	}
}

func (p *parser) skipNumber() error {
	b, _ := p.next()
	switch {
	case b == '0':
		if c := p.peekOrNull(); c >= '0' && c <= '9' {
			return p.peekError("invalid number")
		}
	case b >= '1' && b <= '9':
		for c := p.peekOrNull(); c >= '0' && c <= '9'; c = p.peekOrNull() {
			p.index++
		}
	default:
		return p.error("invalid number")
	}
	if p.peekOrNull() == '.' {
		p.index++
		digits := false
		for c := p.peekOrNull(); c >= '0' && c <= '9'; c = p.peekOrNull() {
			p.index++
			digits = true
		}
		if !digits {
			return p.peekError("invalid number")
		}
	}
	if c := p.peekOrNull(); c == 'e' || c == 'E' {
		p.index++
		if c := p.peekOrNull(); c == '+' || c == '-' {
			p.index++
		}
		if c, _ := p.next(); c < '0' || c > '9' {
			return p.error("invalid number")
		}
		for c := p.peekOrNull(); c >= '0' && c <= '9'; c = p.peekOrNull() {
			p.index++
		}
	}
	return nil
}

// skipString is ignore_str: escapes and control characters are checked, the
// UTF-8 and the surrogates are not.
func (p *parser) skipString() error {
	for {
		b, ok := p.next()
		if !ok {
			return p.error("EOF while parsing a string")
		}
		switch {
		case b == '"':
			return nil
		case b == '\\':
			c, ok := p.next()
			if !ok {
				return p.error("EOF while parsing a string")
			}
			switch c {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
			case 'u':
				if _, err := p.hexEscape(); err != nil {
					return err
				}
			default:
				return p.error("invalid escape")
			}
		case b < 0x20:
			return p.error("control character (\\u0000-\\u001F) found while parsing a string")
		}
	}
}
