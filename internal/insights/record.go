package insights

import (
	"context"
	"database/sql"
	"errors"

	"github.com/coollabsio/owlee/internal/platform"
)

// record writes one event and the daily aggregates it belongs to. It reports
// false, and changes nothing, for an event whose uuid the site already has.
func record(ctx context.Context, db *platform.Database, event incoming) (bool, error) {
	// IMMEDIATE: visit() reads, then writes. A deferred SQLite transaction cannot upgrade to
	// a write lock under concurrent ingest and fails with "database is locked".
	tx, err := db.BeginImmediate(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	stored, err := insertEvent(ctx, tx, event)
	if err != nil || !stored {
		return false, err
	}
	return true, tx.Commit()
}

func bit(flag bool) int64 {
	if flag {
		return 1
	}
	return 0
}

func bounce(pageviews, events int64) int64 { return bit(pageviews == 1 && events == 0) }

// visit finds or starts the visit of an event. An SDK can send an event late,
// after newer ones, so the event joins the last visit that started before it.
// An event before all of them starts its own visit.
func visit(ctx context.Context, tx *platform.Tx, site, session string, timestamp int64, pageview, custom bool) (string, error) {
	var id string
	var startedAt, lastAt, pageviews, events int64
	err := tx.QueryRowContext(ctx,
		"SELECT id, started_at, last_at, pageviews, events FROM insight_visits "+
			"WHERE site_id = $1 AND session_id = $2 AND started_at <= $3 ORDER BY started_at DESC LIMIT 1",
		site, session, timestamp).Scan(&id, &startedAt, &lastAt, &pageviews, &events)
	found := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	pageviewsDelta, eventsDelta := bit(pageview), bit(custom)
	if found && timestamp-lastAt <= visitIdle {
		if pageviewsDelta+eventsDelta == 0 {
			return id, nil
		}
		nextPageviews := pageviews + pageviewsDelta
		nextEvents := events + eventsDelta
		nextLast := max(lastAt, timestamp)
		if _, err := tx.ExecContext(ctx,
			"UPDATE insight_visits SET last_at = $1, pageviews = $2, events = $3 WHERE id = $4",
			nextLast, nextPageviews, nextEvents, id); err != nil {
			return "", err
		}
		_, err := tx.ExecContext(ctx,
			"INSERT INTO insight_daily (site_id, day, bounces, total_time) VALUES ($1, $2, $3, $4) "+
				"ON CONFLICT (site_id, day) DO UPDATE SET "+
				"bounces = insight_daily.bounces + EXCLUDED.bounces, "+
				"total_time = insight_daily.total_time + EXCLUDED.total_time",
			site, day(startedAt), bounce(nextPageviews, nextEvents)-bounce(pageviews, events), nextLast-lastAt)
		return id, err
	}
	id = visitID(session, timestamp)
	if pageviewsDelta+eventsDelta == 0 {
		return id, nil
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO insight_visits (id, site_id, session_id, started_at, last_at, pageviews, events) "+
			"VALUES ($1, $2, $3, $4, $4, $5, $6) "+
			"ON CONFLICT (id) DO NOTHING",
		id, site, session, timestamp, pageviewsDelta, eventsDelta); err != nil {
		return "", err
	}
	_, err = tx.ExecContext(ctx,
		"INSERT INTO insight_daily (site_id, day, visits, bounces) VALUES ($1, $2, 1, $3) "+
			"ON CONFLICT (site_id, day) DO UPDATE SET "+
			"visits = insight_daily.visits + 1, "+
			"bounces = insight_daily.bounces + EXCLUDED.bounces",
		site, day(timestamp), bounce(pageviewsDelta, eventsDelta))
	return id, err
}

// insertEvent stores the event row first, so that a repeated uuid stops it
// before any aggregate changes.
func insertEvent(ctx context.Context, tx *platform.Tx, event incoming) (bool, error) {
	today := day(event.timestamp)
	performance := event.eventType == "performance"
	pageview := event.eventType == "pageview"
	custom := !pageview && !performance
	eventID := platform.NewID().String()
	utm := event.utm
	result, err := tx.ExecContext(ctx,
		"INSERT INTO insight_events ( "+
			"id, site_id, link_id, timestamp, event_type, session_id, pathname, url_query, "+
			"title, hostname, utm_source, utm_medium, utm_campaign, utm_content, utm_term, "+
			"referrer_domain, country, region, city, browser, os, device, screen, language, metadata, "+
			"lcp, inp, cls, fcp, ttfb, uuid "+
			") VALUES ( "+
			"$1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27,$28,$29,$30,$31 "+
			") ON CONFLICT (site_id, uuid) WHERE uuid IS NOT NULL DO NOTHING",
		eventID, event.siteID, event.linkID, event.timestamp, event.eventType, event.sessionID,
		event.pathname, event.urlQuery, event.title, event.hostname,
		utm[0], utm[1], utm[2], utm[3], utm[4],
		event.referrer, event.country, event.region, event.city, event.browser, event.os, event.device,
		event.screen, event.language, event.metadata,
		event.vitals.LCP, event.vitals.INP, event.vitals.CLS, event.vitals.FCP, event.vitals.TTFB, event.uuid)
	if err != nil {
		return false, err
	}
	if inserted, err := result.RowsAffected(); err != nil || inserted == 0 {
		return false, err
	}
	if event.siteID != nil && event.sessionID != nil {
		visitRef, err := visit(ctx, tx, *event.siteID, *event.sessionID, event.timestamp, pageview, custom)
		if err != nil {
			return false, err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE insight_events SET visit_id = $1 WHERE id = $2", visitRef, eventID); err != nil {
			return false, err
		}
	}
	if event.siteID != nil {
		for _, item := range event.data {
			if _, err := tx.ExecContext(ctx,
				"INSERT INTO insight_event_data ( "+
					"id, site_id, event_id, event_name, timestamp, key, string_value, number_value, data_type "+
					") VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)",
				platform.NewID().String(), *event.siteID, eventID, event.eventType, event.timestamp,
				item.key, item.stringValue, item.numberValue, item.dataType); err != nil {
				return false, err
			}
		}
	}
	if performance {
		return true, nil
	}
	if event.siteID != nil {
		site := *event.siteID
		var visitor int64
		if event.sessionID != nil {
			var err error
			visitor, err = newSession(ctx, tx,
				"INSERT INTO insight_site_sessions (site_id, day, session_id) VALUES ($1, $2, $3) "+
					"ON CONFLICT (site_id, day, session_id) DO NOTHING",
				site, today, *event.sessionID)
			if err != nil {
				return false, err
			}
		}
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO insight_daily (site_id, day, pageviews, visitors, events) VALUES ($1, $2, $3, $4, $5) "+
				"ON CONFLICT (site_id, day) DO UPDATE SET "+
				"pageviews = insight_daily.pageviews + EXCLUDED.pageviews, "+
				"visitors = insight_daily.visitors + EXCLUDED.visitors, "+
				"events = insight_daily.events + EXCLUDED.events",
			site, today, bit(pageview), visitor, bit(custom)); err != nil {
			return false, err
		}
		if pageview {
			for _, dimension := range []struct {
				name  string
				value *string
			}{
				{"path", event.pathname}, {"referrer", event.referrer}, {"country", event.country},
				{"browser", event.browser}, {"os", event.os}, {"device", event.device},
			} {
				if dimension.value != nil {
					if err := countValue(ctx, tx, siteValues, site, today, dimension.name, *dimension.value); err != nil {
						return false, err
					}
				}
			}
		}
	}
	if event.linkID != nil {
		link := *event.linkID
		var visitor int64
		if event.sessionID != nil {
			var err error
			visitor, err = newSession(ctx, tx,
				"INSERT INTO insight_link_sessions (link_id, day, session_id) VALUES ($1, $2, $3) "+
					"ON CONFLICT (link_id, day, session_id) DO NOTHING",
				link, today, *event.sessionID)
			if err != nil {
				return false, err
			}
		}
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO insight_link_daily (link_id, day, clicks, visitors) VALUES ($1, $2, 1, $3) "+
				"ON CONFLICT (link_id, day) DO UPDATE SET "+
				"clicks = insight_link_daily.clicks + 1, "+
				"visitors = insight_link_daily.visitors + EXCLUDED.visitors",
			link, today, visitor); err != nil {
			return false, err
		}
		for _, dimension := range []struct {
			name  string
			value *string
		}{
			{"referrer", event.referrer}, {"country", event.country},
			{"browser", event.browser}, {"os", event.os}, {"device", event.device},
		} {
			if dimension.value != nil {
				if err := countValue(ctx, tx, linkValues, link, today, dimension.name, *dimension.value); err != nil {
					return false, err
				}
			}
		}
	}
	return true, nil
}

