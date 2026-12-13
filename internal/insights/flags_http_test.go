package insights_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/apptest"
	"github.com/coollabsio/owlee/internal/insights"
)

func checkoutFlag(key string) m {
	return m{
		"key":         key,
		"description": "New checkout",
		"active":      true,
		"conditions": []any{
			m{"properties": []any{m{"key": "plan", "operator": "exact", "value": []string{"pro"}}}, "rollout_percentage": 100, "variant": "test"},
			m{"properties": []any{}, "rollout_percentage": nil, "variant": nil},
		},
		"variants": []any{m{"key": "control", "rollout_percentage": 100}, m{"key": "test", "rollout_percentage": 0}},
		"payloads": m{"test": m{"color": "green"}},
	}
}

// flagsOf posts to /api/posthog/flags and returns the answer.
func flagsOf(t *testing.T, env *apptest.Env, body m, headers ...string) map[string]any {
	t.Helper()
	got := expect(t, call(t, env, nil, "POST", "/api/posthog/flags/?v=2", body, headers...), 200)
	if got.header.Get("Cache-Control") != "no-store" || got.header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("headers: %v", got.header)
	}
	return got.object(t)
}

func TestFlagsAreManagedPerSite(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		outsider := env.EditorSession(t)
		site := createSite(t, env, &editor, unique("flags")+".test")
		siteID := site["id"].(string)
		base := "/api/sites/" + siteID + "/flags"

		created := expect(t, call(t, env, &editor, "POST", base, checkoutFlag("new-checkout")), 201).object(t)
		flagID := created["id"].(string)
		createdAt := created["created_at"].(float64)
		if now := float64(time.Now().Unix()); createdAt < now-60 || createdAt > now+60 || created["updated_at"] != createdAt {
			t.Fatalf("created_at %v is not unix seconds", createdAt)
		}
		delete(created, "created_at")
		delete(created, "updated_at")
		equal(t, created, m{
			"id": flagID, "site_id": siteID, "key": "new-checkout", "description": "New checkout", "active": true,
			"conditions": []any{
				m{"properties": []any{m{"key": "plan", "operator": "exact", "value": []string{"pro"}}}, "rollout_percentage": 100, "variant": "test"},
				m{"properties": []any{}, "rollout_percentage": nil, "variant": nil},
			},
			"variants": []any{m{"key": "control", "rollout_percentage": 100}, m{"key": "test", "rollout_percentage": 0}},
			"payloads": m{"test": m{"color": "green"}}, "version": 1, "last_called_at": nil, "calls": []any{},
		})

		duplicate := expect(t, call(t, env, &editor, "POST", base, checkoutFlag("new-checkout")), 409)
		equal(t, duplicate.object(t)["detail"], "The site has a flag with this key.")
		invalid := expect(t, call(t, env, &editor, "POST", base, m{"key": "x y", "active": true, "conditions": []any{m{}}}), 422)
		equal(t, invalid.object(t)["fields"], m{"key": "Use 1 to 200 characters of A-Z, a-z, 0-9, _ and -."})
		unknown := checkoutFlag("unknown-operator")
		unknown["conditions"] = []any{m{"properties": []any{m{"key": "plan", "operator": "contains", "value": "pro"}}}}
		if problem := expect(t, call(t, env, &editor, "POST", base, unknown), 422).body; !strings.Contains(problem, "unknown variant `contains`") {
			t.Fatalf("unknown operator: %s", problem)
		}
		expect(t, call(t, env, &editor, "POST", base, m{"key": "kill-switch", "active": false, "conditions": []any{m{}}}), 201)

		changed := checkoutFlag("checkout-v2")
		changed["active"] = false
		updated := expect(t, call(t, env, &editor, "PUT", base+"/"+flagID, changed), 200).object(t)
		if updated["version"] != 2.0 || updated["key"] != "checkout-v2" || updated["active"] != false {
			t.Fatalf("updated: %v", updated)
		}
		expect(t, call(t, env, &editor, "PUT", base+"/"+flagID, checkoutFlag("kill-switch")), 409)
		listed := expect(t, call(t, env, &editor, "GET", base, nil), 200)
		equal(t, ids(t, listed), []string{flagID, row(t, listed, "key", "kill-switch")["id"].(string)})

		for _, request := range []struct {
			method, path string
			body         any
		}{
			{"GET", base, nil},
			{"POST", base, checkoutFlag("stolen")},
			{"PUT", base + "/" + flagID, checkoutFlag("stolen")},
			{"DELETE", base + "/" + flagID, nil},
		} {
			got := expect(t, call(t, env, &outsider, request.method, request.path, request.body), 404)
			equal(t, got.object(t)["code"], "not_found")
		}
		// Another site's flag id is not this site's.
		other := createSite(t, env, &editor, unique("other")+".test")
		expect(t, call(t, env, &editor, "DELETE", "/api/sites/"+other["id"].(string)+"/flags/"+flagID, nil), 404)

		var audits int64
		expect(t, call(t, env, &editor, "DELETE", base+"/"+flagID, nil), 204)
		expect(t, call(t, env, &editor, "DELETE", base+"/"+flagID, nil), 404)
		if err := env.App.DB.QueryRowContext(context.Background(),
			"SELECT CAST(COUNT(*) AS BIGINT) FROM audit_events WHERE resource_id = $1 AND action IN ('flag.created', 'flag.updated', 'flag.deleted')",
			flagID).Scan(&audits); err != nil || audits != 3 {
			t.Fatalf("audit rows %d: %v", audits, err)
		}
	})
}

