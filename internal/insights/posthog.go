package insights

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/strictjson"
	"github.com/coollabsio/owlee/internal/telemetry"
)

// A PostHog-compatible capture intake, so PostHog's SDKs for browsers, mobile
// apps and servers can send analytics. The project token is the site's public
// id. Events then pass the same checks as `POST /api/receive`.
//
// Only page views, screens, web vitals and custom events are kept. Identity
// stays cookieless: `distinct_id` is ignored and the visitor hash comes from
// the address and user agent, as for the tracker. (insights::posthog)
//
// A `$exception` event goes to the error app the site names, through
// app.Hooks.PosthogException, and nothing of it lands in analytics. So do the
// session recordings of posthog-js, through app.Hooks.PosthogRecording.

const (
	// posthogMaxBody is before and after gzip. A batch of 100 browser events is about 300 KiB.
	posthogMaxBody = 1024 * 1024
	// posthogMaxEvents: PostHog's server and mobile SDKs send at most 100 events in one batch.
	posthogMaxEvents = 100
	// posthogFuture is PostHog's FUTURE_EVENT_HOURS_CUTOFF_MILLIS: a later event time becomes the receive time.
	posthogFuture = 23 * time.Hour
	// posthogLateDays: an event time older than this, or than the analytics retention, becomes the receive time.
	posthogLateDays = 7
)

// registerPosthog mounts the intake at /api/posthog, the host to give a PostHog SDK.
func registerPosthog(r *app.Routes, s *service) {
	for _, path := range []string{"/e", "/i/v0/e", "/batch", "/capture", "/i/v1/analytics/events"} {
		for _, path := range []string{path, path + "/"} {
			r.Ingest("POST /posthog"+path, s.capture)
			r.Ingest("OPTIONS /posthog"+path, preflight)
		}
	}
	for _, path := range []string{"/posthog/flags", "/posthog/flags/"} {
		r.Ingest("POST "+path, s.flags)
		r.Ingest("GET "+path, s.flags)
		r.Ingest("OPTIONS "+path, preflight)
	}
	for _, path := range []string{"/posthog/flags/definitions", "/posthog/api/feature_flag/local_evaluation"} {
		r.Open("GET "+path, s.flagDefinitions)
		r.Open("GET "+path+"/", s.flagDefinitions)
	}
	// Convex checks a stream's token at the host's root, as it drops the
	// host's path, so /decide answers there too.
	for _, path := range []string{"/decide", "/decide/"} {
		r.Ingest("POST /posthog"+path, s.decide)
		r.Root("POST "+path, s.decide)
	}
	for _, path := range []string{"/posthog/s", "/posthog/s/"} {
		r.Ingest("POST "+path, s.recordings)
		r.Ingest("OPTIONS "+path, preflight)
	}
	r.Ingest("GET /posthog/array/{token}/config", s.remoteConfig)
	r.Ingest("OPTIONS /posthog/array/{token}/config", preflight)
	r.Ingest("GET /posthog/static/{path...}", posthogStatic)
	for _, path := range []string{"/posthog/i/v1/logs", "/posthog/i/v1/logs/"} {
		r.Ingest("POST "+path, s.logs)
		r.Ingest("OPTIONS "+path, logsPreflight)
	}
}

// logs takes the OTLP logs that PostHog's SDKs send, with the site's public id
// as a Bearer token or `?token=`, and stores them in the telemetry source the
// site names. The source's limits, quota and answers apply as at
// `/otlp/v1/logs`. A site that names no source answers as an unknown token.
func (s *service) logs(w http.ResponseWriter, r *http.Request) error {
	withLogsCORS(w)
	telemetry.IntakeLogs(s.a, w, r, func(ctx context.Context) (string, error) {
		token, ok := app.BearerToken(r.Header)
		if !ok {
			token = r.URL.Query().Get("token")
		}
		if token == "" {
			return "", nil
		}
		var sourceID sql.NullString
		err := s.a.DB.QueryRowContext(ctx, "SELECT posthog_log_source_id FROM insight_sites WHERE public_id = $1", token).Scan(&sourceID)
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return sourceID.String, err
	})
	return nil
}

// withLogsCORS: posthog-js sends its logs with the token in Authorization.
func withLogsCORS(w http.ResponseWriter) {
	withCORS(w)
	w.Header().Set("Access-Control-Allow-Headers", "authorization, content-type, content-encoding")
}

