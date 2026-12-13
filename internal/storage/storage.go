// Package storage keeps large blobs in an S3 bucket. New blobs go to the
// database, and the mover takes them to the bucket while `blobs_in_s3` is on,
// or back while it is off. A row's `location` says where its blob is; the
// object key comes from the row. See
// docs/specs/2026-12-03-object-storage-design.md.
package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/platform/secretbox"
)

// SecretAAD is the associated data of the sealed secret access key.
var SecretAAD = []byte("instance_settings.s3_secret_access_key")

const (
	// Rows moved per query. A pass repeats batches until nothing is left or a call fails.
	moveBatch     = 50
	moveEveryMs   = 15_000
	sweepEveryMs  = 86_400_000
	sweepMinAgeMs = 86_400_000
	// A pass or a sweep that runs this long has hung. The next tick starts over.
	backgroundLimit = time.Hour
)

// Settings are the saved bucket and switch. Bucket is nil without a bucket.
type Settings struct {
	Bucket    *Config
	BlobsInS3 bool
}

func LoadSettings(ctx context.Context, db platform.Querier, key platform.AppKey) (Settings, error) {
	var endpoint, region, bucket, prefix, accessKeyID, sealed sql.NullString
	var pathStyle, blobsInS3 int64
	err := db.QueryRowContext(ctx,
		"SELECT s3_endpoint, s3_region, s3_bucket, s3_prefix, s3_access_key_id, s3_secret_access_key, "+
			"s3_path_style, blobs_in_s3 FROM instance_settings WHERE id = 1").
		Scan(&endpoint, &region, &bucket, &prefix, &accessKeyID, &sealed, &pathStyle, &blobsInS3)
	if errors.Is(err, sql.ErrNoRows) {
		return Settings{}, nil
	}
	if err != nil {
		return Settings{}, err
	}
	settings := Settings{BlobsInS3: platform.Flag(blobsInS3)}
	if endpoint.Valid {
		secret := ""
		opened := false
		if sealed.Valid {
			secret, opened = secretbox.Open(key, SecretAAD, sealed.String)
		}
		if !opened {
			slog.Warn("the saved S3 secret key does not open with OWLEE_APP_KEY; the root user must enter it again in Admin")
			secret = ""
		}
		settings.Bucket = &Config{
			Endpoint:        endpoint.String,
			Region:          region.String,
			Bucket:          bucket.String,
			Prefix:          prefix.String,
			AccessKeyID:     accessKeyID.String,
			SecretAccessKey: secret,
			PathStyle:       platform.Flag(pathStyle),
		}
	}
	return settings, nil
}

// settingsOf is the bucket and the switch in use: OWLEE_S3_* when set, else the saved ones.
func settingsOf(ctx context.Context, a *app.App) (Settings, error) {
	if env := a.Config.S3; env != nil {
		return Settings{Bucket: &Config{
			Endpoint:        env.Endpoint,
			Region:          env.Region,
			Bucket:          env.Bucket,
			Prefix:          env.Prefix,
			AccessKeyID:     env.AccessKeyID,
			SecretAccessKey: env.SecretAccessKey,
			PathStyle:       env.PathStyle,
		}, BlobsInS3: env.Blobs}, nil
	}
	return LoadSettings(ctx, a.DB, a.Config.AppKey)
}

