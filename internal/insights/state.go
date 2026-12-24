package insights

import (
	"context"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/oschwald/maxminddb-golang/v2"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// salt is the visitor-hash salt for one UTC month. Older salts are deleted
// once a newer month is in use, so last month's visitor ids can no longer be
// recomputed from an address and user agent.
type salt struct {
	mu     sync.Mutex
	month  string
	cached string
}

func saltOf(a *app.App) *salt {
	return app.State(a, func(*app.App) *salt { return &salt{} })
}

func (s *salt) forTime(ctx context.Context, db *platform.Database, unix int64) (string, error) {
	month := time.Unix(unix, 0).UTC().Format("salt:2006-01")
	s.mu.Lock()
	if s.month == month {
		value := s.cached
		s.mu.Unlock()
		return value, nil
	}
	s.mu.Unlock()
	if _, err := db.ExecContext(ctx,
		"INSERT INTO insight_settings (key, value) VALUES ($1, $2) ON CONFLICT (key) DO NOTHING",
		month, platform.GenerateToken()); err != nil {
		return "", err
	}
	var value string
	if err := db.QueryRowContext(ctx, "SELECT value FROM insight_settings WHERE key = $1", month).Scan(&value); err != nil {
		return "", err
	}
	// Only older months, so an instance with a slow clock cannot delete the current salt.
	if _, err := db.ExecContext(ctx,
		"DELETE FROM insight_settings WHERE key = 'secret' OR (key LIKE 'salt:%' AND key < $1)", month); err != nil {
		return "", err
	}
	s.mu.Lock()
	s.month, s.cached = month, value
	s.mu.Unlock()
	return value, nil
}

// geo is the optional GeoIP reader of OWLEE_GEOIP_PATH.
type geo struct{ reader *maxminddb.Reader }

func geoOf(a *app.App) *geo {
	return app.State(a, func(a *app.App) *geo { return &geo{reader: openReader(a.Config.GeoIPPath)} })
}

func openReader(path string) *maxminddb.Reader {
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		slog.Warn("analytics geolocation database was not opened", "error", err, "path", path)
		return nil
	}
	reader, err := maxminddb.OpenBytes(data)
	if err != nil {
		slog.Warn("analytics geolocation database is not valid", "error", err, "path", path)
		return nil
	}
	return reader
}

// Boot opens the GeoIP database when OWLEE_GEOIP_PATH is set. (insights::prepare)
func Boot(ctx context.Context, a *app.App) error {
	geoOf(a)
	return nil
}
