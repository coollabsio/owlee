package errors

import (
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/coollabsio/owlee/conformance/harness"
)

func TestIngestGroupsEvents(t *testing.T) {
	t.Parallel()
	s := start(t)
	editor := s.Editor()
	s.Anon().Get("/api/error-apps").Expect(401)

	app := createApp(t, editor, "Checkout")
	app.View.Eq("projectId", editor.Project).Eq("lastEventAt", nil).Eq("issueCount", 0).Eq("eventCount", 0)
	if !strings.Contains(app.DSN, app.Key) || !strings.HasSuffix(app.DSN, "/"+app.ID) {
		t.Fatalf("dsn %q does not name key %q and app %q", app.DSN, app.Key, app.ID)
	}

	event := sample()
	id1, id2, id3, id4 := hexID(), hexID(), hexID(), hexID()
	event["event_id"] = id1
	s.Anon().Send(harness.Req{
		Method: "POST",
		Path:   "/api/" + app.ID + "/envelope/?sentry_key=" + app.Key,
		Body:   envelope(mustJSON(t, event)),
		Header: map[string]string{"Content-Type": "application/x-sentry-envelope", "X-Sentry-Auth": auth(app.Key)},
	}).Expect(200)

	after := editor.Get("/api/error-apps/"+app.ID).Expect(200).Eq("issueCount", 1).Eq("eventCount", 1)
	if _, ok := after.At("lastEventAt").(string); !ok {
		t.Fatalf("lastEventAt is %v", after.At("lastEventAt"))
	}
	listed := editor.Get("/api/error-apps").Expect(200)
	found := false
	for i := 0; i < listed.Len(""); i++ {
		if listed.At(fmt.Sprintf("%d.id", i)) == app.ID {
			listed.Eq(fmt.Sprintf("%d.eventCount", i), 1)
			found = true
		}
	}
	if !found {
		t.Fatal("app missing from the list")
	}

	second := sample()
	second["event_id"] = id2
	setValue(second, "disk full on volume 9")
	s.Anon().Send(harness.Req{
		Method: "POST",
		Path:   "/api/" + app.ID + "/store/",
		Body:   mustJSON(t, second),
		Header: map[string]string{"Content-Type": "application/json", "Authorization": auth(app.Key)},
	}).Expect(200)

	third := sample()
	third["event_id"] = id3
	s.Anon().Send(harness.Req{
		Method: "POST",
		Path:   "/api/" + app.ID + "/envelope/",
		Body:   gzipBytes(t, envelope(mustJSON(t, third))),
		Header: map[string]string{"Content-Type": "application/x-sentry-envelope", "Content-Encoding": "gzip", "X-Sentry-Auth": auth(app.Key)},
	}).Expect(200)

	fourth := sample()
	fourth["event_id"] = id4
	s.Anon().Send(harness.Req{
		Method: "POST",
		Path:   "/api/" + app.ID + "/store/",
		Body:   rawDeflate(t, []byte(mustJSON(t, fourth))),
		Header: map[string]string{"Content-Type": "application/json", "Content-Encoding": "deflate", "X-Sentry-Auth": auth(app.Key)},
	}).Expect(200)

	feed := editor.Get("/api/error-issues?app_id=" + app.ID).Expect(200)
	if n := feed.Len("issues"); n != 1 {
		t.Fatalf("%d issues", n)
	}
	feed.Eq("issues.0.eventCount", 4).
		Eq("issues.0.appId", app.ID).
		Eq("issues.0.appName", "Checkout").
		Eq("issues.0.appSlug", app.Slug).
		Eq("counts", map[string]any{"unresolved": 1, "resolved": 0, "ignored": 0}).
		Eq("nextCursor", nil)
	if title := feed.Str("issues.0.title"); !strings.Contains(title, "RuntimeException") {
		t.Fatalf("title %q", title)
	}
	prefix := strings.Map(func(r rune) rune {
		if r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			return unicode.ToUpper(r)
		}
		return -1
	}, app.Slug)
	if short := feed.Str("issues.0.shortId"); !strings.HasPrefix(short, prefix+"-") {
		t.Fatalf("shortId %q does not start with %q", short, prefix+"-")
	}

	detail := editor.Get("/api/error-events/" + id1).Expect(200)
	if !strings.Contains(detail.Text(), "preContext") && !strings.Contains(detail.Text(), "pre_context") {
		t.Fatalf("event detail has no pre context: %s", detail.Text())
	}

	preflight := s.Anon().Send(harness.Req{
		Method: "OPTIONS",
		Path:   "/api/" + app.ID + "/envelope/",
		Header: map[string]string{"Origin": "http://localhost:3000", "Access-Control-Request-Headers": "x-sentry-auth, content-type"},
	}).Expect(200)
	if got := preflight.Header.Get("Access-Control-Allow-Origin"); got != "*" {
		t.Fatalf("Access-Control-Allow-Origin %q", got)
	}
}

