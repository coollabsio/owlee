package ops_test

import (
	"context"
	"testing"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/apptest"
	"github.com/coollabsio/owlee/internal/ops"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/platform/secretbox"
)

func TestSeedRefusesInProduction(t *testing.T) {
	config := platform.DevelopmentConfig()
	if err := ops.RefuseSeedInProduction(&config); err != nil {
		t.Fatal(err)
	}
	config.Environment = platform.Production
	err := ops.RefuseSeedInProduction(&config)
	want := "owlee seed refuses to run in production: it creates test@example.com with the password \"password\". " +
		"Set OWLEE_ENV=development to seed a local database"
	if err == nil || err.Error() != want {
		t.Fatalf("got %v", err)
	}
}

func TestSeedCreatesTheDemoOnceAndTheDashboardShowsIt(t *testing.T) {
	env := apptest.New(t)
	ctx := context.Background()
	created, err := ops.Seed(ctx, env.App)
	if err != nil || !created {
		t.Fatalf("first seed: %v %v", created, err)
	}
	created, err = ops.Seed(ctx, env.App)
	if err != nil || created {
		t.Fatalf("second seed: %v %v", created, err)
	}
	for query, want := range map[string]int64{
		"SELECT CAST(COUNT(*) AS BIGINT) FROM users":                                      1,
		"SELECT CAST(COUNT(*) AS BIGINT) FROM monitors":                                   3,
		"SELECT CAST(COUNT(*) AS BIGINT) FROM monitor_daily_stats":                        270,
		"SELECT CAST(COUNT(*) AS BIGINT) FROM check_results":                              108,
		"SELECT CAST(COUNT(*) AS BIGINT) FROM status_pages WHERE slug = 'coollabs'":       1,
		"SELECT CAST(COUNT(*) AS BIGINT) FROM page_components":                            3,
		"SELECT CAST(COUNT(*) AS BIGINT) FROM incidents":                                  2,
		"SELECT CAST(COUNT(*) AS BIGINT) FROM incident_updates":                           5,
		"SELECT CAST(COUNT(*) AS BIGINT) FROM maintenance_monitors":                       1,
		"SELECT CAST(COUNT(*) AS BIGINT) FROM notifications":                              1,
		"SELECT CAST(COUNT(*) AS BIGINT) FROM projects":                                   2,
		"SELECT CAST(COUNT(*) AS BIGINT) FROM audit_events WHERE action = 'seed.created'": 1,
	} {
		if got := count(t, env, query); got != want {
			t.Errorf("%s: %d, want %d", query, got, want)
		}
	}

	key := env.App.Config.AppKey
	var channelID, sealedConfig string
	if err := env.App.DB.QueryRowContext(ctx, "SELECT id, config_json FROM notifications").Scan(&channelID, &sealedConfig); err != nil {
		t.Fatal(err)
	}
	if opened, ok := secretbox.Open(key, []byte("notifications.config_json:"+channelID), sealedConfig); !ok || opened != `{"to":"test@example.com"}` {
		t.Fatalf("channel config %q %v", opened, ok)
	}
	var monitorID, headers, body string
	if err := env.App.DB.QueryRowContext(ctx, "SELECT id, headers_json, body FROM monitors WHERE name = 'Coolify API'").Scan(&monitorID, &headers, &body); err != nil {
		t.Fatal(err)
	}
	if opened, ok := secretbox.Open(key, []byte("monitors.headers_json:"+monitorID), headers); !ok || opened != "[]" {
		t.Fatalf("monitor headers %q %v", opened, ok)
	}
	if opened, ok := secretbox.Open(key, []byte("monitors.body:"+monitorID), body); !ok || opened != "" {
		t.Fatalf("monitor body %q %v", opened, ok)
	}

	user, err := app.UserByEmail(ctx, env.App.DB, app.DemoEmail)
	if err != nil || user == nil {
		t.Fatalf("demo user: %v", err)
	}
	if ok, err := env.App.VerifyPassword(ctx, app.DemoPassword, user.PasswordHash); err != nil || !ok {
		t.Fatalf("demo password: %v %v", ok, err)
	}
	token := platform.GenerateToken()
	now := platform.Now()
	later := platform.FromMillis(now.Millis() + 3_600_000)
	if err := app.InsertSession(ctx, env.App.DB, platform.NewID(), platform.HashToken(token), user.ID, now, later, later); err != nil {
		t.Fatal(err)
	}
	session := apptest.Session{Cookie: env.App.CookieName() + "=" + token, UserID: user.ID}
	if err := env.App.DB.QueryRowContext(ctx, "SELECT workspace_id FROM memberships WHERE user_id = $1", user.ID).Scan(&session.WorkspaceID); err != nil {
		t.Fatal(err)
	}
	status, text, _ := env.Do(t, &session, "GET", "/api/dashboard", "")
	if status != 200 {
		t.Fatalf("%d %s", status, text)
	}
	dashboard := decode(t, text)
	monitors := dashboard["monitors"].(map[string]any)
	if monitors["up"] != float64(2) || monitors["down"] != float64(1) {
		t.Fatalf("monitors %v", monitors)
	}
	failing := monitors["failing"].([]any)
	if len(failing) != 1 || failing[0].(map[string]any)["name"] != "Webhook worker" {
		t.Fatalf("failing %v", failing)
	}
	pages := dashboard["pages"].([]any)
	if len(pages) != 1 || pages[0].(map[string]any)["banner"] != "partial_outage" {
		t.Fatalf("pages %v", pages)
	}
	if open := dashboard["incidents"].(map[string]any)["open"]; open != float64(1) {
		t.Fatalf("open incidents %v", open)
	}
}

func TestSampleActivity(t *testing.T) {
	env := apptest.New(t)
	ctx := context.Background()
	if err := ops.SampleActivity(ctx, env.App); err == nil {
		t.Fatal("accepted a database without a demo owner")
	}
	if _, err := ops.Seed(ctx, env.App); err != nil {
		t.Fatal(err)
	}
	env.App.Config.Environment = platform.Production
	if err := ops.SampleActivity(ctx, env.App); err == nil {
		t.Fatal("accepted production")
	}
	env.App.Config.Environment = platform.Development
	for range 2 {
		if err := ops.SampleActivity(ctx, env.App); err != nil {
			t.Fatal(err)
		}
	}
	for query, want := range map[string]int64{
		"SELECT COUNT(*) FROM logs":                      48,
		"SELECT COUNT(*) FROM spans":                     48,
		"SELECT COUNT(*) FROM replays WHERE has_start=1": 1,
		`SELECT COUNT(*) FROM events e
		 JOIN replays r ON e.replay_id = r.replay_id AND e.app_id = r.app_id
		 JOIN spans s ON s.trace_id = e.trace_id
		 JOIN logs l ON l.trace_id = s.trace_id AND l.span_id = s.span_id
		 WHERE l.level = 'error'`: 1,
		"SELECT COUNT(*) FROM replay_segments WHERE encoding = 'identity'":               1,
		"SELECT COUNT(*) FROM ingest_usage WHERE kind IN ('log', 'span') AND count = 48": 2,
		"SELECT COUNT(*) FROM ingest_usage WHERE kind = 'analytics' AND count = 18":      1,
		"SELECT COUNT(*) FROM insight_flags":                                             1,
		"SELECT COUNT(*) FROM api_tokens WHERE paused_at IS NOT NULL":                    1,
	} {
		if got := count(t, env, query); got != want {
			t.Errorf("%s: got %d want %d", query, got, want)
		}
	}
}