func logsPreflight(w http.ResponseWriter, _ *http.Request) error {
	withLogsCORS(w)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// remoteConfig is the config that PostHog's SDKs fetch at start-up. Without it
// posthog-js stops gzipping its batches. It describes what the intake keeps:
// feature flags when the site has an active one, no autocapture, surveys or heatmaps, uncaught errors only
// when the site names an error app, and recordings only when that app stores
// replays. posthog-js keeps its masking defaults, as the answer names none.
// `autocapture_opt_out` must never be false, as false turns autocapture on.
func (s *service) remoteConfig(w http.ResponseWriter, r *http.Request) error {
	withCORS(w)
	site, err := s.findIntakeSite(r.Context(), r.PathValue("token"))
	if err != nil {
		return err
	}
	if site == nil {
		return app.NotFound()
	}
	hasFlags, err := hasActiveFlag(r.Context(), s.a.DB, site.id)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "public, max-age=300")
	config := obj{
		"supportedCompression":  []string{"gzip", "gzip-js"},
		"hasFeatureFlags":       hasFlags,
		"autocapture_opt_out":   true,
		"capturePerformance":    false,
		"sessionRecording":      false,
		"surveys":               false,
		"heatmaps":              false,
		"captureDeadClicks":     false,
		"autocaptureExceptions": false,
	}
	// posthog-js reads the first, the mobile SDKs the second.
	if site.posthogErrorAppID != nil {
		config["autocaptureExceptions"] = true
		config["errorTracking"] = obj{"autocaptureExceptions": true, "suppressionRules": []any{}}
		// Relative to the api_host. No sample rate, minimum duration or network capture.
		if site.posthogReplays {
			config["sessionRecording"] = obj{"endpoint": "/s/", "consoleLogRecordingEnabled": true}
		}
	}
	app.WriteJSON(w, http.StatusOK, config)
	return nil
}

// noFlags is the answer of /decide, which only checks the token.
var noFlags = obj{
	"flags":                     obj{},
	"featureFlags":              obj{},
	"featureFlagPayloads":       obj{},
	"errorsWhileComputingFlags": false,
}

// decide is the legacy flags route, which Convex calls once to check the
// token of a new PostHog log stream. Unlike /flags, it answers 401 for a
// missing or unknown token, so a wrong token fails when the stream is made.
func (s *service) decide(w http.ResponseWriter, r *http.Request) error {
	client := app.ClientOf(s.a.Config, r)
	if decision := s.a.Limits.AnalyticsIP.Check("analytics-ip:" + client.LimitKey); !decision.Allowed {
		return app.Limited(decision.RetryAfterSecs)
	}
	raw, refused, err := readIngestBody(w, r, posthogMaxBody)
	if refused {
		return err
	}
	body, _ := parsePosthogBody(raw)
	object, _ := body.(map[string]any)
	token := tokenIn(object)
	if token == nil {
		return app.Unauthorized()
	}
	site, err := s.findIntakeSite(r.Context(), *token)
	if err != nil {
		return err
	}
	if site == nil {
		return app.Unauthorized()
	}
	app.WriteJSON(w, http.StatusOK, noFlags)
	return nil
}

func (s *service) capture(w http.ResponseWriter, r *http.Request) error {
	withCORS(w)
	client := app.ClientOf(s.a.Config, r)
	if decision := s.a.Limits.AnalyticsIP.Check("analytics-ip:" + client.LimitKey); !decision.Allowed {
		return app.Limited(decision.RetryAfterSecs)
	}
	raw, refused, err := readIngestBody(w, r, posthogMaxBody)
	if refused {
		return err
	}
	body, ok := parsePosthogBody(raw)
	if !ok {
		return invalidBody()
	}
	if err := s.storeBatch(r, client, body); err != nil {
		return err
	}
	// `status` answers the legacy routes and `results` the v1 route. An event
	// that v1 does not list counts as delivered.
	app.WriteJSON(w, http.StatusOK, obj{"status": 1, "results": obj{}})
	return nil
}

