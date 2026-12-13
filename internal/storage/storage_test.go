package storage

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// moverDB is a SQLite database with the tables that the mover reads and writes.
func moverDB(t *testing.T) *platform.Database {
	t.Helper()
	return moverDBs(t)["sqlite"]
}

// moverDBs is moverDB on SQLite and, when OWLEE_TEST_POSTGRES_URL is set, in a new Postgres schema.
func moverDBs(t *testing.T) map[string]*platform.Database {
	t.Helper()
	ctx := context.Background()
	db, err := platform.Connect(ctx, platform.SQLiteConfig(filepath.Join(t.TempDir(), "t.sqlite")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	out := map[string]*platform.Database{"sqlite": db}
	if postgresURL := os.Getenv("OWLEE_TEST_POSTGRES_URL"); strings.HasPrefix(postgresURL, "postgres") {
		shared, err := platform.Connect(ctx, platform.PostgresConfig(postgresURL))
		if err != nil {
			t.Fatal(err)
		}
		schema := "storage_" + strings.ReplaceAll(platform.NewID().String(), "-", "")
		if _, err := shared.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
			t.Fatal(err)
		}
		separator := "?"
		if strings.Contains(postgresURL, "?") {
			separator = "&"
		}
		postgres, err := platform.Connect(ctx, platform.PostgresConfig(postgresURL+separator+"search_path="+schema))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			postgres.Close()
			shared.ExecContext(ctx, "DROP SCHEMA "+schema+" CASCADE")
			shared.Close()
		})
		out["postgres"] = postgres
	}
	for _, db := range out {
		for _, statement := range []string{
			"CREATE TABLE replay_segments (app_id TEXT NOT NULL, replay_id TEXT NOT NULL, segment_id BIGINT NOT NULL, " +
				"data BYTEA NOT NULL, location TEXT NOT NULL DEFAULT 'db', PRIMARY KEY (app_id, replay_id, segment_id))",
			"CREATE TABLE sourcemap_files (app_id TEXT NOT NULL, debug_id TEXT NOT NULL, bundle_id TEXT NOT NULL, " +
				"map_gz BYTEA NOT NULL, minified_gz BYTEA, location TEXT NOT NULL DEFAULT 'db', PRIMARY KEY (app_id, debug_id))",
			"CREATE TABLE blob_deletions (object_key TEXT PRIMARY KEY)",
			"CREATE TABLE mover_lock (id BIGINT PRIMARY KEY CHECK (id = 1), owner TEXT NOT NULL, expires_at BIGINT NOT NULL)",
			"CREATE TABLE instance_settings (id BIGINT PRIMARY KEY CHECK (id = 1), s3_endpoint TEXT, s3_region TEXT, " +
				"s3_bucket TEXT, s3_prefix TEXT, s3_access_key_id TEXT, s3_secret_access_key TEXT, " +
				"s3_path_style BIGINT NOT NULL DEFAULT 0, blobs_in_s3 BIGINT NOT NULL DEFAULT 0, " +
				"s3_env_endpoint TEXT, s3_env_bucket TEXT, s3_env_prefix TEXT, updated_at BIGINT)",
			"INSERT INTO instance_settings (id) VALUES (1)",
		} {
			if _, err := db.ExecContext(ctx, statement); err != nil {
				t.Fatal(err)
			}
		}
	}
	return out
}

// moverApp is one server process on db with the bucket of config from OWLEE_S3_*.
// inS3 is OWLEE_S3_BLOBS.
func moverApp(db *platform.Database, config Config, inS3 bool) *app.App {
	return &app.App{DB: db, Config: &platform.Config{
		S3: &platform.S3Config{
			Endpoint: config.Endpoint, Region: config.Region, Bucket: config.Bucket, Prefix: config.Prefix,
			AccessKeyID: config.AccessKeyID, SecretAccessKey: config.SecretAccessKey, PathStyle: config.PathStyle,
			Blobs: inS3,
		},
		Ingest: platform.IngestConfig{ReplayMaxBodyBytes: 1024, SourcemapMaxBundleBytes: 1024},
	}}
}

