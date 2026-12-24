package status_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/apptest"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/status"
)

// target is an HTTP endpoint whose status the test sets.
type target struct {
	URL    string
	status atomic.Int64
	hits   atomic.Int64
	delay  atomic.Int64
}

func newTarget(t *testing.T, code int) *target {
	t.Helper()
	out := &target{}
	out.status.Store(int64(code))
	listener := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		out.hits.Add(1)
		time.Sleep(time.Duration(out.delay.Load()))
		w.WriteHeader(int(out.status.Load()))
	}))
	t.Cleanup(listener.Close)
	out.URL = listener.URL + "/health?token=hidden"
	return out
}

func createMonitor(t *testing.T, env *apptest.Env, session *apptest.Session, name, url string, threshold int) platform.ID {
	t.Helper()
	monitor := post(t, env, session, "POST", "/api/monitors", fmt.Sprintf(
		`{"project_id":"%s","name":"%s","job_type":"http","url":"%s","interval_seconds":60,"timeout_ms":5000,"failure_threshold":%d}`,
		session.ProjectID, name, url, threshold), 201)
	id, err := platform.ParseID(monitor["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func detail(t *testing.T, env *apptest.Env, session *apptest.Session, id platform.ID) map[string]any {
	t.Helper()
	return post(t, env, session, "GET", "/api/monitors/"+id.String(), "", 200)
}

func execute(t *testing.T, env *apptest.Env, id platform.ID) {
	t.Helper()
	if err := status.Execute(context.Background(), env.App, id); err != nil {
		t.Fatal(err)
	}
}

func TestAMonitorGoesDownAfterTheThresholdAndRecovers(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		hook, hits := receiver(t)
		addChannel(t, env, &session, hook, "s3cret")
		api := newTarget(t, 200)
		id := createMonitor(t, env, &session, "API", api.URL, 2)
		if got := detail(t, env, &session, id); got["state"] != "up" || got["consecutive_failures"] != 0.0 || got["open_incident_id"] != nil {
			t.Fatalf("after the first check: %v", got)
		}

		api.status.Store(503)
		execute(t, env, id)
		got := detail(t, env, &session, id)
		if got["state"] != "up" || got["consecutive_failures"] != 1.0 || got["open_incident_id"] != nil {
			t.Fatalf("one failure under a threshold of 2: %v", got)
		}
		silent(t, hits, "one failure is not an outage")

		execute(t, env, id)
		got = detail(t, env, &session, id)
		incidentID, _ := got["open_incident_id"].(string)
		if got["state"] != "down" || got["consecutive_failures"] != 2.0 || incidentID == "" {
			t.Fatalf("two failures: %v", got)
		}
		down := received(t, hits)
		if down.Signature != "sha256="+status.SignBody("s3cret", []byte(down.Body)) {
			t.Fatalf("signature = %q", down.Signature)
		}
		var payload struct {
			Event   string `json:"event"`
			Monitor struct{ ID, Name, URL, State string }
			Check   struct {
				Status     string
				StatusCode int64 `json:"status_code"`
				Error      string
			}
			Incident struct{ ID, Title, Status, Impact string }
			Message  string
		}
		mustJSON(t, down.Body, &payload)
		wantURL := api.URL[:len(api.URL)-len("?token=hidden")]
		if payload.Event != "monitor.down" || payload.Monitor.ID != id.String() || payload.Monitor.URL != wantURL || payload.Monitor.State != "down" ||
			payload.Check.Status != "failure" || payload.Check.StatusCode != 503 || payload.Check.Error != "HTTP 503 is outside the 2xx range" ||
			payload.Incident.ID != incidentID || payload.Incident.Title != "API is down" || payload.Incident.Status != "investigating" || payload.Incident.Impact != "major" ||
			payload.Message != "Owlee recorded 2 consecutive failed checks for API. HTTP 503 is outside the 2xx range" {
			t.Fatalf("monitor.down payload = %s", down.Body)
		}

		execute(t, env, id)
		silent(t, hits, "a monitor that stays down alerts once")
		if got := detail(t, env, &session, id); got["consecutive_failures"] != 3.0 || got["open_incident_id"] != incidentID {
			t.Fatalf("third failure: %v", got)
		}

		api.status.Store(204)
		execute(t, env, id)
		got = detail(t, env, &session, id)
		if got["state"] != "up" || got["consecutive_failures"] != 0.0 || got["open_incident_id"] != nil {
			t.Fatalf("after recovery: %v", got)
		}
		mustJSON(t, received(t, hits).Body, &payload)
		if payload.Event != "monitor.recovered" || payload.Monitor.State != "up" || payload.Incident.ID != incidentID || payload.Incident.Status != "resolved" ||
			payload.Message != "Checks for API are succeeding again. This incident was resolved automatically." {
			t.Fatalf("monitor.recovered payload = %+v", payload)
		}
		incident := post(t, env, &session, "GET", "/api/incidents/"+incidentID, "", 200)
		updates := incident["updates"].([]any)
		if incident["status"] != "resolved" || incident["auto"] != true || incident["resolved_at"] == nil || len(updates) != 2 {
			t.Fatalf("incident = %v", incident)
		}
	})
}

