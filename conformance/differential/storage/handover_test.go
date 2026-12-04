// Handover of stored blobs between the Rust binary (OWLEE_RUST_BIN) and the
// Go binary (OWLEE_GO_BIN) on one database and one bucket: replay segments
// one binary wrote to the database and to the bucket read the same in the
// other, which moves them back and forth, and the first reads what the second
// wrote. It skips unless both are set.
package storage

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coollabsio/owlee/conformance/harness"
	"github.com/coollabsio/owlee/conformance/harness/fakes3"
)

func TestMain(m *testing.M) {
	// harness.Start reads OWLEE_BIN; each test picks its binary itself.
	if os.Getenv("OWLEE_BIN") == "" {
		os.Setenv("OWLEE_BIN", os.Getenv("OWLEE_RUST_BIN"))
	}
	os.Exit(m.Run())
}

func TestRustBlobsReadInGo(t *testing.T) { handover(t, "OWLEE_RUST_BIN", "OWLEE_GO_BIN") }

func TestGoBlobsReadInRust(t *testing.T) { handover(t, "OWLEE_GO_BIN", "OWLEE_RUST_BIN") }

type rig struct {
	t     *testing.T
	s     *harness.Server
	fake  *fakes3.Fake
	appID string
	key   string
	id    string
}

func handover(t *testing.T, first, second string) {
	t.Parallel()
	writer, reader := os.Getenv(first), os.Getenv(second)
	if writer == "" || reader == "" {
		t.Skip("set OWLEE_RUST_BIN and OWLEE_GO_BIN")
	}
	r := &rig{t: t, s: harness.Start(t), fake: fakes3.Start(t), id: "0123456789abcdef0123456789abcdef"}
	r.use(writer)
	root := r.s.Owner()
	created := root.Post("/api/error-apps", map[string]any{"name": "Shop", "platform": "javascript", "project_id": root.Project}).Expect(200)
	r.appID, r.key = created.Str("id"), created.Str("publicKey")
	root.Put("/api/error-apps/"+r.appID+"/replays-settings", map[string]any{"enabled": true, "dailyBytes": 536870912, "hourlyLimit": 1000}).Expect(200)

	// The writer stores two segments in the bucket and a third in the database.
	r.ingest(0)
	r.ingest(1)
	root.Put("/api/admin/storage/bucket", r.fake.Body(fakes3.Secret)).Expect(200)
	root.Put("/api/admin/storage", map[string]any{"blobs_in_s3": true}).Expect(200)
	r.waitLocations("s3,s3")
	r.fake.Fail(true)
	r.ingest(2)
	want := [][]byte{r.fake.Get(r.object(0)), r.fake.Get(r.object(1)), nil}
	want[2] = r.segment(2)
	if want[0] == nil || want[1] == nil || len(want[2]) == 0 {
		t.Fatalf("writer blobs: %q", want)
	}

	// The reader takes over. Its first mover pass fails on the failing bucket,
	// so segment 2 stays in the database while the reader reads it.
	r.use(reader)
	if got := r.locations(); got != "s3,s3,db+data" {
		t.Fatalf("before the reader reads: %s", got)
	}
	if !bytes.Equal(r.segment(2), want[2]) {
		t.Fatal("a segment in the database reads other bytes")
	}
	r.fake.Fail(false)
	for n := range 2 {
		if got := r.segment(n); !bytes.Equal(got, want[n]) {
			t.Fatalf("segment %d in the bucket reads %q, want %q", n, got, want[n])
		}
	}
	// The secret sealed by the writer opens: the view sees it, and an empty
	// secret keeps it through the probe.
	root.Get("/api/admin/storage").Expect(200).Eq("bucket.has_secret", true).Eq("bucket.endpoint", r.fake.Endpoint).Eq("blobs_in_s3", true)
	root.Put("/api/admin/storage/bucket", r.fake.Body("")).Expect(200).Eq("bucket.has_secret", true)

	// The reader moves the writer's objects back, then puts every segment in the bucket itself.
	root.Put("/api/admin/storage", map[string]any{"blobs_in_s3": false}).Expect(200)
	r.waitLocations("db+data,db+data,db+data")
	r.waitFor("the objects go", func() bool { return len(r.fake.Keys()) == 0 })
	root.Put("/api/admin/storage", map[string]any{"blobs_in_s3": true}).Expect(200)
	r.waitLocations("s3,s3,s3")
	eq(t, r.fake.Keys(), []string{r.object(0), r.object(1), r.object(2)}, "the reader's keys")

	// The writer reads what the reader put, and moves it back.
	r.use(writer)
	for n := range 3 {
		if got := r.segment(n); !bytes.Equal(got, want[n]) {
			t.Fatalf("segment %d written by the reader reads %q, want %q", n, got, want[n])
		}
	}
	root.Put("/api/admin/storage", map[string]any{"blobs_in_s3": false}).Expect(200)
	r.waitLocations("db+data,db+data,db+data")
	r.waitFor("the objects go", func() bool { return len(r.fake.Keys()) == 0 })
	for n := range 3 {
		if got := r.segment(n); !bytes.Equal(got, want[n]) {
			t.Fatalf("segment %d back in the database reads %q", n, got)
		}
	}
}