// recordings takes the session recordings that posthog-js sends to `/s/`:
// gzip JSON, one request per session and window, of `$snapshot` events. They
// pass the site's origin and domain checks, then go to the error app the site
// names, whose replay rules apply. Without a link they are dropped with 200,
// which posthog-js does not retry. Nothing lands in analytics.
func (s *service) recordings(w http.ResponseWriter, r *http.Request) error {
	withCORS(w)
	client := app.ClientOf(s.a.Config, r)
	// The bucket of Sentry envelopes with replay items alone.
	if decision := s.a.Limits.ReplayIP.Check("replay-ip:" + client.LimitKey); !decision.Allowed {
		return app.Limited(decision.RetryAfterSecs)
	}
	raw, refused, err := readIngestBody(w, r, s.a.Config.Ingest.ReplayMaxBodyBytes)
	if refused {
		return err
	}
	body, ok := parsePosthogBody(raw)
	if !ok {
		return invalidBody()
	}
	var bearer *string
	if token, ok := app.BearerToken(r.Header); ok {
		bearer = &token
	}
	token, events := unpackPosthog(body, bearer)
	if token == nil {
		return app.Field("api_key", "Project token is missing.")
	}
	site, err := s.findIntakeSite(r.Context(), *token)
	if err != nil {
		return err
	}
	if site == nil {
		return app.Field("api_key", "Unknown project token.")
	}
	if err := s.admit(r.Context(), site, r.Header); err != nil {
		return err
	}
	if site.posthogErrorAppID != nil && s.a.Hooks.PosthogRecording != nil {
		var snapshots []map[string]any
		for _, event := range events[:min(len(events), posthogMaxEvents)] {
			object, _ := event.(map[string]any)
			if other := eventToken(event); object["event"] == "$snapshot" && (other == nil || *other == *token) {
				snapshots = append(snapshots, object)
			}
		}
		if len(snapshots) > 0 {
			if err := s.a.Hooks.PosthogRecording(r, *site.posthogErrorAppID, snapshots); err != nil {
				return err
			}
		}
	}
	app.WriteJSON(w, http.StatusOK, obj{"status": 1})
	return nil
}

// storeBatch stores what it can. It fails only when it stored nothing, so an
// SDK that retries the batch does not count an event twice. A
// `$feature_flag_called` event only counts a call of its flag, and passes the
// same bucket, bot and quota checks as an event. A `$exception`
// event goes to the site's error app, if it names one: an event the app
// refuses is neither stored nor a failure, and the SDK gets 200.
func (s *service) storeBatch(r *http.Request, client app.Client, body any) error {
	ctx, headers := r.Context(), r.Header
	var bearer *string
	if token, ok := app.BearerToken(headers); ok {
		bearer = &token
	}
	token, events := unpackPosthog(body, bearer)
	if token == nil {
		return app.Field("api_key", "Project token is missing.")
	}
	site, err := s.findIntakeSite(ctx, *token)
	if err != nil {
		return err
	}
	if site == nil {
		return app.Field("api_key", "Unknown project token.")
	}
	if err := s.admit(ctx, site, headers); err != nil {
		return err
	}
	now := time.Now()
	sent := sentAt(headers, body)
	oldest := now.AddDate(0, 0, -int(min(posthogLateDays, s.a.Config.Ingest.AnalyticsRetentionDays)))
	for range len(events) - min(len(events), posthogMaxEvents) {
		s.a.AnalyticsIntake.Dropped(site.id, app.DropMalformed)
	}
	// The error of the first event that failed, by its place in the batch.
	var firstErr error
	firstAt := 0
	fail := func(at int, err error) {
		if firstErr == nil || at < firstAt {
			firstErr, firstAt = err, at
		}
	}
	stored := false
	// The hooks open write transactions of their own, so they and prepare run
	// before the one transaction that writes the analytics events.
	var prepared []incoming
	var places []int
	// The site's flags by key, loaded at the first `$feature_flag_called`.
	var flags map[string]flag
	var calls []flagCall
	var callPlaces []int
	for at, event := range events[:min(len(events), posthogMaxEvents)] {
		if other := eventToken(event); other != nil && *other != *token {
			continue
		}
		eventAt := eventTime(event, sent, now, oldest)
		if object, _ := event.(map[string]any); object["event"] == "$feature_flag_called" {
			if flags == nil {
				if flags, err = flagsByKey(ctx, s.a.DB, site.id); err != nil {
					fail(at, err)
					continue
				}
			}
			call, ok := parseFlagCall(flags, object, eventAt)
			if !ok {
				stored = true
				continue
			}
			if keep, err := s.keep(site, headers); !keep {
				if err != nil {
					fail(at, err)
				} else {
					stored = true
				}
				continue
			}
			calls = append(calls, call)
			callPlaces = append(callPlaces, at)
			continue
		}
		if object, _ := event.(map[string]any); object["event"] == "$exception" && site.posthogErrorAppID != nil &&
			s.a.Hooks.PosthogException != nil {
			saved, err := s.a.Hooks.PosthogException(r, *site.posthogErrorAppID, object, eventAt)
			if err != nil {
				fail(at, err)
			}
			stored = stored || saved
			continue
		}
		payload, sdk, ok := mapPosthogEvent(*token, event)
		if !ok {
			continue
		}
		row, err := s.prepare(ctx, site, headers, client, payload, sdk, eventAt)
		switch {
		case err != nil:
			fail(at, err)
		case row == nil:
			stored = true
		default:
			prepared = append(prepared, *row)
			places = append(places, at)
		}
	}
	if len(prepared) > 0 {
		for index, err := range s.storeEvents(ctx, site, prepared) {
			if err != nil {
				fail(places[index], err)
			} else {
				stored = true
			}
		}
	}
	if len(calls) > 0 {
		results, err := recordFlagCalls(ctx, s.a.DB, site, calls)
		for index, err := range s.outcomes(site, len(calls), results, err) {
			if err != nil {
				fail(callPlaces[index], err)
			} else {
				stored = true
			}
		}
	}
	if firstErr != nil && !stored {
		return firstErr
	}
	return nil
}

