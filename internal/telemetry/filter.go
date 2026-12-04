package telemetry

import (
	"context"
	"strconv"
	"strings"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// What the log and trace searches share: the visible sources, the time range,
// and a WHERE clause with bound values. No user text goes into the SQL string.

// visibleSources maps the live sources the member can see under the
// `?project=` filter, id to name. A project the member cannot see is 404.
func visibleSources(ctx context.Context, a *app.App, member *app.Member, project app.ProjectFilter) (map[string]string, error) {
	projects, err := project.Resolve(ctx, a.DB, member)
	if err != nil {
		return nil, err
	}
	sources, err := listSources(ctx, a.DB, member.WorkspaceID, projects)
	if err != nil {
		return nil, err
	}
	names := make(map[string]string, len(sources))
	for _, source := range sources {
		names[source.id] = source.name
	}
	return names, nil
}

// timeRange reads from and to in Unix milliseconds. to defaults to now and from to defaultMs before it.
func timeRange(from, to *int64, defaultMs, maxMs int64) (int64, int64, error) {
	end := platform.Now().Millis()
	if to != nil {
		end = *to
	}
	start := end - defaultMs
	if from != nil {
		start = *from
	}
	if start > end {
		return 0, 0, app.Field("to", "The end must be after the start.")
	}
	if end-start > maxMs {
		return 0, 0, app.Field("to", "Use a time range of at most "+strconv.FormatInt(maxMs/86_400_000, 10)+" days.")
	}
	return start, end, nil
}

type filter struct {
	sql   []string
	binds []any
}

func (f *filter) bind(value any) string {
	f.binds = append(f.binds, value)
	return "$" + strconv.Itoa(len(f.binds))
}

func (f *filter) text(value string) string { return f.bind(value) }

func (f *filter) int(value int64) string { return f.bind(value) }

func (f *filter) push(condition string) { f.sql = append(f.sql, condition) }

// sources adds `column IN ($1, $2)` over the visible source ids. The caller
// returns early when there are none.
func (f *filter) sources(column string, sources map[string]string) {
	ids := make([]string, 0, len(sources))
	for id := range sources {
		ids = append(ids, f.text(id))
	}
	f.push(column + " IN (" + strings.Join(ids, ", ") + ")")
}

func (f *filter) clause() string { return strings.Join(f.sql, " AND ") }

// containsPattern is a LIKE pattern that matches text anywhere, for `ESCAPE '\'`.
func containsPattern(text string) string {
	var escaped strings.Builder
	escaped.WriteByte('%')
	for _, character := range text {
		if character == '\\' || character == '%' || character == '_' {
			escaped.WriteByte('\\')
		}
		escaped.WriteRune(character)
	}
	escaped.WriteByte('%')
	return escaped.String()
}