// Boot checks OWLEE_S3_*. While rows are in `s3`, it must name the bucket
// that holds their objects: the one saved in Admin > Storage, and the one of
// OWLEE_S3_* at the last start, which Boot records. Else the blobs could not be
// read, and the sweep could delete objects of another install in the new bucket.
func Boot(ctx context.Context, a *app.App) error {
	env, err := settingsOf(ctx, a)
	if err != nil || a.Config.S3 == nil {
		return err
	}
	if _, err := NewClient(*env.Bucket); err != nil {
		return fmt.Errorf("OWLEE_S3_ENDPOINT: %s", Summary(err))
	}
	saved, err := LoadSettings(ctx, a.DB, a.Config.AppKey)
	if err != nil {
		return err
	}
	var endpoint, bucket, prefix sql.NullString
	if err := a.DB.QueryRowContext(ctx,
		"SELECT s3_env_endpoint, s3_env_bucket, s3_env_prefix FROM instance_settings WHERE id = 1").
		Scan(&endpoint, &bucket, &prefix); err != nil {
		return err
	}
	var last *Config
	if bucket.Valid {
		last = &Config{Endpoint: endpoint.String, Bucket: bucket.String, Prefix: prefix.String}
	}
	for _, old := range []*Config{saved.Bucket, last} {
		if old == nil || sameObjects(*old, *env.Bucket) {
			continue
		}
		counts, err := CountBlobs(ctx, a.DB)
		if err != nil {
			return err
		}
		if counts.InBucket == 0 {
			continue
		}
		if old == saved.Bucket {
			return errors.New("OWLEE_S3_* names another bucket than the one saved in Admin > Storage, which holds blobs. " +
				"Use the saved endpoint, bucket and prefix, or unset OWLEE_S3_BUCKET and turn off Store in the bucket until the blobs are back in the database")
		}
		return fmt.Errorf("OWLEE_S3_ENDPOINT, OWLEE_S3_BUCKET and OWLEE_S3_PREFIX name another bucket than at the last start "+
			"(endpoint %q, bucket %q, prefix %q), which holds the blobs of %d rows. Set them back to these values. To change the bucket, "+
			"start with these values and OWLEE_S3_BLOBS=false, wait until Admin > Storage shows no blobs in the bucket, then change them",
			old.Endpoint, old.Bucket, old.Prefix, counts.InBucket)
	}
	_, err = a.DB.ExecContext(ctx,
		"UPDATE instance_settings SET s3_env_endpoint = $1, s3_env_bucket = $2, s3_env_prefix = $3 WHERE id = 1",
		env.Bucket.Endpoint, env.Bucket.Bucket, env.Bucket.Prefix)
	return err
}

// sameObjects is whether two configs reach the same objects: the same endpoint, bucket and prefix.
func sameObjects(a, b Config) bool {
	return a.Endpoint == b.Endpoint && a.Bucket == b.Bucket && a.Prefix == b.Prefix
}

// SaveSettings writes the bucket and the switch. The secret is sealed with `OWLEE_APP_KEY`.
func SaveSettings(ctx context.Context, db platform.Querier, key platform.AppKey, settings Settings, now platform.TimestampMillis) error {
	var endpoint, region, bucket, prefix, accessKeyID, sealed any
	pathStyle := false
	if config := settings.Bucket; config != nil {
		endpoint, region, bucket, prefix, accessKeyID = config.Endpoint, config.Region, config.Bucket, config.Prefix, config.AccessKeyID
		sealed = secretbox.Seal(key, SecretAAD, config.SecretAccessKey)
		pathStyle = config.PathStyle
	}
	_, err := db.ExecContext(ctx,
		"UPDATE instance_settings SET s3_endpoint = $1, s3_region = $2, s3_bucket = $3, s3_prefix = $4, "+
			"s3_access_key_id = $5, s3_secret_access_key = $6, s3_path_style = $7, blobs_in_s3 = $8, "+
			"updated_at = $9 WHERE id = 1",
		endpoint, region, bucket, prefix, accessKeyID, sealed, platform.Bit(pathStyle), platform.Bit(settings.BlobsInS3), now.Millis())
	return err
}

// state is one per server process. Every process reads the settings from the
// database, so a bucket saved on one server is used by all of them.
type state struct {
	mu        sync.Mutex
	client    *Client
	moveError *string

	moving atomic.Bool
	// again asks the running pass for one more pass, which reads the settings
	// of a change that came while it ran.
	again       atomic.Bool
	lastMoveMs  atomic.Int64
	lastSweepMs atomic.Int64
}

