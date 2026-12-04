package flow

import (
	"strings"
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
)

// A browser reads `127.1`, `0x7f.0.0.1`, and `2130706433` as 127.0.0.1, `\`
// as `/`, and sends a space in the query as `%20`. A check reads the URL the
// same way, so these monitors are up and stay up.
func TestChecksReadURLsAsABrowserDoes(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	ada := s.Owner()
	address := healthServer(t)
	port := address[strings.LastIndexByte(address, ':')+1:]
	for _, url := range []string{
		"http://127.1:" + port + "/health",
		"http://0x7f.0.0.1:" + port + "/health?a=b c",
		"http://2130706433:" + port + `\health`,
	} {
		ada.Post("/api/monitors/test", map[string]any{
			"project_id": ada.Project, "name": "Try", "job_type": "http", "url": url, "timeout_ms": 2000,
		}).Expect(200).Eq("status", "success").Eq("status_code", 200).Eq("error", nil)
		id := ada.Post("/api/monitors", map[string]any{
			"project_id": ada.Project, "name": "API", "job_type": "http", "url": url,
			"timeout_ms": 2000, "failure_threshold": 1,
		}).Expect(201).Eq("state", "up").Eq("url", url).Str("id")
		ada.Post("/api/monitors/"+id+"/checks", nil).Expect(200)
		ada.Get("/api/monitors/"+id).Expect(200).Eq("state", "up").Eq("recent.0.status", "success").Eq("recent.0.error", nil)
	}
}
