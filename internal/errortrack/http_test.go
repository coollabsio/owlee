package errortrack_test

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coollabsio/owlee/internal/apptest"
)

func TestIngestGroupsEventsFromEveryRouteAndEncoding(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		equal(t, get(t, env, nil, "/api/error-apps").status, 401)

		session := env.EditorSession(t)
		target := createApp(t, env, &session, "Checkout")
		equal(t, text(target.view, "projectId"), session.ProjectID.String())
		dsn := text(target.view, "dsn")
		equal(t, dsn, "http://"+target.key+"@127.0.0.1/"+target.id)
		same(t, at(target.view, "lastEventAt"), `null`)
		same(t, at(target.view, "issueCount"), `0`)
		same(t, at(target.view, "eventCount"), `0`)

		ids := []string{hexID(), hexID(), hexID(), hexID()}
		first := send(t, env, nil, "POST", "/api/"+target.id+"/envelope/?sentry_key="+target.key,
			envelope(encode(sample(map[string]any{"event_id": ids[0]}))),
			"Content-Type", "application/x-sentry-envelope", "X-Sentry-Auth", target.auth())
		equal(t, first.status, 200)
		equal(t, first.body, `{"id":"`+ids[0]+`"}`)
		equal(t, first.header.Get("Content-Type"), "application/json")
		equal(t, first.header.Get("Access-Control-Allow-Origin"), "*")

		after := get(t, env, &session, "/api/error-apps/"+target.id).json(t)
		if text(after, "lastEventAt") == "" {
			t.Fatalf("lastEventAt is not set: %v", after)
		}
		same(t, at(after, "issueCount"), `1`)
		same(t, at(after, "eventCount"), `1`)
		same(t, at(get(t, env, &session, "/api/error-apps").json(t), 0, "eventCount"), `1`)

		second := send(t, env, nil, "POST", "/api/"+target.id+"/store/",
			encode(sample(map[string]any{"event_id": ids[1], "value": "disk full on volume 9"})),
			"Content-Type", "application/json", "Authorization", target.auth())
		equal(t, second.body, `{"id":"`+ids[1]+`"}`)

		var gzipped bytes.Buffer
		writer := gzip.NewWriter(&gzipped)
		writer.Write(envelope(encode(sample(map[string]any{"event_id": ids[2]}))))
		writer.Close()
		third := send(t, env, nil, "POST", "/api/"+target.id+"/envelope/", gzipped.Bytes(),
			"Content-Type", "application/x-sentry-envelope", "Content-Encoding", "gzip", "X-Sentry-Auth", target.auth())
		equal(t, third.status, 200)

		var deflated bytes.Buffer
		deflater, _ := flate.NewWriter(&deflated, flate.DefaultCompression)
		deflater.Write(encode(sample(map[string]any{"event_id": ids[3]})))
		deflater.Close()
		fourth := send(t, env, nil, "POST", "/api/"+target.id+"/store/", deflated.Bytes(),
			"Content-Type", "application/json", "Content-Encoding", "deflate", "X-Sentry-Auth", target.auth())
		equal(t, fourth.status, 200)

		feed := get(t, env, &session, "/api/error-issues?app_id="+target.id).json(t)
		equal(t, len(at(feed, "issues").([]any)), 1)
		issue := at(feed, "issues", 0)
		same(t, at(issue, "eventCount"), `4`)
		equal(t, text(issue, "appId"), target.id)
		equal(t, text(issue, "appName"), "Checkout")
		equal(t, text(issue, "appSlug"), text(target.view, "slug"))
		equal(t, text(issue, "title"), "RuntimeException: disk full on volume 3")
		equal(t, text(issue, "culprit"), "save")
		equal(t, text(issue, "priority"), "medium")
		same(t, at(feed, "counts"), `{"unresolved":1,"resolved":0,"ignored":0}`)
		same(t, at(feed, "nextCursor"), `null`)
		same(t, at(feed, "environments"), `["production"]`)
		equal(t, text(issue, "shortId"), shortPrefix(target)+"-1")

		detail := get(t, env, &session, "/api/error-events/"+ids[0])
		equal(t, detail.status, 200)
		event := detail.json(t)
		equal(t, text(event, "eventId"), ids[0])
		same(t, at(event, "exceptions", 0, "frames", 0, "preContext"), `["$ok = true;"]`)
		same(t, at(event, "replay"), `null`)
		same(t, at(event, "traceSpans"), `false`)
		same(t, at(event, "tags"), `[{"key":"runtime","value":"php"}]`)
		if !strings.HasPrefix(detail.body, `{"breadcrumbs":[],"contexts":{"runtime":{"name":"php","version":"8.3"}},"culprit":"save",`) {
			t.Fatalf("event keys are not sorted: %s", detail.body)
		}
	})
}

func TestOptionsAnswersTheSDKPreflight(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		for _, path := range []string{"/api/7/envelope", "/api/7/envelope/", "/api/7/store", "/api/7/store/", "/api/7/security/"} {
			preflight := send(t, env, nil, "OPTIONS", path, nil,
				"Origin", "http://localhost:3000", "Access-Control-Request-Headers", "x-sentry-auth, content-type")
			equal(t, preflight.status, 200)
			equal(t, preflight.body, "")
			equal(t, preflight.header.Get("Access-Control-Allow-Origin"), "*")
			equal(t, preflight.header.Get("Access-Control-Allow-Methods"), "POST, OPTIONS")
			equal(t, preflight.header.Get("Access-Control-Allow-Headers"), "x-sentry-auth, content-type")
			equal(t, preflight.header.Get("Access-Control-Max-Age"), "86400")
		}
		plain := send(t, env, nil, "OPTIONS", "/api/7/store/", nil)
		equal(t, plain.header.Get("Access-Control-Allow-Headers"),
			"Content-Type, X-Sentry-Auth, Authorization, X-Requested-With, baggage, sentry-trace")
		report := send(t, env, nil, "POST", "/api/7/security/", []byte(`{"csp-report":{}}`))
		equal(t, report.status, 200)
		equal(t, report.body, "{}")
		equal(t, send(t, env, nil, "POST", "/api/7/security", nil).status, 404)
	})
}

