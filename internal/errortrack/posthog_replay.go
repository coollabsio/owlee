package errortrack

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/quota"
)

// posthog-js records sessions with rrweb and sends them to `/s/` as `$snapshot`
// events. A site that names an error app hands them here through
// app.Hooks.PosthogRecording, and the app's replay rules apply as to a Sentry
// replay-only envelope. The replay id is the `$session_id` without dashes, so
// a `$exception` event of the session links to it, and each request is the
// next segment.

// posthogRecording stores the `$snapshot` events of one request in the app
// appID. A refusal is an app error, and nothing is stored after it.
func (h *handlers) posthogRecording(r *http.Request, appID string, snapshots []map[string]any) error {
	ctx, intake := r.Context(), h.a.ErrorIntake
	target, err := appByID(ctx, h.a.DB, appID)
	if app.Is(err, app.KindNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if h.admitOrigin(r, target) != nil {
		return app.Forbidden("Origin is not allowed for this app.")
	}
	if bucket := h.a.Limits.ReplayApp.Check("replay-app:" + target.ID); !bucket.Allowed {
		intake.Dropped(target.ID, app.DropSourceRateLimit)
		return app.Limited(bucket.RetryAfterSecs)
	}
	if !target.ReplaysEnabled {
		intake.Dropped(target.ID, app.DropReplaysDisabled)
		return nil
	}
	segments, err := posthogSegments(r, snapshots, h.a.Config.Ingest.ReplayMaxSegmentBytes)
	if err != nil {
		intake.Dropped(target.ID, app.DropMalformed)
		slog.Warn("dropped malformed posthog recording", "error", err)
		return app.BadRequest(err.Error())
	}
	caps := replayCaps{hourlyLimit: target.ReplayHourlyLimit, dailyBytes: target.ReplayDailyBytes}
	for _, segment := range segments {
		if replayFiltered(target, segment) {
			intake.Dropped(target.ID, app.DropFiltered)
			continue
		}
		stored, err := storeSegment(ctx, h.a.DB, h.a.Config.AppKey, target.ID, caps, segment, time.Now().UnixMilli())
		switch {
		case err != nil:
			intake.Dropped(target.ID, app.DropStorageFailed)
			return err
		case stored == segmentHourlyLimit:
			intake.Dropped(target.ID, app.DropReplayHourlyLimit)
			return app.Limited(quota.SecsUntilNextHour())
		case stored == segmentDailyBytes:
			intake.Dropped(target.ID, app.DropReplayQuota)
			return app.Limited(quota.SecsUntilUTCMidnight())
		}
	}
	return nil
}

// posthogSegments makes one segment of each session in the request, in the
// order the sessions first appear. posthog-js sends one session and window
// per request. maxInflated bounds each segment's JSON, and the packed fields
// inflate within it.
func posthogSegments(r *http.Request, snapshots []map[string]any, maxInflated int) ([]*replaySegment, error) {
	var segments []*replaySegment
	bySession := map[string]*replaySegment{}
	events := map[*replaySegment][]any{}
	budget := map[*replaySegment]int{}
	for _, snapshot := range snapshots {
		props, _ := snapshot["properties"].(map[string]any)
		session, _ := props["$session_id"].(string)
		replayID, ok := posthogReplayID(session)
		if !ok {
			return nil, replayError("$session_id is not a UUID")
		}
		data, ok := props["$snapshot_data"].([]any)
		if !ok {
			return nil, replayError("$snapshot_data is not an array")
		}
		segment := bySession[replayID]
		if segment == nil {
			segment = &replaySegment{replayID: replayID, segmentID: nextSegment, replayType: "session", urls: []string{}}
			// What the filters and the user hash read, as in a Sentry `replay_event`.
			event := map[string]any{}
			distinctID := stringField(snapshot, "distinct_id")
			if distinctID == nil {
				distinctID = stringField(props, "distinct_id")
			}
			if distinctID != nil {
				event["user"] = map[string]any{"id": *distinctID}
			}
			request := map[string]any{}
			if agent := r.Header.Get("User-Agent"); agent != "" {
				segment.userAgent = &agent
				request["headers"] = map[string]any{"User-Agent": agent}
			}
			// The page's host, for a segment without a page URL.
			if host := stringField(props, "$snapshot_host"); host != nil {
				request["url"] = "https://" + *host + "/"
			}
			event["request"] = request
			segment.event = event
			bySession[replayID], budget[segment] = segment, maxInflated
			segments = append(segments, segment)
		}
		for _, item := range data {
			event, ok := item.(map[string]any)
			if !ok {
				return nil, replayError("a snapshot is not an object")
			}
			left, err := unpackRRWeb(event, budget[segment])
			if err != nil {
				return nil, err
			}
			budget[segment] = left
			addRRWebFacts(segment, event)
			events[segment] = append(events[segment], event)
		}
	}
	for _, segment := range segments {
		if len(segment.urls) > 0 {
			segment.event.(map[string]any)["request"].(map[string]any)["url"] = segment.urls[0]
		}
		data, err := app.MarshalJSON(events[segment])
		if err != nil {
			return nil, replayError("a snapshot is not valid JSON")
		}
		// The same checks as a Sentry recording: size and depth.
		if err := scanArray(bytes.NewReader(data), maxInflated); err != nil {
			return nil, err
		}
		var packed bytes.Buffer
		writer := zlib.NewWriter(&packed)
		writer.Write(data)
		writer.Close()
		segment.encoding, segment.data = encodingDeflate, packed.Bytes()
	}
	return segments, nil
}

// posthogReplayID is a posthog-js `$session_id`, a UUID, as a replay id: 32
// lowercase hex characters.
func posthogReplayID(session string) (string, bool) {
	parsed, err := uuid.Parse(session)
	if err != nil || len(session) != 36 {
		return "", false
	}
	id := strings.ReplaceAll(parsed.String(), "-", "")
	return id, isReplayID(id)
}

// addRRWebFacts reads the times and the page URLs of a segment from its rrweb
// events: Meta events (type 4), and the `$pageview` and `$url_changed`
// custom events of posthog-js.
func addRRWebFacts(segment *replaySegment, event map[string]any) {
	if stamp, ok := asU64(event["timestamp"]); ok && stamp < 1e14 {
		ms := int64(stamp)
		if segment.startMs == nil || ms < *segment.startMs {
			segment.startMs = &ms
		}
		if segment.timestampMs == nil || ms > *segment.timestampMs {
			segment.timestampMs = &ms
		}
	}
	kind, _ := asU64(event["type"])
	var href *string
	switch {
	case kind == rrwebMeta:
		href = trimmedText(get(event["data"], "href"))
	case kind == rrwebCustom:
		if tag, _ := getString(event["data"], "tag"); tag == "$pageview" || tag == "$url_changed" {
			href = trimmedText(get(get(event["data"], "payload"), "href"))
		}
	}
	if href != nil && len(segment.urls) < maxURLs {
		segment.urls = append(segment.urls, *href)
	}
}

const (
	rrwebFullSnapshot = 2
	rrwebIncremental  = 3
	rrwebMeta         = 4
	rrwebCustom       = 5
)

// unpackRRWeb undoes posthog-js's event compression `cv: "2024-10"` in place:
// the data of a full snapshot, and the lists of a mutation or a style sheet
// change, are gzip JSON as a latin1 string. Each packed field inflates within
// left bytes. It returns the bytes left.
func unpackRRWeb(event map[string]any, left int) (int, error) {
	version, packed := event["cv"]
	if !packed {
		return left, nil
	}
	if version != "2024-10" {
		return 0, replayError("unknown snapshot compression")
	}
	delete(event, "cv")
	kind, _ := asU64(event["type"])
	unpack := func(object map[string]any, key string) error {
		text, ok := object[key].(string)
		if !ok {
			return nil
		}
		value, err := inflateLatin1(text, left)
		if err != nil {
			return err
		}
		left -= len(value)
		object[key] = value
		return nil
	}
	switch kind {
	case rrwebFullSnapshot:
		if err := unpack(event, "data"); err != nil {
			return 0, err
		}
	case rrwebIncremental:
		data, _ := event["data"].(map[string]any)
		for _, key := range []string{"texts", "attributes", "removes", "adds"} {
			if err := unpack(data, key); err != nil {
				return 0, err
			}
		}
	}
	return left, nil
}

// inflateLatin1 reads gzip bytes that posthog-js wrote as one character per
// byte, and returns the JSON inside, at most max bytes.
func inflateLatin1(text string, max int) (json.RawMessage, error) {
	compressed := make([]byte, 0, len(text))
	for _, char := range text {
		if char > 0xff {
			return nil, replayError("a packed snapshot is not latin1")
		}
		compressed = append(compressed, byte(char))
	}
	reader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, replayError("a packed snapshot is not gzip")
	}
	reader.Multistream(false)
	inflated, err := io.ReadAll(io.LimitReader(reader, int64(max)+1))
	if len(inflated) > max {
		return nil, replayError("recording exceeds the size limit")
	}
	if err != nil || !json.Valid(inflated) {
		return nil, replayError("a packed snapshot is not gzip JSON")
	}
	return inflated, nil
}
