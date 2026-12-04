package errortrack

import (
	"context"

	"github.com/coollabsio/owlee/internal/app"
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