// A range that hides the oldest event must still name it as the issue's first event.
func TestDetailReportsTrueEdges(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		target := createApp(t, env, &session, "Edges")
		oldID, newID := hexID(), hexID()
		now := time.Now().Unix()
		store(t, env, target, sample(map[string]any{
			"event_id": oldID, "timestamp": now - 20*86_400,
			"user": map[string]any{"email": "ada@example.com"}, "tags": map[string]any{"browser": "Firefox", "runtime": "php"},
		}))
		store(t, env, target, sample(map[string]any{
			"event_id": newID, "timestamp": now,
			"user": map[string]any{"id": "7"}, "tags": map[string]any{"browser": "Chrome", "runtime": "php"},
		}))
		feed := get(t, env, &session, "/api/error-issues?app_id="+target.id+"&since=30d").json(t)
		issueID := text(feed, "issues", 0, "id")

		detail := get(t, env, &session, "/api/error-issues/"+issueID+"?range=24h").json(t)
		equal(t, text(detail, "firstEventId"), oldID)
		equal(t, text(detail, "latestEventId"), newID)
		same(t, at(detail, "eventCount"), `2`)
		same(t, at(detail, "environments"), `["production"]`)
		same(t, at(detail, "periodEventCount"), `1`)
		same(t, at(detail, "userCount"), `1`)
		same(t, at(detail, "replayEventCount"), `0`)
		equal(t, len(at(detail, "histogram").([]any)), 24)
		equal(t, text(detail, "latest", "eventId"), newID)
		same(t, at(detail, "tags"), `[
			{"key": "browser", "values": [{"value": "Chrome", "count": 1}]},
			{"key": "runtime", "values": [{"value": "php", "count": 1}]}]`)
		events := get(t, env, &session, "/api/error-issues/"+issueID+"/events?range=24h").json(t)
		equal(t, len(at(events, "items").([]any)), 1)
		equal(t, text(events, "items", 0, "id"), newID)
		equal(t, text(events, "items", 0, "user"), "7")

		detail = get(t, env, &session, "/api/error-issues/"+issueID+"?range=30d").json(t)
		equal(t, text(detail, "firstEventId"), oldID)
		same(t, at(detail, "periodEventCount"), `2`)
		same(t, at(detail, "userCount"), `2`)
		equal(t, len(at(detail, "histogram").([]any)), 30)
		same(t, at(detail, "tags"), `[
			{"key": "browser", "values": [{"value": "Chrome", "count": 1}, {"value": "Firefox", "count": 1}]},
			{"key": "runtime", "values": [{"value": "php", "count": 2}]}]`)
		events = get(t, env, &session, "/api/error-issues/"+issueID+"/events?range=30d").json(t)
		equal(t, text(events, "items", 1, "user"), "ada@example.com")

		// The short id reaches the same issue.
		byShort := get(t, env, &session, "/api/error-issues/"+text(feed, "issues", 0, "shortId")).json(t)
		equal(t, text(byShort, "id"), issueID)
	})
}

// The feed counts the events and the users of the range, orders by them, and
// lists the environments of the apps the request reaches.
func TestFeedStatsAndEnvironments(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		web := createApp(t, env, &session, "Web")
		api := createApp(t, env, &session, "Api")
		now := time.Now().Unix()
		event := func(target errorApp, fingerprint, environment, user string, at int64) {
			changes := map[string]any{
				"event_id": hexID(), "fingerprint": []any{fingerprint}, "environment": environment, "timestamp": at,
				"user": map[string]any{},
			}
			if user != "" {
				changes["user"] = map[string]any{"id": user}
			}
			store(t, env, target, sample(changes))
		}
		// "wide" has more users in all, "recent" has more in the last day. No
		// two issues share a count, so each order is the only right one.
		for _, user := range []string{"u1", "u2", "u3"} {
			event(web, "wide", "staging", user, now-3*86_400)
		}
		event(web, "wide", "staging", "u1", now-90)
		event(web, "wide", "staging", "u1", now-60)
		for _, user := range []string{"u4", "u5", "u4", ""} {
			event(web, "recent", "production", user, now-30)
		}
		event(web, "bare", "", "", now-10)
		event(api, "other", "canary", "u9", now)

		foreign := env.EditorSession(t)
		event(createApp(t, env, &foreign, "Foreign"), "far", "elsewhere", "u1", now)

		rows := func(query string) string {
			feed := get(t, env, &session, "/api/error-issues?app_id="+web.id+"&"+query).json(t)
			var out []string
			for _, issue := range at(feed, "issues").([]any) {
				out = append(out, fmt.Sprintf("%s:%v/%v", text(issue, "environment"), at(issue, "periodEventCount"), at(issue, "userCount")))
			}
			return strings.Join(out, " ")
		}
		equal(t, rows("sort=users"), "staging:5/3 production:4/2 :1/0")
		equal(t, rows("sort=users&since=24h"), "production:4/2 staging:2/1 :1/0")
		equal(t, rows("sort=users&since=24h&order=asc"), ":1/0 staging:2/1 production:4/2")
		equal(t, rows("sort=events&since=24h"), "production:4/2 staging:2/1 :1/0")
		equal(t, rows("sort=last_seen&since=24h"), ":1/0 production:4/2 staging:2/1")
		equal(t, rows("sort=last_seen&since=24h&limit=1"), ":1/0")
		equal(t, rows("since=24h&environment=staging"), "staging:2/1")
		same(t, at(get(t, env, &session, "/api/error-issues?environment=staging").json(t), "counts"),
			`{"unresolved":1,"resolved":0,"ignored":0}`)

		environments := func(r reply) string {
			equal(t, r.status, 200)
			return string(encode(at(r.json(t), "environments")))
		}
		equal(t, environments(get(t, env, &session, "/api/error-issues")), `["canary","production","staging"]`)
		equal(t, environments(get(t, env, &session, "/api/error-issues?environment=staging&since=24h")), `["canary","production","staging"]`)
		equal(t, environments(get(t, env, &session, "/api/error-issues?app_id="+web.id)), `["production","staging"]`)
		equal(t, environments(get(t, env, &session, "/api/error-issues?app_id="+api.id)), `["canary"]`)
		equal(t, environments(get(t, env, &session, "/api/error-issues?project="+session.ProjectID.String())), `["canary","production","staging"]`)
		equal(t, environments(get(t, env, &session, "/api/error-issues?project="+project(t, env, &session, "Empty").String())), `[]`)
		equal(t, environments(get(t, env, &foreign, "/api/error-issues")), `["elsewhere"]`)
		limited := token(t, env, &session, `["errors:read"]`, `{"projects":[],"error_apps":["`+api.id+`"]}`)
		equal(t, environments(send(t, env, nil, "GET", "/api/error-issues", nil, "Authorization", "Bearer "+limited)), `["canary"]`)
		issueID := text(firstIssue(t, env, &session, web.id), "id")
		equal(t, environments(get(t, env, &session, "/api/error-issues/"+issueID)), `["production","staging"]`)
	})
}

