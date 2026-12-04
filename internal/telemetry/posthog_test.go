package telemetry_test

import (
	"bytes"
	"fmt"
	"strconv"
	"testing"

	logscollector "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	"google.golang.org/protobuf/proto"

	"github.com/coollabsio/owlee/internal/apptest"
	"github.com/coollabsio/owlee/internal/platform"
)

// site creates an analytics site of the editor and returns its id and public id.
func (h *harness) site() (id, publicID string) {
	h.t.Helper()
	domain := "logs-" + platform.NewID().String()[24:] + ".example"
	created := h.editorDo("POST", "/api/sites", fmt.Sprintf(`{"project_id":%q,"name":"App","domain":%q}`, h.editor.ProjectID, domain))
	if created.status != 201 {
		h.t.Fatalf("create site: %d %s", created.status, created.body)
	}
	return get(created.json(h.t), "id").(string), get(created.json(h.t), "public_id").(string)
}

// linkLogs names the source of the site's PostHog logs, or none for "".
func (h *harness) linkLogs(siteID, sourceID string) hit {
	h.t.Helper()
	body := `{"posthog_log_source_id":null}`
	if sourceID != "" {
		body = fmt.Sprintf(`{"posthog_log_source_id":%q}`, sourceID)
	}
	return h.editorDo("PUT", "/api/sites/"+siteID+"/posthog-logs", body)
}

func (h *harness) posthogLogs(path string, body []byte, headers map[string]string) hit {
	h.t.Helper()
	return h.send("POST", "/api/posthog/i/v1/logs"+path, body, headers)
}

func TestPosthogLogsGoToTheSourceTheSiteNames(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		h := newHarness(t, env)
		src := h.source("mobile")
		siteID, publicID := h.site()
		body := protobufLogs(t, "ios-app", newRecord(9, "before the link"))

		// Off by default: the site's token answers as an unknown one, and nothing is stored.
		off := h.posthogLogs("", body, map[string]string{"Authorization": "Bearer " + publicID, "Content-Type": protobufType})
		equal(t, off.status, 401)
		equal(t, off.body, append([]byte{0x08, 0x10, 0x12, 0x1f}, "invalid or missing bearer token"...))
		unknown := h.posthogLogs("?token=phc_unknown", jsonLogs(nowMs()), map[string]string{"Content-Type": jsonType})
		equal(t, unknown.status, 401)
		equal(t, string(unknown.body), `{"code":16,"message":"invalid or missing bearer token"}`)
		equal(t, h.count("SELECT COUNT(*) FROM logs WHERE source_id = $1", src.id), int64(0))

		linked := h.linkLogs(siteID, src.id)
		equal(t, linked.status, 200)
		equal(t, get(linked.json(t), "posthog_log_source_id"), src.id)
		equal(t, get(h.editorDo("GET", "/api/sites/"+siteID, "").json(t), "posthog_log_source_id"), src.id)

		stored := h.posthogLogs("", protobufLogs(t, "ios-app", newRecord(9, "bearer protobuf")),
			map[string]string{"Authorization": "Bearer " + publicID, "Content-Type": protobufType})
		equal(t, stored.status, 200)
		equal(t, stored.header.Get("Content-Type"), protobufType)
		equal(t, stored.header.Get("Access-Control-Allow-Origin"), "*")
		equal(t, len(stored.body), 0)

		stored = h.posthogLogs("/?token="+publicID, jsonLogs(nowMs()), map[string]string{"Content-Type": jsonType})
		equal(t, stored.status, 200)
		equal(t, string(stored.body), "{}")

		// posthog-js gzips without Content-Encoding; the magic bytes say it.
		stored = h.posthogLogs("?token="+publicID, gzipped(t, protobufLogs(t, "web-app", newRecord(13, "sniffed gzip"))),
			map[string]string{"Content-Type": protobufType})
		equal(t, stored.status, 200)
		stored = h.posthogLogs("", gzipped(t, protobufLogs(t, "android-app", newRecord(17, "declared gzip"))),
			map[string]string{"Authorization": "Bearer " + publicID, "Content-Type": protobufType, "Content-Encoding": "gzip"})
		equal(t, stored.status, 200)

		equal(t, sorted(h.bodies("")), []string{"Example log record", "bearer protobuf", "declared gzip", "sniffed gzip"})
		page := h.logs("q=" + "declared")
		equal(t, get(page.json(t), "items", 0, "service"), "android-app")
		equal(t, get(page.json(t), "items", 0, "sourceId"), src.id)
		equal(t, get(h.sourceView(src.id), "intake", "logs", "stored"), 4.0)
		// The source's scrubbing applies.
		for _, item := range get(h.logs("").json(t), "items").([]any) {
			if get(item, "service") == "my.service" {
				detail := h.editorDo("GET", "/api/logs/"+get(item, "id").(string), "")
				equal(t, get(detail.json(t), "attributes", "password"), "[Filtered]")
			}
		}

		// Unlinking turns the route off again.
		equal(t, h.linkLogs(siteID, "").status, 200)
		equal(t, h.posthogLogs("?token="+publicID, body, map[string]string{"Content-Type": protobufType}).status, 401)

		// Deleting the source clears the link.
		equal(t, h.linkLogs(siteID, src.id).status, 200)
		equal(t, h.editorDo("DELETE", "/api/telemetry-sources/"+src.id, "").status, 204)
		equal(t, get(h.editorDo("GET", "/api/sites/"+siteID, "").json(t), "posthog_log_source_id"), nil)
		equal(t, h.posthogLogs("?token="+publicID, body, map[string]string{"Content-Type": protobufType}).status, 401)
		equal(t, h.linkLogs(siteID, src.id).status, 404)
	})
}

