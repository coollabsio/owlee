// Package proguard reads ProGuard and R8 mapping files and maps obfuscated
// Java frames back to the original classes, methods, and lines, as Sentry's
// rust-proguard does for the cases that matter to a stack trace.
//
// Parse indexes the class lines of a mapping once. The member lines of a
// class are parsed on each lookup, so memory is the text plus one entry per
// class.
package proguard

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

// MaxLineBytes is the longest line a mapping may have.
const MaxLineBytes = 64 * 1024

// The namespace of a mapping's UUID: UUIDv5 over "guardsquare.com" in the DNS
// namespace, as sentry-cli computes it.
var namespace = uuid.NewSHA1(uuid.NameSpaceDNS, []byte("guardsquare.com"))

// UUID is the mapping's UUID as `sentry-cli proguard uuid` prints it.
func UUID(data []byte) uuid.UUID {
	return uuid.NewSHA1(namespace, data)
}

// Mapping is an indexed mapping file.
type Mapping struct {
	text string
	// By obfuscated class name.
	classes map[string]section
	// R8's `sourceFile` metadata, by original class name.
	sourceFiles map[string]string
}

// section is a class and the byte range of its member lines.
type section struct {
	original   string
	start, end int
}

// Frame is one original frame. Line is 0 when it is unknown.
type Frame struct {
	Class  string
	Method string
	File   string
	Line   int
}

// Parse indexes text. It fails when a line is longer than MaxLineBytes or
// when no line is a class line, as in a file that is not a mapping.
func Parse(text string) (*Mapping, error) {
	m := &Mapping{text: text, classes: map[string]section{}, sourceFiles: map[string]string{}}
	current, open := "", false
	closeSection := func(end int) {
		if open {
			entry := m.classes[current]
			entry.end = end
			m.classes[current] = entry
			open = false
		}
	}
	for start, number := 0, 1; start < len(text); number++ {
		end := strings.IndexByte(text[start:], '\n')
		next := len(text)
		if end < 0 {
			end = len(text)
		} else {
			end += start
			next = end + 1
		}
		if end-start > MaxLineBytes {
			return nil, fmt.Errorf("line %d is longer than %d bytes", number, MaxLineBytes)
		}
		line := strings.TrimSuffix(text[start:end], "\r")
		switch {
		case line == "" || line[0] == ' ' || line[0] == '\t':
		case line[0] == '#':
			if open {
				if file, ok := sourceFileOf(line); ok {
					m.sourceFiles[m.classes[current].original] = file
				}
			}
		default:
			original, obfuscated, ok := classLine(line)
			if !ok {
				break
			}
			closeSection(start)
			if _, seen := m.classes[obfuscated]; seen {
				// A second section of the same name keeps the first.
				break
			}
			current, open = obfuscated, true
			m.classes[obfuscated] = section{original: original, start: next}
		}
		start = next
	}
	closeSection(len(text))
	if len(m.classes) == 0 {
		return nil, fmt.Errorf("it has no class line, so it is not a ProGuard mapping")
	}
	return m, nil
}

// Size is about the bytes the mapping holds in memory.
func (m *Mapping) Size() int {
	return len(m.text) + 64*len(m.classes) + 48*len(m.sourceFiles)
}

// Class is the original name of an obfuscated class.
func (m *Mapping) Class(obfuscated string) (string, bool) {
	entry, ok := m.classes[obfuscated]
	return entry.original, ok
}

// Frames is the original frames of an obfuscated frame, innermost first: an
// inlined call chain gives several frames, with the method that the code was
// inlined into last. line is 0 when the frame has none. Frames is nil when the
// mapping does not name the class. A class whose method the mapping does not
// name at that line gives one frame with the original class and the method
// name as it was.
func (m *Mapping) Frames(class, method string, line int) []Frame {
	entry, ok := m.classes[class]
	if !ok {
		return nil
	}
	var members []member
	for rest := m.text[entry.start:entry.end]; rest != ""; {
		var text string
		text, rest, _ = strings.Cut(rest, "\n")
		if parsed, ok := memberLine(strings.TrimSuffix(text, "\r")); ok && parsed.obfuscated == method {
			members = append(members, parsed)
		}
	}
	var picked []member
	if line > 0 {
		for _, candidate := range members {
			if candidate.ranged() && candidate.start <= line && line <= candidate.end {
				picked = append(picked, candidate)
			}
		}
	}
	if len(picked) == 0 {
		for _, candidate := range members {
			if !candidate.ranged() {
				picked = []member{candidate}
				break
			}
		}
	}
	if len(picked) == 0 && line == 0 && len(members) > 0 {
		// No line to pick an entry by: the outermost entry of the first range
		// group, the method that holds the code, as retrace reports it.
		first := members[0]
		outermost := first
		for _, candidate := range members[1:] {
			if candidate.start != first.start || candidate.end != first.end {
				break
			}
			outermost = candidate
		}
		return []Frame{m.frameOf(entry.original, outermost)}
	}
	if len(picked) == 0 {
		return []Frame{{Class: entry.original, Method: method, File: m.fileOf(entry.original, entry.original), Line: line}}
	}
	frames := make([]Frame, 0, len(picked))
	for _, found := range picked {
		frame := m.frameOf(entry.original, found)
		frame.Line = found.lineFor(line)
		frames = append(frames, frame)
	}
	return frames
}

// frameOf is the frame of a member line of class outer, with no line.
func (m *Mapping) frameOf(outer string, found member) Frame {
	owner := outer
	if found.class != "" {
		owner = found.class
	}
	return Frame{Class: owner, Method: found.original, File: m.fileOf(owner, outer)}
}

