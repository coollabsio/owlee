package sourcemaps

import (
	"strings"
	"testing"
	"time"

	"github.com/coollabsio/owlee/conformance/harness"
	"github.com/coollabsio/owlee/conformance/harness/fakes3"
)

// The storage routes start the mover, and a restart starts the sweep.
func TestSourceMapsMoveToTheBucketAndBack(t *testing.T) {
	t.Parallel()
	const urlA = "https://shop.example/assets/index-DG_4suBc.js"
	r := newRig(t)
	root := r.s.Owner()
	fake := fakes3.Start(t)
	shop := r.app(r.editor, "Shop")
	admin := r.app(r.editor, "Admin")
	token := r.uploader(r.editor)
	r.uploadBundle(token, buildA, []string{shop.Slug, admin.Slug})
	bundleID := r.bundleID(r.editor, buildA)
	waitFor := func(why string, done func() bool) {
		t.Helper()
		// hook: wait the mover and the sweep run detached; a pass asked for while one runs starts on the next 15 s tick
		deadline := time.Now().Add(30 * time.Second)
		for !done() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out: %s\n%s", why, r.s.Logs())
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	locations := func() string {
		// hook: sql where a file's blobs are has no route
		rows, err := r.s.DB().Query("SELECT location FROM sourcemap_files WHERE bundle_id = $1 ORDER BY app_id", bundleID)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var location string
			if err := rows.Scan(&location); err != nil {
				t.Fatal(err)
			}
			out = append(out, location)
		}
		return strings.Join(out, ",")
	}
	blobsInS3 := func(on bool) {
		t.Helper()
		root.Put("/api/admin/storage", map[string]any{"blobs_in_s3": on}).Expect(200)
	}

	root.Put("/api/admin/storage/bucket", fake.Body(fakes3.Secret)).Expect(200)
	blobsInS3(true)
	waitFor("both rows in s3", func() bool { return locations() == "s3,s3" })
	// Both apps' rows share the bundle's objects.
	mapKey := fakes3.Prefix + "/sourcemaps/" + bundleID + "/" + buildADebugID + "/map"
	if fake.Get(mapKey) == nil {
		t.Fatalf("no %s in %v", mapKey, fake.Keys())
	}
	maps := 0
	for _, key := range fake.Keys() {
		if strings.Contains(key, bundleID) && strings.HasSuffix(key, "/map") {
			maps++
		}
	}
	eq(t, maps, 1, "one map object for the bundle")

	// The cache was never built, so this event reads the map from the bucket.
	event := r.ingest(shop, browserEvent(urlA, buildADebugID, frame{3, 846, "e"}))
	eq(t, harness.At(frames(event)[0], "function"), "parseOrderTotal", "function")

	// One app deletes the bundle; the other still needs the objects.
	eq(t, r.deleteBundle(r.editor, shop, bundleID), 204, "delete")
	fake.Age(48 * time.Hour)
	before := len(fake.ListCalls())
	r.s.Stop()
	// hook: sql free the dead process's scheduler lease so the new one sweeps at once
	r.s.Exec("UPDATE scheduler_lock SET expires_at = 0")
	r.s.Restart()
	waitFor("the sweep", func() bool {
		for _, query := range fake.ListCalls()[before:] {
			if query.Get("prefix") == fakes3.Prefix+"/sourcemaps/" {
				return true
			}
		}
		return false
	})
	// hook: wait the sweep deletes the listed objects after the list call returns
	time.Sleep(200 * time.Millisecond)
	if fake.Get(mapKey) == nil {
		t.Fatalf("the sweep took an object a row needs: %v", fake.Keys())
	}

	blobsInS3(false)
	waitFor("the row back in the database", func() bool { return locations() == "db" })
	if n := r.count("SELECT CAST(LENGTH(map_gz) AS BIGINT) FROM sourcemap_files WHERE app_id = $1", admin.ID); n == 0 {
		t.Fatal("the map is empty")
	}
	waitFor("the objects go", func() bool {
		for _, key := range fake.Keys() {
			if strings.Contains(key, "sourcemaps/") {
				return false
			}
		}
		return true
	})

	// The last app deletes the bundle: the next mover pass deletes the objects, without the sweep.
	blobsInS3(true)
	waitFor("the row in s3", func() bool { return locations() == "s3" })
	eq(t, r.deleteBundle(r.editor, admin, bundleID), 204, "delete")
	blobsInS3(true)
	waitFor("the objects of the deleted bundle go", func() bool { return fake.Get(mapKey) == nil })
	// The mover deletes the object before its queue row.
	waitFor("the queue drained", func() bool { return r.count("SELECT CAST(COUNT(*) AS BIGINT) FROM blob_deletions") == 0 })
}
