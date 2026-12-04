package backup

import (
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"

	_ "modernc.org/sqlite"
)

func TestBacksUpADatabaseThatIsInUse(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	if s.Postgres() {
		t.Skip("owlee backup copies SQLite only")
	}
	editor := s.Editor()
	copyPath := filepath.Join(t.TempDir(), "backup.sqlite")

	// hook: cli the server keeps running; backup must read the live database
	first := s.CLI("", "backup", "--database", s.DBPath, copyPath)
	if first.Code != 0 {
		t.Fatalf("backup exited %d\nstdout: %s\nstderr: %s", first.Code, first.Stdout, first.Stderr)
	}
	info, err := os.Stat(copyPath)
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("backed up %s to %s (%.1f KiB)", s.DBPath, copyPath, float64(info.Size())/1024)
	if !hasLine(first.Stdout, want) {
		t.Fatalf("stdout = %q, want the line %q", first.Stdout, want)
	}

	backup, err := sql.Open("sqlite", "file:"+copyPath+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer backup.Close()
	var email string
	if err := backup.QueryRow("SELECT email FROM users WHERE id = $1", editor.UserID).Scan(&email); err != nil {
		t.Fatalf("the copy lacks the editor written through the running server: %v", err)
	}
	if email != editor.Email {
		t.Fatalf("copy email = %q, want %q", email, editor.Email)
	}
	// hook: sql the copy must hold every row of every table in the live database
	live := s.DB()
	if got, want := snapshot(t, backup), snapshot(t, live); got != want {
		t.Fatalf("the copy differs from the live database\ncopy: %s\nlive: %s", got, want)
	}
	editor.Get("/api/auth/me").Expect(200).Eq("email", editor.Email)

	again := s.CLI("", "backup", "--database", s.DBPath, copyPath)
	if again.Code == 0 {
		t.Fatalf("a second backup to the same file succeeded: %s", again.Stdout)
	}
	if wantErr := copyPath + " already exists; choose a new file"; !strings.Contains(again.Stderr, wantErr) {
		t.Fatalf("stderr = %q, want it to contain %q", again.Stderr, wantErr)
	}
}

// hasLine ignores log lines the server's logger also writes to stdout.
func hasLine(out, want string) bool {
	for _, line := range strings.Split(out, "\n") {
		if line == want {
			return true
		}
	}
	return false
}

// snapshot lists every table with its row count and the users table in full.
func snapshot(t *testing.T, db *sql.DB) string {
	t.Helper()
	rows, err := db.Query("SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name")
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, name)
	}
	rows.Close()
	var out strings.Builder
	for _, table := range tables {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM "` + table + `"`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&out, "%s=%d ", table, n)
	}
	users, err := db.Query("SELECT id, email, password_hash FROM users ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	defer users.Close()
	for users.Next() {
		var id, email, hash string
		if err := users.Scan(&id, &email, &hash); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&out, "[%s %s %s]", id, email, hash)
	}
	if len(tables) < 10 {
		t.Fatalf("only %d tables: %s", len(tables), out.String())
	}
	return out.String()
}

func TestPostgresPointsToPgDump(t *testing.T) {
	t.Parallel()
	target := filepath.Join(t.TempDir(), "never-written.sqlite")
	cmd := exec.Command(harness.Bin(t), "backup", target)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + t.TempDir(),
		"OWLEE_ENV=development",
		"OWLEE_DATABASE_URL=postgres://owlee@localhost/owlee",
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	err := cmd.Run()
	if _, ok := err.(*exec.ExitError); !ok {
		t.Fatalf("backup on Postgres did not fail: %v", err)
	}
	want := "owlee backup copies SQLite only. For Postgres, use pg_dump, for example " +
		"`pg_dump --format=custom --file=owlee.dump \"$OWLEE_DATABASE_URL\"`"
	if !strings.Contains(stderr.String(), want) {
		t.Fatalf("stderr = %q, want it to contain %q", stderr.String(), want)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("%s was written: %v", target, err)
	}
}
