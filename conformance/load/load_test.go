// Package load drives one Owlee server with a large amount of every kind of data and reports the
// server's memory, CPU and latency for each phase. It is a measuring tool, not a conformance test:
// it runs only with OWLEE_LOAD=1.
//
//	OWLEE_LOAD=1 OWLEE_BIN=/path/to/owlee go test ./load -run TestLoad -v -timeout 30m
//
// OWLEE_LOAD_SCALE multiplies the amount of data (default 1). OWLEE_LOAD_WORKERS is the number of
// concurrent senders (default 16). OWLEE_LOAD_OUT is the directory of result.json and the profiles
// (default a new temporary directory). OWLEE_LOAD_SMOKE=1 sends 1/20 of the data, to check the
// harness itself. With a binary built with `-tags pprof`, OWLEE_PPROF_LISTEN=127.0.0.1:6061 adds
// the Go heap numbers and saves heap, allocs and CPU profiles for each phase.
// OWLEE_LOAD_KEEP_DB=1 copies the SQLite database to OWLEE_LOAD_OUT/owlee.sqlite at the end.
package load

import (
	"fmt"
	mrand "math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coollabsio/owlee/conformance/harness"
)

const (
	siteDomain   = "load.test"
	bundleURL    = "https://load.test/assets/app.min.js"
	mapDebugID   = "c0000000-0000-4000-8000-000000000003"
	chunkBytes   = 8 * 1024 * 1024
	chunksPath   = "/api/0/organizations/owlee/chunk-upload/"
	assemblePath = "/api/0/organizations/owlee/artifactbundle/assemble/"
)

// unlimited lifts every intake rate limit and the log and span quotas, so a phase measures the work of
// storing the data and never the limiter.
var unlimited = map[string]string{
	"OWLEE_ERROR_RATE_PROJECT_PER_MIN":  "1000000000",
	"OWLEE_ERROR_RATE_PROJECT_BURST":    "1000000000",
	"OWLEE_ERROR_RATE_IP_PER_MIN":       "1000000000",
	"OWLEE_ERROR_RATE_IP_BURST":         "1000000000",
	"OWLEE_ANALYTICS_RATE_SITE_PER_MIN": "1000000000",
	"OWLEE_ANALYTICS_RATE_SITE_BURST":   "1000000000",
	"OWLEE_ANALYTICS_RATE_IP_PER_MIN":   "1000000000",
	"OWLEE_ANALYTICS_RATE_IP_BURST":     "1000000000",
	"OWLEE_REPLAY_RATE_APP_PER_MIN":     "1000000000",
	"OWLEE_REPLAY_RATE_IP_PER_MIN":      "1000000000",
	"OWLEE_OTLP_RATE_SOURCE_PER_MIN":    "1000000000",
	"OWLEE_OTLP_RATE_SOURCE_BURST":      "1000000000",
	"OWLEE_OTLP_RATE_IP_PER_MIN":        "1000000000",
	"OWLEE_OTLP_RATE_IP_BURST":          "1000000000",
	"OWLEE_LOG_DAILY_QUOTA":             "1000000000000",
	"OWLEE_SPAN_DAILY_QUOTA":            "1000000000000",
	// Store every event of an issue instead of a sample after the first five.
	"OWLEE_ERROR_KEEP_FIRST": "1000000000",
	// The senders name a visitor's address in X-Forwarded-For.
	"OWLEE_PROXY_HOPS": "1",
}