func TestFlagsAnswerPostHogSDKs(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		// Every request comes from one address.
		env.App.Limits.AnalyticsIP = app.PerMinute(60, 1000)
		domain := unique("sdk") + ".test"
		site := createSite(t, env, &editor, domain)
		token := site["public_id"].(string)
		base := "/api/sites/" + site["id"].(string) + "/flags"
		config := func() any {
			return expect(t, call(t, env, nil, "GET", "/api/posthog/array/"+token+"/config", nil), 200).object(t)["hasFeatureFlags"]
		}
		equal(t, config(), false)
		// An inactive flag is left out of the answer.
		expect(t, call(t, env, &editor, "POST", base, m{"key": "off", "active": false, "conditions": []any{m{}}}), 201)
		equal(t, config(), false)
		expect(t, call(t, env, &editor, "POST", base, checkoutFlag("checkout")), 201)
		expect(t, call(t, env, &editor, "POST", base, m{
			"key": "beta", "active": true, "conditions": []any{m{"properties": []any{m{"key": "beta", "operator": "is_set"}}}},
			"payloads": m{"true": []int{1, 2}},
		}), 201)
		equal(t, config(), true)

		answer := flagsOf(t, env, m{"token": token, "distinct_id": "user-1", "person_properties": m{"plan": "PRO"}})
		equal(t, answer["featureFlags"], m{"beta": false, "checkout": "test"})
		equal(t, answer["featureFlagPayloads"], m{"checkout": `{"color":"green"}`})
		equal(t, answer["errorsWhileComputingFlags"], false)
		detail := answer["flags"].(map[string]any)["checkout"].(map[string]any)
		metadata := detail["metadata"].(map[string]any)
		if id, ok := metadata["id"].(float64); !ok || id != float64(int64(id)) || id < 0 || id >= 1<<31 {
			t.Fatalf("metadata id %v", metadata["id"])
		}
		delete(metadata, "id")
		equal(t, detail, m{
			"key": "checkout", "enabled": true, "variant": "test",
			"reason":   m{"code": "condition_match", "condition_index": 0, "description": "Matched condition set 1"},
			"metadata": m{"version": 1, "payload": `{"color":"green"}`, "description": "New checkout"},
		})
		equal(t, answer["flags"].(map[string]any)["beta"].(map[string]any)["reason"],
			m{"code": "no_condition_match", "condition_index": nil, "description": "No matching condition set"})

		free := flagsOf(t, env, m{"api_key": token, "distinct_id": "user-1", "person_properties": m{"plan": "free", "beta": "yes"}})
		equal(t, free["featureFlags"], m{"beta": true, "checkout": "control"})
		equal(t, free["featureFlagPayloads"], m{"beta": "[1,2]"})

		only := flagsOf(t, env, m{"token": token, "distinct_id": "user-1", "flag_keys_to_evaluate": []string{"beta", "nope"}})
		equal(t, only["featureFlags"], m{"beta": false})

		missing := expect(t, call(t, env, nil, "POST", "/api/posthog/flags", m{"token": token}), 422).object(t)
		equal(t, missing["fields"], m{"distinct_id": "distinct_id is missing."})
		unknown := expect(t, call(t, env, nil, "POST", "/api/posthog/flags", m{"token": "pub_nope", "distinct_id": "u"}), 422).object(t)
		equal(t, unknown["fields"], m{"api_key": "Unknown project token."})
		expect(t, call(t, env, nil, "GET", "/api/posthog/flags", nil), 422)

		// Cookieless: the same client always gets the same bucket, and the
		// sentinel is never hashed as itself.
		expect(t, call(t, env, &editor, "POST", base, m{
			"key": "split", "active": true, "conditions": []any{m{}},
			"variants": []any{m{"key": "a", "rollout_percentage": 50}, m{"key": "b", "rollout_percentage": 50}},
		}), 201)
		value := func(agent string) any {
			return flagsOf(t, env, m{"token": token, "distinct_id": "$posthog_cookieless"}, "User-Agent", agent)["featureFlags"].(map[string]any)["split"]
		}
		seen := map[any]bool{}
		for i := range 16 {
			agent := browser + " client/" + string(rune('a'+i))
			first := value(agent)
			if again := value(agent); again != first {
				t.Fatalf("%s: %v then %v", agent, first, again)
			}
			seen[first] = true
		}
		if !seen["a"] || !seen["b"] {
			t.Fatalf("16 clients all got %v", seen)
		}
	})
}

