package sourcemap

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// This file ports the lexer of swc_ecma_parser 27.0.7 (src/lexer) as far as
// an ES module parsed with Syntax::default() needs it: no JSX, no TypeScript.
// The lexer lexes one token at a time with no context; the parser rescans a
// `/` as a regular expression and a `}` as the rest of a template.

type tokKind uint8

// The order of the operators matters: isBinOp and isAssignOp test ranges, as
// Token::is_bin_op and Token::is_assign_op do.
const (
	tEOF tokKind = iota
	tError
	tShebang
	tLParen
	tRParen
	tLBrace
	tRBrace
	tLBracket
	tRBracket
	tSemi
	tComma
	tDot
	tColon
	tQuestion
	tBang
	tTilde
	tPlus
	tMinus
	tAsterisk
	tSlash
	tPercent
	tLt
	tGt
	tPipe
	tCaret
	tAmp
	tEq
	tAt
	tHash
	tArrow
	tDotDotDot
	tPlusPlus
	tMinusMinus
	tPlusEq
	tMinusEq
	tMulEq
	tDivEq
	tModEq
	tLShiftEq
	tRShiftEq
	tZeroFillRShiftEq
	tBitOrEq
	tBitXorEq
	tBitAndEq
	tExpEq
	tLogicalOrEq
	tLogicalAndEq
	tNullishEq
	tEqEq
	tNotEq
	tEqEqEq
	tNotEqEq
	tLtEq
	tGtEq
	tLShift
	tRShift
	tZeroFillRShift
	tExp
	tLogicalOr
	tLogicalAnd
	tNullish
	tStr
	tNum
	tBigInt
	tRegex
	tNoSubTpl
	tTplHead
	tTplMiddle
	tTplTail
	tWord
)

// isBinOp is Token::is_bin_op.
func (k tokKind) isBinOp() bool {
	return (k >= tEqEq && k <= tNullish) || (k >= tPlus && k <= tAmp)
}

// isAssignOp is Token::is_assign_op.
func (k tokKind) isAssignOp() bool {
	return k == tEq || (k >= tPlusEq && k <= tNullishEq)
}

// binPrec is BinaryOp::precedence of the operator a token stands for, 0 when
// it is none.
func binPrec(k tokKind) int {
	switch k {
	case tLogicalOr, tNullish:
		return 1
	case tLogicalAnd:
		return 2
	case tPipe:
		return 3
	case tCaret:
		return 4
	case tAmp:
		return 5
	case tEqEq, tNotEq, tEqEqEq, tNotEqEq:
		return 6
	case tLt, tLtEq, tGt, tGtEq:
		return 7
	case tLShift, tRShift, tZeroFillRShift:
		return 8
	case tPlus, tMinus:
		return 9
	case tAsterisk, tSlash, tPercent:
		return 10
	case tExp:
		return 11
	}
	return 0
}

// jsToken is TokenAndSpan with its TokenValue.
type jsToken struct {
	kind       tokKind
	start, end int
	// nl is had_line_break: a line break before the token.
	nl bool
	// word is the text of a tWord (escapes decoded), the value of a tStr (as
	// WTF-8), the decimal value of a tBigInt, and the pattern of a tRegex.
	word string
	// kw is the keyword or contextual keyword a tWord lexes as (Token::Await,
	// Token::Async, ...), "" for Token::Ident.
	kw string
	// flags are the flags of a tRegex.
	flags string
	num   float64
	// badCooked is a template part whose cooked value is an error.
	badCooked bool
}

// lexFail is a lexer error that ends the token as Token::Error.
type lexFail struct{}

// keywordTokens are the words the L_A..L_Z byte handlers lex as a token of
// their own.
var keywordTokens = map[string]bool{}

// hardKeywords are the words for which Token::is_keyword is true.
var hardKeywords = map[string]bool{}

// strictReserved are the words for which Token::is_reserved is true in
// strict code, and module code is always strict.
var strictReserved = map[string]bool{}

func init() {
	hard := "await break case catch class const continue debugger default delete do else export extends false finally for function if import in instanceof let new null return super switch this throw true try typeof var void while with yield"
	known := "abstract as async assert asserts any accessor boolean bigint declare enum from global get is infer interface implements intrinsic keyof meta number never namespace of object out override public package protected private readonly require static symbol set string satisfies type target using unique undefined unknown"
	for _, w := range strings.Fields(hard) {
		keywordTokens[w] = true
		hardKeywords[w] = true
		strictReserved[w] = true
	}
	for _, w := range strings.Fields(known) {
		keywordTokens[w] = true
	}
	for _, w := range strings.Fields("static enum implements package protected interface private public") {
		strictReserved[w] = true
	}
}

