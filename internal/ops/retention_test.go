package ops_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/apptest"
	"github.com/coollabsio/owlee/internal/ops"
	"github.com/coollabsio/owlee/internal/platform"
)

// insertIssue stores an issue with one event per timestamp in events.
func insertIssue(t *testing.T, env *apptest.Env, appID, title, lastSeen string, events ...string) string {
	t.Helper()
	issueID := platform.NewID().String()
	exec(t, env, "INSERT INTO issues (id, app_id, fingerprint, title, status, level, first_seen, last_seen, event_count) "+
		"VALUES ($1, $2, $3, $4, 'unresolved', 'error', $5, $5, $6)",
		issueID, appID, title, title, lastSeen, int64(len(events)))
	for _, timestamp := range events {
		eventID := unique()
		exec(t, env, "INSERT INTO events (id, app_id, issue_id, timestamp, level, title, payload) VALUES ($1, $2, $3, $4, 'error', $5, '{}')",
			eventID, appID, issueID, timestamp, title)
		exec(t, env, "INSERT INTO event_users (user_hash, event_id) VALUES ($1, $2)", unique(), eventID)
	}
	return issueID
}

func insertErrorApp(t *testing.T, env *apptest.Env, projectID platform.ID) string {
	t.Helper()
	appID := platform.NewID().String()
	exec(t, env, "INSERT INTO error_apps (id, project_id, name, slug, public_key, platform, created_at) VALUES ($1, $2, $3, $4, $5, 'node', $6)",
		appID, projectID, "Checkout", "checkout-"+unique(), unique(), "2026-01-01T00:00:00.000Z")
	return appID
}

func TestRetentionDropsIssuesWithoutEvents(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		appID := insertErrorApp(t, env, editor.ProjectID)
		recent := platform.Now().Time().Format("2006-01-02T15:04:05.000Z")
		old := "2000-01-01T00:00:00.000Z"
		insertIssue(t, env, appID, "expired failure", old, old)
		// Seen recently, its events removed some other way: stays.
		insertIssue(t, env, appID, "erased failure", recent)
		live := insertIssue(t, env, appID, "live failure", recent, old, recent)

		stats, err := ops.PruneBefore(context.Background(), env.App.DB, "2020-01-01T00:00:00.000Z", 0)
		if err != nil {
			t.Fatal(err)
		}
		if stats.ErrorEvents < 2 || stats.ErrorIssues < 1 {
			t.Fatalf("stats %+v", stats)
		}
		rows, err := env.App.DB.QueryContext(context.Background(), "SELECT title FROM issues WHERE app_id = $1 ORDER BY title", appID)
		if err != nil {
			t.Fatal(err)
		}
		var titles []string
		for rows.Next() {
			var title string
			if err := rows.Scan(&title); err != nil {
				t.Fatal(err)
			}
			titles = append(titles, title)
		}
		rows.Close()
		if fmt.Sprint(titles) != "[erased failure live failure]" {
			t.Fatalf("issues left: %v", titles)
		}
		if n := count(t, env, "SELECT CAST(COUNT(*) AS BIGINT) FROM events WHERE issue_id = $1", live); n != 1 {
			t.Fatalf("live issue keeps %d events, want 1", n)
		}
		if n := count(t, env, "SELECT CAST(COUNT(*) AS BIGINT) FROM event_users WHERE event_id IN (SELECT id FROM events WHERE app_id = $1 AND timestamp < '2020')", appID); n != 0 {
			t.Fatalf("%d event users of pruned events left", n)
		}
	})
}

func TestRetentionDeletesInBatches(t *testing.T) {
	env := apptest.New(t)
	editor := env.EditorSession(t)
	appID := insertErrorApp(t, env, editor.ProjectID)
	events := make([]string, 1001)
	for index := range events {
		events[index] = "2000-01-01T00:00:00.000Z"
	}
	insertIssue(t, env, appID, "flood", "2000-01-01T00:00:00.000Z", events...)
	stats, err := ops.PruneBefore(context.Background(), env.App.DB, "2020-01-01T00:00:00.000Z", 0)
	if err != nil {
		t.Fatal(err)
	}
	if stats != (ops.PruneStats{ErrorEvents: 1001, ErrorIssues: 1}) {
		t.Fatalf("stats %+v", stats)
	}
}

