package openapi

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coollabsio/owlee/conformance/harness"
	"github.com/coollabsio/owlee/conformance/harness/fakes3"
)

const (
	eventID     = "22222222222222222222222222222222"
	replayID    = "33333333333333333333333333333333"
	bundleID    = "sourcemap-bundle-1"
	traceID     = "5b8efff798038103d269b633813fc60c"
	privacyUser = "ada%40example.com"
	segmentID   = "0"
)

type seeded struct {
	projectID, appID, issueID, eventID string
	// target is a local HTTP host:port that answers GET /health, for monitor checks.
	target                                               string
	monitorID, heartbeatID, agentID, pageID, maintPageID string
	incidentID, updateID, maintenanceID, channelID       string
	siteID, visitorID, linkHostID, linkID, sourceID      string
	logID, flagID                                        string
	spareProjectID, invitationID, membershipID, domainID string
	userID                                               string
	bucket                                               *fakes3.Fake
}

// pathValue picks ids by the resource the path names, so a route for a new
// resource fails here until it is seeded.
func (s *seeded) pathValue(t *testing.T, path, name string) string {
	t.Helper()
	resource := strings.Split(path, "/")[1]
	switch {
	case name == "event_id" || (resource == "error-events" && name == "id"):
		return s.eventID
	case name == "replay_id":
		return replayID
	case name == "segment_id":
		return segmentID
	case name == "bundle_id":
		return bundleID
	case name == "update_id":
		return s.updateID
	case strings.HasSuffix(path, "/heartbeat-token"):
		return s.heartbeatID
	}
	values := map[[2]string]string{
		{"error-apps", "id"}:        s.appID,
		{"error-issues", "id"}:      s.issueID,
		{"monitors", "id"}:          s.monitorID,
		{"agents", "id"}:            s.agentID,
		{"pages", "id"}:             s.pageID,
		{"incidents", "id"}:         s.incidentID,
		{"maintenances", "id"}:      s.maintenanceID,
		{"notifications", "id"}:     s.channelID,
		{"sites", "id"}:             s.siteID,
		{"sites", "dimension"}:      "path",
		{"sites", "name"}:           "signup", // An unknown event has empty properties.
		{"sites", "visitor_id"}:     s.visitorID,
		{"sites", "flag_id"}:        s.flagID,
		{"link-hosts", "id"}:        s.linkHostID,
		{"links", "id"}:             s.linkID,
		{"links", "dimension"}:      "country",
		{"logs", "id"}:              s.logID,
		{"services", "service"}:     "api",
		{"traces", "trace_id"}:      traceID,
		{"telemetry-sources", "id"}: s.sourceID,
		{"projects", "id"}:          s.spareProjectID,
		{"members", "id"}:           s.membershipID,
		{"invitations", "id"}:       s.invitationID,
		{"domains", "id"}:           s.domainID,
		{"admin", "id"}:             s.userID,
	}
	value, ok := values[[2]string{resource, name}]
	if !ok {
		t.Fatalf("no seeded value for {%s} in %s", name, path)
	}
	return value
}

// queryValue is a required query parameter, already encoded.
func queryValue(t *testing.T, operationID, name string) string {
	t.Helper()
	if (operationID == "export_privacy_errors" || operationID == "delete_privacy_errors") && name == "user" {
		return privacyUser
	}
	t.Fatalf("%s needs ?%s", operationID, name)
	return ""
}

// request is the URI and JSON body that call op on the seeded rows.
func (s *seeded) request(t *testing.T, op operation) (string, any) {
	t.Helper()
	uri := "/api" + op.path
	var query []string
	for _, param := range op.parameters {
		name := param["name"].(string)
		switch param["in"] {
		case "path":
			uri = strings.ReplaceAll(uri, "{"+name+"}", s.pathValue(t, op.path, name))
		case "query":
			if param["required"] == true {
				query = append(query, name+"="+queryValue(t, op.id, name))
			}
		default:
			t.Fatalf("%s: unexpected parameter location %v", op.id, param["in"])
		}
	}
	if len(query) > 0 {
		uri += "?" + strings.Join(query, "&")
	}
	if op.requestSchema == nil {
		return uri, nil
	}
	return uri, s.body(t, op.id)
}