// sentAt is when the SDK sent the request, by the device's clock: the v1
// `PostHog-Request-Timestamp` header or `created_at`, or the legacy batch's
// `sent_at`. posthog-js sets `sent_at` again on each retry.
func sentAt(headers http.Header, body any) *time.Time {
	object, _ := body.(map[string]any)
	values := []any{nil, object["created_at"], object["sent_at"]}
	if header := HeaderText(headers, "PostHog-Request-Timestamp"); header != nil {
		values[0] = *header
	}
	for _, value := range values {
		if at, ok := parseTime(value); ok {
			return &at
		}
	}
	return nil
}

// eventTime is when an event happened, in unix seconds, as PostHog's capture
// computes it: the event's `timestamp` moved by the device's clock skew
// (sent - now), or now minus `offset` milliseconds. Without a timestamp it is
// now. A time more than 23 hours ahead or before oldest is now too, so a wrong
// device clock cannot put an event in a day that is gone or still to come.
func eventTime(event any, sent *time.Time, now, oldest time.Time) int64 {
	object, _ := event.(map[string]any)
	at := now
	if stamp, ok := parseTime(object["timestamp"]); ok {
		at = stamp
		options, _ := object["options"].(map[string]any)
		if sent != nil && options["disable_skew_correction"] != true {
			at = stamp.Add(now.Sub(*sent))
		}
	}
	if offset, ok := object["offset"].(json.Number); ok {
		// A time.Duration holds about 292 years, and more is older than oldest anyway.
		if ms, err := offset.Int64(); err == nil && ms > -1e12 && ms < 1e12 {
			at = now.Add(-time.Duration(ms) * time.Millisecond)
		}
	}
	if at.Sub(now) > posthogFuture || at.Before(oldest) {
		at = now
	}
	return at.Unix()
}

// parseTime reads an RFC 3339 time, as the SDKs send.
func parseTime(value any) (time.Time, bool) {
	text, ok := value.(string)
	if !ok {
		return time.Time{}, false
	}
	at, err := time.Parse(time.RFC3339, strings.TrimSpace(text))
	return at, err == nil
}

// parseJSON reads a body as one strict JSON value.
func parseJSON(raw []byte) (any, bool) {
	if _, err := strictjson.Parse(raw); err != nil {
		return nil, false
	}
	value, err := decodeValue(raw)
	return value, err == nil
}

// parsePosthogBody reads plain or gzip JSON, or the base64 that posthog-js
// sends from `sendBeacon` or as the `data` field of a form. app.ReadIngestBody has
// already undone gzip.
func parsePosthogBody(raw []byte) (any, bool) {
	if value, ok := parseJSON(raw); ok {
		return value, true
	}
	if !utf8.Valid(raw) {
		return nil, false
	}
	text := strings.TrimSpace(string(raw))
	encoded := text
	for _, pair := range strings.Split(text, "&") {
		if data, ok := strings.CutPrefix(pair, "data="); ok {
			decoded := percentDecodeBytes(data)
			if !utf8.Valid(decoded) {
				return nil, false
			}
			encoded = string(decoded)
			break
		}
	}
	encoded = strings.TrimSpace(encoded)
	// Go's decoder skips line breaks, which must be refused.
	if strings.ContainsAny(encoded, "\r\n") {
		return nil, false
	}
	decoded, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil {
		return nil, false
	}
	return parseJSON(decoded)
}

