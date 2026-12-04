package sourcemap

import (
	"errors"
	"math"
	"slices"
	"strings"
)

// This file ports js-source-scopes 0.7.3: ScopeName, SourceContext,
// NameResolver, and ScopeIndex. scopes_parse.go ports extract_scope_names.

// nameComponent is NameComponent: an identifier of the source, with its byte
// range, or an interpolated text with none.
type nameComponent struct {
	text       string
	start, end uint32
	hasRange   bool
}

// scopeName is ScopeName.
type scopeName struct {
	components []nameComponent
}

func (n *scopeName) String() string {
	var b strings.Builder
	for _, c := range n.components {
		b.WriteString(c.text)
	}
	return b.String()
}

func (n *scopeName) pushFront(c nameComponent) {
	n.components = slices.Insert(n.components, 0, c)
}

func (n *scopeName) pushBack(c nameComponent) {
	n.components = append(n.components, c)
}

func interp(text string) nameComponent { return nameComponent{text: text} }

// scope is one entry of Scopes: a byte range and its name, nil when no name
// was inferred.
type scope struct {
	start, end uint32
	name       *scopeName
}

// sourceChunks is CHUNKS of SourceContext: one index entry per 128 chars.
const sourceChunks = 128

type sourceMapping struct{ offset, line, column uint32 }

// sourceContext is SourceContext: byte offsets to 0-based lines and UTF-16
// columns.
type sourceContext struct {
	src   string
	index []sourceMapping
}

func newSourceContext(src string) (*sourceContext, error) {
	if uint64(len(src)) > math.MaxUint32 {
		return nil, errSourceContext
	}
	ctx := &sourceContext{src: src}
	var line, column uint32
	i := 0
	for offset, r := range src {
		if i%sourceChunks == 0 {
			ctx.index = append(ctx.index, sourceMapping{uint32(offset), line, column})
		}
		i++
		if r == '\n' {
			line++
			column = 0
		} else {
			column += utf16Len(r)
		}
	}
	return ctx, nil
}

func utf16Len(r rune) uint32 {
	if r >= 0x10000 {
		return 2
	}
	return 1
}

// offsetToPosition is SourceContext::offset_to_position. False is None, also
// for the offset at the end of the source.
func (c *sourceContext) offsetToPosition(offset uint32) (position, bool) {
	i, found := binarySearch(len(c.index), func(i int) int { return cmpU32(c.index[i].offset, offset) })
	var m sourceMapping
	switch {
	case found:
		m = c.index[i]
	case i > 0:
		m = c.index[i-1]
	}
	line, column := m.line, m.column
	byteOffset := int(m.offset)
	if byteOffset > len(c.src) {
		return position{}, false
	}
	for _, r := range c.src[byteOffset:] {
		if byteOffset >= int(offset) {
			return position{line, column}, true
		}
		byteOffset += len(string(r))
		if r == '\n' {
			line++
			column = 0
		} else {
			column += utf16Len(r)
		}
	}
	return position{}, false
}

// resolveName is NameResolver::resolve_name.
func resolveName(ctx *sourceContext, sm *decodedMap, name *scopeName) string {
	var b strings.Builder
	for _, c := range name.components {
		if mapped, ok := mapComponent(ctx, sm, c); ok {
			b.WriteString(mapped)
		} else {
			b.WriteString(c.text)
		}
	}
	return b.String()
}

// mapComponent is NameResolver::try_map_token.
func mapComponent(ctx *sourceContext, sm *decodedMap, c nameComponent) (string, bool) {
	if !c.hasRange {
		return "", false
	}
	if name, ok := nameAt(ctx, sm, c.start); ok {
		return name, true
	}
	return nameAt(ctx, sm, c.end)
}