// 201 issues span five pages under every sort, each issue exactly once, and
// one busy issue older than the rest still leads `sort=events`.
func TestFeedPagesReachEveryIssue(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		target := createApp(t, env, &session, "Sorting")
		hourAgo := float64(time.Now().UnixMilli())/1000 - 3600
		for range 3 {
			store(t, env, target, sample(map[string]any{
				"event_id": hexID(), "fingerprint": []any{"busy"}, "value": "busy volume", "timestamp": hourAgo,
			}))
		}
		for index := range 200 {
			store(t, env, target, sample(map[string]any{"event_id": hexID(), "fingerprint": []any{fmt.Sprintf("quiet-%d", index)}}))
		}
		rows, err := env.App.DB.QueryContext(context.Background(), "SELECT id FROM issues WHERE app_id = $1 ORDER BY id", target.id)
		if err != nil {
			t.Fatal(err)
		}
		var all []string
		for rows.Next() {
			var id string
			rows.Scan(&id)
			all = append(all, id)
		}
		rows.Close()
		equal(t, len(all), 201)

		feedURI := "/api/error-issues?app_id=" + target.id + "&since=14d&sort=events&status=unresolved"
		feed := get(t, env, &session, feedURI).json(t)
		equal(t, len(at(feed, "issues").([]any)), 50)
		equal(t, text(feed, "issues", 0, "title"), "RuntimeException: busy volume")
		same(t, at(feed, "issues", 0, "periodEventCount"), `3`)
		same(t, at(feed, "issues", 1, "periodEventCount"), `1`)
		same(t, at(feed, "counts"), `{"unresolved":201,"resolved":0,"ignored":0}`)
		busy := text(feed, "issues", 0, "id")
		// Every stored event moves the app's counter, so the busy issue took 1 and the first quiet one 4.
		equal(t, text(feed, "issues", 0, "shortId"), shortPrefix(target)+"-1")

		var quiet []string
		for _, id := range all {
			if id != busy {
				quiet = append(quiet, id)
			}
		}
		slices.Reverse(quiet)
		byEvents := walk(t, env, &session, feedURI, "issues")
		equal(t, byEvents[0], busy)
		equal(t, strings.Join(byEvents[1:], ","), strings.Join(quiet, ","))
		for _, sort := range []string{"last_seen", "age", "users", "title", "priority"} {
			for _, order := range []string{"", "asc", "desc"} {
				walked := walk(t, env, &session, "/api/error-issues?app_id="+target.id+"&sort="+sort+"&order="+order+"&limit=37", "issues")
				slices.Sort(walked)
				if strings.Join(walked, ",") != strings.Join(all, ",") {
					t.Fatalf("sort=%s order=%s reached %d issues, want each of %d once", sort, order, len(walked), len(all))
				}
			}
		}
		ascending := walk(t, env, &session, feedURI+"&order=asc", "issues")
		equal(t, ascending[len(ascending)-1], busy)

		bulk := sendJSON(t, env, &session, "POST", "/api/error-issues/bulk", `{"ids":["`+busy+`"],"status":"resolved"}`)
		equal(t, bulk.status, 200)
		equal(t, bulk.body, `{"updated":1}`)
		same(t, at(get(t, env, &session, feedURI).json(t), "counts"), `{"unresolved":200,"resolved":1,"ignored":0}`)
		unresolved := walk(t, env, &session, feedURI+"&limit=30", "issues")
		equal(t, strings.Join(unresolved, ","), strings.Join(quiet, ","))
		resolved := walk(t, env, &session, "/api/error-issues?app_id="+target.id+"&status=resolved&limit=1", "issues")
		equal(t, strings.Join(resolved, ","), busy)

		first := get(t, env, &session, "/api/error-issues?app_id="+target.id+"&limit=2").json(t)
		for _, query := range []string{
			"cursor=not-a-cursor",
			"cursor=e30",
			"cursor=" + text(first, "nextCursor") + "&sort=events",
			"status=open",
		} {
			problem(t, get(t, env, &session, "/api/error-issues?app_id="+target.id+"&"+query), 400, "bad_request")
		}
	})
}