// isKnownIdent is Token::is_known_ident.
func (t *jsToken) isKnownIdent() bool {
	return t.kind == tWord && t.kw != "" && !hardKeywords[t.kw]
}

// isReserved is Token::is_reserved in strict code.
func (t *jsToken) isReserved() bool {
	return t.kind == tWord && t.kw != "" && strictReserved[t.kw]
}

// isIdentRef is Token::is_ident_ref: a word that is not reserved.
func (t *jsToken) isIdentRef() bool {
	return t.kind == tWord && !t.isReserved()
}

// is reports a tWord that lexed as the keyword kw.
func (t *jsToken) is(kw string) bool {
	return t.kind == tWord && t.kw == kw
}

// startsExpr is Token::starts_expr.
func (t *jsToken) startsExpr() bool {
	switch t.kind {
	case tPlus, tMinus, tBang, tLParen, tLBrace, tLBracket, tTplHead, tNoSubTpl, tPlusPlus, tMinusMinus,
		tTilde, tStr, tRegex, tNum, tBigInt:
		return true
	case tWord:
		switch t.kw {
		case "", "await", "function", "throw", "new", "this", "super", "class", "import", "yield", "typeof",
			"void", "delete", "null", "true", "false":
			return true
		}
		return t.isKnownIdent()
	}
	return false
}

// followsKeywordLet is Token::follows_keyword_let.
func (t *jsToken) followsKeywordLet() bool {
	switch t.kind {
	case tLBrace, tLBracket:
		return true
	case tWord:
		switch t.kw {
		case "let", "", "yield", "await":
			return true
		}
		return t.isKnownIdent()
	}
	return false
}

// jsLexer is Lexer with its State.
type jsLexer struct {
	src string
	pos int
	// hadLineBreak is state.had_line_break of the token being lexed.
	hadLineBreak bool
	isFirst      bool
	// nextRegexp is state.next_regexp, -1 for None.
	nextRegexp int
}

func newLexer(src string) *jsLexer {
	return &jsLexer{src: src, isFirst: true, nextRegexp: -1}
}

func (l *jsLexer) cur() byte {
	if l.pos < len(l.src) {
		return l.src[l.pos]
	}
	return 0
}

func (l *jsLexer) peekByte(n int) byte {
	if l.pos+n < len(l.src) {
		return l.src[l.pos+n]
	}
	return 0
}

func (l *jsLexer) eof() bool { return l.pos >= len(l.src) }

// curRune is the char at the current position, -1 at the end.
func (l *jsLexer) curRune() (rune, int) {
	if l.pos >= len(l.src) {
		return -1, 0
	}
	if c := l.src[l.pos]; c < utf8.RuneSelf {
		return rune(c), 1
	}
	return utf8.DecodeRuneInString(l.src[l.pos:])
}

func (l *jsLexer) bumpRune() {
	_, n := l.curRune()
	l.pos += n
}

func (l *jsLexer) eat(c byte) bool {
	if l.cur() == c && !l.eof() {
		l.pos++
		return true
	}
	return false
}

func (l *jsLexer) isStr(s string) bool { return strings.HasPrefix(l.src[l.pos:], s) }

func (l *jsLexer) fail() { panic(lexFail{}) }

// next is Iterator::next of Lexer, with next_token: the next token, tEOF at the
// end of the input.
func (l *jsLexer) next() (t jsToken) {
	start := l.pos
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(lexFail); !ok {
				panic(r)
			}
			t = jsToken{kind: tError}
		}
		t.start, t.end, t.nl = start, l.pos, l.hadLineBreak
	}()
	if l.nextRegexp >= 0 {
		start = l.nextRegexp
		return l.readRegexp(start)
	}
	if l.isFirst && strings.HasPrefix(l.src[l.pos:], "#!") {
		l.pos += 2
		s := l.pos
		for !l.eof() {
			if r, _ := l.curRune(); isLineTerminator(r) {
				break
			}
			l.bumpRune()
		}
		return jsToken{kind: tShebang, word: l.src[s:l.pos]}
	}
	l.hadLineBreak = l.isFirst
	l.isFirst = false
	l.skipSpace()
	start = l.pos
	if l.eof() {
		return jsToken{kind: tEOF}
	}
	return l.readToken()
}

