package errortrack_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/coollabsio/owlee/internal/apptest"
	"github.com/coollabsio/owlee/internal/platform"
)

// posthogSite makes a site in the session's first project and returns its id,
// public id and domain.
func posthogSite(t *testing.T, env *apptest.Env, session *apptest.Session) (string, string, string) {
	t.Helper()
	domain := "ph-" + hexID()[:12] + ".test"
	created := sendJSON(t, env, session, "POST", "/api/sites",
		fmt.Sprintf(`{"project_id":%q,"name":"Shop","domain":%q}`, session.ProjectID, domain))
	if created.status != 201 {
		t.Fatalf("create site: %d %s", created.status, created.body)
	}
	view := created.json(t)
	return text(view, "id"), text(view, "public_id"), domain
}

func linkErrors(t *testing.T, env *apptest.Env, session *apptest.Session, siteID, body string) reply {
	t.Helper()
	return sendJSON(t, env, session, "PUT", "/api/sites/"+siteID+"/posthog-errors", body)
}

// exception is a posthog-js `$exception` event: a TypeError thrown while
// handling a failed fetch, outermost first.
func exception(uuid string) map[string]any {
	return map[string]any{
		"event":     "$exception",
		"uuid":      uuid,
		"timestamp": time.Now().UTC().Format(time.RFC3339),
		"properties": map[string]any{
			"distinct_id":      "user-7",
			"$session_id":      "0192f3a4-session",
			"$lib":             "web",
			"$lib_version":     "1.200.0",
			"$app_version":     "shop@2.1.0",
			"$exception_level": "fatal",
			"$current_url":     "https://shop.test/cart",
			"$browser":         "Firefox",
			"$os":              "Linux",
			"$exception_list": []any{
				map[string]any{
					"type": "TypeError", "value": "cart is undefined",
					"mechanism": map[string]any{"handled": false, "synthetic": false},
					"stacktrace": map[string]any{"type": "raw", "frames": []any{
						map[string]any{"platform": "web:javascript", "filename": "https://shop.test/assets/app.js", "function": "main", "lineno": 3, "colno": 9, "in_app": true},
						map[string]any{"platform": "web:javascript", "filename": "https://shop.test/assets/cart.js", "function": "renderCart", "lineno": 41, "colno": 7, "in_app": true},
					}},
				},
				map[string]any{"type": "NetworkError", "value": "fetch failed", "mechanism": map[string]any{"handled": true}},
			},
		},
	}
}

func capture(t *testing.T, env *apptest.Env, publicID, domain string, events ...any) reply {
	t.Helper()
	return send(t, env, nil, "POST", "/api/posthog/batch", encode(map[string]any{"api_key": publicID, "batch": events}),
		"Content-Type", "application/json", "Origin", "https://"+domain,
		"User-Agent", "Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0")
}

func analyticsEvents(t *testing.T, env *apptest.Env, siteID string) int64 {
	t.Helper()
	return count(t, env, "SELECT CAST(COUNT(*) AS BIGINT) FROM insight_events WHERE site_id = $1", siteID)
}

func newUUID() string { return platform.NewID().String() }

func TestAPostHogExceptionBecomesAnIssueOfTheLinkedApp(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		target := createApp(t, env, &session, "Shop")
		siteID, publicID, domain := posthogSite(t, env, &session)
		config := get(t, env, nil, "/api/posthog/array/"+publicID+"/config").json(t)
		same(t, at(config, "autocaptureExceptions"), `false`)
		same(t, at(config, "errorTracking"), `null`)

		linked := linkErrors(t, env, &session, siteID, fmt.Sprintf(`{"posthog_error_app_id":%q}`, target.id))
		equal(t, linked.status, 200)
		equal(t, text(linked.json(t), "posthog_error_app_id"), target.id)
		config = get(t, env, nil, "/api/posthog/array/"+publicID+"/config").json(t)
		same(t, at(config, "autocaptureExceptions"), `true`)
		same(t, at(config, "errorTracking"), `{"autocaptureExceptions":true,"suppressionRules":[]}`)

		id := newUUID()
		pageview := map[string]any{"event": "$pageview", "properties": map[string]any{"$current_url": "https://" + domain + "/cart"}}
		equal(t, capture(t, env, publicID, domain, exception(id), pageview).status, 200)

		// The page view is analytics, the exception is not.
		equal(t, analyticsEvents(t, env, siteID), int64(1))
		issue := firstIssue(t, env, &session, target.id)
		equal(t, text(issue, "title"), "TypeError: cart is undefined")
		equal(t, text(issue, "culprit"), "renderCart")
		equal(t, text(issue, "level"), "fatal")
		equal(t, text(issue, "platform"), "javascript")

		event := get(t, env, &session, "/api/error-events/"+strings.ReplaceAll(id, "-", "")).json(t)
		equal(t, text(event, "release"), "shop@2.1.0")
		same(t, at(event, "user"), `{"id":"user-7"}`)
		same(t, at(event, "sdk"), `{"name":"web","version":"1.200.0"}`)
		same(t, at(event, "tags"), `[{"key":"posthog_replay_id","value":"0192f3a4-session"}]`)
		equal(t, text(event, "request", "url"), "https://shop.test/cart")
		// Sentry names the cause first and the thrown error last.
		equal(t, text(event, "exceptions", 0, "type"), "NetworkError")
		equal(t, text(event, "exceptions", 1, "type"), "TypeError")
		same(t, at(event, "exceptions", 1, "handled"), `false`)
		same(t, at(event, "exceptions", 1, "frames", 1, "function"), `"renderCart"`)
		same(t, at(event, "exceptions", 1, "frames", 1, "lineno"), `41`)
		same(t, at(event, "exceptions", 1, "frames", 1, "inApp"), `true`)

		// A resend of the batch is the same event.
		equal(t, capture(t, env, publicID, domain, exception(id)).status, 200)
		equal(t, storedEvents(t, env, target.id), int64(1))
	})
}

