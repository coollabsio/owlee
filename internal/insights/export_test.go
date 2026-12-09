package insights

import (
	"context"

	"github.com/coollabsio/owlee/internal/platform"
)

// StoredEvent is an event as ingest stores it. Link names a short link and
// makes the event a click. An empty text is no value.
type StoredEvent struct {
	Site, Link, Type, Session                    string
	At                                           int64
	Path, Referrer, Country, Browser, OS, Device string
}

// Store records an event as ingest does, at a time that the HTTP intake of
// clicks cannot set.
func Store(ctx context.Context, db *platform.Database, event StoredEvent) error {
	_, err := record(ctx, db, incoming{
		siteID: nonEmpty(event.Site), linkID: nonEmpty(event.Link), timestamp: event.At, eventType: event.Type,
		sessionID: nonEmpty(event.Session), pathname: nonEmpty(event.Path), referrer: nonEmpty(event.Referrer),
		country: nonEmpty(event.Country), browser: nonEmpty(event.Browser), os: nonEmpty(event.OS), device: nonEmpty(event.Device),
	})
	return err
}
