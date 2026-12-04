package platform_test

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/migrations"
)

func goRunner(t *testing.T) *platform.MigrationRunner {
	t.Helper()
	catalog, err := platform.LoadMigrations(migrations.Files)
	if err != nil {
		t.Fatal(err)
	}
	return platform.NewMigrationRunner(platform.Version, catalog)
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