// maxValues is the distinct values one site or link keeps per dimension per
// day. A path or a referrer comes from the visitor, so without a cap each
// request could add a row.
const (
	maxValues  = 1000
	otherValue = "(other)"
)

// valueTable is a daily value table and the column that holds its owner.
type valueTable struct{ table, owner string }

var (
	siteValues = valueTable{"insight_dimension_daily", "site_id"}
	linkValues = valueTable{"insight_link_dimension_daily", "link_id"}
)

func countValue(ctx context.Context, tx *platform.Tx, values valueTable, owner string, day int64, dimension, value string) error {
	result, err := tx.ExecContext(ctx,
		"UPDATE "+values.table+" SET count = count + 1 "+
			"WHERE "+values.owner+" = $1 AND day = $2 AND dimension = $3 AND value = $4",
		owner, day, dimension, value)
	if err != nil {
		return err
	}
	if known, err := result.RowsAffected(); err != nil || known > 0 {
		return err
	}
	// Only a new value pays for the count, which reads the primary key.
	var distinct int64
	if err := tx.QueryRowContext(ctx,
		"SELECT CAST(COUNT(*) AS BIGINT) FROM "+values.table+" "+
			"WHERE "+values.owner+" = $1 AND day = $2 AND dimension = $3 AND value <> $4",
		owner, day, dimension, otherValue).Scan(&distinct); err != nil {
		return err
	}
	if distinct >= maxValues {
		value = otherValue
	}
	_, err = tx.ExecContext(ctx,
		"INSERT INTO "+values.table+" ("+values.owner+", day, dimension, value, count) "+
			"VALUES ($1, $2, $3, $4, 1) "+
			"ON CONFLICT ("+values.owner+", day, dimension, value) DO UPDATE SET "+
			"count = "+values.table+".count + 1",
		owner, day, dimension, value)
	return err
}

func newSession(ctx context.Context, tx *platform.Tx, query, owner string, day int64, session string) (int64, error) {
	result, err := tx.ExecContext(ctx, query, owner, day, session)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}
