package platform

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"modernc.org/sqlite"
)

// Backend is the engine an open Database speaks. Queries are written once and
// run on both. Integer columns are BIGINT, so they scan as int64 on both.
type Backend int

const (
	SQLite Backend = iota
	Postgres
)

func (b Backend) String() string {
	if b == Postgres {
		return "Postgres"
	}
	return "Sqlite"
}

type DatabaseConfig struct {
	Path string
	// Empty selects SQLite at Path.
	PostgresURL    string
	MaxConnections int
}

func SQLiteConfig(path string) DatabaseConfig {
	return DatabaseConfig{Path: path, MaxConnections: 8}
}

func PostgresConfig(postgresURL string) DatabaseConfig {
	return DatabaseConfig{Path: "data/owlee.sqlite", PostgresURL: postgresURL, MaxConnections: 16}
}

// Querier runs SQL with `$1` placeholders. Database and Tx both implement it,
// so a repository function can take either.
type Querier interface {
	Backend() Backend
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type Database struct {
	pool    *sql.DB
	backend Backend
	// writer holds the one SQLite write transaction of this process. Writers
	// queue here instead of in busy_timeout, which fails a write that waits
	// longer than 5 seconds behind others.
	writer chan struct{}
	// statistics counts the SQLite Optimize runs. A connection keeps the
	// statistics it loaded when it opened, so the pool drops connections
	// opened before the last run.
	statistics *atomic.Uint64
}

// The pragmas run on every new SQLite connection, in this order.
// auto_vacuum takes effect only before the first table exists, so new
// databases can return freed pages and older files keep it off.
// busy_timeout comes first: a new connection that meets a held lock must wait, not fail.
// `serve` checkpoints the WAL each second (Checkpoint), so a commit, which
// holds the write lock, seldom does. wal_autocheckpoint still bounds the WAL
// at about 40 MB when nothing else checkpoints, and journal_size_limit
// shrinks the file to 64 MB after a reset.
var sqlitePragmas = []string{
	"PRAGMA busy_timeout = 5000",
	"PRAGMA auto_vacuum = INCREMENTAL",
	"PRAGMA foreign_keys = ON",
	"PRAGMA journal_mode = WAL",
	"PRAGMA synchronous = NORMAL",
	"PRAGMA wal_autocheckpoint = 10000",
	"PRAGMA journal_size_limit = 67108864",
}

const acquireTimeout = 10 * time.Second

func Connect(ctx context.Context, config DatabaseConfig) (*Database, error) {
	if config.PostgresURL != "" {
		parsed, err := pgx.ParseConfig(config.PostgresURL)
		if err != nil {
			return nil, err
		}
		pool := stdlib.OpenDB(*parsed)
		return open(ctx, pool, Postgres, config.MaxConnections, nil)
	}
	if parent := filepath.Dir(config.Path); parent != "." && parent != "" {
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return nil, fmt.Errorf("failed to create the database directory: %w", err)
		}
	}
	if err := ownerOnly(config.Path); err != nil {
		return nil, err
	}
	statistics := new(atomic.Uint64)
	pool := sql.OpenDB(sqliteConnector{path: config.Path, statistics: statistics})
	return open(ctx, pool, SQLite, config.MaxConnections, statistics)
}

