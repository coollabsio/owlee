package insights

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/quota"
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

var errQuotaUsedUp = errors.New("the daily quota of the site is used up")

// recorded is what recordAll did with one event. stored is false for an event
// whose uuid the site already has.
type recorded struct {
	stored bool
	err    error
}

// recordAll counts each event against the site's daily quota and writes it,
// in order. Each event has a savepoint, so one that fails leaves nothing
// behind, also not its count against the quota, and the ones after it are
// still written.
//
// On SQLite, writes queue for one write lock, so the events share one
// transaction: one turn in the queue and one commit. An error that is not of
// one event fails all of them. On Postgres, writers run at the same time, and
// one transaction would hold the site's quota and daily rows for the whole
// batch, so the batches of a site would wait for each other. There each event
// has its own transaction, as before batches were stored together.
func recordAll(ctx context.Context, db *platform.Database, site *intakeSite, events []incoming) ([]recorded, error) {
	if db.Backend() == platform.SQLite {
		return recordTogether(ctx, db, site, events, insertEvent)
	}
	results := make([]recorded, len(events))
	for index := range events {
		one, err := recordTogether(ctx, db, site, events[index:index+1], insertEvent)
		if err != nil {
			results[index].err = err
			continue
		}
		results[index] = one[0]
	}
	return results, nil
}

// recordTogether writes the items with write in one transaction, each in its
// own savepoint and counted against the site's daily quota.
func recordTogether[T any](ctx context.Context, db *platform.Database, site *intakeSite, items []T,
	write func(context.Context, *platform.Tx, T) (bool, error)) ([]recorded, error) {
	tx, err := db.BeginImmediate(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	global, err := quota.AnalyticsQuota(ctx, tx)
	if err != nil {
		return nil, err
	}
	daily := quota.Effective(global, site.dailyQuota)
	if len(items) == 1 {
		// One item needs no savepoint: a rollback undoes the same.
		stored, err := recordWithinQuota(ctx, tx, site.id, daily, items[0], write)
		if err != nil {
			return []recorded{{err: err}}, tx.Rollback()
		}
		return []recorded{{stored: stored}}, tx.Commit()
	}
	results := make([]recorded, len(items))
	for index, item := range items {
		if _, err := tx.ExecContext(ctx, "SAVEPOINT event"); err != nil {
			return nil, err
		}
		stored, err := recordWithinQuota(ctx, tx, site.id, daily, item, write)
		if err != nil {
			if _, undo := tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT event"); undo != nil {
				return nil, err
			}
		}
		if _, err := tx.ExecContext(ctx, "RELEASE SAVEPOINT event"); err != nil {
			return nil, err
		}
		results[index] = recorded{stored, err}
	}
	return results, tx.Commit()
}

// recordWithinQuota writes the item, then counts it against the quota, also
// when its uuid is a repeat. Every item of the site writes the quota row, so
// it is locked last and held for the shortest time. An item past the quota
// returns errQuotaUsedUp, and the caller's savepoint undoes its write.
func recordWithinQuota[T any](ctx context.Context, tx *platform.Tx, siteID string, daily int64, item T,
	write func(context.Context, *platform.Tx, T) (bool, error)) (bool, error) {
	stored, err := write(ctx, tx, item)
	if err != nil {
		return false, err
	}
	reserved, err := quota.Reserve(ctx, tx, quota.Analytics, siteID, daily)
	if err != nil {
		return false, err
	}
	if !reserved {
		return false, errQuotaUsedUp
	}
	return stored, nil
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
			if err := countValues(ctx, tx, siteValues, site, today, event, eventID); err != nil {
				return false, err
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
		if err := countValues(ctx, tx, linkValues, link, today, event, eventID); err != nil {
			return false, err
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

// valueTable is a daily value table: the column that holds its owner, the
// event type it counts, and the dimensions it keeps. A breakdown of one of
// these dimensions reads the table.
type valueTable struct {
	table, owner, eventType string
	dimensions              []string
}

var (
	siteValues = valueTable{"insight_dimension_daily", "site_id", "pageview",
		[]string{"path", "referrer", "country", "browser", "os", "device"}}
	linkValues = valueTable{"insight_link_dimension_daily", "link_id", "click",
		[]string{"referrer", "country", "browser", "os", "device"}}
)

func (e incoming) value(dimension string) *string {
	switch dimension {
	case "path":
		return e.pathname
	case "referrer":
		return e.referrer
	case "country":
		return e.country
	case "browser":
		return e.browser
	case "os":
		return e.os
	case "device":
		return e.device
	}
	return nil
}

// countValues adds a stored event to the daily totals of its values. The
// visitor counts once a day for each value, so one read finds the values that
// the visitor's other events of that day had. An event can arrive late, so
// these are not only earlier events. The caller has written the daily row of
// the owner in this transaction, which makes the events of one owner and day
// wait for each other on Postgres, so the read sees all of them.
func countValues(ctx context.Context, tx *platform.Tx, values valueTable, owner string, today int64, event incoming, eventID string) error {
	seen := make([]map[string]bool, len(values.dimensions))
	if event.sessionID != nil {
		columns := make([]string, len(values.dimensions))
		for index, dimension := range values.dimensions {
			columns[index] = dimensionColumns[dimension]
			seen[index] = map[string]bool{}
		}
		cells := make([]sql.NullString, len(columns))
		targets := make([]any, len(columns))
		for index := range cells {
			targets[index] = &cells[index]
		}
		err := eachRow(ctx, tx, func(rows *sql.Rows) error {
			if err := rows.Scan(targets...); err != nil {
				return err
			}
			for index, cell := range cells {
				if cell.Valid {
					seen[index][cell.String] = true
				}
			}
			return nil
		}, "SELECT "+strings.Join(columns, ", ")+" FROM insight_events "+
			"WHERE session_id = $1 AND timestamp >= $2 AND timestamp < $3 AND event_type = $4 AND id <> $5",
			*event.sessionID, today, today+86_400, values.eventType, eventID)
		if err != nil {
			return err
		}
	}
	for index, dimension := range values.dimensions {
		value := event.value(dimension)
		if value == nil {
			continue
		}
		newVisitor := event.sessionID != nil && !seen[index][*value]
		if err := countValue(ctx, tx, values, owner, today, dimension, *value, newVisitor); err != nil {
			return err
		}
	}
	return nil
}

// countValue adds one event to a value, and one visitor when the visitor is
// new to the value that day. A value past the cap is counted as otherValue,
// with its visitor.
func countValue(ctx context.Context, tx *platform.Tx, values valueTable, owner string, day int64, dimension, value string, newVisitor bool) error {
	result, err := tx.ExecContext(ctx,
		"UPDATE "+values.table+" SET count = count + 1, visitors = visitors + $5 "+
			"WHERE "+values.owner+" = $1 AND day = $2 AND dimension = $3 AND value = $4",
		owner, day, dimension, value, bit(newVisitor))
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
		"INSERT INTO "+values.table+" ("+values.owner+", day, dimension, value, count, visitors) "+
			"VALUES ($1, $2, $3, $4, 1, $5) "+
			"ON CONFLICT ("+values.owner+", day, dimension, value) DO UPDATE SET "+
			"count = "+values.table+".count + 1, "+
			"visitors = "+values.table+".visitors + EXCLUDED.visitors",
		owner, day, dimension, value, bit(newVisitor))
	return err
}

func newSession(ctx context.Context, tx *platform.Tx, query, owner string, day int64, session string) (int64, error) {
	result, err := tx.ExecContext(ctx, query, owner, day, session)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}