func TestFeatureFlagCalledEventsAreCounted(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		domain := unique("calls") + ".test"
		site := createSite(t, env, &editor, domain)
		base := "/api/sites/" + site["id"].(string) + "/flags"
		expect(t, call(t, env, &editor, "POST", base, checkoutFlag("checkout")), 201)
		called := func(key string, response any) m {
			return m{"event": "$feature_flag_called", "properties": m{"$feature_flag": key, "$feature_flag_response": response}}
		}
		expect(t, call(t, env, nil, "POST", "/api/posthog/batch/", m{"api_key": site["public_id"], "batch": []any{
			called("checkout", "test"), called("checkout", "test"), called("checkout", false), called("unknown", true),
		}}, "Origin", "https://"+domain), 200)

		flag := row(t, expect(t, call(t, env, &editor, "GET", base, nil), 200), "key", "checkout")
		equal(t, flag["calls"], []any{m{"value": "test", "count": 2}, m{"value": "false", "count": 1}})
		if at, ok := flag["last_called_at"].(float64); !ok || at < float64(time.Now().Unix()-60) {
			t.Fatalf("last_called_at = %v", flag["last_called_at"])
		}
		var rows, events int64
		ctx := context.Background()
		if err := env.App.DB.QueryRowContext(ctx, "SELECT CAST(COUNT(*) AS BIGINT) FROM insight_flag_calls c JOIN insight_flags f ON f.id = c.flag_id WHERE f.site_id = $1",
			site["id"]).Scan(&rows); err != nil {
			t.Fatal(err)
		}
		if err := env.App.DB.QueryRowContext(ctx, "SELECT CAST(COUNT(*) AS BIGINT) FROM insight_events WHERE site_id = $1", site["id"]).Scan(&events); err != nil {
			t.Fatal(err)
		}
		if rows != 2 || events != 0 {
			t.Fatalf("%d counter rows, %d events stored", rows, events)
		}

		// The counters go with the analytics rows of their day.
		if _, err := env.App.DB.ExecContext(ctx, "UPDATE insight_flag_calls SET day = 0 WHERE flag_id = $1", flag["id"]); err != nil {
			t.Fatal(err)
		}
		if _, err := insights.PruneAnalytics(ctx, env.App.DB, 2000); err != nil {
			t.Fatal(err)
		}
		flag = row(t, expect(t, call(t, env, &editor, "GET", base, nil), 200), "key", "checkout")
		equal(t, []any{flag["calls"], flag["last_called_at"]}, []any{[]any{}, nil})
	})
}

