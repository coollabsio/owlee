package platform_test

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/coollabsio/owlee/apps/server/migrations"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/platform/secretbox"
)

// These tests read a database that the Rust binary wrote. They skip when the
// binary is missing. Build it with `cargo build --release -p owlee-server`, or
// point OWLEE_RUST_BIN at one.

type rustFixture struct {
	databasePath string
	sessionToken string
}

var (
	fixtureOnce sync.Once
	fixture     rustFixture
	fixtureErr  error
	fixtureDir  string
)

func TestMain(m *testing.M) {
	code := m.Run()
	if fixtureDir != "" {
		os.RemoveAll(fixtureDir)
	}
	os.Exit(code)
}

func rustBinary(t *testing.T) string {
	t.Helper()
	path := os.Getenv("OWLEE_RUST_BIN")
	if path == "" {
		path = filepath.Join("..", "..", "target", "release", "owlee")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(absolute); err != nil {
		t.Skipf("no Rust binary at %s", absolute)
	}
	return absolute
}

func runRust(binary string, extraEnv []string, args ...string) error {
	command := exec.Command(binary, args...)
	command.Env = append([]string{"OWLEE_ENV=development", "PATH=" + os.Getenv("PATH")}, extraEnv...)
	output, err := command.CombinedOutput()
	if err != nil {
		return fmt.Errorf("owlee %s: %w\n%s", strings.Join(args, " "), err, output)
	}
	return nil
}

// seededByRust has the Rust binary migrate and seed a SQLite file, then signs
// in through the Rust server, so the file holds a real session row.
func seededByRust(t *testing.T) rustFixture {
	t.Helper()
	binary := rustBinary(t)
	fixtureOnce.Do(func() {
		fixtureDir, fixtureErr = os.MkdirTemp("", "owlee-compat-")
		if fixtureErr != nil {
			return
		}
		fixture.databasePath = filepath.Join(fixtureDir, "rust.sqlite")
		if fixtureErr = runRust(binary, nil, "seed", "--database", fixture.databasePath); fixtureErr != nil {
			return
		}
		fixture.sessionToken, fixtureErr = loginThroughRust(binary, fixture.databasePath)
	})
	if fixtureErr != nil {
		t.Fatal(fixtureErr)
	}
	return fixture
}

func loginThroughRust(binary, databasePath string) (string, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	address := listener.Addr().String()
	listener.Close()
	server := exec.Command(binary, "serve", "--listen", address, "--database", databasePath)
	server.Env = []string{"OWLEE_ENV=development", "OWLEE_CONNECTIVITY_TARGETS=off", "PATH=" + os.Getenv("PATH")}
	if err := server.Start(); err != nil {
		return "", err
	}
	defer func() {
		server.Process.Signal(syscall.SIGTERM)
		server.Wait()
	}()
	deadline := time.Now().Add(20 * time.Second)
	for {
		response, err := http.Get("http://" + address + "/api/health")
		if err == nil {
			response.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("the Rust server did not start: %w", err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	response, err := http.Post("http://"+address+"/api/auth/login", "application/json",
		strings.NewReader(`{"email":"test@example.com","password":"password"}`))
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	for _, cookie := range response.Cookies() {
		if cookie.Name == "owlee_session" {
			return cookie.Value, nil
		}
	}
	return "", fmt.Errorf("login returned %d without an owlee_session cookie: %s", response.StatusCode, body)
}

func goRunner(t *testing.T) *platform.MigrationRunner {
	t.Helper()
	catalog, err := platform.LoadMigrations(migrations.Files)
	if err != nil {
		t.Fatal(err)
	}
	return platform.NewMigrationRunner(platform.Version, catalog)
}

func openSQLite(t *testing.T, path string) *platform.Database {
	t.Helper()
	database, err := platform.Connect(context.Background(), platform.SQLiteConfig(path))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	return database
}

func TestGoAppliesNothingToASQLiteFileRustMigrated(t *testing.T) {
	database := openSQLite(t, seededByRust(t).databasePath)
	applied, err := goRunner(t).Run(context.Background(), database)
	if err != nil {
		t.Fatalf("the Go runner refused a database the Rust binary migrated: %v", err)
	}
	if applied != 0 {
		t.Fatalf("applied %d migrations, want 0", applied)
	}
}

func TestRustAppliesNothingToASQLiteFileGoMigrated(t *testing.T) {
	binary := rustBinary(t)
	path := filepath.Join(t.TempDir(), "go.sqlite")
	database := openSQLite(t, path)
	applied, err := goRunner(t).Run(context.Background(), database)
	if err != nil {
		t.Fatal(err)
	}
	entries, _ := migrations.Files.ReadDir(".")
	files := 0
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".sql") {
			files++
		}
	}
	if applied != files {
		t.Fatalf("applied %d migrations, want %d", applied, files)
	}
	var before int
	if err := database.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM schema_migrations").Scan(&before); err != nil {
		t.Fatal(err)
	}
	database.Close()
	if err := runRust(binary, nil, "migrate", "--database", path); err != nil {
		t.Fatalf("the Rust binary refused a database the Go runner migrated: %v", err)
	}
	reopened := openSQLite(t, path)
	var after int
	if err := reopened.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM schema_migrations").Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Fatalf("the Rust binary applied %d more migrations", after-before)
	}
}