func TestAMaintenanceWindowSkipsTheCheckAndKeepsTheState(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		api := newTarget(t, 200)
		id := createMonitor(t, env, &session, "API", api.URL, 1)
		page := post(t, env, &session, "POST", "/api/pages", fmt.Sprintf(
			`{"project_id":"%s","title":"Status","slug":"s-%s","monitor_ids":["%s"]}`, session.ProjectID, platform.NewID(), id), 201)
		now := platform.Now().Millis()
		post(t, env, &session, "POST", "/api/maintenances", fmt.Sprintf(
			`{"project_id":"%s","title":"Upgrade","message":"Database upgrade","page_id":"%s","monitor_ids":[],"starts_at":"%s","ends_at":"%s"}`,
			session.ProjectID, page["id"], platform.FromMillis(now-60_000), platform.FromMillis(now+60_000)), 201)

		api.status.Store(500)
		before := api.hits.Load()
		execute(t, env, id)
		got := detail(t, env, &session, id)
		recent := got["recent"].([]any)[0].(map[string]any)
		if api.hits.Load() != before || got["state"] != "up" || got["consecutive_failures"] != 0.0 || got["open_incident_id"] != nil ||
			recent["status"] != "maintenance" || recent["error"] != "Skipped during a maintenance window." || recent["latency_ms"] != 0.0 {
			t.Fatalf("check in a maintenance window: %v", got)
		}
	})
}

func TestADailyMaintenanceWindowSkipsTheCheckOfALaterDay(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		api := newTarget(t, 200)
		id := createMonitor(t, env, &session, "API", api.URL, 1)
		page := post(t, env, &session, "POST", "/api/pages", fmt.Sprintf(
			`{"project_id":"%s","title":"Status","slug":"s-%s","monitor_ids":["%s"]}`, session.ProjectID, platform.NewID(), id), 201)
		api.status.Store(500)
		now := platform.Now().Millis()
		window := func(repeat string, starts, ends int64) string {
			return fmt.Sprintf(`{"project_id":"%s","title":"Backup","message":"Nightly backup","page_id":"%s","monitor_ids":[],"starts_at":"%s","ends_at":"%s","repeat":"%s"}`,
				session.ProjectID, page["id"], platform.FromMillis(starts), platform.FromMillis(ends), repeat)
		}
		tooLong := post(t, env, &session, "POST", "/api/maintenances", window("daily", now, now+86_400_000), 422)
		if tooLong["fields"].(map[string]any)["ends_at"] != "A repeating window must end before it starts again." {
			t.Fatalf("a daily window of 24 hours: %v", tooLong)
		}

		created := post(t, env, &session, "POST", "/api/maintenances", window("daily", now-3*86_400_000-60_000, now-3*86_400_000+60_000), 201)
		if created["repeat"] != "daily" || created["active"] != true || created["starts_at"] != platform.FromMillis(now-60_000).String() {
			t.Fatalf("the window shows its run of today: %v", created)
		}
		before := api.hits.Load()
		execute(t, env, id)
		got := detail(t, env, &session, id)
		recent := got["recent"].([]any)[0].(map[string]any)
		if api.hits.Load() != before || got["state"] != "up" || recent["status"] != "maintenance" {
			t.Fatalf("check in the run of today: %v", got)
		}

		post(t, env, &session, "PUT", "/api/maintenances/"+created["id"].(string), window("daily", now-3*86_400_000+60_000, now-3*86_400_000+120_000), 200)
		execute(t, env, id)
		if got := detail(t, env, &session, id); got["recent"].([]any)[0].(map[string]any)["status"] != "failure" {
			t.Fatalf("check between two runs: %v", got)
		}
	})
}