// Five events, the most one issue keeps per window, page out two at a time,
// and Older and Newer step through all of them under the same filters as the list.
func TestEventsPageAndStepThroughEveryEvent(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		target := createApp(t, env, &session, "Paging")
		now := time.Now().Unix()
		type sent struct {
			at      int64
			id      string
			staging bool
		}
		var events []sent
		for index := range int64(5) {
			event := sent{at: now - 600 + index/2, id: hexID(), staging: index%3 == 0}
			environment := "production"
			if event.staging {
				environment = "staging"
			}
			// Two events share each second, so the id breaks the tie.
			store(t, env, target, sample(map[string]any{
				"event_id": event.id, "fingerprint": []any{"paging"}, "timestamp": event.at, "environment": environment,
			}))
			events = append(events, event)
		}
		slices.SortFunc(events, func(left, right sent) int {
			if left.at != right.at {
				return int(right.at - left.at)
			}
			return strings.Compare(right.id, left.id)
		})
		var newestFirst, staging []string
		for _, event := range events {
			newestFirst = append(newestFirst, event.id)
			if event.staging {
				staging = append(staging, event.id)
			}
		}
		equal(t, len(staging), 2)
		issueID := text(firstIssue(t, env, &session, target.id), "id")

		list := "/api/error-issues/" + issueID + "/events"
		equal(t, strings.Join(walk(t, env, &session, list+"?limit=2", "items"), ","), strings.Join(newestFirst, ","))
		equal(t, strings.Join(walk(t, env, &session, list+"?limit=1&environment=staging", "items"), ","), strings.Join(staging, ","))

		for filter, expected := range map[string][]string{"": newestFirst, "environment=staging": staging} {
			stepped := []string{expected[0]}
			for {
				near := get(t, env, &session, list+"/"+stepped[len(stepped)-1]+"/neighbors?"+filter)
				equal(t, near.status, 200)
				value := near.json(t)
				if len(stepped) > 1 {
					equal(t, text(value, "newerId"), stepped[len(stepped)-2])
				} else {
					same(t, at(value, "newerId"), `null`)
				}
				older := text(value, "olderId")
				if older == "" {
					break
				}
				stepped = append(stepped, older)
			}
			equal(t, strings.Join(stepped, ","), strings.Join(expected, ","))
		}

		other := createApp(t, env, &session, "Other")
		strangerEvent := store(t, env, other, sample(map[string]any{"event_id": hexID()}))
		strangerIssue := text(firstIssue(t, env, &session, other.id), "id")
		problem(t, get(t, env, &session, list+"?cursor=%25%25"), 400, "bad_request")
		problem(t, get(t, env, &session, list+"/"+strangerEvent+"/neighbors"), 404, "not_found")
		problem(t, get(t, env, &session, "/api/error-issues/"+strangerIssue+"/events/"+newestFirst[0]+"/neighbors"), 404, "not_found")
	})
}

// A read-only member sees the workspace's apps but cannot change them.
func TestMembersOnlyRead(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		member := env.MemberSession(t, editor.WorkspaceID)
		target := createApp(t, env, &editor, "Readable")
		store(t, env, target, sample(map[string]any{"event_id": hexID()}))
		issueID := text(firstIssue(t, env, &editor, target.id), "id")

		listed := get(t, env, &member, "/api/error-apps")
		equal(t, listed.status, 200)
		equal(t, text(listed.json(t), 0, "id"), target.id)
		equal(t, get(t, env, &member, "/api/error-issues/"+issueID).status, 200)

		for _, write := range [][3]string{
			{"POST", "/api/error-apps", fmt.Sprintf(`{"name":"Nope","platform":"php","project_id":%q}`, editor.ProjectID)},
			{"PUT", "/api/error-apps/" + target.id + "/quota", `{"daily_quota":5}`},
			{"PUT", "/api/error-apps/" + target.id + "/protection", `{"allowedDomains":[],"inboundFilters":[],"spikeProtection":true}`},
			{"PUT", "/api/error-apps/" + target.id + "/replays-settings", `{"enabled":true,"dailyBytes":1048576,"hourlyLimit":1}`},
			{"DELETE", "/api/error-apps/" + target.id, `null`},
			{"PATCH", "/api/error-issues/" + issueID, `{"status":"resolved"}`},
			{"POST", "/api/error-issues/bulk", `{"ids":["` + issueID + `"],"status":"resolved"}`},
			{"DELETE", "/api/error-issues/" + issueID, `null`},
			{"DELETE", "/api/error-issues/bulk", `{"ids":["` + issueID + `"]}`},
		} {
			refused := sendJSON(t, env, &member, write[0], write[1], write[2])
			if refused.status != 403 {
				t.Fatalf("%s %s: %d %s", write[0], write[1], refused.status, refused.body)
			}
		}
		equal(t, text(firstIssue(t, env, &editor, target.id), "status"), "unresolved")
	})
}

