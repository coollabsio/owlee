package status_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/coollabsio/owlee/internal/apptest"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/status"
)

// heartbeat is a monitor under test. The tests move time with the scheduler's ticks.
type heartbeat struct {
	env     *apptest.Env
	session *apptest.Session
	id      platform.ID
	pingURL string
}

// newHeartbeat creates a monitor with the given settings, such as `"interval_seconds":60`.
func newHeartbeat(t *testing.T, env *apptest.Env, session *apptest.Session, name, settings string) heartbeat {
	t.Helper()
	created := post(t, env, session, "POST", "/api/monitors", fmt.Sprintf(
		`{"project_id":"%s","name":"%s","job_type":"heartbeat","url":"",%s}`, session.ProjectID, name, settings), 201)
	id, err := platform.ParseID(created["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	pingURL, _ := created["ping_url"].(string)
	if pingURL == "" {
		t.Fatalf("no ping URL: %v", created)
	}
	return heartbeat{env, session, id, pingURL}
}

func pingPath(pingURL string) string { return pingURL[strings.Index(pingURL, "/api/"):] }

func (h heartbeat) ping(t *testing.T, query string, want int) {
	t.Helper()
	if code, body, _ := h.env.Do(t, nil, "GET", pingPath(h.pingURL)+query, ""); code != want {
		t.Fatalf("ping %q: %d %s, want %d", query, code, body, want)
	}
}

func (h heartbeat) detail(t *testing.T) map[string]any {
	t.Helper()
	return detail(t, h.env, h.session, h.id)
}

func (h heartbeat) wantState(t *testing.T, want string) map[string]any {
	t.Helper()
	got := h.detail(t)
	if got["state"] != want || (got["open_incident_id"] != nil) != (want == "down") {
		t.Fatalf("state %v, incident %v, want %s", got["state"], got["open_incident_id"], want)
	}
	return got
}

func (h heartbeat) deadline(t *testing.T) int64 {
	t.Helper()
	var at platform.TimestampMillis
	if err := at.UnmarshalJSON([]byte(`"` + h.detail(t)["next_check_at"].(string) + `"`)); err != nil {
		t.Fatal(err)
	}
	return at.Millis()
}

func (h heartbeat) failures(t *testing.T) int {
	t.Helper()
	count := 0
	for _, check := range h.detail(t)["recent"].([]any) {
		if check.(map[string]any)["status"] == "failure" {
			count++
		}
	}
	return count
}

func (h heartbeat) lastError(t *testing.T) string {
	t.Helper()
	last, _ := h.detail(t)["last_error"].(map[string]any)
	text, _ := last["error"].(string)
	return text
}

func (h heartbeat) checkIn(t *testing.T, checkIn status.SentryCheckIn) {
	t.Helper()
	if err := status.AcceptSentryCheckIn(context.Background(), h.env.App, h.session.ProjectID, checkIn); err != nil {
		t.Fatal(err)
	}
}

func TestAHeartbeatGoesLateAndRecovers(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		tick := ticks(t, env, &session, platform.Now())
		h := newHeartbeat(t, env, &session, "Nightly backup", `"interval_seconds":60,"grace_seconds":30`)
		created := h.detail(t)
		if created["slug"] != "nightly-backup" || created["environment"] != "production" {
			t.Fatalf("created: %v", created)
		}

		// No alert before the job is set up.
		tick(platform.Now().Millis() + 40*dayMillis)
		h.wantState(t, "pending")

		h.ping(t, "", 204)
		h.wantState(t, "up")
		deadline := h.deadline(t)
		tick(deadline - 1)
		h.wantState(t, "up")
		tick(deadline)
		incident := h.wantState(t, "down")["open_incident_id"].(string)
		if !strings.HasPrefix(h.lastError(t), "No ping arrived by ") {
			t.Fatalf("error %q", h.lastError(t))
		}

		// One failure per missed run, however often the scheduler looks.
		for second := int64(1); second < 60; second += 10 {
			tick(deadline + second*1000)
		}
		if got := h.failures(t); got != 1 {
			t.Fatalf("%d failures after one missed run", got)
		}
		tick(deadline + 60_000)
		if got := h.failures(t); got != 2 {
			t.Fatalf("%d failures after two missed runs", got)
		}

		h.ping(t, "?status=0", 204)
		h.wantState(t, "up")
		if got := post(t, env, &session, "GET", "/api/incidents/"+incident, "", 200); got["status"] != "resolved" {
			t.Fatalf("incident = %v", got)
		}
	})
}

