package status_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/apptest"
	"github.com/coollabsio/owlee/internal/platform"
)

func TestARepeatedMonitorIsRefused(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		id := createMonitor(t, env, &session, "API", newTarget(t, 200).URL, 1)
		twice := fmt.Sprintf(`["%s","%s"]`, id, id)
		page := post(t, env, &session, "POST", "/api/pages", fmt.Sprintf(
			`{"project_id":"%s","title":"Status","slug":"s-%s","monitor_ids":[]}`, session.ProjectID, platform.NewID()), 201)
		now := platform.Now().Millis()
		bodies := map[string]string{
			"/api/pages": fmt.Sprintf(`{"project_id":"%s","title":"Status","slug":"s-%s","monitor_ids":%s}`,
				session.ProjectID, platform.NewID(), twice),
			"/api/maintenances": fmt.Sprintf(`{"project_id":"%s","title":"Upgrade","message":"m","page_id":"%s","monitor_ids":%s,"starts_at":"%s","ends_at":"%s"}`,
				session.ProjectID, page["id"], twice, platform.FromMillis(now), platform.FromMillis(now+60_000)),
			"/api/notifications": `{"name":"Hooks","provider":"webhook","monitor_ids":` + twice +
				`,"config":{"url":"https://example.com/hook","secret":""}}`,
		}
		for path, body := range bodies {
			status, text, _ := env.Do(t, &session, "POST", path, body)
			if status != 422 || !strings.Contains(text, "Each monitor can be listed only once.") {
				t.Fatalf("POST %s: %d %s", path, status, text)
			}
		}
	})
}

// A client that hangs up while the first webhook is slow must not cost the
// other channels their notification.
func TestAHungUpClientStillNotifiesEveryChannel(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		started, release := make(chan struct{}, 4), make(chan struct{})
		hits := make(chan string, 4)
		for _, name := range []string{"first", "second"} {
			listener := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				started <- struct{}{}
				<-release
				hits <- name
				w.WriteHeader(http.StatusNoContent)
			}))
			t.Cleanup(listener.Close)
			addChannel(t, env, &session, listener.URL+"/hook", "")
		}
		t.Cleanup(func() {
			select {
			case <-release:
			default:
				close(release)
			}
		})

		ctx, hangUp := context.WithCancel(context.Background())
		body := `{"project_id":"` + session.ProjectID.String() + `","title":"API errors","status":"investigating","impact":"minor","message":"We are looking."}`
		request, err := http.NewRequestWithContext(ctx, "POST", env.URL+"/api/incidents", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Origin", env.App.Config.PublicOrigin)
		request.Header.Set("Cookie", session.Cookie)
		request.Header.Set(app.WorkspaceHeader, session.WorkspaceID.String())
		done := make(chan struct{})
		go func() {
			defer close(done)
			if response, err := http.DefaultClient.Do(request); err == nil {
				response.Body.Close()
			}
		}()

		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("the first webhook was not called")
		}
		hangUp()
		<-done
		close(release)

		got := map[string]bool{}
		for range 2 {
			select {
			case name := <-hits:
				got[name] = true
			case <-time.After(5 * time.Second):
				t.Fatalf("only %v got the notification", got)
			}
		}
	})
}
