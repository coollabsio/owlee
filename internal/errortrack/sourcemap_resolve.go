package errortrack

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/coollabsio/owlee/internal/errortrack/sourcemap"
)

// Resolution of minified JavaScript frames with source maps found by debug ID.
// The caller fetches the caches that sourcemapDebugIDs names, then
// resolveJSFrames rewrites the raw event in place.

// Frames of further debug IDs stay minified (D13).
const maxSourcemapsPerEvent = 10

const (
	contextLines    = 5
	maxContextChars = 150
)

// sourcemapDebugIDs is the debug IDs whose caches resolveJSFrames needs, in
// frame order. Empty when the event names no source map image, so most events
// cost nothing.
func sourcemapDebugIDs(raw any) []uuid.UUID {
	images := imagesOf(raw)
	if len(images) == 0 {
		return nil
	}
	ids := matchedIDs(raw, images)
	if len(ids) > maxSourcemapsPerEvent {
		ids = ids[:maxSourcemapsPerEvent]
	}
	return ids
}

// resolveJSFrames rewrites each frame that matches a source map image to its
// original location, and adds an `errors` entry for each problem. lookup gives
// the cache of a debug ID, or nil when the app has no such file. It returns
// whether the event changed.
func resolveJSFrames(raw any, lookup func(uuid.UUID) *sourcemap.Cache) bool {
	images := imagesOf(raw)
	if len(images) == 0 {
		return false
	}
	caches := map[uuid.UUID]*sourcemap.Cache{}
	for index, id := range matchedIDs(raw, images) {
		if index == maxSourcemapsPerEvent {
			break
		}
		caches[id] = lookup(id)
	}
	var problems resolveErrors
	changed := false
	forEachFrame(raw, func(frame map[string]any) {
		matched, ok := matchFrame(frame, images)
		if !ok {
			return
		}
		cache, known := caches[matched.debugID]
		kind := "js_invalid_source"
		switch {
		case !known:
			kind = "js_too_many_sources"
		case cache == nil:
			kind = "js_no_source"
		default:
			if location, found := cache.Lookup(matched.lineno-1, max(matched.colno, 1)-1); found {
				applyLocation(frame, location, matched.url)
				changed = true
				return
			}
		}
		problems.add(kind, matched.url, matched.debugID)
	})
	if problems.writeTo(raw) {
		changed = true
	}
	return changed
}

type matchedFrame struct {
	debugID uuid.UUID
	// abs_path without an `async ` prefix, the image's code_file.
	url    string
	lineno uint32
	colno  uint32
}

func forEachFrame(raw any, visit func(map[string]any)) {
	for _, key := range []string{"exception", "threads"} {
		values, _ := getArray(get(raw, key), "values")
		for _, value := range values {
			frames, _ := getArray(get(value, "stacktrace"), "frames")
			for _, frame := range frames {
				if object, ok := frame.(map[string]any); ok {
					visit(object)
				}
			}
		}
	}
}

// imagesOf maps code_file to debug ID, from debug_meta.images of type sourcemap.
func imagesOf(raw any) map[string]uuid.UUID {
	images := map[string]uuid.UUID{}
	list, _ := getArray(get(raw, "debug_meta"), "images")
	for _, image := range list {
		if kind, _ := getString(image, "type"); kind != "sourcemap" {
			continue
		}
		codeFile, ok := getString(image, "code_file")
		if !ok {
			continue
		}
		text, ok := getString(image, "debug_id")
		if !ok {
			continue
		}
		if id, err := uuid.Parse(strings.TrimSpace(text)); err == nil {
			images[codeFile] = id
		}
	}
	return images
}

// matchedIDs is the distinct debug IDs of the matched frames, in the order
// frames name them.
func matchedIDs(raw any, images map[string]uuid.UUID) []uuid.UUID {
	var ids []uuid.UUID
	forEachFrame(raw, func(frame map[string]any) {
		if matched, ok := matchFrame(frame, images); ok && !slices.Contains(ids, matched.debugID) {
			ids = append(ids, matched.debugID)
		}
	})
	return ids
}

// framePath is abs_path, else filename. The browser SDK sends only filename
// and sets the image's code_file from it.
func framePath(frame map[string]any) (string, bool) {
	value, ok := frame["abs_path"]
	if !ok {
		value = frame["filename"]
	}
	text, ok := value.(string)
	return text, ok
}

func matchFrame(frame map[string]any, images map[string]uuid.UUID) (matchedFrame, bool) {
	path, ok := framePath(frame)
	if !ok || path == "native" || path == "[native code]" {
		return matchedFrame{}, false
	}
	lineno, ok := asU64(frame["lineno"])
	if !ok || lineno == 0 || lineno > 1<<32-1 {
		return matchedFrame{}, false
	}
	url := strings.TrimPrefix(path, "async ")
	debugID, ok := images[url]
	if !ok {
		return matchedFrame{}, false
	}
	colno := uint64(0)
	if column, ok := asU64(frame["colno"]); ok {
		colno = min(column, 1<<32-1)
	}
	return matchedFrame{debugID: debugID, url: url, lineno: uint32(lineno), colno: uint32(colno)}, true
}