func TestFlagDefinitionsNeedAFlagsToken(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		site := createSite(t, env, &editor, unique("defs")+".test")
		token := site["public_id"].(string)
		base := "/api/sites/" + site["id"].(string) + "/flags"
		flag := expect(t, call(t, env, &editor, "POST", base, checkoutFlag("checkout")), 201).object(t)
		expect(t, call(t, env, &editor, "POST", base, m{"key": "off", "active": false, "conditions": []any{m{"rollout_percentage": 10}}}), 201)

		path := "/api/posthog/flags/definitions?token=" + token
		expect(t, call(t, env, nil, "GET", path, nil), 401)
		expect(t, call(t, env, nil, "GET", path, nil, "Authorization", "Bearer owl_unknown"), 401)
		insights := apiToken(t, env, &editor, `["insights:read"]`, "")
		equal(t, expect(t, withToken(t, env, insights, "GET", path, nil), 403).object(t)["code"], "missing_scope")
		read := apiToken(t, env, &editor, `["flags:read"]`, "")
		expect(t, withToken(t, env, read, "GET", "/api/posthog/flags/definitions?token=pub_nope", nil), 404)
		hidden := apiToken(t, env, &editor, `["flags:read"]`, limitedTo(addProject(t, env, &editor, "Other")))
		expect(t, withToken(t, env, hidden, "GET", path, nil), 404)

		got := expect(t, withToken(t, env, read, "GET", path, nil), 200)
		body := got.object(t)
		equal(t, body["group_type_mapping"], m{})
		equal(t, body["cohorts"], m{})
		definitions := body["flags"].([]any)
		if len(definitions) != 2 {
			t.Fatalf("%d definitions", len(definitions))
		}
		checkout := definitions[0].(map[string]any)
		delete(checkout, "id")
		equal(t, checkout, m{
			"key": "checkout", "name": "New checkout", "active": true, "deleted": false, "ensure_experience_continuity": false, "version": 1,
			"filters": m{
				"groups": []any{
					m{"properties": []any{m{"key": "plan", "operator": "exact", "value": []string{"pro"}, "type": "person"}}, "rollout_percentage": 100, "variant": "test"},
					m{"properties": []any{}, "rollout_percentage": nil, "variant": nil},
				},
				"multivariate":                 m{"variants": []any{m{"key": "control", "rollout_percentage": 100}, m{"key": "test", "rollout_percentage": 0}}},
				"payloads":                     m{"test": `{"color":"green"}`},
				"aggregation_group_type_index": nil,
			},
		})
		equal(t, definitions[1].(map[string]any)["active"], false)

		etag := got.header.Get("ETag")
		if !strings.HasPrefix(etag, `"`) || len(etag) != 34 {
			t.Fatalf("ETag %q", etag)
		}
		for _, older := range []string{"/api/posthog/api/feature_flag/local_evaluation/?token=" + token, path} {
			same := call(t, env, nil, "GET", older, nil, "Authorization", "Bearer "+read, "If-None-Match", etag)
			if same.status != 304 || same.body != "" {
				t.Fatalf("%s: %d %q", older, same.status, same.body)
			}
		}
		expect(t, call(t, env, &editor, "PUT", base+"/"+flag["id"].(string), checkoutFlag("checkout-v2")), 200)
		changed := expect(t, call(t, env, nil, "GET", path, nil, "Authorization", "Bearer "+read, "If-None-Match", etag), 200)
		if changed.header.Get("ETag") == etag {
			t.Fatal("the ETag did not change with the flag")
		}
	})
}

// An SDK that sends a batch again sends the same event uuids. Each counts once.
func TestAResentFeatureFlagCalledEventCountsOnce(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		domain := unique("resent") + ".test"
		site := createSite(t, env, &editor, domain)
		base := "/api/sites/" + site["id"].(string) + "/flags"
		expect(t, call(t, env, &editor, "POST", base, checkoutFlag("checkout")), 201)
		called := func(uuid string) m {
			return m{"event": "$feature_flag_called", "uuid": uuid,
				"properties": m{"$feature_flag": "checkout", "$feature_flag_response": "test"}}
		}
		batch := m{"api_key": site["public_id"], "batch": []any{
			called("0190a5b0-0000-7000-8000-000000000001"), called("0190a5b0-0000-7000-8000-000000000002"),
		}}
		for range 2 {
			expect(t, call(t, env, nil, "POST", "/api/posthog/batch/", batch, "Origin", "https://"+domain), 200)
		}
		flag := row(t, expect(t, call(t, env, &editor, "GET", base, nil), 200), "key", "checkout")
		equal(t, flag["calls"], []any{m{"value": "test", "count": 2}})

		// The uuids go with the analytics rows of their day.
		ctx := context.Background()
		if _, err := env.App.DB.ExecContext(ctx, "UPDATE insight_flag_call_events SET day = 0 WHERE flag_id = $1", flag["id"]); err != nil {
			t.Fatal(err)
		}
		if _, err := insights.PruneAnalytics(ctx, env.App.DB, 2000); err != nil {
			t.Fatal(err)
		}
		var uuids int64
		if err := env.App.DB.QueryRowContext(ctx, "SELECT CAST(COUNT(*) AS BIGINT) FROM insight_flag_call_events WHERE flag_id = $1",
			flag["id"]).Scan(&uuids); err != nil {
			t.Fatal(err)
		}
		if uuids != 0 {
			t.Fatalf("%d uuids left after the prune", uuids)
		}
	})
}

