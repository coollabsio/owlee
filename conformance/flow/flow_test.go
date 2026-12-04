package flow

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
)

func TestFlowCoversChecksIncidentsAndThePublicPage(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	anon := s.Anon()
	anon.Get("/api/health").Expect(200).Eq("status", "ok")
	anon.Get("/api/auth/me").Expect(401)
	ada := s.Owner()
	ada.Get("/api/auth/me").Expect(200).Eq("email", "ada@coollabs.io")
	address := healthServer(t)

	apiID := create(t, ada, "/api/monitors", map[string]any{
		"project_id": ada.Project, "name": "API", "job_type": "http",
		"url": "http://" + address + "/health", "interval_seconds": 30, "timeout_ms": 3000,
		"failure_threshold": 2,
		"assertions":        []any{map[string]any{"type": "body", "compare": "contains", "target": "ok"}},
	})
	checked := ada.Post("/api/monitors/"+apiID+"/checks", nil).Expect(200).
		Eq("state", "up").Eq("recent.0.status", "success")
	if checked.Num("uptime_24h") <= 0.99 {
		t.Fatalf("uptime_24h = %v", checked.Num("uptime_24h"))
	}

	workerID := create(t, ada, "/api/monitors", map[string]any{
		"project_id": ada.Project, "name": "Worker", "job_type": "http",
		"url": "http://127.0.0.1:9/health", "timeout_ms": 1500, "interval_seconds": 30,
		"failure_threshold": 1,
	})
	ada.Post("/api/monitors/"+workerID+"/checks", nil).Expect(200).Eq("state", "down")

	incidents := ada.Get("/api/incidents").Expect(200)
	if n := incidents.Len("items"); n != 1 {
		t.Fatalf("%d incidents", n)
	}
	incidents.Eq("items.0.status", "investigating").Eq("items.0.auto", true)
	incidentID := incidents.Str("items.0.id")

	updated := ada.Post("/api/incidents/"+incidentID+"/updates", map[string]any{
		"status": "identified", "message": "The worker process is gone.",
	}).Expect(200)
	if n := updated.Len("updates"); n != 2 {
		t.Fatalf("%d updates", n)
	}
	ada.Put("/api/incidents/"+incidentID, map[string]any{"title": "Worker offline", "impact": "minor"}).
		Expect(200).Eq("title", "Worker offline").Eq("impact", "minor").Eq("status", "identified")
	firstUpdate := updated.Str("updates.1.id")
	edited := ada.Put("/api/incidents/"+incidentID+"/updates/"+firstUpdate, map[string]any{
		"message": "The worker process exited.",
	}).Expect(200).Eq("updates.1.message", "The worker process exited.").Eq("updates.1.status", "identified")
	if n := edited.Len("updates"); n != 2 {
		t.Fatalf("%d updates", n)
	}

	page := ada.Post("/api/pages", map[string]any{
		"project_id": ada.Project, "title": "coolLabs", "slug": "coollabs",
		"description": "Platform status", "published": true, "monitor_ids": []string{apiID, workerID},
	}).Expect(201)
	public := anon.Get("/api/public/coollabs").Expect(200).Eq("banner", "partial_outage")
	if public.Len("components") != 2 || public.Len("incidents") == 0 {
		t.Fatalf("public page: %s", public.Text())
	}

	starts := nowMS()
	window := func(title, message string) map[string]any {
		return map[string]any{
			"project_id": ada.Project, "title": title, "message": message,
			"page_id": page.Str("id"), "monitor_ids": []string{apiID},
			"starts_at": iso(starts), "ends_at": iso(starts + 3_600_000),
		}
	}
	maintenance := ada.Post("/api/maintenances", window("API restart", "Rolling the API.")).Expect(201)
	ada.Put("/api/maintenances/"+maintenance.Str("id"), window("API restart, part 2", "Rolling the API again.")).
		Expect(200).Eq("title", "API restart, part 2").
		Eq("project_id", maintenance.Str("project_id")).Eq("monitor_ids", []string{apiID})
	ada.Post("/api/monitors/"+apiID+"/checks", nil).Expect(200).
		Eq("recent.0.status", "maintenance").Eq("state", "up")

	rec := newRecorder(t, 204, "")
	channel := ada.Post("/api/notifications", map[string]any{
		"name": "Hooks", "provider": "webhook", "monitor_ids": []any{},
		"config": map[string]any{"url": rec.URL + "/hook", "secret": "topsecret"},
	}).Expect(201)
	tested := ada.Post("/api/notifications/"+channel.Str("id")+"/test", nil).Expect(200)
	if body := rec.next(t).Body; !strings.Contains(body, "notification.test") {
		t.Fatalf("webhook body: %s", body)
	}
	tested.Eq("deliveries.0.status", "sent")

	ada.Post("/api/auth/logout", nil).Expect(204)
	ada.Get("/api/auth/me").Expect(401)
}

func TestWebhooksRefusePrivateAddressesUnlessAllowed(t *testing.T) {
	t.Parallel()
	// hook: env testing_config allows private webhooks; this test needs the default refusal.
	s := harness.Start(t, harness.Env("OWLEE_ALLOW_PRIVATE_WEBHOOKS", "false"))
	ada := s.Owner()
	problem := ada.Post("/api/notifications", map[string]any{
		"name": "Metadata", "provider": "webhook", "monitor_ids": []any{},
		"config": map[string]any{"url": "http://169.254.169.254/latest/meta-data"},
	}).Expect(422)
	if !strings.Contains(problem.Str("fields.config"), "OWLEE_ALLOW_PRIVATE_WEBHOOKS") {
		t.Fatalf("problem: %s", problem.Text())
	}
	id := create(t, ada, "/api/notifications", map[string]any{
		"name": "Local", "provider": "slack", "monitor_ids": []any{},
		"config": map[string]any{"url": "http://localhost:9/hook"},
	})
	tested := ada.Post("/api/notifications/"+id+"/test", nil).Expect(200).Eq("deliveries.0.status", "failed")
	if !strings.Contains(tested.Str("deliveries.0.error"), "OWLEE_ALLOW_PRIVATE_WEBHOOKS") {
		t.Fatalf("the resolver should refuse localhost: %s", tested.Text())
	}
}

