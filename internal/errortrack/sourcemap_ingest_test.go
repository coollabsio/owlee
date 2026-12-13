package errortrack_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/coollabsio/owlee/internal/apptest"
	"github.com/coollabsio/owlee/internal/platform"
)

const minifiedURL = "https://shop.example/assets/index.js"

// handMapGz is a gzip source map whose first column maps to `src/a.ts`.
func handMapGz(t *testing.T) []byte {
	t.Helper()
	var out bytes.Buffer
	writer := gzip.NewWriter(&out)
	writer.Write([]byte(`{"version":3,"sources":["webpack://shop/./src/a.ts"],"sourcesContent":["throw new Error()"],"names":[],"mappings":"AAAA"}`))
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// addS3Sourcemap stores a source map file of the app whose blobs are in the bucket.
func addS3Sourcemap(t *testing.T, env *apptest.Env, session apptest.Session, target errorApp, debugID uuid.UUID) {
	t.Helper()
	bundleID := platform.NewID().String()
	now := platform.Now().Millis()
	exec(t, env, "INSERT INTO sourcemap_bundles (id, workspace_id, checksum, file_count, skipped_count, created_at) "+
		"VALUES ($1, $2, $3, 1, 0, $4)", bundleID, session.WorkspaceID.String(), bundleID, now)
	exec(t, env, "INSERT INTO sourcemap_bundle_apps (bundle_id, app_id) VALUES ($1, $2)", bundleID, target.id)
	exec(t, env, "INSERT INTO sourcemap_files (app_id, debug_id, bundle_id, url, map_gz, size, last_used_at, location) "+
		"VALUES ($1, $2, $3, $4, $5, 1, $6, 's3')", target.id, debugID.String(), bundleID, "~/assets/index.js", []byte{}, now)
}

func useBucket(env *apptest.Env, endpoint string) {
	env.App.Config.S3 = &platform.S3Config{Endpoint: endpoint, Region: "us-east-1", Bucket: "maps",
		AccessKeyID: "key", SecretAccessKey: "secret", PathStyle: true, Blobs: true}
}

func minifiedEvent(debugID uuid.UUID) []byte {
	return encode(map[string]any{
		"event_id": hexID(),
		"platform": "javascript",
		"exception": map[string]any{"values": []any{map[string]any{
			"type": "Error", "value": "boom",
			"stacktrace": map[string]any{"frames": []any{map[string]any{
				"filename": minifiedURL, "abs_path": minifiedURL, "function": "t", "lineno": 1, "colno": 1, "in_app": true,
			}}},
		}}},
		"debug_meta": map[string]any{"images": []any{map[string]any{
			"type": "sourcemap", "code_file": minifiedURL, "debug_id": debugID.String(),
		}}},
	})
}

func postStore(ctx context.Context, env *apptest.Env, target errorApp, body []byte) (reply, error) {
	request, err := http.NewRequestWithContext(ctx, "POST", env.URL+"/api/"+target.id+"/store/", bytes.NewReader(body))
	if err != nil {
		return reply{}, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Sentry-Auth", target.auth())
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return reply{}, err
	}
	defer response.Body.Close()
	var out bytes.Buffer
	out.ReadFrom(response.Body)
	return reply{status: response.StatusCode, body: out.String(), header: response.Header}, nil
}

// storedFrame is the first frame of the stored event.
func storedFrame(t *testing.T, env *apptest.Env, id string) map[string]any {
	t.Helper()
	var payload string
	if err := env.App.DB.QueryRowContext(context.Background(), "SELECT payload FROM events WHERE id = $1", id).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	var event any
	json.Unmarshal([]byte(payload), &event)
	frame, _ := at(event, "exception", "values", 0, "stacktrace", "frames", 0).(map[string]any)
	return frame
}

func TestAnEventIsStoredUnresolvedWhenTheBucketFails(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		target := createApp(t, env, &session, "Maps down")
		debugID := uuid.New()
		addS3Sourcemap(t, env, session, target, debugID)
		closed := httptest.NewServer(http.NotFoundHandler())
		closed.Close()
		useBucket(env, closed.URL)
		t.Cleanup(func() { env.App.Config.S3 = nil })

		stored, err := postStore(context.Background(), env, target, minifiedEvent(debugID))
		if err != nil {
			t.Fatal(err)
		}
		equal(t, stored.status, 200)
		frame := storedFrame(t, env, text(stored.json(t), "id"))
		equal(t, frame["abs_path"], any(minifiedURL))
		equal(t, frame["data"], nil)
	})
}

func TestACancelledRequestDoesNotFailOthersWaitingForTheSameSourceMap(t *testing.T) {
	each(t, func(t *testing.T, env *apptest.Env) {
		session := env.EditorSession(t)
		target := createApp(t, env, &session, "Maps slow")
		debugID := uuid.New()
		addS3Sourcemap(t, env, session, target, debugID)
		mapGz := handMapGz(t)
		arrived, release := make(chan struct{}, 8), make(chan struct{})
		bucket := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			arrived <- struct{}{}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
			w.Write(mapGz)
		}))
		t.Cleanup(bucket.Close)
		useBucket(env, bucket.URL)
		t.Cleanup(func() { env.App.Config.S3 = nil })

		firstCtx, cancelFirst := context.WithCancel(context.Background())
		defer cancelFirst()
		var wait sync.WaitGroup
		wait.Add(1)
		go func() {
			defer wait.Done()
			postStore(firstCtx, env, target, minifiedEvent(debugID))
		}()
		select {
		case <-arrived:
		case <-time.After(5 * time.Second):
			t.Fatal("the source map was not read from the bucket")
		}
		second := make(chan reply, 1)
		go func() {
			stored, err := postStore(context.Background(), env, target, minifiedEvent(debugID))
			if err != nil {
				stored = reply{body: err.Error()}
			}
			second <- stored
		}()
		// The second request joins the read of the first.
		time.Sleep(200 * time.Millisecond)
		cancelFirst()
		wait.Wait()
		time.Sleep(200 * time.Millisecond)
		close(release)

		stored := <-second
		equal(t, stored.status, 200)
		frame := storedFrame(t, env, text(stored.json(t), "id"))
		equal(t, at(frame, "data", "resolved_with"), any("debug_id"))
	})
}