// percentDecodeBytes decodes each `%XX` and keeps any other `%` as it is.
// `+` stays `+`.
func percentDecodeBytes(text string) []byte {
	out := make([]byte, 0, len(text))
	for i := 0; i < len(text); i++ {
		if text[i] == '%' && i+2 < len(text) && isHex(text[i+1]) && isHex(text[i+2]) {
			out = append(out, hexValue(text[i+1])<<4|hexValue(text[i+2]))
			i += 2
			continue
		}
		out = append(out, text[i])
	}
	return out
}

// unpackPosthog is the request's project token and its events. The token
// comes from the Authorization header (v1), the body's `api_key`, or the first
// event.
func unpackPosthog(body any, bearer *string) (*string, []any) {
	var top *string
	var events []any
	switch body := body.(type) {
	case []any:
		events = body
	case map[string]any:
		top = tokenIn(body)
		batch, isBatch := body["batch"].([]any)
		delete(body, "batch")
		if isBatch {
			events = batch
		} else {
			events = []any{body}
		}
	}
	switch {
	case bearer != nil:
		return bearer, events
	case top != nil:
		return top, events
	case len(events) > 0:
		return eventToken(events[0]), events
	}
	return nil, events
}

// tokenIn is the first of `api_key` and `token` that is a string, unless it is empty.
func tokenIn(object map[string]any) *string {
	for _, key := range []string{"api_key", "token"} {
		if token, ok := object[key].(string); ok {
			if token == "" {
				return nil
			}
			return &token
		}
	}
	return nil
}

// eventToken: posthog-js puts the token in `properties.token`.
func eventToken(event any) *string {
	object, ok := event.(map[string]any)
	if !ok {
		return nil
	}
	if token := tokenIn(object); token != nil {
		return token
	}
	properties, ok := object["properties"].(map[string]any)
	if !ok {
		return nil
	}
	return tokenIn(properties)
}

// propText is a string property, trimmed, unless it is empty.
func propText(props map[string]any, key string) *string {
	value, ok := props[key].(string)
	if !ok {
		return nil
	}
	return nonEmpty(strings.TrimSpace(value))
}

// propFloat is a number property as a float64.
func propFloat(props map[string]any, key string) *float64 {
	number, ok := props[key].(json.Number)
	if !ok {
		return nil
	}
	_, value, err := jsonNumber(string(number))
	if err != nil {
		return nil
	}
	return &value
}

// mapPosthogEvent maps one PostHog event to a tracker event. It reports false
// for an event that Owlee does not keep, such as `$autocapture`, `$set` or
// `$identify`.
func mapPosthogEvent(token string, event any) (eventPayload, sdkPlatform, bool) {
	object, _ := event.(map[string]any)
	name, ok := object["event"].(string)
	if !ok {
		return eventPayload{}, sdkPlatform{}, false
	}
	props, _ := object["properties"].(map[string]any)
	currentURL := propText(props, "$current_url")
	var screen *string
	if name := propText(props, "$screen_name"); name != nil {
		path := screenPath(*name)
		screen = &path
	}
	payload := eventPayload{
		site:     token,
		url:      currentURL,
		title:    propText(props, "title"),
		screen:   screenSize(props),
		language: propText(props, "$browser_language"),
		uuid:     eventUUID(object),
	}
	if currentURL != nil {
		if host, ok := hostOf(*currentURL); ok {
			payload.hostname = &host
		}
	} else {
		payload.url = screen
	}
	// posthog-js sends `$direct` for no referrer.
	if referrer := propText(props, "$referrer"); referrer != nil && !strings.HasPrefix(*referrer, "$") {
		payload.referrer = referrer
	}
	if payload.language == nil {
		payload.language = propText(props, "$locale")
	}
	switch {
	case name == "$pageview":
		payload.kind = "pageview"
	case name == "$screen":
		if screen == nil {
			return eventPayload{}, sdkPlatform{}, false
		}
		payload.kind, payload.url, payload.hostname = "pageview", screen, nil
	case name == "$web_vitals":
		vital := func(metric string) *float64 { return propFloat(props, "$web_vitals_"+metric+"_value") }
		measured := vitals{LCP: vital("LCP"), INP: vital("INP"), CLS: vital("CLS"), FCP: vital("FCP")}
		if measured.LCP == nil && measured.INP == nil && measured.CLS == nil && measured.FCP == nil {
			return eventPayload{}, sdkPlatform{}, false
		}
		payload.kind, payload.vitals = "performance", &measured
	// The mobile SDKs send these on every app open and close; as custom events they would end every bounce.
	case strings.HasPrefix(name, "$"), name == "Application Opened", name == "Application Backgrounded":
		return eventPayload{}, sdkPlatform{}, false
	default:
		kind, ok := posthogEventType(name)
		if !ok {
			return eventPayload{}, sdkPlatform{}, false
		}
		payload.kind = kind
		data := map[string]any{}
		for key, value := range props {
			if !strings.HasPrefix(key, "$") && key != "token" && key != "distinct_id" {
				data[key] = value
			}
		}
		if len(data) > 0 {
			payload.data = data
		}
	}
	return payload, platformOf(props), true
}

