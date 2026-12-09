package strictjson

import (
	"math/rand/v2"
	"strings"
)

// corpusSeeds are documents at the edges of the grammar: every number form,
// escapes and surrogates, invalid UTF-8, duplicate keys, the depth limit, and
// each syntax error.
var corpusSeeds = []string{
	``, ` `, `null`, `true`, `false`, `nul`, `tru`, `falsy`, `nulll`, ` null `, "\tnull\r\n",
	`0`, `-0`, `0.0`, `-0.0`, `1`, `-1`, `1.0`, `1.5`, `1e3`, `1E3`, `1e+3`, `1e-3`, `1.0e0`, `-1.25e-7`,
	`01`, `-01`, `-`, `+1`, `.5`, `1.`, `1.e3`, `1e`, `1e+`, `1ee3`, `0x10`, `1_000`, `--1`, `1.2.3`,
	`18446744073709551615`, `18446744073709551616`, `184467440737095516150`, `9223372036854775807`,
	`9223372036854775808`, `-9223372036854775808`, `-9223372036854775809`, `123456789012345678901234567890`,
	`0.1234567890123456789012345678901234567890`, `12345678901234567890.5e3`, `1e308`, `1e309`, `-1e309`,
	`1.7976931348623157e308`, `1.7976931348623159e308`, `17976931348623159e292`, `4.9e-324`, `1e-400`, `-1e-400`,
	`0e999999999999`, `0e-999999999999`, `1e999999999999`, `1e-999999999999`, `0.0e99999999999999999999`,
	`100000000000000000000e-20`, `0.000000000000000000001e21`, `1e2147483647`, `1e2147483648`, `1e-2147483649`,
	`""`, `"a"`, `"a`, `"\""`, `"\\"`, `"\/"`, `"\b\f\n\r\t"`, `"\x"`, `"\`, `"\u"`, `"\u12"`, `"\u00zz"`, `"\u+123"`, `"\u-123"`,
	`"\u0000"`, `"A"`, `"é"`, `"  "`, `"￿"`, `"😀"`, `"😀"`, `"\ud800"`, `"\ud800x"`,
	`"\ud800\n"`, `"\ud800A"`, `"\ud800\ud800"`, `"\udc00"`, `"a\udc00b"`, `"\ud83d\ude0"`, `"😀éé"`, `"\u007f"`,
	"\"\x00\"", "\"\x1f\"", "\"a\nb\"", "\"\x7f\"", "\"\xff\"", "\"ab\xc3\"", "\"\xc3\x28\"", "\"\xed\xa0\x80\"", "\"\xf4\x90\x80\x80\"",
	"\"\xe2\x82\"", "\"ok\\n\xff\"", "\"line\\nbreak \xe2\x9c\x93\"", "\"\xef\xbb\xbf\"", "\xef\xbb\xbf{}",
	`[]`, `[ ]`, `[1]`, `[1,2]`, `[1,]`, `[,1]`, `[1 2]`, `[1,,2]`, `[`, `[1`, `[1,`, `]`, `[[]]`, `[[],[]]`, `[null,true,false,"a",1,{}]`,
	`{}`, `{ }`, `{"a":1}`, `{"a":1,"b":2}`, `{"a":1,}`, `{,"a":1}`, `{"a"}`, `{"a":}`, `{"a" 1}`, `{"a":1 "b":2}`, `{a:1}`, `{1:2}`,
	`{`, `{"a"`, `{"a":`, `{"a":1`, `{"a":1,`, `}`, `{"a":1}}`, `{} x`, `{}{}`, `[]]`, `1 2`, `"a" "b"`, `null,`,
	`{"a":1,"a":2}`, `{"a":{"x":1},"a":{"y":2}}`, `{"a":[1],"a":[2,3]}`, `{"a":1,"b":2,"a":null}`, `{"":1,"":2}`,
	`{"a":1,"a":2}`, `{"a\u0000":1}`, `{"é":1,"é":2}`, `{"😀":1,"￿":2,"z":3,"A":4}`, `{"b":1,"a":2,"c":{"z":1,"y":[{"k":"v"}]}}`,
	"{\"\xff\":1}", `{"\ud800":1}`, `{"k":"\ud800"}`, "{\n \"a\": [1,\n 2 3]}", "{\r\n\t\"a\" :\t[ 1 , 2 ] }\n",
	`{"password":"hunter2","n":-0,"f":1.50,"big":18446744073709551616,"e":1E+2,"s":"é😀"}`,
	nested("[", "]", 126), nested("[", "]", 127), nested("[", "]", 128), nested("[", "]", 400),
	nested(`{"a":`, `}`, 126) + ``, strings.Repeat(`{"a":`, 127) + `1` + strings.Repeat(`}`, 127),
	strings.Repeat(`{"a":`, 128) + `1` + strings.Repeat(`}`, 128), strings.Repeat(`[{"a":`, 63) + `[]` + strings.Repeat(`}]`, 63),
	strings.Repeat(`[{"a":`, 64) + `[]` + strings.Repeat(`}]`, 64), strings.Repeat("[", 127), strings.Repeat("[", 128),
}

func nested(open, close string, depth int) string {
	return strings.Repeat(open, depth) + strings.Repeat(close, depth)
}

// corpus is the seeds and count random edits of them: bytes that matter to
// the grammar inserted, deleted, doubled, and cut off.
func corpus(count int) []string {
	alphabet := []string{
		"{", "}", "[", "]", `"`, ",", ":", `\`, `\u`, `\ud83d`, `\ude00`, "0", "1", "9", "-", "+", ".", "e", "E", " ", "\n",
		"\x00", "\x1f", "\xff", "\xc3", "\xed\xa0\x80", "é", "😀", "null", "true", "false", "1e309", "-0", `"a":`, `"a":1,`,
	}
	rng := rand.New(rand.NewPCG(1, 2))
	out := append([]string(nil), corpusSeeds...)
	// More containers in total than the depth limit, none of them deep: the
	// depth must go back down at each close.
	out = append(out, "["+strings.Repeat("[],", 300)+"[]]", "{"+strings.Repeat(`"k":{},`, 300)+`"k":{}}`)
	for range count {
		doc := []byte(corpusSeeds[rng.IntN(len(corpusSeeds))])
		if len(doc) > 600 {
			continue
		}
		for range 1 + rng.IntN(3) {
			at := rng.IntN(len(doc) + 1)
			switch rng.IntN(4) {
			case 0:
				doc = append(doc[:at:at], append([]byte(alphabet[rng.IntN(len(alphabet))]), doc[at:]...)...)
			case 1:
				if at < len(doc) {
					doc = append(doc[:at:at], doc[at+1:]...)
				}
			case 2:
				end := min(len(doc), at+1+rng.IntN(8))
				doc = append(doc[:end:end], doc[at:]...)
			case 3:
				doc = doc[:at]
			}
		}
		out = append(out, string(doc))
	}
	return out
}
