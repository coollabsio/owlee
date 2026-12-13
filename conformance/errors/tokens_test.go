package errors

import (
	"fmt"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
)

// storeStatus is the store route's status for a fresh event sent with key.
func storeStatus(t *testing.T, s *harness.Server, appID, key string) int {
	t.Helper()
	event := sample()
	event["event_id"] = hexID()
	return s.Anon().Send(harness.Req{
		Method: "POST",
		Path:   "/api/" + appID + "/store/",
		Body:   mustJSON(t, event),
		Header: map[string]string{"Content-Type": "application/json", "X-Sentry-Auth": auth(key)},
	}).Status
}

func TestATokenRenamesAnAppAndRotatesItsDSNKey(t *testing.T) {
	t.Parallel()
	s := start(t)
	editor := s.Editor()
	shop := createApp(t, editor, "Shop")
	hidden := createApp(t, editor, "Hidden")
	created := editor.Post("/api/api-tokens", map[string]any{
		"name": "CI", "scopes": []string{"errors:read", "errors:write", "errors:admin"}, "expires_in_days": nil,
		"resources": map[string]any{"projects": []string{}, "error_apps": []string{shop.ID}},
	}).Expect(201)
	token := s.Anon().WithBearer(created.Str("token"))
	rename := map[string]any{"name": "Storefront", "platform": "node"}

	token.Put("/api/error-apps/"+shop.ID, rename).Expect(200).
		Eq("name", "Storefront").Eq("platform", "node").Eq("slug", shop.Slug)
	token.Put("/api/error-apps/"+hidden.ID, rename).Expect(404)
	token.Post("/api/error-apps/"+hidden.ID+"/rotate-key", nil).Expect(404)

	if status := storeStatus(t, s, shop.ID, shop.Key); status != 200 {
		t.Fatalf("old key before rotation: %d", status)
	}
	rotated := token.Post("/api/error-apps/"+shop.ID+"/rotate-key", nil).Expect(200)
	newKey := rotated.Str("publicKey")
	if newKey == shop.Key || !strings.Contains(rotated.Str("dsn"), newKey) {
		t.Fatalf("rotated: %s", rotated.Text())
	}
	if status := storeStatus(t, s, shop.ID, shop.Key); status != 401 {
		t.Fatalf("old key after rotation: %d", status)
	}
	if status := storeStatus(t, s, shop.ID, newKey); status != 200 {
		t.Fatalf("new key: %d", status)
	}

	audit := editor.Get("/api/audit").Expect(200)
	var actions []string
	for i := 0; i < audit.Len("items"); i++ {
		if action := audit.Str(fmt.Sprintf("items.%d.action", i)); strings.HasPrefix(action, "error_app.") {
			actions = append(actions, action)
		}
	}
	eqStrings(t, actions, []string{"error_app.key_rotated", "error_app.updated", "error_app.created", "error_app.created"}, "audit actions")
}

// A session renames an app with only a name, which keeps its platform. Another
// workspace gets 404 and a member gets 403.
func TestRenamingAnAppKeepsItsPlatformAndChecksTheName(t *testing.T) {
	t.Parallel()
	s := start(t)
	editor := s.Editor()
	shop := createApp(t, editor, "Shop")
	editor.Put("/api/error-apps/"+shop.ID, map[string]any{"name": "  Store  "}).Expect(200).
		Eq("name", "Store").Eq("platform", "php").Eq("slug", shop.Slug)
	editor.Put("/api/error-apps/"+shop.ID, map[string]any{"name": " "}).Problem(400, "bad_request")

	other := s.Editor()
	other.Put("/api/error-apps/"+shop.ID, map[string]any{"name": "Mine"}).Expect(404)
	other.Post("/api/error-apps/"+shop.ID+"/rotate-key", nil).Expect(404)
	s.Member(editor).Post("/api/error-apps/"+shop.ID+"/rotate-key", nil).Problem(403, "forbidden")
}