func TestWithoutALinkAPostHogExceptionIsDropped(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		target := createApp(t, env, &session, "Shop")
		siteID, publicID, domain := posthogSite(t, env, &session)
		equal(t, capture(t, env, publicID, domain, exception(newUUID())).status, 200)
		equal(t, storedEvents(t, env, target.id), int64(0))
		equal(t, analyticsEvents(t, env, siteID), int64(0))

		// Deleting the linked app turns the link off.
		equal(t, linkErrors(t, env, &session, siteID, fmt.Sprintf(`{"posthog_error_app_id":%q}`, target.id)).status, 200)
		equal(t, send(t, env, &session, "DELETE", "/api/error-apps/"+target.id, nil).status, 200)
		same(t, at(get(t, env, &session, "/api/sites/"+siteID).json(t), "posthog_error_app_id"), `null`)
		equal(t, capture(t, env, publicID, domain, exception(newUUID())).status, 200)
	})
}

func TestASiteCannotNameAnErrorAppItsCallerCannotSee(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		other := env.EditorSession(t)
		foreign := createApp(t, env, &other, "Theirs")
		siteID, _, _ := posthogSite(t, env, &session)
		problem(t, linkErrors(t, env, &session, siteID, fmt.Sprintf(`{"posthog_error_app_id":%q}`, foreign.id)), 404, "not_found")
		problem(t, linkErrors(t, env, &session, siteID, `{"posthog_error_app_id":"nope"}`), 404, "not_found")
		// Another workspace cannot reach the site either.
		own := createApp(t, env, &session, "Mine")
		problem(t, linkErrors(t, env, &other, siteID, fmt.Sprintf(`{"posthog_error_app_id":%q}`, own.id)), 404, "not_found")

		// A token limited to the site's project does not reach an app of another project.
		second := project(t, env, &session, "Second")
		hidden := sendJSON(t, env, &session, "POST", "/api/error-apps",
			fmt.Sprintf(`{"name":"Hidden","platform":"php","project_id":%q}`, second))
		equal(t, hidden.status, 200)
		secret := token(t, env, &session, `["insights:write"]`, fmt.Sprintf(`{"projects":[%q],"error_apps":[]}`, session.ProjectID))
		withToken := func(appID string) reply {
			return send(t, env, nil, "PUT", "/api/sites/"+siteID+"/posthog-errors", []byte(fmt.Sprintf(`{"posthog_error_app_id":%q}`, appID)),
				"Content-Type", "application/json", "Authorization", "Bearer "+secret)
		}
		problem(t, withToken(text(hidden.json(t), "id")), 404, "not_found")
		equal(t, withToken(own.id).status, 200)

		same(t, at(get(t, env, &session, "/api/sites/"+siteID).json(t), "posthog_error_app_id"), fmt.Sprintf("%q", own.id))
		equal(t, linkErrors(t, env, &session, siteID, `{"posthog_error_app_id":null}`).status, 200)
		same(t, at(get(t, env, &session, "/api/sites/"+siteID).json(t), "posthog_error_app_id"), `null`)
	})
}

func TestTheLinkedAppsCapAndFiltersApplyToPostHogExceptions(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		target := createApp(t, env, &session, "Shop")
		siteID, publicID, domain := posthogSite(t, env, &session)
		equal(t, linkErrors(t, env, &session, siteID, fmt.Sprintf(`{"posthog_error_app_id":%q}`, target.id)).status, 200)
		equal(t, sendJSON(t, env, &session, "PUT", "/api/error-apps/"+target.id+"/quota", `{"daily_quota":1}`).status, 200)
		equal(t, sendJSON(t, env, &session, "PUT", "/api/error-apps/"+target.id+"/protection",
			`{"allowedDomains":[],"inboundFilters":["localhost"],"spikeProtection":false}`).status, 200)

		local := exception(newUUID())
		local["properties"].(map[string]any)["$current_url"] = "http://localhost:3000/"
		// The refused events do not fail the batch, and the page view is stored.
		pageview := map[string]any{"event": "$pageview", "properties": map[string]any{"$current_url": "https://" + domain + "/"}}
		equal(t, capture(t, env, publicID, domain, local, exception(newUUID()), exception(newUUID()), pageview).status, 200)
		equal(t, storedEvents(t, env, target.id), int64(1))
		equal(t, analyticsEvents(t, env, siteID), int64(1))
		counts := intake(t, env, &session, target.id)
		same(t, at(counts, "stored"), `1`)
		same(t, at(counts, "dropped"), `2`)
		equal(t, text(counts, "last_drop", "reason"), "daily_quota")

		// A batch of refused exceptions alone still answers 200.
		equal(t, capture(t, env, publicID, domain, exception(newUUID())).status, 200)
		equal(t, storedEvents(t, env, target.id), int64(1))
	})
}
