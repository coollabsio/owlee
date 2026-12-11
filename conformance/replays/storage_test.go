package replays

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/coollabsio/owlee/conformance/harness"
	"github.com/coollabsio/owlee/conformance/harness/fakes3"
)

// bucketRig is a rig with a fake S3 bucket that the root user saves.
type bucketRig struct {
	*rig
	root *harness.Client
	fake *fakes3.Fake
}

func (r *bucketRig) blobsInS3(on bool) *harness.Response {
	r.t.Helper()
	return r.root.Put("/api/admin/storage", map[string]any{"blobs_in_s3": on}).Expect(200)
}

// locations are the replay's segment rows by id, "s3" or "db", with "+data" when the row keeps bytes.
func (r *bucketRig) locations(id string) string {
	r.t.Helper()
	// hook: sql where a segment's blob is has no route
	rows, err := r.s.DB().Query("SELECT location, CAST(LENGTH(data) AS BIGINT) FROM replay_segments WHERE replay_id = $1 ORDER BY segment_id", id)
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

func (r *bucketRig) waitFor(why string, done func() bool) {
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

func (r *bucketRig) waitLocations(id, want string) {
	r.t.Helper()
	r.waitFor("segments at "+want, func() bool { return r.locations(id) == want })
}

// sweep restarts the server, whose scheduler sweeps the bucket on its first
// tick, and waits until the sweep listed both prefixes: the replay deletes
// happen before it lists source maps.
func (r *bucketRig) sweep() {
	r.t.Helper()
	listed := func() int {
		n := 0
		for _, query := range r.fake.ListCalls() {
			if query.Get("prefix") == fakes3.Prefix+"/sourcemaps/" {
				n++
			}
		}
		return n
	}
	before := listed()
	r.s.Stop()
	// hook: sql free the dead process's scheduler lease so the new one sweeps at once
	r.s.Exec("UPDATE scheduler_lock SET expires_at = 0")
	r.s.Restart()
	r.waitFor("the sweep", func() bool { return listed() > before })
}

// The storage routes start the mover, and a restart starts the sweep.
func TestSegmentsMoveToTheBucketAndBack(t *testing.T) {
	t.Parallel()
	base := newRig(t)
	r := &bucketRig{rig: base, root: base.s.Owner(), fake: fakes3.Start(t)}
	a := r.errorApp(true)
	id := replayID()
	for n := range 2 {
		r.ingest(a, envelope(newSegment(t, id, n), nil)).Expect(200)
	}
	segmentPath := func(n int) string { return fmt.Sprintf("/api/error-apps/%s/replays/%s/segments/%d", a.ID, id, n) }
	object := func(n int) string { return fmt.Sprintf("%s/replays/%s/%s/%d", fakes3.Prefix, a.ID, id, n) }
	original := r.editor.Get(segmentPath(0)).Expect(200).Body

	// A bucket alone moves nothing: the switch decides.
	r.root.Put("/api/admin/storage/bucket", r.fake.Body(fakes3.Secret)).Expect(200).
		Eq("in_database", 2).Eq("in_bucket", 0)
	// hook: wait the mover pass the save starts has nothing to do, and no route says it ended
	time.Sleep(300 * time.Millisecond)
	if got := r.locations(id); got != "db+data,db+data" {
		t.Fatalf("a bucket alone moved segments: %s", got)
	}

	r.blobsInS3(true)
	r.waitLocations(id, "s3,s3")
	if got := r.fake.Get(object(0)); !bytes.Equal(got, original) {
		t.Fatalf("object %q, want %q", got, original)
	}
	if got := r.editor.Get(segmentPath(0)).Expect(200).Body; !bytes.Equal(got, original) {
		t.Fatal("a segment in the bucket reads other bytes")
	}
	r.root.Get("/api/admin/storage").Expect(200).Eq("in_database", 0).Eq("in_bucket", 2).Eq("move_error", nil)

	// New segments land in the database first; a failing bucket keeps them there.
	r.fake.Fail(true)
	r.ingest(a, envelope(newSegment(t, id, 2), nil)).Expect(200)
	r.blobsInS3(true)
	r.waitFor("the move error", func() bool {
		return r.root.Get("/api/admin/storage").Expect(200).At("move_error") == "the S3 request was refused (500 InternalError)"
	})
	if got := r.locations(id); got != "s3,s3,db+data" {
		t.Fatalf("after a failed move: %s", got)
	}
	r.editor.Get(segmentPath(2)).Expect(200)
	r.fake.Fail(false)
	r.blobsInS3(true)
	r.waitLocations(id, "s3,s3,s3")
	r.waitFor("the move error clears", func() bool {
		return r.root.Get("/api/admin/storage").Expect(200).At("move_error") == nil
	})

	// The sweep keeps objects that rows need.
	r.fake.Age(48 * time.Hour)
	r.sweep()
	if n := len(r.fake.Keys()); n != 3 {
		t.Fatalf("the sweep left %d objects: %v", n, r.fake.Keys())
	}

	// Off: every blob comes back and the objects go.
	r.blobsInS3(false)
	r.waitLocations(id, "db+data,db+data,db+data")
	r.waitFor("the objects go", func() bool { return len(r.fake.Keys()) == 0 })
	if got := r.editor.Get(segmentPath(0)).Expect(200).Body; !bytes.Equal(got, original) {
		t.Fatal("a segment back in the database reads other bytes")
	}

	// A deleted replay frees its objects in the next mover pass, without the sweep.
	r.blobsInS3(true)
	r.waitLocations(id, "s3,s3,s3")
	r.editor.Delete("/api/error-apps/" + a.ID + "/replays/" + id).Expect(204)
	r.blobsInS3(true)
	r.waitFor("the objects of the deleted replay go", func() bool {
		for _, key := range r.fake.Keys() {
			if strings.Contains(key, id) {
				return false
			}
		}
		return true
	})
}

// OWLEE_S3_* moves segments without a saved bucket, and a start refuses
// variables that name another bucket than the saved one that holds blobs.
func TestOwleeS3VariablesMoveSegmentsAndKeepTheSavedBucket(t *testing.T) {
	t.Parallel()
	fake := fakes3.Start(t)
	var opts []harness.Option
	for name, value := range fake.Env() {
		opts = append(opts, harness.Env(name, value))
	}
	base := newRig(t, opts...)
	r := &bucketRig{rig: base, root: base.s.Owner(), fake: fake}
	a := r.errorApp(true)
	id := replayID()
	r.ingest(a, envelope(newSegment(t, id, 0), nil)).Expect(200)
	r.waitLocations(id, "s3")
	if got := r.fake.Get(fmt.Sprintf("%s/replays/%s/%s/0", fakes3.Prefix, a.ID, id)); len(got) == 0 {
		t.Fatal("the segment is not in the bucket of OWLEE_S3_*")
	}

	saved := newRig(t)
	sr := &bucketRig{rig: saved, root: saved.s.Owner(), fake: fakes3.Start(t)}
	sa := sr.errorApp(true)
	sid := replayID()
	sr.ingest(sa, envelope(newSegment(t, sid, 0), nil)).Expect(200)
	sr.root.Put("/api/admin/storage/bucket", sr.fake.Body(fakes3.Secret)).Expect(200)
	sr.blobsInS3(true)
	sr.waitLocations(sid, "s3")
	sr.s.Stop()
	for name, value := range sr.fake.Env() {
		sr.s.SetEnv(name, value)
	}
	if out := sr.s.CLI("", "migrate"); out.Code != 0 {
		t.Fatalf("the saved bucket in OWLEE_S3_* was refused: %s", out.Stderr)
	}
	sr.s.SetEnv("OWLEE_S3_PREFIX", "other")
	if out := sr.s.CLI("", "migrate"); out.Code == 0 || !strings.Contains(out.Stderr, "another bucket") {
		t.Fatalf("another bucket was accepted: %d %s", out.Code, out.Stderr)
	}
}
