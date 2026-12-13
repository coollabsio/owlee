package platform_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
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

// freshEngines is an empty SQLite file, plus an empty schema of the Postgres
// database when OWLEE_TEST_POSTGRES_URL is set.
func freshEngines(t *testing.T) map[string]*platform.Database {
	t.Helper()
	out := map[string]*platform.Database{}
	for name, open := range freshOpeners(t) {
		out[name] = open()
	}
	return out
}

// freshOpeners opens new connection pools on the databases of freshEngines,
// as separate Owlee processes would.
func freshOpeners(t *testing.T) map[string]func() *platform.Database {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "t.sqlite")
	out := map[string]func() *platform.Database{"sqlite": func() *platform.Database { return openSQLite(t, path) }}
	postgresURL := os.Getenv("OWLEE_TEST_POSTGRES_URL")
	if !strings.HasPrefix(postgresURL, "postgres") {
		return out
	}
	shared, err := platform.Connect(ctx, platform.PostgresConfig(postgresURL))
	if err != nil {
		t.Fatal(err)
	}
	schema := "migrate_" + strings.ReplaceAll(platform.NewID().String(), "-", "")
	if _, err := shared.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		shared.ExecContext(ctx, "DROP SCHEMA "+schema+" CASCADE")
		shared.Close()
	})
	separator := "?"
	if strings.Contains(postgresURL, "?") {
		separator = "&"
	}
	out["postgres"] = func() *platform.Database {
		database, err := platform.Connect(ctx, platform.PostgresConfig(postgresURL+separator+"search_path="+schema))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { database.Close() })
		return database
	}
	return out
}

// Parallel boots of a rolling deploy migrate the same empty database at once.
// Each must succeed, and each migration must be applied once.
func TestConcurrentRunsApplyEachMigrationOnce(t *testing.T) {
	ctx := context.Background()
	catalog, err := platform.LoadMigrations(migrations.Files)
	if err != nil {
		t.Fatal(err)
	}
	for name, open := range freshOpeners(t) {
		t.Run(name, func(t *testing.T) {
			const runners = 4
			databases := make([]*platform.Database, runners)
			for i := range databases {
				databases[i] = open()
			}
			counts := make([]int, runners)
			errs := make([]error, runners)
			var wg sync.WaitGroup
			for i, database := range databases {
				wg.Go(func() {
					counts[i], errs[i] = platform.NewMigrationRunner(platform.Version, catalog).Run(ctx, database)
				})
			}
			wg.Wait()
			total := 0
			for i, err := range errs {
				if err != nil {
					t.Errorf("runner %d: %v", i, err)
				}
				total += counts[i]
			}
			if total != len(catalog) {
				t.Errorf("the runners applied %d migrations, want %d", total, len(catalog))
			}
			var rows, versions int
			if err := databases[0].QueryRowContext(ctx, "SELECT COUNT(*), COUNT(DISTINCT version) FROM schema_migrations").Scan(&rows, &versions); err != nil {
				t.Fatal(err)
			}
			if rows != len(catalog) || versions != len(catalog) {
				t.Errorf("schema_migrations holds %d rows of %d versions, want %d", rows, versions, len(catalog))
			}
		})
	}
}

