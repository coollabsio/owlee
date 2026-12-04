// Package sourcemap builds a lookup cache from a minified JavaScript file and
// its source map, and resolves minified positions to original ones and to
// the name of the function each position is in. It follows the behavior of
// the Rust libraries symbolic-sourcemapcache 13.9.0 (SourceMapCacheWriter,
// SourceMapCache::lookup), sourcemap 9.3.2 (decoding), and js-source-scopes
// 0.7.3 with swc_ecma_parser 27.0.7 (scope names of the minified source), so
// the comments name their functions.
package sourcemap

import "errors"

// ScopeKind is ScopeLookupResult: the function a position is in.
type ScopeKind uint8

const (
	ScopeUnknown ScopeKind = iota
	ScopeAnonymous
	ScopeNamed
)

// File is an original source file of the map.
type File struct {
	// The entry of `sources`, "" when the map has fewer sources than contents.
	Name string
	// The entry of `sourcesContent`, nil when the map has none.
	Source *string
}

// Location is SourceLocation. Line and Column are 0-based.
type Location struct {
	// nil when the token names no source file.
	File      *File
	Line      uint32
	Column    uint32
	Scope     ScopeKind
	ScopeName string
}

// Cache is a built SourceMapCache.
type Cache struct {
	// positions are the minified positions of the mappings, in token order.
	positions []position
	mappings  []mapping
	files     []File
	size      int
}

type position struct{ line, column uint32 }

// mapping is the original location of a minified position. Strings of the
// string table are compared by value, so name keeps the token name for the dedup of equal
// consecutive mappings.
type mapping struct {
	file      uint32
	line      uint32
	column    uint32
	name      string
	hasName   bool
	scope     ScopeKind
	scopeName string
}

// Build is SourceMapCacheWriter::new over String::from_utf8_lossy of both
// inputs. The error text is the Display text of SourceMapCacheWriterError.
// With an empty minified source the scopes are unknown.
func Build(minified, sourceMap []byte) (*Cache, error) {
	sm, err := decodeSlice([]byte(fromUTF8Lossy(sourceMap)))
	if err != nil {
		return nil, err
	}
	source := fromUTF8Lossy(minified)
	if sm.hermes {
		source = ""
	}
	scopes, err := extractScopeNames(source)
	if err != nil {
		scopes = nil
	}
	ctx, err := newSourceContext(source)
	if err != nil {
		return nil, err
	}
	resolved := make([]indexScope, len(scopes))
	for i, s := range scopes {
		resolved[i] = indexScope{start: s.start, end: s.end}
		if s.name == nil {
			resolved[i].name, resolved[i].named = closingName(ctx, sm, s.start, s.end)
			continue
		}
		name := resolveName(ctx, sm, s.name)
		named := name != ""
		if name == s.name.String() {
			if closing, ok := closingName(ctx, sm, s.start, s.end); ok {
				name = closing
			}
		}
		resolved[i].name, resolved[i].named = name, named
	}
	index, err := newScopeIndex(resolved)
	if err != nil {
		return nil, err
	}
	type scopeAt struct {
		pos   position
		kind  ScopeKind
		named string
	}
	var scopePositions []scopeAt
	for _, r := range index.ranges {
		if p, ok := ctx.offsetToPosition(r.offset); ok {
			kind, name := index.result(r.name)
			scopePositions = append(scopePositions, scopeAt{p, kind, name})
		}
	}
	lookupScope := func(t rawToken) (ScopeKind, string) {
		if sm.hermes {
			tok, ok := sm.lookupToken(t.dstLine, t.dstCol)
			if !ok {
				return ScopeUnknown, ""
			}
			if name, ok := sm.scopeForToken(tok); ok {
				return ScopeNamed, name
			}
			return ScopeUnknown, ""
		}
		i, found := binarySearch(len(scopePositions), func(i int) int {
			p := scopePositions[i].pos
			return cmpPos(p.line, p.column, t.dstLine, t.dstCol)
		})
		if !found && i > 0 {
			i--
		}
		if i >= len(scopePositions) {
			return ScopeUnknown, ""
		}
		return scopePositions[i].kind, scopePositions[i].named
	}

	c := &Cache{files: make([]File, len(sm.sources))}
	c.size = 32 + 16*len(c.files)
	for i, name := range sm.sources {
		c.files[i] = File{Name: name, Source: sm.content(i)}
		c.size += len(name) + len(deref(c.files[i].Source))
	}
	var last *mapping
	for _, t := range sm.tokens {
		kind, scopeName := lookupScope(t)
		m := mapping{file: t.srcID, line: t.srcLine, column: t.srcCol, scope: kind, scopeName: scopeName}
		if int(m.file) >= len(c.files) {
			m.file = noID
		}
		m.name, m.hasName = sm.name(t)
		if last != nil && *last == m {
			continue
		}
		c.positions = append(c.positions, position{t.dstLine, t.dstCol})
		c.mappings = append(c.mappings, m)
		last = &c.mappings[len(c.mappings)-1]
	}
	c.size += 28 * len(c.mappings)
	return c, nil
}

// Lookup is SourceMapCache::lookup at a 0-based line and column (UTF-16
// units). False is None.
func (c *Cache) Lookup(line, column uint32) (Location, bool) {
	i, found := binarySearch(len(c.positions), func(i int) int {
		return cmpPos(c.positions[i].line, c.positions[i].column, line, column)
	})
	if !found {
		if i == 0 {
			return Location{}, false
		}
		i--
	}
	if c.positions[i].line < line {
		return Location{}, false
	}
	m := c.mappings[i]
	if m.file == noID && m.line == noID && m.column == noID {
		return Location{}, false
	}
	loc := Location{Line: m.line, Column: m.column, Scope: m.scope, ScopeName: m.scopeName}
	if int(m.file) < len(c.files) {
		loc.File = &c.files[m.file]
	}
	return loc, true
}

// Size is about the bytes the cache holds, the weight of the in-memory cache.
func (c *Cache) Size() int {
	return c.size
}

// closingName is SourceMapCacheWriter::try_resolve_closing_name: the name of
// the token at the last character of a scope, when that token starts there
// and ends at the scope.
func closingName(ctx *sourceContext, sm *decodedMap, start, end uint32) (string, bool) {
	p, ok := ctx.offsetToPosition(end - 1)
	if !ok {
		return "", false
	}
	t, ok := sm.lookupToken(p.line, p.column)
	if !ok || t.raw.dstLine != p.line || t.raw.dstCol != p.column {
		return "", false
	}
	if past, ok := ctx.offsetToPosition(end); ok {
		if pt, ok := sm.lookupToken(past.line, past.column); ok && pt.raw == t.raw {
			return "", false
		}
	}
	return sm.name(t.raw)
}

var errSourceContext = errors.New("source could not be converted to source context")