func isLineTerminator(r rune) bool {
	return r == '\n' || r == '\r' || r == 0x2028 || r == 0x2029
}

// isIrregularWhitespace is whitespace::is_irregular_whitespace.
func isIrregularWhitespace(r rune) bool {
	switch {
	case r == 0x0b, r == 0x0c, r == 0xa0, r == 0xfeff, r == 0x85, r == 0x1680, r >= 0x2000 && r <= 0x200b,
		r == 0x202f, r == 0x205f, r == 0x3000:
		return true
	}
	return false
}

// isIdentStart is CharExt::is_ident_start.
func isIdentStart(r rune) bool {
	if r < utf8.RuneSelf {
		return r == '$' || r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
	}
	return unicode.Is(idStartTable, r)
}

// isIdentPart is CharExt::is_ident_part.
func isIdentPart(r rune) bool {
	if r < utf8.RuneSelf {
		return r == '$' || r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
	}
	return unicode.Is(idContinueTable, r)
}

// skipSpace is Lexer::skip_space with skip_line_comment and
// skip_block_comment.
func (l *jsLexer) skipSpace() {
	for !l.eof() {
		switch c := l.src[l.pos]; c {
		case ' ', '\t', 0x0b, 0x0c:
			l.pos++
		case '\n', '\r':
			l.hadLineBreak = true
			l.pos++
		case '/':
			switch l.peekByte(1) {
			case '/':
				l.pos += 2
				l.skipLineComment()
			case '*':
				l.skipBlockComment()
			default:
				return
			}
		default:
			if c < utf8.RuneSelf {
				return
			}
			r, n := l.curRune()
			switch {
			case isIrregularWhitespace(r):
				l.pos += n
			case r == 0x2028 || r == 0x2029:
				l.pos += n
				l.hadLineBreak = true
			default:
				return
			}
		}
	}
}

// skipLineComment skips to the line terminator that ends a comment, past its
// opening.
func (l *jsLexer) skipLineComment() {
	for !l.eof() {
		c := l.src[l.pos]
		if c == '\n' || c == '\r' {
			return
		}
		if c == 0xe2 && (strings.HasPrefix(l.src[l.pos:], " ") || strings.HasPrefix(l.src[l.pos:], " ")) {
			return
		}
		l.pos++
	}
}

func (l *jsLexer) skipBlockComment() {
	l.pos += 2
	lineBreak := false
	for !l.eof() {
		c := l.src[l.pos]
		switch {
		case c == '*' && l.peekByte(1) == '/':
			l.pos += 2
			if lineBreak {
				l.hadLineBreak = true
			}
			return
		case c == '\n' || c == '\r':
			lineBreak = true
		case c == 0xe2 && (strings.HasPrefix(l.src[l.pos:], " ") || strings.HasPrefix(l.src[l.pos:], " ")):
			lineBreak = true
		}
		l.pos++
	}
	// UnterminatedBlockComment is a recoverable error.
}