// Ids from another workspace answer 404 and change nothing.
func TestOtherWorkspacesGet404(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		owner := env.EditorSession(t)
		target := createApp(t, env, &owner, "Private")
		eventID := store(t, env, target, sample(map[string]any{"event_id": hexID()}))
		issue := firstIssue(t, env, &owner, target.id)
		issueID, shortID := text(issue, "id"), text(issue, "shortId")

		outsider := env.EditorSession(t)
		for _, foreign := range [][3]string{
			{"GET", "/api/error-apps/" + target.id, ""},
			{"PUT", "/api/error-apps/" + target.id + "/quota", `{"daily_quota":5}`},
			{"PUT", "/api/error-apps/" + target.id + "/protection", `{"allowedDomains":[],"inboundFilters":[],"spikeProtection":false}`},
			{"PUT", "/api/error-apps/" + target.id + "/replays-settings", `{"enabled":true,"dailyBytes":1048576,"hourlyLimit":1}`},
			{"DELETE", "/api/error-apps/" + target.id, ""},
			{"GET", "/api/error-issues/" + issueID, ""},
			{"GET", "/api/error-issues/" + shortID, ""},
			{"GET", "/api/error-issues/" + issueID + "/events", ""},
			{"GET", "/api/error-issues/" + issueID + "/events/" + eventID + "/neighbors", ""},
			{"PATCH", "/api/error-issues/" + issueID, `{"status":"resolved"}`},
			{"DELETE", "/api/error-issues/" + issueID, ""},
			{"DELETE", "/api/error-issues/" + shortID, ""},
			{"GET", "/api/error-events/" + eventID, ""},
			{"GET", "/api/error-apps?project=" + owner.ProjectID.String(), ""},
			{"GET", "/api/error-issues?project=" + owner.ProjectID.String(), ""},
			{"POST", "/api/error-apps", fmt.Sprintf(`{"name":"Planted","platform":"php","project_id":%q}`, owner.ProjectID)},
		} {
			hit := sendJSON(t, env, &outsider, foreign[0], foreign[1], foreign[2])
			if hit.status != 404 {
				t.Fatalf("%s %s: %d %s", foreign[0], foreign[1], hit.status, hit.body)
			}
		}
		bulk := sendJSON(t, env, &outsider, "POST", "/api/error-issues/bulk", `{"ids":["`+issueID+`","`+shortID+`"],"status":"resolved"}`)
		equal(t, bulk.status, 200)
		equal(t, bulk.body, `{"updated":0}`)
		bulkDelete := sendJSON(t, env, &outsider, "DELETE", "/api/error-issues/bulk", `{"ids":["`+issueID+`","`+shortID+`"]}`)
		equal(t, bulkDelete.status, 200)
		equal(t, bulkDelete.body, `{"deleted":0}`)
		equal(t, get(t, env, &outsider, "/api/error-apps").body, `[]`)
		feed := get(t, env, &outsider, "/api/error-issues?app_id="+target.id)
		equal(t, feed.body, `{"issues":[],"environments":[],"counts":{"unresolved":0,"resolved":0,"ignored":0},"nextCursor":null}`)

		borrowedHeader := outsider
		borrowedHeader.WorkspaceID = owner.WorkspaceID
		problem(t, get(t, env, &borrowedHeader, "/api/error-apps/"+target.id), 404, "workspace_not_found")

		equal(t, text(firstIssue(t, env, &owner, target.id), "status"), "unresolved")
		kept := get(t, env, &owner, "/api/error-apps/"+target.id).json(t)
		same(t, at(kept, "quotaOverride"), `null`)
		same(t, at(kept, "eventCount"), `1`)
		same(t, at(kept, "spikeProtection"), `true`)
		equal(t, get(t, env, &owner, "/api/error-events/"+eventID).status, 200)
	})
}

// `?project=` keeps apps and issues of that project only.
func TestProjectFilterNarrowsAppsAndIssues(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		owner := env.EditorSession(t)
		mobile := project(t, env, &owner, "Mobile")
		web := createApp(t, env, &owner, "Web")
		created := sendJSON(t, env, &owner, "POST", "/api/error-apps", fmt.Sprintf(`{"name":"iOS","platform":"other","project_id":%q}`, mobile))
		equal(t, created.status, 200)
		ios := errorApp{id: text(created.json(t), "id"), key: text(created.json(t), "publicKey")}
		equal(t, text(created.json(t), "projectId"), mobile.String())
		store(t, env, web, sample(map[string]any{"event_id": hexID()}))
		store(t, env, ios, sample(map[string]any{"event_id": hexID()}))

		names := func(path string) string {
			var found []string
			for _, item := range get(t, env, &owner, path).json(t).([]any) {
				found = append(found, text(item, "name"))
			}
			return strings.Join(found, ",")
		}
		equal(t, names("/api/error-apps"), "Web,iOS")
		equal(t, names("/api/error-apps?project="+mobile.String()), "iOS")

		same(t, at(get(t, env, &owner, "/api/error-issues").json(t), "counts", "unresolved"), `2`)
		feed := get(t, env, &owner, "/api/error-issues?project="+mobile.String()).json(t)
		equal(t, len(at(feed, "issues").([]any)), 1)
		equal(t, text(feed, "issues", 0, "appName"), "iOS")
		same(t, at(feed, "counts", "unresolved"), `1`)
	})
}

func TestAppNamesSlugsPlatformsAndDelete(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		name := "My App " + hexID()[24:]
		first := createApp(t, env, &session, name)
		slug := text(first.view, "slug")
		equal(t, slug, "my-app-"+name[len("My App "):])
		equal(t, text(createApp(t, env, &session, name).view, "slug"), slug+"-2")
		equal(t, text(createApp(t, env, &session, name).view, "slug"), slug+"-3")
		equal(t, len(first.key), 32)

		for platformName, stored := range map[string]string{"NodeJS": "node", "": "other", "browser": "javascript", "Kotlin/Native!": "kotlinnative", "csharp": "dotnet"} {
			created := sendJSON(t, env, &session, "POST", "/api/error-apps",
				fmt.Sprintf(`{"name":"P","platform":%q,"project_id":%q}`, platformName, session.ProjectID))
			equal(t, text(created.json(t), "platform"), stored)
		}
		withoutPlatform := sendJSON(t, env, &session, "POST", "/api/error-apps", fmt.Sprintf(`{"name":"P","project_id":%q}`, session.ProjectID))
		equal(t, text(withoutPlatform.json(t), "platform"), "other")
		for _, bad := range []string{"   ", strings.Repeat("n", 121)} {
			problem(t, sendJSON(t, env, &session, "POST", "/api/error-apps",
				fmt.Sprintf(`{"name":%q,"platform":"php","project_id":%q}`, bad, session.ProjectID)), 400, "bad_request")
		}
		equal(t, sendJSON(t, env, &session, "POST", "/api/error-apps", `{"name":"P"}`).status, 422)

		eventID := store(t, env, first, sample(map[string]any{"event_id": hexID()}))
		deleted := send(t, env, &session, "DELETE", "/api/error-apps/"+first.id, nil)
		equal(t, deleted.status, 200)
		equal(t, deleted.body, `{"ok":true}`)
		problem(t, get(t, env, &session, "/api/error-apps/"+first.id), 404, "not_found")
		problem(t, get(t, env, &session, "/api/error-events/"+eventID), 404, "not_found")
		equal(t, count(t, env, "SELECT CAST(COUNT(*) AS BIGINT) FROM issues WHERE app_id = $1", first.id), 0)
		refusal(t, send(t, env, nil, "POST", "/api/"+first.id+"/store/", encode(sample(nil)), "X-Sentry-Auth", first.auth()), 404, "unknown app")
	})
}