func TestPruneExpiredDeletesDeadSessionsAndUsedLinks(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		ctx := context.Background()
		editor := env.EditorSession(t)
		now := platform.Now().Millis()
		later, earlier := now+3_600_000, now-1
		for _, session := range []struct {
			label                   string
			idle, absolute, revoked int64
		}{
			{"revoked", later, later, now},
			{"idle", earlier, later, 0},
			{"absolute", later, earlier, 0},
		} {
			id := platform.NewID()
			if err := app.InsertSession(ctx, env.App.DB, id, platform.HashToken(unique()), editor.UserID,
				platform.FromMillis(now), platform.FromMillis(session.idle), platform.FromMillis(session.absolute)); err != nil {
				t.Fatal(err)
			}
			if session.revoked != 0 {
				exec(t, env, "UPDATE sessions SET revoked_at = $1 WHERE id = $2", session.revoked, id)
			}
		}
		for _, token := range []struct {
			expires int64
			used    any
		}{{later, now}, {earlier, nil}, {later, nil}} {
			exec(t, env, "INSERT INTO email_tokens (token_hash, purpose, email, user_id, expires_at, used_at, created_at) VALUES ($1, 'recovery', $2, $3, $4, $5, $6)",
				unique(), "editor@example.com", editor.UserID, token.expires, token.used, now)
		}
		errorApp := insertErrorApp(t, env, editor.ProjectID)
		hour := time.Now().Unix() / 3600 * 3600
		exec(t, env, "INSERT INTO error_hourly_usage (app_id, hour, count) VALUES ($1, $2, 5), ($1, $3, 7)",
			errorApp, hour, hour-9*86_400)

		if err := env.App.Hooks.PruneExpired(ctx); err != nil {
			t.Fatal(err)
		}
		if n := count(t, env, "SELECT CAST(COUNT(*) AS BIGINT) FROM sessions WHERE user_id = $1", editor.UserID); n != 1 {
			t.Fatalf("%d sessions left, want the signed-in one", n)
		}
		if n := count(t, env, "SELECT CAST(COUNT(*) AS BIGINT) FROM email_tokens WHERE user_id = $1", editor.UserID); n != 1 {
			t.Fatalf("%d email tokens left, want the unused one", n)
		}
		if n := count(t, env, "SELECT CAST(COUNT(*) AS BIGINT) FROM error_hourly_usage WHERE app_id = $1 AND hour = $2", errorApp, hour); n != 1 {
			t.Fatalf("this hour's usage is gone")
		}
		if n := count(t, env, "SELECT CAST(COUNT(*) AS BIGINT) FROM error_hourly_usage WHERE app_id = $1", errorApp); n != 1 {
			t.Fatalf("usage older than 8 days is kept")
		}
		status, _, _ := env.Do(t, &editor, "GET", "/api/dashboard", "")
		if status != 200 {
			t.Fatalf("the signed-in session was pruned: %d", status)
		}
	})
}

func TestPruneExpiredDeletesOldAuditEventsAndIngestUsage(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		ctx := context.Background()
		now := time.Now().UTC()
		day := func(days int) string { return now.AddDate(0, 0, -days).Format("2006-01-02") }
		auditAt := func(days int64) int64 { return now.UnixMilli() - days*86_400_000 }
		// The Postgres database is shared, so the rows of this test carry a mark.
		mark := "retention-" + unique()
		// More than one batch of old rows.
		for range 501 {
			exec(t, env, "INSERT INTO audit_events (id, action, resource_type, occurred_at) VALUES ($1, 'old', $2, $3)",
				platform.NewID().String(), mark, auditAt(366))
			exec(t, env, "INSERT INTO ingest_usage (kind, subject_id, day, count) VALUES ('error', $1, $2, 1)", mark+unique(), day(91))
		}
		exec(t, env, "INSERT INTO audit_events (id, action, resource_type, occurred_at) VALUES ($1, 'kept', $2, $3)",
			platform.NewID().String(), mark, auditAt(364))
		exec(t, env, "INSERT INTO ingest_usage (kind, subject_id, day, count) VALUES ('error', $1, $2, 1), ('analytics', $1, $3, 1)",
			mark, day(89), day(0))

		if err := env.App.Hooks.PruneExpired(ctx); err != nil {
			t.Fatal(err)
		}
		if n := count(t, env, "SELECT CAST(COUNT(*) AS BIGINT) FROM audit_events WHERE resource_type = $1", mark); n != 1 {
			t.Fatalf("%d audit events left, want the one from 364 days ago", n)
		}
		if n := count(t, env, "SELECT CAST(COUNT(*) AS BIGINT) FROM ingest_usage WHERE subject_id LIKE $1", mark+"%"); n != 2 {
			t.Fatalf("%d ingest usage rows left, want today's and the one from 89 days ago", n)
		}
	})
}