// readToken is Lexer::read_token: the byte handlers of lexer/table.rs.
func (l *jsLexer) readToken() jsToken {
	c := l.src[l.pos]
	switch {
	case c >= 'a' && c <= 'z':
		return l.readWord(true)
	case c == '$' || c == '_' || c == '\\' || (c >= 'A' && c <= 'Z'):
		return l.readWord(false)
	case c >= '1' && c <= '9':
		return l.readNumber(false, false)
	case c >= utf8.RuneSelf:
		r, n := l.curRune()
		if isIdentStart(r) {
			return l.readWord(false)
		}
		l.pos += n
		l.fail()
	}
	switch c {
	case '0':
		switch l.peekByte(1) {
		case 'x', 'X':
			return l.readRadixNumber(16)
		case 'o', 'O':
			return l.readRadixNumber(8)
		case 'b', 'B':
			return l.readRadixNumber(2)
		}
		return l.readNumber(false, true)
	case '"', '\'':
		return l.readStr()
	case '`':
		return l.scanTemplate(true)
	case '.':
		if l.pos+1 >= len(l.src) {
			l.pos++
			return jsToken{kind: tDot}
		}
		if n := l.src[l.pos+1]; n >= '0' && n <= '9' {
			return l.readNumber(true, false)
		}
		if l.isStr("...") {
			l.pos += 3
			return jsToken{kind: tDotDotDot}
		}
		l.pos++
		return jsToken{kind: tDot}
	case '(':
		return l.single(tLParen)
	case ')':
		return l.single(tRParen)
	case '{':
		return l.single(tLBrace)
	case '}':
		return l.single(tRBrace)
	case '[':
		return l.single(tLBracket)
	case ']':
		return l.single(tRBracket)
	case ';':
		return l.single(tSemi)
	case ',':
		return l.single(tComma)
	case ':':
		return l.single(tColon)
	case '~':
		return l.single(tTilde)
	case '@':
		return l.single(tAt)
	case '#':
		return l.single(tHash)
	case '?':
		l.pos++
		if l.eat('?') {
			if l.eat('=') {
				return jsToken{kind: tNullishEq}
			}
			return jsToken{kind: tNullish}
		}
		return jsToken{kind: tQuestion}
	case '^':
		l.pos++
		if l.eat('=') {
			return jsToken{kind: tBitXorEq}
		}
		return jsToken{kind: tCaret}
	case '%':
		l.pos++
		if l.eat('=') {
			return jsToken{kind: tModEq}
		}
		return jsToken{kind: tPercent}
	case '*':
		l.pos++
		k := tAsterisk
		if l.eat('*') {
			k = tExp
		}
		if l.eat('=') {
			if k == tExp {
				return jsToken{kind: tExpEq}
			}
			return jsToken{kind: tMulEq}
		}
		return jsToken{kind: k}
	case '/':
		l.pos++
		if l.eat('=') {
			return jsToken{kind: tDivEq}
		}
		return jsToken{kind: tSlash}
	case '&', '|':
		return l.readLogical(c)
	case '+', '-':
		return l.readPlusMinus(c)
	case '!', '=':
		return l.readBangOrEq(c)
	case '<', '>':
		return l.readLtGt(c)
	}
	// ERR: a control character.
	l.pos++
	l.fail()
	return jsToken{}
}

func (l *jsLexer) single(k tokKind) jsToken {
	l.pos++
	return jsToken{kind: k}
}

// readPlusMinus is read_token_plus_minus, with the `-->` comment at the start
// of a line.
func (l *jsLexer) readPlusMinus(c byte) jsToken {
	l.pos++
	if l.cur() == c && !l.eof() {
		l.pos++
		if l.hadLineBreak && c == '-' && l.eat('>') {
			// LegacyCommentInModule is a recoverable error.
			l.skipLineComment()
			l.skipSpace()
			return l.readTokenOrEOF()
		}
		if c == '+' {
			return jsToken{kind: tPlusPlus}
		}
		return jsToken{kind: tMinusMinus}
	}
	if l.eat('=') {
		if c == '+' {
			return jsToken{kind: tPlusEq}
		}
		return jsToken{kind: tMinusEq}
	}
	if c == '+' {
		return jsToken{kind: tPlus}
	}
	return jsToken{kind: tMinus}
}

// readTokenOrEOF is read_token after a comment that a token handler skipped:
// the token keeps the start of the comment.
func (l *jsLexer) readTokenOrEOF() jsToken {
	if l.eof() {
		return jsToken{kind: tEOF}
	}
	return l.readToken()
}

// readBangOrEq is read_token_bang_or_eq, with the `=======` conflict marker.
func (l *jsLexer) readBangOrEq(c byte) jsToken {
	lineBreak := l.hadLineBreak
	l.pos++
	if l.eat('=') {
		if l.eat('=') {
			if c == '!' {
				return jsToken{kind: tNotEqEq}
			}
			if lineBreak && l.isStr("====") {
				// TS1185 is a recoverable error.
				l.pos += 4
				l.skipLineComment()
				l.skipSpace()
				return l.readTokenOrEOF()
			}
			return jsToken{kind: tEqEqEq}
		}
		if c == '!' {
			return jsToken{kind: tNotEq}
		}
		return jsToken{kind: tEqEq}
	}
	if c == '=' && l.eat('>') {
		return jsToken{kind: tArrow}
	}
	if c == '!' {
		return jsToken{kind: tBang}
	}
	return jsToken{kind: tEq}
}

