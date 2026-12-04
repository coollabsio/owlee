package telemetry

import (
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
)

func (e *env) token(scopes []string, resources any) *harness.Client {
	e.t.Helper()
	secret := e.editor.Post("/api/api-tokens", map[string]any{"name": "CI", "scopes": scopes, "expires_in_days": nil, "resources": resources}).
		Expect(201).Str("token")
	return e.s.Anon().WithBearer(secret)
}

// D13/D14: a token limited to one project sees nothing of another.
// (limited_tokens_see_their_project_only)
func TestLimitedTokensSeeTheirProjectOnly(t *testing.T) {
	t.Parallel()
	e := start(t)
	shop := e.source("shop")
	billingProject := e.editor.Post("/api/projects", map[string]any{"name": "Billing"}).Expect(201).Str("id")
	created := e.editor.Post("/api/telemetry-sources", map[string]any{"project_id": billingProject, "name": "billing"}).Expect(200)
	billing := source{ID: created.Str("id"), Token: created.Str("token")}
	trace := hexOf(0xb1, 16)
	shopLog := newRecord(9, "shop log")
	shopLog.TraceID = repeat(0xb1, 16)
	e.otlp("logs", shop.Token, protobufType, protobufLogs("api", []record{shopLog})).Expect(200)
	e.otlp("logs", billing.Token, protobufType, protobufLogs("api", []record{newRecord(9, "billing log")})).Expect(200)
	e.spans(shop, "api", []span{serverSpan(0xb1, 1, "GET /")})
	billingApp := e.editor.Post("/api/error-apps", map[string]any{"name": "Billing", "platform": "node", "project_id": billingProject}).Expect(200)
	e.errorEvent(billingApp.Str("id"), billingApp.Str("publicKey"), trace)
	billingLog := e.editor.Get("/api/logs?project=" + billingProject).Expect(200).Str("items.0.id")

	limited := e.token([]string{"telemetry:read", "sources:read", "sources:write"},
		map[string]any{"projects": []string{e.editor.Project}, "error_apps": []string{}})
	logs := limited.Get("/api/logs").Expect(200)
	eqStrings(t, "log bodies", e.column(logs, "body"), []string{"shop log"})
	limited.Get("/api/logs/" + billingLog).Expect(404)
	limited.Get("/api/logs?project=" + billingProject).Expect(404)
	limited.Do("PATCH", "/api/telemetry-sources/"+billing.ID, map[string]any{"name": "mine"}).Expect(404)
	if sources := limited.Get("/api/telemetry-sources").Expect(200); sources.Len("") != 1 || sources.Str("0.id") != shop.ID {
		t.Fatalf("sources: %s", sources.Text())
	}
	limited.Post("/api/telemetry-sources", map[string]any{"project_id": billingProject, "name": "mine"}).Problem(403, "resource_not_allowed")

	// The trace page shows the shop's spans and log, not the billing app's error event.
	detail := limited.Get("/api/traces/" + trace).Expect(200)
	if detail.Len("spans") != 1 {
		t.Fatalf("spans: %s", harness.Show(detail.At("spans")))
	}
	detail.Eq("logs.0.body", "shop log").Eq("errors", []any{})
	if n := e.editor.Get("/api/traces/" + trace).Expect(200).Len("errors"); n != 1 {
		t.Fatalf("errors for the session: %d", n)
	}

	reader := e.token([]string{"telemetry:read"}, nil)
	reader.Get("/api/telemetry-sources").Problem(403, "missing_scope")
}
