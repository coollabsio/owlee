package errortrack

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/quota"
)

// seedDemo writes two demo error apps and a few grouped events for `owlee seed`.
func seedDemo(ctx context.Context, a *app.App, scope app.DemoScope) error {
	ingest := func(target *errorApp, event map[string]any) error {
		_, err := ingestEvent(ctx, a.DB, a.Config.AppKey, target, normalizeEvent(event), 1_000_000,
			a.Config.Ingest.ErrorKeepFirst, a.Config.Ingest.ErrorSampleWindowSecs)
		return err
	}
	checkout, err := createApp(ctx, a.DB, scope.WebsiteProjectID, "Checkout", "php")
	if err != nil {
		return err
	}
	for _, event := range [][2]string{
		{"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "disk full on volume 3"},
		{"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "disk full on volume 9"},
		{"cccccccccccccccccccccccccccccccc", "disk full on volume 1"},
	} {
		if err := ingest(checkout, checkoutSample(checkout.PublicKey, checkout.ID, event[0], event[1])); err != nil {
			return err
		}
	}
	api, err := createApp(ctx, a.DB, scope.APIProjectID, "API", "rust")
	if err != nil {
		return err
	}
	return ingest(api, map[string]any{
		"event_id":    "dddddddddddddddddddddddddddddddd",
		"level":       "error",
		"platform":    "rust",
		"environment": "production",
		"release":     "api@1.4.0",
		"exception": map[string]any{
			"values": []any{map[string]any{
				"type":      "ExampleError",
				"value":     "payment provider timed out",
				"mechanism": map[string]any{"type": "generic", "handled": false},
				"stacktrace": map[string]any{
					"frames": []any{map[string]any{
						"filename":     "src/pay.rs",
						"function":     "checkout::charge",
						"lineno":       number(88),
						"in_app":       true,
						"context_line": `return Err(ExampleError("payment provider timed out"));`,
					}},
				},
			}},
		},
		"tags": map[string]any{"service": "payments"},
		"user": map[string]any{"id": "42", "email": "ada@example.com"},
	})
}

func checkoutSample(key, appID, eventID, message string) map[string]any {
	return map[string]any{
		"event_id":    eventID,
		"level":       "error",
		"platform":    "php",
		"environment": "production",
		"release":     "checkout@2.4.0",
		"sdk":         map[string]any{"name": "sentry.php", "version": "4.10.0"},
		"exception": map[string]any{
			"values": []any{map[string]any{
				"type":      "RuntimeException",
				"value":     message,
				"mechanism": map[string]any{"type": "generic", "handled": false},
				"stacktrace": map[string]any{
					"frames": []any{
						map[string]any{
							"filename": "/app/src/Http.php",
							"function": "dispatch",
							"lineno":   number(18),
							"in_app":   false,
						},
						map[string]any{
							"filename":     "/app/src/Store.php",
							"function":     "save",
							"lineno":       number(42),
							"in_app":       true,
							"context_line": "throw new RuntimeException('disk full');",
							"pre_context":  []any{"$ok = true;"},
							"post_context": []any{"}"},
						},
					},
				},
			}},
		},
		"breadcrumbs": map[string]any{"values": []any{
			map[string]any{"category": "query", "message": "insert into orders", "level": "info", "timestamp": "2026-10-21T08:00:00.000Z"},
			map[string]any{"category": "http", "message": "POST /pay", "level": "info"},
		}},
		"tags":     map[string]any{"runtime": "php", "region": "eu"},
		"contexts": map[string]any{"runtime": map[string]any{"name": "php", "version": "8.3"}},
		"user":     map[string]any{"id": "9", "email": "buyer@example.com"},
		"request":  map[string]any{"method": "POST", "url": "https://shop.example/pay"},
		"extra":    map[string]any{"dsn_hint": "http://" + key + "@127.0.0.1/" + appID},
	}
}

// SampleReplay records a synthetic checkout and an error from the same trace.
func SampleReplay(ctx context.Context, a *app.App, appID, trace string, now platform.TimestampMillis) error {
	target, err := appByID(ctx, a.DB, appID)
	if err != nil {
		return err
	}
	id := simpleUUID(uuid.New())
	start := now.Millis() - 34000
	end := start + 9500
	// rrweb metadata, full snapshot and text mutations. No real browser content.
	data := fmt.Sprintf(`[
 {"type":4,"timestamp":%d,"data":{"href":"https://shop.example/checkout","width":900,"height":500}},
 {"type":2,"timestamp":%d,"data":{"initialOffset":{"left":0,"top":0},"node":{"type":0,"id":1,"childNodes":[
 {"type":2,"id":2,"tagName":"html","attributes":{},"childNodes":[
 {"type":2,"id":3,"tagName":"head","attributes":{},"childNodes":[]},
 {"type":2,"id":4,"tagName":"body","attributes":{"style":"background:#eff3fc;color:#12213a;font:24px system-ui;padding:80px"},"childNodes":[
 {"type":2,"id":5,"tagName":"h1","attributes":{},"childNodes":[{"type":3,"id":6,"textContent":"Checkout"}]},
 {"type":2,"id":7,"tagName":"p","attributes":{},"childNodes":[{"type":3,"id":8,"textContent":"Pro plan · $20 per month"}]},
 {"type":2,"id":9,"tagName":"div","attributes":{"style":"color:#244abe"},"childNodes":[{"type":3,"id":10,"textContent":"Confirm payment"}]}]}]}]}}},
 {"type":3,"timestamp":%d,"data":{"source":0,"adds":[],"removes":[],"attributes":[],"texts":[{"id":10,"value":"Processing payment…"}]}},
 {"type":3,"timestamp":%d,"data":{"source":0,"adds":[],"removes":[],"attributes":[],"texts":[{"id":10,"value":"Payment timed out. Please try again."}]}},
 {"type":0,"timestamp":%d,"data":{}}]`, start, start+1, start+2400, start+5500, end)
	segment := replaySegment{replayID: id, replayType: "session", startMs: &start, timestampMs: &end, urls: []string{"https://shop.example/checkout"},
		event: map[string]any{"user": map[string]any{"username": "Demo buyer"}}, encoding: encodingIdentity, data: []byte(data)}
	result, err := storeSegment(ctx, a.DB, a.Config.AppKey, appID, replayCaps{hourlyLimit: target.ReplayHourlyLimit, dailyBytes: target.ReplayDailyBytes}, &segment, now.Millis())
	if err != nil {
		return err
	}
	if result != segmentAdded {
		return fmt.Errorf("sample recording could not be stored: %d", result)
	}
	event := map[string]any{"event_id": simpleUUID(uuid.New()), "message": "Payment gateway timed out", "level": "error", "environment": "demo",
		"timestamp": platform.FromMillis(start + 5500).String(), "release": "checkout@2.4.0", "user": map[string]any{"username": "Demo buyer"},
		"tags": map[string]any{"replayId": id, "service": "checkout"}, "contexts": map[string]any{"trace": map[string]any{"trace_id": trace, "span_id": "0000000000000001"}}}
	global, err := quota.ErrorQuota(ctx, a.DB)
	if err != nil {
		return err
	}
	stored, err := ingestEvent(ctx, a.DB, a.Config.AppKey, target, normalizeEvent(event), quota.Effective(global, target.DailyQuota), a.Config.Ingest.ErrorKeepFirst, a.Config.Ingest.ErrorSampleWindowSecs)
	if err != nil {
		return err
	}
	if stored.refused != "" {
		return fmt.Errorf("sample error refused: %s", stored.refused)
	}
	return nil
}
