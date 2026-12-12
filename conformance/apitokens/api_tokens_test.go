package apitokens

import (
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/coollabsio/owlee/conformance/harness"
)

const dayMS = 86_400_000

var tokenShape = regexp.MustCompile(`^owl_[A-Za-z0-9_-]{43}$`)

func TestTokensFollowTheirOwner(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	_, issue := seedIssue(t, editor, editor.Project, "Checkout", eventOne)
	issueID := issue["id"].(string)

	created := editor.Post("/api/api-tokens", map[string]any{
		"name":            "  Claude  ",
		"scopes":          []string{"errors:read", "errors:read"},
		"expires_in_days": 30,
	}).Expect(201)
	read := created.Str("token")
	if !strings.HasPrefix(read, "owl_") || len(read) != 47 || !tokenShape.MatchString(read) {
		t.Fatalf("token %q is not owl_ plus 43 url-safe characters", read)
	}
	created.Eq("prefix", read[:12]).Eq("name", "Claude").Eq("scopes", []string{"errors:read"}).Eq("last_used_at", nil)
	at := func(field string) int64 {
		ts, err := time.Parse(time.RFC3339Nano, created.Str(field))
		if err != nil {
			t.Fatal(err)
		}
		return ts.UnixMilli()
	}
	if d := at("expires_at") - at("created_at"); d != 30*dayMS {
		t.Fatalf("expires_at - created_at = %d ms, want 30 days", d)
	}

	listed := map[string]any{}
	for k, v := range created.JSON.(map[string]any) {
		if k != "token" {
			listed[k] = v
		}
	}
	editor.Get("/api/api-tokens").Expect(200).Eq("", []any{listed})

	feed := editor.WithBearer(read).Get("/api/error-issues").Expect(200)
	feed.Eq("issues.0.id", issueID).Eq("issues.0.title", issue["title"])
	if _, ok := editor.Get("/api/api-tokens").Expect(200).At("0.last_used_at").(string); !ok {
		t.Fatal("last_used_at is not set after a bearer call")
	}

	editor.WithBearer(read).Send(harness.Req{
		Method: "PATCH", Path: "/api/error-issues/" + issueID, Body: map[string]any{"status": "resolved"},
	}).Problem(403, "missing_scope").Eq("detail", "This token needs the errors:write scope.")

	// The bearer token wins over the cookie sent beside it.
	both := withBearer(editor, read)
	for _, call := range [][2]string{
		{"GET", "/api/dashboard"},
		{"GET", "/api/api-tokens"},
		{"POST", "/api/api-tokens"},
		{"GET", "/api/auth/me"},
		{"GET", "/api/workspaces"},
	} {
		both.Do(call[0], call[1], nil).Problem(403, "token_not_allowed")
	}

	other := s.Editor()
	editor.WithBearer(read).As(other.Workspace, "").Get("/api/error-issues").Problem(404, "workspace_not_found")
	editor.WithBearer(read).As(editor.Workspace, "").Get("/api/error-issues").Expect(200)

	// A token is not a cookie, so the origin check does not apply.
	write := createToken(t, editor, "errors:read", "errors:write").Str("token")
	editor.WithBearer(write).Send(harness.Req{
		Method: "PATCH", Path: "/api/error-issues/" + issueID, Body: map[string]any{"status": "resolved"},
		Header: map[string]string{"Origin": "https://elsewhere.example"},
	}).Expect(200).Eq("status", "resolved")

	member := s.Member(editor)
	member.Post("/api/api-tokens", map[string]any{
		"name": "Mine", "scopes": []string{"errors:read", "errors:write"}, "expires_in_days": nil,
	}).Expect(422).Eq("fields", map[string]any{"scopes": "A workspace member can choose read scopes only."})
	memberToken := createToken(t, member, "errors:read").Str("token")
	member.WithBearer(memberToken).Get("/api/error-issues").Expect(200).Eq("issues.0.id", issueID)

	editor.Post("/api/api-tokens", map[string]any{"name": " ", "scopes": []string{"root"}, "expires_in_days": 14}).
		Expect(422).Eq("fields", map[string]any{
		"name":            "Use 1 to 100 characters.",
		"scopes":          "Choose known scopes only.",
		"expires_in_days": "Choose 7, 30, 90, or 365 days, or no expiry.",
	})
	editor.Post("/api/api-tokens", map[string]any{"name": strings.Repeat("x", 101), "scopes": []string{}, "expires_in_days": nil}).
		Expect(422).Eq("fields", map[string]any{
		"name":   "Use 1 to 100 characters.",
		"scopes": "Choose at least one scope.",
	})

	if n := member.Get("/api/api-tokens").Expect(200).Len(""); n != 1 {
		t.Fatalf("member sees %d tokens, want 1", n)
	}
	readID := created.Str("id")
	member.Delete("/api/api-tokens/" + readID).Expect(404)
	editor.Delete("/api/api-tokens/" + readID).Expect(204)
	s.Anon().WithBearer(read).Get("/api/error-issues").Problem(401, "unauthorized")
	list := editor.Get("/api/api-tokens").Expect(200)
	if n := list.Len(""); n != 1 {
		t.Fatalf("editor has %d tokens, want 1", n)
	}
	list.Eq("0.scopes", []string{"errors:read", "errors:write"})

	// hook: sql audit events have no HTTP reader
	if n := auditCount(t, s, "SELECT COUNT(*) FROM audit_events WHERE workspace_id = $1 AND action IN ('api_token.created', 'api_token.revoked')", editor.Workspace); n != 4 {
		t.Fatalf("%d api_token audit events, want 4", n)
	}

	// hook: sql backdate expiry instead of waiting for it
	s.Exec("UPDATE api_tokens SET expires_at = 1 WHERE token_hash = $1", sha256Hex(write))
	s.Anon().WithBearer(write).Get("/api/error-issues").Expect(401)

	s.Owner().Put("/api/admin/users/"+member.UserID+"/disabled", map[string]any{"disabled": true}).Expect(200)
	s.Anon().WithBearer(memberToken).Get("/api/error-issues").Expect(401)

	s.Anon().WithBearer("owl_unknown").Get("/api/error-issues").Expect(401)
}

