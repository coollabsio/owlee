// Package s3 checks the S3 client against an in-memory fake. Each test drives
// a client call through the binary: the probe of
// PUT /api/admin/storage/bucket, the mover behind the storage switch, a
// segment read from the bucket, and the daily sweep.
package s3

import (
	"bytes"
	"fmt"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/coollabsio/owlee/conformance/harness"
	"github.com/coollabsio/owlee/conformance/harness/fakes3"
)

func TestS3PutAndGetRoundTripUnderThePrefix(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	id := newReplayID()
	r.ingest(id, 0)
	original := r.root.Get(r.segmentPath(id, 0)).Expect(200).Body
	r.saveBucket()
	r.blobsInS3(true)
	r.waitLocations(id, "s3")
	if got := r.fake.Get(r.object(id, 0)); !bytes.Equal(got, original) {
		t.Fatalf("object %q, want %q", got, original)
	}
	eq(t, r.fake.Keys(), []string{r.object(id, 0)}, "the one object is under the prefix")
	if got := r.root.Get(r.segmentPath(id, 0)).Expect(200).Body; !bytes.Equal(got, original) {
		t.Fatalf("a segment in the bucket reads %q, want %q", got, original)
	}
}

func TestS3GetOfAMissingKeyIs404(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	id := newReplayID()
	r.ingest(id, 0)
	r.saveBucket()
	r.blobsInS3(true)
	r.waitLocations(id, "s3")
	r.fake.Remove(r.object(id, 0))
	r.root.Get(r.segmentPath(id, 0)).Expect(404)
}

func TestS3GetOverMaxBytesFails(t *testing.T) {
	t.Parallel()
	const limit = 64 * 1024
	// hook: env a small read cap, so an object one byte over it is quick to plant
	r := newRig(t, harness.Env("OWLEE_REPLAY_MAX_BODY_BYTES", fmt.Sprint(limit)))
	id := newReplayID()
	r.ingest(id, 0)
	r.saveBucket()
	r.blobsInS3(true)
	r.waitLocations(id, "s3")
	r.fake.Plant(r.object(id, 0), bytes.Repeat([]byte{7}, limit+1))
	r.root.Get(r.segmentPath(id, 0)).Expect(500)
	r.fake.Plant(r.object(id, 0), bytes.Repeat([]byte{7}, limit))
	if n := len(r.root.Get(r.segmentPath(id, 0)).Expect(200).Body); n != limit {
		t.Fatalf("read %d bytes", n)
	}
}

func TestS3DeleteRemovesTheObjectAndIgnoresAMissingOne(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	id := newReplayID()
	r.ingest(id, 0)
	r.ingest(id, 1)
	r.saveBucket()
	r.blobsInS3(true)
	r.waitLocations(id, "s3,s3")
	// The row of a missing object is deleted when the blobs come back.
	r.fake.Remove(r.object(id, 1))
	r.blobsInS3(false)
	r.waitLocations(id, "db+data")
	eq(t, r.fake.Keys(), []string{}, "the objects are gone")
}

func TestS3ListPagesThroughEveryObjectWithoutThePrefix(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	id := newReplayID()
	r.ingest(id, 0)
	r.saveBucket()
	r.blobsInS3(true)
	r.waitLocations(id, "s3")
	r.fake.PageSize(2)
	orphans := []string{}
	for n := 1; n <= 5; n++ {
		orphans = append(orphans, fmt.Sprintf("owlee/replays/a1/r1/%d", n))
	}
	orphans = append(orphans, "owlee/sourcemaps/b1/d1/map", "owlee/sourcemaps/b1/d1/minified")
	foreign := []string{"owlee/.owlee-probe/x", "owlee/backups/db", "owlee/replays/a1/r1/x", "owlee/sourcemaps/b1/d1/other", "replays/a1/r1/1"}
	for _, key := range append(append([]string{}, orphans...), foreign...) {
		r.fake.Plant(key, []byte("x"))
	}
	r.fake.Age(48 * time.Hour)
	young := "owlee/replays/a1/r2/1"
	r.fake.Plant(young, []byte("x"))
	// The sweep deletes the orphans of a page before it lists the next one, so
	// the keys are already right before the last page of sourcemaps/ is listed.
	listed := r.fake.LastPages("owlee/sourcemaps/")
	r.sweep(func() bool {
		return len(r.fake.Keys()) == len(foreign)+2 && r.fake.LastPages("owlee/sourcemaps/") > listed
	})
	// Only orphans of Owlee's form that are older than a day go. A row's object stays.
	want := append(append([]string{}, foreign...), young, r.object(id, 0))
	got := r.fake.Keys()
	eq(t, sorted(got), sorted(want), "the sweep keeps foreign, young, and referenced objects")
	pages := map[string]int{}
	for _, query := range r.fake.ListCalls() {
		if query.Get("max-keys") != "1000" {
			t.Fatalf("max-keys %q", query.Get("max-keys"))
		}
		pages[query.Get("prefix")]++
	}
	// 5 orphans, x, the row's object, and the young one: 8 keys in pages of 2.
	eq(t, pages, map[string]any{"owlee/replays/": 4, "owlee/sourcemaps/": 2}, "list pages per prefix")
	r.root.Get(r.segmentPath(id, 0)).Expect(200)
}

func TestS3ListReturnsAtMost1000KeysPerPage(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.saveBucket()
	for index := range 1001 {
		r.fake.Plant(fmt.Sprintf("owlee/replays/a/r/%d", index), nil)
	}
	r.fake.Age(48 * time.Hour)
	r.sweep(func() bool { return len(r.fake.Keys()) == 0 })
	var tokens []string
	for _, query := range r.fake.ListCalls() {
		if query.Get("prefix") == "owlee/replays/" {
			tokens = append(tokens, query.Get("continuation-token"))
		}
	}
	// The first page ends at the 1000th key in key order, "owlee/replays/a/r/998".
	eq(t, tokens, []string{"", "owlee/replays/a/r/998"}, "two pages of the replays prefix")
}

func TestS3ProbeSucceedsAndLeavesNothingBehind(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.root.Put("/api/admin/storage/bucket", r.fake.Body(fakes3.Secret)).Expect(200).Eq("bucket.endpoint", r.fake.Endpoint)
	eq(t, r.fake.Keys(), []string{}, "the probe object is deleted")
}

func TestS3ProbeFailuresHaveAReadableSummary(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	refused := func(body map[string]any, want string) {
		t.Helper()
		r.root.Put("/api/admin/storage/bucket", body).Expect(422).Eq("fields.endpoint", "Owlee could not write to the bucket: "+want+".")
	}
	r.fake.Fail(true)
	refused(r.fake.Body(fakes3.Secret), "the S3 request was refused (500 InternalError)")
	r.fake.Fail(false)
	other := r.fake.Body(fakes3.Secret)
	other["access_key_id"] = "other"
	refused(other, "the S3 request was refused (403 AccessDenied)")
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	endpoint := "http://" + closed.Addr().String()
	closed.Close()
	body := r.fake.Body(fakes3.Secret)
	body["endpoint"] = endpoint
	refused(body, "the connection to the storage endpoint failed")
	r.root.Get("/api/admin/storage").Expect(200).Eq("bucket", nil)
}

func sorted(keys []string) []string { return slices.Sorted(slices.Values(keys)) }