func TestACrontabHeartbeatCountsEachMissedRunOnce(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		tick := ticks(t, env, &session, platform.Now())
		h := newHeartbeat(t, env, &session, "Daily", `"crontab":"0 3 * * *","timezone":"Europe/Berlin","grace_seconds":600`)
		h.ping(t, "", 204)
		deadline := h.deadline(t)
		for minute := int64(0); minute < 10; minute++ {
			tick(deadline + minute*60_000)
		}
		if got := h.failures(t); got != 1 {
			t.Fatalf("%d failures after one missed run", got)
		}
		// 03:00 in Berlin plus 10 minutes. The clock change moves it by an hour at most.
		if next := h.deadline(t); next < deadline+23*3_600_000 || next > deadline+25*3_600_000 {
			t.Fatalf("next deadline is %d ms after the missed one", next-deadline)
		}
	})
}

func TestAFailedPingKeepsTheGracePeriod(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		h := newHeartbeat(t, env, &session, "Failing job", `"interval_seconds":60,"grace_seconds":30`)
		before := platform.Now().Millis()
		h.ping(t, "?status=2", 204)
		h.wantState(t, "down")
		if got := h.lastError(t); got != "The job failed with exit code 2." {
			t.Fatalf("error %q", got)
		}
		if wait := h.deadline(t) - before; wait < 90_000 {
			t.Fatalf("the next ping is late after %d ms", wait)
		}
		h.ping(t, "?status=fail", 204)
		if got := h.lastError(t); got != "The job reported a failure." {
			t.Fatalf("error %q", got)
		}
		for _, status := range []string{"256", "-1", "maybe"} {
			h.ping(t, "?status="+status, 400)
		}
	})
}

func TestAPausedHeartbeatIgnoresPings(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		tick := ticks(t, env, &session, platform.Now())
		h := newHeartbeat(t, env, &session, "Queue", `"interval_seconds":60,"grace_seconds":0`)
		h.ping(t, "", 204)
		active := "/api/monitors/" + h.id.String() + "/active"
		post(t, env, &session, "POST", active, `{"active":false}`, 200)
		h.ping(t, "?status=fail", 204)
		tick(platform.Now().Millis() + dayMillis)
		h.wantState(t, "up")
		post(t, env, &session, "POST", active, `{"active":true}`, 200)
		if wait := h.deadline(t) - platform.Now().Millis(); wait < 50_000 {
			t.Fatalf("a resumed monitor is late after %d ms", wait)
		}
	})
}

func TestADeadlineThatPassedWhileOwleeWasDownGetsAGracePeriod(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		h := newHeartbeat(t, env, &session, "Restart", `"interval_seconds":60,"grace_seconds":0`)
		h.ping(t, "", 204)
		started := h.deadline(t) + 3_600_000
		tick := ticks(t, env, &session, platform.FromMillis(started))
		tick(started)
		tick(started + 59_000)
		h.wantState(t, "up")
		tick(started + 60_000)
		h.wantState(t, "down")
	})
}

