package errortrack

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/google/uuid"

	"github.com/coollabsio/owlee/internal/errortrack/sourcemap"
)

// Sentry artifact bundles: a ZIP with a `manifest.json` that names each file's
// type, URL, and headers. Only the source maps and their minified sources are
// kept, paired by the `debug-id` header. Nothing is written to disk.
// (artifact_bundle.rs)

// bundleLimits: sizes are counted while bytes are read, never taken from ZIP headers.
type bundleLimits struct {
	maxEntries    int
	maxFileBytes  uint64
	maxTotalBytes uint64
}

// limitsForBundle: real sentry-cli bundles inflate to about 4.4 times their
// size, so the total allows 10 times.
func limitsForBundle(bundleBytes int) bundleLimits {
	return bundleLimits{maxEntries: 10_000, maxFileBytes: 50 * 1024 * 1024, maxTotalBytes: 10 * uint64(bundleBytes)}
}

type parsedBundle struct {
	files []bundleFile
	// Maps and minified sources with no valid debug ID, and minified sources with no map.
	skipped int64
}

// bundleFile is one source map, gzip compressed, with its minified source
// when the bundle has it.
type bundleFile struct {
	debugID uuid.UUID
	// The minified source's URL, else the map's.
	url   string
	mapGz []byte
	// nil when the bundle has no minified source.
	minifiedGz []byte
}

// bundleError's text is the `detail` that the upload tool prints.
type bundleError struct{ text string }

func (e *bundleError) Error() string { return e.text }

func bundleErr(format string, args ...any) *bundleError {
	return &bundleError{fmt.Sprintf(format, args...)}
}

type manifestFile struct {
	kind    string
	url     string
	headers map[string]string
}

// debugID is the first `debug-id` header in name order, as the Rust BTreeMap
// finds it. A value that is not a UUID is no debug ID.
func (f manifestFile) debugID() (uuid.UUID, bool) {
	names := make([]string, 0, len(f.headers))
	for name := range f.headers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if strings.EqualFold(name, "debug-id") {
			id, err := uuid.Parse(strings.TrimSpace(f.headers[name]))
			return id, err == nil
		}
	}
	return uuid.UUID{}, false
}

type bundleReader struct {
	files  map[string]*zip.File
	limits bundleLimits
	read   uint64
}

func (r *bundleReader) readFile(path string) ([]byte, error) {
	entry, ok := r.files[path]
	if !ok {
		return nil, errMissingFile{path}
	}
	opened, err := entry.Open()
	if err != nil {
		return nil, bundleErr("%s cannot be read: %v", path, err)
	}
	defer opened.Close()
	limit := min(r.limits.maxFileBytes, r.limits.maxTotalBytes-r.read)
	data, err := io.ReadAll(io.LimitReader(opened, int64(limit)+1))
	if err != nil {
		return nil, bundleErr("%s cannot be read: %v", path, err)
	}
	size := uint64(len(data))
	if size > r.limits.maxFileBytes {
		return nil, bundleErr("%s is larger than %d bytes uncompressed.", path, r.limits.maxFileBytes)
	}
	if size > limit {
		return nil, bundleErr("The files in the bundle are larger than %d bytes uncompressed.", r.limits.maxTotalBytes)
	}
	r.read += size
	return data, nil
}

type errMissingFile struct{ path string }

func (e errMissingFile) Error() string {
	return e.path + " is in manifest.json but not in the bundle."
}

