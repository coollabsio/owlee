package platform_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coollabsio/owlee/internal/platform"
)

func openSQLite(t *testing.T, path string) *platform.Database {
	t.Helper()
	database, err := platform.Connect(context.Background(), platform.SQLiteConfig(path))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	return database
}

// engines is SQLite, plus Postgres when OWLEE_TEST_POSTGRES_URL is set.
func engines(t *testing.T) map[string]*platform.Database {
	t.Helper()
	out := map[string]*platform.Database{"sqlite": openSQLite(t, filepath.Join(t.TempDir(), "t.sqlite"))}
	if postgresURL := os.Getenv("OWLEE_TEST_POSTGRES_URL"); strings.HasPrefix(postgresURL, "postgres") {
		database, err := platform.Connect(context.Background(), platform.PostgresConfig(postgresURL))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { database.Close() })
		out["postgres"] = database
	}
	return out
}

func TestPlaceholdersBindByNumber(t *testing.T) {
	ctx := context.Background()
	for name, database := range engines(t) {
		t.Run(name, func(t *testing.T) {
			database.ExecContext(ctx, "DROP TABLE IF EXISTS bind_probe")
			if _, err := database.ExecContext(ctx, "CREATE TABLE bind_probe (id TEXT PRIMARY KEY, a BIGINT NOT NULL, b BIGINT NOT NULL, label TEXT NOT NULL, note TEXT NOT NULL)"); err != nil {
				t.Fatal(err)
			}
			defer database.ExecContext(ctx, "DROP TABLE bind_probe")
			// $4 is reused, and $3 comes before $2 in the text.
			if _, err := database.ExecContext(ctx,
				"INSERT INTO bind_probe (id, label, a, b, note) VALUES ($1, $3, $4, $4, $2)",
				"row", "the note", "the label", int64(1_764_072_000_123)); err != nil {
				t.Fatal(err)
			}
			var a, b int64
			var label, note string
			err := database.QueryRowContext(ctx,
				"SELECT a, b, label, note FROM bind_probe WHERE note = $2 AND id = $1 AND ($3 = '' OR label = $3)",
				"row", "the note", "the label").Scan(&a, &b, &label, &note)
			if err != nil {
				t.Fatal(err)
			}
			if a != 1_764_072_000_123 || b != a || label != "the label" || note != "the note" {
				t.Fatalf("got a=%d b=%d label=%q note=%q", a, b, label, note)
			}
			// A quoted `$1` is text, not a placeholder.
			var literal string
			var diff int64
			if err := database.QueryRowContext(ctx, "SELECT '$1 costs', $1 - 1000 + $1", int64(1_764_072_000_123)).Scan(&literal, &diff); err != nil {
				t.Fatalf("a millisecond timestamp next to an integer literal: %v", err)
			}
			if literal != "$1 costs" || diff != 2*1_764_072_000_123-1000 {
				t.Fatalf("got %q, %d", literal, diff)
			}
		})
	}
}

