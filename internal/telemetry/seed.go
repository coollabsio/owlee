package telemetry

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// SampleRequests writes a short request history and returns the last failed
// trace so the demo error and replay can link to it.
func SampleRequests(ctx context.Context, a *app.App, project platform.ID, now platform.TimestampMillis) (string, error) {
	s := source{name: "Demo checkout", projectID: project.String()}
	err := a.DB.QueryRowContext(ctx, "SELECT id,daily_quota FROM telemetry_sources WHERE project_id=$1 AND name=$2 AND deleted_at IS NULL", project, s.name).Scan(&s.id, &s.dailyQuota)
	if errors.Is(err, sql.ErrNoRows) {
		token, hint := newToken()
		s.id = platform.NewID().String()
		_, err = a.DB.ExecContext(ctx, "INSERT INTO telemetry_sources (id,project_id,name,token_hash,token_hint,created_at) VALUES ($1,$2,$3,$4,$5,$6)", s.id, project, s.name, platform.HashToken(token), hint, now.Millis()-900000)
	}
	if err != nil {
		return "", err
	}
	var logs []logRow
	var spans []spanRow
	var failed string
	for i := range 24 {
		trace := strings.ReplaceAll(platform.NewID().String(), "-", "")
		start := now.Millis() - int64(24-i)*30000
		duration := int64(80 + i*13)
		method, route, code := "POST", "/checkout", int64(200)
		msg, level, status := "Order confirmed", LevelInfo, statusOK
		if i%6 == 5 {
			msg, level, status, code, duration = "Payment gateway timed out", LevelError, statusError, 504, 1450
			failed = trace
		} else if i%3 == 0 {
			msg, level = "Payment confirmed after retry", LevelWarn
		}
		root := spanRow{traceID: trace, spanID: "0000000000000001", service: "checkout", environment: "demo", host: "web-01",
			name: "POST /checkout", kind: kindServer, startUs: start * 1000, durationUs: duration * 1000, status: status, isEntry: true,
			httpMethod: &method, httpRoute: &route, httpStatus: &code, attributesJSON: `{"region":"eu"}`, attributes: []attributePair{{"region", "eu"}},
			eventsJSON: "[]", linksJSON: "[]", resourceJSON: `{"deployment.environment":"demo"}`}
		child := root
		pay := "/payments"
		child.parentSpanID, child.spanID = root.spanID, "0000000000000002"
		child.service, child.host, child.name, child.httpRoute = "payments", "api-01", "POST /payments", &pay
		child.startUs += 15000
		child.durationUs -= 30000
		if status == statusError {
			child.statusMessage = msg
		}
		spans = append(spans, root, child)
		order := fmt.Sprintf("DEMO-%04d", 1000+i)
		log := logRow{timeMs: start, level: LevelInfo, severityText: "INFO", service: root.service, host: root.host, environment: "demo",
			body: "Processing order " + order, traceID: &trace, spanID: &root.spanID, attributes: []attributePair{{"order", order}},
			attributesJSON: fmt.Sprintf(`{"order":"%s"}`, order), resourceJSON: root.resourceJSON}
		logs = append(logs, log)
		log.timeMs += duration - 15
		log.service, log.host, log.spanID = child.service, child.host, &child.spanID
		log.level, log.severityText, log.body = level, strings.ToUpper(level.String()), msg
		logs = append(logs, log)
	}
	for _, b := range []batch{{traces: true, spans: spans}, {logs: logs}} {
		n, err := write(ctx, a, &s, &b)
		if err != nil {
			return "", err
		}
		if n != b.len() {
			return "", fmt.Errorf("demo telemetry quota reached after %d records", n)
		}
	}
	return failed, nil
}
