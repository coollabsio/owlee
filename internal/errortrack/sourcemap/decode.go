package sourcemap

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// This file ports the decoding of the sourcemap crate 9.3.2: decode_slice,
// SourceMapIndex::flatten, the Hermes function maps, and lookup_token.

const noID = ^uint32(0)

// rawToken is sourcemap::RawToken. A missing value is noID.
type rawToken struct {
	dstLine, dstCol uint32
	srcLine, srcCol uint32
	srcID, nameID   uint32
	isRange         bool
}

// token is a looked up Token: the raw token, its index, and the column offset
// a range mapping adds.
type token struct {
	raw    rawToken
	idx    int
	offset uint32
}

func (t token) srcCol() uint32 {
	if c := uint64(t.raw.srcCol) + uint64(t.offset); c <= uint64(noID) {
		return uint32(c)
	}
	return noID
}

// decodedMap is a decoded regular map, or a Hermes map when functionMaps is
// set. Index maps are flattened on decode.
type decodedMap struct {
	tokens   []rawToken
	names    []string
	sources  []string
	contents []*string
	hermes   bool
	// functionMaps has one entry per source; nil when the source has none.
	functionMaps []*hermesFunctionMap
}

func (m *decodedMap) name(t rawToken) (string, bool) {
	if t.nameID == noID || int(t.nameID) >= len(m.names) {
		return "", false
	}
	return m.names[t.nameID], true
}

func (m *decodedMap) content(i int) *string {
	if i < len(m.contents) {
		return m.contents[i]
	}
	return nil
}

// lookupToken is SourceMap::lookup_token.
func (m *decodedMap) lookupToken(line, col uint32) (token, bool) {
	i, ok := greatestLowerBound(len(m.tokens), func(i int) int {
		return cmpPos(m.tokens[i].dstLine, m.tokens[i].dstCol, line, col)
	})
	if !ok {
		return token{}, false
	}
	t := token{raw: m.tokens[i], idx: i}
	if t.raw.isRange {
		t.offset = col - t.raw.dstCol
	}
	return t, true
}

// greatestLowerBound is sourcemap's utils::greatest_lower_bound: the first of
// the elements equal to the key, or else the last one below it.
func greatestLowerBound(n int, cmp func(i int) int) (int, bool) {
	idx, found := binarySearch(n, cmp)
	if !found {
		if idx == 0 {
			return 0, false
		}
		return idx - 1, true
	}
	for idx > 0 && cmp(idx-1) == 0 {
		idx--
	}
	return idx, true
}

// scopeForToken is SourceMapHermes::get_scope_for_token.
func (m *decodedMap) scopeForToken(t token) (string, bool) {
	if int(t.raw.srcID) >= len(m.functionMaps) || m.functionMaps[t.raw.srcID] == nil {
		return "", false
	}
	fm := m.functionMaps[t.raw.srcID]
	line, col := t.raw.srcLine+1, t.srcCol()
	i, ok := greatestLowerBound(len(fm.mappings), func(i int) int {
		return cmpPos(fm.mappings[i].line, fm.mappings[i].column, line, col)
	})
	if !ok || int(fm.mappings[i].nameIndex) >= len(fm.names) {
		return "", false
	}
	return fm.names[fm.mappings[i].nameIndex], true
}

type hermesFunctionMap struct {
	names    []string
	mappings []hermesScopeOffset
}

type hermesScopeOffset struct {
	line, column, nameIndex uint32
}

// sourceMapError is a sourcemap::Error, whose Display is the text.
type sourceMapError struct{ msg string }

func (e *sourceMapError) Error() string { return e.msg }

func smError(format string, args ...any) error {
	return &sourceMapError{fmt.Sprintf(format, args...)}
}

// decodeSlice is sourcemap::decode_slice, with an index map flattened as
// SourceMapCacheWriter::new does.
func decodeSlice(b []byte) (*decodedMap, error) {
	b, err := stripJunkHeader(b)
	if err != nil {
		return nil, err
	}
	raw, err := parseRawSourceMap(b)
	if err != nil {
		return nil, smError("bad json: %s", err)
	}
	return decodeCommon(raw)
}

func isJunkJSON(c byte) bool { return c == ')' || c == ']' || c == '}' || c == '\'' }

func stripJunkHeader(b []byte) ([]byte, error) {
	if len(b) == 0 || !isJunkJSON(b[0]) {
		return b, nil
	}
	needNewline := false
	for i, c := range b {
		switch {
		case needNewline && c != '\n':
			return nil, errors.New("expected newline")
		case isJunkJSON(c):
		case c == '\r':
			needNewline = true
		case c == '\n':
			return b[i:], nil
		}
	}
	return b[len(b):], nil
}

// decodeCommon is sourcemap's decode_common. An index map decodes all its
// sections before it is flattened, so a section that fails to decode wins
// over one that cannot be flattened.
func decodeCommon(raw *rawSourceMap) (*decodedMap, error) {
	idx, m, err := decodeAny(raw)
	if err != nil || m != nil {
		return m, err
	}
	return idx.flatten()
}

