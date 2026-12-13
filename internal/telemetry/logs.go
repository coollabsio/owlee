package telemetry

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// Log search, facets, detail, and live tail.

const (
	logPage           = 200
	defaultLogRangeMs = 15 * 60 * 1000
	maxLogRangeMs     = 7 * 86_400_000
	topServices       = 10
	// Facets count only the newest rows of a search, so a wide range stays fast. The load test chose this cap.
	facetRows = 10_000
)

type logView struct {
	ID           string  `json:"id"`
	TimeMs       int64   `json:"timeMs"`
	Level        string  `json:"level"`
	SeverityText string  `json:"severityText"`
	Service      string  `json:"service"`
	Environment  string  `json:"environment"`
	Host         string  `json:"host"`
	Body         string  `json:"body"`
	TraceID      *string `json:"traceId"`
	SpanID       *string `json:"spanId"`
	SourceID     string  `json:"sourceId"`
	SourceName   string  `json:"sourceName"`
}

const logColumns = "l.id, l.time_ms, l.level, l.severity_text, l.service, l.environment, " +
	"l.host, l.body, l.trace_id, l.span_id, l.source_id"

func scanLog(row scanner, sources map[string]string, extra ...any) (logView, error) {
	var v logView
	var traceID, spanID sql.NullString
	dest := append([]any{&v.ID, &v.TimeMs, &v.Level, &v.SeverityText, &v.Service, &v.Environment,
		&v.Host, &v.Body, &traceID, &spanID, &v.SourceID}, extra...)
	if err := row.Scan(dest...); err != nil {
		return logView{}, err
	}
	if traceID.Valid {
		v.TraceID = &traceID.String
	}
	if spanID.Valid {
		v.SpanID = &spanID.String
	}
	v.SourceName = sources[v.SourceID]
	return v, nil
}

type logParams struct {
	q        string
	from, to *int64
	// A tailCursor: only rows stored after it.
	after   *string
	project app.ProjectFilter
}

// parseLogParams decodes Query<LogParams>, then Query<ProjectFilter>.
func parseLogParams(query app.Query) (logParams, error) {
	var params logParams
	err := query.Decode(
		app.StringField("q", &params.q),
		app.IntField("from", &params.from),
		app.IntField("to", &params.to),
		app.OptionalString("after", &params.after),
	)
	if err != nil {
		return params, err
	}
	params.project, err = app.QueryProject(query)
	return params, err
}

// logScope is the rows one search reads: the visible sources, a time range, and the query.
type logScope struct {
	sources map[string]string
	from    int64
	// nil for live tail, which takes every row stored after its cursor.
	to    *int64
	terms []term
}

func resolveLogScope(r *http.Request, a *app.App, member *app.Member, params logParams, tail bool) (logScope, error) {
	terms, bad := parseQuery(params.q, datasetLogs)
	if bad != nil {
		return logScope{}, app.Field("q", bad.message)
	}
	from, to, err := timeRange(params.from, params.to, defaultLogRangeMs, maxLogRangeMs)
	if err != nil {
		return logScope{}, err
	}
	sources, err := visibleSources(r.Context(), a, member, params.project)
	if err != nil {
		return logScope{}, err
	}
	scope := logScope{sources: sources, from: from, terms: terms}
	if !tail {
		scope.to = &to
	}
	return scope, nil
}

func (s *logScope) filter() *filter {
	f := &filter{}
	f.sources("l.source_id", s.sources)
	s.timeRange(f)
	for _, t := range s.terms {
		f.push(logTerm(f, t))
	}
	return f
}

func (s *logScope) timeRange(f *filter) {
	f.push("l.time_ms >= " + f.int(s.from))
	if s.to != nil {
		f.push("l.time_ms <= " + f.int(*s.to))
	}
}

// logList reads a page of the log list from one source.
var logList = list[logView]{
	table:   "logs l",
	alias:   "l",
	columns: logColumns,
	key:     "l.time_ms, l.id",
	order:   "l.time_ms DESC, l.id DESC",
	term:    logTerm,
}

