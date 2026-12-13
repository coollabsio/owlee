package telemetry

import (
	"cmp"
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
	f.push("l.time_ms >= " + f.int(s.from))
	if s.to != nil {
		f.push("l.time_ms <= " + f.int(*s.to))
	}
	for _, t := range s.terms {
		f.push(logTerm(f, t))
	}
	return f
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
		f := scope.filter()
		order := "l.time_ms DESC, l.id DESC"
		var limit int64
		if after != nil {
			// By id, the order rows were stored in, so the cursor never skips rows of a burst.
			f.push("l.id > " + f.text(*after))
			order = "l.id ASC"
			limit = logPage + 1
		} else {
			timeMs, id, ok, err := paging.IntAfter()
			if err != nil {
				return err
			}
			if ok {
				time := f.int(timeMs)
				id := f.text(id)
				f.push("(l.time_ms < " + time + " OR (l.time_ms = " + time + " AND l.id < " + id + "))")
			}
			limit = paging.Fetch()
		}
		rows, err := a.DB.QueryContext(r.Context(), "SELECT "+logColumns+" FROM logs l WHERE "+f.clause()+
			" ORDER BY "+order+" LIMIT "+strconv.FormatInt(limit, 10), f.binds...)
		if err != nil {
			return err
		}
		defer rows.Close()
		items := []logView{}
		for rows.Next() {
			item, err := scanLog(rows, scope.sources)
			if err != nil {
				return err
			}
			items = append(items, item)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if after != nil {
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
		tailCursor := startCursor
		for _, item := range items {
			tailCursor = max(tailCursor, item.ID)
		}
		paged := app.Finish(paging, items, func(item logView) app.Cursor { return app.IntCursor(item.TimeMs, item.ID) })
		app.WriteJSON(w, http.StatusOK, logPageView{Items: paged.Items, NextCursor: paged.NextCursor, TailCursor: tailCursor})
		return nil
	}
}

// newestFirst is the order of every log page.
func newestFirst(a, b logView) int {
	return cmp.Or(cmp.Compare(b.TimeMs, a.TimeMs), cmp.Compare(b.ID, a.ID))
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