func decodeAny(raw *rawSourceMap) (*indexMap, *decodedMap, error) {
	switch {
	case raw.sections != nil:
		idx, err := decodeIndex(raw)
		return idx, nil, err
	case raw.facebookSources != nil:
		m, err := decodeHermes(raw)
		return nil, m, err
	}
	m, err := decodeRegular(raw)
	return nil, m, err
}

func decodeRegular(raw *rawSourceMap) (*decodedMap, error) {
	var names []string
	if raw.names != nil {
		names = *raw.names
	}
	var rawSources []*string
	if raw.sources != nil {
		rawSources = *raw.sources
	}
	mappings, rangeMappings := deref(raw.mappings), deref(raw.rangeMappings)
	tokens := make([]rawToken, 0, strings.Count(mappings, ",")+strings.Count(mappings, ";")+10)

	var srcID, srcLine, srcCol, nameID uint32
	var nums []int64
	var rmi []bool
	rangeLines := strings.Split(rangeMappings, ";")
	for dstLine, line := range strings.Split(mappings, ";") {
		if line == "" {
			continue
		}
		var rmiText string
		if dstLine < len(rangeLines) {
			rmiText = rangeLines[dstLine]
		}
		var err error
		if rmi, err = decodeRMI(rmiText, rmi[:0]); err != nil {
			return nil, err
		}
		var dstCol uint32
		for lineIndex, segment := range strings.Split(line, ",") {
			if segment == "" {
				continue
			}
			nums = nums[:0]
			if nums, err = parseVLQSegment(segment, nums); err != nil {
				return nil, err
			}
			switch len(nums) {
			case 1, 4, 5:
			default:
				return nil, smError("got %d segments, expected 4 or 5", len(nums))
			}
			dstCol = uint32(int64(dstCol) + nums[0])
			t := rawToken{dstLine: uint32(dstLine), dstCol: dstCol, srcLine: noID, srcCol: noID, srcID: noID, nameID: noID}
			if len(nums) > 1 {
				srcID = uint32(int64(srcID) + nums[1])
				if srcID >= uint32(len(rawSources)) {
					return nil, smError("bad reference to source #%d", srcID)
				}
				srcLine = uint32(int64(srcLine) + nums[2])
				srcCol = uint32(int64(srcCol) + nums[3])
				t.srcID, t.srcLine, t.srcCol = srcID, srcLine, srcCol
				if len(nums) > 4 {
					nameID = uint32(int64(nameID) + nums[4])
					if nameID >= uint32(len(names)) {
						return nil, smError("bad reference to name #%d", nameID)
					}
					t.nameID = nameID
				}
			}
			t.isRange = lineIndex < len(rmi) && rmi[lineIndex]
			tokens = append(tokens, t)
		}
	}

	sources := make([]string, len(rawSources))
	for i, s := range rawSources {
		sources[i] = deref(s)
	}
	if root := deref(raw.sourceRoot); root != "" {
		for i, s := range sources {
			sources[i] = prefixSource(root, s)
		}
	}
	var contents []*string
	if raw.sourcesContent != nil {
		contents = *raw.sourcesContent
	}
	return newDecodedMap(tokens, names, sources, contents), nil
}

