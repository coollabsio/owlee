package insights

import (
	"context"
	"database/sql"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// bounds is a stats window in unix seconds. The end is exclusive.
type bounds struct{ from, to, firstDay, lastDay int64 }

// resolveBounds: missing values mean the last 30 days, and the window is capped at 366 days.
func resolveBounds(from, to *int64, now int64) bounds {
	now = max(now, 1)
	end := now
	if to != nil {
		end = *to
	}
	end = min(max(end, 1), now)
	start := end - 30*86_400
	if from != nil {
		start = *from
	}
	start = min(max(start, saturatingSub(end, 366*86_400)), end-1)
	end = max(end, start+1)
	return bounds{from: start, to: end, firstDay: day(start), lastDay: day(end - 1)}
}

func saturatingSub(left, right int64) int64 {
	if right > 0 && left < math.MinInt64+right {
		return math.MinInt64
	}
	return left - right
}

// percentile is the nearest rank. sorted is ascending.
func percentile(sorted []float64, p float64) *float64 {
	if len(sorted) == 0 {
		return nil
	}
	index := min(int(math.Round(float64(len(sorted)-1)*p)), len(sorted)-1)
	return &sorted[index]
}

type rangeQuery struct{ from, to *int64 }

// parseRange reads ?from=&to=, the route's Query<RangeQuery>.
func parseRange(query app.Query) (rangeQuery, error) {
	var out rangeQuery
	return out, query.Decode(app.IntField("from", &out.from), app.IntField("to", &out.to))
}

// memberRange is the member, the path id, and the window of a stats route,
// checked in this order.
func (s *service) memberRange(r *http.Request, require requireFunc) (*app.Member, string, rangeQuery, error) {
	member, err := s.a.RequireMember(r)
	if err != nil {
		return nil, "", rangeQuery{}, err
	}
	window, err := parseRange(app.QueryOf(r))
	if err != nil {
		return nil, "", rangeQuery{}, err
	}
	id := r.PathValue("id")
	return member, id, window, require(r.Context(), s.a.DB, member, id)
}

func (s *service) siteOverview(w http.ResponseWriter, r *http.Request) error {
	_, id, window, err := s.memberRange(r, requireSite)
	if err != nil {
		return err
	}
	totals, err := siteTotals(r.Context(), s.a.DB, id, window)
	if err != nil {
		return err
	}
	app.WriteJSON(w, http.StatusOK, totals)
	return nil
}

func (s *service) siteBreakdown(w http.ResponseWriter, r *http.Request) error {
	_, id, window, err := s.memberRange(r, requireSite)
	if err != nil {
		return err
	}
	rows, err := breakdown(r.Context(), s.a.DB, siteValues, id, r.PathValue("dimension"), window)
	if err != nil {
		return err
	}
	app.WriteJSON(w, http.StatusOK, obj{"rows": rows})
	return nil
}

func (s *service) linkOverview(w http.ResponseWriter, r *http.Request) error {
	_, id, window, err := s.memberRange(r, requireLink)
	if err != nil {
		return err
	}
	totals, err := linkTotals(r.Context(), s.a.DB, id, window)
	if err != nil {
		return err
	}
	app.WriteJSON(w, http.StatusOK, totals)
	return nil
}

func (s *service) linkBreakdown(w http.ResponseWriter, r *http.Request) error {
	_, id, window, err := s.memberRange(r, requireLink)
	if err != nil {
		return err
	}
	rows, err := breakdown(r.Context(), s.a.DB, linkValues, id, r.PathValue("dimension"), window)
	if err != nil {
		return err
	}
	app.WriteJSON(w, http.StatusOK, obj{"rows": rows})
	return nil
}

func (s *service) siteRealtime(w http.ResponseWriter, r *http.Request) error {
	member, err := s.a.RequireMember(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	db := s.a.DB
	id := r.PathValue("id")
	if err := requireSite(ctx, db, member, id); err != nil {
		return err
	}
	now := nowSecs()
	var current int64
	if err := db.QueryRowContext(ctx,
		"SELECT CAST(COUNT(DISTINCT session_id) AS BIGINT) AS n FROM insight_events "+
			"WHERE site_id = $1 AND timestamp >= $2 AND event_type <> 'performance'",
		id, now-5*60).Scan(&current); err != nil {
		return err
	}
	series := []any{}
	err = eachRow(ctx, db, func(rows *sql.Rows) error {
		var minute, views int64
		if err := rows.Scan(&minute, &views); err != nil {
			return err
		}
		series = append(series, obj{"minute": minute, "views": views})
		return nil
	}, "SELECT (timestamp - timestamp % 60) AS minute, CAST(COUNT(*) AS BIGINT) AS views "+
		"FROM insight_events WHERE site_id = $1 AND event_type = 'pageview' AND timestamp >= $2 "+
		"GROUP BY minute ORDER BY minute", id, now-30*60)
	if err != nil {
		return err
	}
	activity := []any{}
	err = eachRow(ctx, db, func(rows *sql.Rows) error {
		var timestamp int64
		var eventType string
		var path, country, browser, device *string
		if err := rows.Scan(&timestamp, &eventType, &path, &country, &browser, &device); err != nil {
			return err
		}
		activity = append(activity, obj{"timestamp": timestamp, "type": eventType, "path": path,
			"country": country, "browser": browser, "device": device})
		return nil
	}, "SELECT timestamp, event_type, pathname, country, browser, device FROM insight_events "+
		"WHERE site_id = $1 AND event_type <> 'performance' ORDER BY timestamp DESC LIMIT 20", id)
	if err != nil {
		return err
	}
	app.WriteJSON(w, http.StatusOK, obj{"current_visitors": current, "series": series, "activity": activity})
	return nil
}

func (s *service) siteVitals(w http.ResponseWriter, r *http.Request) error {
	_, id, window, err := s.memberRange(r, requireSite)
	if err != nil {
		return err
	}
	b := resolveBounds(window.from, window.to, nowSecs())
	type key struct{ metric, device string }
	buckets := map[key][]float64{}
	metrics := [5]string{"lcp", "inp", "cls", "fcp", "ttfb"}
	err = eachRow(r.Context(), s.a.DB, func(rows *sql.Rows) error {
		var device *string
		var values [5]*float64
		if err := rows.Scan(&device, &values[0], &values[1], &values[2], &values[3], &values[4]); err != nil {
			return err
		}
		name := "Desktop"
		if device != nil {
			name = *device
		}
		for index, value := range values {
			if value != nil {
				bucket := key{metrics[index], name}
				buckets[bucket] = append(buckets[bucket], *value)
			}
		}
		return nil
	}, "SELECT device, lcp, inp, cls, fcp, ttfb FROM insight_events "+
		"WHERE site_id = $1 AND event_type = 'performance' AND timestamp >= $2 AND timestamp <= $3 "+
		"ORDER BY timestamp DESC LIMIT 5000", id, b.from, b.to)
	if err != nil {
		return err
	}
	keys := make([]key, 0, len(buckets))
	for bucket := range buckets {
		keys = append(keys, bucket)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].metric != keys[j].metric {
			return keys[i].metric < keys[j].metric
		}
		return keys[i].device < keys[j].device
	})
	out := []any{}
	for _, bucket := range keys {
		values := buckets[bucket]
		sort.Slice(values, func(i, j int) bool { return totalLess(values[i], values[j]) })
		var p75 any
		if value := percentile(values, 0.75); value != nil {
			p75 = jsonFloat(*value)
		}
		out = append(out, obj{"metric": bucket.metric, "device": bucket.device, "p75": p75, "samples": int64(len(values))})
	}
	app.WriteJSON(w, http.StatusOK, obj{"rows": out})
	return nil
}