func insertSegment(t *testing.T, db *platform.Database, segmentID int64, location string) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(),
		"INSERT INTO replay_segments (app_id, replay_id, segment_id, data, location) VALUES ('a', 'r', $1, $2, $3)",
		segmentID, []byte{1, 2}, location); err != nil {
		t.Fatal(err)
	}
}

func segmentLocation(t *testing.T, db *platform.Database, appID, replayID string, segmentID int64) string {
	t.Helper()
	var location string
	err := db.QueryRowContext(context.Background(),
		"SELECT location FROM replay_segments WHERE app_id = $1 AND replay_id = $2 AND segment_id = $3",
		appID, replayID, segmentID).Scan(&location)
	if errors.Is(err, sql.ErrNoRows) {
		return "deleted"
	}
	if err != nil {
		t.Fatal(err)
	}
	return location
}

func TestS3GetAndDeleteFailOnA404ThatIsNotNoSuchKey(t *testing.T) {
	client, fake := fakeClient(t)
	ctx := context.Background()
	for _, body := range []string{"<Error><Code>NoSuchBucket</Code><Message>gone</Message></Error>", "404 page not found"} {
		fake.set(func() { fake.notFound = body })
		if got, err := client.Get(ctx, "replays/a/r/1", 1024); err == nil {
			t.Errorf("Get %q: %v without an error", body, got)
		}
		if err := client.Delete(ctx, "replays/a/r/1"); err == nil {
			t.Errorf("Delete %q: no error", body)
		}
	}
	fake.set(func() { fake.notFound = "<Error><Code>NoSuchKey</Code></Error>" })
	if got, err := client.Get(ctx, "replays/a/r/1", 1024); got != nil || err != nil {
		t.Fatal(got, err)
	}
	if err := client.Delete(ctx, "replays/a/r/1"); err != nil {
		t.Fatal(err)
	}
}

