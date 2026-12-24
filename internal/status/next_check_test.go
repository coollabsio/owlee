package status_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/coollabsio/owlee/internal/apptest"
	"github.com/coollabsio/owlee/internal/platform"
)

// A ping or a check moves next_check_at after a request read the monitor and
// before the request writes it. The request must keep the new value.
func TestAnEditKeepsANextCheckThatMovedMeanwhile(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		h := newHeartbeat(t, env, &session, "Backup", `"interval_seconds":60,"grace_seconds":30`)
		h.ping(t, "", 204)
		tcp := post(t, env, &session, "POST", "/api/monitors", fmt.Sprintf(
			`{"project_id":"%s","name":"Port","job_type":"tcp","url":"127.0.0.1:1","interval_seconds":60}`, session.ProjectID), 201)
		tcpID, err := platform.ParseID(tcp["id"].(string))
		if err != nil {
			t.Fatal(err)
		}
		port := heartbeat{env: env, session: &session, id: tcpID}

		for _, test := range []struct {
			name, method, path, body string
			monitor                  heartbeat
		}{
			{"edit a heartbeat", "PUT", "", `{"name":"Renamed","job_type":"heartbeat","url":""}`, h},
			{"edit a TCP monitor", "PUT", "", `{"name":"Renamed port","job_type":"tcp","url":"127.0.0.1:1","interval_seconds":60}`, port},
			{"pause a heartbeat", "POST", "/active", `{"active":false}`, h},
			{"pause a TCP monitor", "POST", "/active", `{"active":false}`, port},
		} {
			ctx := context.Background()
			moved := test.monitor.deadline(t) + 3_600_000
			tx, err := env.App.DB.BeginImmediate(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tx.ExecContext(ctx, "UPDATE monitors SET next_check_at = $1 WHERE id = $2", moved, test.monitor.id.String()); err != nil {
				tx.Rollback()
				t.Fatal(err)
			}
			code := make(chan int, 1)
			go func() {
				got, _, _ := env.Do(t, &session, test.method, "/api/monitors/"+test.monitor.id.String()+test.path, test.body)
				code <- got
			}()
			// The request reads the old value, then waits for the lock.
			time.Sleep(200 * time.Millisecond)
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			if got := <-code; got != 200 {
				t.Fatalf("%s: %d", test.name, got)
			}
			if got := test.monitor.deadline(t); got != moved {
				t.Errorf("%s: next check %d, want %d", test.name, got, moved)
			}
		}
	})
}
