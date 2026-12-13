package errortrack

import (
	"bytes"
	"compress/gzip"
	"container/list"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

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

// sourcemapLoadLimit bounds one load of a file from the database and the
// bucket. The load is shared by every event that waits for the file.
const sourcemapLoadLimit = time.Minute

// sourcemapRetryMillis is how long a file that failed to load reads as no
// source map, so an S3 outage costs one slow load per file, not one per event.
const sourcemapRetryMillis = 30_000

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
	// When a file that failed to load is tried again, in Unix milliseconds.
	failed  map[sourcemapKey]int64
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
			failed:   map[sourcemapKey]int64{},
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
		delete(s.failed, key)
		if element, ok := s.entries[key]; ok {
			s.weight -= int64(element.Value.(*cachedSourcemap).built.cache.Size())
			s.order.Remove(element)
			delete(s.entries, key)
		}
	}
}

// fetch is the caches of the app's files with these debug IDs. Two misses for
// one key build it once, in a context of its own, so a waiter that leaves does
// not end the build of the others. A missing file is not remembered, so an
// upload after the miss is used by the next event. A file that fails to load
// reads as missing for sourcemapRetryMillis.
func (s *sourcemapState) fetch(ctx context.Context, a *app.App, appID string, ids []uuid.UUID) (map[uuid.UUID]*builtSourcemap, error) {
	found := map[uuid.UUID]*builtSourcemap{}
	for _, id := range ids {
		key := sourcemapKey{appID, id}
		built := s.get(key)
		if built == nil && !s.failing(key) {
			flight := s.flights.DoChan(appID+"/"+id.String(), func() (any, error) {
				return s.load(ctx, a, key), nil
			})
			select {
			case result := <-flight:
				built = result.Val.(*builtSourcemap)
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if built == nil {
			continue
		}
		touchSourcemap(ctx, a.DB, appID, id, built)
		found[id] = built
	}
	return found, nil
}

// load builds the cache of a file and keeps it. It is nil when the app has no
// such file, and when the file fails to load. A panic is a failure too, as
// DoChan would end the process with it.
func (s *sourcemapState) load(ctx context.Context, a *app.App, key sourcemapKey) (built *builtSourcemap) {
	if built := s.get(key); built != nil {
		return built
	}
	failed := func(reason any) {
		slog.Error("failed to load a source map, its frames stay minified",
			"app_id", key.appID, "debug_id", key.debugID.String(), "error", reason)
		s.fail(key)
		built = nil
	}
	defer func() {
		if value := recover(); value != nil {
			failed(fmt.Sprint(value))
		}
	}()
	loadCtx, cancel := app.Detached(ctx, sourcemapLoadLimit)
	defer cancel()
	built, err := loadSourcemap(loadCtx, a, key.appID, key.debugID)
	if err != nil {
		failed(err)
		return nil
	}
	if built != nil {
		s.put(key, built)
	}
	return built
}

func (s *sourcemapState) fail(key sourcemapKey) {
	now := platform.Now().Millis()
	s.mu.Lock()
	defer s.mu.Unlock()
	for other, until := range s.failed {
		if now >= until {
			delete(s.failed, other)
		}
	}
	s.failed[key] = now + sourcemapRetryMillis
}

func (s *sourcemapState) failing(key sourcemapKey) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	until, ok := s.failed[key]
	if ok && platform.Now().Millis() >= until {
		delete(s.failed, key)
		return false
	}
	return ok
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