func TestMovingBackKeepsTheRowsWhenTheBucketAnswersNoSuchBucket(t *testing.T) {
	client, fake := fakeClient(t)
	db := moverDB(t)
	ctx := context.Background()
	for _, statement := range []string{
		"INSERT INTO replay_segments (app_id, replay_id, segment_id, data, location) VALUES ('a', 'r', 1, x'', 's3')",
		"INSERT INTO sourcemap_files (app_id, debug_id, bundle_id, map_gz, location) VALUES ('a', 'd', 'b', x'', 's3')",
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	fake.set(func() { fake.notFound = "<Error><Code>NoSuchBucket</Code><Message>gone</Message></Error>" })
	if _, err := inBatch(ctx, db, client, limits{segment: 1024, sourcemap: 1024}); err == nil {
		t.Fatal("no error")
	}
	if counts, err := CountBlobs(ctx, db); err != nil || counts.InBucket != 2 {
		t.Fatal(counts, err)
	}
}

func TestMovingBackDeletesTheRowOfAMissingObject(t *testing.T) {
	client, _ := fakeClient(t)
	db := moverDB(t)
	ctx := context.Background()
	if _, err := db.ExecContext(ctx,
		"INSERT INTO replay_segments (app_id, replay_id, segment_id, data, location) VALUES ('a', 'r', 1, x'', 's3')"); err != nil {
		t.Fatal(err)
	}
	if n, err := inBatch(ctx, db, client, limits{segment: 1024, sourcemap: 1024}); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if got := segmentLocation(t, db, "a", "r", 1); got != "deleted" {
		t.Fatal(got)
	}
}

// Two passes at once, as on two servers, put the same segment. The one whose
// update finds the row already in `s3` must not delete the object.
func TestTwoPassesAtOnceKeepTheObjectOfAMovedSegment(t *testing.T) {
	client, fake := fakeClient(t)
	db := moverDB(t)
	ctx := context.Background()
	if _, err := db.ExecContext(ctx,
		"INSERT INTO replay_segments (app_id, replay_id, segment_id, data, location) VALUES ('a', 'r', 1, x'0102', 'db')"); err != nil {
		t.Fatal(err)
	}
	var bothPut sync.WaitGroup
	bothPut.Add(2)
	fake.beforePut = func() {
		bothPut.Done()
		bothPut.Wait()
	}
	var passes sync.WaitGroup
	errs := make([]error, 2)
	for index := range errs {
		passes.Add(1)
		go func() {
			defer passes.Done()
			_, errs[index] = outBatch(ctx, db, client)
		}()
	}
	passes.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	if got := segmentLocation(t, db, "a", "r", 1); got != "s3" {
		t.Fatal(got)
	}
	if got, err := client.Get(ctx, Segment("a", "r", 1).Key(), 1024); err != nil || string(got) != "\x01\x02" {
		t.Fatalf("object %q %v", got, err)
	}
}

// Two servers start a pass at once. The second must leave the rows alone
// while the first moves them.
func TestAPassDoesNothingWhileAPassOfAnotherServerRuns(t *testing.T) {
	for name, db := range moverDBs(t) {
		t.Run(name, func(t *testing.T) {
			config, fake := startFake(t)
			insertSegment(t, db, 1, "db")
			entered, release := make(chan struct{}), make(chan struct{})
			var first atomic.Bool
			fake.beforePut = func() {
				if !first.Swap(true) {
					close(entered)
					<-release
				}
			}
			ctx := context.Background()
			var moved int64
			var movedErr error
			done := make(chan struct{})
			go func() {
				defer close(done)
				moved, movedErr = RunPass(ctx, moverApp(db, config, true))
			}()
			<-entered
			second, err := RunPass(ctx, moverApp(db, config, true))
			close(release)
			<-done
			if err != nil || second != 0 {
				t.Fatalf("second pass moved %d, %v", second, err)
			}
			if movedErr != nil || moved != 1 {
				t.Fatalf("first pass moved %d, %v", moved, movedErr)
			}
			if got := segmentLocation(t, db, "a", "r", 1); got != "s3" {
				t.Fatal(got)
			}
		})
	}
}

// A pass whose lease ran out, so that another server may move the same
// rows, stops without moving more.
func TestAPassThatLosesItsLeaseStops(t *testing.T) {
	renewEvery := leaseRenewEvery
	leaseRenewEvery = 10 * time.Millisecond
	t.Cleanup(func() { leaseRenewEvery = renewEvery })
	for name, db := range moverDBs(t) {
		t.Run(name, func(t *testing.T) {
			config, fake := startFake(t)
			insertSegment(t, db, 1, "db")
			insertSegment(t, db, 2, "db")
			var once sync.Once
			fake.beforePut = func() {
				once.Do(func() {
					if _, err := db.ExecContext(context.Background(), "UPDATE mover_lock SET expires_at = 0"); err != nil {
						t.Error(err)
					}
					time.Sleep(200 * time.Millisecond)
				})
			}
			a := moverApp(db, config, true)
			moved, err := RunPass(context.Background(), a)
			if err != nil || moved != 0 {
				t.Fatalf("moved %d, %v", moved, err)
			}
			for segmentID := int64(1); segmentID <= 2; segmentID++ {
				if got := segmentLocation(t, db, "a", "r", segmentID); got != "db" {
					t.Fatalf("segment %d is in %s", segmentID, got)
				}
			}
			if message := stateOf(a).currentMoveError(); message != nil {
				t.Fatal(*message)
			}
		})
	}
}

// The switch is turned on while a server moves a segment back. A pass on
// another server must not move the segment out before the first one has
// deleted the object, or the row is in `s3` without its object.
func TestMovingOutWhileAnotherServerMovesBackKeepsTheObject(t *testing.T) {
	for name, db := range moverDBs(t) {
		t.Run(name, func(t *testing.T) {
			config, fake := startFake(t)
			client, err := NewClient(config)
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			insertSegment(t, db, 1, "s3")
			if err := client.Put(ctx, Segment("a", "r", 1).Key(), []byte{1, 2}); err != nil {
				t.Fatal(err)
			}
			var once sync.Once
			fake.beforeDelete = func() {
				once.Do(func() {
					if _, err := RunPass(ctx, moverApp(db, config, true)); err != nil {
						t.Error(err)
					}
				})
			}
			if _, err := RunPass(ctx, moverApp(db, config, false)); err != nil {
				t.Fatal(err)
			}
			location := segmentLocation(t, db, "a", "r", 1)
			object, err := client.Get(ctx, Segment("a", "r", 1).Key(), 1024)
			if err != nil {
				t.Fatal(err)
			}
			if location == "deleted" || (location == "s3" && object == nil) {
				t.Fatalf("the segment is lost: row %s, object %q", location, object)
			}
		})
	}
}

// OWLEE_S3_* names another bucket at the next start while rows are in `s3`.
// Their objects are in the first bucket, so the server must not start.
func TestBootRefusesAnotherEnvironmentBucketWhileBlobsAreInTheBucket(t *testing.T) {
	for name, db := range moverDBs(t) {
		t.Run(name, func(t *testing.T) {
			config, _ := startFake(t)
			ctx := context.Background()
			if err := Boot(ctx, moverApp(db, config, true)); err != nil {
				t.Fatal(err)
			}
			insertSegment(t, db, 1, "s3")
			for _, change := range []func(*Config){
				func(c *Config) { c.Bucket = "other" },
				func(c *Config) { c.Prefix = "other" },
				func(c *Config) { c.Endpoint = "http://127.0.0.1:1" },
			} {
				moved := config
				change(&moved)
				err := Boot(ctx, moverApp(db, moved, true))
				if err == nil || !strings.Contains(err.Error(), "OWLEE_S3_BUCKET") {
					t.Fatalf("%+v: %v", moved, err)
				}
			}
			if err := Boot(ctx, moverApp(db, config, true)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Without rows in `s3` another bucket is fine, and it is the one the next start compares with.
func TestBootRecordsAnotherEnvironmentBucketWhenNoBlobsAreInTheBucket(t *testing.T) {
	for name, db := range moverDBs(t) {
		t.Run(name, func(t *testing.T) {
			config, _ := startFake(t)
			ctx := context.Background()
			if err := Boot(ctx, moverApp(db, config, true)); err != nil {
				t.Fatal(err)
			}
			insertSegment(t, db, 1, "db")
			moved := config
			moved.Bucket = "other"
			if err := Boot(ctx, moverApp(db, moved, true)); err != nil {
				t.Fatal(err)
			}
			insertSegment(t, db, 2, "s3")
			if err := Boot(ctx, moverApp(db, config, true)); err == nil {
				t.Fatal("the first bucket was accepted while blobs are in the other one")
			}
			if err := Boot(ctx, moverApp(db, moved, true)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// A settings change starts a pass at once. While a sweep or a pass of another
// server holds the lease, the pass waits for it instead of for the next tick.
func TestAStartedPassRunsWhenTheLeaseIsFree(t *testing.T) {
	for name, db := range moverDBs(t) {
		t.Run(name, func(t *testing.T) {
			config, _ := startFake(t)
			insertSegment(t, db, 1, "db")
			ctx := context.Background()
			if held, err := takeLease(ctx, db, "another server"); err != nil || !held {
				t.Fatalf("take the lease: %v, %v", held, err)
			}
			StartPass(ctx, moverApp(db, config, true))
			time.Sleep(300 * time.Millisecond)
			if _, err := db.ExecContext(ctx, "DELETE FROM mover_lock"); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(5 * time.Second)
			for segmentLocation(t, db, "a", "r", 1) != "s3" {
				if time.Now().After(deadline) {
					t.Fatal("the pass did not run after the lease was free")
				}
				time.Sleep(50 * time.Millisecond)
			}
		})
	}
}