func envInt(t *testing.T, name string, fallback int) int {
	t.Helper()
	value := os.Getenv(name)
	if value == "" {
		return fallback
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < 1 {
		t.Fatalf("%s=%q is not a positive integer", name, value)
	}
	return n
}

type rig struct {
	t      *testing.T
	s      *harness.Server
	editor *harness.Client
	run    *runner
	verify map[string]any
}

// count is the number of rows in table.
func (g *rig) count(table string) int64 {
	g.t.Helper()
	var n int64
	// hook: sql no route counts the stored rows of a table, and the count must not depend on the reads it checks
	if err := g.s.DB().QueryRow("SELECT CAST(COUNT(*) AS BIGINT) FROM " + table).Scan(&n); err != nil {
		g.t.Fatalf("count %s: %v", table, err)
	}
	return n
}

func (g *rig) rows(table string) func() int64 { return func() int64 { return g.count(table) } }

// ids reads the field of every object in the list at path. It fails when the list is empty,
// because then the read phase would measure empty answers.
func (g *rig) ids(r *harness.Response, path, field string) []string {
	g.t.Helper()
	r.Expect(200)
	list, _ := r.At(path).([]any)
	var out []string
	for _, item := range list {
		if id, ok := harness.At(item, field).(string); ok {
			out = append(out, id)
		}
	}
	if len(out) == 0 {
		g.t.Fatalf("GET %s has no %s.%s\n%.600s", r.Path, path, field, r.Text())
	}
	return out
}

func TestLoad(t *testing.T) {
	if os.Getenv("OWLEE_LOAD") != "1" {
		t.Skip("set OWLEE_LOAD=1 to run the load measurement")
	}
	scale := envInt(t, "OWLEE_LOAD_SCALE", 1)
	workers := envInt(t, "OWLEE_LOAD_WORKERS", 16)
	divide := 1
	if os.Getenv("OWLEE_LOAD_SMOKE") == "1" {
		divide = 20
	}
	n := func(base int) int { return max(base*scale/divide, 1) }

	out := os.Getenv("OWLEE_LOAD_OUT")
	if out == "" {
		// Not t.TempDir, which is removed when the test ends.
		dir, err := os.MkdirTemp("", "owlee-load-")
		if err != nil {
			t.Fatal(err)
		}
		out = dir
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}

	opts := []harness.Option{}
	for name, value := range unlimited {
		opts = append(opts, harness.Env(name, value))
	}
	pprof := os.Getenv("OWLEE_PPROF_LISTEN")
	if pprof != "" {
		// A server left over from an earlier run would answer for the new one.
		if conn, err := net.Dial("tcp", pprof); err == nil {
			conn.Close()
			t.Fatalf("OWLEE_PPROF_LISTEN=%s is in use by another process", pprof)
		}
		opts = append(opts, harness.Env("OWLEE_PPROF_LISTEN", pprof))
	}
	s := harness.Start(t, opts...)
	// The instance quotas are Admin settings: set them to the largest value.
	s.Owner().Put("/api/admin/settings/quotas", map[string]any{"error_daily": 100_000_000, "analytics_daily": 100_000_000}).Expect(200)
	g := &rig{t: t, s: s, editor: s.Editor(), verify: map[string]any{}}
	g.run = newRunner(t, s, workers, out, pprof)
	if pprof != "" && g.run.heapStats() == nil {
		t.Fatalf("OWLEE_PPROF_LISTEN=%s is set but the server does not serve pprof there; build it with -tags pprof", pprof)
	}
	editor, project := g.editor, g.editor.Project

	api := editor.Post("/api/error-apps", map[string]any{"name": "Load API", "platform": "node", "project_id": project}).Expect(200)
	web := editor.Post("/api/error-apps", map[string]any{"name": "Load Web", "platform": "javascript", "project_id": project}).Expect(200)
	editor.Put("/api/error-apps/"+web.Str("id")+"/replays-settings", map[string]any{"enabled": true, "dailyBytes": 100 << 30, "hourlyLimit": 100000}).Expect(200)
	site := editor.Post("/api/sites", map[string]any{"project_id": project, "name": "Load", "domain": siteDomain}).Expect(201)
	source := editor.Post("/api/telemetry-sources", map[string]any{"project_id": project, "name": "Load"}).Expect(200)
	uploader := editor.Post("/api/api-tokens", map[string]any{"name": "CI", "scopes": []string{"sourcemaps:write"}, "expires_in_days": nil, "resources": nil}).Expect(201).Str("token")

	envelopeOf := func(app *harness.Response) string {
		return "/api/" + app.Str("id") + "/envelope/?sentry_key=" + app.Str("publicKey")
	}
	envelopeHeader := map[string]string{"Content-Type": "application/x-sentry-envelope"}
	envelopeGzip := map[string]string{"Content-Type": "application/x-sentry-envelope", "Content-Encoding": "gzip"}
	users := 5000 * scale

	// Errors: many issues, and many events for each.
	issues, errorEvents := n(500), n(20000)
	templates := make([][]byte, issues)
	for k := range templates {
		templates[k] = errorTemplate(k)
	}
	apiEnvelope := envelopeOf(api)
	g.run.run(phase{
		name: "errors", n: errorEvents, stored: g.rows("events"), want: int64(errorEvents),
		build: func(i int, rng *mrand.Rand) request {
			// Every issue gets one event, then a few issues get most of the rest.
			k := i
			if i >= issues {
				skew := rng.Float64()
				k = int(float64(issues) * skew * skew * skew)
			}
			body, header := eventEnvelope(templates[k], rng, users), envelopeHeader
			if i%4 == 0 {
				body, header = gzipBytes(body), envelopeGzip
			}
			return request{method: "POST", path: apiEnvelope, header: header, body: body}
		},
	})
	if got := g.count("issues"); got != int64(issues) {
		t.Errorf("errors: %d issues, want %d", got, issues)
	}

	// Analytics: the tracker's pageviews, custom events and web vitals from many visitors.
	visitors := 4000 * scale
	publicID := site.Str("public_id")
	pageviews := n(50000)
	g.run.run(phase{
		name: "analytics", n: pageviews, stored: g.rows("insight_events"), want: int64(pageviews),
		build: func(i int, rng *mrand.Rand) request {
			visitor := rng.IntN(visitors)
			return request{method: "POST", path: "/api/receive", body: trackerEvent(i, publicID, siteDomain, rng), header: map[string]string{
				"Content-Type": "application/json", "Origin": "https://" + siteDomain,
				"User-Agent": userAgents[visitor%len(userAgents)], "X-Forwarded-For": visitorIP(visitor),
			}}
		},
	})

	const posthogBatchSize = 50
	posthogBatches := n(20000) / posthogBatchSize
	g.run.run(phase{
		name: "posthog", n: posthogBatches, stored: g.rows("insight_events"), want: int64(posthogBatches * posthogBatchSize),
		build: func(i int, rng *mrand.Rand) request {
			visitor := rng.IntN(visitors)
			return request{method: "POST", path: "/api/posthog/batch/", body: posthogBatch(publicID, siteDomain, posthogBatchSize, visitors, rng), header: map[string]string{
				"Content-Type": "application/json", "Content-Encoding": "gzip", "Origin": "https://" + siteDomain,
				"User-Agent": userAgents[visitor%len(userAgents)], "X-Forwarded-For": visitorIP(visitor),
			}}
		},
	})

	// Telemetry: OTLP protobuf, every second request gzip.
	const otlpBatch = 500
	otlp := func(i int) map[string]string {
		header := map[string]string{"Authorization": "Bearer " + source.Str("token"), "Content-Type": "application/x-protobuf"}
		if i%2 == 1 {
			header["Content-Encoding"] = "gzip"
		}
		return header
	}
	gzipOdd := func(i int, body []byte) []byte {
		if i%2 == 1 {
			return gzipBytes(body)
		}
		return body
	}
	nowMS := time.Now().UnixMilli()
	logBatches := n(200000) / otlpBatch
	g.run.run(phase{
		name: "logs", n: logBatches, stored: g.rows("logs"), want: int64(logBatches * otlpBatch),
		build: func(i int, rng *mrand.Rand) request {
			body := otlpLogs(i, otlpBatch, nowMS, rng)
			return request{method: "POST", path: "/otlp/v1/logs", header: otlp(i), body: gzipOdd(i, body)}
		},
	})
	spanBatches := n(100000) / otlpBatch
	g.run.run(phase{
		name: "traces", n: spanBatches, stored: g.rows("spans"), want: int64(spanBatches * otlpBatch),
		build: func(i int, rng *mrand.Rand) request {
			body := otlpSpans(i, otlpBatch/spansPerTrace, nowMS, rng)
			return request{method: "POST", path: "/otlp/v1/traces", header: otlp(i), body: gzipOdd(i, body)}
		},
	})

	// Replays: sessions of ten segments, each a full snapshot and its mutations.
	const segmentsPerReplay = 10
	segments := n(300)
	recordings := make([][]byte, 4)
	for i := range recordings {
		recordings[i] = rrwebRecording(uint64(i), 1500)
	}
	replayIDs := make([]string, segments/segmentsPerReplay+1)
	for i := range replayIDs {
		replayIDs[i] = harness.RandomHex(16)
	}
	webEnvelope := envelopeOf(web)
	startS := float64(time.Now().Unix() - 3600)
	g.run.run(phase{
		name: "replays", n: segments, stored: g.rows("replay_segments"), want: int64(segments),
		build: func(i int, rng *mrand.Rand) request {
			body := replayEnvelope(replayIDs[i/segmentsPerReplay], i%segmentsPerReplay, startS, recordings[i%len(recordings)], rng)
			return request{method: "POST", path: webEnvelope, header: envelopeHeader, body: body}
		},
	})

	// Source maps: one large map, uploaded the way sentry-cli does, then minified events that need it.
	mapJSON, columns := sourceMap(300, 150_000)
	bundle := artifactBundle(mapJSON, mapDebugID)
	g.verify["source_map_mb"] = mb(int64(len(mapJSON)))
	g.verify["source_map_bundle_mb"] = mb(int64(len(bundle)))
	bearer := map[string]string{"Authorization": "Bearer " + uploader}
	var chunks []string
	for at := 0; at < len(bundle); at += chunkBytes {
		chunks = append(chunks, sha1Hex(bundle[at:min(at+chunkBytes, len(bundle))]))
	}
	g.run.run(phase{
		name: "map-chunks", n: len(chunks),
		build: func(i int, _ *mrand.Rand) request {
			body, contentType := multipartFile("file_gzip", chunks[i], gzipBytes(bundle[i*chunkBytes:min((i+1)*chunkBytes, len(bundle))]))
			return request{method: "POST", path: chunksPath, header: map[string]string{"Authorization": bearer["Authorization"], "Content-Type": contentType}, body: body}
		},
	})
	assemble := map[string]any{"checksum": sha1Hex(bundle), "chunks": chunks, "projects": []string{web.Str("slug")}}
	g.run.run(phase{
		name: "map-assemble", n: 1, stored: g.rows("sourcemap_files"), want: 1,
		build: func(int, *mrand.Rand) request {
			return request{method: "POST", path: assemblePath, header: map[string]string{"Authorization": bearer["Authorization"], "Content-Type": "application/json"}, body: mustJSON(assemble)}
		},
	})
	s.Anon().WithBearer(uploader).Post(assemblePath, assemble).Expect(200).Eq("state", "ok")

	const minifiedIssues = 20
	minified := make([][]byte, minifiedIssues)
	for k := range minified {
		minified[k] = minifiedTemplate(k, bundleURL, mapDebugID, columns)
	}
	minifiedEvents := n(2000)
	g.run.run(phase{
		name: "symbolicate", n: minifiedEvents, stored: g.rows("events"), want: int64(minifiedEvents),
		build: func(i int, rng *mrand.Rand) request {
			return request{method: "POST", path: webEnvelope, header: envelopeHeader, body: eventEnvelope(minified[i%minifiedIssues], rng, users)}
		},
	})

	// A restart runs the hourly retention at once, as a server that runs for an hour does.
	s.Stop()
	s.Restart()
	g.run.restarted()
	time.Sleep(5 * time.Second)
	g.reads(n(200), api.Str("id"), web.Str("id"), site.Str("id"), source.Str("id"), nowMS)

	rep := report{
		Bin: s.Bin, Backend: s.Backend(), Scale: scale, Smoke: divide > 1, Workers: workers, ClientCPUs: runtime.NumCPU(),
		DBBytes: g.dbBytes(), Phases: g.run.results,
	}
	if pprof != "" {
		rep.ProfilesDir = out
	}
	if p, err := readProc(s.PID()); err == nil {
		rep.VmHWMMB = float64(p.hwmKB) / 1024
		rep.TotalCPUS = float64(p.cpuTicks) / ticksPerSecond
	}
	if os.Getenv("OWLEE_LOAD_KEEP_DB") == "1" && !s.Postgres() {
		// hook: sql keeps a copy of the loaded database for EXPLAIN QUERY PLAN
		kept := filepath.Join(out, "owlee.sqlite")
		_ = os.Remove(kept)
		if _, err := s.DB().Exec("VACUUM INTO ?", kept); err != nil {
			t.Errorf("keep database: %v", err)
		}
	}
	result := filepath.Join(out, "result.json")
	writeJSON(t, result, struct {
		report
		Verify map[string]any `json:"verify"`
	}{rep, g.verify})
	t.Logf("\n%s\nscale %d, %d workers, %s, database %.0f MB, VmHWM %.0f MB, server CPU %.1f s\nverify: %s\nresults: %s",
		g.run.table(), scale, workers, rep.Backend, mb(rep.DBBytes), rep.VmHWMMB, rep.TotalCPUS, harness.Show(g.verify), result)
}

// read is one GET of the read phase. path gets the request number, so a detail route can walk ids.
type read struct {
	label string
	path  func(i int) string
}

// reads calls every list, detail and statistics route the UI uses for the data the earlier phases
// stored, each one `each` times and all of them mixed. Before that it checks through the same
// routes that the data is there.
func (g *rig) reads(each int, apiApp, webApp, siteID, sourceID string, nowMS int64) {
	t, editor, project := g.t, g.editor, g.editor.Project
	header := map[string]string{"Cookie": editor.Cookie, "x-owlee-workspace": editor.Workspace}
	var list []read
	fixed := func(label, path string) { list = append(list, read{label, func(int) string { return path }}) }
	walk := func(label, format string, ids []string) {
		list = append(list, read{label, func(i int) string { return fmt.Sprintf(format, ids[i/len(list)%len(ids)]) }})
	}

	// Errors.
	feed := editor.Get("/api/error-issues?app_id=" + apiApp)
	issueIDs := g.ids(feed, "issues", "id")
	g.verify["issue_feed_counts"] = feed.At("counts")
	eventIDs := g.ids(editor.Get("/api/error-issues/"+issueIDs[0]+"/events?range=30d"), "items", "id")
	fixed("error-apps", "/api/error-apps")
	fixed("error-apps/{id}", "/api/error-apps/"+apiApp)
	fixed("error-issues", "/api/error-issues?app_id="+apiApp)
	fixed("error-issues project", "/api/error-issues?project="+project)
	fixed("error-issues sort=events", "/api/error-issues?app_id="+apiApp+"&sort=events&order=desc")
	fixed("error-issues sort=users", "/api/error-issues?app_id="+apiApp+"&sort=users")
	fixed("error-issues q", "/api/error-issues?app_id="+apiApp+"&q=timeout")
	fixed("error-issues environment", "/api/error-issues?app_id="+apiApp+"&environment=staging")
	walk("error-issues/{id}", "/api/error-issues/%s", issueIDs)
	walk("error-issues/{id} 30d", "/api/error-issues/%s?range=30d", issueIDs)
	walk("error-issues/{id}/events", "/api/error-issues/%s/events?range=30d", issueIDs)
	walk("error-events/{id}", "/api/error-events/%s", eventIDs)
	walk("events/{id}/neighbors", "/api/error-issues/"+issueIDs[0]+"/events/%s/neighbors", eventIDs)

	// The minified events must come back with the frames of the original sources.
	webFeed := editor.Get("/api/error-issues?app_id=" + webApp)
	webIssues := g.ids(webFeed, "issues", "id")
	g.verify["minified_issue_counts"] = webFeed.At("counts")
	webEvents := g.ids(editor.Get("/api/error-issues/"+webIssues[0]+"/events?range=30d"), "items", "id")
	resolved := editor.Get("/api/error-events/" + webEvents[0]).Expect(200)
	if !strings.Contains(resolved.Text(), "src/modules/") {
		t.Errorf("symbolicate: the event has no frame from the source map\n%.1500s", resolved.Text())
	}
	g.verify["symbolicated_frame"] = resolved.At("exceptions.0.frames.0.filename")
	walk("error-events/{id} symbolicated", "/api/error-events/%s", webEvents)
	fixed("error-apps/{id}/sourcemaps", "/api/error-apps/"+webApp+"/sourcemaps")

	// Replays.
	replays := editor.Get("/api/error-replays?app_id=" + webApp)
	replayIDs := g.ids(replays, "items", "id")
	g.verify["replays_listed"] = len(replayIDs)
	detail := editor.Get("/api/error-apps/" + webApp + "/replays/" + replayIDs[0]).Expect(200)
	fixed("error-replays", "/api/error-replays?app_id="+webApp)
	walk("replays/{id}", "/api/error-apps/"+webApp+"/replays/%s", replayIDs)
	if segments, _ := detail.At("segments").([]any); len(segments) > 0 {
		list = append(list, read{"replays/{id}/segments/{n}", func(i int) string {
			return fmt.Sprintf("/api/error-apps/%s/replays/%s/segments/%v", webApp, replayIDs[0], segments[i/len(list)%len(segments)])
		}})
	} else {
		t.Errorf("replays: the detail lists no segments\n%.600s", detail.Text())
	}

	// Analytics, on the longest window the statistics allow.
	site := "/api/sites/" + siteID
	year := fmt.Sprintf("?from=%d", nowMS/1000-365*86_400)
	overview := editor.Get(site + "/overview" + year).Expect(200)
	g.verify["site_pageviews"], g.verify["site_visitors"] = overview.At("pageviews"), overview.At("visitors")
	fixed("sites", "/api/sites")
	fixed("sites/{id}", site)
	fixed("sites/{id}/overview 30d", site+"/overview")
	fixed("sites/{id}/overview 365d", site+"/overview"+year)
	// The cards of the analytics page over its 7, 30 and 90 day ranges, and one dimension that only the API reads.
	for _, days := range []int{7, 30, 90} {
		since := fmt.Sprintf("?from=%d", nowMS/1000-int64(days)*86_400)
		for _, dimension := range []string{"path", "referrer", "country", "browser", "os", "device"} {
			fixed(fmt.Sprintf("breakdown/%s %dd", dimension, days), site+"/breakdown/"+dimension+since)
		}
	}
	fixed("breakdown/screen 90d", site+"/breakdown/screen?from="+fmt.Sprint(nowMS/1000-90*86_400))
	fixed("sites/{id}/realtime", site+"/realtime")
	fixed("sites/{id}/vitals", site+"/vitals"+year)
	fixed("sites/{id}/events", site+"/events"+year)
	fixed("events/{name}/properties", site+"/events/purchase/properties"+year)
	fixed("sites/{id}/visitors", site+"/visitors"+year)
	walk("visitors/{id}", site+"/visitors/%s"+year, g.ids(editor.Get(site+"/visitors"+year), "rows", "id"))

	// Telemetry, over the whole window the records were spread on.
	window := fmt.Sprintf("project=%s&from=%d&to=%d", project, nowMS-spreadMS-60_000, time.Now().UnixMilli()+60_000)
	logs := editor.Get("/api/logs?" + window)
	logIDs := g.ids(logs, "items", "id")
	traces := editor.Get("/api/traces?" + window)
	traceIDs := g.ids(traces, "items", "traceId")
	g.verify["logs_page"], g.verify["traces_page"] = len(logIDs), len(traceIDs)
	g.verify["log_facets"] = editor.Get("/api/logs/facets?" + window).Expect(200).At("levels")
	fixed("telemetry-sources", "/api/telemetry-sources?project="+project)
	fixed("logs", "/api/logs?"+window)
	fixed("logs 15m", "/api/logs?project="+project)
	fixed("logs level:error", "/api/logs?"+window+"&q=level%3Aerror")
	fixed("logs service:api", "/api/logs?"+window+"&q=service%3Aapi")
	fixed("logs text", "/api/logs?"+window+"&q=timeout")
	fixed("logs attribute", "/api/logs?"+window+"&q=http.route%3A%2Forders")
	fixed("logs -level:debug text", "/api/logs?"+window+"&q=-level%3Adebug+retry")
	fixed("logs/facets", "/api/logs/facets?"+window)
	fixed("logs/facets q", "/api/logs/facets?"+window+"&q=timeout")
	walk("logs/{id}", "/api/logs/%s", logIDs)
	fixed("traces", "/api/traces?"+window)
	fixed("traces status:error", "/api/traces?"+window+"&q=status%3Aerror")
	fixed("traces duration", "/api/traces?"+window+"&q=duration%3A%3E500ms")
	fixed("traces attribute", "/api/traces?"+window+"&q=http.route%3A%2Forders")
	fixed("traces text", "/api/traces?"+window+"&q=orders")
	fixed("traces service:checkout", "/api/traces?"+window+"&q=service%3Acheckout")
	walk("traces/{id}", "/api/traces/%s", traceIDs)
	fixed("services", "/api/services?"+window)
	for _, service := range []string{"api", "checkout"} {
		fixed("services/"+service, "/api/services/"+service+"?source="+sourceID+"&"+window)
	}

	fixed("dashboard", "/api/dashboard")
	fixed("dashboard project", "/api/dashboard?project="+project)
	fixed("projects", "/api/projects")

	g.run.run(phase{
		name: "reads", n: each * len(list),
		build: func(i int, _ *mrand.Rand) request {
			r := list[i%len(list)]
			return request{label: r.label, method: "GET", path: r.path(i), header: header}
		},
	})
}

// dbBytes is the size of the database: the SQLite file with its WAL, or the Postgres database.
func (g *rig) dbBytes() int64 {
	if g.s.Postgres() {
		var n int64
		// hook: sql no route reports the size of the database
		if err := g.s.DB().QueryRow("SELECT pg_database_size(current_database())").Scan(&n); err != nil {
			g.t.Logf("database size: %v", err)
		}
		return n
	}
	var total int64
	for _, suffix := range []string{"", "-wal"} {
		if info, err := os.Stat(g.s.DBPath + suffix); err == nil {
			total += info.Size()
		}
	}
	return total
}