type obj = map[string]any

func (s *seeded) body(t *testing.T, operationID string) any {
	t.Helper()
	target := "http://" + s.target + "/health"
	project := s.projectID
	switch operationID {
	case "create_monitor":
		return obj{"project_id": project, "name": "Contract", "job_type": "http", "url": target, "interval_seconds": 60, "timeout_ms": 3000}
	// The token reads the URL with its secret redacted, and sending it back keeps the saved ?key=.
	case "update_monitor":
		return obj{"name": "Renamed", "job_type": "http", "url": target}
	// Still active, since run_monitor_check returns 409 for a paused monitor.
	case "set_monitor_active":
		return obj{"active": true}
	case "rename_agent":
		return obj{"name": "dc2"}
	case "create_agent":
		return obj{"project_id": project, "name": "dc3"}
	case "test_monitor":
		return obj{"project_id": project, "name": "Probe", "job_type": "http", "url": target}
	case "create_domain":
		return obj{"domain": "other.example"}
	// The seeded membership is a member, not the owner.
	case "change_member_role":
		return obj{"role": "admin"}
	case "create_invitation":
		return obj{"email": "second@example.com", "role": "member"}
	// Opening registration needs a mail server.
	case "set_registration":
		return obj{"open": false}
	case "set_instance_quotas":
		return obj{"error_daily": 100_000, "analytics_daily": 100_000}
	case "save_smtp_settings":
		return obj{"host": "smtp.example.com", "port": 587, "username": nil, "password": nil, "from": "owlee@example.com"}
	case "create_user":
		return obj{"email": "contract-new@example.com", "password": "correct-horse-battery", "display_name": nil}
	case "set_user_installation_admin":
		return obj{"admin": false}
	case "set_user_disabled":
		return obj{"disabled": false}
	case "set_user_password":
		return obj{"password": "another-horse-battery"}
	case "save_storage_bucket":
		return s.bucket.Body(fakes3.Secret)
	// true is 409 while no bucket is saved.
	case "set_blob_storage":
		return obj{"blobs_in_s3": false}
	case "create_status_page":
		return obj{"project_id": project, "title": "Contract", "slug": "contract", "monitor_ids": []string{s.monitorID}}
	case "update_status_page":
		return obj{"title": "Status", "slug": "status", "monitor_ids": []string{s.monitorID}}
	case "create_incident":
		return obj{"project_id": project, "title": "Contract", "status": "investigating", "impact": "minor", "message": "Looking"}
	case "edit_incident":
		return obj{"title": "API slow", "impact": "major"}
	case "add_incident_update":
		return obj{"status": "monitoring", "message": "Fixed, watching."}
	case "edit_incident_update":
		return obj{"message": "Looking into it."}
	case "create_maintenance":
		return maintenanceBody(project, "Contract", s.maintPageID, s.monitorID)
	case "update_maintenance":
		return obj{
			"title": "Disk swap", "message": "New disks.", "page_id": s.maintPageID, "monitor_ids": []string{},
			"starts_at": "2030-01-01T00:00:00.000Z", "ends_at": "2030-01-01T02:00:00.000Z",
		}
	case "create_notification_channel":
		return obj{"name": "Contract", "provider": "email", "config": obj{"to": "ops@example.com"}, "monitor_ids": []string{}}
	case "update_notification_channel":
		return obj{
			"name": "Ops", "provider": "email", "config": obj{"to": "oncall@example.com"},
			"enabled": true, "error_issues": false, "monitor_ids": []string{s.monitorID},
		}
	case "create_site":
		return obj{"project_id": project, "name": "Blog", "domain": "blog.example"}
	case "update_site":
		return obj{"name": "Docs", "domain": "docs.example", "color": "#10b981"}
	case "set_site_quota":
		return obj{"daily_quota": 5000}
	case "set_site_origin":
		return obj{"accept_without_origin": true}
	case "set_site_posthog_errors":
		return obj{"posthog_error_app_id": s.appID}
	case "set_site_posthog_logs":
		return obj{"posthog_log_source_id": s.sourceID}
	case "create_site_flag":
		return flagBody("contract-new")
	case "update_site_flag":
		return flagBody("contract-renamed")
	case "update_site_public":
		return obj{"enabled": true, "slug": "docs-stats", "threshold": 0, "sections": []string{"pageviews", "visitors"}}
	case "create_link_host":
		return obj{"hostname": "l.docs.example", "site_id": s.siteID}
	// The same hostname, so the link stays on a verified host.
	case "update_link_host":
		return obj{"hostname": "go.docs.example", "site_id": s.siteID, "note": "Docs"}
	case "create_link":
		return obj{"project_id": project, "host_id": s.linkHostID, "slug": "second", "destination": "https://example.org/2"}
	case "update_link":
		return obj{"host_id": s.linkHostID, "slug": "start", "destination": "https://example.org/start", "redirect_type": "permanent"}
	case "update_link_public":
		return obj{"enabled": true, "slug": "start-stats", "threshold": 0, "sections": []string{"clicks"}}
	case "create_telemetry_source":
		return obj{"project_id": project, "name": "contract"}
	case "update_telemetry_source":
		return obj{"name": "renamed", "dailyQuota": 1000}
	case "create_project":
		return obj{"name": "Contract two", "color": "#0ea5e9"}
	case "update_project":
		return obj{"name": "Contract renamed", "color": "#4f46e5"}
	case "rename_workspace":
		return obj{"name": "Contract workspace"}
	case "rename_error_app":
		return obj{"name": "Contract app", "platform": "node"}
	case "create_error_app":
		return obj{"name": "Billing", "platform": "node", "project_id": project}
	case "set_error_app_quota":
		return obj{"daily_quota": 5000}
	case "set_error_app_protection":
		return obj{
			"allowedDomains":  []string{"https://shop.example.com/cart"},
			"inboundFilters":  []string{"localhost"},
			"spikeProtection": true,
		}
	case "set_error_app_replays":
		return obj{"enabled": true, "dailyBytes": 1_048_576, "hourlyLimit": 50}
	case "bulk_update_issue_status":
		return obj{"ids": []string{s.issueID}, "status": "ignored"}
	case "update_issue_status":
		return obj{"status": "resolved"}
	// An unknown id, so delete_issue still finds the seeded issue.
	case "bulk_delete_issues":
		return obj{"ids": []string{"unknown"}}
	}
	t.Fatalf("no request body for %s", operationID)
	return nil
}