// newDecodedMap is SourceMap::new, which sorts the tokens by their minified
// position with sort_unstable_by_key.
func newDecodedMap(tokens []rawToken, names, sources []string, contents []*string) *decodedMap {
	slices.SortStableFunc(tokens, func(a, b rawToken) int {
		if c := cmp.Compare(a.dstLine, b.dstLine); c != 0 {
			return c
		}
		return cmp.Compare(a.dstCol, b.dstCol)
	})
	return &decodedMap{tokens: tokens, names: names, sources: sources, contents: contents}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func prefixSource(root, source string) string {
	root = strings.TrimSuffix(root, "/")
	if source != "" && (strings.HasPrefix(source, "/") || strings.HasPrefix(source, "http:") || strings.HasPrefix(source, "https:")) {
		return source
	}
	return root + "/" + source
}

// decodeRMI decodes a line of rangeMappings into one bit per segment.
func decodeRMI(s string, bits []bool) ([]bool, error) {
	for i := 0; i < len(s); i++ {
		v := b64Value(s[i])
		if v < 0 || s[i] == 0x7F {
			return nil, smError("invalid base64 character: %c", rune(s[i]))
		}
		for k := 0; k < 6; k++ {
			bits = append(bits, v>>k&1 == 1)
		}
	}
	return bits, nil
}

// b64Value is the table of sourcemap's vlq.rs: -1 for a byte outside the
// alphabet, and -2 for DEL, a quirk of the table.
func b64Value(c byte) int64 {
	switch {
	case c >= 'A' && c <= 'Z':
		return int64(c - 'A')
	case c >= 'a' && c <= 'z':
		return int64(c-'a') + 26
	case c >= '0' && c <= '9':
		return int64(c-'0') + 52
	case c == '+':
		return 62
	case c == '/':
		return 63
	case c == 0x7F:
		return -2
	}
	return -1
}

// parseVLQSegment is parse_vlq_segment_into. A byte outside the alphabet
// reads as a continued digit, as in the Rust table.
func parseVLQSegment(segment string, out []int64) ([]int64, error) {
	var cur int64
	var shift uint
	for i := 0; i < len(segment); i++ {
		enc := b64Value(segment[i])
		val := enc & 0b11111
		cont := enc >> 5
		if shift >= 64 {
			return out, smError("vlq decode caused an overflow")
		}
		cur += val << shift
		shift += 5
		if cont == 0 {
			sign := cur & 1
			cur >>= 1
			if sign != 0 {
				cur = -cur
			}
			out = append(out, cur)
			cur, shift = 0, 0
		}
	}
	switch {
	case cur != 0 || shift != 0:
		return out, smError("leftover cur/shift in vlq decode")
	case len(out) == 0:
		return out, smError("vlq decode did not produce any values")
	}
	return out, nil
}

func decodeHermes(raw *rawSourceMap) (*decodedMap, error) {
	var functionMaps []*hermesFunctionMap
	for _, list := range *raw.facebookSources {
		functionMaps = append(functionMaps, hermesFunctionMapOf(list))
	}
	m, err := decodeRegular(raw)
	if err != nil {
		return nil, err
	}
	m.hermes = true
	m.functionMaps = functionMaps
	return m, nil
}

func hermesFunctionMapOf(list *[]facebookScopeMapping) *hermesFunctionMap {
	if list == nil || len(*list) == 0 {
		return nil
	}
	first := (*list)[0]
	fm := &hermesFunctionMap{names: first.names}
	var line uint32 = 1
	var nameIndex uint32
	var nums []int64
	for _, lineMapping := range strings.Split(first.mappings, ";") {
		if lineMapping == "" {
			continue
		}
		var column uint32
		for _, mapping := range strings.Split(lineMapping, ",") {
			if mapping == "" {
				continue
			}
			var err error
			if nums, err = parseVLQSegment(mapping, nums[:0]); err != nil {
				return nil
			}
			column = uint32(int64(column) + nums[0])
			if len(nums) > 1 {
				nameIndex = uint32(int64(nameIndex) + nums[1])
			}
			if len(nums) > 2 {
				line = uint32(int64(line) + nums[2])
			}
			fm.mappings = append(fm.mappings, hermesScopeOffset{line: line, column: column, nameIndex: nameIndex})
		}
	}
	return fm
}

type section struct {
	line, col uint32
	url       *string
	index     *indexMap
	m         *decodedMap
}

type indexMap struct{ sections []section }

func decodeIndex(raw *rawSourceMap) (*indexMap, error) {
	idx := &indexMap{}
	for _, s := range *raw.sections {
		sec := section{line: s.line, col: s.column, url: s.url}
		if s.m != nil {
			var err error
			if sec.index, sec.m, err = decodeAny(s.m); err != nil {
				return nil, err
			}
		}
		idx.sections = append(idx.sections, sec)
	}
	slices.SortStableFunc(idx.sections, func(a, b section) int {
		return cmpPos(a.line, a.col, b.line, b.col)
	})
	return idx, nil
}

// flatten is SourceMapIndex::flatten.
func (idx *indexMap) flatten() (*decodedMap, error) {
	var tokens []rawToken
	var names, sources []string
	var contents []*string
	nameIDs, sourceIDs := map[string]uint32{}, map[string]uint32{}
	for _, s := range idx.sections {
		m := s.m
		if s.index != nil {
			var err error
			if m, err = s.index.flatten(); err != nil {
				return nil, err
			}
		}
		if m == nil {
			url := "<unknown url>"
			if s.url != nil {
				url = *s.url
			}
			return nil, smError("cannot flatten the indexed sourcemap: Section has an unresolved sourcemap: %s", url)
		}
		srcMap := make([]uint32, len(m.sources))
		for k, source := range m.sources {
			id, ok := sourceIDs[source]
			if !ok {
				id = uint32(len(sources))
				sourceIDs[source] = id
				sources = append(sources, source)
			}
			srcMap[k] = id
			if c := m.content(k); c != nil {
				if len(sources) > len(contents) {
					contents = append(contents, make([]*string, len(sources)-len(contents))...)
				}
				contents[id] = c
			}
		}
		nameMap := make([]uint32, len(m.names))
		for k, name := range m.names {
			id, ok := nameIDs[name]
			if !ok {
				id = uint32(len(names))
				nameIDs[name] = id
				names = append(names, name)
			}
			nameMap[k] = id
		}
		for _, t := range m.tokens {
			if t.dstLine == 0 {
				t.dstCol += s.col
			}
			t.dstLine += s.line
			if t.srcID != noID {
				t.srcID = srcMap[t.srcID]
			}
			if t.nameID != noID {
				t.nameID = nameMap[t.nameID]
			}
			tokens = append(tokens, t)
		}
	}
	return newDecodedMap(tokens, names, sources, contents), nil
}