func stateOf(a *app.App) *state { return app.State(a, func(*app.App) *state { return &state{} }) }

// client is the client of the saved bucket, built again when the settings change. Nil without a bucket.
func (s *state) clientFor(ctx context.Context, a *app.App) (*Client, error) {
	settings, err := settingsOf(ctx, a)
	if err != nil || settings.Bucket == nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client != nil && s.client.Config() == *settings.Bucket {
		return s.client, nil
	}
	client, err := NewClient(*settings.Bucket)
	if err != nil {
		slog.Error("the saved S3 bucket is not valid", "error", Summary(err))
		return nil, fmt.Errorf("the saved S3 bucket is not valid: %w", err)
	}
	s.client = client
	return client, nil
}

func (s *state) setMoveError(message *string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.moveError = message
}

func (s *state) currentMoveError() *string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.moveError
}

type blobKind int

const (
	kindSegment blobKind = iota
	kindMap
	kindMinified
)

// Blob is where a blob lives in the bucket. Keys come from the row, so the
// rows need no key column. Build one with Segment, Map, or Minified.
type Blob struct {
	kind blobKind
	// app id and replay id of a segment; bundle id and debug id of a source map file.
	first, second string
	segmentID     int64
}

func Segment(appID, replayID string, segmentID int64) Blob {
	return Blob{kindSegment, appID, replayID, segmentID}
}
func Map(bundleID, debugID string) Blob { return Blob{kind: kindMap, first: bundleID, second: debugID} }
func Minified(bundleID, debugID string) Blob {
	return Blob{kind: kindMinified, first: bundleID, second: debugID}
}

func (b Blob) Key() string {
	switch b.kind {
	case kindSegment:
		return "replays/" + b.first + "/" + b.second + "/" + strconv.FormatInt(b.segmentID, 10)
	case kindMap:
		return "sourcemaps/" + b.first + "/" + b.second + "/map"
	default:
		return "sourcemaps/" + b.first + "/" + b.second + "/minified"
	}
}

// ParseBlob is false for keys Owlee did not write, which the sweep leaves alone.
func ParseBlob(key string) (Blob, bool) {
	parts := strings.Split(key, "/")
	if len(parts) != 4 || parts[1] == "" || parts[2] == "" {
		return Blob{}, false
	}
	switch parts[0] {
	case "replays":
		segmentID, err := strconv.ParseInt(parts[3], 10, 64)
		if err != nil {
			return Blob{}, false
		}
		return Segment(parts[1], parts[2], segmentID), true
	case "sourcemaps":
		switch parts[3] {
		case "map":
			return Map(parts[1], parts[2]), true
		case "minified":
			return Minified(parts[1], parts[2]), true
		}
	}
	return Blob{}, false
}