func logTerm(f *filter, t term) string {
	var condition string
	switch t.kind {
	case termText:
		condition = "LOWER(l.body) LIKE LOWER(" + f.text(containsPattern(t.text)) + ") ESCAPE '\\'"
	case termField:
		if t.field == fieldTrace && t.negated {
			return "COALESCE(l.trace_id, '') <> " + f.text(t.text)
		}
		condition = "l." + string(t.field) + " = " + f.text(t.text)
	case termLevel:
		condition = "l.level = " + f.text(t.level.String())
	case termLevelAtLeast:
		var levels []string
		for level := t.level; level <= LevelFatal; level++ {
			levels = append(levels, f.text(level.String()))
		}
		condition = "l.level IN (" + strings.Join(levels, ", ") + ")"
	case termAttribute:
		key := f.text(t.key)
		value := f.text(t.text)
		condition = "EXISTS (SELECT 1 FROM log_attributes a " +
			"WHERE a.log_id = l.id AND a.key = " + key + " AND a.value = " + value + ")"
	default:
		// The parser refuses trace terms on logs.
		condition = "1 = 0"
	}
	if t.negated {
		return "NOT (" + condition + ")"
	}
	return condition
}

// tailFloor is the lowest UUIDv7 of this millisecond. Every row stored later sorts after it.
func tailFloor(nowMs int64) string {
	hex := fmt.Sprintf("%012x", max(nowMs, 0))
	return hex[:8] + "-" + hex[8:] + "-7000-8000-000000000000"
}

func parseTail(raw string) (string, error) {
	id, err := uuid.Parse(raw)
	if err != nil {
		return "", app.BadRequest("The cursor is not valid for this list")
	}
	return id.String(), nil
}

type logPageView struct {
	Items      []logView `json:"items"`
	NextCursor *string   `json:"nextCursor"`
	TailCursor string    `json:"tailCursor"`
	// More says a tail poll left rows after TailCursor, so the client polls again at once.
	More bool `json:"more"`
}

func searchLogs(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		member, err := a.RequireMember(r)
		if err != nil {
			return err
		}
		query := app.QueryOf(r)
		params, err := parseLogParams(query)
		if err != nil {
			return err
		}
		paging, err := app.ParsePaging(query, logPage)
		if err != nil {
			return err
		}
		var after *string
		if params.after != nil {
			parsed, err := parseTail(*params.after)
			if err != nil {
				return err
			}
			after = &parsed
		}
		floor := tailFloor(platform.Now().Millis())
		scope, err := resolveLogScope(r, a, member, params, after != nil)
		if err != nil {
			return err
		}
		startCursor := floor
		if after != nil {
			startCursor = *after
		}
		if len(scope.sources) == 0 {
			app.WriteJSON(w, http.StatusOK, logPageView{Items: []logView{}, TailCursor: startCursor})
			return nil
		}
		if after != nil {
			f := scope.filter()
			// By id, the order rows were stored in, so the cursor never skips rows of a burst.
			f.push("l.id > " + f.text(*after))
			items := []logView{}
			if err := eachRow(r.Context(), a.DB, "SELECT "+logColumns+" FROM logs l WHERE "+f.clause()+
				" ORDER BY l.id ASC LIMIT "+strconv.Itoa(logPage+1), f.binds, func(rows *sql.Rows) error {
				item, err := scanLog(rows, scope.sources)
				items = append(items, item)
				return err
			}); err != nil {
				return err
			}
			more := len(items) > logPage
			if more {
				items = items[:logPage]
			}
			tailCursor := startCursor
			if len(items) > 0 {
				tailCursor = items[len(items)-1].ID
			}
			slices.SortFunc(items, newestFirst)
			app.WriteJSON(w, http.StatusOK, logPageView{Items: items, TailCursor: tailCursor, More: more})
			return nil
		}
		timeMs, id, ok, err := paging.IntAfter()
		if err != nil {
			return err
		}
		read := func(rows *sql.Rows) (logView, error) { return scanLog(rows, scope.sources) }
		pages := make([]sourcePage[logView], 0, len(scope.sources))
		for source := range scope.sources {
			f := &filter{}
			f.push("l.source_id = " + f.text(source))
			scope.timeRange(f)
			if ok {
				time := f.int(timeMs)
				id := f.text(id)
				f.push("(l.time_ms < " + time + " OR (l.time_ms = " + time + " AND l.id < " + id + "))")
			}
			page, err := logList.source(r.Context(), a.DB, f, scope.terms, paging.Fetch(), read)
			if err != nil {
				return err
			}
			pages = append(pages, page)
		}
		paged := mergePages(paging, pages, func(item logView) listKey { return listKey{item.TimeMs, item.ID} })
		tailCursor := startCursor
		for _, item := range paged.Items {
			tailCursor = max(tailCursor, item.ID)
		}
		app.WriteJSON(w, http.StatusOK, logPageView{Items: paged.Items, NextCursor: paged.NextCursor, TailCursor: tailCursor})
		return nil
	}
}