func TestPosthogLogsLinkStaysInTheWorkspace(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		h := newHarness(t, env)
		siteID, _ := h.site()
		src := h.source("mine")

		other := newHarness(t, env)
		foreign := other.source("theirs")
		equal(t, h.linkLogs(siteID, foreign.id).status, 404)
		equal(t, h.linkLogs(siteID, "not-an-id").status, 404)
		equal(t, get(h.editorDo("GET", "/api/sites/"+siteID, "").json(t), "posthog_log_source_id"), nil)

		// Their own source does not reach our site, and a member cannot set it.
		equal(t, other.api(&other.editor, "PUT", "/api/sites/"+siteID+"/posthog-logs", fmt.Sprintf(`{"posthog_log_source_id":%q}`, foreign.id)).status, 404)
		member := env.MemberSession(t, h.editor.WorkspaceID)
		equal(t, h.api(&member, "PUT", "/api/sites/"+siteID+"/posthog-logs", fmt.Sprintf(`{"posthog_log_source_id":%q}`, src.id)).status, 403)
		equal(t, h.linkLogs(siteID, src.id).status, 200)
	})
}

func TestPosthogLogsKeepTheSourcesLimits(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		env.App.Config.Ingest.OTLPMaxBodyBytes = 2048
		h := newHarness(t, env)
		src := h.source("mobile")
		siteID, publicID := h.site()
		equal(t, h.linkLogs(siteID, src.id).status, 200)
		equal(t, h.editorDo("PATCH", "/api/telemetry-sources/"+src.id, `{"dailyQuota":2}`).status, 200)
		headers := map[string]string{"Authorization": "Bearer " + publicID, "Content-Type": protobufType}

		large := h.posthogLogs("", bytes.Repeat([]byte{' '}, 4096), map[string]string{"Authorization": "Bearer " + publicID, "Content-Type": jsonType})
		equal(t, large.status, 413)
		equal(t, string(large.body), `{"code":3,"message":"body is above the size limit"}`)

		partial := h.posthogLogs("", protobufLogs(t, "app", newRecord(9, "a"), newRecord(9, "b"), newRecord(9, "c")), headers)
		equal(t, partial.status, 200)
		response := &logscollector.ExportLogsServiceResponse{}
		if err := proto.Unmarshal(partial.body, response); err != nil {
			t.Fatal(err)
		}
		equal(t, response.PartialSuccess.RejectedLogRecords, int64(1))
		equal(t, response.PartialSuccess.ErrorMessage, "daily log quota reached")

		full := h.posthogLogs("", protobufLogs(t, "app", newRecord(9, "d")), headers)
		equal(t, full.status, 429)
		if retry, err := strconv.ParseUint(full.header.Get("Retry-After"), 10, 64); err != nil || retry < 1 {
			t.Fatalf("Retry-After %q", full.header.Get("Retry-After"))
		}
		equal(t, h.count("SELECT COUNT(*) FROM logs WHERE source_id = $1", src.id), int64(2))
	})
}

func TestPosthogLogsPreflight(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		h := newHarness(t, env)
		for _, path := range []string{"/api/posthog/i/v1/logs", "/api/posthog/i/v1/logs/"} {
			answer := h.send("OPTIONS", path, nil, map[string]string{
				"Origin": "https://app.example", "Access-Control-Request-Method": "POST",
			})
			equal(t, answer.status, 204)
			equal(t, answer.header.Get("Access-Control-Allow-Origin"), "*")
			equal(t, answer.header.Get("Access-Control-Allow-Methods"), "GET, POST, OPTIONS")
			equal(t, answer.header.Get("Access-Control-Allow-Headers"), "authorization, content-type, content-encoding")
		}
	})
}
