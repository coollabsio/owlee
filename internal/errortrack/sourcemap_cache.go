package errortrack

import (
	"bytes"
	"compress/gzip"
	"container/list"
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"

	"github.com/google/uuid"
	"golang.org/x/sync/singleflight"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/errortrack/sourcemap"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/storage"
)

// Resolves JavaScript frames at ingest with the app's uploaded source maps.
// Built caches stay in memory, keyed by app and debug ID, bounded by
// OWLEE_SOURCEMAP_CACHE_MB.

const dayMillis = 86_400_000

type sourcemapKey struct {
	appID   string
	debugID uuid.UUID
}

type builtSourcemap struct {
	cache *sourcemap.Cache
	// last_used_at as this process last wrote or read it.
	usedAt atomic.Int64
}

// sourcemapState is the per-process state of source maps: the built caches
// and the one assembly that may hold a whole bundle in memory.
type sourcemapState struct {
	mu       sync.Mutex
	capacity int64
	weight   int64
	// Least recently used at the back.
	order   *list.List
	entries map[sourcemapKey]*list.Element
	flights singleflight.Group
	// One assembly at a time holds a whole bundle in memory.
	assembly chan struct{}
}

type cachedSourcemap struct {
	key   sourcemapKey
	built *builtSourcemap
}

func sourcemaps(a *app.App) *sourcemapState {
	return app.State(a, func(a *app.App) *sourcemapState {
		return &sourcemapState{
			capacity: int64(a.Config.Ingest.SourcemapCacheMB) * 1024 * 1024,
			order:    list.New(),
			entries:  map[sourcemapKey]*list.Element{},
			assembly: make(chan struct{}, 1),
		}
	})
}

func (s *sourcemapState) get(key sourcemapKey) *builtSourcemap {
	s.mu.Lock()
	defer s.mu.Unlock()
	element, ok := s.entries[key]
	if !ok {
		return nil
	}
	s.order.MoveToFront(element)
	return element.Value.(*cachedSourcemap).built
}

// put keeps the cache within capacity. A cache larger than the capacity is
// used once and not kept.
func (s *sourcemapState) put(key sourcemapKey, built *builtSourcemap) {
	size := int64(built.cache.Size())
	s.mu.Lock()
	defer s.mu.Unlock()
	if size > s.capacity {
		return
	}
	if element, ok := s.entries[key]; ok {
		s.weight -= int64(element.Value.(*cachedSourcemap).built.cache.Size())
		s.order.Remove(element)
	}
	s.entries[key] = s.order.PushFront(&cachedSourcemap{key, built})
	s.weight += size
	for s.weight > s.capacity {
		oldest := s.order.Back()
		entry := oldest.Value.(*cachedSourcemap)
		s.order.Remove(oldest)
		delete(s.entries, entry.key)
		s.weight -= int64(entry.built.cache.Size())
	}
}

func (s *sourcemapState) forget(appID string, ids []uuid.UUID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range ids {
		key := sourcemapKey{appID, id}
		if element, ok := s.entries[key]; ok {
			s.weight -= int64(element.Value.(*cachedSourcemap).built.cache.Size())
			s.order.Remove(element)
			delete(s.entries, key)
		}
	}
}

// fetch is the caches of the app's files with these debug IDs. Two misses for
// one key build it once. A missing file is not remembered, so an upload after
// the miss is used by the next event.
func (s *sourcemapState) fetch(ctx context.Context, a *app.App, appID string, ids []uuid.UUID) (map[uuid.UUID]*builtSourcemap, error) {
	found := map[uuid.UUID]*builtSourcemap{}
	for _, id := range ids {
		key := sourcemapKey{appID, id}
		built := s.get(key)
		if built == nil {
			value, err, _ := s.flights.Do(appID+"/"+id.String(), func() (any, error) {
				if built := s.get(key); built != nil {
					return built, nil
				}
				built, err := loadSourcemap(ctx, a, appID, id)
				if built != nil {
					s.put(key, built)
				}
				return built, err
			})
			if err != nil {
				return nil, err
			}
			built = value.(*builtSourcemap)
		}
		if built == nil {
			continue
		}
		touchSourcemap(ctx, a.DB, appID, id, built)
		found[id] = built
	}
	return found, nil
}