// A range that hides the oldest event must still name it as the issue's first event.
func TestDetailReportsTrueEdges(t *testing.T) {
	t.Parallel()
	s := start(t)
	editor := s.Editor()
	app := createApp(t, editor, "Edges")
	oldID, newID := hexID(), hexID()
	sends := []struct {
		id      string
		ts      int64
		user    map[string]any
		browser string
	}{
		{oldID, time.Now().Add(-20 * 24 * time.Hour).Unix(), map[string]any{"email": "ada@example.com"}, "Firefox"},
		{newID, time.Now().Unix(), map[string]any{"id": "7"}, "Chrome"},
	}
	for _, send := range sends {
		event := sample()
		event["event_id"] = send.id
		event["timestamp"] = send.ts
		event["user"] = send.user
		event["tags"] = map[string]any{"browser": send.browser, "runtime": "php"}
		store(t, s, app, event)
	}
	issueID := editor.Get("/api/error-issues?app_id=" + app.ID + "&since=30d").Expect(200).Str("issues.0.id")

	detail := editor.Get("/api/error-issues/" + issueID + "?range=24h").Expect(200)
	detail.Eq("firstEventId", oldID).
		Eq("latestEventId", newID).
		Eq("eventCount", 2).
		Eq("environments", []string{"production"}).
		Eq("periodEventCount", 1).
		Eq("userCount", 1).
		Eq("tags", []any{
			map[string]any{"key": "browser", "values": []any{map[string]any{"value": "Chrome", "count": 1}}},
			map[string]any{"key": "runtime", "values": []any{map[string]any{"value": "php", "count": 1}}},
		})
	events := editor.Get("/api/error-issues/" + issueID + "/events?range=24h").Expect(200)
	if n := events.Len("items"); n != 1 {
		t.Fatalf("%d events in 24h", n)
	}
	events.Eq("items.0.id", newID).Eq("items.0.user", "7")

	detail = editor.Get("/api/error-issues/" + issueID + "?range=30d").Expect(200)
	detail.Eq("firstEventId", oldID).
		Eq("periodEventCount", 2).
		Eq("userCount", 2).
		Eq("tags", []any{
			map[string]any{"key": "browser", "values": []any{
				map[string]any{"value": "Chrome", "count": 1},
				map[string]any{"value": "Firefox", "count": 1},
			}},
			map[string]any{"key": "runtime", "values": []any{map[string]any{"value": "php", "count": 2}}},
		})
	editor.Get("/api/error-issues/"+issueID+"/events?range=30d").Expect(200).Eq("items.1.user", "ada@example.com")
}