func applyLocation(frame map[string]any, location sourcemap.Location, url string) {
	var origAbsPath any
	if path, ok := framePath(frame); ok {
		origAbsPath = path
	}
	data := map[string]any{
		"sourcemap":     url,
		"resolved_with": "debug_id",
		"orig_lineno":   frame["lineno"],
		"orig_colno":    frame["colno"],
		"orig_function": frame["function"],
		"orig_abs_path": origAbsPath,
	}
	frame["lineno"] = json.Number(strconv.FormatUint(uint64(location.Line)+1, 10))
	frame["colno"] = json.Number(strconv.FormatUint(uint64(location.Column)+1, 10))

	if location.File != nil && location.File.Name != "" {
		name := location.File.Name
		absPath := joinPaths(url, name)
		filename := name
		if strings.HasPrefix(name, "webpack:") {
			filename = webpackFilename(name)
		}
		vendor := strings.Contains(absPath, "/node_modules/") ||
			strings.Contains(filename, "/node_modules/") ||
			(strings.HasPrefix(name, "webpack:") && strings.HasPrefix(filename, "~/"))
		if vendor {
			frame["in_app"] = false
		}
		frame["abs_path"] = absPath
		frame["filename"] = filename
	}

	switch location.Scope {
	case sourcemap.ScopeNamed:
		frame["function"] = location.ScopeName
	case sourcemap.ScopeAnonymous:
		frame["function"] = "<anonymous>"
	}

	for _, key := range []string{"pre_context", "context_line", "post_context"} {
		delete(frame, key)
	}
	if location.File != nil && location.File.Source != nil {
		line := int(location.Line)
		first := max(line-contextLines, 0)
		lines := sourceLines(*location.File.Source, first, line-first+contextLines+1)
		if len(lines) > line-first {
			post := slices.Clone(lines[line-first+1:])
			context := lines[line-first]
			pre := lines[:line-first]
			frame["pre_context"] = textList(pre)
			frame["context_line"] = context
			frame["post_context"] = textList(post)
		}
	}

	if existing, ok := frame["data"].(map[string]any); ok {
		for key, value := range data {
			existing[key] = value
		}
	} else {
		frame["data"] = data
	}
}

// sourceLines is count lines of source from line first on, each line cut to
// maxContextChars characters. Lines end at `\n`, a `\r` before it is dropped,
// and a final `\n` starts no empty line.
func sourceLines(source string, first, count int) []string {
	var lines []string
	for index := 0; source != "" && len(lines) < count; index++ {
		line, rest, found := strings.Cut(source, "\n")
		if found {
			line = strings.TrimSuffix(line, "\r")
		}
		source = rest
		if index >= first {
			lines = append(lines, cutChars(line, maxContextChars))
		}
	}
	return lines
}

func cutChars(text string, limit int) string {
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	count := 0
	for index := range text {
		if count == limit {
			return text[:index]
		}
		count++
	}
	return text
}

func textList(lines []string) []any {
	list := make([]any, len(lines))
	for index, line := range lines {
		list[index] = line
	}
	return list
}

// joinPaths is path relative to the minified file's URL. A path with its own
// scheme stays as it is, and `~/` means the root of the origin.
func joinPaths(base, path string) string {
	if strings.Contains(path, "://") || strings.HasPrefix(path, "webpack:") {
		return path
	}
	origin, basePath := "", base
	if scheme, rest, ok := strings.Cut(base, "://"); ok {
		slash := strings.IndexByte(rest, '/')
		if slash < 0 {
			slash = len(rest)
		}
		origin, basePath = scheme+"://"+rest[:slash], rest[slash:]
	}
	path = strings.TrimPrefix(path, "~")
	var segments []string
	if !strings.HasPrefix(path, "/") {
		for segment := range strings.SplitSeq(basePath, "/") {
			if segment != "" {
				segments = append(segments, segment)
			}
		}
		if len(segments) > 0 {
			segments = segments[:len(segments)-1]
		}
	}
	for segment := range strings.SplitSeq(path, "/") {
		switch segment {
		case "", ".":
		case "..":
			if len(segments) > 0 {
				segments = segments[:len(segments)-1]
			}
		default:
			segments = append(segments, segment)
		}
	}
	return origin + "/" + strings.Join(segments, "/")
}

// webpackFilename: `webpack://<ns>/./src/x.ts` becomes `./src/x.ts`,
// `webpack:///x` becomes `x`, and a path with `/~/` keeps the `~/` from there on.
func webpackFilename(name string) string {
	if _, rest, ok := strings.Cut(name, "/~/"); ok {
		return "~/" + rest
	}
	if rest, ok := strings.CutPrefix(name, "webpack:///"); ok {
		return rest
	}
	if rest, ok := strings.CutPrefix(name, "webpack://"); ok {
		if _, path, ok := strings.Cut(rest, "/"); ok {
			if path, ok := strings.CutPrefix(path, "./"); ok {
				return "./" + path
			}
		}
	}
	return name
}

type resolveError struct {
	kind    string
	url     string
	debugID uuid.UUID
}

// resolveErrors holds at most one entry per type and debug ID.
type resolveErrors []resolveError

func (e *resolveErrors) add(kind, url string, debugID uuid.UUID) {
	if !slices.ContainsFunc(*e, func(seen resolveError) bool { return seen.kind == kind && seen.debugID == debugID }) {
		*e = append(*e, resolveError{kind, url, debugID})
	}
}

func (e resolveErrors) writeTo(raw any) bool {
	event, ok := raw.(map[string]any)
	if len(e) == 0 || !ok {
		return false
	}
	list, _ := event["errors"].([]any)
	if list == nil {
		list = []any{}
	}
	for _, problem := range e {
		list = append(list, map[string]any{"type": problem.kind, "url": problem.url, "debug_id": problem.debugID.String()})
	}
	event["errors"] = list
	return true
}
