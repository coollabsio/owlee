package insights_test

import (
	"context"
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/coollabsio/owlee/internal/apptest"
	"github.com/coollabsio/owlee/internal/insights"
)

// eventsByDay is what a breakdown card must show for the events of whole UTC
// days: the events of each value, and its visitors of each day, added up.
func eventsByDay(t *testing.T, env *apptest.Env, owner, id, eventType, column string, firstDay, lastDay int64) string {
	t.Helper()
	rows, err := env.App.DB.QueryContext(context.Background(),
		"SELECT value, CAST(SUM(events) AS BIGINT), CAST(SUM(visitors) AS BIGINT) FROM ( "+
			"SELECT "+column+" AS value, COUNT(*) AS events, COUNT(DISTINCT session_id) AS visitors FROM insight_events "+
			"WHERE "+owner+" = $1 AND event_type = $2 AND timestamp >= $3 AND timestamp < $4 AND "+column+" IS NOT NULL "+
			"GROUP BY "+column+", timestamp - timestamp % 86400 "+
			") days GROUP BY value ORDER BY SUM(events) DESC, value LIMIT 50",
		id, eventType, firstDay, lastDay+86_400)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []any{}
	for rows.Next() {
		var label string
		var count, visitors int64
		if err := rows.Scan(&label, &count, &visitors); err != nil {
			t.Fatal(err)
		}
		out = append(out, m{"label": label, "count": count, "visitors": visitors})
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return jsonText(t, m{"rows": out})
}

func TestBreakdownCardsCountTheEventsOfWholeDays(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		site := createSite(t, env, &editor, unique("cards")+".test")
		link := createLink(t, env, &editor, unique("go")+".cards.test", unique("cards"))
		siteID, linkID := site["id"].(string), link["id"].(string)
		ctx := context.Background()
		now := time.Now().Unix()
		today := now - now%86_400

		random := rand.New(rand.NewPCG(7, 11))
		pick := func(values ...string) string { return values[random.IntN(len(values))] }
		// Five days, today is the last. Few visitors and few values, so a visitor
		// has the same value more than once a day and comes back on other days.
		at := func() int64 {
			start := today - int64(random.IntN(5))*86_400
			return start + random.Int64N(min(now-start, 86_400-1)+1)
		}
		for range 300 {
			if err := insights.Store(ctx, env.App.DB, insights.StoredEvent{
				Site: siteID, Type: pick("pageview", "pageview", "pageview", "signup"), At: at(),
				Session: "site-" + siteID + "-" + pick("a", "b", "c", "d", "e", "f"),
				Path:    pick("/", "/docs", "/pricing", "/blog", "/changelog"), Referrer: pick("", "github.com", "news.ycombinator.com"),
				Country: pick("HU", "DE", "US"), Browser: pick("Chrome", "Firefox", "Safari"),
				OS: pick("macOS", "Windows", "Linux"), Device: pick("desktop", "mobile"),
			}); err != nil {
				t.Fatal(err)
			}
		}
		for range 200 {
			if err := insights.Store(ctx, env.App.DB, insights.StoredEvent{
				Link: linkID, Type: "click", At: at(), Session: "link-" + linkID + "-" + pick("a", "b", "c", "d", "e"),
				Referrer: pick("", "github.com", "x.com", "reddit.com"), Country: pick("HU", "DE", "US"),
				Browser: pick("Chrome", "Firefox", "Safari"), OS: pick("macOS", "Windows", "Linux"), Device: pick("desktop", "mobile"),
			}); err != nil {
				t.Fatal(err)
			}
		}

		cards := []struct{ route, owner, id, eventType string }{
			{"/api/sites/" + siteID, "site_id", siteID, "pageview"},
			{"/api/links/" + linkID, "link_id", linkID, "click"},
		}
		columns := []struct{ dimension, column string }{
			{"path", "pathname"}, {"referrer", "referrer_domain"}, {"country", "country"},
			{"browser", "browser"}, {"os", "os"}, {"device", "device"},
		}
		// The second window starts and ends inside a day. It shows all of the
		// three days it touches, and not the day before or today.
		windows := []struct {
			query             string
			firstDay, lastDay int64
		}{
			{"", today - 4*86_400, today},
			{fmt.Sprintf("?from=%d&to=%d", today-3*86_400+13*3600, today-86_400+5*3600), today - 3*86_400, today - 86_400},
		}
		for _, card := range cards {
			for _, column := range columns {
				if card.owner == "link_id" && column.dimension == "path" {
					continue
				}
				for _, window := range windows {
					want := eventsByDay(t, env, card.owner, card.id, card.eventType, column.column, window.firstDay, window.lastDay)
					got := expect(t, call(t, env, &editor, "GET", card.route+"/breakdown/"+column.dimension+window.query, nil), 200)
					if got.body != want || want == `{"rows":[]}` {
						t.Fatalf("%s %s%s:\n got %s\nwant %s", card.owner, column.dimension, window.query, got.body, want)
					}
				}
			}
		}
		// A visitor who comes back on another day counts again, so a value can
		// have more visitors than the site had in all.
		var visitors int64
		if err := env.App.DB.QueryRowContext(ctx,
			"SELECT CAST(COUNT(DISTINCT session_id) AS BIGINT) FROM insight_events WHERE site_id = $1", siteID).Scan(&visitors); err != nil {
			t.Fatal(err)
		}
		devices := expect(t, call(t, env, &editor, "GET", "/api/sites/"+siteID+"/breakdown/device", nil), 200).object(t)
		if top := devices["rows"].([]any)[0].(map[string]any); top["visitors"].(float64) <= float64(visitors) {
			t.Fatalf("%v has %v visitors, and the site had %d", top["label"], top["visitors"], visitors)
		}
	})
}