func TestSignUpRejectsTheSeededDemoPassword(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	r := s.Anon().Post("/api/setup/complete", map[string]any{
		"token": s.SetupToken(), "email": "ada@coollabs.io", "password": "password",
	})
	if r.Status < 400 || r.Status > 499 {
		t.Fatalf("status %d: %s", r.Status, r.Text())
	}
	if line := r.Header.Values("Set-Cookie"); len(line) != 0 {
		t.Fatalf("set a cookie: %q", line)
	}
}

func TestFailedCheckIsNotCountedWhenTheHostHasNoNetwork(t *testing.T) {
	t.Parallel()
	// hook: env the connectivity probe target is refused, so the host counts as offline.
	s := harness.Start(t, harness.Env("OWLEE_CONNECTIVITY_TARGETS", "127.0.0.1:9"))
	ada := s.Owner()
	id := create(t, ada, "/api/monitors", map[string]any{
		"project_id": ada.Project, "name": "Worker", "job_type": "tcp", "url": "127.0.0.1:9",
		"timeout_ms": 1000, "interval_seconds": 30, "failure_threshold": 1,
	})
	ada.Post("/api/monitors/"+id+"/checks", nil).Problem(503, "host_offline")
	ada.Get("/api/monitors/"+id).Expect(200).Eq("state", "pending")
	ada.Get("/api/incidents").Expect(200).Eq("items", []any{})
}

func TestChannelURLsAndSecretsAreSealedMaskedAndKeptOnEdit(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	ada := s.Owner()
	rec := newRecorder(t, 204, "")
	masked := map[string]any{"url_preview": "http://" + rec.host() + "/…", "has_secret": true}

	created := ada.Post("/api/notifications", map[string]any{
		"name": "Hooks", "provider": "webhook", "monitor_ids": []any{},
		"config": map[string]any{"url": rec.URL + "/hook/T0-PATH-TOKEN", "secret": "topsecret"},
	}).Expect(201).Eq("config", masked)
	id := created.Str("id")

	// hook: sql the sealed column is not visible over HTTP.
	var stored string
	if err := s.DB().QueryRow("SELECT config_json FROM notifications WHERE id = $1", id).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(stored, "v1:") || strings.Contains(stored, "topsecret") || strings.Contains(stored, "T0-PATH-TOKEN") {
		t.Fatalf("stored config: %s", stored)
	}

	edited := ada.Put("/api/notifications/"+id, map[string]any{
		"name": "Renamed", "provider": "webhook", "monitor_ids": []any{},
		"config": map[string]any{"url": "", "secret": ""},
	}).Expect(200).Eq("config", masked)
	listed := ada.Get("/api/notifications").Expect(200).Eq("0.config", masked)
	for _, r := range []*harness.Response{created, listed, edited} {
		if strings.Contains(r.Text(), "topsecret") || strings.Contains(r.Text(), "T0-PATH-TOKEN") {
			t.Fatalf("leaked: %s", r.Text())
		}
	}

	ada.Post("/api/notifications/"+id+"/test", nil).Expect(200).Eq("deliveries.0.status", "sent")
	got := rec.next(t)
	if got.Path != "/hook/T0-PATH-TOKEN" {
		t.Fatalf("path %s", got.Path)
	}
	mac := hmac.New(sha256.New, []byte("topsecret"))
	mac.Write([]byte(got.Body))
	if want := "sha256=" + hex.EncodeToString(mac.Sum(nil)); got.Header.Get("x-owlee-signature") != want {
		t.Fatalf("signature %q, want %q", got.Header.Get("x-owlee-signature"), want)
	}

	// hook: sql a plaintext row stands in for a config sealed with another app key.
	plaintext := `{"url":"` + rec.URL + `/hook/T0-PATH-TOKEN","secret":"topsecret"}`
	s.Exec("UPDATE notifications SET config_json = $1 WHERE id = $2", plaintext, id)
	ada.Get("/api/notifications").Expect(200).Eq("0.config", map[string]any{"unreadable": true})
	tested := ada.Post("/api/notifications/"+id+"/test", nil).Eq("deliveries.0.status", "failed")
	if !strings.Contains(tested.Str("deliveries.0.error"), "OWLEE_APP_KEY") {
		t.Fatalf("tested: %s", tested.Text())
	}
	ada.Put("/api/notifications/"+id, map[string]any{
		"name": "Hooks", "provider": "webhook", "monitor_ids": []any{}, "config": map[string]any{},
	}).Expect(422)

	refused := create(t, ada, "/api/notifications", map[string]any{
		"name": "Slack", "provider": "slack", "monitor_ids": []any{},
		"config": map[string]any{"url": "http://127.0.0.1:9/services/T9-SLACK-TOKEN"},
	})
	tested = ada.Post("/api/notifications/"+refused+"/test", nil).Eq("deliveries.0.status", "failed")
	if strings.Contains(tested.Text(), "T9-SLACK-TOKEN") {
		t.Fatalf("leaked: %s", tested.Text())
	}
}
