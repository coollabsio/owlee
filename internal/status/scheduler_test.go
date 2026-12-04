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

func TestTheSchedulerPrunesOnItsFirstTickAndThenHourly(t *testing.T) {
	env := apptest.New(t)
	session := env.EditorSession(t)
	id := createMonitor(t, env, &session, "API", newTarget(t, 200).URL, 1)
	ctx := context.Background()
	start := platform.Now()
	old := start.Millis() - env.App.Config.Ingest.CheckRetentionDays*86_400_000 - 1_000
	insertOld := func() {
		t.Helper()
		if _, err := env.App.DB.ExecContext(ctx,
			"INSERT INTO check_results (id, monitor_id, status, latency_ms, region, checked_at) VALUES ($1, $2, 'success', 1, 'local', $3)",
			platform.NewID().String(), id.String(), old); err != nil {
			t.Fatal(err)
		}
	}
	var expired atomic.Int64
	env.App.Hooks.PruneExpired = func(context.Context) error {
		expired.Add(1)
		return nil
	}
	scheduler := status.NewScheduler(start)

	insertOld()
	if err := scheduler.Tick(ctx, env.App, start); err != nil {
		t.Fatal(err)
	}
	if checkCount(t, env, id) != 1 || expired.Load() != 1 {
		t.Fatalf("first tick: %d checks left, hook ran %d times", checkCount(t, env, id), expired.Load())
	}

	insertOld()
	if err := scheduler.Tick(ctx, env.App, platform.FromMillis(start.Millis()+3_599_000)); err != nil {
		t.Fatal(err)
	}
	if expired.Load() != 1 {
		t.Fatal("pruned again within the hour")
	}
	if err := scheduler.Tick(ctx, env.App, platform.FromMillis(start.Millis()+3_600_000)); err != nil {
		t.Fatal(err)
	}
	if expired.Load() != 2 {
		t.Fatalf("after an hour the hook ran %d times, want 2", expired.Load())
	}
	var stale int64
	if err := env.App.DB.QueryRowContext(ctx,
		"SELECT CAST(COUNT(*) AS BIGINT) FROM check_results WHERE monitor_id = $1 AND checked_at = $2", id.String(), old).Scan(&stale); err != nil || stale != 0 {
		t.Fatalf("%d old check results left, %v", stale, err)
	}
}

func TestTheSchedulerRunsAgainAfterATickThatPanics(t *testing.T) {
	env := apptest.New(t)
	var ticks atomic.Int64
	survived := make(chan struct{})
	// Retention runs on the first tick, and again on the next one when the first did not finish.
	env.App.Hooks.PruneExpired = func(ctx context.Context) error {
		if ticks.Add(1) == 1 {
			panic("retention exploded")
		}
		close(survived)
		<-ctx.Done()
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go status.Start(ctx, env.App)
	select {
	case <-survived:
	case <-time.After(15 * time.Second):
		t.Fatal("no tick ran after the one that panicked")
	}
}