func TestAMaintenanceWindowHidesAMissButNotARecovery(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		tick := ticks(t, env, &session, platform.Now())
		late := newHeartbeat(t, env, &session, "Late", `"interval_seconds":60,"grace_seconds":0`)
		broken := newHeartbeat(t, env, &session, "Broken", `"interval_seconds":60,"grace_seconds":0`)
		late.ping(t, "", 204)
		broken.ping(t, "?status=fail", 204)
		page := post(t, env, &session, "POST", "/api/pages", fmt.Sprintf(
			`{"project_id":"%s","title":"Status","slug":"s-%s","monitor_ids":["%s","%s"]}`,
			session.ProjectID, platform.NewID(), late.id, broken.id), 201)
		now := platform.Now().Millis()
		post(t, env, &session, "POST", "/api/maintenances", fmt.Sprintf(
			`{"project_id":"%s","page_id":"%s","title":"Upgrade","message":"Upgrade","starts_at":"%s","ends_at":"%s","monitor_ids":["%s","%s"]}`,
			session.ProjectID, page["id"], platform.FromMillis(now-60_000), platform.FromMillis(now+dayMillis), late.id, broken.id), 201)
		tick(late.deadline(t))
		late.wantState(t, "up")
		broken.ping(t, "", 204)
		broken.wantState(t, "up")
	})
}

func TestAPingThatRacesAMissWins(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		for round := range 8 {
			h := newHeartbeat(t, env, &session, fmt.Sprintf("Race %d", round), `"interval_seconds":15,"grace_seconds":0`)
			h.ping(t, "", 204)
			// The scheduler sees the deadline as over, and pings come at the same moment.
			tick := ticks(t, env, &session, platform.Now())
			late := h.deadline(t)
			var all sync.WaitGroup
			codes := make([]int, 4)
			for index := range codes {
				all.Go(func() { codes[index], _, _ = env.Do(t, nil, "GET", pingPath(h.pingURL), "") })
			}
			all.Go(func() { tick(late) })
			all.Wait()
			for _, code := range codes {
				if code != http.StatusNoContent {
					t.Fatalf("a ping was refused: %v", codes)
				}
			}
			h.wantState(t, "up")
		}
	})
}

func TestAnEditKeepsWhatItLeavesOut(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		h := newHeartbeat(t, env, &session, "Report", `"crontab":"@daily","timezone":"Asia/Tokyo","grace_seconds":120,"max_runtime_seconds":600`)
		path := "/api/monitors/" + h.id.String()
		edited := post(t, env, &session, "PUT", path, `{"name":"Renamed","job_type":"heartbeat","url":""}`, 200)
		for field, want := range map[string]any{
			"slug": "report", "environment": "production", "crontab": "@daily", "timezone": "Asia/Tokyo",
			"grace_seconds": 120.0, "max_runtime_seconds": 600.0, "failure_threshold": 1.0, "ping_url": h.pingURL,
		} {
			if fmt.Sprint(edited[field]) != fmt.Sprint(want) {
				t.Errorf("%s = %v, want %v", field, edited[field], want)
			}
		}
		post(t, env, &session, "PUT", path, `{"name":"Report","job_type":"tcp","url":"127.0.0.1:1"}`, 422)
		for _, settings := range []string{
			`"crontab":"0 0 30 2 *"`, `"crontab":"nonsense"`, `"timezone":"Mars/Base"`, `"interval_seconds":2678401`,
			`"max_runtime_seconds":0`, `"environment":"a b"`, `"slug":"Not A Slug"`,
		} {
			post(t, env, &session, "PUT", path, `{"name":"Report","job_type":"heartbeat","url":"",`+settings+`}`, 422)
		}
	})
}

func TestAZeroGracePeriodIsInTheResponse(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		h := newHeartbeat(t, env, &session, "Strict", `"interval_seconds":60,"grace_seconds":0`)
		if got, ok := h.detail(t)["grace_seconds"]; !ok || got != 0.0 {
			t.Fatalf("grace_seconds = %v, present %v, want 0", got, ok)
		}
		tcp := post(t, env, &session, "POST", "/api/monitors", fmt.Sprintf(
			`{"project_id":"%s","name":"Port","job_type":"tcp","url":"127.0.0.1:1","active":false}`, session.ProjectID), 201)
		if got, ok := tcp["grace_seconds"]; ok {
			t.Fatalf("a TCP monitor has grace_seconds = %v", got)
		}
	})
}