// nameAt is NameResolver::lookup_name_at.
func nameAt(ctx *sourceContext, sm *decodedMap, offset uint32) (string, bool) {
	p, ok := ctx.offsetToPosition(offset)
	if !ok {
		return "", false
	}
	t, ok := sm.lookupToken(p.line, p.column)
	if !ok {
		return "", false
	}
	minCol := p.column
	if minCol > 0 {
		minCol--
	}
	if t.raw.dstLine != p.line || t.raw.dstCol < minCol {
		return "", false
	}
	if name, ok := sm.name(t.raw); ok {
		return name, true
	}
	if t.raw.dstCol == 0 {
		return "", false
	}
	prev, ok := sm.lookupToken(t.raw.dstLine, t.raw.dstCol-1)
	if !ok || prev.raw.srcID != t.raw.srcID || prev.raw.srcLine != t.raw.srcLine || prev.srcCol() != t.srcCol() {
		return "", false
	}
	return sm.name(prev.raw)
}

const (
	globalScope    = math.MaxUint32
	anonymousScope = math.MaxUint32 - 1
)

// indexScope is an entry of the scopes ScopeIndex::new takes. named false is
// None.
type indexScope struct {
	start, end uint32
	name       string
	named      bool
}

type scopeRange struct{ offset, name uint32 }

// scopeIndex is ScopeIndex: the offsets where the innermost scope changes,
// sorted.
type scopeIndex struct {
	names  []string
	ranges []scopeRange
}

var errScopeIndex = errors.New("source could not be converted to source context")

type stackEntry struct {
	start, end uint32
	name       uint32
}

// newScopeIndex is ScopeIndex::new. Scopes that are not well nested are an
// error.
func newScopeIndex(scopes []indexScope) (*scopeIndex, error) {
	scopes = slices.Clone(scopes)
	slices.SortStableFunc(scopes, func(a, b indexScope) int { return cmpU32(a.start, b.start) })
	idx := &scopeIndex{}
	ids := map[string]uint32{}
	if len(scopes) > 0 && scopes[0].start != 0 {
		idx.ranges = append(idx.ranges, scopeRange{0, globalScope})
	}
	var stack []stackEntry
	parent := func() uint32 {
		if len(stack) == 0 {
			return globalScope
		}
		return stack[len(stack)-1].name
	}
	for _, s := range scopes {
		// unwind_scope_stack
		for len(stack) > 0 {
			last := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if last.end <= s.start {
				idx.ranges = append(idx.ranges, scopeRange{last.end, parent()})
				continue
			}
			if last.end < s.end {
				return nil, errScopeIndex
			}
			stack = append(stack, last)
			break
		}
		name := uint32(anonymousScope)
		if s.named {
			id, ok := ids[s.name]
			if !ok {
				id = uint32(len(idx.names))
				ids[s.name] = id
				idx.names = append(idx.names, s.name)
			}
			name = id
		}
		idx.ranges = append(idx.ranges, scopeRange{s.start, name})
		if len(stack) > 0 && stack[len(stack)-1].end == s.end {
			stack = stack[:len(stack)-1]
		}
		stack = append(stack, stackEntry{s.start, s.end, name})
	}
	for len(stack) > 0 {
		last := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		idx.ranges = append(idx.ranges, scopeRange{last.end, parent()})
	}
	return idx, nil
}

// result is ScopeIndex::resolve_name.
func (idx *scopeIndex) result(name uint32) (ScopeKind, string) {
	switch {
	case name == globalScope:
		return ScopeUnknown, ""
	case name == anonymousScope:
		return ScopeAnonymous, ""
	case int(name) < len(idx.names):
		return ScopeNamed, idx.names[name]
	}
	return ScopeUnknown, ""
}

// lookup is ScopeIndex::lookup.
func (idx *scopeIndex) lookup(offset uint32) (ScopeKind, string) {
	i, found := binarySearch(len(idx.ranges), func(i int) int { return cmpU32(idx.ranges[i].offset, offset) })
	if !found && i > 0 {
		i--
	}
	if i >= len(idx.ranges) {
		return ScopeUnknown, ""
	}
	return idx.result(idx.ranges[i].name)
}