// parseBundle fails on the first map that does not parse, naming its zip
// path. Each map and minified source is compressed as soon as it is checked,
// so memory holds only one raw pair at a time.
func parseBundle(data []byte, limits bundleLimits) (*parsedBundle, error) {
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, bundleErr("The bundle is not a valid ZIP file: %v", err)
	}
	if len(archive.File) > limits.maxEntries {
		return nil, bundleErr("The bundle has more than %d files.", limits.maxEntries)
	}
	reader := &bundleReader{files: map[string]*zip.File{}, limits: limits}
	for _, file := range archive.File {
		reader.files[file.Name] = file
	}
	raw, err := reader.readFile("manifest.json")
	var missing errMissingFile
	if errors.As(err, &missing) {
		return nil, bundleErr("manifest.json is missing or invalid: the bundle has no manifest.json")
	}
	if err != nil {
		return nil, err
	}
	manifest, err := parseManifest(raw)
	if err != nil {
		return nil, bundleErr("manifest.json is missing or invalid: %v", err)
	}

	type pair struct{ mapPath, minifiedPath string }
	var skipped int64
	pairs := map[uuid.UUID]*pair{}
	paths := make([]string, 0, len(manifest))
	for path := range manifest {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		file := manifest[path]
		if file.kind != "source_map" && file.kind != "minified_source" {
			continue
		}
		debugID, ok := file.debugID()
		if !ok {
			skipped++
			continue
		}
		found := pairs[debugID]
		if found == nil {
			found = &pair{}
			pairs[debugID] = found
		}
		if file.kind == "source_map" {
			found.mapPath = path
		} else {
			found.minifiedPath = path
		}
	}

	ids := make([]uuid.UUID, 0, len(pairs))
	for id := range pairs {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return bytes.Compare(ids[i][:], ids[j][:]) < 0 })
	parsed := &parsedBundle{}
	for _, debugID := range ids {
		found := pairs[debugID]
		if found.mapPath == "" {
			skipped++
			continue
		}
		sourceMap, err := reader.readFile(found.mapPath)
		if err != nil {
			return nil, err
		}
		var minified []byte
		if found.minifiedPath != "" {
			if minified, err = reader.readFile(found.minifiedPath); err != nil {
				return nil, err
			}
		}
		if _, err := sourcemap.Build(minified, sourceMap); err != nil {
			return nil, bundleErr("%s is not a valid source map: %v", found.mapPath, err)
		}
		urlPath := found.mapPath
		file := bundleFile{debugID: debugID, mapGz: gzipBytes(sourceMap)}
		if found.minifiedPath != "" {
			urlPath = found.minifiedPath
			file.minifiedGz = gzipBytes(minified)
		}
		file.url = manifest[urlPath].url
		parsed.files = append(parsed.files, file)
	}
	parsed.skipped = skipped
	return parsed, nil
}

// parseManifest reads `{"files": {path: {"type", "url", "headers"}}}` as the
// Rust serde struct does: `type` and `url` are required strings, `headers` is
// an optional map of strings. A `type` other than the two kept is skipped.
func parseManifest(raw []byte) (map[string]manifestFile, error) {
	var wire struct {
		Files *map[string]*struct {
			Type    *string          `json:"type"`
			URL     *string          `json:"url"`
			Headers *json.RawMessage `json:"headers"`
		} `json:"files"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, err
	}
	if wire.Files == nil {
		return nil, errors.New("missing field `files`")
	}
	files := map[string]manifestFile{}
	for path, file := range *wire.Files {
		if file == nil {
			return nil, fmt.Errorf("invalid type: null, expected struct ManifestFile")
		}
		if file.Type == nil {
			return nil, errors.New("missing field `type`")
		}
		if file.URL == nil {
			return nil, errors.New("missing field `url`")
		}
		headers := map[string]string{}
		if file.Headers != nil {
			if err := json.Unmarshal(*file.Headers, &headers); err != nil || headers == nil {
				return nil, fmt.Errorf("invalid type: expected a map of strings")
			}
		}
		files[path] = manifestFile{kind: *file.Type, url: *file.URL, headers: headers}
	}
	return files, nil
}

func gzipBytes(data []byte) []byte {
	var out bytes.Buffer
	writer := gzip.NewWriter(&out)
	_, _ = writer.Write(data)
	_ = writer.Close()
	return out.Bytes()
}