func TestSchemaFromGoEqualsSchemaFromRust(t *testing.T) {
	rust := openSQLite(t, seededByRust(t).databasePath)
	path := filepath.Join(t.TempDir(), "go.sqlite")
	golang := openSQLite(t, path)
	if _, err := goRunner(t).Run(context.Background(), golang); err != nil {
		t.Fatal(err)
	}
	schema := func(database *platform.Database) string {
		rows, err := database.QueryContext(context.Background(),
			"SELECT type, name, COALESCE(sql, '') FROM sqlite_master WHERE name NOT LIKE 'sqlite_%' ORDER BY type, name")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out strings.Builder
		for rows.Next() {
			var kind, name, sql string
			if err := rows.Scan(&kind, &name, &sql); err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(&out, "%s %s\n%s\n", kind, name, sql)
		}
		return out.String()
	}
	want, got := schema(rust), schema(golang)
	if want == "" {
		t.Fatal("the Rust database has no schema")
	}
	if got != want {
		t.Fatalf("schemas differ\n--- rust\n%s\n--- go\n%s", want, got)
	}
	for _, pragma := range []struct {
		name string
		want string
	}{{"auto_vacuum", "2"}, {"journal_mode", "wal"}, {"foreign_keys", "1"}, {"busy_timeout", "5000"}, {"synchronous", "1"}} {
		var value string
		if err := golang.QueryRowContext(context.Background(), "PRAGMA "+pragma.name).Scan(&value); err != nil {
			t.Fatal(err)
		}
		if value != pragma.want {
			t.Errorf("PRAGMA %s = %s, want %s", pragma.name, value, pragma.want)
		}
	}
}

func TestChecksumsEqualTheRowsRustWrote(t *testing.T) {
	database := openSQLite(t, seededByRust(t).databasePath)
	catalog, err := platform.LoadMigrations(migrations.Files)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := database.QueryContext(context.Background(), "SELECT version, name, checksum, app_version FROM schema_migrations ORDER BY version")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	index := 0
	for rows.Next() {
		var version int64
		var name, checksum, appVersion string
		if err := rows.Scan(&version, &name, &checksum, &appVersion); err != nil {
			t.Fatal(err)
		}
		if index >= len(catalog) {
			t.Fatalf("the Rust database has migration %d, which Go lacks", version)
		}
		migration := catalog[index]
		if migration.Version != version || migration.Name != name || migration.Checksum() != checksum {
			t.Errorf("row %d: rust (%d, %s, %s), go (%d, %s, %s)", index, version, name, checksum, migration.Version, migration.Name, migration.Checksum())
		}
		if appVersion != platform.Version {
			t.Errorf("app_version %q, want %q", appVersion, platform.Version)
		}
		index++
	}
	if index != len(catalog) {
		t.Fatalf("the Rust database has %d migrations, Go has %d", index, len(catalog))
	}
}