// readLtGt is read_token_lt_gt, with the `<!--` comment and the `<<<<<<<` and
// `>>>>>>>` conflict markers.
func (l *jsLexer) readLtGt(c byte) jsToken {
	lineBreak := l.hadLineBreak
	l.pos++
	if c == '<' && l.isStr("!--") {
		l.pos += 3
		l.skipLineComment()
		l.skipSpace()
		return l.readTokenOrEOF()
	}
	op := tLt
	if c == '>' {
		op = tGt
	}
	if l.cur() == c && !l.eof() {
		l.pos++
		if c == '<' {
			op = tLShift
		} else {
			op = tRShift
			if l.cur() == '>' {
				l.pos++
				op = tZeroFillRShift
			}
		}
	}
	tok := op
	if l.eat('=') {
		switch op {
		case tLt:
			tok = tLtEq
		case tGt:
			tok = tGtEq
		case tLShift:
			tok = tLShiftEq
		case tRShift:
			tok = tRShiftEq
		case tZeroFillRShift:
			tok = tZeroFillRShiftEq
		}
	}
	if lineBreak && ((op == tLShift && l.isStr("<<<<< ")) || (op == tZeroFillRShift && l.isStr(">>>> "))) {
		// TS1185 is a recoverable error.
		if op == tLShift {
			l.pos += 5
		} else {
			l.pos += 4
		}
		l.skipLineComment()
		l.skipSpace()
		return l.readTokenOrEOF()
	}
	return jsToken{kind: tok}
}

// readLogical is read_token_logical, with the `|||||||` conflict marker.
func (l *jsLexer) readLogical(c byte) jsToken {
	lineBreak := l.hadLineBreak
	l.pos++
	if l.eat('=') {
		if c == '&' {
			return jsToken{kind: tBitAndEq}
		}
		return jsToken{kind: tBitOrEq}
	}
	if l.cur() == c && !l.eof() {
		l.pos++
		if l.eat('=') {
			if c == '&' {
				return jsToken{kind: tLogicalAndEq}
			}
			return jsToken{kind: tLogicalOrEq}
		}
		if lineBreak && c == '|' && l.isStr("||||| ") {
			l.pos += 5
			l.skipLineComment()
			l.skipSpace()
			l.fail()
		}
		if c == '&' {
			return jsToken{kind: tLogicalAnd}
		}
		return jsToken{kind: tLogicalOr}
	}
	if c == '&' {
		return jsToken{kind: tAmp}
	}
	return jsToken{kind: tPipe}
}

// readWord is read_keyword_with (keywords true) and read_ident_unknown.
func (l *jsLexer) readWord(keywords bool) jsToken {
	word, escaped := l.readWordText()
	if keywords && keywordTokens[word] {
		if escaped && strictReserved[word] {
			// EscapeInReservedWord
			l.fail()
		}
		return jsToken{kind: tWord, word: word, kw: word}
	}
	return jsToken{kind: tWord, word: word}
}

// readWordText is read_word_as_str_with and its slow path: an identifier with
// its \u escapes decoded.
func (l *jsLexer) readWordText() (string, bool) {
	start := l.pos
	var buf strings.Builder
	escaped := false
	sliceStart := start
	for !l.eof() {
		c := l.src[l.pos]
		if c < utf8.RuneSelf {
			if isIdentPart(rune(c)) {
				l.pos++
				continue
			}
			if c != '\\' {
				break
			}
			escaped = true
			buf.WriteString(l.src[sliceStart:l.pos])
			l.pos++
			if l.cur() != 'u' {
				// ExpectedUnicodeEscape
				l.fail()
			}
			esc, ok := l.readUnicodeEscape()
			if !ok {
				l.fail()
			}
			switch {
			case esc.lone:
				fmt.Fprintf(&buf, "\\u%04X", esc.r)
			default:
				buf.WriteRune(esc.r)
			}
			sliceStart = l.pos
			continue
		}
		r, n := l.curRune()
		if !isIdentPart(r) && !isIdentStart(r) {
			break
		}
		l.pos += n
	}
	if !escaped {
		return l.src[start:l.pos], false
	}
	buf.WriteString(l.src[sliceStart:l.pos])
	return buf.String(), true
}

// unicodeEscape is UnicodeEscape: a char, or a lone surrogate.
type unicodeEscape struct {
	r    rune
	lone bool
}

