package insights

import (
	"context"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// HostOf is the lowercase host of an Origin, a Referer, or a bare host, without
// the port. A bracketed IPv6 host comes back without its brackets. (browser::host_of)
func HostOf(value string) (string, bool) {
	return hostOf(value)
}

// IsBot matches the user agent against the isbot crate's default patterns. (browser::is_bot)
func IsBot(userAgent string) bool {
	return isBot(userAgent)
}

// IsLocalHost is true for localhost, 127.0.0.1, and ::1. (browser::is_local_host)
func IsLocalHost(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

// LoadSalt returns the visitor-hash salt of the UTC month of unix and deletes
// the salts of older months. Retention calls it each prune, so last month's
// salt goes even with no analytics traffic. (Salt::for_time)
func LoadSalt(ctx context.Context, a *app.App, unix int64) (string, error) {
	return saltOf(a).forTime(ctx, a.DB, unix)
}

// PruneAnalytics deletes raw analytics rows older than beforeUnix in batches
// of 500: events, then visits, then the per-day visitor ids of sites and
// links. It returns the number of events deleted. (the analytics half of retention::prune_before)
func PruneAnalytics(ctx context.Context, db platform.Querier, beforeUnix int64) (uint64, error) {
	return pruneAnalytics(ctx, db, beforeUnix)
}