// 201 issues span five pages under every sort, each issue exactly once, and
// one busy issue older than the rest still leads `sort=events`.
func TestFeedPagesReachEveryIssue(t *testing.T) {
	t.Parallel()
	s := start(t)
	editor := s.Editor()
	app := createApp(t, editor, "Sorting")
	hourAgo := float64(time.Now().UnixMilli())/1000 - 3600
	var events []map[string]any
	for i := 0; i < 3; i++ {
		event := sample()
		event["fingerprint"] = []string{"busy"}
		setValue(event, "busy volume")
		event["timestamp"] = hourAgo
		events = append(events, event)
	}
	for i := 0; i < 200; i++ {
		event := sample()
		event["fingerprint"] = []string{fmt.Sprintf("quiet-%d", i)}
		events = append(events, event)
	}
	for _, event := range events {
		event["event_id"] = hexID()
		store(t, s, app, event)
	}
	// hook: sql the full issue id set is the oracle every sort's walk is checked against
	rows, err := s.DB().Query("SELECT id FROM issues WHERE app_id = $1", app.ID)
	if err != nil {
		t.Fatal(err)
	}
	var all []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		all = append(all, id)
	}
	rows.Close()
	sort.Strings(all)
	if len(all) != 201 {
		t.Fatalf("%d issues", len(all))
	}

	feedURI := "/api/error-issues?app_id=" + app.ID + "&since=14d&sort=events&status=unresolved"
	feed := editor.Get(feedURI).Expect(200)
	if n := feed.Len("issues"); n != 50 {
		t.Fatalf("first page has %d issues", n)
	}
	feed.Eq("issues.0.title", "RuntimeException: busy volume").
		Eq("issues.0.periodEventCount", 3).
		Eq("issues.1.periodEventCount", 1).
		Eq("counts", map[string]any{"unresolved": 201, "resolved": 0, "ignored": 0})
	busy := feed.Str("issues.0.id")

	byEvents := walk(t, editor, feedURI, "issues")
	var quiet []string
	for _, id := range all {
		if id != busy {
			quiet = append(quiet, id)
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(quiet)))
	if byEvents[0] != busy {
		t.Fatalf("sort=events leads with %s, want %s", byEvents[0], busy)
	}
	eqStrings(t, byEvents[1:], quiet, "ties run by id, newest id first")
	for _, sortBy := range []string{"last_seen", "age", "users", "title", "priority"} {
		for _, order := range []string{"", "asc", "desc"} {
			walked := walk(t, editor, "/api/error-issues?app_id="+app.ID+"&sort="+sortBy+"&order="+order+"&limit=37", "issues")
			sort.Strings(walked)
			eqStrings(t, walked, all, "sort="+sortBy+" order="+order)
		}
	}
	ascending := walk(t, editor, feedURI+"&order=asc", "issues")
	if ascending[len(ascending)-1] != busy {
		t.Fatal("order=asc flips the events sort")
	}

	bulk := editor.Post("/api/error-issues/bulk", map[string]any{"ids": []string{busy}, "status": "resolved"})
	if bulk.Status < 200 || bulk.Status > 299 {
		t.Fatalf("bulk status %d", bulk.Status)
	}
	editor.Get(feedURI).Eq("counts", map[string]any{"unresolved": 200, "resolved": 1, "ignored": 0})
	eqStrings(t, walk(t, editor, feedURI+"&limit=30", "issues"), quiet, "the status filter holds across pages")
	eqStrings(t, walk(t, editor, "/api/error-issues?app_id="+app.ID+"&status=resolved&limit=1", "issues"), []string{busy}, "resolved")

	textCursor := editor.Get("/api/error-issues?app_id=" + app.ID + "&limit=2").Expect(200).Str("nextCursor")
	for _, query := range []string{
		"cursor=not-a-cursor",
		"cursor=e30",
		"cursor=" + textCursor + "&sort=events",
	} {
		editor.Get("/api/error-issues?app_id=" + app.ID + "&" + query).Expect(400)
	}
}

// Five events, the most one issue keeps per window, page out two at a time,
// and Older and Newer step through all of them under the same filters as the list.
func TestEventsPageAndStepThroughEveryEvent(t *testing.T) {
	t.Parallel()
	s := start(t)
	editor := s.Editor()
	app := createApp(t, editor, "Paging")
	now := time.Now().Unix()
	type sent struct {
		ts      int64
		id      string
		staging bool
	}
	var all []sent
	for i := int64(0); i < 5; i++ {
		event := sample()
		id := hexID()
		event["event_id"] = id
		event["fingerprint"] = []string{"paging"}
		// Two events share each second, so the id breaks the tie.
		event["timestamp"] = now - 600 + i/2
		env := "production"
		if i%3 == 0 {
			env = "staging"
		}
		event["environment"] = env
		store(t, s, app, event)
		all = append(all, sent{now - 600 + i/2, id, i%3 == 0})
	}
	sort.Slice(all, func(a, b int) bool {
		if all[a].ts != all[b].ts {
			return all[a].ts > all[b].ts
		}
		return all[a].id > all[b].id
	})
	var newestFirst, staging []string
	for _, e := range all {
		newestFirst = append(newestFirst, e.id)
		if e.staging {
			staging = append(staging, e.id)
		}
	}
	issueID := firstIssue(t, editor, app.ID).Str("issues.0.id")

	events := "/api/error-issues/" + issueID + "/events"
	eqStrings(t, walk(t, editor, events+"?limit=2", "items"), newestFirst, "limit=2")
	eqStrings(t, walk(t, editor, events+"?limit=1&environment=staging", "items"), staging, "the environment filter holds across pages")

	for _, tc := range []struct {
		filter   string
		expected []string
	}{{"", newestFirst}, {"environment=staging", staging}} {
		stepped := []string{tc.expected[0]}
		for {
			current := stepped[len(stepped)-1]
			near := editor.Get(events + "/" + current + "/neighbors?" + tc.filter).Expect(200)
			if len(stepped) > 1 {
				near.Eq("newerId", stepped[len(stepped)-2])
			} else {
				near.Eq("newerId", nil)
			}
			older, ok := near.At("olderId").(string)
			if !ok {
				break
			}
			stepped = append(stepped, older)
		}
		eqStrings(t, stepped, tc.expected, "filter "+tc.filter)
	}

	other := createApp(t, editor, "Other")
	event := sample()
	foreignEvent := hexID()
	event["event_id"] = foreignEvent
	store(t, s, other, event)
	strangerIssue := firstIssue(t, editor, other.ID).Str("issues.0.id")
	editor.Get(events + "?cursor=%25%25").Expect(400)
	editor.Get(events + "/" + foreignEvent + "/neighbors").Expect(404)
	editor.Get("/api/error-issues/" + strangerIssue + "/events/" + newestFirst[0] + "/neighbors").Expect(404)
}

