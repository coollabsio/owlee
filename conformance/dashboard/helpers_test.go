package dashboard

import (
	"testing"
	"time"

	"github.com/coollabsio/owlee/conformance/harness"
)

const browser = "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_5) AppleWebKit/537.36 Chrome/128.0.0.0 Safari/537.36"

// errorAppWithEvent creates an error app in projectID and stores one event in it.
func errorAppWithEvent(t *testing.T, c *harness.Client, projectID, name string) {
	t.Helper()
	created := c.Post("/api/error-apps", map[string]any{"name": name, "platform": "php", "project_id": projectID}).Expect(200)
	c.S.Anon().Send(harness.Req{
		Method: "POST",
		Path:   "/api/" + created.Str("id") + "/store/",
		Body: map[string]any{
			"event_id": harness.RandomHex(16),
			"level":    "error",
			"platform": "php",
			"exception": map[string]any{"values": []any{map[string]any{
				"type":  "RuntimeException",
				"value": "disk full in " + name,
			}}},
		},
		Header: map[string]string{"authorization": "Sentry sentry_key=" + created.Str("publicKey") + ", sentry_version=7"},
	}).Expect(200)
}

func sum(t *testing.T, r *harness.Response, path string) float64 {
	t.Helper()
	total := 0.0
	for i := 0; i < r.Len(path); i++ {
		total += r.Num(path + "." + itoa(i))
	}
	return total
}

func monitorTotal(t *testing.T, r *harness.Response) float64 {
	t.Helper()
	total := 0.0
	for _, key := range []string{"up", "down", "degraded", "pending", "paused"} {
		total += r.Num("monitors." + key)
	}
	return total
}

// runCheck runs a manual check, waiting out a scheduler check of the same
// monitor that is already in flight.
func runCheck(t *testing.T, c *harness.Client, id string) *harness.Response {
	t.Helper()
	for i := 0; i < 50; i++ {
		r := c.Post("/api/monitors/"+id+"/checks", nil)
		if r.Status != 409 {
			return r.Expect(200)
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("monitor %s stayed busy", id)
	return nil
}

// settledDashboard reads the dashboard with the number of checks today of the
// always-up and always-down monitors. The scheduler also checks a new monitor,
// so the counts are read until a dashboard read on each side agrees.
func settledDashboard(t *testing.T, c *harness.Client, upID, downID string) (*harness.Response, float64, float64) {
	t.Helper()
	for i := 0; i < 50; i++ {
		before := c.Get("/api/dashboard").Expect(200)
		up, down := todayChecks(t, c, upID), todayChecks(t, c, downID)
		after := c.Get("/api/dashboard").Expect(200)
		if harness.JSONEqual(before.At("monitors"), after.At("monitors")) && up == todayChecks(t, c, upID) && down == todayChecks(t, c, downID) {
			return after, up, down
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("the dashboard did not settle")
	return nil, 0, 0
}

func todayChecks(t *testing.T, c *harness.Client, id string) float64 {
	t.Helper()
	m := c.Get("/api/monitors/" + id).Expect(200)
	return m.Num("bars." + itoa(m.Len("bars")-1) + ".total")
}
