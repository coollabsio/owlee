package sourcemap

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// This file holds helpers whose exact behavior shows in the cache and in its
// error texts: lossy UTF-8 decoding, a binary search, and string quoting.

// fromUTF8Lossy replaces each maximal invalid subsequence of b with one
// U+FFFD. A range over the string gives one per invalid byte and
// strings.ToValidUTF8 one per run, so neither fits.
func fromUTF8Lossy(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	var out strings.Builder
	out.Grow(len(b) + 16)
	for i := 0; i < len(b); {
		c := b[i]
		if c < 0x80 {
			out.WriteByte(c)
			i++
			continue
		}
		if r, n := utf8.DecodeRune(b[i:]); r != utf8.RuneError || n > 1 {
			out.Write(b[i : i+n])
			i += n
			continue
		}
		i += invalidPrefix(b[i:])
		out.WriteRune(utf8.RuneError)
	}
	return out.String()
}

// invalidPrefix is the length of the maximal invalid subsequence that starts
// b: the longest prefix that could still begin a valid sequence, or 1.
func invalidPrefix(b []byte) int {
	cont := func(i int) bool { return i < len(b) && b[i]&0xC0 == 0x80 }
	in := func(i int, lo, hi byte) bool { return i < len(b) && b[i] >= lo && b[i] <= hi }
	first := b[0]
	switch {
	case first >= 0xC2 && first <= 0xDF:
		return 1
	case first >= 0xE0 && first <= 0xEF:
		var ok bool
		switch {
		case first == 0xE0:
			ok = in(1, 0xA0, 0xBF)
		case first == 0xED:
			ok = in(1, 0x80, 0x9F)
		default:
			ok = in(1, 0x80, 0xBF)
		}
		if !ok {
			return 1
		}
		if !cont(2) {
			return 2
		}
		return 3
	case first >= 0xF0 && first <= 0xF4:
		var ok bool
		switch first {
		case 0xF0:
			ok = in(1, 0x90, 0xBF)
		case 0xF4:
			ok = in(1, 0x80, 0x8F)
		default:
			ok = in(1, 0x80, 0xBF)
		}
		if !ok {
			return 1
		}
		if !cont(2) {
			return 2
		}
		if !cont(3) {
			return 3
		}
		return 4
	}
	return 1
}

// binarySearch finds the target in n sorted elements and returns its index,
// or the index to insert it at. cmp reports how the element at i compares to
// the target. With equal elements the index it
// finds depends on this exact loop, so it is not sort.Search.
func binarySearch(n int, cmp func(i int) int) (int, bool) {
	if n == 0 {
		return 0, false
	}
	base, size := 0, n
	for size > 1 {
		half := size / 2
		mid := base + half
		if cmp(mid) <= 0 {
			base = mid
		}
		size -= half
	}
	switch c := cmp(base); {
	case c == 0:
		return base, true
	case c < 0:
		return base + 1, false
	default:
		return base, false
	}
}

func cmpU32(a, b uint32) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func cmpPos(aLine, aCol, bLine, bCol uint32) int {
	if c := cmpU32(aLine, bLine); c != 0 {
		return c
	}
	return cmpU32(aCol, bCol)
}

// debugStr quotes s. Tab, CR, LF, backslash, quote and NUL get a backslash
// escape, and a grapheme extender or a character that is not printable becomes
// `\u{hex}`.
func debugStr(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\t':
			b.WriteString(`\t`)
		case '\r':
			b.WriteString(`\r`)
		case '\n':
			b.WriteString(`\n`)
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case 0:
			b.WriteString(`\0`)
		default:
			if graphemeExtend(r) || !printable(r) {
				fmt.Fprintf(&b, `\u{%x}`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func graphemeExtend(r rune) bool {
	return unicode.In(r, unicode.Mn, unicode.Me, unicode.Other_Grapheme_Extend)
}

// printable is everything but the categories Cc,
// Cf, Cs, Co, Cn, Zl, Zp, and Zs other than the space.
func printable(r rune) bool {
	if r == ' ' {
		return true
	}
	if unicode.In(r, unicode.Cc, unicode.Cf, unicode.Cs, unicode.Co, unicode.Zl, unicode.Zp, unicode.Zs) {
		return false
	}
	return unicode.In(r, unicode.L, unicode.M, unicode.N, unicode.P, unicode.S)
}