// readDigits is read_digits: the digits of radix, with `_` separators, at
// most limit of them when limit is not 0. It reports how many digits it read
// and their value (ok false on overflow of a u32 when bounded is true).
func (l *jsLexer) readDigits(radix int, limit int, bounded bool) (count int, value uint64, ok bool) {
	for !l.eof() {
		c := rune(l.src[l.pos])
		if c == '_' {
			// A misplaced separator is a recoverable error.
			l.pos++
			continue
		}
		v := digitVal(c, radix)
		if v < 0 {
			return count, value, true
		}
		l.pos++
		count++
		if bounded {
			value = value*uint64(radix) + uint64(v)
			if value > math.MaxUint32 {
				return count, value, false
			}
		}
		if limit != 0 && count == limit {
			return count, value, true
		}
	}
	return count, value, true
}

func digitVal(c rune, radix int) int {
	v := -1
	switch {
	case c >= '0' && c <= '9':
		v = int(c - '0')
	case c >= 'a' && c <= 'z':
		v = int(c-'a') + 10
	case c >= 'A' && c <= 'Z':
		v = int(c-'A') + 10
	}
	if v >= radix {
		return -1
	}
	return v
}

// readIntU32 is read_int_u32: some is false when it read no digits or, with
// len not 0, fewer than len of them; ok is false on overflow.
func (l *jsLexer) readIntU32(radix, length int) (value uint32, some, ok bool) {
	count, v, ok := l.readDigits(radix, length, true)
	if !ok {
		return 0, false, false
	}
	if count == 0 || (length != 0 && count != length) {
		return 0, false, true
	}
	return uint32(v), true, true
}

// readUnicodeEscape is read_unicode_escape, at the `u` of `\u`. ok false is a
// fatal error.
func (l *jsLexer) readUnicodeEscape() (unicodeEscape, bool) {
	l.pos++ // u
	curly := l.eat('{')
	state := l.pos
	length := 4
	if curly {
		length = 0
	}
	v, some, ok := l.readIntU32(16, length)
	if !ok || !some || v > 0x10ffff {
		return unicodeEscape{}, false
	}
	if v < 0xd800 || v > 0xdfff {
		if curly && !l.eat('}') {
			return unicodeEscape{}, false
		}
		return unicodeEscape{r: rune(v)}, true
	}
	l.pos = state
	esc, some, ok := l.readUnicodeCodeUnit()
	if !ok || !some {
		return unicodeEscape{}, false
	}
	if curly && !l.eat('}') {
		return unicodeEscape{}, false
	}
	return esc, true
}

// readUnicodeCodeUnit is read_unicode_code_unit: four hex digits, joined with
// a following `\u` low surrogate.
func (l *jsLexer) readUnicodeCodeUnit() (unicodeEscape, bool, bool) {
	high, some, ok := l.readIntU32(16, 4)
	if !ok || !some {
		return unicodeEscape{}, some, ok
	}
	if high < 0xd800 || high > 0xdfff {
		return unicodeEscape{r: rune(high)}, true, true
	}
	if !(high <= 0xdbff && l.cur() == '\\' && l.peekByte(1) == 'u') {
		return unicodeEscape{r: rune(high), lone: true}, true, true
	}
	before := l.pos
	l.pos += 2
	low, some, ok := l.readIntU32(16, 4)
	if !ok || !some {
		return unicodeEscape{}, some, ok
	}
	if low < 0xdc00 || low > 0xdfff {
		l.pos = before
		return unicodeEscape{r: rune(high), lone: true}, true, true
	}
	return unicodeEscape{r: rune((high-0xd800)*0x400 + low - 0xdc00 + 0x10000)}, true, true
}

// wtf8 is Wtf8Buf: a string that holds lone surrogates as WTF-8.
type wtf8 struct{ b []byte }

func (w *wtf8) pushStr(s string) { w.b = append(w.b, s...) }

// push is Wtf8Buf::push: a code point, joined with a lead surrogate before
// it.
func (w *wtf8) push(r rune) {
	if r >= 0xdc00 && r <= 0xdfff && len(w.b) >= 3 {
		t := w.b[len(w.b)-3:]
		if t[0] == 0xed && t[1] >= 0xa0 && t[1] <= 0xaf {
			lead := 0xd000 | rune(t[1]&0x3f)<<6 | rune(t[2]&0x3f)
			w.b = w.b[:len(w.b)-3]
			w.b = utf8.AppendRune(w.b, (lead-0xd800)*0x400+r-0xdc00+0x10000)
			return
		}
	}
	if r >= 0xd800 && r <= 0xdfff {
		w.b = append(w.b, 0xed, byte(0x80|(r>>6)&0x3f), byte(0x80|r&0x3f))
		return
	}
	w.b = utf8.AppendRune(w.b, r)
}