// use restarts the server with bin on the same database.
func (r *rig) use(bin string) {
	r.t.Helper()
	r.s.Stop()
	// hook: sql free the dead process's scheduler lease so the new one moves blobs at once
	r.s.Exec("UPDATE scheduler_lock SET expires_at = 0")
	r.s.Bin = bin
	r.s.Restart()
}

func (r *rig) ingest(segment int) {
	r.t.Helper()
	now := float64(time.Now().Unix())
	event, _ := json.Marshal(map[string]any{
		"type": "replay_event", "replay_id": r.id, "event_id": r.id, "replay_type": "session",
		"segment_id": segment, "timestamp": now, "replay_start_timestamp": now - 1,
		"urls": []string{"https://shop.example/"},
	})
	recording := append([]byte(fmt.Sprintf(`{"segment_id":%d}`+"\n", segment)),
		fmt.Sprintf(`[{"type":4,"data":{"href":"https://shop.example/%d"},"timestamp":1}]`, segment)...)
	var b bytes.Buffer
	fmt.Fprintf(&b, `{"event_id":"%s"}`+"\n", r.id)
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

func (r *rig) segment(n int) []byte {
	r.t.Helper()
	return r.s.Owner().Get(fmt.Sprintf("/api/error-apps/%s/replays/%s/segments/%d", r.appID, r.id, n)).Expect(200).Body
}

func (r *rig) object(n int) string {
	return fmt.Sprintf("%s/replays/%s/%s/%d", fakes3.Prefix, r.appID, r.id, n)
}

func (r *rig) locations() string {
	r.t.Helper()
	// hook: sql where a segment's blob is has no route
	rows, err := r.s.DB().Query("SELECT location, CAST(LENGTH(data) AS BIGINT) FROM replay_segments WHERE replay_id = $1 ORDER BY segment_id", r.id)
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

func (r *rig) waitFor(why string, done func() bool) {
	r.t.Helper()
	// hook: wait the mover runs detached; a pass asked for while one runs starts on the next 15 s tick
	deadline := time.Now().Add(30 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			r.t.Fatalf("timed out: %s\n%s", why, r.s.Logs())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (r *rig) waitLocations(want string) {
	r.t.Helper()
	r.waitFor("segments at "+want+", have "+r.locations(), func() bool { return r.locations() == want })
}

func eq(t *testing.T, got, want any, why string) {
	t.Helper()
	if !harness.JSONEqual(got, want) {
		t.Fatalf("%s: got %s, want %s", why, harness.Show(got), harness.Show(want))
	}
}
