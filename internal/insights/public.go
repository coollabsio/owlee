package insights

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

type publicResource struct {
	id, name, subtitle string
	threshold          int64
	sections           []string
}

func (p publicResource) shows(key string) bool { return contains(p.sections, key) }

// publicRequest runs the checks of a public stats route in the Rust order:
// the window parses, then the client bucket, then the resource lookup.
func (s *service) publicRequest(r *http.Request, find func(context.Context, platform.Querier, string) (publicResource, error)) (publicResource, rangeQuery, error) {
	window, err := parseRange(app.QueryOf(r))
	if err != nil {
		return publicResource{}, window, err
	}
	if decision := s.a.Limits.InsightsPublic.Check(app.ClientOf(s.a.Config, r).LimitKey); !decision.Allowed {
		return publicResource{}, window, app.Limited(decision.RetryAfterSecs)
	}
	resource, err := find(r.Context(), s.a.DB, r.PathValue("slug"))
	return resource, window, err
}

func (s *service) publicSiteOverview(w http.ResponseWriter, r *http.Request) error {
	resource, window, err := s.publicRequest(r, publicSite)
	if err != nil {
		return err
	}
	totals, err := siteTotals(r.Context(), s.a.DB, resource.id, window)
	if err != nil {
		return err
	}
	app.WriteJSON(w, http.StatusOK, publicOverview(resource, totals, "pageviews", "views"))
	return nil
}

func (s *service) publicLinkOverview(w http.ResponseWriter, r *http.Request) error {
	resource, window, err := s.publicRequest(r, publicLink)
	if err != nil {
		return err
	}
	totals, err := linkTotals(r.Context(), s.a.DB, resource.id, window)
	if err != nil {
		return err
	}
	app.WriteJSON(w, http.StatusOK, publicOverview(resource, totals, "clicks", "clicks"))
	return nil
}

func (s *service) publicSiteDimension(w http.ResponseWriter, r *http.Request) error {
	resource, window, err := s.publicRequest(r, publicSite)
	if err != nil {
		return err
	}
	return s.writeDimension(w, r, resource, siteValues, window)
}

func (s *service) publicLinkDimension(w http.ResponseWriter, r *http.Request) error {
	resource, window, err := s.publicRequest(r, publicLink)
	if err != nil {
		return err
	}
	return s.writeDimension(w, r, resource, linkValues, window)
}

func publicOverview(resource publicResource, totals obj, metric, seriesKey string) obj {
	show := func(key string, value any) any {
		if resource.shows(key) {
			return value
		}
		return nil
	}
	series := []any{}
	for _, item := range totals["series"].([]any) {
		point := item.(obj)
		series = append(series, obj{
			"day":      point["day"],
			seriesKey:  show(metric, point[seriesKey]),
			"visitors": show("visitors", point["visitors"]),
		})
	}
	return obj{
		"name":       resource.name,
		"subtitle":   resource.subtitle,
		"sections":   resource.sections,
		metric:       show(metric, totals[metric]),
		"visitors":   show("visitors", totals["visitors"]),
		"visits":     show("visitors", totals["visits"]),
		"bounces":    show("visitors", totals["bounces"]),
		"total_time": show("visitors", totals["total_time"]),
		"from":       totals["from"],
		"to":         totals["to"],
		"unit":       "day",
		"series":     series,
	}
}

var publicDimensions = []string{"path", "referrer", "country", "browser", "os", "device"}

func (s *service) writeDimension(w http.ResponseWriter, r *http.Request, resource publicResource, values valueTable, window rangeQuery) error {
	dimension := r.PathValue("dimension")
	if !contains(publicDimensions, dimension) || !resource.shows(dimension) {
		return app.NotFound()
	}
	b := resolveBounds(window.from, window.to, nowSecs())
	var other int64
	out := []any{}
	err := eachRow(r.Context(), s.a.DB, func(rows *sql.Rows) error {
		var label string
		var count int64
		if err := rows.Scan(&label, &count); err != nil {
			return err
		}
		if count < resource.threshold {
			other += count
		} else {
			out = append(out, obj{"label": label, "count": count})
		}
		return nil
	}, "SELECT value, CAST(SUM(count) AS BIGINT) AS total FROM "+values.table+" "+
		"WHERE "+values.owner+" = $1 AND dimension = $2 AND day BETWEEN $3 AND $4 "+
		"GROUP BY value ORDER BY total DESC LIMIT 50", resource.id, dimension, b.firstDay, b.lastDay)
	if err != nil {
		return err
	}
	if other > 0 {
		out = append(out, obj{"label": "Other", "count": other})
	}
	app.WriteJSON(w, http.StatusOK, obj{"rows": out})
	return nil
}

func publicSite(ctx context.Context, db platform.Querier, slug string) (publicResource, error) {
	var resource publicResource
	var sections string
	err := db.QueryRowContext(ctx,
		"SELECT id, name, domain, public_threshold, public_sections FROM insight_sites "+
			"WHERE public_slug = $1 AND public_enabled = 1", slug).
		Scan(&resource.id, &resource.name, &resource.subtitle, &resource.threshold, &sections)
	if errors.Is(err, sql.ErrNoRows) {
		return resource, app.NotFound()
	}
	resource.sections = parseSections(sections)
	return resource, err
}

func publicLink(ctx context.Context, db platform.Querier, slug string) (publicResource, error) {
	var resource publicResource
	var hostname, linkSlug, sections string
	err := db.QueryRowContext(ctx,
		"SELECT l.id, d.hostname, l.slug, l.public_threshold, l.public_sections FROM insight_links l "+
			"JOIN insight_link_hosts d ON d.id = l.host_id "+
			"WHERE l.public_slug = $1 AND l.public_enabled = 1", slug).
		Scan(&resource.id, &hostname, &linkSlug, &resource.threshold, &sections)
	if errors.Is(err, sql.ErrNoRows) {
		return resource, app.NotFound()
	}
	resource.name, resource.subtitle = hostname+"/"+linkSlug, "Short link"
	resource.sections = parseSections(sections)
	return resource, err
}
