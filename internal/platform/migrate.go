package platform

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"log/slog"
	"sort"
	"strconv"
	"strings"
)

type Migration struct {
	Version int64
	Name    string
	SQL     string
}

// Checksum is the lowercase hex SHA-256 of the file's bytes.
func (m Migration) Checksum() string {
	sum := sha256.Sum256([]byte(m.SQL))
	return hex.EncodeToString(sum[:])
}

type SchemaNewerError struct{ DatabaseVersion, BinaryVersion int64 }

func (e *SchemaNewerError) Error() string {
	return fmt.Sprintf("database schema version %d is newer than this binary (%d)", e.DatabaseVersion, e.BinaryVersion)
}

type UnknownMigrationError struct{ Version int64 }

func (e *UnknownMigrationError) Error() string {
	return fmt.Sprintf("migration %d is not known to this binary", e.Version)
}

type ChecksumError struct {
	Version          int64
	Expected, Actual string
}

func (e *ChecksumError) Error() string {
	return fmt.Sprintf("migration %d checksum mismatch: expected %s, found %s. The database was migrated by different SQL than this binary", e.Version, e.Expected, e.Actual)
}

type MigrationRunner struct {
	appVersion string
	migrations []Migration
}

func NewMigrationRunner(appVersion string, migrations []Migration) *MigrationRunner {
	sorted := append([]Migration(nil), migrations...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Version < sorted[j].Version })
	return &MigrationRunner{appVersion: appVersion, migrations: sorted}
}

// LoadMigrations reads `<version>_<name>.sql` files from the root of files.
// A version is a UTC timestamp (YYYYMMDDHHMMSS).
func LoadMigrations(files fs.FS) ([]Migration, error) {
	entries, err := fs.ReadDir(files, ".")
	if err != nil {
		return nil, err
	}
	var migrations []Migration
	for _, entry := range entries {
		file := entry.Name()
		stem, ok := strings.CutSuffix(file, ".sql")
		if !ok || entry.IsDir() {
			continue
		}
		version, name, ok := strings.Cut(stem, "_")
		if !ok {
			return nil, fmt.Errorf("migration %s: expected `<version>_<name>.sql`", file)
		}
		if name == "" || strings.Trim(name, "abcdefghijklmnopqrstuvwxyz0123456789_") != "" {
			return nil, fmt.Errorf("migration %s: use lowercase letters, digits and `_` in the name", file)
		}
		number, err := strconv.ParseInt(version, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("migration %s: the version must be a number", file)
		}
		if len(version) != 14 || !strings.HasPrefix(version, "20") {
			return nil, fmt.Errorf("migration %s: a migration needs a UTC timestamp version (YYYYMMDDHHMMSS)", file)
		}
		sql, err := fs.ReadFile(files, file)
		if err != nil {
			return nil, err
		}
		migrations = append(migrations, Migration{Version: number, Name: name, SQL: string(sql)})
	}
	return migrations, nil
}

// migrationLock is the Postgres advisory lock key of the migration runner:
// "owlee" in ASCII.
const migrationLock = 0x6f776c6565

// Run applies the pending migrations, each in its own transaction, and
// returns how many it applied. It refuses a database that holds a version this
// binary lacks or a checksum that differs from this binary's SQL. Runners on
// the same database, such as the boots of a rolling deploy, take turns: each
// step holds the migration lock and skips a migration another runner applied.
func (r *MigrationRunner) Run(ctx context.Context, database *Database) (int, error) {
	for i := 1; i < len(r.migrations); i++ {
		if r.migrations[i-1].Version == r.migrations[i].Version {
			return 0, fmt.Errorf("migration version %d appears more than once", r.migrations[i].Version)
		}
	}
	err := locked(ctx, database, func(tx *Tx) error {
		_, err := tx.ExecContext(ctx,
			"CREATE TABLE IF NOT EXISTS schema_migrations ("+
				"version BIGINT PRIMARY KEY,"+
				"name TEXT NOT NULL,"+
				"checksum TEXT NOT NULL,"+
				"applied_at BIGINT NOT NULL,"+
				"app_version TEXT NOT NULL"+
				")")
		return err
	})
	if err != nil {
		return 0, err
	}
	applied, err := r.applied(ctx, database)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, migration := range r.migrations {
		if applied[migration.Version] {
			continue
		}
		ran := false
		err := locked(ctx, database, func(tx *Tx) error {
			var done bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE version = $1)", migration.Version).Scan(&done); err != nil {
				return err
			}
			if done {
				return nil
			}
			ran = true
			return r.apply(ctx, tx, migration)
		})
		if err != nil {
			return count, fmt.Errorf("migration %d (%s) failed: %w", migration.Version, migration.Name, err)
		}
		if ran {
			slog.Info("applied migration", "version", migration.Version, "name", migration.Name, "backend", database.Backend().String())
			count++
		}
	}
	return count, nil
}