func TestNullThenFloatOnOneConnection(t *testing.T) {
	ctx := context.Background()
	for name, database := range engines(t) {
		t.Run(name, func(t *testing.T) {
			tx, err := database.BeginImmediate(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if _, err := tx.ExecContext(ctx, "CREATE TABLE optional_floats (v DOUBLE PRECISION)"); err != nil {
				t.Fatal(err)
			}
			half, quarter := 1.5, 0.25
			for _, value := range []any{(*float64)(nil), &half, sql.NullFloat64{}, sql.NullFloat64{Float64: quarter, Valid: true}, nil} {
				if _, err := tx.ExecContext(ctx, "INSERT INTO optional_floats (v) VALUES ($1)", value); err != nil {
					t.Fatalf("binding %#v: %v", value, err)
				}
			}
			var sum float64
			var rows int64
			if err := tx.QueryRowContext(ctx, "SELECT SUM(v), CAST(COUNT(*) AS BIGINT) FROM optional_floats").Scan(&sum, &rows); err != nil {
				t.Fatal(err)
			}
			if sum != 1.75 || rows != 5 {
				t.Fatalf("sum=%v rows=%d", sum, rows)
			}
		})
	}
}

func TestFlagsAndTransactions(t *testing.T) {
	ctx := context.Background()
	for name, database := range engines(t) {
		t.Run(name, func(t *testing.T) {
			database.ExecContext(ctx, "DROP TABLE IF EXISTS flag_probe")
			if _, err := database.ExecContext(ctx, "CREATE TABLE flag_probe (id TEXT PRIMARY KEY, enabled BIGINT NOT NULL, seen_at BIGINT)"); err != nil {
				t.Fatal(err)
			}
			defer database.ExecContext(ctx, "DROP TABLE flag_probe")
			id := platform.NewID()
			tx, err := database.BeginImmediate(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO flag_probe (id, enabled, seen_at) VALUES ($1, $2, $3)", id, platform.Bit(true), platform.NullTimestamp{}); err != nil {
				t.Fatal(err)
			}
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}
			var count int64
			if err := database.QueryRowContext(ctx, "SELECT CAST(COUNT(*) AS BIGINT) FROM flag_probe").Scan(&count); err != nil || count != 0 {
				t.Fatalf("after rollback: count=%d err=%v", count, err)
			}
			tx, err = database.BeginImmediate(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if _, err := tx.ExecContext(ctx, "INSERT INTO flag_probe (id, enabled, seen_at) VALUES ($1, $2, $3)", id, platform.Bit(true), platform.FromMillis(42)); err != nil {
				t.Fatal(err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			var read platform.ID
			var enabled int64
			var seen platform.NullTimestamp
			if err := database.QueryRowContext(ctx, "SELECT id, enabled, seen_at FROM flag_probe WHERE enabled = 1 AND id = $1", id).Scan(&read, &enabled, &seen); err != nil {
				t.Fatal(err)
			}
			if read != id || !platform.Flag(enabled) || !seen.Valid || seen.Time.Millis() != 42 {
				t.Fatalf("read %v %d %+v", read, enabled, seen)
			}
		})
	}
}

func TestSplitsCommentsAndStatements(t *testing.T) {
	got := platform.Statements("-- header\nCREATE TABLE a (id TEXT);\r\n\n-- next\nCREATE TABLE b (id TEXT);\n", platform.SQLite)
	if len(got) != 2 || got[0] != "CREATE TABLE a (id TEXT)" || got[1] != "CREATE TABLE b (id TEXT)" {
		t.Fatalf("got %q", got)
	}
}

// A `-- only:` line keeps the next statement to one engine, and a statement
// ends only at a line that ends with a semicolon.
func TestStatementsOfOneEngine(t *testing.T) {
	sql := "CREATE TABLE a (id TEXT);\n" +
		"-- only: sqlite\nCREATE TRIGGER t AFTER DELETE ON a\nBEGIN DELETE FROM a; END;\n" +
		"-- only: postgres\nCREATE FUNCTION f() RETURNS trigger LANGUAGE plpgsql AS $$\nBEGIN RETURN NULL; END $$;\n" +
		"CREATE TABLE b (id TEXT);\n"
	sqlite := platform.Statements(sql, platform.SQLite)
	if len(sqlite) != 3 || sqlite[1] != "CREATE TRIGGER t AFTER DELETE ON a\nBEGIN DELETE FROM a; END" || sqlite[2] != "CREATE TABLE b (id TEXT)" {
		t.Fatalf("sqlite: %q", sqlite)
	}
	postgres := platform.Statements(sql, platform.Postgres)
	if len(postgres) != 3 || !strings.HasPrefix(postgres[1], "CREATE FUNCTION f()") || postgres[2] != "CREATE TABLE b (id TEXT)" {
		t.Fatalf("postgres: %q", postgres)
	}
}

// A write that waits behind another for longer than busy_timeout (5 s) still
// runs, and a writer whose context ends stops waiting without holding the turn.
func TestSQLiteWritersWaitTheirTurn(t *testing.T) {
	db := openSQLite(t, filepath.Join(t.TempDir(), "t.sqlite"))
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, "CREATE TABLE notes (body TEXT)"); err != nil {
		t.Fatal(err)
	}
	first, err := db.BeginImmediate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := db.BeginImmediate(canceled); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiting writer with an ended context: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		second, err := db.BeginImmediate(ctx)
		if err == nil {
			_, err = second.ExecContext(ctx, "INSERT INTO notes (body) VALUES ('second')")
		}
		if err == nil {
			err = second.Commit()
		}
		done <- err
	}()
	time.Sleep(5500 * time.Millisecond)
	if _, err := first.ExecContext(ctx, "INSERT INTO notes (body) VALUES ('first')"); err != nil {
		t.Fatal(err)
	}
	if err := first.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("second writer: %v", err)
	}
	var count int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM notes").Scan(&count); err != nil || count != 2 {
		t.Fatalf("notes = %d, %v", count, err)
	}
}