// newestFirst is the order of every log page.
func newestFirst(a, b logView) int {
	return newerFirst(listKey{a.TimeMs, a.ID}, listKey{b.TimeMs, b.ID})
}

// scanRows bounds a text or attribute search, which no index serves: a list
// page reads at most the newest scanRows rows of each source after its cursor
// that match the other terms, as the facets count only facetRows. When the
// bound cuts a source short, nextCursor is the last row it read, so a page can
// have fewer rows than its limit, or none, and still name a next page.
const scanRows = 10_000

// listKey is where a row sorts in a list, newest first: a time, then an id.
type listKey struct {
	at int64
	id string
}

func newerFirst(a, b listKey) int { return cmp.Or(cmp.Compare(b.at, a.at), cmp.Compare(b.id, a.id)) }

// list is how a newest-first list reads one source. A list over many sources
// reads each source alone, so each query walks an index of its source in
// order and stops at the page's limit instead of sorting every row in range.
type list[T any] struct {
	// The table and its alias, as in FROM.
	table, alias string
	columns      string
	// The listKey of a row, in SQL.
	key   string
	order string
	term  func(*filter, term) string
}

// sourcePage is the rows of one source for a list page, newest first. cut is
// the last row read when the scan bound stopped the search before it read every row.
type sourcePage[T any] struct {
	rows []T
	cut  *listKey
}

// source reads fetch rows of one source. f holds the source, the range, and the cursor.
func (l list[T]) source(ctx context.Context, db platform.Querier, f *filter, terms []term, fetch int64,
	read func(*sql.Rows) (T, error)) (sourcePage[T], error) {
	var scanned []term
	for _, t := range terms {
		if t.kind == termText || t.kind == termAttribute {
			scanned = append(scanned, t)
		} else {
			f.push(l.term(f, t))
		}
	}
	from, where := l.table, f.clause()
	bounded, boundedBinds := where, len(f.binds)
	if len(scanned) > 0 {
		from = "(SELECT * FROM " + l.table + " WHERE " + where + " ORDER BY " + l.order +
			" LIMIT " + strconv.Itoa(scanRows) + ") " + l.alias
		f = &filter{binds: f.binds}
		for _, t := range scanned {
			f.push(l.term(f, t))
		}
		where = f.clause()
	}
	var page sourcePage[T]
	if err := eachRow(ctx, db, "SELECT "+l.columns+" FROM "+from+" WHERE "+where+" ORDER BY "+l.order+
		" LIMIT "+strconv.FormatInt(fetch, 10), f.binds, func(rows *sql.Rows) error {
		row, err := read(rows)
		page.rows = append(page.rows, row)
		return err
	}); err != nil {
		return page, err
	}
	if len(scanned) == 0 || int64(len(page.rows)) == fetch {
		return page, nil
	}
	// The last row read, and whether a row follows it.
	var last []listKey
	err := eachRow(ctx, db, "SELECT "+l.key+" FROM "+l.table+" WHERE "+bounded+" ORDER BY "+l.order+
		" LIMIT 2 OFFSET "+strconv.Itoa(scanRows-1), f.binds[:boundedBinds], func(rows *sql.Rows) error {
		var key listKey
		err := rows.Scan(&key.at, &key.id)
		last = append(last, key)
		return err
	})
	if len(last) == 2 {
		page.cut = &last[0]
	}
	return page, err
}

// mergePages makes one list page of the pages of its sources. Each source read
// the newest limit + 1 rows after the cursor, so the newest of them all are the
// page. A source that the scan bound cut has no rows known older than its
// cut, so the page ends at the newest cut, and the next page starts there.
func mergePages[T any](paging app.Paging, pages []sourcePage[T], key func(T) listKey) app.Paged[T] {
	var rows []T
	var cut *listKey
	for _, page := range pages {
		rows = append(rows, page.rows...)
		if page.cut != nil && (cut == nil || newerFirst(*page.cut, *cut) < 0) {
			cut = page.cut
		}
	}
	slices.SortFunc(rows, func(a, b T) int { return newerFirst(key(a), key(b)) })
	cursor := func(row T) app.Cursor { k := key(row); return app.IntCursor(k.at, k.id) }
	if cut == nil {
		return app.Finish(paging, rows, cursor)
	}
	known := 0
	for known < len(rows) && newerFirst(key(rows[known]), *cut) <= 0 {
		known++
	}
	if int64(known) > paging.Limit {
		return app.Finish(paging, rows[:known], cursor)
	}
	next := app.IntCursor(cut.at, cut.id).Encode()
	return app.Paged[T]{Items: append([]T{}, rows[:known]...), NextCursor: &next}
}