// A read-only member sees the workspace's apps but cannot change them.
func TestMembersOnlyRead(t *testing.T) {
	t.Parallel()
	s := start(t)
	editor := s.Editor()
	member := s.Member(editor)
	app := createApp(t, editor, "Readable")
	event := sample()
	event["event_id"] = hexID()
	store(t, s, app, event)
	issueID := firstIssue(t, editor, app.ID).Str("issues.0.id")

	listed := member.Get("/api/error-apps").Expect(200)
	found := false
	for i := 0; i < listed.Len(""); i++ {
		found = found || listed.At(fmt.Sprintf("%d.id", i)) == app.ID
	}
	if !found {
		t.Fatal("member does not see the app")
	}
	member.Get("/api/error-issues/" + issueID).Expect(200)

	for _, w := range []struct {
		method, uri string
		body        any
	}{
		{"POST", "/api/error-apps", map[string]any{"name": "Nope", "platform": "php", "project_id": editor.Project}},
		{"PUT", "/api/error-apps/" + app.ID + "/quota", map[string]any{"daily_quota": 5}},
		{"DELETE", "/api/error-apps/" + app.ID, nil},
		{"PATCH", "/api/error-issues/" + issueID, map[string]any{"status": "resolved"}},
		{"POST", "/api/error-issues/bulk", map[string]any{"ids": []string{issueID}, "status": "resolved"}},
		{"DELETE", "/api/error-issues/" + issueID, nil},
		{"DELETE", "/api/error-issues/bulk", map[string]any{"ids": []string{issueID}}},
	} {
		body := w.body
		if body == nil {
			body = "null"
		}
		member.Send(harness.Req{Method: w.method, Path: w.uri, Body: body, Header: map[string]string{"Content-Type": "application/json"}}).Expect(403)
	}
}

// Ids from another workspace answer 404 and change nothing.
func TestOtherWorkspacesGet404(t *testing.T) {
	t.Parallel()
	s := start(t)
	owner := s.Editor()
	app := createApp(t, owner, "Private")
	eventID := hexID()
	event := sample()
	event["event_id"] = eventID
	store(t, s, app, event)
	issue := firstIssue(t, owner, app.ID)
	issueID, shortID := issue.Str("issues.0.id"), issue.Str("issues.0.shortId")

	outsider := s.Editor()
	for _, f := range []struct {
		method, uri string
		body        any
	}{
		{"GET", "/api/error-apps/" + app.ID, nil},
		{"PUT", "/api/error-apps/" + app.ID + "/quota", map[string]any{"daily_quota": 5}},
		{"DELETE", "/api/error-apps/" + app.ID, nil},
		{"GET", "/api/error-issues/" + issueID, nil},
		{"GET", "/api/error-issues/" + shortID, nil},
		{"PATCH", "/api/error-issues/" + issueID, map[string]any{"status": "resolved"}},
		{"DELETE", "/api/error-issues/" + issueID, nil},
		{"DELETE", "/api/error-issues/" + shortID, nil},
		{"GET", "/api/error-events/" + eventID, nil},
		{"GET", "/api/error-apps?project=" + owner.Project, nil},
		{"POST", "/api/error-apps", map[string]any{"name": "Planted", "platform": "php", "project_id": owner.Project}},
	} {
		body := f.body
		if body == nil {
			body = "null"
		}
		outsider.Send(harness.Req{Method: f.method, Path: f.uri, Body: body, Header: map[string]string{"Content-Type": "application/json"}}).Expect(404)
	}
	outsider.Post("/api/error-issues/bulk", map[string]any{"ids": []string{issueID, shortID}, "status": "resolved"}).
		Expect(200).Eq("", map[string]any{"updated": 0})
	outsider.Send(harness.Req{Method: "DELETE", Path: "/api/error-issues/bulk", Body: map[string]any{"ids": []string{issueID, shortID}}}).
		Expect(200).Eq("", map[string]any{"deleted": 0})
	outsider.Get("/api/error-apps").Expect(200).Eq("", []any{})
	outsider.Get("/api/error-issues?app_id="+app.ID).Expect(200).
		Eq("issues", []any{}).
		Eq("environments", []any{}).
		Eq("counts", map[string]any{"unresolved": 0, "resolved": 0, "ignored": 0})

	outsider.As(owner.Workspace, owner.Project).Get("/api/error-apps/" + app.ID).Expect(404)

	firstIssue(t, owner, app.ID).Eq("issues.0.status", "unresolved")
	owner.Get("/api/error-apps/"+app.ID).Expect(200).Eq("quotaOverride", nil).Eq("eventCount", 1)
	owner.Get("/api/error-events/" + eventID).Expect(200)
}