// Retention and maintenance wait in the writer queue, as BeginImmediate does,
// so a long run of them cannot make a queued ingest write fail in busy_timeout.
func TestMaintenanceWaitsItsTurn(t *testing.T) {
	db := openSQLite(t, filepath.Join(t.TempDir(), "t.sqlite"))
	ctx := context.Background()
	for _, statement := range []string{
		"CREATE TABLE notes (body TEXT)",
		"INSERT INTO notes WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i < 99) SELECT 'x' FROM n",
		"DELETE FROM notes",
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	tx, err := db.BeginImmediate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for name, run := range map[string]func(context.Context) error{
		"Write": func(ctx context.Context) error {
			_, err := db.Write(ctx, "INSERT INTO notes (body) VALUES ('x')")
			return err
		},
		"DeleteBatches": func(ctx context.Context) error {
			_, err := db.DeleteBatches(ctx, "DELETE FROM notes WHERE rowid IN (SELECT rowid FROM notes LIMIT 500)")
			return err
		},
		"Optimize":         db.Optimize,
		"ReclaimFreePages": db.ReclaimFreePages,
	} {
		waiting, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		if err := run(waiting); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s with the writer turn taken: %v", name, err)
		}
		cancel()
	}
}

// ReclaimFreePages returns more free pages than one step frees, and ends on a
// file without incremental auto_vacuum.
func TestReclaimFreePagesInSteps(t *testing.T) {
	ctx := context.Background()
	freePages := func(db *platform.Database) int64 {
		t.Helper()
		var free int64
		if err := db.QueryRowContext(ctx, "PRAGMA freelist_count").Scan(&free); err != nil {
			t.Fatal(err)
		}
		return free
	}
	fill := func(db *platform.Database) {
		t.Helper()
		for _, statement := range []string{
			"CREATE TABLE notes (body TEXT)",
			"INSERT INTO notes WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i < 2999) " +
				"SELECT zeroblob(4000) FROM n",
			"DELETE FROM notes",
		} {
			if _, err := db.ExecContext(ctx, statement); err != nil {
				t.Fatal(err)
			}
		}
	}
	db := openSQLite(t, filepath.Join(t.TempDir(), "t.sqlite"))
	fill(db)
	if free := freePages(db); free < 2500 {
		t.Fatalf("%d free pages before the vacuum, want more than two steps", free)
	}
	if err := db.ReclaimFreePages(ctx); err != nil {
		t.Fatal(err)
	}
	if free := freePages(db); free != 0 {
		t.Fatalf("%d free pages after ReclaimFreePages", free)
	}

	plain := openSQLite(t, filepath.Join(t.TempDir(), "plain.sqlite"))
	for _, statement := range []string{"PRAGMA auto_vacuum = NONE", "VACUUM"} {
		if _, err := plain.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	fill(plain)
	before := freePages(plain)
	if err := plain.ReclaimFreePages(ctx); err != nil {
		t.Fatal(err)
	}
	if free := freePages(plain); before == 0 || free != before {
		t.Fatalf("free pages without auto_vacuum: %d before, %d after", before, free)
	}
}

// Writes stay in the WAL until Checkpoint copies them to the database file.
func TestCheckpointCopiesTheWAL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.sqlite")
	db := openSQLite(t, path)
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, "CREATE TABLE notes (body TEXT)"); err != nil {
		t.Fatal(err)
	}
	size := func() int64 {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return info.Size()
	}
	before := size()
	for range 200 {
		if _, err := db.ExecContext(ctx, "INSERT INTO notes (body) VALUES ($1)", strings.Repeat("x", 4000)); err != nil {
			t.Fatal(err)
		}
	}
	if size() != before {
		t.Fatalf("a commit checkpointed: the file grew from %d to %d bytes", before, size())
	}
	if err := db.Checkpoint(ctx); err != nil {
		t.Fatal(err)
	}
	if size() < before+200*4000 {
		t.Fatalf("after Checkpoint the file has %d bytes, want at least %d", size(), before+200*4000)
	}
}