func TestACheckOfAPausedMonitorIsRefused(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		id := createMonitor(t, env, &session, "API", newTarget(t, 200).URL, 1)
		post(t, env, &session, "POST", "/api/monitors/"+id.String()+"/active", `{"active":false}`, 200)
		err := status.Execute(context.Background(), env.App, id)
		if !app.Is(err, app.KindConflict) {
			t.Fatalf("check of a paused monitor: %v", err)
		}
		if err := status.Execute(context.Background(), env.App, platform.NewID()); !app.Is(err, app.KindNotFound) {
			t.Fatalf("check of a missing monitor: %v", err)
		}
	})
}

func checkCount(t *testing.T, env *apptest.Env, id platform.ID) int64 {
	t.Helper()
	var count int64
	if err := env.App.DB.QueryRowContext(context.Background(),
		"SELECT CAST(COUNT(*) AS BIGINT) FROM check_results WHERE monitor_id = $1", id.String()).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	for range 250 {
		if done() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal(what)
}

// The scheduler tests run on SQLite only: a shared Postgres holds one
// scheduler lock and the due monitors of every other test.
func TestATickRunsADueMonitorOnceAndMovesItsNextCheck(t *testing.T) {
	env := apptest.New(t)
	session := env.EditorSession(t)
	api := newTarget(t, 200)
	id := createMonitor(t, env, &session, "API", api.URL, 1)
	if checkCount(t, env, id) != 1 {
		t.Fatal("create did not run the first check")
	}
	ctx := context.Background()
	start := platform.Now()
	scheduler := status.NewScheduler(start)

	if err := scheduler.Tick(ctx, env.App, start); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if checkCount(t, env, id) != 1 {
		t.Fatal("a monitor was checked before its interval passed")
	}

	// The answer comes after every tick below, so only the claim keeps the
	// later ticks from starting the same check again.
	api.delay.Store(int64(300 * time.Millisecond))
	due := platform.FromMillis(start.Millis() + 61_000)
	for range 3 {
		if err := scheduler.Tick(ctx, env.App, due); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "the due check was not recorded", func() bool { return checkCount(t, env, id) >= 2 })
	time.Sleep(100 * time.Millisecond)
	if got := checkCount(t, env, id); got != 2 || api.hits.Load() != 2 {
		t.Fatalf("three ticks at one time ran %d checks with %d requests, want 1 more of each", got-1, api.hits.Load())
	}
	var next int64
	if err := env.App.DB.QueryRowContext(ctx, "SELECT next_check_at FROM monitors WHERE id = $1", id.String()).Scan(&next); err != nil {
		t.Fatal(err)
	}
	if next < start.Millis()+60_000 {
		t.Fatalf("next check at %d, want one interval after the check at %d", next, start.Millis())
	}
}

func TestOnlyTheLockOwnerSchedulesUntilTheLockExpires(t *testing.T) {
	env := apptest.New(t)
	session := env.EditorSession(t)
	id := createMonitor(t, env, &session, "API", newTarget(t, 200).URL, 1)
	ctx := context.Background()
	start := platform.Now()
	due := platform.FromMillis(start.Millis() + 61_000)
	if _, err := env.App.DB.ExecContext(ctx,
		"INSERT INTO scheduler_lock (id, owner, expires_at) VALUES (1, 'another-process', $1) "+
			"ON CONFLICT (id) DO UPDATE SET owner = EXCLUDED.owner, expires_at = EXCLUDED.expires_at", due.Millis()+30_000); err != nil {
		t.Fatal(err)
	}
	scheduler := status.NewScheduler(start)
	if err := scheduler.Tick(ctx, env.App, due); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	if checkCount(t, env, id) != 1 {
		t.Fatal("a process without the lock ran a check")
	}

	afterExpiry := platform.FromMillis(due.Millis() + 30_001)
	if err := scheduler.Tick(ctx, env.App, afterExpiry); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the new lock owner ran no check", func() bool { return checkCount(t, env, id) == 2 })
	var owner string
	if err := env.App.DB.QueryRowContext(ctx, "SELECT owner FROM scheduler_lock WHERE id = 1").Scan(&owner); err != nil || owner != env.App.SchedulerID {
		t.Fatalf("lock owner = %q, %v", owner, err)
	}
}

func TestAStoppedProcessGivesUpTheSchedulerLock(t *testing.T) {
	env := apptest.New(t)
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		status.Run(ctx, env.App)
	}()
	waitFor(t, "the process never took the scheduler lock", func() bool {
		var owner string
		err := env.App.DB.QueryRowContext(context.Background(), "SELECT owner FROM scheduler_lock WHERE id = 1").Scan(&owner)
		return err == nil && owner == env.App.SchedulerID
	})
	cancel()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after its context ended")
	}
	taken, err := status.TrySchedulerLock(context.Background(), env.App.DB, "next-process", platform.Now().Millis())
	if err != nil || !taken {
		t.Fatalf("the next process could not take the lock at once: %v, %v", taken, err)
	}
}