func TestRefusesAChangedChecksumAndANewerSchema(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "t.sqlite")
	database := openSQLite(t, path)
	runner := goRunner(t)
	if _, err := runner.Run(ctx, database); err != nil {
		t.Fatal(err)
	}
	var first int64
	var original string
	if err := database.QueryRowContext(ctx, "SELECT version, checksum FROM schema_migrations ORDER BY version LIMIT 1").Scan(&first, &original); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(ctx, "UPDATE schema_migrations SET checksum = $1 WHERE version = $2", "00", first); err != nil {
		t.Fatal(err)
	}
	_, err := runner.Run(ctx, database)
	want := fmt.Sprintf("migration %d checksum mismatch: expected %s, found 00. The database was migrated by different SQL than this binary", first, original)
	if err == nil || err.Error() != want {
		t.Fatalf("got %v\nwant %s", err, want)
	}
	if _, err := database.ExecContext(ctx, "UPDATE schema_migrations SET checksum = $1 WHERE version = $2", original, first); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(ctx, "INSERT INTO schema_migrations (version, name, checksum, applied_at, app_version) VALUES ($1, $2, $3, $4, $5)",
		int64(29990101000000), "future", "ab", int64(1), "9.9.9"); err != nil {
		t.Fatal(err)
	}
	_, err = runner.Run(ctx, database)
	if err == nil || !strings.HasPrefix(err.Error(), "database schema version 29990101000000 is newer than this binary (") {
		t.Fatalf("got %v", err)
	}
}

func TestVerifiesAnArgon2HashRustMade(t *testing.T) {
	database := openSQLite(t, seededByRust(t).databasePath)
	var hash string
	if err := database.QueryRowContext(context.Background(), "SELECT password_hash FROM users WHERE normalized_email = $1", "test@example.com").Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Fatalf("unexpected hash format: %s", hash)
	}
	passwords, err := platform.NewPasswordService(19456)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := passwords.Verify("password", hash); err != nil || !ok {
		t.Fatalf("Verify(password) = %v, %v, want true", ok, err)
	}
	if ok, err := passwords.Verify("passwore", hash); err != nil || ok {
		t.Fatalf("Verify(wrong) = %v, %v, want false", ok, err)
	}
	// Go prints the same parameter string and lengths as the hash Rust wrote.
	own, err := passwords.Hash("password")
	if err != nil {
		t.Fatal(err)
	}
	rustFields, goFields := strings.Split(hash, "$"), strings.Split(own, "$")
	if len(goFields) != len(rustFields) || strings.Join(goFields[:4], "$") != strings.Join(rustFields[:4], "$") ||
		len(goFields[4]) != len(rustFields[4]) || len(goFields[5]) != len(rustFields[5]) {
		t.Fatalf("Go hash %s does not have the shape of the Rust hash %s", own, hash)
	}
}

func TestHashTokenFindsTheSessionRustStored(t *testing.T) {
	seeded := seededByRust(t)
	database := openSQLite(t, seeded.databasePath)
	if len(seeded.sessionToken) != 43 || len(platform.GenerateToken()) != 43 {
		t.Fatalf("session token %q is not 43 characters", seeded.sessionToken)
	}
	var count int
	err := database.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM sessions WHERE token_hash = $1", platform.HashToken(seeded.sessionToken)).Scan(&count)
	if err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("found %d sessions for the hash of the cookie the Rust server set, want 1", count)
	}
}

func TestOpensAChannelConfigRustSealed(t *testing.T) {
	database := openSQLite(t, seededByRust(t).databasePath)
	var id, stored string
	err := database.QueryRowContext(context.Background(), "SELECT id, config_json FROM notifications LIMIT 1").Scan(&id, &stored)
	if err == sql.ErrNoRows {
		t.Fatal("the Rust seed made no notification channel")
	}
	if err != nil {
		t.Fatal(err)
	}
	aad := []byte("notifications.config_json:" + id)
	plaintext, ok := secretbox.Open(platform.DevelopmentAppKey, aad, stored)
	if !ok {
		t.Fatalf("could not open %q", stored)
	}
	if plaintext != `{"to":"test@example.com"}` {
		t.Fatalf("opened %q", plaintext)
	}
	if _, ok := secretbox.Open(platform.DevelopmentAppKey, []byte("notifications.config_json:other"), stored); ok {
		t.Fatal("opened with other associated data")
	}
	var otherKey platform.AppKey
	if _, ok := secretbox.Open(otherKey, aad, stored); ok {
		t.Fatal("opened with another key")
	}
	resealed := secretbox.Seal(platform.DevelopmentAppKey, aad, plaintext)
	if len(resealed) != len(stored) || !strings.HasPrefix(resealed, "v1:") {
		t.Fatalf("Go sealed %q, Rust sealed %q", resealed, stored)
	}
}