// A connection keeps the statistics it loaded when it opened, so after
// Optimize the pool must not hand out a connection that opened before it.
func TestOptimizeReachesOpenConnections(t *testing.T) {
	db := openSQLite(t, filepath.Join(t.TempDir(), "t.sqlite"))
	ctx := context.Background()
	for _, statement := range []string{
		"CREATE TABLE spans (source_id BIGINT, trace_id BIGINT, start_us BIGINT)",
		"CREATE INDEX spans_source_start ON spans (source_id, start_us)",
		"CREATE INDEX spans_trace ON spans (trace_id)",
		"INSERT INTO spans WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i < 20000) " +
			"SELECT 1, i / 10, i FROM n",
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	plan := func(conn *sql.Conn) string {
		t.Helper()
		var id, parent, unused int
		var detail string
		err := conn.QueryRowContext(ctx, "EXPLAIN QUERY PLAN SELECT * FROM spans WHERE source_id = 1 AND trace_id = 5 ORDER BY start_us").
			Scan(&id, &parent, &unused, &detail)
		if err != nil {
			t.Fatal(err)
		}
		return detail
	}
	conns := func() []*sql.Conn {
		t.Helper()
		var out []*sql.Conn
		for range 8 {
			conn, err := db.Pool().Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, conn)
		}
		return out
	}
	// Every pooled connection opens and plans without statistics.
	for _, conn := range conns() {
		if got := plan(conn); !strings.Contains(got, "spans_source_start") {
			t.Fatalf("plan without statistics: %s", got)
		}
		conn.Close()
	}
	if err := db.Optimize(ctx); err != nil {
		t.Fatal(err)
	}
	for _, conn := range conns() {
		if got := plan(conn); !strings.Contains(got, "spans_trace") {
			t.Fatalf("a connection planned with old statistics: %s", got)
		}
		conn.Close()
	}
}

func TestSQLiteFilesAreReadableOnlyByTheOwner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data", "t.sqlite")
	database := openSQLite(t, path)
	if _, err := database.ExecContext(context.Background(), "CREATE TABLE t (x BIGINT)"); err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]os.FileMode{
		filepath.Dir(path): 0o700, path: 0o600, path + "-wal": 0o600, path + "-shm": 0o600,
	} {
		info, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s has mode %o, want %o", filepath.Base(file), got, want)
		}
	}
}

func TestSQLiteTightensAnExistingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.sqlite")
	openSQLite(t, path).Close()
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	openSQLite(t, path)
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("got %v %v, want mode 600", info.Mode(), err)
	}
}
