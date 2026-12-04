package errortrack

import (
	"bytes"
	"compress/gzip"
	"container/list"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/google/uuid"
	"golang.org/x/sync/singleflight"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/errortrack/proguard"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/storage"
)

// Resolution of obfuscated Java frames with the app's ProGuard mappings, found
// by the UUID in the event's `debug_meta.images` of type `proguard`. Parsed
// mappings stay in memory, keyed by app and UUID, bounded by
// OWLEE_SOURCEMAP_CACHE_MB apart from the source map caches.

// Further mappings of one event are not used.
const maxMappingsPerEvent = 5

type loadedMapping struct {
	mapping *proguard.Mapping
	// last_used_at as this process last wrote or read it.
	usedAt atomic.Int64
}

type cachedMapping struct {
	key    sourcemapKey
	loaded *loadedMapping
}

// proguardState is the parsed mappings, least recently used at the back.
type proguardState struct {
	mu       sync.Mutex
	capacity int64
	weight   int64
	order    *list.List
	entries  map[sourcemapKey]*list.Element
	flights  singleflight.Group
}

func proguardMappings(a *app.App) *proguardState {
	return app.State(a, func(a *app.App) *proguardState {
		return &proguardState{
			capacity: int64(a.Config.Ingest.SourcemapCacheMB) * 1024 * 1024,
			order:    list.New(),
			entries:  map[sourcemapKey]*list.Element{},
		}
	})
}

func (s *proguardState) get(key sourcemapKey) *loadedMapping {
	s.mu.Lock()
	defer s.mu.Unlock()
	element, ok := s.entries[key]
	if !ok {
		return nil
	}
	s.order.MoveToFront(element)
	return element.Value.(*cachedMapping).loaded
}

// put keeps the mappings within capacity. A mapping larger than the capacity
// is used once and not kept.
func (s *proguardState) put(key sourcemapKey, loaded *loadedMapping) {
	size := int64(loaded.mapping.Size())
	s.mu.Lock()
	defer s.mu.Unlock()
	if size > s.capacity {
		return
	}
	s.remove(key)
	s.entries[key] = s.order.PushFront(&cachedMapping{key, loaded})
	s.weight += size
	for s.weight > s.capacity {
		s.remove(s.order.Back().Value.(*cachedMapping).key)
	}
}

func (s *proguardState) remove(key sourcemapKey) {
	if element, ok := s.entries[key]; ok {
		s.weight -= int64(element.Value.(*cachedMapping).loaded.mapping.Size())
		s.order.Remove(element)
		delete(s.entries, key)
	}
}

func (s *proguardState) forget(appID string, ids []uuid.UUID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range ids {
		s.remove(sourcemapKey{appID, id})
	}
}

// fetch is the app's mappings with these UUIDs. Two misses for one key load
// it once. A missing mapping is not remembered, so an upload after the miss is
// used by the next event.
func (s *proguardState) fetch(ctx context.Context, a *app.App, appID string, ids []uuid.UUID) (map[uuid.UUID]*proguard.Mapping, error) {
	found := map[uuid.UUID]*proguard.Mapping{}
	for _, id := range ids {
		key := sourcemapKey{appID, id}
		loaded := s.get(key)
		if loaded == nil {
			value, err, _ := s.flights.Do(appID+"/"+id.String(), func() (any, error) {
				if loaded := s.get(key); loaded != nil {
					return loaded, nil
				}
				loaded, err := loadMapping(ctx, a, appID, id)
				if loaded != nil {
					s.put(key, loaded)
				}
				return loaded, err
			})
			if err != nil {
				return nil, err
			}
			loaded = value.(*loadedMapping)
		}
		if loaded == nil {
			continue
		}
		touchMapping(ctx, a, appID, id, loaded)
		found[id] = loaded.mapping
	}
	return found, nil
}

// resolveProguard resolves the event's Java frames, and normalizes it again
// when they changed, so the fingerprint uses the original names. Events with
// no ProGuard image return at once.
func (h *handlers) resolveProguard(ctx context.Context, appID string, event *normalizedEvent) (*normalizedEvent, error) {
	ids := proguardImageIDs(event.Raw)
	if len(ids) == 0 {
		return event, nil
	}
	mappings, err := proguardMappings(h.a).fetch(ctx, h.a, appID, ids)
	if err != nil {
		return nil, err
	}
	if resolveJavaFrames(event.Raw, func(id uuid.UUID) *proguard.Mapping { return mappings[id] }) {
		return normalizeEvent(event.Raw), nil
	}
	return event, nil
}

