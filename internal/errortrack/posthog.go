package errortrack

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/google/uuid"

	"github.com/coollabsio/owlee/internal/app"
)

// PostHog's SDKs report errors as `$exception` events on their analytics
// routes. A site that names an error app hands them here through
// app.Hooks.PosthogException. Each becomes a Sentry event and then passes the
// app's allowed domains, bucket, inbound filters, caps and sampling, as an
// event on the envelope route does.

// posthogException stores one `$exception` event in the app appID. A refusal
// reports false without an error, so it does not fail the rest of the batch.
func (h *handlers) posthogException(r *http.Request, appID string, event map[string]any, at int64) (bool, error) {
	target, err := appByID(r.Context(), h.a.DB, appID)
	if app.Is(err, app.KindNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if h.admitOrigin(r, target) != nil || h.admitApp(r, target) != nil {
		return false, nil
	}
	// Printed and parsed again, so the event is the decoded value an envelope
	// item gives, under the same size cap.
	data := marshalValue(posthogToSentry(r, event, at))
	payload, err := decodeValue([]byte(data))
	if err != nil || len(data) > h.a.Config.Ingest.ErrorMaxBodyBytes {
		h.a.ErrorIntake.Dropped(target.ID, app.DropMalformed)
		return false, nil
	}
	accepted, err := h.acceptEvent(r, target, normalizeEvent(payload))
	if err != nil {
		h.a.ErrorIntake.Dropped(target.ID, app.DropStorageFailed)
		slog.Error("failed to store posthog exception", "error", err)
		return false, err
	}
	return accepted.storedID != "", nil
}

// posthogToSentry maps a PostHog `$exception` event to a Sentry event. at is
// the event time in unix seconds, corrected for the device's clock.
func posthogToSentry(r *http.Request, event map[string]any, at int64) map[string]any {
	props, _ := event["properties"].(map[string]any)
	out := map[string]any{"timestamp": at, "level": "error"}
	put := func(object map[string]any, key string, value *string) {
		if value != nil {
			object[key] = *value
		}
	}
	put(out, "event_id", stringField(event, "uuid"))
	put(out, "level", stringField(props, "$exception_level"))
	put(out, "release", stringField(props, "$app_version"))

	values, platform, images := posthogExceptions(props)
	if len(values) > 0 {
		out["exception"] = map[string]any{"values": values}
	}
	if platform != "" {
		out["platform"] = platform
	}
	if debugImages, ok := props["$debug_images"].([]any); ok {
		images = append(images, debugImages...)
	}
	if len(images) > 0 {
		out["debug_meta"] = map[string]any{"images": images}
	}
	switch fingerprint := props["$exception_fingerprint"].(type) {
	case string:
		if fingerprint != "" {
			out["fingerprint"] = []any{fingerprint}
		}
	case []any:
		if len(fingerprint) > 0 {
			out["fingerprint"] = fingerprint
		}
	}

	distinctID := stringField(event, "distinct_id")
	if distinctID == nil {
		distinctID = stringField(props, "distinct_id")
	}
	if distinctID != nil {
		out["user"] = map[string]any{"id": *distinctID}
	}
	if lib := stringField(props, "$lib"); lib != nil {
		sdk := map[string]any{"name": *lib}
		put(sdk, "version", stringField(props, "$lib_version"))
		out["sdk"] = sdk
	}
	// PostHog keys a recording by the session id. A key with `session` in it
	// would be scrubbed as a secret. `replayId` links the replay, as the Sentry
	// SDKs set it.
	if session := stringField(props, "$session_id"); session != nil {
		tags := map[string]any{"posthog_replay_id": *session}
		if replayID, ok := posthogReplayID(*session); ok {
			tags["replayId"] = replayID
		}
		out["tags"] = tags
	}
	contexts := map[string]any{}
	for name, keys := range map[string][2]string{
		"os":      {"$os", "$os_version"},
		"browser": {"$browser", "$browser_version"},
	} {
		if value := stringField(props, keys[0]); value != nil {
			context := map[string]any{"name": *value}
			put(context, "version", stringField(props, keys[1]))
			contexts[name] = context
		}
	}
	device := map[string]any{}
	put(device, "device_type", stringField(props, "$device_type"))
	put(device, "manufacturer", stringField(props, "$device_manufacturer"))
	put(device, "model", stringField(props, "$device_model"))
	if len(device) > 0 {
		contexts["device"] = device
	}
	if len(contexts) > 0 {
		out["contexts"] = contexts
	}
	request := map[string]any{}
	put(request, "url", stringField(props, "$current_url"))
	// posthog-js sends from the browser, so the request's agent is the end
	// user's, which the legacy browser filter reads. Other SDKs send their own.
	if lib, _ := props["$lib"].(string); lib == "web" {
		if agent := r.Header.Get("User-Agent"); agent != "" {
			request["headers"] = map[string]any{"User-Agent": agent}
		}
	}
	if len(request) > 0 {
		out["request"] = request
	}
	return out
}

// posthogExceptions maps `$exception_list`, which names the thrown error first
// and its causes after it, to Sentry's `exception.values`, which names the
// thrown error last. Frames are oldest first in both. It also returns the
// platform of the first frame that names one, a source map image for each
// frame that carries the `chunk_id` of posthog-cli's injected debug id, and a
// ProGuard image for each `map_id` that is a UUID.
func posthogExceptions(props map[string]any) ([]any, string, []any) {
	list, _ := props["$exception_list"].([]any)
	values := make([]any, 0, len(list))
	platform := ""
	var images []any
	seen := map[string]bool{}
	for i := len(list) - 1; i >= 0; i-- {
		item, ok := list[i].(map[string]any)
		if !ok {
			continue
		}
		exception := pick(item, "type", "value", "module")
		if mechanism, ok := item["mechanism"].(map[string]any); ok {
			exception["mechanism"] = pick(mechanism, "type", "handled", "synthetic")
		}
		rawFrames, _ := getArray(item["stacktrace"], "frames")
		frames := make([]any, 0, len(rawFrames))
		for _, raw := range rawFrames {
			frame, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if platform == "" {
				platform = sentryPlatform(frame["platform"])
			}
			path, hasPath := framePath(frame)
			if chunk, ok := frame["chunk_id"].(string); ok && hasPath && !seen[path] {
				seen[path] = true
				images = append(images, map[string]any{"type": "sourcemap", "code_file": path, "debug_id": chunk})
			}
			// posthog-android's `releaseIdentifier`: a ProGuard mapping UUID when it is one.
			if mapID, ok := frame["map_id"].(string); ok && validUUID(mapID) && !seen["proguard:"+mapID] {
				seen["proguard:"+mapID] = true
				images = append(images, map[string]any{"type": "proguard", "uuid": mapID})
			}
			out := pick(frame, "function", "filename", "abs_path", "module", "lineno", "colno",
				"in_app", "context_line", "pre_context", "post_context", "instruction_addr", "image_addr", "symbol_addr", "package")
			if frame["platform"] == "hermes" {
				hermesColumn(out)
			}
			frames = append(frames, out)
		}
		if len(frames) > 0 {
			exception["stacktrace"] = map[string]any{"frames": frames}
		}
		values = append(values, exception)
	}
	// Older posthog-js versions sent the type and message beside the event.
	if len(values) == 0 {
		exception := map[string]any{}
		if value := stringField(props, "$exception_type"); value != nil {
			exception["type"] = *value
		}
		if value := stringField(props, "$exception_message"); value != nil {
			exception["value"] = *value
		}
		if len(exception) > 0 {
			values = append(values, exception)
		}
	}
	return values, platform, images
}

// hermesColumn makes the column of a Hermes bytecode frame 1-based. Such a
// frame is on line 1 and its column is the 0-based bytecode offset, which
// posthog-react-native sends as it is. @sentry/react-native adds 1 to it in
// the same case, and source map lookup subtracts 1 from every column.
func hermesColumn(frame map[string]any) {
	line, _ := asU64(frame["lineno"])
	column, ok := asU64(frame["colno"])
	if line == 1 && ok {
		frame["colno"] = json.Number(strconv.FormatUint(column+1, 10))
	}
}

// sentryPlatform is the Sentry platform of a PostHog frame's `platform`.
// Unknown ones leave the app's platform.
func sentryPlatform(value any) string {
	switch value {
	case "web:javascript":
		return "javascript"
	case "node:javascript":
		return "node"
	case "java":
		return "java"
	case "dart":
		return "dart"
	case "apple":
		return "cocoa"
	}
	return ""
}

// pick copies the keys of object that are set.
func pick(object map[string]any, keys ...string) map[string]any {
	out := map[string]any{}
	for _, key := range keys {
		if value, ok := object[key]; ok && value != nil {
			out[key] = value
		}
	}
	return out
}

func validUUID(text string) bool {
	_, err := uuid.Parse(text)
	return err == nil
}