func TestOnlyAScheduleEditMovesTheDeadline(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		h := newHeartbeat(t, env, &session, "Sync", `"interval_seconds":604800,"grace_seconds":0,"max_runtime_seconds":7200`)
		edit := func(settings string) {
			t.Helper()
			post(t, env, &session, "PUT", "/api/monitors/"+h.id.String(), `{"name":"Sync","job_type":"heartbeat","url":"",`+settings+`}`, 200)
		}
		weekly := h.deadline(t)
		edit(`"description":"Copies the orders"`)
		if got := h.deadline(t); got != weekly {
			t.Fatalf("a description edit moved the deadline from %d to %d", weekly, got)
		}
		// Each edit changes one setting. The deadline must be between the two seconds.
		for _, step := range []struct {
			settings string
			min, max int64
		}{
			{`"interval_seconds":60`, 60, 60},
			{`"grace_seconds":600`, 660, 660},
			{`"crontab":"0 0 1 1 *"`, 601, 367 * 86_400},
			{`"crontab":""`, 660, 660},
		} {
			before := platform.Now().Millis()
			edit(step.settings)
			after := platform.Now().Millis()
			if got := h.deadline(t); got < before+step.min*1000 || got > after+step.max*1000 {
				t.Fatalf("%s: the deadline is %d ms after the edit", step.settings, got-before)
			}
		}
		edit(`"crontab":"0 12 1 1 *","timezone":"UTC"`)
		utc := h.deadline(t)
		edit(`"timezone":"Asia/Tokyo"`)
		if got := h.deadline(t); got == utc {
			t.Fatal("a time zone edit kept the deadline")
		}

		h.checkIn(t, status.SentryCheckIn{MonitorSlug: "sync", Status: "in_progress"})
		running := h.deadline(t)
		edit(`"crontab":"","interval_seconds":120`)
		if got := h.deadline(t); got != running {
			t.Fatalf("an edit during a run moved its deadline from %d to %d", running, got)
		}
	})
}

func TestThePingURLIsForEditorsAndCanBeRotated(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		h := newHeartbeat(t, env, &session, "Secret", `"interval_seconds":60`)
		token := newToken(t, env, &session, []string{"status:read", "status:write"}, nil)
		path := "/api/monitors/" + h.id.String()
		if _, read := bearer(t, env, token, "GET", path, nil); at(read, "ping_url") != nil {
			t.Fatalf("an API token reads the ping URL: %v", at(read, "ping_url"))
		}
		code, rotated := bearer(t, env, token, "POST", path+"/heartbeat-token", nil)
		fresh, _ := at(rotated, "ping_url").(string)
		if code != 200 || fresh == "" || fresh == h.pingURL {
			t.Fatalf("rotate: %d %v", code, rotated)
		}
		h.ping(t, "", 404)
		h.pingURL = fresh
		h.ping(t, "", 204)

		readOnly := newToken(t, env, &session, []string{"status:read"}, nil)
		if code, _ := bearer(t, env, readOnly, "POST", path+"/heartbeat-token", nil); code != 403 {
			t.Fatalf("a read token rotates the URL: %d", code)
		}
	})
}

func TestAPingWithAPlainTextBodySucceeds(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		h := newHeartbeat(t, env, &session, "Log upload", `"interval_seconds":60`)
		response, err := http.Post(env.URL+pingPath(h.pingURL), "text/plain", strings.NewReader("backup done\n"))
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusNoContent {
			t.Fatalf("plain text ping: %d", response.StatusCode)
		}
	})
}

func TestARunInProgressReplacesTheDeadline(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		now := platform.Now().Millis()
		tick := ticks(t, env, &session, platform.Now())
		h := newHeartbeat(t, env, &session, "Long run", `"interval_seconds":60,"grace_seconds":0,"max_runtime_seconds":7200`)
		h.checkIn(t, status.SentryCheckIn{MonitorSlug: "long-run", Status: "in_progress"})
		tick(now + 7_100_000)
		h.wantState(t, "pending")
		h.checkIn(t, status.SentryCheckIn{MonitorSlug: "long-run", Status: "ok", DurationSecs: 7100})
		h.wantState(t, "up")
		h.checkIn(t, status.SentryCheckIn{MonitorSlug: "long-run", Status: "in_progress"})
		tick(now + 7_300_000)
		h.wantState(t, "down")
		if got := h.lastError(t); got != "The run did not finish within 2h." {
			t.Fatalf("error %q", got)
		}
	})
}