func TestIssueStatusAndRegression(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		target := createApp(t, env, &session, "Status")
		store(t, env, target, sample(map[string]any{"event_id": hexID()}))
		issueID := text(firstIssue(t, env, &session, target.id), "id")

		problem(t, sendJSON(t, env, &session, "PATCH", "/api/error-issues/"+issueID, `{"status":"closed"}`), 400, "bad_request")
		problem(t, sendJSON(t, env, &session, "POST", "/api/error-issues/bulk", `{"ids":[],"status":"closed"}`), 400, "bad_request")
		resolved := sendJSON(t, env, &session, "PATCH", "/api/error-issues/"+issueID, `{"status":"resolved"}`)
		equal(t, resolved.status, 200)
		equal(t, text(resolved.json(t), "status"), "resolved")
		same(t, at(get(t, env, &session, "/api/error-issues?app_id="+target.id+"&status=unresolved").json(t), "issues"), `[]`)

		// A new event of a resolved issue reopens it.
		store(t, env, target, sample(map[string]any{"event_id": hexID()}))
		reopened := firstIssue(t, env, &session, target.id)
		equal(t, text(reopened, "status"), "unresolved")
		same(t, at(reopened, "eventCount"), `2`)

		ignored := sendJSON(t, env, &session, "PATCH", "/api/error-issues/"+text(reopened, "shortId"), `{"status":"ignored"}`)
		equal(t, text(ignored.json(t), "status"), "ignored")
		store(t, env, target, sample(map[string]any{"event_id": hexID()}))
		equal(t, text(firstIssue(t, env, &session, target.id), "status"), "ignored")

		// The counter moved on each of the three events, so short ids have gaps.
		store(t, env, target, sample(map[string]any{"event_id": hexID(), "fingerprint": []any{"another"}}))
		feed := get(t, env, &session, "/api/error-issues?app_id="+target.id+"&sort=age").json(t)
		equal(t, text(feed, "issues", 0, "shortId"), shortPrefix(target)+"-1")
		equal(t, text(feed, "issues", 1, "shortId"), shortPrefix(target)+"-4")
	})
}

// A token with a resource limit reaches only its apps. Everything else is 404.
func TestTokenResourceLimitHidesOtherApps(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		open := createApp(t, env, &session, "Open")
		hidden := createApp(t, env, &session, "Hidden")
		openEvent := store(t, env, open, sample(map[string]any{"event_id": hexID()}))
		hiddenEvent := store(t, env, hidden, sample(map[string]any{"event_id": hexID()}))
		openIssue := text(firstIssue(t, env, &session, open.id), "id")
		hiddenIssue := text(firstIssue(t, env, &session, hidden.id), "id")
		secret := token(t, env, &session, `["errors:read","errors:write","errors:delete","errors:admin"]`, `{"projects":[],"error_apps":["`+open.id+`"]}`)
		call := func(method, path, body string) reply {
			return send(t, env, nil, method, path, []byte(body), "Authorization", "Bearer "+secret, "Content-Type", "application/json")
		}

		listed := call("GET", "/api/error-apps", "").json(t).([]any)
		equal(t, len(listed), 1)
		equal(t, text(listed[0], "id"), open.id)
		equal(t, call("GET", "/api/error-apps/"+open.id, "").status, 200)
		equal(t, call("GET", "/api/error-issues/"+openIssue, "").status, 200)
		equal(t, call("GET", "/api/error-events/"+openEvent, "").status, 200)
		feed := call("GET", "/api/error-issues", "").json(t)
		equal(t, len(at(feed, "issues").([]any)), 1)
		same(t, at(feed, "counts", "unresolved"), `1`)

		for _, blocked := range [][3]string{
			{"GET", "/api/error-apps/" + hidden.id, ""},
			{"PUT", "/api/error-apps/" + hidden.id + "/quota", `{"daily_quota":5}`},
			{"PUT", "/api/error-apps/" + hidden.id + "/protection", `{"allowedDomains":[],"inboundFilters":[],"spikeProtection":false}`},
			{"PUT", "/api/error-apps/" + hidden.id + "/replays-settings", `{"enabled":true,"dailyBytes":1048576,"hourlyLimit":1}`},
			{"DELETE", "/api/error-apps/" + hidden.id, ""},
			{"GET", "/api/error-issues/" + hiddenIssue, ""},
			{"GET", "/api/error-issues/" + hiddenIssue + "/events", ""},
			{"GET", "/api/error-issues/" + hiddenIssue + "/events/" + hiddenEvent + "/neighbors", ""},
			{"PATCH", "/api/error-issues/" + hiddenIssue, `{"status":"resolved"}`},
			{"GET", "/api/error-events/" + hiddenEvent, ""},
		} {
			hit := call(blocked[0], blocked[1], blocked[2])
			if hit.status != 404 {
				t.Fatalf("%s %s: %d %s", blocked[0], blocked[1], hit.status, hit.body)
			}
		}
		equal(t, call("POST", "/api/error-issues/bulk", `{"ids":["`+hiddenIssue+`","`+openIssue+`"],"status":"resolved"}`).body, `{"updated":1}`)
		equal(t, text(firstIssue(t, env, &session, hidden.id), "status"), "unresolved")
		problem(t, call("POST", "/api/error-apps", fmt.Sprintf(`{"name":"More","platform":"php","project_id":%q}`, session.ProjectID)), 403, "resource_not_allowed")
		problem(t, call("GET", "/api/privacy/errors?user=9", ""), 403, "missing_scope")

		byProject := token(t, env, &session, `["errors:read","errors:write"]`, `{"projects":["`+session.ProjectID.String()+`"],"error_apps":[]}`)
		viaProject := send(t, env, nil, "GET", "/api/error-apps", nil, "Authorization", "Bearer "+byProject).json(t).([]any)
		equal(t, len(viaProject), 2)
		created := send(t, env, nil, "POST", "/api/error-apps",
			[]byte(fmt.Sprintf(`{"name":"More","platform":"php","project_id":%q}`, session.ProjectID)),
			"Authorization", "Bearer "+byProject, "Content-Type", "application/json")
		equal(t, created.status, 200)
		readOnly := token(t, env, &session, `["errors:read"]`, "")
		problem(t, send(t, env, nil, "DELETE", "/api/error-apps/"+open.id, nil, "Authorization", "Bearer "+readOnly), 403, "missing_scope")
	})
}