func maintenanceBody(projectID, title, pageID, monitorID string) obj {
	return obj{
		"project_id": projectID, "title": title, "message": "New disks.", "page_id": pageID,
		"monitor_ids": []string{monitorID}, "starts_at": "2030-01-01T00:00:00.000Z",
		"ends_at": "2030-01-01T01:00:00.000Z",
	}
}

// poll reads path until ok accepts the response.
func poll(t *testing.T, c *harness.Client, path string, ok func(*harness.Response) bool) *harness.Response {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		r := c.Get(path).Expect(200)
		if ok(r) {
			return r
		}
		if time.Now().After(deadline) {
			t.Fatalf("GET %s never had the ingested row\n%s", path, r.Text())
		}
		// hook: wait ingest may land after the ingest response
		time.Sleep(25 * time.Millisecond)
	}
}

func nonEmpty(path string) func(*harness.Response) bool {
	return func(r *harness.Response) bool {
		items, _ := r.At(path).([]any)
		return len(items) > 0
	}
}

func localTarget(t *testing.T) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "ok") })
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return strings.TrimPrefix(server.URL, "http://")
}

func seed(t *testing.T, s *harness.Server, editor, member *harness.Client) *seeded {
	t.Helper()
	out := &seeded{projectID: editor.Project}
	seedErrors(t, s, editor, out)
	seedBundle(s, out.appID, editor.Workspace)
	project := editor.Project
	create := func(path string, body any) *harness.Response {
		t.Helper()
		r := editor.Post(path, body)
		if r.Status < 200 || r.Status > 299 {
			t.Fatalf("POST %s: %d %s", path, r.Status, r.Text())
		}
		return r
	}

	// Status and notifications.
	out.target = localTarget(t)
	out.monitorID = create("/api/monitors", obj{
		"project_id": project, "name": "API", "job_type": "http",
		"url": "http://" + out.target + "/health?key=s3cret", "interval_seconds": 60, "timeout_ms": 3000,
	}).Str("id")
	out.heartbeatID = create("/api/monitors", obj{"project_id": project, "name": "Backup", "job_type": "heartbeat", "url": ""}).Str("id")
	out.agentID = create("/api/agents", obj{"project_id": project, "name": "dc1"}).Str("id")
	out.pageID = create("/api/pages", obj{
		"project_id": project, "title": "Status", "slug": "status", "monitor_ids": []string{out.monitorID},
	}).Str("id")
	// Its own page, so deleting pageID keeps the maintenance window.
	out.maintPageID = create("/api/pages", obj{
		"project_id": project, "title": "Maintenance", "slug": "maint", "monitor_ids": []string{},
	}).Str("id")
	incident := create("/api/incidents", obj{
		"project_id": project, "title": "API down", "status": "investigating", "impact": "minor",
		"message": "Looking", "page_id": out.pageID, "monitor_id": out.monitorID,
	})
	out.incidentID, out.updateID = incident.Str("id"), incident.Str("updates.0.id")
	out.maintenanceID = create("/api/maintenances", maintenanceBody(project, "Disk swap", out.maintPageID, out.monitorID)).Str("id")
	// Email, because a webhook URL goes through the outbound URL check.
	out.channelID = create("/api/notifications", obj{
		"name": "Ops", "provider": "email", "config": obj{"to": "ops@example.com"}, "monitor_ids": []string{out.monitorID},
	}).Str("id")

	// Insights. The development config accepts events without a verified domain.
	site := create("/api/sites", obj{"project_id": project, "name": "Docs", "domain": "docs.example"})
	out.siteID = site.Str("id")
	s.Anon().Send(harness.Req{
		Method: "POST", Path: "/api/receive",
		Body: obj{"site": site.Str("public_id"), "type": "pageview", "url": "https://docs.example/start", "hostname": "docs.example"},
		Header: map[string]string{
			"user-agent": "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_5) AppleWebKit/537.36 Chrome/128.0.0.0 Safari/537.36",
			"origin":     "https://docs.example",
		},
	}).Expect(202)
	out.visitorID = poll(t, editor, "/api/sites/"+out.siteID+"/visitors", nonEmpty("rows")).Str("rows.0.id")
	out.flagID = create("/api/sites/"+out.siteID+"/flags", flagBody("contract")).Str("id")
	out.linkHostID = create("/api/link-hosts", obj{"hostname": "go.docs.example", "site_id": out.siteID}).Str("id")
	// hook: sql no DNS stub reaches a subprocess, so mark the workspace's domains verified as if their TXT records resolved
	s.Exec("UPDATE domains SET verified = 1 WHERE workspace_id = $1", editor.Workspace)
	out.linkID = create("/api/links", obj{
		"project_id": project, "host_id": out.linkHostID, "slug": "start", "destination": "https://example.org",
	}).Str("id")

	// Telemetry: one span and one log of the same trace, stamped now, so the
	// default ranges of the reads hold them.
	source := create("/api/telemetry-sources", obj{"project_id": project, "name": "api"})
	out.sourceID = source.Str("id")
	now := time.Now().UnixNano()
	resource := obj{"attributes": []any{obj{"key": "service.name", "value": obj{"stringValue": "api"}}}}
	spans := obj{"resourceSpans": []any{obj{"resource": resource, "scopeSpans": []any{obj{"spans": []any{obj{
		"traceId": traceID, "spanId": "eee19b7ec3c1b174", "name": "GET /", "kind": 2,
		"startTimeUnixNano": strconv.FormatInt(now, 10), "endTimeUnixNano": strconv.FormatInt(now+10_000_000, 10),
	}}}}}}}
	logs := obj{"resourceLogs": []any{obj{"resource": resource, "scopeLogs": []any{obj{"logRecords": []any{obj{
		"timeUnixNano": strconv.FormatInt(now, 10), "severityNumber": 9, "severityText": "INFO",
		"traceId": traceID, "spanId": "eee19b7ec3c1b174", "body": obj{"stringValue": "served /"},
	}}}}}}}
	for _, ingest := range []struct {
		path string
		body any
	}{{"/otlp/v1/traces", spans}, {"/otlp/v1/logs", logs}} {
		s.Anon().Send(harness.Req{
			Method: "POST", Path: ingest.path, Body: ingest.body,
			Header: map[string]string{"authorization": "Bearer " + source.Str("token")},
		}).Expect(200)
	}
	out.logID = poll(t, editor, "/api/logs", nonEmpty("items")).Str("items.0.id")

	// The workspace. The error event above has the user the privacy routes ask about.
	out.spareProjectID = create("/api/projects", obj{"name": "Contract"}).Str("id")
	out.invitationID = create("/api/invitations", obj{"email": "invitee@example.com", "role": "member"}).Str("id")
	members := editor.Get("/api/members").Expect(200)
	for i := 0; i < members.Len(""); i++ {
		if members.At(fmt.Sprintf("%d.user_id", i)) == member.UserID {
			out.membershipID = members.Str(fmt.Sprintf("%d.id", i))
		}
	}
	if out.membershipID == "" {
		t.Fatalf("no membership of the member in %s", members.Text())
	}

	// Not docs.example, which the link host needs verified.
	out.domainID = create("/api/domains", obj{"domain": "contract.example"}).Str("id")

	// Admin. It owns no workspace, so delete_user can delete it.
	out.userID = create("/api/admin/users", obj{
		"email": "contract-user@example.com", "password": "correct-horse-battery", "display_name": "Contract",
	}).Str("id")
	out.bucket = fakes3.Start(t)
	return out
}