// The daily value tables of a database from before the visitors column hold
// counts only. The migration must give each row the visitors that the raw
// events of its day have, and leave the days without raw events at 0.
func TestBackfillsTheVisitorsOfDailyValues(t *testing.T) {
	ctx := context.Background()
	catalog, err := platform.LoadMigrations(migrations.Files)
	if err != nil {
		t.Fatal(err)
	}
	var before []platform.Migration
	for _, migration := range catalog {
		if migration.Name == "analytics_dimension_visitors" {
			break
		}
		before = append(before, migration)
	}
	if len(before) == len(catalog) {
		t.Fatal("the migration is not in the catalog")
	}
	const day = int64(1_764_547_200)
	for name, database := range freshEngines(t) {
		t.Run(name, func(t *testing.T) {
			if _, err := platform.NewMigrationRunner(platform.Version, before).Run(ctx, database); err != nil {
				t.Fatal(err)
			}
			exec := func(query string, args ...any) {
				t.Helper()
				if _, err := database.ExecContext(ctx, query, args...); err != nil {
					t.Fatal(err)
				}
			}
			exec("INSERT INTO workspaces (id, name, created_at, updated_at) VALUES ('w', 'W', 1, 1)")
			exec("INSERT INTO projects (id, workspace_id, name, color, created_at, updated_at) VALUES ('p', 'w', 'P', '#000000', 1, 1)")
			exec("INSERT INTO insight_sites (id, project_id, public_id, name, domain, public_slug, public_sections, created_at) " +
				"VALUES ('s', 'p', 'pub', 'S', 's.test', 'site', '', 1)")
			exec("INSERT INTO insight_link_hosts (id, workspace_id, hostname, created_at) VALUES ('h', 'w', 'go.s.test', 1)")
			exec("INSERT INTO insight_links (id, project_id, host_id, slug, destination, public_slug, public_sections, created_at) " +
				"VALUES ('l', 'p', 'h', 'launch', 'https://example.org', 'link', '', 1)")
			// As ingest wrote them before the migration: an event row, and a count
			// for each value of the event's day.
			events := 0
			store := func(owner, table, eventType string, at int64, session string, values map[string]string) {
				t.Helper()
				events++
				exec("INSERT INTO insight_events (id, "+owner+", timestamp, event_type, session_id, pathname, referrer_domain, country, browser, os, device) "+
					"VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)",
					fmt.Sprint("e", events), owner[:1], at, eventType, session,
					nullable(values["path"]), nullable(values["referrer"]), nullable(values["country"]),
					nullable(values["browser"]), nullable(values["os"]), nullable(values["device"]))
				if eventType != "pageview" && eventType != "click" {
					return
				}
				for dimension, value := range values {
					exec("INSERT INTO "+table+" ("+owner+", day, dimension, value, count) VALUES ($1, $2, $3, $4, 1) "+
						"ON CONFLICT ("+owner+", day, dimension, value) DO UPDATE SET count = "+table+".count + 1",
						owner[:1], at-at%86_400, dimension, value)
				}
			}
			pageview := func(at int64, session, path, referrer, country, browser string) {
				values := map[string]string{"path": path, "country": country, "browser": browser, "os": "macOS", "device": "desktop"}
				if referrer != "" {
					values["referrer"] = referrer
				}
				store("site_id", "insight_dimension_daily", "pageview", at, session, values)
			}
			pageview(day+10, "ann", "/", "github.com", "HU", "Chrome")
			pageview(day+20, "ann", "/", "", "HU", "Chrome")
			pageview(day+30, "ann", "/docs", "", "HU", "Chrome")
			pageview(day+40, "bob", "/", "github.com", "DE", "Firefox")
			pageview(day+86_399, "cid", "/docs", "", "DE", "Firefox")
			pageview(day+86_400, "ann", "/", "", "HU", "Chrome")
			// Not a pageview: it has a path, and no place in the daily values.
			store("site_id", "insight_dimension_daily", "signup", day+50, "dan", map[string]string{"path": "/", "country": "US"})
			click := func(at int64, session, referrer, country string) {
				store("link_id", "insight_link_dimension_daily", "click", at, session,
					map[string]string{"referrer": referrer, "country": country, "browser": "Safari", "os": "iOS", "device": "mobile"})
			}
			click(day+10, "eve", "x.com", "US")
			click(day+20, "eve", "x.com", "US")
			click(day+30, "fay", "x.com", "HU")
			click(day+86_400, "eve", "reddit.com", "US")
			// A day whose raw events are pruned, and the values past the daily cap.
			exec("INSERT INTO insight_dimension_daily (site_id, day, dimension, value, count) VALUES ('s', $1, 'path', '/', 9)", day-90*86_400)
			exec("INSERT INTO insight_dimension_daily (site_id, day, dimension, value, count) VALUES ('s', $1, 'path', '(other)', 4)", day)
			exec("INSERT INTO insight_link_dimension_daily (link_id, day, dimension, value, count) VALUES ('l', $1, 'referrer', '(other)', 4)", day)

			if _, err := platform.NewMigrationRunner(platform.Version, catalog).Run(ctx, database); err != nil {
				t.Fatal(err)
			}
			stored := func(table string) string {
				t.Helper()
				rows, err := database.QueryContext(ctx,
					"SELECT (day - $1) / 86400, dimension, value, count, visitors FROM "+table, day)
				if err != nil {
					t.Fatal(err)
				}
				defer rows.Close()
				var out []string
				for rows.Next() {
					var offset, count, visitors int64
					var dimension, value string
					if err := rows.Scan(&offset, &dimension, &value, &count, &visitors); err != nil {
						t.Fatal(err)
					}
					out = append(out, fmt.Sprintf("day %d %s %s: %d events, %d visitors", offset, dimension, value, count, visitors))
				}
				if err := rows.Err(); err != nil {
					t.Fatal(err)
				}
				// Sorted here: the engines order text differently.
				slices.Sort(out)
				return strings.Join(out, "\n")
			}
			wantSite := strings.Join([]string{
				"day -90 path /: 9 events, 0 visitors",
				"day 0 browser Chrome: 3 events, 1 visitors",
				"day 0 browser Firefox: 2 events, 2 visitors",
				"day 0 country DE: 2 events, 2 visitors",
				"day 0 country HU: 3 events, 1 visitors",
				"day 0 device desktop: 5 events, 3 visitors",
				"day 0 os macOS: 5 events, 3 visitors",
				"day 0 path (other): 4 events, 0 visitors",
				"day 0 path /: 3 events, 2 visitors",
				"day 0 path /docs: 2 events, 2 visitors",
				"day 0 referrer github.com: 2 events, 2 visitors",
				"day 1 browser Chrome: 1 events, 1 visitors",
				"day 1 country HU: 1 events, 1 visitors",
				"day 1 device desktop: 1 events, 1 visitors",
				"day 1 os macOS: 1 events, 1 visitors",
				"day 1 path /: 1 events, 1 visitors",
			}, "\n")
			if got := stored("insight_dimension_daily"); got != wantSite {
				t.Fatalf("site values:\n%s\nwant:\n%s", got, wantSite)
			}
			wantLink := strings.Join([]string{
				"day 0 browser Safari: 3 events, 2 visitors",
				"day 0 country HU: 1 events, 1 visitors",
				"day 0 country US: 2 events, 1 visitors",
				"day 0 device mobile: 3 events, 2 visitors",
				"day 0 os iOS: 3 events, 2 visitors",
				"day 0 referrer (other): 4 events, 0 visitors",
				"day 0 referrer x.com: 3 events, 2 visitors",
				"day 1 browser Safari: 1 events, 1 visitors",
				"day 1 country US: 1 events, 1 visitors",
				"day 1 device mobile: 1 events, 1 visitors",
				"day 1 os iOS: 1 events, 1 visitors",
				"day 1 referrer reddit.com: 1 events, 1 visitors",
			}, "\n")
			if got := stored("insight_link_dimension_daily"); got != wantLink {
				t.Fatalf("link values:\n%s\nwant:\n%s", got, wantLink)
			}
		})
	}
}

func nullable(value string) any {
	if value == "" {
		return nil
	}
	return value
}