func TestResourceLimitsHideOtherResources(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	shop := editor.Project
	billing := editor.Post("/api/projects", map[string]any{"name": "Billing"}).Expect(201).Str("id")
	checkoutApp, shopIssue := seedIssue(t, editor, shop, "Checkout", eventOne)
	invoicesApp, billingIssue := seedIssue(t, editor, billing, "Invoices", "22222222222222222222222222222222")
	checkout, invoices := checkoutApp.Str("id"), invoicesApp.Str("id")
	shopIssueID, billingIssueID := shopIssue["id"].(string), billingIssue["id"].(string)
	billingEvent := editor.Get("/api/error-issues/" + billingIssueID).Expect(200).Str("latestEventId")
	shopEvent := editor.Get("/api/error-issues/" + shopIssueID).Expect(200).Str("latestEventId")

	created := createLimited(editor, []string{"errors:read", "errors:write", "errors:delete", "errors:admin"},
		map[string]any{"projects": []string{shop, shop}, "error_apps": []string{}}).Expect(201)
	created.Eq("resources", map[string]any{"projects": []string{shop}, "error_apps": []string{}})
	byProject := s.Anon().WithBearer(created.Str("token"))
	byAppToken := createLimited(editor, []string{"errors:read"},
		map[string]any{"projects": []string{}, "error_apps": []string{checkout}}).Expect(201).Str("token")
	byApp := s.Anon().WithBearer(byAppToken)
	editor.Get("/api/api-tokens").Expect(200).
		Eq("0.resources", map[string]any{"projects": []string{}, "error_apps": []string{checkout}}).
		Eq("1.resources", map[string]any{"projects": []string{shop}, "error_apps": []string{}})

	eqStrings(t, "apps by project", ids(t, byProject.Get("/api/error-apps").Expect(200), ""), checkout)
	feed := byProject.Get("/api/error-issues").Expect(200)
	eqStrings(t, "issues by project", ids(t, feed, "issues"), shopIssueID)
	feed.Eq("counts", map[string]any{"unresolved": 1, "resolved": 0, "ignored": 0})
	byProject.Get("/api/error-issues?app_id="+invoices).Expect(200).Eq("issues", []any{}).Eq("environments", []any{})
	byProject.Get("/api/error-events/" + shopEvent).Expect(200)

	shortID := billingIssue["shortId"].(string)
	for _, r := range []harness.Req{
		{Method: "GET", Path: "/api/error-apps/" + invoices},
		{Method: "PUT", Path: "/api/error-apps/" + invoices + "/quota", Body: map[string]any{"daily_quota": 5}},
		{Method: "PUT", Path: "/api/error-apps/" + invoices + "/protection", Body: map[string]any{"allowedDomains": []any{}, "inboundFilters": []any{}, "spikeProtection": false}},
		{Method: "DELETE", Path: "/api/error-apps/" + invoices},
		{Method: "GET", Path: "/api/error-issues/" + billingIssueID},
		{Method: "GET", Path: "/api/error-issues/" + shortID},
		{Method: "GET", Path: "/api/error-issues/" + billingIssueID + "/events"},
		{Method: "GET", Path: "/api/error-issues/" + billingIssueID + "/events/" + billingEvent + "/neighbors"},
		{Method: "PATCH", Path: "/api/error-issues/" + billingIssueID, Body: map[string]any{"status": "resolved"}},
		{Method: "GET", Path: "/api/error-events/" + billingEvent},
	} {
		byProject.Send(r).Problem(404, "not_found")
	}
	byProject.Post("/api/error-issues/bulk", map[string]any{
		"ids": []string{shopIssueID, billingIssueID, shortID}, "status": "resolved",
	}).Expect(200).Eq("", map[string]any{"updated": 1})
	editor.Get("/api/error-issues/"+billingIssueID).Expect(200).Eq("status", "unresolved")
	editor.Get("/api/error-apps/"+invoices).Expect(200).Eq("quotaOverride", nil).Eq("spikeProtection", true)

	byProject.Post("/api/error-apps", map[string]any{"name": "Payroll", "platform": "php", "project_id": billing}).
		Problem(403, "resource_not_allowed").Eq("detail", "This token cannot use this project.")
	storefront := byProject.Post("/api/error-apps", map[string]any{"name": "Storefront", "platform": "php", "project_id": shop}).
		Expect(200).Str("id")

	eqStrings(t, "apps by project", ids(t, byProject.Get("/api/error-apps").Expect(200), ""), checkout, storefront)
	eqStrings(t, "apps by app", ids(t, byApp.Get("/api/error-apps").Expect(200), ""), checkout)
	byApp.Get("/api/error-apps/" + storefront).Expect(404)
	eqStrings(t, "apps by cookie", ids(t, editor.Get("/api/error-apps").Expect(200), ""), checkout, invoices, storefront)

	listed := tool(t, byApp, "read_operation", "list_issues", map[string]any{"status": "all"})
	eqStrings(t, "mcp issues by app", ids(t, listed, "result.structuredContent.issues"), shopIssueID)
	hidden := tool(t, byApp, "read_operation", "get_issue", map[string]any{"id": billingIssueID}).Eq("result.isError", true)
	problem := decodeJSON(t, hidden.Str("result.content.0.text"))
	if detail := harness.At(problem, "detail"); detail != "That resource does not exist." {
		t.Fatalf("problem detail = %v\n%s", detail, hidden.Text())
	}

	other := s.Editor()
	foreignApp, _ := seedIssue(t, other, other.Project, "Elsewhere", "33333333333333333333333333333333")
	for _, resources := range []map[string]any{
		{"projects": []string{}, "error_apps": []string{}},
		{"projects": []string{other.Project}, "error_apps": []string{}},
		{"projects": []string{}, "error_apps": []string{foreignApp.Str("id")}},
		{"projects": []string{}, "error_apps": []string{"999999"}},
		{"projects": []string{"not-an-id"}, "error_apps": []string{checkout}},
	} {
		message := "Choose projects and apps in this workspace."
		if len(resources["projects"].([]string)) == 0 && len(resources["error_apps"].([]string)) == 0 {
			message = "Choose at least one project or app."
		}
		createLimited(editor, []string{"errors:read"}, resources).Expect(422).
			Eq("fields", map[string]any{"resources": message})
	}
	unlimited := createLimited(editor, []string{"errors:read"}, nil).Expect(201).Eq("resources", nil)
	if n := s.Anon().WithBearer(unlimited.Str("token")).Get("/api/error-apps").Expect(200).Len(""); n != 3 {
		t.Fatalf("unlimited token sees %d apps, want 3", n)
	}
}