// totalLess is f64::total_cmp: -0.0 sorts before 0.0.
func totalLess(left, right float64) bool {
	if left == right {
		return math.Signbit(left) && !math.Signbit(right)
	}
	return left < right
}

func (s *service) siteEvents(w http.ResponseWriter, r *http.Request) error {
	_, id, window, err := s.memberRange(r, requireSite)
	if err != nil {
		return err
	}
	b := resolveBounds(window.from, window.to, nowSecs())
	out := []any{}
	var total int64
	err = eachRow(r.Context(), s.a.DB, func(rows *sql.Rows) error {
		var name string
		var count, visitors, lastSeen int64
		if err := rows.Scan(&name, &count, &visitors, &lastSeen); err != nil {
			return err
		}
		total += count
		out = append(out, obj{"name": name, "count": count, "visitors": visitors, "last_seen": lastSeen})
		return nil
	}, "SELECT event_type AS name, CAST(COUNT(*) AS BIGINT) AS count, "+
		"CAST(COUNT(DISTINCT session_id) AS BIGINT) AS visitors, CAST(MAX(timestamp) AS BIGINT) AS last_seen "+
		"FROM insight_events WHERE site_id = $1 AND timestamp >= $2 AND timestamp <= $3 "+
		"AND event_type NOT IN ('pageview', 'performance') "+
		"GROUP BY event_type ORDER BY count DESC LIMIT 50", id, b.from, b.to)
	if err != nil {
		return err
	}
	app.WriteJSON(w, http.StatusOK, obj{"total": total, "rows": out})
	return nil
}