// resolveSourcemaps resolves the event's frames, and normalizes it again when
// they changed, so the fingerprint uses the original frames. Events with no
// source map image return at once.
func (h *handlers) resolveSourcemaps(ctx context.Context, appID string, event *normalizedEvent) (*normalizedEvent, error) {
	ids := sourcemapDebugIDs(event.Raw)
	if len(ids) == 0 {
		return event, nil
	}
	caches, err := sourcemaps(h.a).fetch(ctx, h.a, appID, ids)
	if err != nil {
		return nil, err
	}
	changed := resolveJSFrames(event.Raw, func(id uuid.UUID) *sourcemap.Cache {
		if built := caches[id]; built != nil {
			return built.cache
		}
		return nil
	})
	if changed {
		return normalizeEvent(event.Raw), nil
	}
	return event, nil
}

// loadSourcemap is nil without an error when the app has no such file, or
// when the stored file does not build.
func loadSourcemap(ctx context.Context, a *app.App, appID string, id uuid.UUID) (*builtSourcemap, error) {
	var mapGz, minifiedGz []byte
	var usedAt int64
	var location, bundleID string
	err := a.DB.QueryRowContext(ctx,
		"SELECT f.map_gz, f.minified_gz, f.last_used_at, f.location, f.bundle_id FROM sourcemap_files f "+
			"JOIN sourcemap_bundles b ON b.id = f.bundle_id "+
			"WHERE f.app_id = $1 AND f.debug_id = $2 AND b.kind = 'sourcemap'",
		appID, id.String()).Scan(&mapGz, &minifiedGz, &usedAt, &location, &bundleID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	blobs := sourcemapBlobs{mapGz, minifiedGz}
	if location == "s3" {
		if blobs, err = readSourcemapBlobs(ctx, a, bundleID, id.String(), minifiedGz != nil); err != nil || blobs.mapGz == nil {
			return nil, err
		}
	}
	cache, err := buildStoredSourcemap(blobs)
	if err != nil {
		slog.Warn("stored source map does not build", "app_id", appID, "debug_id", id.String(), "error", err)
		return nil, nil
	}
	built := &builtSourcemap{cache: cache}
	built.usedAt.Store(usedAt)
	return built, nil
}

// sourcemapBlobs is a file's gzip map and minified source. minifiedGz is nil
// when the bundle had no minified source.
type sourcemapBlobs struct{ mapGz, minifiedGz []byte }

// readSourcemapBlobs gets the blobs of a row in 's3' from the bucket. mapGz
// is nil when the object is gone, which reads as no source map.
func readSourcemapBlobs(ctx context.Context, a *app.App, bundleID, debugID string, hasMinified bool) (sourcemapBlobs, error) {
	limit := int64(a.Config.Ingest.SourcemapMaxBundleBytes)
	mapGz, err := storage.Read(ctx, a, storage.Map(bundleID, debugID), limit)
	if err != nil || mapGz == nil {
		return sourcemapBlobs{}, err
	}
	var minifiedGz []byte
	if hasMinified {
		if minifiedGz, err = storage.Read(ctx, a, storage.Minified(bundleID, debugID), limit); err != nil {
			return sourcemapBlobs{}, err
		}
	}
	return sourcemapBlobs{mapGz, minifiedGz}, nil
}

func buildStoredSourcemap(blobs sourcemapBlobs) (*sourcemap.Cache, error) {
	sourceMap, err := gunzip(blobs.mapGz)
	if err != nil {
		return nil, err
	}
	var minified []byte
	if blobs.minifiedGz != nil {
		if minified, err = gunzip(blobs.minifiedGz); err != nil {
			return nil, err
		}
	}
	return sourcemap.Build(minified, sourceMap)
}

func gunzip(data []byte) ([]byte, error) {
	reader, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	reader.Multistream(false)
	return io.ReadAll(reader)
}

// touchSourcemap moves last_used_at forward at most once a day per file, so
// retention keeps files in use and ingest does not write on every event.
func touchSourcemap(ctx context.Context, db *platform.Database, appID string, id uuid.UUID, built *builtSourcemap) {
	now := platform.Now().Millis()
	seen := built.usedAt.Load()
	if now-seen < dayMillis || !built.usedAt.CompareAndSwap(seen, now) {
		return
	}
	_, err := db.ExecContext(ctx,
		"UPDATE sourcemap_files SET last_used_at = $1 WHERE app_id = $2 AND debug_id = $3 AND last_used_at < $4",
		now, appID, id.String(), now-dayMillis)
	if err != nil {
		slog.Warn("failed to mark a source map used", "app_id", appID, "debug_id", id.String(), "error", err)
	}
}