// readEscapedChar is read_escaped_char, at the `\`. has false is an escape
// with no value (a line continuation); ok false is an error.
func (l *jsLexer) readEscapedChar(inTemplate bool) (r rune, has, ok bool) {
	l.pos++ // backslash
	if l.eof() {
		return 0, false, false
	}
	c, n := l.curRune()
	switch c {
	case 'n':
		c = '\n'
	case 'r':
		c = '\r'
	case 't':
		c = '\t'
	case 'b':
		c = 0x08
	case 'v':
		c = 0x0b
	case 'f':
		c = 0x0c
	case '\r':
		l.pos++
		l.eat('\n')
		return 0, false, true
	case '\n', 0x2028, 0x2029:
		l.pos += n
		return 0, false, true
	case 'x':
		l.pos++
		v, some, ok := l.readIntU32(16, 2)
		if !ok || !some {
			return 0, false, false
		}
		return rune(v), true, true
	case 'u':
		esc, ok := l.readUnicodeEscape()
		if !ok {
			return 0, false, false
		}
		return esc.r, true, true
	case '0', '1', '2', '3', '4', '5', '6', '7':
		l.pos++
		if c == '0' {
			if next := l.cur(); l.eof() || next < '0' || next > '7' {
				return 0, true, true
			}
		}
		if inTemplate {
			return 0, false, false
		}
		// LegacyOctal is a recoverable error in strings.
		value := int(c - '0')
		for i := 0; i < 2; i++ {
			d := l.cur()
			if l.eof() || d < '0' || d > '7' {
				break
			}
			if i == 1 && value*8+int(d-'0') > 255 {
				break
			}
			value = value*8 + int(d-'0')
			l.pos++
		}
		return rune(value), true, true
	}
	l.pos += n
	return c, true, true
}

// readStr is read_str_lit. An unterminated string is a recoverable error
// that ends the string at the line break.
func (l *jsLexer) readStr() jsToken {
	quote := l.src[l.pos]
	l.pos++
	var buf wtf8
	sliceStart := l.pos
	for {
		if l.eof() {
			buf.pushStr(l.src[sliceStart:l.pos])
			return jsToken{kind: tStr, word: string(buf.b)}
		}
		c := l.src[l.pos]
		switch {
		case c == quote:
			buf.pushStr(l.src[sliceStart:l.pos])
			l.pos++
			return jsToken{kind: tStr, word: string(buf.b)}
		case c == '\\':
			buf.pushStr(l.src[sliceStart:l.pos])
			r, has, ok := l.readEscapedChar(false)
			if !ok {
				l.fail()
			}
			if has {
				buf.push(r)
			}
			sliceStart = l.pos
		case c == '\n' || c == '\r':
			buf.pushStr(l.src[sliceStart:l.pos])
			return jsToken{kind: tStr, word: string(buf.b)}
		default:
			l.pos++
		}
	}
}

// scanTemplate is scan_template_token from a backtick (head true) or from the
// `}` that ends a substitution.
func (l *jsLexer) scanTemplate(head bool) jsToken {
	l.pos++ // backtick or }
	bad := false
	for !l.eof() {
		c := l.src[l.pos]
		switch {
		case c == '`':
			l.pos++
			if head {
				return jsToken{kind: tNoSubTpl, badCooked: bad}
			}
			return jsToken{kind: tTplTail, badCooked: bad}
		case c == '$' && l.peekByte(1) == '{':
			l.pos += 2
			if head {
				return jsToken{kind: tTplHead, badCooked: bad}
			}
			return jsToken{kind: tTplMiddle, badCooked: bad}
		case c == '\\':
			if _, _, ok := l.readEscapedChar(true); !ok {
				bad = true
			}
		default:
			l.bumpRune()
		}
	}
	// UnterminatedTpl
	l.fail()
	return jsToken{}
}

// readRegexp is read_regexp, from the `/` at start.
func (l *jsLexer) readRegexp(start int) jsToken {
	l.pos = start + 1
	escaped, inClass := false, false
	for !l.eof() {
		r, n := l.curRune()
		if isLineTerminator(r) {
			l.fail()
		}
		if escaped {
			escaped = false
		} else {
			switch r {
			case '[':
				inClass = true
			case ']':
				inClass = false
			case '/':
				if !inClass {
					goto end
				}
			}
			escaped = r == '\\'
		}
		l.pos += n
	}
end:
	exp := l.src[start+1 : l.pos]
	if !l.eat('/') {
		l.fail()
	}
	flags := ""
	if r, _ := l.curRune(); r >= 0 && isIdentStart(r) {
		flags, _ = l.readWordText()
	}
	return jsToken{kind: tRegex, word: exp, flags: flags}
}