func open(ctx context.Context, pool *sql.DB, backend Backend, maxConnections int, statistics *atomic.Uint64) (*Database, error) {
	pool.SetMaxOpenConns(maxConnections)
	pool.SetMaxIdleConns(maxConnections)
	pool.SetConnMaxIdleTime(10 * time.Minute)
	pool.SetConnMaxLifetime(30 * time.Minute)
	ctx, cancel := context.WithTimeout(ctx, acquireTimeout)
	defer cancel()
	if err := pool.PingContext(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return &Database{pool: pool, backend: backend, writer: make(chan struct{}, 1), statistics: statistics}, nil
}

// ownerOnly makes the SQLite file readable by its owner only: it holds
// password hashes and sealed secrets. SQLite gives the -wal and -shm files
// the mode of the database file. A file of another user stays as it is, for
// root running `owlee backup` on the file of the service user.
func ownerOnly(path string) error {
	file, err := os.OpenFile(path, os.O_RDONLY|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("failed to open the database file: %w", err)
	}
	info, err := file.Stat()
	if err == nil && info.Mode().Perm()&0o077 != 0 {
		if err = file.Chmod(info.Mode().Perm() & 0o700); errors.Is(err, os.ErrPermission) {
			err = nil
		}
	}
	file.Close()
	return err
}

type sqliteConnector struct {
	path       string
	statistics *atomic.Uint64
}

func (c sqliteConnector) Driver() driver.Driver { return &sqlite.Driver{} }

func (c sqliteConnector) Connect(ctx context.Context) (driver.Conn, error) {
	// A file: URI keeps a path with `?` or `%` in it from being read as options.
	dsn := (&url.URL{Scheme: "file", Opaque: (&url.URL{Path: c.path}).EscapedPath()}).String()
	conn, err := (&sqlite.Driver{}).Open(dsn)
	if err != nil {
		return nil, err
	}
	full, ok := conn.(sqliteDriverConn)
	if !ok {
		conn.Close()
		return nil, errors.New("the SQLite driver connection lacks a method that the pool needs")
	}
	statistics := c.statistics.Load()
	for _, pragma := range sqlitePragmas {
		if _, err := full.ExecContext(ctx, pragma, nil); err != nil {
			conn.Close()
			return nil, fmt.Errorf("%s: %w", pragma, err)
		}
	}
	return &sqliteConn{sqliteDriverConn: full, statistics: statistics, current: c.statistics}, nil
}

// sqliteDriverConn is the modernc connection as database/sql uses it.
type sqliteDriverConn interface {
	driver.Conn
	driver.ConnBeginTx
	driver.ConnPrepareContext
	driver.ExecerContext
	driver.QueryerContext
	driver.Pinger
	driver.SessionResetter
	driver.Validator
}

// sqliteConn is a SQLite connection that the pool drops after Optimize ran,
// so that the next connection loads the new statistics.
type sqliteConn struct {
	sqliteDriverConn
	statistics uint64
	current    *atomic.Uint64
}

func (c *sqliteConn) ResetSession(ctx context.Context) error {
	if c.statistics != c.current.Load() {
		return driver.ErrBadConn
	}
	return c.sqliteDriverConn.ResetSession(ctx)
}

// Pool is the database/sql pool, for callers that need *sql.Conn or statistics.
func (db *Database) Pool() *sql.DB { return db.pool }

func (db *Database) Backend() Backend { return db.backend }

func (db *Database) Close() error { return db.pool.Close() }

func (db *Database) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return db.pool.ExecContext(ctx, db.backend.typed(query, args), args...)
}

func (db *Database) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return db.pool.QueryContext(ctx, db.backend.typed(query, args), args...)
}

func (db *Database) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return db.pool.QueryRowContext(ctx, db.backend.typed(query, args), args...)
}

// Begin starts a transaction: deferred on SQLite, read committed on Postgres.
func (db *Database) Begin(ctx context.Context) (*Tx, error) {
	return db.begin(ctx, "BEGIN")
}

// BeginImmediate starts a write transaction. SQLite takes BEGIN IMMEDIATE, so
// two setup attempts cannot both pass a "not initialized" check. Postgres uses
// a normal transaction, and callers lock the row.
func (db *Database) BeginImmediate(ctx context.Context) (*Tx, error) {
	if db.backend != SQLite {
		return db.begin(ctx, "BEGIN")
	}
	release, err := db.turn(ctx)
	if err != nil {
		return nil, err
	}
	tx, err := db.begin(ctx, "BEGIN IMMEDIATE")
	if err != nil {
		release()
		return nil, err
	}
	tx.release = release
	return tx, nil
}