func TestRetentionRunsApartFromTheTickAndOnlyWithTheSchedulerLock(t *testing.T) {
	env := apptest.New(t)
	session := env.EditorSession(t)
	id := createMonitor(t, env, &session, "API", newTarget(t, 200).URL, 1)
	ctx := context.Background()
	start := platform.Now()
	old := start.Millis() - env.App.Config.Ingest.CheckRetentionDays*86_400_000 - 1_000
	if _, err := env.App.DB.ExecContext(ctx,
		"INSERT INTO check_results (id, monitor_id, status, latency_ms, region, checked_at) VALUES ($1, $2, 'success', 1, 'local', $3)",
		platform.NewID().String(), id.String(), old); err != nil {
		t.Fatal(err)
	}
	var expired atomic.Int64
	env.App.Hooks.PruneExpired = func(context.Context) error {
		expired.Add(1)
		return nil
	}
	stale := func() int64 {
		t.Helper()
		var n int64
		if err := env.App.DB.QueryRowContext(ctx,
			"SELECT CAST(COUNT(*) AS BIGINT) FROM check_results WHERE checked_at = $1", old).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	if err := status.NewScheduler(start).Tick(ctx, env.App, start); err != nil {
		t.Fatal(err)
	}
	if stale() != 1 || expired.Load() != 0 {
		t.Fatalf("a tick pruned: %d old checks left, hook ran %d times", stale(), expired.Load())
	}

	// Another process holds the lock.
	if _, err := env.App.DB.ExecContext(ctx, "UPDATE scheduler_lock SET owner = 'other', expires_at = $1", start.Millis()+30_000); err != nil {
		t.Fatal(err)
	}
	if status.GuardedRetain(ctx, env.App, start) || stale() != 1 || expired.Load() != 0 {
		t.Fatalf("retention ran without the lock: %d old checks left, hook ran %d times", stale(), expired.Load())
	}

	later := platform.FromMillis(start.Millis() + 31_000)
	if !status.GuardedRetain(ctx, env.App, later) {
		t.Fatal("retention did not run after the other lock expired")
	}
	if stale() != 0 || expired.Load() != 1 {
		t.Fatalf("%d old checks left, hook ran %d times", stale(), expired.Load())
	}
}

func TestPruneDeletesOldCheckResultsInBatches(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		id := createMonitor(t, env, &session, "API", newTarget(t, 200).URL, 1)
		ctx := context.Background()
		// More than two batches. The Postgres database is shared, so the rows
		// are older than any other test's, and only they are pruned.
		if _, err := env.App.DB.ExecContext(ctx,
			"WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 1201) "+
				"INSERT INTO check_results (id, monitor_id, status, latency_ms, region, checked_at) "+
				"SELECT $1 || '-' || i, $1, 'success', 1, 'local', 1 FROM n", id.String()); err != nil {
			t.Fatal(err)
		}
		if err := status.Prune(ctx, env.App.DB, 2); err != nil {
			t.Fatal(err)
		}
		var left int64
		if err := env.App.DB.QueryRowContext(ctx,
			"SELECT CAST(COUNT(*) AS BIGINT) FROM check_results WHERE monitor_id = $1 AND checked_at = 1", id.String()).Scan(&left); err != nil || left != 0 {
			t.Fatalf("%d old check results left, %v", left, err)
		}
	})
}