// `?project=` keeps apps and issues of that project only.
func TestProjectFilterNarrowsAppsAndIssues(t *testing.T) {
	t.Parallel()
	s := start(t)
	owner := s.Editor()
	otherProject := owner.Post("/api/projects", map[string]any{"name": "Mobile"}).Expect(201).Str("id")
	web := createApp(t, owner, "Web")
	ios := owner.Post("/api/error-apps", map[string]any{"name": "iOS", "platform": "other", "project_id": otherProject}).
		Expect(200).Eq("projectId", otherProject)
	iosApp := errorApp{ID: ios.Str("id"), Key: ios.Str("publicKey")}
	for _, app := range []errorApp{web, iosApp} {
		event := sample()
		event["event_id"] = hexID()
		store(t, s, app, event)
	}

	owner.Get("/api/error-apps").Expect(200).Eq("0.name", "Web").Eq("1.name", "iOS").Missing("2")
	owner.Get("/api/error-apps?project="+otherProject).Expect(200).Eq("0.name", "iOS").Missing("1")

	owner.Get("/api/error-issues").Expect(200).Eq("counts.unresolved", 2)
	feed := owner.Get("/api/error-issues?project=" + otherProject).Expect(200)
	if n := feed.Len("issues"); n != 1 {
		t.Fatalf("%d issues", n)
	}
	feed.Eq("issues.0.appName", "iOS").Eq("counts.unresolved", 1)
}

func TestABulkUpdateTakesAtMost500Issues(t *testing.T) {
	t.Parallel()
	s := start(t)
	editor := s.Editor()
	bulk := func(count int) map[string]any {
		ids := make([]string, count)
		for n := range ids {
			ids[n] = fmt.Sprintf("missing-%d", n)
		}
		return map[string]any{"ids": ids, "status": "resolved"}
	}
	editor.Post("/api/error-issues/bulk", bulk(501)).
		Problem(422, "validation_failed").
		Eq("fields", map[string]any{"ids": "Select at most 500 issues."})
	editor.Post("/api/error-issues/bulk", bulk(500)).Expect(200).Eq("", map[string]any{"updated": 0})
}

func TestDeletingIssuesRemovesThemAndTheirEvents(t *testing.T) {
	t.Parallel()
	s := start(t)
	editor := s.Editor()
	app := createApp(t, editor, "Deletable")
	first := sample()
	firstEvent := hexID()
	first["event_id"] = firstEvent
	store(t, s, app, first)
	second := sample()
	second["event_id"] = hexID()
	second["exception"].(map[string]any)["values"].([]any)[0].(map[string]any)["type"] = "LogicException"
	store(t, s, app, second)
	issues := func() int { return firstIssue(t, editor, app.ID).Len("issues") }
	if n := issues(); n != 2 {
		t.Fatalf("%d issues before the delete", n)
	}

	shortID := firstIssue(t, editor, app.ID).Str("issues.0.shortId")
	editor.Delete("/api/error-issues/"+shortID).Expect(200).Eq("", map[string]any{"ok": true})
	editor.Delete("/api/error-issues/" + shortID).Expect(404)
	if n := issues(); n != 1 {
		t.Fatalf("%d issues after one delete", n)
	}

	left := firstIssue(t, editor, app.ID).Str("issues.0.id")
	editor.Send(harness.Req{Method: "DELETE", Path: "/api/error-issues/bulk", Body: map[string]any{"ids": []string{left, "missing"}}}).
		Expect(200).Eq("", map[string]any{"deleted": 1})
	if n := issues(); n != 0 {
		t.Fatalf("%d issues after the bulk delete", n)
	}

	editor.Get("/api/error-apps/"+app.ID).Expect(200).Eq("eventCount", 0).Eq("issueCount", 0)
	editor.Get("/api/error-events/" + firstEvent).Expect(404)
}