func seedErrors(t *testing.T, s *harness.Server, editor *harness.Client, out *seeded) {
	t.Helper()
	created := editor.Post("/api/error-apps", obj{"name": "Checkout", "platform": "javascript", "project_id": editor.Project}).Expect(200)
	appID, key := created.Str("id"), created.Str("publicKey")
	event := obj{
		"event_id":    eventID,
		"level":       "error",
		"platform":    "javascript",
		"environment": "production",
		"release":     "shop@1.4.0",
		"server_name": "web-1",
		"logger":      "app",
		"sdk":         obj{"name": "sentry.javascript.browser", "version": "8.0.0"},
		"user":        obj{"email": "ada@example.com"},
		"tags":        obj{"browser": "Firefox", "replayId": replayID},
		"contexts":    obj{"os": obj{"name": "Linux"}},
		"breadcrumbs": obj{"values": []any{obj{
			"timestamp": 1_700_000_000.0, "category": "ui.click", "message": "Pay", "level": "info",
		}}},
		"exception": obj{"values": []any{obj{
			"type":      "TypeError",
			"value":     "cart is undefined",
			"mechanism": obj{"type": "onerror", "handled": false},
			"stacktrace": obj{"frames": []any{obj{
				"filename": "app.js", "function": "checkout", "lineno": 12, "colno": 4, "in_app": true,
				"context_line": "cart.total()", "pre_context": []string{"function checkout() {"}, "post_context": []string{"}"},
			}}},
		}}},
	}
	s.Anon().Send(harness.Req{
		Method: "POST", Path: "/api/" + appID + "/store/", Body: event,
		Header: map[string]string{"x-sentry-auth": "Sentry sentry_key=" + key + ", sentry_version=7"},
	}).Expect(200)
	editor.Put("/api/error-apps/"+appID+"/replays-settings", obj{"enabled": true, "dailyBytes": 536_870_912, "hourlyLimit": 1000}).Expect(200)

	replayEvent := harness.Show(obj{
		"type": "replay_event", "replay_id": replayID, "event_id": replayID, "replay_type": "session",
		"segment_id": 0, "timestamp": 1_700_000_001.0, "replay_start_timestamp": 1_700_000_000.0,
		"urls": []string{"https://shop.example/cart"}, "release": "shop@1.4.0", "environment": "production",
		"user": obj{"email": "ada@example.com"},
	})
	recording := "{\"segment_id\":0}\n[{\"type\":4,\"data\":{},\"timestamp\":1700000000000}]"
	envelope := fmt.Sprintf("{\"event_id\":%q}\n{\"type\":\"replay_event\"}\n%s\n{\"type\":\"replay_recording\",\"length\":%d}\n%s\n",
		replayID, replayEvent, len(recording), recording)
	r := s.Anon().Send(harness.Req{Method: "POST", Path: "/api/" + appID + "/envelope/?sentry_key=" + key, Body: envelope}).Expect(200)
	if limits := r.Header.Values("x-sentry-rate-limits"); len(limits) != 0 {
		t.Fatalf("the replay was rate limited: %v", limits)
	}
	out.appID = appID
	out.issueID = poll(t, editor, "/api/error-issues?app_id="+appID, nonEmpty("issues")).Str("issues.0.id")
	out.eventID = poll(t, editor, "/api/error-issues/"+out.issueID+"/events", nonEmpty("items")).Str("items.0.id")
}