func TestRetentionGoesOnAfterAStepFails(t *testing.T) {
	env := apptest.New(t)
	ctx := context.Background()
	// Deleting check results fails while the table has another name.
	if _, err := env.App.DB.ExecContext(ctx, "ALTER TABLE check_results RENAME TO check_results_away"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { env.App.DB.ExecContext(ctx, "ALTER TABLE check_results_away RENAME TO check_results") })
	var expired atomic.Int64
	env.App.Hooks.PruneExpired = func(context.Context) error {
		expired.Add(1)
		return nil
	}
	if !status.GuardedRetain(ctx, env.App, platform.Now()) || expired.Load() != 1 {
		t.Fatalf("after a failed step the hook ran %d times", expired.Load())
	}
}

func TestRetentionRunsAgainAfterARunThatPanics(t *testing.T) {
	env := apptest.New(t)
	var runs atomic.Int64
	env.App.Hooks.PruneExpired = func(context.Context) error {
		if runs.Add(1) == 1 {
			panic("retention exploded")
		}
		return nil
	}
	ctx := context.Background()
	if status.GuardedRetain(ctx, env.App, platform.Now()) {
		t.Fatal("a run that panicked counts as done")
	}
	if !status.GuardedRetain(ctx, env.App, platform.Now()) || runs.Load() != 2 {
		t.Fatalf("the hook ran %d times", runs.Load())
	}
}

// Alerts go out apart from the tick: a slow channel must not keep the tick
// from claiming due monitors or from renewing the scheduler lock.
func TestASlowChannelDoesNotHoldUpTheTick(t *testing.T) {
	env := apptest.New(t)
	session := env.EditorSession(t)
	slow := newTarget(t, 204)
	slow.delay.Store(int64(3 * time.Second))
	addChannel(t, env, &session, slow.URL, "")
	_, token, monitors := agentWithChecks(t, env, &session, "vpc-eu", "Main DB", "Cache")
	for _, monitor := range monitors {
		agentSuccess(t, env, token, monitor)
	}
	api := newTarget(t, 200)
	id := createMonitor(t, env, &session, "API", api.URL, 1)

	scheduler := status.NewScheduler(platform.FromMillis(0))
	due := platform.FromMillis(platform.Now().Millis() + status.AgentGraceMs + 61_000)
	began := time.Now()
	if err := scheduler.Tick(context.Background(), env.App, due); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took > time.Second {
		t.Fatalf("a tick that took two agent monitors down took %s", took)
	}
	waitFor(t, "the due monitor was not checked", func() bool { return checkCount(t, env, id) >= 2 })
	waitFor(t, "the two alerts were not sent side by side", func() bool { return slow.hits.Load() == 2 })
}