// An SDK that was offline sends an event days later. The cards must not
// depend on which event the server got first.
func TestBreakdownCardsDoNotDependOnTheOrderOfArrival(t *testing.T) {
	const firefox = "Mozilla/5.0 (X11; Linux x86_64; rv:130.0) Gecko/20100101 Firefox/130.0"
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		now := time.Now().UTC()
		type visit struct {
			agent, path, referrer string
			daysAgo               int
		}
		visits := []visit{
			{browser, "/pricing", "https://github.com/coollabsio", 0},
			{browser, "/pricing", "", 0},
			{firefox, "/pricing", "", 0},
			{browser, "/docs", "", 2},
			{browser, "/pricing", "", 2},
			{browser, "/docs", "", 2},
		}
		dimensions := []string{"path", "referrer", "country", "browser", "os", "device"}
		cards := func(order []visit) map[string]string {
			domain := unique("order") + ".test"
			site := createSite(t, env, &editor, domain)
			for _, visit := range order {
				properties := m{"$current_url": "https://" + domain + visit.path}
				if visit.referrer != "" {
					properties["$referrer"] = visit.referrer
				}
				expect(t, call(t, env, nil, "POST", "/api/posthog/i/v1/analytics/events", m{
					"created_at": now.Format(time.RFC3339),
					"batch": []any{m{"event": "$pageview", "timestamp": now.AddDate(0, 0, -visit.daysAgo).Format(time.RFC3339),
						"properties": properties}},
				}, "Origin", "https://"+domain, "Authorization", "Bearer "+site["public_id"].(string), "User-Agent", visit.agent), 200)
			}
			out := map[string]string{}
			for _, dimension := range dimensions {
				out[dimension] = expect(t, call(t, env, &editor, "GET", "/api/sites/"+site["id"].(string)+"/breakdown/"+dimension, nil), 200).body
			}
			return out
		}
		inOrder := cards(visits)
		lateFirst := cards(append(append([]visit{}, visits[3:]...), visits[:3]...))
		reversed := cards([]visit{visits[5], visits[4], visits[3], visits[2], visits[1], visits[0]})
		for _, dimension := range dimensions {
			if lateFirst[dimension] != inOrder[dimension] || reversed[dimension] != inOrder[dimension] {
				t.Fatalf("%s: in order %s, late events first %s, reversed %s", dimension, inOrder[dimension], lateFirst[dimension], reversed[dimension])
			}
		}
		// /pricing has two visitors today and one two days ago.
		for dimension, want := range map[string]string{
			"path":     `{"rows":[{"count":4,"label":"/pricing","visitors":3},{"count":2,"label":"/docs","visitors":1}]}`,
			"referrer": `{"rows":[{"count":1,"label":"github.com","visitors":1}]}`,
			"browser":  `{"rows":[{"count":5,"label":"Chrome","visitors":2},{"count":1,"label":"Firefox","visitors":1}]}`,
		} {
			if inOrder[dimension] != want {
				t.Fatalf("%s: %s", dimension, inOrder[dimension])
			}
		}
	})
}