func TestIDsAndTimestampsUseTheStoredFormats(t *testing.T) {
	database := openSQLite(t, seededByRust(t).databasePath)
	var id platform.ID
	var created platform.TimestampMillis
	if err := database.QueryRowContext(context.Background(), "SELECT id, created_at FROM users LIMIT 1").Scan(&id, &created); err != nil {
		t.Fatalf("an id Rust wrote does not parse as a canonical UUIDv7: %v", err)
	}
	if len(id.String()) != 36 || platform.NewID().String()[14] != '7' {
		t.Fatal("NewID is not a UUIDv7")
	}
	encoded, err := platform.FromMillis(1_764_072_000_123).MarshalJSON()
	if err != nil || string(encoded) != `"2025-11-25T12:00:00.123Z"` {
		t.Fatalf("got %s, %v", encoded, err)
	}
	if _, err := platform.ParseID(strings.ToUpper(id.String())); err != platform.ErrIDNotCanonical {
		t.Fatalf("uppercase id: %v", err)
	}
	if _, err := platform.ParseID("6ba7b810-9dad-41d1-80b4-00c04fd430c8"); err != platform.ErrIDNotVersion7 {
		t.Fatalf("v4 id: %v", err)
	}
}

func TestPostgresMigratedByRustNeedsNothingFromGo(t *testing.T) {
	postgresURL := os.Getenv("OWLEE_TEST_POSTGRES_URL")
	if !strings.HasPrefix(postgresURL, "postgres") {
		t.Skip("OWLEE_TEST_POSTGRES_URL is not set")
	}
	binary := rustBinary(t)
	ctx := context.Background()
	// A database of its own: the schema is dropped below, while other
	// packages test against the shared one.
	postgresURL = privatePostgres(t, postgresURL)
	database, err := platform.Connect(ctx, platform.PostgresConfig(postgresURL))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := runRust(binary, []string{"OWLEE_DATABASE_URL=" + postgresURL}, "migrate"); err != nil {
		t.Fatal(err)
	}
	applied, err := goRunner(t).Run(ctx, database)
	if err != nil {
		t.Fatalf("the Go runner refused a Postgres database the Rust binary migrated: %v", err)
	}
	if applied != 0 {
		t.Fatalf("applied %d migrations, want 0", applied)
	}
	// The other direction: Go migrates an empty schema, then Rust adds nothing.
	if _, err := database.ExecContext(ctx, "DROP SCHEMA public CASCADE"); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(ctx, "CREATE SCHEMA public"); err != nil {
		t.Fatal(err)
	}
	if _, err := goRunner(t).Run(ctx, database); err != nil {
		t.Fatal(err)
	}
	var before, after int
	if err := database.QueryRowContext(ctx, "SELECT COUNT(*) FROM schema_migrations").Scan(&before); err != nil {
		t.Fatal(err)
	}
	if err := runRust(binary, []string{"OWLEE_DATABASE_URL=" + postgresURL}, "migrate"); err != nil {
		t.Fatalf("the Rust binary refused a Postgres database the Go runner migrated: %v", err)
	}
	if err := database.QueryRowContext(ctx, "SELECT COUNT(*) FROM schema_migrations").Scan(&after); err != nil {
		t.Fatal(err)
	}
	if before == 0 || after != before {
		t.Fatalf("schema_migrations had %d rows after Go and %d after Rust", before, after)
	}
}

// privatePostgres creates an empty database next to the one of base, drops it
// when the test ends, and returns its URL.
func privatePostgres(t *testing.T, base string) string {
	t.Helper()
	ctx := context.Background()
	admin, err := platform.Connect(ctx, platform.PostgresConfig(base))
	if err != nil {
		t.Fatal(err)
	}
	name := "owlee_compat_" + strings.ReplaceAll(platform.NewID().String(), "-", "")
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		admin.ExecContext(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		admin.Close()
	})
	parsed, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	parsed.Path = "/" + name
	return parsed.String()
}