// fileOf is the source file of class: R8's metadata, else a name made from
// the class, with the extension of the outer class's file.
func (m *Mapping) fileOf(class, outer string) string {
	file := m.sourceFiles[class]
	if file == "R8$$SyntheticClass" {
		return outerName(class)
	}
	if file != "" {
		return file
	}
	return synthesizeFile(class, m.sourceFiles[outer])
}

// outerName is the simple name of the outermost class: `Main` for
// `com.example.Main$Inner`.
func outerName(class string) string {
	name := class[strings.LastIndexByte(class, '.')+1:]
	name, _, _ = strings.Cut(name, "$")
	return name
}

// synthesizeFile is `<Outer>.java`, `<Name>.kt` for a `NameKt` segment, or
// the extension of reference.
func synthesizeFile(class, reference string) string {
	name := class[strings.LastIndexByte(class, '.')+1:]
	for segment := range strings.SplitSeq(name, "$") {
		if base, ok := strings.CutSuffix(segment, "Kt"); ok && base != "" {
			return base + ".kt"
		}
	}
	extension := ".java"
	if dot := strings.LastIndexByte(reference, '.'); dot >= 0 {
		extension = reference[dot:]
	}
	return outerName(class) + extension
}

// classLine reads `original.Class -> a.b:`.
func classLine(line string) (string, string, bool) {
	original, rest, ok := strings.Cut(line, " -> ")
	if !ok || original == "" || strings.ContainsAny(original, " \t") {
		return "", "", false
	}
	obfuscated, ok := strings.CutSuffix(strings.TrimRight(rest, " \t"), ":")
	if !ok || obfuscated == "" || strings.ContainsAny(obfuscated, " \t:") {
		return "", "", false
	}
	return original, obfuscated, true
}

// sourceFileOf reads R8's `# {"id":"sourceFile","fileName":"Main.kt"}`.
func sourceFileOf(line string) (string, bool) {
	body := strings.TrimSpace(strings.TrimPrefix(line, "#"))
	if !strings.HasPrefix(body, "{") || !strings.Contains(body, `"sourceFile"`) {
		return "", false
	}
	var record struct {
		ID       string `json:"id"`
		FileName string `json:"fileName"`
	}
	if json.Unmarshal([]byte(body), &record) != nil || record.ID != "sourceFile" || record.FileName == "" {
		return "", false
	}
	return record.FileName, true
}

// member is a method line:
// `[start:end:]type [original.Class.]method(args)[:originalStart[:originalEnd]] -> obfuscated`.
type member struct {
	start, end int
	hasRange   bool
	// The class the method was inlined from, empty for the section's class.
	class            string
	original         string
	obfuscated       string
	originalStart    int
	hasOriginalStart bool
	originalEnd      int
	hasOriginalEnd   bool
}

// ranged reports whether the entry is keyed by an obfuscated line range. A
// `0:0` range counts as none.
func (m member) ranged() bool { return m.hasRange && m.end > 0 }

func (m member) lineFor(line int) int {
	switch {
	case !m.hasOriginalStart:
		return line
	case !m.ranged() || !m.hasOriginalEnd || m.originalEnd == m.originalStart:
		return m.originalStart
	default:
		return m.originalStart + line - m.start
	}
}

func memberLine(line string) (member, bool) {
	var found member
	text := strings.TrimLeft(line, " \t")
	if len(text) == len(line) || strings.HasPrefix(text, "#") {
		return found, false
	}
	left, obfuscated, ok := cutLast(text, " -> ")
	if !ok {
		return found, false
	}
	found.obfuscated = strings.TrimSpace(obfuscated)
	if start, rest, ok := leadingNumber(left); ok {
		end, rest, ok := leadingNumber(rest)
		if !ok {
			return found, false
		}
		found.start, found.end, found.hasRange, left = start, end, true, rest
	}
	_, signature, ok := strings.Cut(left, " ")
	if !ok {
		return found, false
	}
	open := strings.IndexByte(signature, '(')
	closing := strings.LastIndexByte(signature, ')')
	if open <= 0 || closing < open {
		// A field.
		return found, false
	}
	name := signature[:open]
	if dot := strings.LastIndexByte(name, '.'); dot >= 0 {
		found.class, name = name[:dot], name[dot+1:]
	}
	if name == "" {
		return found, false
	}
	found.original = name
	if rest, ok := strings.CutPrefix(signature[closing+1:], ":"); ok {
		first, second, hasSecond := strings.Cut(rest, ":")
		value, err := strconv.Atoi(first)
		if err != nil || value < 0 {
			return found, false
		}
		found.originalStart, found.hasOriginalStart = value, true
		if hasSecond {
			value, err := strconv.Atoi(second)
			if err != nil || value < 0 {
				return found, false
			}
			found.originalEnd, found.hasOriginalEnd = value, true
		}
	}
	return found, true
}

// leadingNumber reads `<digits>:` at the start of text.
func leadingNumber(text string) (int, string, bool) {
	digits, rest, ok := strings.Cut(text, ":")
	if !ok || digits == "" || len(digits) > 9 || strings.Trim(digits, "0123456789") != "" {
		return 0, text, false
	}
	value, _ := strconv.Atoi(digits)
	return value, rest, true
}

func cutLast(text, separator string) (string, string, bool) {
	index := strings.LastIndex(text, separator)
	if index < 0 {
		return text, "", false
	}
	return text[:index], text[index+len(separator):], true
}