func (s *service) eventProperties(w http.ResponseWriter, r *http.Request) error {
	_, id, window, err := s.memberRange(r, requireSite)
	if err != nil {
		return err
	}
	b := resolveBounds(window.from, window.to, nowSecs())
	grouped := map[string][]any{}
	err = eachRow(r.Context(), s.a.DB, func(rows *sql.Rows) error {
		var key, label string
		var count int64
		if err := rows.Scan(&key, &label, &count); err != nil {
			return err
		}
		grouped[key] = append(grouped[key], obj{"label": label, "count": count})
		return nil
	}, "SELECT key, string_value, CAST(COUNT(*) AS BIGINT) AS count FROM insight_event_data "+
		"WHERE site_id = $1 AND event_name = $2 AND timestamp >= $3 AND timestamp <= $4 "+
		"GROUP BY key, string_value ORDER BY count DESC LIMIT 200", id, r.PathValue("name"), b.from, b.to)
	if err != nil {
		return err
	}
	keys := make([]string, 0, len(grouped))
	for key := range grouped {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := []any{}
	for _, key := range keys {
		out = append(out, obj{"key": key, "values": grouped[key]})
	}
	app.WriteJSON(w, http.StatusOK, obj{"rows": out})
	return nil
}

func (s *service) siteVisitors(w http.ResponseWriter, r *http.Request) error {
	_, id, window, err := s.memberRange(r, requireSite)
	if err != nil {
		return err
	}
	b := resolveBounds(window.from, window.to, nowSecs())
	ctx := r.Context()
	query := "SELECT session_id AS id, CAST(MIN(timestamp) AS BIGINT) AS first_seen, CAST(MAX(timestamp) AS BIGINT) AS last_seen, " +
		"CAST(SUM(CASE WHEN event_type = 'pageview' THEN 1 ELSE 0 END) AS BIGINT) AS views, " +
		"CAST(SUM(CASE WHEN event_type NOT IN ('pageview', 'performance') THEN 1 ELSE 0 END) AS BIGINT) AS events " +
		"FROM insight_events WHERE site_id = $1 AND session_id IS NOT NULL AND timestamp >= $2 AND timestamp <= $3 "
	args := []any{id, b.from, b.to}
	sessions, found, err := newestSessions(ctx, s.a.DB, id, b.from, b.to)
	if err != nil {
		return err
	}
	if found {
		if len(sessions) == 0 {
			app.WriteJSON(w, http.StatusOK, obj{"rows": []any{}})
			return nil
		}
		marks := make([]string, len(sessions))
		for index, session := range sessions {
			marks[index] = "$" + strconv.Itoa(len(args)+1)
			args = append(args, session)
		}
		query += "AND session_id IN (" + strings.Join(marks, ", ") + ") "
	}
	out := []any{}
	err = eachRow(ctx, s.a.DB, func(rows *sql.Rows) error {
		var visitor string
		var firstSeen, lastSeen, views, events int64
		if err := rows.Scan(&visitor, &firstSeen, &lastSeen, &views, &events); err != nil {
			return err
		}
		out = append(out, obj{"id": visitor, "first_seen": firstSeen, "last_seen": lastSeen, "views": views, "events": events})
		return nil
	}, query+"GROUP BY session_id ORDER BY last_seen DESC LIMIT "+strconv.Itoa(visitorsPage), args...)
	if err != nil {
		return err
	}
	app.WriteJSON(w, http.StatusOK, obj{"rows": out})
	return nil
}

const (
	visitorsPage = 100
	// visitorsScan is how many of the newest events newestSessions reads.
	visitorsScan = 10_000
)

// newestSessions reads the newest events of the window, newest first, and
// returns the first visitorsPage sessions it meets: the sessions with the
// latest last_seen. Grouping every session of a long window costs seconds on
// a busy site. found is false when the newest visitorsScan events hold fewer
// sessions and the window has more events, so the caller must group them all.
func newestSessions(ctx context.Context, db platform.Querier, siteID string, from, to int64) (sessions []string, found bool, err error) {
	seen := map[string]bool{}
	read := 0
	err = eachRow(ctx, db, func(rows *sql.Rows) error {
		read++
		var session string
		if err := rows.Scan(&session); err != nil {
			return err
		}
		if len(sessions) < visitorsPage && !seen[session] {
			seen[session] = true
			sessions = append(sessions, session)
		}
		return nil
	}, "SELECT session_id FROM insight_events WHERE site_id = $1 AND session_id IS NOT NULL AND timestamp >= $2 AND timestamp <= $3 "+
		"ORDER BY timestamp DESC LIMIT "+strconv.Itoa(visitorsScan), siteID, from, to)
	return sessions, len(sessions) == visitorsPage || read < visitorsScan, err
}

func (s *service) visitorDetail(w http.ResponseWriter, r *http.Request) error {
	member, err := s.a.RequireMember(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	id, visitorID := r.PathValue("id"), r.PathValue("visitor_id")
	if err := requireSite(ctx, s.a.DB, member, id); err != nil {
		return err
	}
	type eventRow struct {
		timestamp                                                         int64
		eventType                                                         string
		path, title, metadata, country, region, city, browser, os, device *string
		screen, language                                                  *string
	}
	var events []eventRow
	err = eachRow(ctx, s.a.DB, func(rows *sql.Rows) error {
		var e eventRow
		if err := rows.Scan(&e.timestamp, &e.eventType, &e.path, &e.title, &e.metadata, &e.country, &e.region, &e.city,
			&e.browser, &e.os, &e.device, &e.screen, &e.language); err != nil {
			return err
		}
		events = append(events, e)
		return nil
	}, "SELECT timestamp, event_type, pathname, title, metadata, country, region, city, browser, os, device, screen, language "+
		"FROM insight_events WHERE site_id = $1 AND session_id = $2 ORDER BY timestamp", id, visitorID)
	if err != nil {
		return err
	}
	if len(events) == 0 {
		return app.NotFound()
	}
	activity := []any{}
	var views int64
	for _, e := range events {
		if e.eventType == "pageview" {
			views++
		}
		activity = append(activity, obj{"timestamp": e.timestamp, "type": e.eventType, "path": e.path, "title": e.title, "metadata": e.metadata})
	}
	first, last := events[0], events[len(events)-1]
	app.WriteJSON(w, http.StatusOK, obj{
		"visitor": obj{
			"id": visitorID, "first_seen": first.timestamp, "last_seen": last.timestamp, "views": views,
			"country": last.country, "region": last.region, "city": last.city, "browser": last.browser,
			"os": last.os, "device": last.device, "screen": last.screen, "language": last.language,
		},
		"activity": activity,
	})
	return nil
}

func siteTotals(ctx context.Context, db platform.Querier, id string, window rangeQuery) (obj, error) {
	b := resolveBounds(window.from, window.to, nowSecs())
	var pageviews, visitors, events, visits, bounces, totalTime int64
	if err := db.QueryRowContext(ctx,
		"SELECT CAST(COALESCE(SUM(pageviews), 0) AS BIGINT) AS pageviews, "+
			"CAST(COALESCE(SUM(visitors), 0) AS BIGINT) AS visitors, "+
			"CAST(COALESCE(SUM(events), 0) AS BIGINT) AS events, "+
			"CAST(COALESCE(SUM(visits), 0) AS BIGINT) AS visits, "+
			"CAST(COALESCE(SUM(bounces), 0) AS BIGINT) AS bounces, "+
			"CAST(COALESCE(SUM(total_time), 0) AS BIGINT) AS total_time "+
			"FROM insight_daily WHERE site_id = $1 AND day BETWEEN $2 AND $3",
		id, b.firstDay, b.lastDay).Scan(&pageviews, &visitors, &events, &visits, &bounces, &totalTime); err != nil {
		return nil, err
	}
	byDay := map[int64]obj{}
	err := eachRow(ctx, db, func(rows *sql.Rows) error {
		var day, views, dayVisitors, dayEvents, dayVisits, dayBounces, dayTime int64
		if err := rows.Scan(&day, &views, &dayVisitors, &dayEvents, &dayVisits, &dayBounces, &dayTime); err != nil {
			return err
		}
		byDay[day] = obj{"day": day, "views": views, "visitors": dayVisitors, "events": dayEvents,
			"visits": dayVisits, "bounces": dayBounces, "time": dayTime}
		return nil
	}, "SELECT day, pageviews, visitors, events, visits, bounces, total_time FROM insight_daily "+
		"WHERE site_id = $1 AND day BETWEEN $2 AND $3 ORDER BY day", id, b.firstDay, b.lastDay)
	if err != nil {
		return nil, err
	}
	series := []any{}
	for day := b.firstDay; day <= b.lastDay; day += 86_400 {
		if point, ok := byDay[day]; ok {
			series = append(series, point)
		} else {
			series = append(series, obj{"day": day, "views": 0, "visitors": 0, "events": 0, "visits": 0, "bounces": 0, "time": 0})
		}
	}
	return obj{
		"pageviews": pageviews, "visitors": visitors, "events": events, "visits": visits, "bounces": bounces,
		"total_time": totalTime, "from": b.from, "to": b.to, "unit": "day", "series": series,
	}, nil
}

func linkTotals(ctx context.Context, db platform.Querier, id string, window rangeQuery) (obj, error) {
	b := resolveBounds(window.from, window.to, nowSecs())
	var clicks, visitors int64
	if err := db.QueryRowContext(ctx,
		"SELECT CAST(COALESCE(SUM(clicks), 0) AS BIGINT) AS clicks, "+
			"CAST(COALESCE(SUM(visitors), 0) AS BIGINT) AS visitors "+
			"FROM insight_link_daily WHERE link_id = $1 AND day BETWEEN $2 AND $3",
		id, b.firstDay, b.lastDay).Scan(&clicks, &visitors); err != nil {
		return nil, err
	}
	byDay := map[int64]obj{}
	err := eachRow(ctx, db, func(rows *sql.Rows) error {
		var day, dayClicks, dayVisitors int64
		if err := rows.Scan(&day, &dayClicks, &dayVisitors); err != nil {
			return err
		}
		byDay[day] = obj{"day": day, "clicks": dayClicks, "visitors": dayVisitors}
		return nil
	}, "SELECT day, clicks, visitors FROM insight_link_daily WHERE link_id = $1 AND day BETWEEN $2 AND $3 ORDER BY day",
		id, b.firstDay, b.lastDay)
	if err != nil {
		return nil, err
	}
	series := []any{}
	for day := b.firstDay; day <= b.lastDay; day += 86_400 {
		if point, ok := byDay[day]; ok {
			series = append(series, point)
		} else {
			series = append(series, obj{"day": day, "clicks": 0, "visitors": 0})
		}
	}
	return obj{"clicks": clicks, "visitors": visitors, "from": b.from, "to": b.to, "unit": "day", "series": series}, nil
}

var dimensionColumns = map[string]string{
	"path": "pathname", "referrer": "referrer_domain", "country": "country", "region": "region", "city": "city",
	"browser": "browser", "os": "os", "device": "device", "screen": "screen", "language": "language",
	"title": "title", "hostname": "hostname", "query": "url_query",
	"utm_source": "utm_source", "utm_medium": "utm_medium", "utm_campaign": "utm_campaign",
	"utm_content": "utm_content", "utm_term": "utm_term",
}

// breakdown counts the events of a site or a link by one dimension. A
// dimension that has daily totals is read from them, over the whole UTC days
// of the window, as the overview is. Its visitors are the sum of the visitors
// of each day. The other dimensions read the events of the exact window.
func breakdown(ctx context.Context, db platform.Querier, values valueTable, id, dimension string, window rangeQuery) ([]any, error) {
	b := resolveBounds(window.from, window.to, nowSecs())
	column := values.owner
	var query string
	args := []any{id, values.eventType, b.from, b.to}
	switch {
	case contains(values.dimensions, dimension):
		query = "SELECT value, CAST(SUM(count) AS BIGINT), CAST(SUM(visitors) AS BIGINT) FROM " + values.table + " " +
			"WHERE " + column + " = $1 AND dimension = $2 AND day >= $3 AND day <= $4 " +
			"GROUP BY value ORDER BY SUM(count) DESC, value LIMIT 50"
		args = []any{id, dimension, b.firstDay, b.lastDay}
	case dimension == "entry" || dimension == "exit":
		order := "ASC"
		if dimension == "exit" {
			order = "DESC"
		}
		query = "SELECT value, CAST(COUNT(*) AS BIGINT) AS count, CAST(COUNT(DISTINCT session_id) AS BIGINT) AS visitors FROM ( " +
			"SELECT pathname AS value, session_id, ROW_NUMBER() OVER (PARTITION BY visit_id ORDER BY timestamp " + order + ", id " + order + ") AS rn " +
			"FROM insight_events WHERE " + column + " = $1 AND event_type = $2 AND visit_id IS NOT NULL " +
			"AND timestamp >= $3 AND timestamp <= $4 " +
			") ranked WHERE rn = 1 AND value IS NOT NULL GROUP BY value ORDER BY count DESC LIMIT 50"
	default:
		field, ok := dimensionColumns[dimension]
		if !ok {
			return nil, app.NotFound()
		}
		query = "SELECT " + field + " AS value, CAST(COUNT(*) AS BIGINT) AS count, CAST(COUNT(DISTINCT session_id) AS BIGINT) AS visitors " +
			"FROM insight_events WHERE " + column + " = $1 AND event_type = $2 AND timestamp >= $3 AND timestamp <= $4 AND " + field + " IS NOT NULL " +
			"GROUP BY " + field + " ORDER BY count DESC LIMIT 50"
	}
	out := []any{}
	err := eachRow(ctx, db, func(rows *sql.Rows) error {
		var label string
		var count, visitors int64
		if err := rows.Scan(&label, &count, &visitors); err != nil {
			return err
		}
		out = append(out, obj{"label": label, "count": count, "visitors": visitors})
		return nil
	}, query, args...)
	return out, err
}

func eachRow(ctx context.Context, db platform.Querier, scan func(*sql.Rows) error, query string, args ...any) error {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}