func TestRotateAndPauseKeepTheToken(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	member := s.Member(editor)
	errorApp, _ := seedIssue(t, editor, editor.Project, "Billing", eventOne)
	created := createLimited(editor, []string{"errors:read"},
		map[string]any{"projects": []string{}, "error_apps": []string{errorApp.Str("id")}}).Expect(201)
	id, old := created.Str("id"), created.Str("token")

	rotated := editor.Post("/api/api-tokens/"+id+"/rotate", nil).Expect(200)
	fresh := rotated.Str("token")
	if !tokenShape.MatchString(fresh) || fresh == old {
		t.Fatalf("rotated token %q", fresh)
	}
	rotated.Eq("prefix", fresh[:12])
	if rotated.Str("prefix") == created.Str("prefix") {
		t.Fatal("rotate kept the prefix")
	}
	for _, field := range []string{"id", "name", "scopes", "resources", "created_at", "expires_at"} {
		rotated.Eq(field, created.At(field))
	}
	rotated.Eq("paused_at", nil)
	s.Anon().WithBearer(old).Get("/api/error-issues").Expect(401)
	s.Anon().WithBearer(fresh).Get("/api/error-issues").Expect(200)
	editor.Get("/api/api-tokens").Expect(200).Missing("0.token").Eq("0.prefix", rotated.Str("prefix"))

	ping := map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}
	paused := editor.Post("/api/api-tokens/"+id+"/pause", nil).Expect(200)
	pausedAt := paused.Str("paused_at")
	editor.Post("/api/api-tokens/"+id+"/pause", nil).Expect(200).Eq("paused_at", pausedAt)
	editor.Get("/api/api-tokens").Expect(200).Eq("0.paused_at", pausedAt)
	s.Anon().WithBearer(fresh).Get("/api/error-issues").Expect(401)
	rpc(s.Anon().WithBearer(fresh), ping).Expect(401)

	// A paused token stays paused through a rotate.
	rotated = editor.Post("/api/api-tokens/"+id+"/rotate", nil).Expect(200).Eq("paused_at", pausedAt)
	fresh = rotated.Str("token")
	s.Anon().WithBearer(fresh).Get("/api/error-issues").Expect(401)

	editor.Post("/api/api-tokens/"+id+"/resume", nil).Expect(200).Eq("paused_at", nil)
	s.Anon().WithBearer(fresh).Get("/api/error-issues").Expect(200)
	rpc(s.Anon().WithBearer(fresh), ping).Expect(200)

	for _, action := range []string{"rotate", "pause", "resume"} {
		uri := "/api/api-tokens/" + id + "/" + action
		member.Post(uri, nil).Expect(404)
		s.Anon().WithBearer(fresh).Post(uri, nil).Problem(403, "token_not_allowed")
	}
	s.Anon().WithBearer(fresh).Get("/api/error-issues").Expect(200)

	editor.Delete("/api/api-tokens/" + id).Expect(204)
	editor.Post("/api/api-tokens/"+id+"/rotate", nil).Expect(404)

	// hook: sql audit events have no HTTP reader
	rows, err := s.DB().Query("SELECT action FROM audit_events WHERE workspace_id = $1 AND resource_id = $2", editor.Workspace, id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	audited := []string{}
	for rows.Next() {
		var action string
		if err := rows.Scan(&action); err != nil {
			t.Fatal(err)
		}
		audited = append(audited, action)
	}
	sort.Strings(audited)
	eqStrings(t, "audit", audited,
		"api_token.created", "api_token.paused", "api_token.paused", "api_token.resumed",
		"api_token.revoked", "api_token.rotated", "api_token.rotated")
}