// seedBundle writes the rows an upload stores. The sourcemaps package covers the upload itself.
func seedBundle(s *harness.Server, appID, workspaceID string) {
	// hook: sql a source map upload needs sentry-cli's chunked protocol, so this inserts the rows an upload stores
	s.Exec(`INSERT INTO sourcemap_bundles (id, workspace_id, checksum, release, dist, file_count, skipped_count, created_at)
		VALUES ($1, $2, $3, 'shop@1.4.0', NULL, 1, 0, 1700000000000)`, bundleID, workspaceID, strings.Repeat("0", 40))
	// hook: sql see above
	s.Exec("INSERT INTO sourcemap_bundle_apps (bundle_id, app_id) VALUES ($1, $2)", bundleID, appID)
	// hook: sql see above
	s.Exec(`INSERT INTO sourcemap_files (app_id, debug_id, bundle_id, url, map_gz, minified_gz, size, last_used_at)
		VALUES ($1, 'a0000000-0000-4000-8000-000000000001', $2, '~/app.js.map', $3, NULL, 3, 1700000000000)`,
		appID, bundleID, []byte{1, 2, 3})
}

// flagBody is a flag with a variant, a property condition and a payload, so
// every part of the schema is in the walk.
func flagBody(key string) obj {
	return obj{
		"key": key, "description": "Contract", "active": true,
		"conditions": []any{
			obj{"properties": []any{obj{"key": "plan", "operator": "exact", "value": []string{"pro"}}}, "rollout_percentage": 50, "variant": "test"},
			obj{"properties": []any{obj{"key": "beta", "operator": "is_set"}}, "rollout_percentage": nil, "variant": nil},
		},
		"variants": []any{obj{"key": "control", "rollout_percentage": 50}, obj{"key": "test", "rollout_percentage": 50}},
		"payloads": obj{"test": obj{"color": "green"}},
	}
}