func TestBulkUpdateTakesAtMost500Issues(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		ids := func(n int) string {
			list := make([]string, n)
			for i := range list {
				list[i] = `"` + hexID() + `"`
			}
			return `{"ids":[` + strings.Join(list, ",") + `],"status":"resolved"}`
		}
		over := sendJSON(t, env, &session, "POST", "/api/error-issues/bulk", ids(501))
		equal(t, over.status, 422)
		equal(t, over.body, `{"type":"https://owlee.io/problems/validation-failed","title":"Validation failed","status":422,"code":"validation_failed","detail":"One or more fields are invalid.","fields":{"ids":"Select at most 500 issues."}}`)
		atLimit := sendJSON(t, env, &session, "POST", "/api/error-issues/bulk", ids(500))
		equal(t, atLimit.status, 200)
		equal(t, atLimit.body, `{"updated":0}`)
	})
}

func TestDeletingIssuesRemovesThemAndTheirEvents(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		target := createApp(t, env, &session, "Deletable")
		firstEvent := store(t, env, target, sample(map[string]any{"event_id": hexID()}))
		second := sample(map[string]any{"event_id": hexID()})
		second["exception"].(map[string]any)["values"].([]any)[0].(map[string]any)["type"] = "LogicException"
		store(t, env, target, second)
		issues := func() int64 {
			return count(t, env, "SELECT CAST(COUNT(*) AS BIGINT) FROM issues WHERE app_id = $1", target.id)
		}
		equal(t, issues(), 2)

		shortID := text(firstIssue(t, env, &session, target.id), "shortId")
		deleted := send(t, env, &session, "DELETE", "/api/error-issues/"+shortID, nil)
		equal(t, deleted.status, 200)
		equal(t, deleted.body, `{"ok":true}`)
		problem(t, send(t, env, &session, "DELETE", "/api/error-issues/"+shortID, nil), 404, "not_found")
		equal(t, issues(), 1)

		left := text(firstIssue(t, env, &session, target.id), "id")
		bulk := sendJSON(t, env, &session, "DELETE", "/api/error-issues/bulk", `{"ids":["`+left+`","missing"]}`)
		equal(t, bulk.status, 200)
		equal(t, bulk.body, `{"deleted":1}`)
		equal(t, issues(), 0)

		kept := get(t, env, &session, "/api/error-apps/"+target.id)
		equal(t, kept.status, 200)
		same(t, at(kept.json(t), "eventCount"), `0`)
		same(t, at(kept.json(t), "issueCount"), `0`)
		equal(t, get(t, env, &session, "/api/error-events/"+firstEvent).status, 404)

		over := make([]string, 501)
		for i := range over {
			over[i] = `"missing"`
		}
		problem(t, sendJSON(t, env, &session, "DELETE", "/api/error-issues/bulk", `{"ids":[`+strings.Join(over, ",")+`]}`), 422, "validation_failed")
	})
}

// Two creates with one name at once both get an app, each with its own slug.
func TestConcurrentCreatesWithOneNameGetTheirOwnSlugs(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		const creates = 3 // each retry follows another create's win, so 3 stays within the 3 retries
		replies := make(chan reply, creates)
		for range creates {
			go func() {
				replies <- sendJSON(t, env, &session, "POST", "/api/error-apps",
					fmt.Sprintf(`{"name":"Twin","platform":"php","project_id":%q}`, session.ProjectID))
			}()
		}
		slugs := map[string]bool{}
		for range creates {
			created := <-replies
			equal(t, created.status, 200)
			slugs[text(created.json(t), "slug")] = true
		}
		equal(t, len(slugs), creates)
	})
}

// The store route's status for an event sent with key.
func storeStatus(t *testing.T, env *apptest.Env, appID, key string) int {
	t.Helper()
	return send(t, env, nil, "POST", "/api/"+appID+"/store/", encode(sample(map[string]any{"event_id": hexID()})),
		"Content-Type", "application/json", "X-Sentry-Auth", "Sentry sentry_key="+key+", sentry_version=7").status
}