func TestACheckInConfigIsTakenAsAWholeOrNotAtAll(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		h := newHeartbeat(t, env, &session, "Sync", `"crontab":"0 4 * * *"`)
		send := func(config status.SentryMonitorConfig) map[string]any {
			h.checkIn(t, status.SentryCheckIn{MonitorSlug: "Sync", Status: "ok", Config: &config})
			return h.wantState(t, "up")
		}
		for _, bad := range []status.SentryMonitorConfig{
			{Crontab: "nonsense", MarginMinutes: 9}, {Crontab: "0 5 * * *", Timezone: "Mars/Base"},
			{IntervalValue: 1, IntervalUnit: "year"}, {IntervalValue: 1 << 60, IntervalUnit: "minute"}, {MarginMinutes: 9},
		} {
			if got := send(bad); got["crontab"] != "0 4 * * *" || got["timezone"] != "UTC" || fmt.Sprint(got["grace_seconds"]) != "300" {
				t.Fatalf("after %+v: %v %v %v", bad, got["crontab"], got["timezone"], got["grace_seconds"])
			}
		}
		if got := send(status.SentryMonitorConfig{IntervalValue: 2, IntervalUnit: "week"}); got["interval_seconds"] != 14*86_400.0 {
			t.Fatalf("after 2 weeks: %v", got["interval_seconds"])
		}
		// A schedule that is too long creates no monitor, also not one with the default interval.
		h.checkIn(t, status.SentryCheckIn{MonitorSlug: "too-long", Status: "ok",
			Config: &status.SentryMonitorConfig{IntervalValue: 2, IntervalUnit: "month"}})
		if _, body, _ := env.Do(t, &session, "GET", "/api/monitors", ""); strings.Contains(body, "too-long") {
			t.Fatalf("a refused schedule created a monitor: %s", body)
		}
		got := send(status.SentryMonitorConfig{IntervalValue: 1, IntervalUnit: "month", MarginMinutes: 9})
		if got["crontab"] != nil || got["interval_seconds"] != 31*86_400.0 || got["grace_seconds"] != 540.0 {
			t.Fatalf("after an interval: %v %v %v", got["crontab"], got["interval_seconds"], got["grace_seconds"])
		}
		// A margin of 7 days is more than the 24 hours that a monitor may have.
		got = send(status.SentryMonitorConfig{IntervalValue: 1, IntervalUnit: "day", MarginMinutes: 10_080})
		if got["interval_seconds"] != 86_400.0 || got["grace_seconds"] != 86_400.0 {
			t.Fatalf("after a long margin: %v %v", got["interval_seconds"], got["grace_seconds"])
		}
	})
}

const dayMillis = 86_400_000

// ticks runs the scheduler of a process that started at `started`. Tests share
// the Postgres database, so it first drops the lock that an earlier test took in
// its future, and pauses the monitors that would fill the tick.
func ticks(t *testing.T, env *apptest.Env, session *apptest.Session, started platform.TimestampMillis) func(at int64) {
	t.Helper()
	ctx := context.Background()
	if _, err := env.App.DB.ExecContext(ctx, "DELETE FROM scheduler_lock"); err != nil {
		t.Fatal(err)
	}
	if _, err := env.App.DB.ExecContext(ctx, "UPDATE monitors SET active = 0 WHERE project_id != $1", session.ProjectID); err != nil {
		t.Fatal(err)
	}
	scheduler := status.NewScheduler(started)
	return func(at int64) {
		t.Helper()
		if err := scheduler.Tick(context.Background(), env.App, platform.FromMillis(at)); err != nil {
			t.Error(err)
		}
	}
}
