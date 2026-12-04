package server

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// SQLiteOwner holds an exclusive flock on `<database>.lock` until Release.
// SQLite is owned by one Owlee process, so `setup-token` cannot run beside
// the server. Postgres stays unlocked.
type SQLiteOwner struct{ file *os.File }

func (o *SQLiteOwner) Release() {
	if o != nil && o.file != nil {
		o.file.Close()
	}
}

// LockSQLite takes the ownership lock of a SQLite database file.
func LockSQLite(databasePath string) (*SQLiteOwner, error) {
	if parent := filepath.Dir(databasePath); parent != "." && parent != "" {
		if err := os.MkdirAll(parent, 0o755); err != nil {
			return nil, fmt.Errorf("failed to create the database directory %s: %w", parent, err)
		}
	}
	path := lockPath(databasePath)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, fmt.Errorf("failed to open database ownership lock %s: %w", path, err)
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("database is already owned by another Owlee process: %s. On SQLite, stop Owlee before `setup-token rotate` or starting another server", databasePath)
		}
		return nil, fmt.Errorf("failed to lock %s: %w", databasePath, err)
	}
	return &SQLiteOwner{file: file}, nil
}

func lockPath(databasePath string) string {
	base, err := filepath.EvalSymlinks(databasePath)
	if err == nil {
		base, err = filepath.Abs(base)
	}
	if err != nil {
		base = databasePath
		if absolute, absErr := filepath.Abs(databasePath); absErr == nil {
			base = absolute
		}
	}
	return base + ".lock"
}
