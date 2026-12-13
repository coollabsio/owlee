package s3

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/coollabsio/owlee/conformance/harness"
	"github.com/coollabsio/owlee/conformance/harness/fakes3"
)

// rig is a server whose root user has an error app with replays on, and a fake bucket.
type rig struct {
	t     *testing.T
	s     *harness.Server
	root  *harness.Client
	fake  *fakes3.Fake
	appID string
	key   string
}

func newRig(t *testing.T, opts ...harness.Option) *rig {
	t.Helper()
	s := harness.Start(t, opts...)
	root := s.Owner()
	created := root.Post("/api/error-apps", map[string]any{"name": "Shop", "platform": "javascript", "project_id": root.Project}).Expect(200)
	r := &rig{t: t, s: s, root: root, fake: fakes3.Start(t), appID: created.Str("id"), key: created.Str("publicKey")}
	root.Put("/api/error-apps/"+r.appID+"/replays-settings", map[string]any{"enabled": true, "dailyBytes": 536870912, "hourlyLimit": 1000}).Expect(200)
	return r
}

func (r *rig) saveBucket() {
	r.t.Helper()
	r.root.Put("/api/admin/storage/bucket", r.fake.Body(fakes3.Secret)).Expect(200)
}

func (r *rig) blobsInS3(on bool) {
	r.t.Helper()
	r.root.Put("/api/admin/storage", map[string]any{"blobs_in_s3": on}).Expect(200).Eq("blobs_in_s3", on)
}

func newReplayID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ingest sends one segment of a session replay, as the browser SDK does.
func (r *rig) ingest(replayID string, segment int) {
	r.t.Helper()
	now := float64(time.Now().Unix())
	event, _ := json.Marshal(map[string]any{
		"type": "replay_event", "replay_id": replayID, "event_id": replayID, "replay_type": "session",
		"segment_id": segment, "timestamp": now, "replay_start_timestamp": now - 1,
		"urls": []string{"https://shop.example/"},
	})
	recording := append([]byte(fmt.Sprintf(`{"segment_id":%d}`+"\n", segment)),
		fmt.Sprintf(`[{"type":4,"data":{"href":"https://shop.example/%d"},"timestamp":1}]`, segment)...)
	var b bytes.Buffer
	fmt.Fprintf(&b, `{"event_id":"%s"}`+"\n", replayID)
	fmt.Fprintf(&b, `{"type":"replay_event","length":%d}`+"\n%s\n", len(event), event)
	fmt.Fprintf(&b, `{"type":"replay_recording","length":%d}`+"\n", len(recording))
	b.Write(recording)
	b.WriteByte('\n')
	r.s.Anon().Send(harness.Req{
		Method: "POST",
		Path:   "/api/" + r.appID + "/envelope/?sentry_key=" + r.key,
		Body:   b.Bytes(),
		Header: map[string]string{"Content-Type": "application/x-sentry-envelope"},
	}).Expect(200)
}

func (r *rig) segmentPath(replayID string, segment int) string {
	return fmt.Sprintf("/api/error-apps/%s/replays/%s/segments/%d", r.appID, replayID, segment)
}

// object is the full key of a segment in the fake bucket.
func (r *rig) object(replayID string, segment int) string {
	return fmt.Sprintf("%s/replays/%s/%s/%d", fakes3.Prefix, r.appID, replayID, segment)
}

// locations are "location:bytes" of the replay's segment rows, by segment id.
func (r *rig) locations(replayID string) string {
	r.t.Helper()
	// hook: sql where a segment's blob is has no route
	rows, err := r.s.DB().Query("SELECT location, CAST(LENGTH(data) AS BIGINT) FROM replay_segments WHERE replay_id = $1 ORDER BY segment_id", replayID)
	if err != nil {
		r.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var location string
		var size int64
		if err := rows.Scan(&location, &size); err != nil {
			r.t.Fatal(err)
		}
		if size > 0 {
			location += "+data"
		}
		out = append(out, location)
	}
	return strings.Join(out, ",")
}

// waitFor polls until done, for the mover or the sweep that run in the background.
func (r *rig) waitFor(why string, done func() bool) {
	r.t.Helper()
	// hook: wait the mover and the sweep run detached; a pass asked for while one runs starts on the next 15 s tick
	deadline := time.Now().Add(30 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			r.t.Fatalf("timed out: %s\n%s", why, r.s.Logs())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (r *rig) waitLocations(replayID, want string) {
	r.t.Helper()
	r.waitFor("segments at "+want+", have "+r.locations(replayID), func() bool { return r.locations(replayID) == want })
}

// sweep restarts the server, whose scheduler sweeps the bucket on its first tick.
func (r *rig) sweep(done func() bool) {
	r.t.Helper()
	r.s.Stop()
	// hook: sql free the dead process's scheduler and mover leases so the new one sweeps at once
	r.s.Exec("UPDATE scheduler_lock SET expires_at = 0")
	r.s.Exec("UPDATE mover_lock SET expires_at = 0")
	r.s.Restart()
	r.waitFor("the sweep", done)
}

func eq(t *testing.T, got, want any, why string) {
	t.Helper()
	if !harness.JSONEqual(got, want) {
		t.Fatalf("%s: got %s, want %s", why, harness.Show(got), harness.Show(want))
	}
}