// eventUUID is the event's `uuid`, which an SDK keeps when it resends a
// batch. A value that is not a UUID is ignored.
func eventUUID(event map[string]any) *string {
	text, _ := event["uuid"].(string)
	parsed, err := uuid.Parse(text)
	if err != nil {
		return nil
	}
	canonical := parsed.String()
	return &canonical
}

// screenPath is a screen name as a path, so an app's screens show up under Pages.
func screenPath(name string) string {
	name = strings.NewReplacer("%", "%25", "?", "%3F", "#", "%23").Replace(name)
	if strings.HasPrefix(name, "/") {
		return name
	}
	return "/" + name
}

func screenSize(props map[string]any) *string {
	side := func(key string) (int64, bool) {
		value := propFloat(props, key)
		if value == nil || math.IsNaN(*value) || math.IsInf(*value, 0) || *value <= 0 || *value >= 100_000 {
			return 0, false
		}
		return int64(math.Round(*value)), true
	}
	width, ok := side("$screen_width")
	if !ok {
		return nil
	}
	height, ok := side("$screen_height")
	if !ok {
		return nil
	}
	size := fmt.Sprintf("%dx%d", width, height)
	return &size
}

// posthogEventType: a tracker event type is `[A-Za-z0-9_-]`, and PostHog
// names often have spaces.
func posthogEventType(name string) (string, bool) {
	var kind strings.Builder
	count := 0
	for _, c := range strings.TrimSpace(name) {
		if count == 64 {
			break
		}
		count++
		if isASCIIAlphanumeric(c) || c == '_' || c == '-' {
			kind.WriteRune(c)
		} else {
			kind.WriteByte('_')
		}
	}
	return kind.String(), kind.Len() > 0
}

// platformOf: mobile and server SDKs report the device, as their user agent
// does not describe it. posthog-js (`$lib` is `web`) keeps the user agent, as
// the tracker does, so both name an OS the same way.
//
// A native SDK's user agent is its own name and version, the same on every
// device, so the visitor hash takes the device properties in its place.
// Server SDKs send none of them and keep the user agent.
func platformOf(props map[string]any) sdkPlatform {
	if lib, _ := props["$lib"].(string); lib == "web" {
		return sdkPlatform{}
	}
	text := func(key string) *string {
		value := propText(props, key)
		if value == nil {
			return nil
		}
		clipped := clip(*value, 30)
		return &clipped
	}
	os := text("$os_name")
	if os == nil {
		os = text("$os")
	}
	platform := sdkPlatform{os: os, device: text("$device_type")}
	var parts []string
	for _, key := range []string{"$device_manufacturer", "$device_model", "$os_name", "$os_version", "$locale", "$timezone"} {
		value := propText(props, key)
		if value != nil {
			parts = append(parts, key+"="+*value)
		}
	}
	if screen := screenSize(props); screen != nil {
		parts = append(parts, "$screen="+*screen)
	}
	if len(parts) > 0 {
		description := strings.Join(parts, "\n")
		platform.description = &description
	}
	return platform
}