// ensureNotIdent is ensure_not_ident: no identifier right after a number.
func (l *jsLexer) ensureNotIdent() {
	if r, _ := l.curRune(); r >= 0 && isIdentStart(r) {
		l.fail()
	}
}

// readDecimalDigits is read_number_no_dot_as_str::<10> and its callers' digit
// loops: digits with separators; fatal when none and required.
func (l *jsLexer) readDecimalDigits(required bool) {
	if count, _, _ := l.readDigits(10, 0, false); count == 0 && required {
		l.fail()
	}
}

// readNumber is read_number::<START_WITH_DOT, START_WITH_ZERO>.
func (l *jsLexer) readNumber(startWithDot, startWithZero bool) jsToken {
	start := l.pos
	intEnd := start
	if !startWithDot {
		l.readDecimalDigits(true)
		intEnd = l.pos
		s := l.src[start:intEnd]
		if (!startWithZero || intEnd-start == 1) && l.eat('n') {
			return jsToken{kind: tBigInt, word: bigDecimal(strings.ReplaceAll(s, "_", ""), 10)}
		}
		if startWithZero {
			allZero := strings.Trim(s, "0") == ""
			notOctal := strings.ContainsAny(s, "89")
			switch {
			case allZero:
				if intEnd-start != 1 {
					l.ensureNotIdent()
					return jsToken{kind: tNum, num: 0}
				}
			case notOctal:
				// LegacyDecimal is a recoverable error.
			default:
				v := parseInteger(strings.ReplaceAll(s, "_", ""), 8)
				l.ensureNotIdent()
				return jsToken{kind: tNum, num: v}
			}
		}
	}
	hasDot := l.cur() == '.' && !l.eof()
	if hasDot {
		l.pos++
		l.readDecimalDigits(false)
	}
	hasE := !l.eof() && (l.cur() == 'e' || l.cur() == 'E')
	if hasE {
		l.pos++
		if l.eof() {
			l.fail()
		}
		if c := l.cur(); c == '+' || c == '-' {
			l.pos++
		}
		l.readDecimalDigits(true)
	}
	var v float64
	if hasDot || hasE {
		v, _ = strconv.ParseFloat(strings.ReplaceAll(l.src[start:l.pos], "_", ""), 64)
	} else {
		v = parseInteger(strings.ReplaceAll(l.src[start:intEnd], "_", ""), 10)
	}
	l.ensureNotIdent()
	return jsToken{kind: tNum, num: v}
}

// readRadixNumber is read_radix_number::<RADIX>.
func (l *jsLexer) readRadixNumber(radix int) jsToken {
	l.pos += 2
	start := l.pos
	count, _, _ := l.readDigits(radix, 0, false)
	if count == 0 {
		l.fail()
	}
	s := strings.ReplaceAll(l.src[start:l.pos], "_", "")
	if l.eat('n') {
		return jsToken{kind: tBigInt, word: bigDecimal(s, radix)}
	}
	v := parseInteger(s, radix)
	l.ensureNotIdent()
	return jsToken{kind: tNum, num: v}
}

// parseInteger is number::parse_integer.
func parseInteger(s string, radix int) float64 {
	// MAX_FAST_INT_LEN: the digits of MAX_SAFE_INT in the radix, minus one.
	fast := 15
	switch radix {
	case 2:
		fast = 52
	case 8:
		fast = 17
	case 16:
		fast = 13
	}
	if len(s) <= fast {
		u, _ := strconv.ParseUint(s, radix, 64)
		return float64(u)
	}
	if radix == 10 {
		v, _ := strconv.ParseFloat(s, 64)
		return v
	}
	res := 0.0
	for i := 0; i < len(s); i++ {
		res = math.FMA(res, float64(radix), float64(digitVal(rune(s[i]), radix)))
	}
	return res
}

// bigDecimal is the Display of the num_bigint::BigInt the lexer parses.
func bigDecimal(s string, radix int) string {
	var b big.Int
	b.SetString(s, radix)
	return b.String()
}