func TestATokenRenamesAnAppAndRotatesItsDSNKey(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		shop := createApp(t, env, &session, "Shop")
		hidden := createApp(t, env, &session, "Hidden")
		secret := token(t, env, &session, `["errors:read","errors:write","errors:admin"]`, `{"projects":[],"error_apps":["`+shop.id+`"]}`)
		call := func(method, path, body string) reply {
			return send(t, env, nil, method, path, []byte(body), "Authorization", "Bearer "+secret, "Content-Type", "application/json")
		}
		rename := `{"name":"Storefront","platform":"node"}`

		renamed := call("PUT", "/api/error-apps/"+shop.id, rename)
		equal(t, renamed.status, 200)
		equal(t, text(renamed.json(t), "name"), "Storefront")
		equal(t, text(renamed.json(t), "platform"), "node")
		equal(t, text(renamed.json(t), "slug"), text(shop.view, "slug"))
		equal(t, call("PUT", "/api/error-apps/"+hidden.id, rename).status, 404)
		equal(t, call("POST", "/api/error-apps/"+hidden.id+"/rotate-key", "").status, 404)

		equal(t, storeStatus(t, env, shop.id, shop.key), 200)
		rotated := call("POST", "/api/error-apps/"+shop.id+"/rotate-key", "")
		equal(t, rotated.status, 200)
		newKey := text(rotated.json(t), "publicKey")
		if newKey == shop.key || !strings.Contains(text(rotated.json(t), "dsn"), newKey) {
			t.Fatalf("rotated: %s", rotated.body)
		}
		equal(t, storeStatus(t, env, shop.id, shop.key), 401)
		equal(t, storeStatus(t, env, shop.id, newKey), 200)

		rows, err := env.App.DB.QueryContext(context.Background(),
			"SELECT action, resource_id FROM audit_events WHERE workspace_id = $1 AND action LIKE 'error_app.%' AND resource_id = $2 ORDER BY id DESC",
			session.WorkspaceID.String(), shop.id)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var actions []string
		for rows.Next() {
			var action, resource string
			if err := rows.Scan(&action, &resource); err != nil {
				t.Fatal(err)
			}
			equal(t, resource, shop.id)
			actions = append(actions, action)
		}
		equal(t, strings.Join(actions, ","), "error_app.key_rotated,error_app.updated,error_app.created")
	})
}

// A session renames an app with only a name, which keeps its platform.
func TestRenamingAnAppKeepsItsPlatformAndChecksTheName(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		shop := createApp(t, env, &session, "Shop")
		renamed := sendJSON(t, env, &session, "PUT", "/api/error-apps/"+shop.id, `{"name":"  Store  "}`)
		equal(t, renamed.status, 200)
		equal(t, text(renamed.json(t), "name"), "Store")
		equal(t, text(renamed.json(t), "platform"), "php")
		problem(t, sendJSON(t, env, &session, "PUT", "/api/error-apps/"+shop.id, `{"name":" "}`), 400, "bad_request")

		other := env.EditorSession(t)
		equal(t, sendJSON(t, env, &other, "PUT", "/api/error-apps/"+shop.id, `{"name":"Mine"}`).status, 404)
		equal(t, sendJSON(t, env, &other, "POST", "/api/error-apps/"+shop.id+"/rotate-key", "").status, 404)
		member := env.MemberSession(t, session.WorkspaceID)
		problem(t, sendJSON(t, env, &member, "POST", "/api/error-apps/"+shop.id+"/rotate-key", ""), 403, "forbidden")
	})
}

// Each issue's trends count its own events of the last 24 hours and 14 days.
func TestIssueTrendsCountTheirOwnEvents(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		target := createApp(t, env, &session, "Checkout")
		other := createApp(t, env, &session, "Other")
		for name, count := range map[string]int{"one": 1, "three": 3} {
			for range count {
				store(t, env, target, sample(map[string]any{"event_id": hexID(), "fingerprint": []any{name}}))
			}
		}
		store(t, env, other, sample(map[string]any{"event_id": hexID(), "fingerprint": []any{"three"}}))
		feed := get(t, env, &session, "/api/error-issues?app_id="+target.id+"&sort=events").json(t)
		equal(t, len(at(feed, "issues").([]any)), 2)
		for index, want := range []float64{3, 1} {
			for _, trend := range []string{"trend24h", "trend14d"} {
				sum := 0.0
				for _, bucket := range at(feed, "issues", index, trend).([]any) {
					sum += bucket.(float64)
				}
				equal(t, sum, want)
			}
		}
	})
}

// Apps whose slugs differ only in dashes, or only after the first 16 letters,
// each open new issues, and each short id reaches its own app's issue.
func TestShortIdsOfSimilarSlugsStayApart(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		suffix := hexID()[:6]
		long := "Customer Portal Frontend " + suffix
		apps := []errorApp{
			createApp(t, env, &session, "My App "+suffix),
			createApp(t, env, &session, "MyApp"+suffix),
			createApp(t, env, &session, long),
			createApp(t, env, &session, long),
		}
		shortIDs := map[string]bool{}
		for _, target := range apps {
			store(t, env, target, sample(map[string]any{"event_id": hexID()}))
			issue := firstIssue(t, env, &session, target.id)
			shortID := text(issue, "shortId")
			if shortIDs[shortID] {
				t.Fatalf("short id %s is used twice", shortID)
			}
			shortIDs[shortID] = true
			byShort := get(t, env, &session, "/api/error-issues/"+shortID).json(t)
			equal(t, text(byShort, "id"), text(issue, "id"))
		}
	})
}

// An event that arrives late with an older timestamp widens the issue's span
// but does not move its last sighting back or replace the latest event's fields.
func TestLateOldEventsKeepTheIssueSpan(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		newEvent := sample(map[string]any{"release": "php@2"})
		oldEvent := sample(map[string]any{"timestamp": 1500000000, "release": "php@1", "level": "warning"})
		for name, order := range map[string][]map[string]any{
			"New first": {newEvent, oldEvent},
			"Old first": {oldEvent, newEvent},
		} {
			target := createApp(t, env, &session, name)
			for _, event := range order {
				event["event_id"] = hexID()
				store(t, env, target, event)
			}
			issue := firstIssue(t, env, &session, target.id)
			equal(t, text(issue, "firstSeen"), "2017-07-14T02:40:00.000Z")
			if lastSeen := text(issue, "lastSeen"); lastSeen < "2026" {
				t.Fatalf("%s: lastSeen moved back to %s", name, lastSeen)
			}
			equal(t, text(issue, "release"), "php@2")
			equal(t, text(issue, "level"), "error")
		}
	})
}