type levelCount struct {
	Level string `json:"level"`
	Count int64  `json:"count"`
}

type serviceCount struct {
	Service string `json:"service"`
	Count   int64  `json:"count"`
}

type facetsView struct {
	Levels   []levelCount   `json:"levels"`
	Services []serviceCount `json:"services"`
	// True when the search has more rows than facetRows and the counts cover only the newest of them.
	Capped bool `json:"capped"`
}

func logFacets(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		member, err := a.RequireMember(r)
		if err != nil {
			return err
		}
		params, err := parseLogParams(app.QueryOf(r))
		if err != nil {
			return err
		}
		scope, err := resolveLogScope(r, a, member, params, false)
		if err != nil {
			return err
		}
		levels := make([]levelCount, 0, len(levelNames))
		for _, name := range levelNames {
			levels = append(levels, levelCount{Level: name})
		}
		if len(scope.sources) == 0 {
			app.WriteJSON(w, http.StatusOK, facetsView{Levels: levels, Services: []serviceCount{}})
			return nil
		}
		f := scope.filter()
		rows, err := a.DB.QueryContext(r.Context(), "SELECT x.level, x.service, COUNT(*) AS n FROM "+
			"(SELECT l.level, l.service FROM logs l WHERE "+f.clause()+" ORDER BY l.time_ms DESC LIMIT "+strconv.Itoa(facetRows)+") x "+
			"GROUP BY x.level, x.service", f.binds...)
		if err != nil {
			return err
		}
		defer rows.Close()
		byService := map[string]int64{}
		var total int64
		for rows.Next() {
			var level, service string
			var n int64
			if err := rows.Scan(&level, &service, &n); err != nil {
				return err
			}
			total += n
			for index := range levels {
				if levels[index].Level == level {
					levels[index].Count += n
				}
			}
			byService[service] += n
		}
		if err := rows.Err(); err != nil {
			return err
		}
		services := make([]serviceCount, 0, len(byService))
		for service, count := range byService {
			services = append(services, serviceCount{service, count})
		}
		sort.Slice(services, func(i, j int) bool {
			if services[i].Count != services[j].Count {
				return services[i].Count > services[j].Count
			}
			return services[i].Service < services[j].Service
		})
		if len(services) > topServices {
			services = services[:topServices]
		}
		app.WriteJSON(w, http.StatusOK, facetsView{Levels: levels, Services: services, Capped: total >= facetRows})
		return nil
	}
}

type logDetailView struct {
	logView
	Attributes storedJSON `json:"attributes"`
	Resource   storedJSON `json:"resource"`
}

// logDetail is 404 for another workspace's log or a deleted source's.
func logDetail(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		member, err := a.RequireMember(r)
		if err != nil {
			return err
		}
		var attributesJSON, resourceJSON, sourceName, projectID string
		row := a.DB.QueryRowContext(r.Context(), "SELECT "+logColumns+", l.attributes_json, l.resource_json, s.name AS source_name, s.project_id "+
			"FROM logs l JOIN telemetry_sources s ON s.id = l.source_id JOIN projects p ON p.id = s.project_id "+
			"WHERE l.id = $1 AND p.workspace_id = $2 AND s.deleted_at IS NULL", r.PathValue("id"), member.WorkspaceID.String())
		view, err := scanLog(row, nil, &attributesJSON, &resourceJSON, &sourceName, &projectID)
		if errors.Is(err, sql.ErrNoRows) {
			return app.NotFound()
		}
		if err != nil {
			return err
		}
		if err := requireVisible(member, projectID); err != nil {
			return err
		}
		view.SourceName = sourceName
		app.WriteJSON(w, http.StatusOK, logDetailView{logView: view, Attributes: storedJSON(attributesJSON), Resource: storedJSON(resourceJSON)})
		return nil
	}
}