// loadMapping is nil without an error when the app has no such mapping, or
// when the stored mapping does not parse.
func loadMapping(ctx context.Context, a *app.App, appID string, id uuid.UUID) (*loadedMapping, error) {
	var mapGz []byte
	var usedAt int64
	var location, bundleID string
	err := a.DB.QueryRowContext(ctx,
		"SELECT f.map_gz, f.last_used_at, f.location, f.bundle_id FROM sourcemap_files f "+
			"JOIN sourcemap_bundles b ON b.id = f.bundle_id "+
			"WHERE f.app_id = $1 AND f.debug_id = $2 AND b.kind = 'proguard'",
		appID, id.String()).Scan(&mapGz, &usedAt, &location, &bundleID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	limit := a.Config.Ingest.SourcemapMaxBundleBytes
	if location == "s3" {
		if mapGz, err = storage.Read(ctx, a, storage.Map(bundleID, id.String()), int64(limit)); err != nil || mapGz == nil {
			return nil, err
		}
	}
	text, err := gunzipText(mapGz, limit)
	if err == nil {
		var mapping *proguard.Mapping
		if mapping, err = proguard.Parse(text); err == nil {
			loaded := &loadedMapping{mapping: mapping}
			loaded.usedAt.Store(usedAt)
			return loaded, nil
		}
	}
	slog.Warn("stored ProGuard mapping does not parse", "app_id", appID, "uuid", id.String(), "error", err)
	return nil, nil
}

// gunzipText inflates at most limit bytes into a string with no second copy.
func gunzipText(data []byte, limit int) (string, error) {
	reader, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	reader.Multistream(false)
	var text strings.Builder
	if _, err := io.Copy(&text, io.LimitReader(reader, int64(limit)+1)); err != nil {
		return "", err
	}
	if text.Len() > limit {
		return "", errors.New("the mapping inflates past the size limit")
	}
	return text.String(), nil
}

// touchMapping moves last_used_at forward at most once a day per mapping, as
// touchSourcemap does for source maps.
func touchMapping(ctx context.Context, a *app.App, appID string, id uuid.UUID, loaded *loadedMapping) {
	now := platform.Now().Millis()
	seen := loaded.usedAt.Load()
	if now-seen < dayMillis || !loaded.usedAt.CompareAndSwap(seen, now) {
		return
	}
	_, err := a.DB.ExecContext(ctx,
		"UPDATE sourcemap_files SET last_used_at = $1 WHERE app_id = $2 AND debug_id = $3 AND last_used_at < $4",
		now, appID, id.String(), now-dayMillis)
	if err != nil {
		slog.Warn("failed to mark a ProGuard mapping used", "app_id", appID, "uuid", id.String(), "error", err)
	}
}

// proguardImageIDs is the distinct UUIDs of the event's ProGuard images, at
// most maxMappingsPerEvent. Sentry's Android SDK names the UUID `uuid`.
func proguardImageIDs(raw any) []uuid.UUID {
	var ids []uuid.UUID
	images, _ := getArray(get(raw, "debug_meta"), "images")
	for _, image := range images {
		if kind, _ := getString(image, "type"); kind != "proguard" {
			continue
		}
		text, ok := getString(image, "uuid")
		if !ok {
			text, _ = getString(image, "debug_id")
		}
		id, err := uuid.Parse(strings.TrimSpace(text))
		if err != nil || slices.Contains(ids, id) {
			continue
		}
		if len(ids) == maxMappingsPerEvent {
			break
		}
		ids = append(ids, id)
	}
	return ids
}

type namedMapping struct {
	id      uuid.UUID
	mapping *proguard.Mapping
}

// resolveJavaFrames rewrites the exception classes and the Java frames that a
// mapping names, and adds a `proguard_missing_mapping` entry to `errors` for
// each image whose mapping the app does not have. lookup gives the mapping of
// a UUID, or nil. It returns whether the event changed.
func resolveJavaFrames(raw any, lookup func(uuid.UUID) *proguard.Mapping) bool {
	event, ok := raw.(map[string]any)
	ids := proguardImageIDs(raw)
	if !ok || len(ids) == 0 {
		return false
	}
	var mappings []namedMapping
	var missing []any
	for _, id := range ids {
		if mapping := lookup(id); mapping != nil {
			mappings = append(mappings, namedMapping{id, mapping})
		} else {
			missing = append(missing, map[string]any{"type": "proguard_missing_mapping", "mapping_uuid": id.String()})
		}
	}
	changed := false
	if len(mappings) > 0 {
		for _, key := range []string{"exception", "threads"} {
			values, _ := getArray(event[key], "values")
			for _, value := range values {
				if key == "exception" && remapException(value, mappings) {
					changed = true
				}
				stacktrace, _ := get(value, "stacktrace").(map[string]any)
				frames, _ := stacktrace["frames"].([]any)
				if remapped, ok := remapFrames(frames, mappings); ok {
					stacktrace["frames"] = remapped
					changed = true
				}
			}
		}
	}
	if len(missing) > 0 {
		list, _ := event["errors"].([]any)
		event["errors"] = append(list, missing...)
		changed = true
	}
	return changed
}

// remapException rewrites `module` and `type`, the package and the simple
// name of the thrown class.
func remapException(value any, mappings []namedMapping) bool {
	exception, ok := value.(map[string]any)
	name, hasType := exception["type"].(string)
	if !ok || !hasType || name == "" {
		return false
	}
	if module, _ := exception["module"].(string); module != "" {
		name = module + "." + name
	}
	for _, named := range mappings {
		original, ok := named.mapping.Class(name)
		if !ok {
			continue
		}
		if dot := strings.LastIndexByte(original, '.'); dot >= 0 {
			exception["module"], exception["type"] = original[:dot], original[dot+1:]
		} else {
			delete(exception, "module")
			exception["type"] = original
		}
		return true
	}
	return false
}

// remapFrames is frames with each frame that a mapping names replaced by its
// original frames, caller first as Sentry orders frames.
func remapFrames(frames []any, mappings []namedMapping) ([]any, bool) {
	var out []any
	changed := false
	for index, value := range frames {
		frame, ok := value.(map[string]any)
		var originals []proguard.Frame
		var used uuid.UUID
		if ok {
			originals, used = originalFrames(frame, mappings)
		}
		if originals == nil {
			if changed {
				out = append(out, value)
			}
			continue
		}
		if !changed {
			out = append(make([]any, 0, len(frames)+len(originals)), frames[:index]...)
			changed = true
		}
		for i := len(originals) - 1; i >= 0; i-- {
			out = append(out, originalFrame(frame, originals[i], used))
		}
	}
	return out, changed
}

func originalFrames(frame map[string]any, mappings []namedMapping) ([]proguard.Frame, uuid.UUID) {
	if platform, ok := frame["platform"].(string); ok && platform != "java" {
		return nil, uuid.UUID{}
	}
	class, _ := frame["module"].(string)
	method, _ := frame["function"].(string)
	if class == "" || method == "" {
		return nil, uuid.UUID{}
	}
	line := 0
	if number, ok := asU64(frame["lineno"]); ok && number < 1<<31 {
		line = int(number)
	}
	for _, named := range mappings {
		if originals := named.mapping.Frames(class, method, line); originals != nil {
			return originals, named.id
		}
	}
	return nil, uuid.UUID{}
}

// originalFrame is a copy of frame at the original location. `data` keeps
// where the frame pointed before, as for source maps.
func originalFrame(frame map[string]any, original proguard.Frame, id uuid.UUID) map[string]any {
	out := maps.Clone(frame)
	out["module"] = original.Class
	out["function"] = original.Method
	if original.Line > 0 {
		out["lineno"] = json.Number(strconv.Itoa(original.Line))
	} else {
		delete(out, "lineno")
	}
	out["filename"] = original.File
	out["abs_path"] = original.File
	data := map[string]any{}
	if existing, ok := frame["data"].(map[string]any); ok {
		data = maps.Clone(existing)
	}
	data["proguard"] = id.String()
	data["orig_module"] = frame["module"]
	data["orig_function"] = frame["function"]
	data["orig_lineno"] = frame["lineno"]
	data["orig_filename"] = frame["filename"]
	out["data"] = data
	return out
}