// locked runs step in a transaction that holds the migration lock until it
// ends: the write lock on SQLite, an advisory lock on Postgres. A transaction
// lock ends with its connection, so a crashed runner cannot keep it.
func locked(ctx context.Context, database *Database, step func(tx *Tx) error) error {
	tx, err := database.BeginImmediate(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if database.Backend() == Postgres {
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("SELECT pg_advisory_xact_lock(%d)", migrationLock)); err != nil {
			return err
		}
	}
	if err := step(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *MigrationRunner) applied(ctx context.Context, database *Database) (map[int64]bool, error) {
	rows, err := database.QueryContext(ctx, "SELECT version, checksum FROM schema_migrations ORDER BY version")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type record struct {
		version  int64
		checksum string
	}
	var records []record
	for rows.Next() {
		var row record
		if err := rows.Scan(&row.version, &row.checksum); err != nil {
			return nil, err
		}
		records = append(records, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	known := make(map[int64]Migration, len(r.migrations))
	var binaryVersion int64
	for _, migration := range r.migrations {
		known[migration.Version] = migration
		binaryVersion = migration.Version
	}
	if len(records) > 0 {
		if databaseVersion := records[len(records)-1].version; databaseVersion > binaryVersion {
			return nil, &SchemaNewerError{DatabaseVersion: databaseVersion, BinaryVersion: binaryVersion}
		}
	}
	applied := make(map[int64]bool, len(records))
	for _, row := range records {
		migration, ok := known[row.version]
		if !ok {
			return nil, &UnknownMigrationError{Version: row.version}
		}
		if expected := migration.Checksum(); row.checksum != expected {
			return nil, &ChecksumError{Version: row.version, Expected: expected, Actual: row.checksum}
		}
		applied[row.version] = true
	}
	return applied, nil
}

func (r *MigrationRunner) apply(ctx context.Context, tx *Tx, migration Migration) error {
	for _, statement := range Statements(migration.SQL, tx.Backend()) {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx,
		"INSERT INTO schema_migrations (version, name, checksum, applied_at, app_version) "+
			"VALUES ($1, $2, $3, $4, $5)",
		migration.Version, migration.Name, migration.Checksum(), Now().Millis(), r.appVersion)
	return err
}

// Statements splits a migration into the statements that backend runs.
// Owlee migrations keep semicolons at the end of statements only, and use `--`
// for full-line comments. A `-- only: sqlite` or `-- only: postgres` line
// keeps the next statement to that engine, for SQL that the two engines write
// differently, such as triggers. A trigger body keeps its inner semicolons
// inside a line.
func Statements(sql string, backend Backend) []string {
	var statements []string
	var current strings.Builder
	skip := false
	push := func() {
		statement := strings.TrimSpace(strings.TrimRight(strings.TrimSpace(current.String()), ";"))
		if statement != "" && !skip {
			statements = append(statements, statement)
		}
		current.Reset()
		skip = false
	}
	engine := strings.ToLower(backend.String())
	for line := range strings.Lines(sql) {
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		trimmed := strings.TrimSpace(line)
		if only, ok := strings.CutPrefix(trimmed, "-- only:"); ok {
			skip = strings.TrimSpace(only) != engine
			continue
		}
		if strings.HasPrefix(trimmed, "--") {
			continue
		}
		current.WriteString(line)
		current.WriteByte('\n')
		if strings.HasSuffix(trimmed, ";") {
			push()
		}
	}
	push()
	return statements
}