// turn waits for Database.writer on SQLite and returns the function that
// gives it back. On Postgres it does not wait.
func (db *Database) turn(ctx context.Context) (func(), error) {
	if db.backend != SQLite {
		return func() {}, nil
	}
	select {
	case db.writer <- struct{}{}:
		return func() { <-db.writer }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Write runs one write statement in its turn on Database.writer. Retention
// uses it: a statement outside the queue makes a queued writer wait in
// busy_timeout, and a loop of them can keep it waiting past 5 seconds.
func (db *Database) Write(ctx context.Context, query string, args ...any) (sql.Result, error) {
	release, err := db.turn(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	return db.ExecContext(ctx, query, args...)
}

// DeleteBatch is the LIMIT of a DeleteBatches query.
const DeleteBatch = 500

// DeleteBatches runs query, a DELETE of at most DeleteBatch rows, until it
// deletes fewer, and returns the number of rows deleted. Each batch takes its
// own turn on Database.writer, so other writers run between batches.
func (db *Database) DeleteBatches(ctx context.Context, query string, args ...any) (uint64, error) {
	var total uint64
	for {
		result, err := db.Write(ctx, query, args...)
		if err != nil {
			return total, err
		}
		deleted, err := result.RowsAffected()
		if err != nil {
			return total, err
		}
		total += uint64(deleted)
		if deleted < DeleteBatch {
			return total, nil
		}
	}
}

func (db *Database) begin(ctx context.Context, statement string) (*Tx, error) {
	conn, err := db.pool.Conn(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := conn.ExecContext(ctx, statement); err != nil {
		conn.Close()
		return nil, err
	}
	return &Tx{conn: conn, backend: db.backend}, nil
}

// Optimize refreshes the SQLite statistics that the query planner uses to
// pick an index. Without them, SQLite takes the index that matches the
// ORDER BY and can read every row of a source to find the spans of one trace.
// It does nothing on Postgres, whose autovacuum keeps its own statistics.
// See https://sqlite.org/lang_analyze.html#autoanalyze.
func (db *Database) Optimize(ctx context.Context) error {
	if db.backend != SQLite {
		return nil
	}
	// 0x10000 checks every table, not only the ones this connection queried.
	// 0x10 limits the rows ANALYZE reads per index, so a large table does not
	// hold the write lock for long.
	if _, err := db.Write(ctx, "PRAGMA optimize = 0x10012"); err != nil {
		return err
	}
	db.statistics.Add(1)
	return nil
}

// Checkpoint copies the committed pages of the SQLite WAL to the database
// file, without waiting for readers or writers. It does nothing on Postgres.
func (db *Database) Checkpoint(ctx context.Context) error {
	if db.backend != SQLite {
		return nil
	}
	rows, err := db.pool.QueryContext(ctx, "PRAGMA wal_checkpoint(PASSIVE)")
	if err != nil {
		return err
	}
	return rows.Close()
}

// vacuumStep is the number of free pages that one turn of ReclaimFreePages returns.
const vacuumStep = 1000

// ReclaimFreePages returns free SQLite pages to the file system, vacuumStep
// pages per turn on Database.writer, so other writers run between steps. It
// does nothing on Postgres and on SQLite files created before incremental auto_vacuum.
func (db *Database) ReclaimFreePages(ctx context.Context) error {
	if db.backend != SQLite {
		return nil
	}
	var free int64
	if err := db.QueryRowContext(ctx, "PRAGMA freelist_count").Scan(&free); err != nil {
		return err
	}
	for free > 0 {
		if err := db.vacuumStep(ctx); err != nil {
			return err
		}
		var left int64
		if err := db.QueryRowContext(ctx, "PRAGMA freelist_count").Scan(&left); err != nil {
			return err
		}
		// A file without incremental auto_vacuum keeps its free pages.
		if left >= free {
			return nil
		}
		free = left
	}
	return nil
}

func (db *Database) vacuumStep(ctx context.Context) error {
	release, err := db.turn(ctx)
	if err != nil {
		return err
	}
	defer release()
	rows, err := db.pool.QueryContext(ctx, fmt.Sprintf("PRAGMA incremental_vacuum(%d)", vacuumStep))
	if err != nil {
		return err
	}
	// The pragma frees one page per row it steps over.
	for rows.Next() {
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	return rows.Close()
}

// Tx is one transaction on one connection. Commit or Rollback returns the
// connection to the pool. `defer tx.Rollback()` is safe after Commit.
type Tx struct {
	conn    *sql.Conn
	backend Backend
	done    bool
	// release ends the hold on Database.writer, for a BeginImmediate on SQLite.
	release func()
}

func (tx *Tx) finish() {
	tx.done = true
	if tx.release != nil {
		tx.release()
		tx.release = nil
	}
}

// Backend lets a function that takes a Querier branch on the engine.
func (tx *Tx) Backend() Backend { return tx.backend }

func (tx *Tx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return tx.conn.ExecContext(ctx, tx.backend.typed(query, args), args...)
}

func (tx *Tx) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return tx.conn.QueryContext(ctx, tx.backend.typed(query, args), args...)
}

func (tx *Tx) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return tx.conn.QueryRowContext(ctx, tx.backend.typed(query, args), args...)
}

func (tx *Tx) Commit() error {
	if tx.done {
		return sql.ErrTxDone
	}
	_, err := tx.conn.ExecContext(context.Background(), "COMMIT")
	if err != nil {
		tx.Rollback()
		return err
	}
	tx.finish()
	return tx.conn.Close()
}

// Rollback does nothing after Commit or an earlier Rollback.
func (tx *Tx) Rollback() error {
	if tx.done {
		return nil
	}
	_, err := tx.conn.ExecContext(context.Background(), "ROLLBACK")
	if err != nil {
		// A connection that may still hold the transaction must not serve another caller.
		tx.conn.Raw(func(any) error { return driver.ErrBadConn })
	}
	tx.conn.Close()
	tx.finish()
	return err
}