// referenced is whether a row in `s3` still needs the object.
func (b Blob) referenced(ctx context.Context, db platform.Querier) (bool, error) {
	var one int64
	var err error
	if b.kind == kindSegment {
		err = db.QueryRowContext(ctx,
			"SELECT 1 FROM replay_segments WHERE app_id = $1 AND replay_id = $2 "+
				"AND segment_id = $3 AND location = 's3'", b.first, b.second, b.segmentID).Scan(&one)
	} else {
		err = db.QueryRowContext(ctx,
			"SELECT 1 FROM sourcemap_files WHERE bundle_id = $1 AND debug_id = $2 "+
				"AND location = 's3' LIMIT 1", b.first, b.second).Scan(&one)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// Read gets an object that a row in `s3` points to. It is nil without an
// error when no bucket is saved or the object is gone.
func Read(ctx context.Context, a *app.App, blob Blob, maxBytes int64) ([]byte, error) {
	client, err := stateOf(a).clientFor(ctx, a)
	if err != nil {
		return nil, err
	}
	if client == nil {
		slog.Error("a blob is in S3 but no bucket is saved", "key", blob.Key())
		return nil, nil
	}
	data, err := client.Get(ctx, blob.Key(), maxBytes)
	if err != nil {
		slog.Error("S3 read failed", "key", blob.Key(), "error", Summary(err))
		return nil, err
	}
	return data, nil
}

// Counts are the rows with their blob in the database and in the bucket.
type Counts struct {
	InDatabase int64
	InBucket   int64
}

func CountBlobs(ctx context.Context, db platform.Querier) (Counts, error) {
	var counts Counts
	for _, table := range []string{"replay_segments", "sourcemap_files"} {
		rows, err := db.QueryContext(ctx, "SELECT location, CAST(COUNT(*) AS BIGINT) AS n FROM "+table+" GROUP BY location")
		if err != nil {
			return Counts{}, err
		}
		for rows.Next() {
			var location string
			var n int64
			if err := rows.Scan(&location, &n); err != nil {
				rows.Close()
				return Counts{}, err
			}
			if location == "s3" {
				counts.InBucket += n
			} else {
				counts.InDatabase += n
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return Counts{}, err
		}
	}
	return counts, nil
}

// Tick is called by the scheduler leader each tick. It starts a mover pass
// every 15 seconds and a sweep once a day, each detached and never two at once.
func Tick(ctx context.Context, a *app.App, now int64) {
	s := stateOf(a)
	if now-s.lastMoveMs.Load() >= moveEveryMs {
		s.lastMoveMs.Store(now)
		StartPass(ctx, a)
	}
	if now-s.lastSweepMs.Load() >= sweepEveryMs {
		s.lastSweepMs.Store(now)
		app.Go("S3 sweep", func() {
			detached, cancel := app.Detached(ctx, backgroundLimit)
			defer cancel()
			deleted, err := Sweep(detached, a, now-sweepMinAgeMs)
			switch {
			case errors.Is(err, errMoverBusy):
				// A pass runs. A later tick tries again.
				s.lastSweepMs.Store(0)
			case errors.Is(err, errLeaseLost):
				slog.Warn("the S3 sweep stopped", "error", err)
			case err != nil:
				slog.Error("S3 sweep failed", "error", Summary(err))
			case deleted > 0:
				slog.Info("deleted S3 objects of deleted rows", "deleted", deleted)
			}
		})
	}
}

// StartPass starts a mover pass unless one runs. The settings routes call it
// so a change takes effect at once.
func StartPass(ctx context.Context, a *app.App) {
	s := stateOf(a)
	s.again.Store(true)
	if s.moving.Swap(true) {
		return
	}
	app.Go("S3 mover", func() {
		detached, cancel := app.Detached(ctx, backgroundLimit)
		defer cancel()
		for {
			for s.again.Swap(false) {
				passWhenFree(detached, a)
			}
			s.moving.Store(false)
			// A call that came after the last check and saw moving still true.
			if !s.again.Load() || s.moving.Swap(true) {
				return
			}
		}
	})
}

// passWhenFree runs a pass, and while a sweep or another server's pass holds
// the lease, asks again rather than waiting for the next tick.
func passWhenFree(ctx context.Context, a *app.App) {
	for {
		_, err := runPass(ctx, a)
		if !errors.Is(err, errMoverBusy) {
			if err != nil {
				slog.Error("moving blobs failed", "error", Summary(err))
			}
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(passRetryEvery):
		}
	}
}

// passRetryEvery is how often a started pass asks again for a busy lease.
const passRetryEvery = time.Second

// RunPass moves every blob to where the settings want it, and returns the
// number of rows moved. The page shows the error until a later pass succeeds.
// It moves nothing while a pass or a sweep runs on any server.
func RunPass(ctx context.Context, a *app.App) (int64, error) {
	moved, err := runPass(ctx, a)
	if errors.Is(err, errMoverBusy) {
		return 0, nil
	}
	return moved, err
}

// runPass is RunPass, but errMoverBusy when another run holds the lease.
func runPass(ctx context.Context, a *app.App) (int64, error) {
	s := stateOf(a)
	settings, err := settingsOf(ctx, a)
	if err != nil {
		return 0, err
	}
	if settings.Bucket == nil {
		s.setMoveError(nil)
		return 0, nil
	}
	client, err := NewClient(*settings.Bucket)
	if err != nil {
		return 0, err
	}
	var moved int64
	err = withLease(ctx, a.DB, func(ctx context.Context) error {
		if err := drainDeletions(ctx, a.DB, client); err != nil {
			return err
		}
		batch := func() (int64, error) { return outBatch(ctx, a.DB, client) }
		if !settings.BlobsInS3 {
			limits := limits{
				segment:   int64(a.Config.Ingest.ReplayMaxBodyBytes),
				sourcemap: int64(a.Config.Ingest.SourcemapMaxBundleBytes),
			}
			batch = func() (int64, error) { return inBatch(ctx, a.DB, client, limits) }
		}
		for {
			n, err := batch()
			moved += n
			if err != nil || n == 0 {
				return err
			}
		}
	})
	switch {
	case errors.Is(err, errMoverBusy):
		return 0, err
	case errors.Is(err, errLeaseLost):
		slog.Warn("a pass of the S3 mover stopped", "error", err)
		return moved, nil
	case err != nil:
		message := Summary(err)
		s.setMoveError(&message)
		return moved, err
	}
	s.setMoveError(nil)
	return moved, nil
}

type limits struct{ segment, sourcemap int64 }

type segmentRow struct {
	appID, replayID string
	segmentID       int64
	data            []byte
}

type fileRow struct {
	appID, debugID, bundleID string
	mapGz, minifiedGz        []byte
	hasMinified              bool
}

// outBatch puts up to one batch of each table into the bucket and returns the rows handled.
func outBatch(ctx context.Context, db *platform.Database, client *Client) (int64, error) {
	var handled int64
	segments, err := querySegments(ctx, db,
		"SELECT app_id, replay_id, segment_id, data FROM replay_segments WHERE location = 'db' LIMIT $1", true)
	if err != nil {
		return 0, err
	}
	for _, row := range segments {
		blob := Segment(row.appID, row.replayID, row.segmentID)
		if err := client.Put(ctx, blob.Key(), row.data); err != nil {
			return handled, err
		}
		marked, err := exec(ctx, db,
			"UPDATE replay_segments SET location = 's3', data = $4 "+
				"WHERE app_id = $1 AND replay_id = $2 AND segment_id = $3 AND location = 'db'",
			row.appID, row.replayID, row.segmentID, []byte{})
		if err != nil {
			return handled, err
		}
		if marked == 0 {
			// Deleted while it was being put, or moved by another pass.
			if err := deleteUnreferenced(ctx, db, client, blob); err != nil {
				return handled, err
			}
		}
		handled++
	}
	files, err := queryFiles(ctx, db,
		"SELECT app_id, debug_id, bundle_id, map_gz, minified_gz FROM sourcemap_files "+
			"WHERE location = 'db' LIMIT $1", true)
	if err != nil {
		return handled, err
	}
	for _, row := range files {
		mapBlob, minifiedBlob := Map(row.bundleID, row.debugID), Minified(row.bundleID, row.debugID)
		if err := client.Put(ctx, mapBlob.Key(), row.mapGz); err != nil {
			return handled, err
		}
		if row.minifiedGz != nil {
			if err := client.Put(ctx, minifiedBlob.Key(), row.minifiedGz); err != nil {
				return handled, err
			}
		}
		// The same bundle_id: a newer bundle that replaced the file meanwhile keeps its blob here.
		marked, err := exec(ctx, db,
			"UPDATE sourcemap_files SET location = 's3', map_gz = $4, "+
				"minified_gz = CASE WHEN minified_gz IS NULL THEN NULL ELSE $4 END "+
				"WHERE app_id = $1 AND debug_id = $2 AND bundle_id = $3 AND location = 'db'",
			row.appID, row.debugID, row.bundleID, []byte{})
		if err != nil {
			return handled, err
		}
		if marked == 0 {
			if err := deleteUnreferenced(ctx, db, client, mapBlob, minifiedBlob); err != nil {
				return handled, err
			}
		}
		handled++
	}
	return handled, nil
}

// inBatch gets up to one batch of each table back into the database and returns the rows handled.
func inBatch(ctx context.Context, db *platform.Database, client *Client, limits limits) (int64, error) {
	var handled int64
	segments, err := querySegments(ctx, db,
		"SELECT app_id, replay_id, segment_id FROM replay_segments WHERE location = 's3' LIMIT $1", false)
	if err != nil {
		return 0, err
	}
	for _, row := range segments {
		blob := Segment(row.appID, row.replayID, row.segmentID)
		data, err := client.Get(ctx, blob.Key(), limits.segment)
		if err != nil {
			return handled, err
		}
		if data != nil {
			_, err = exec(ctx, db,
				"UPDATE replay_segments SET location = 'db', data = $4 "+
					"WHERE app_id = $1 AND replay_id = $2 AND segment_id = $3 AND location = 's3'",
				row.appID, row.replayID, row.segmentID, data)
		} else {
			slog.Warn("a replay segment is missing in S3; its row is deleted", "key", blob.Key())
			_, err = exec(ctx, db,
				"DELETE FROM replay_segments "+
					"WHERE app_id = $1 AND replay_id = $2 AND segment_id = $3 AND location = 's3'",
				row.appID, row.replayID, row.segmentID)
		}
		if err != nil {
			return handled, err
		}
		if err := client.Delete(ctx, blob.Key()); err != nil {
			return handled, err
		}
		handled++
	}
	files, err := queryFiles(ctx, db,
		"SELECT app_id, debug_id, bundle_id, minified_gz IS NOT NULL AS has_minified "+
			"FROM sourcemap_files WHERE location = 's3' LIMIT $1", false)
	if err != nil {
		return handled, err
	}
	for _, row := range files {
		mapBlob, minifiedBlob := Map(row.bundleID, row.debugID), Minified(row.bundleID, row.debugID)
		mapGz, err := client.Get(ctx, mapBlob.Key(), limits.sourcemap)
		if err != nil {
			return handled, err
		}
		var minifiedGz []byte
		if row.hasMinified {
			if minifiedGz, err = client.Get(ctx, minifiedBlob.Key(), limits.sourcemap); err != nil {
				return handled, err
			}
		}
		if mapGz != nil {
			var minified any
			if minifiedGz != nil {
				minified = minifiedGz
			}
			_, err = exec(ctx, db,
				"UPDATE sourcemap_files SET location = 'db', map_gz = $4, minified_gz = $5 "+
					"WHERE app_id = $1 AND debug_id = $2 AND bundle_id = $3 AND location = 's3'",
				row.appID, row.debugID, row.bundleID, mapGz, minified)
		} else {
			slog.Warn("a source map is missing in S3; its row is deleted", "key", mapBlob.Key())
			_, err = exec(ctx, db,
				"DELETE FROM sourcemap_files "+
					"WHERE app_id = $1 AND debug_id = $2 AND bundle_id = $3 AND location = 's3'",
				row.appID, row.debugID, row.bundleID)
		}
		if err != nil {
			return handled, err
		}
		// Other apps that share the bundle may still read these objects.
		if err := deleteUnreferenced(ctx, db, client, mapBlob, minifiedBlob); err != nil {
			return handled, err
		}
		handled++
	}
	return handled, nil
}

// drainDeletions deletes the objects of the keys that the triggers queued
// when rows in `s3` were deleted or replaced, unless a row still references
// them. It runs in the mover pass under the mover lease, so no other pass puts
// the same key between its check and its delete.
func drainDeletions(ctx context.Context, db *platform.Database, client *Client) error {
	for {
		rows, err := db.QueryContext(ctx, "SELECT object_key FROM blob_deletions LIMIT $1", int64(moveBatch))
		if err != nil {
			return err
		}
		var keys []string
		for rows.Next() {
			var key string
			if err := rows.Scan(&key); err != nil {
				rows.Close()
				return err
			}
			keys = append(keys, key)
		}
		err = rows.Err()
		rows.Close()
		if err != nil || len(keys) == 0 {
			return err
		}
		for _, key := range keys {
			if blob, ok := ParseBlob(key); ok {
				if err := deleteUnreferenced(ctx, db, client, blob); err != nil {
					return err
				}
			}
			if _, err := db.ExecContext(ctx, "DELETE FROM blob_deletions WHERE object_key = $1", key); err != nil {
				return err
			}
		}
	}
}

func deleteUnreferenced(ctx context.Context, db platform.Querier, client *Client, blobs ...Blob) error {
	for _, blob := range blobs {
		referenced, err := blob.referenced(ctx, db)
		if err != nil {
			return err
		}
		if !referenced {
			if err := client.Delete(ctx, blob.Key()); err != nil {
				return err
			}
		}
	}
	return nil
}

// querySegments reads a batch. withData scans the fourth column, the blob.
func querySegments(ctx context.Context, db platform.Querier, query string, withData bool) ([]segmentRow, error) {
	rows, err := db.QueryContext(ctx, query, int64(moveBatch))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []segmentRow
	for rows.Next() {
		var row segmentRow
		targets := []any{&row.appID, &row.replayID, &row.segmentID}
		if withData {
			targets = append(targets, &row.data)
		}
		if err := rows.Scan(targets...); err != nil {
			return nil, err
		}
		if withData && row.data == nil {
			row.data = []byte{}
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// queryFiles reads a batch. withData scans map_gz and minified_gz, else has_minified.
func queryFiles(ctx context.Context, db platform.Querier, query string, withData bool) ([]fileRow, error) {
	rows, err := db.QueryContext(ctx, query, int64(moveBatch))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []fileRow
	for rows.Next() {
		var row fileRow
		targets := []any{&row.appID, &row.debugID, &row.bundleID}
		if withData {
			targets = append(targets, &row.mapGz, &row.minifiedGz)
		} else {
			// A boolean on Postgres and an integer on SQLite; database/sql converts both.
			targets = append(targets, &row.hasMinified)
		}
		if err := rows.Scan(targets...); err != nil {
			return nil, err
		}
		if withData && row.mapGz == nil {
			row.mapGz = []byte{}
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func exec(ctx context.Context, db platform.Querier, query string, args ...any) (int64, error) {
	result, err := db.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// Sweep deletes objects older than beforeMs that no row in `s3` needs, and
// returns how many. It is errMoverBusy while a pass or a sweep runs on any server.
func Sweep(ctx context.Context, a *app.App, beforeMs int64) (int64, error) {
	settings, err := settingsOf(ctx, a)
	if err != nil || settings.Bucket == nil {
		return 0, err
	}
	client, err := NewClient(*settings.Bucket)
	if err != nil {
		return 0, err
	}
	var deleted int64
	err = withLease(ctx, a.DB, func(ctx context.Context) error {
		for _, prefix := range []string{"replays/", "sourcemaps/"} {
			after := ""
			for {
				page, err := client.List(ctx, prefix, after)
				if err != nil {
					return err
				}
				for _, object := range page.Objects {
					if object.LastModified.UnixMilli() >= beforeMs {
						continue
					}
					blob, ok := ParseBlob(object.Key)
					if !ok {
						continue
					}
					referenced, err := blob.referenced(ctx, a.DB)
					if err != nil {
						return err
					}
					if !referenced {
						if err := client.Delete(ctx, object.Key); err != nil {
							return err
						}
						deleted++
					}
				}
				if page.Next == "" {
					break
				}
				after = page.Next
			}
		}
		return nil
	})
	return deleted, err
}
