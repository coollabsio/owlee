package insights

import (
	"context"
	"strconv"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// SeedDemo writes the demo site, page views, and short links for `owlee seed`. (insights::seed_demo)
func SeedDemo(ctx context.Context, a *app.App, scope app.DemoScope) error {
	db := a.DB
	now := nowSecs()
	salt, err := saltOf(a).forTime(ctx, db, now)
	if err != nil {
		return err
	}
	siteID := platform.NewID().String()
	if _, err := db.ExecContext(ctx,
		"INSERT INTO insight_sites (id, project_id, public_id, name, domain, color, public_slug, public_enabled, public_threshold, public_sections, created_at) "+
			"VALUES ($1, $2, $3, $4, $5, $6, $7, 1, 1, $8, $9)",
		siteID, scope.WebsiteProjectID.String(), "pub_coollabs_demo", "coolLabs website", "coolify.io", "#4f46e5", "coollabs",
		`["pageviews","visitors","path","referrer","country","browser","os","device"]`, now); err != nil {
		return err
	}
	for _, domain := range []string{"coolify.io", "owlee.test"} {
		if _, err := db.ExecContext(ctx,
			"INSERT INTO domains (id, workspace_id, domain, verify_token, verified, verified_at, created_at) VALUES ($1, $2, $3, $4, 1, $5, $5)",
			platform.NewID().String(), scope.WorkspaceID.String(), domain, platform.GenerateToken(), now); err != nil {
			return err
		}
	}
	hostID := platform.NewID().String()
	if _, err := db.ExecContext(ctx,
		"INSERT INTO insight_link_hosts (id, workspace_id, site_id, hostname, note, enabled, created_at) VALUES ($1, $2, $3, $4, $5, 1, $6)",
		hostID, scope.WorkspaceID.String(), siteID, "go.owlee.test", "Demo short domain. On this server, open /go/{slug}.", now); err != nil {
		return err
	}
	coolify, err := seedLink(ctx, db, scope.WebsiteProjectID, hostID, "coolify", "https://coolify.io", now)
	if err != nil {
		return err
	}
	docs, err := seedLink(ctx, db, scope.APIProjectID, hostID, "docs", "https://coolify.io/docs", now)
	if err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx,
		"UPDATE insight_links SET public_enabled = 1, public_threshold = 1, public_slug = $1 WHERE id = $2",
		"coolify-link", coolify); err != nil {
		return err
	}

	paths := []string{"/docs", "/", "/docs/installation", "/blog/self-hosting"}
	referrers := []*string{nil, ptr("github.com"), ptr("news.ycombinator.com"), ptr("google.com")}
	countries := []string{"US", "DE", "NL", "JP"}
	browsers := [][3]string{{"Chrome", "macOS", "Desktop"}, {"Firefox", "Linux", "Desktop"}, {"Safari", "iOS", "Mobile"}}
	visitors := []string{"203.0.113.10", "203.0.113.11", "203.0.113.12", "203.0.113.13", "198.51.100.8"}
	agents := []string{
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 14_5) AppleWebKit/537.36 Chrome/128.0.0.0 Safari/537.36",
		"Mozilla/5.0 (X11; Linux x86_64; rv:128.0) Gecko/20100101 Firefox/128.0",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 Version/17.5 Mobile/15E148 Safari/604.1",
	}

	for dayIndex := int64(0); dayIndex < 14; dayIndex++ {
		base := now - (13-dayIndex)*86_400
		for index, path := range paths {
			visitor := index % len(visitors)
			browser := browsers[visitor%len(browsers)]
			timestamp := base - 4*3_600 + int64(index)*1_800
			session := sessionID(salt, siteID, visitors[visitor], agents[visitor%len(agents)], timestamp)
			if _, err := record(ctx, db, incoming{
				siteID: &siteID, timestamp: timestamp, eventType: "pageview", sessionID: ptr(session),
				pathname: ptr(path), title: ptr("coolLabs " + path), hostname: ptr("coolify.io"),
				utm:      [5]*string{ptr("github")},
				referrer: referrers[index], country: ptr(countries[index]),
				browser: ptr(browser[0]), os: ptr(browser[1]), device: ptr(browser[2]),
				screen: ptr("1440x900"), language: ptr("en-US"),
			}); err != nil {
				return err
			}
			if index != 0 {
				continue
			}
			if _, err := record(ctx, db, incoming{
				siteID: &siteID, timestamp: timestamp + 2, eventType: "signup", sessionID: ptr(session),
				pathname: ptr(path), country: ptr(countries[index]),
				browser: ptr(browser[0]), os: ptr(browser[1]), device: ptr(browser[2]),
				metadata: ptr(`{"plan":"hobby"}`),
				data:     []dataValue{{key: "plan", stringValue: "hobby", dataType: typeString}},
			}); err != nil {
				return err
			}
			if _, err := record(ctx, db, incoming{
				siteID: &siteID, timestamp: timestamp + 3, eventType: "performance", sessionID: ptr(session),
				pathname: ptr(path), device: ptr(browser[2]),
				vitals: vitals{
					LCP: ptr(1800.0 + float64(dayIndex)*20.0), INP: ptr(120.0), CLS: ptr(0.04), FCP: ptr(900.0), TTFB: ptr(180.0),
				},
			}); err != nil {
				return err
			}
		}
		clickSession := sessionID(salt, coolify, visitors[int(dayIndex)%len(visitors)], agents[0], base)
		if _, err := record(ctx, db, incoming{
			linkID: &coolify, timestamp: base - 3_600, eventType: "click", sessionID: ptr(clickSession),
			referrer: ptr("github.com"), country: ptr(countries[int(dayIndex)%len(countries)]),
			browser: ptr("Chrome"), os: ptr("macOS"), device: ptr("Desktop"),
		}); err != nil {
			return err
		}
		if dayIndex%2 == 0 {
			if _, err := record(ctx, db, incoming{
				linkID: &docs, timestamp: base - 1_800, eventType: "click",
				sessionID: ptr(sessionID(salt, docs, visitors[1], agents[1], base)),
				referrer:  ptr("google.com"), country: ptr("DE"),
				browser: ptr("Firefox"), os: ptr("Linux"), device: ptr("Desktop"),
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

func seedLink(ctx context.Context, db *platform.Database, projectID platform.ID, hostID, slug, destination string, now int64) (string, error) {
	id := platform.NewID().String()
	_, err := db.ExecContext(ctx,
		"INSERT INTO insight_links (id, project_id, host_id, slug, destination, redirect_type, enabled, public_slug, public_sections, created_at) "+
			"VALUES ($1, $2, $3, $4, $5, $6, 1, $7, $8, $9)",
		id, projectID.String(), hostID, slug, destination, "temporary", slug+"-public",
		`["clicks","visitors","referrer","country","browser","os","device"]`, now)
	return id, err
}

func ptr[T any](value T) *T { return &value }

// SampleTraffic adds live visitors and conversions to the existing demo site.
func SampleTraffic(ctx context.Context, a *app.App, site, link string, now platform.TimestampMillis) error {
	at := now.Millis() / 1000
	salt, err := saltOf(a).forTime(ctx, a.DB, at)
	if err != nil {
		return err
	}
	intake := &intakeSite{id: site}
	if err := a.DB.QueryRowContext(ctx, "SELECT daily_quota FROM insight_sites WHERE id=$1", site).Scan(&intake.dailyQuota); err != nil {
		return err
	}
	var events []incoming
	for i, path := range []string{"/", "/pricing", "/docs", "/checkout", "/docs/installation"} {
		ts := at - int64(20+i*32)
		browser := []string{"Firefox", "Safari", "Chrome"}[i%3]
		ip := "192.0.2." + strconv.Itoa(1+i)
		session := sessionID(salt, site, ip, browser, ts)
		event := incoming{siteID: &site, timestamp: ts, eventType: "pageview", sessionID: &session, pathname: &path,
			title: ptr("Demo " + path), hostname: ptr("coolify.io"), browser: &browser, country: ptr([]string{"DE", "US", "JP"}[i%3]),
			device: ptr("Desktop"), os: ptr("macOS"), language: ptr("en-US"), referrer: ptr("github.com"), screen: ptr("1440x900")}
		events = append(events, event)
		event.eventType = "performance"
		event.timestamp++
		event.vitals = vitals{LCP: ptr(1200 + float64(i)*260), INP: ptr(96.0), CLS: ptr(0.03), FCP: ptr(800.0), TTFB: ptr(105.0)}
		events = append(events, event)
		event.vitals = vitals{}
		event.eventType = "signup"
		event.timestamp += 8
		event.metadata = ptr(`{"plan":"pro"}`)
		event.data = []dataValue{{key: "plan", stringValue: "pro", dataType: typeString}}
		events = append(events, event)
		clickSession := sessionID(salt, link, ip, browser, ts)
		if _, err := record(ctx, a.DB, incoming{linkID: &link, timestamp: ts, eventType: "click", sessionID: &clickSession, referrer: event.referrer, country: event.country, browser: &browser, os: event.os, device: event.device}); err != nil {
			return err
		}
	}
	results, err := recordAll(ctx, a.DB, intake, events)
	if err != nil {
		return err
	}
	for _, result := range results {
		if result.err != nil {
			return result.err
		}
	}
	_, err = a.DB.ExecContext(ctx, `INSERT INTO insight_flags (id,site_id,key,description,active,rules,created_at,updated_at)
 VALUES ($1,$2,'demo-checkout','Preview the new checkout',1,$3,$4,$4) ON CONFLICT (site_id,key) DO NOTHING`,
		platform.NewID(), site, `{"conditions":[{"rollout_percentage":50}]}`, at)
	if err != nil {
		return err
	}
	var calls []flagCall
	for _, value := range []string{"true", "false", "true"} {
		calls = append(calls, flagCall{siteID: site, key: "demo-checkout", value: value, at: at})
	}
	results, err = recordFlagCalls(ctx, a.DB, intake, calls)
	if err != nil {
		return err
	}
	for _, result := range results {
		if result.err != nil {
			return result.err
		}
	}
	return nil
}