// flagCallSite is a site with the variant flag "checkout" and the boolean
// flag "beta", a way to send `$feature_flag_called` events to it, and the
// counts of a flag's values.
type flagCallSite struct {
	site  map[string]any
	send  func(status int, agent string, events ...any)
	calls func(key string) any
}

func newFlagCallSite(t *testing.T, env *apptest.Env, editor *apptest.Session) flagCallSite {
	domain := unique("flagcheck") + ".test"
	site := createSite(t, env, editor, domain)
	base := "/api/sites/" + site["id"].(string) + "/flags"
	expect(t, call(t, env, editor, "POST", base, checkoutFlag("checkout")), 201)
	expect(t, call(t, env, editor, "POST", base, m{"key": "beta", "active": true, "conditions": []any{m{"rollout_percentage": 50}}}), 201)
	return flagCallSite{
		site: site,
		send: func(status int, agent string, events ...any) {
			t.Helper()
			expect(t, call(t, env, nil, "POST", "/api/posthog/batch/", m{"api_key": site["public_id"], "batch": events},
				"Origin", "https://"+domain, "User-Agent", agent), status)
		},
		calls: func(key string) any {
			return row(t, expect(t, call(t, env, editor, "GET", base, nil), 200), "key", key)["calls"]
		},
	}
}

func flagCalled(key string, response any) m {
	return m{"event": "$feature_flag_called", "properties": m{"$feature_flag": key, "$feature_flag_response": response}}
}

// A `$feature_flag_called` event counts only a value its flag can have:
// true or false for a flag without variants, else false or a variant key.
func TestFeatureFlagCalledEventsCountOnlyValuesOfTheFlag(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		flags := newFlagCallSite(t, env, &editor)
		flags.send(200, browser, flagCalled("checkout", "test"), flagCalled("checkout", false), flagCalled("beta", true),
			flagCalled("beta", false), flagCalled("checkout", "junk-0"), flagCalled("checkout", true), flagCalled("checkout", "true"),
			flagCalled("beta", "test"), flagCalled("beta", "junk-1"), flagCalled("unknown", true), flagCalled("checkout", 1))
		equal(t, flags.calls("checkout"), []any{m{"value": "false", "count": 1}, m{"value": "test", "count": 1}})
		equal(t, flags.calls("beta"), []any{m{"value": "false", "count": 1}, m{"value": "true", "count": 1}})
	})
}

func TestFeatureFlagCalledEventsOfABotAreNotCounted(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		flags := newFlagCallSite(t, env, &editor)
		bot := "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)"
		flags.send(200, bot, flagCalled("beta", true), flagCalled("beta", true))
		equal(t, flags.calls("beta"), []any{})
	})
}

func TestFeatureFlagCalledEventsUseTheDailyQuota(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		flags := newFlagCallSite(t, env, &editor)
		expect(t, call(t, env, &editor, "PUT", "/api/sites/"+flags.site["id"].(string)+"/quota", m{"daily_quota": 2}), 200)
		flags.send(200, browser, flagCalled("beta", true), flagCalled("beta", true), flagCalled("beta", true))
		flags.send(429, browser, flagCalled("beta", true))
		equal(t, flags.calls("beta"), []any{m{"value": "true", "count": 2}})
	})
}

func TestFeatureFlagCalledEventsUseTheSiteBucket(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		env.App.Limits.AnalyticsSite = app.PerMinute(1, 2)
		editor := env.EditorSession(t)
		flags := newFlagCallSite(t, env, &editor)
		flags.send(200, browser, flagCalled("beta", false), flagCalled("beta", false), flagCalled("beta", false))
		flags.send(429, browser, flagCalled("beta", false))
		equal(t, flags.calls("beta"), []any{m{"value": "false", "count": 2}})
	})
}
