package instancesettings

import (
	"strings"
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
	"github.com/coollabsio/owlee/conformance/harness/fakes3"
)

func TestRootSavesAnS3BucketAfterAProbe(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	root := s.Owner().As("", "")
	fake := fakes3.Start(t)
	// The fake checks the key id, not the signature.
	const secret = "Zq7-unique-secret-value"
	body := func(endpoint, secret string) map[string]any {
		b := fake.Body(secret)
		b["endpoint"] = endpoint
		return b
	}

	s.Anon().Get("/api/admin/storage").Expect(401)
	s.Editor().Get("/api/admin/storage").Expect(403)
	root.Get("/api/admin/storage").Expect(200).Eq("", map[string]any{
		"bucket": nil, "blobs_in_s3": false, "in_database": 0, "in_bucket": 0, "move_error": nil, "from_environment": false,
	})

	switchTo := func(on bool) map[string]any { return map[string]any{"blobs_in_s3": on} }
	root.Put("/api/admin/storage", switchTo(true)).Expect(409)

	// The probe fails on a closed port, and nothing is saved.
	problem := root.Put("/api/admin/storage/bucket", body("http://127.0.0.1:9", secret)).Expect(422)
	if !strings.HasPrefix(problem.Str("fields.endpoint"), "Owlee could not write to the bucket") {
		t.Fatalf("probe failure: %s", problem.Text())
	}
	// No saved secret to keep.
	root.Put("/api/admin/storage/bucket", body(fake.Endpoint, "")).Expect(422).
		Eq("fields.secret_access_key", "Enter the secret access key.")
	root.Get("/api/admin/storage").Expect(200).Eq("bucket", nil)

	view := root.Put("/api/admin/storage/bucket", body(fake.Endpoint, secret)).Expect(200)
	view.Eq("bucket", map[string]any{
		"endpoint": fake.Endpoint, "region": "", "bucket": fakes3.Bucket, "prefix": fakes3.Prefix,
		"access_key_id": fakes3.AccessKeyID, "has_secret": true, "path_style": true,
	})
	if strings.Contains(view.Text(), secret) {
		t.Fatalf("the view leaks the secret\n%s", view.Text())
	}
	var stored string
	// hook: sql the sealed value is visible only in the database
	if err := s.DB().QueryRow("SELECT s3_secret_access_key FROM instance_settings WHERE id = 1").Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored == "" || strings.Contains(stored, secret) {
		t.Fatalf("the secret is stored as %q", stored)
	}

	// An empty secret keeps the saved one, so the probe still passes.
	root.Put("/api/admin/storage/bucket", body(fake.Endpoint, "")).Expect(200)

	root.Put("/api/admin/storage", switchTo(true)).Expect(200).Eq("blobs_in_s3", true)
	root.Delete("/api/admin/storage/bucket").Expect(409)

	root.Put("/api/admin/storage", switchTo(false)).Expect(200)
	root.Delete("/api/admin/storage/bucket").Expect(200).Eq("bucket", nil)

	// hook: sql the audit log of installation actions has no route for the root user here
	rows, err := s.DB().Query("SELECT action FROM audit_events WHERE resource_type = 'installation' AND action LIKE 'instance.storage%' ORDER BY action")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var actions []string
	for rows.Next() {
		var action string
		if err := rows.Scan(&action); err != nil {
			t.Fatal(err)
		}
		actions = append(actions, action)
	}
	want := []string{"instance.storage_blobs_to_bucket", "instance.storage_blobs_to_database",
		"instance.storage_bucket_removed", "instance.storage_bucket_saved", "instance.storage_bucket_saved"}
	if strings.Join(actions, ",") != strings.Join(want, ",") {
		t.Fatalf("audit %v, want %v", actions, want)
	}
}

// The JSON body is read before the root check: a non-root caller with a bad
// body gets 422, and with a good body 403.
func TestStorageRoutesReadTheBodyBeforeTheRootCheck(t *testing.T) {
	t.Parallel()
	s := harness.Start(t)
	editor := s.Editor()
	editor.Put("/api/admin/storage", map[string]any{}).Expect(422)
	editor.Put("/api/admin/storage", map[string]any{"blobs_in_s3": true}).Expect(403)
	editor.Put("/api/admin/storage/bucket", map[string]any{}).Expect(422)
	editor.Put("/api/admin/storage/bucket", fakes3.Start(t).Body("secret")).Expect(403)
}

func TestOwleeS3VariablesSetTheBucketAndLockTheRoutes(t *testing.T) {
	t.Parallel()
	fake := fakes3.Start(t)
	var opts []harness.Option
	for name, value := range fake.Env() {
		opts = append(opts, harness.Env(name, value))
	}
	s := harness.Start(t, opts...)
	root := s.Owner().As("", "")

	view := root.Get("/api/admin/storage").Expect(200)
	view.Eq("from_environment", true).Eq("blobs_in_s3", true).Eq("bucket", map[string]any{
		"endpoint": fake.Endpoint, "region": "", "bucket": fakes3.Bucket, "prefix": fakes3.Prefix,
		"access_key_id": fakes3.AccessKeyID, "has_secret": true, "path_style": true,
	})
	root.Put("/api/admin/storage", map[string]any{"blobs_in_s3": false}).Expect(409)
	root.Put("/api/admin/storage/bucket", fake.Body(fakes3.Secret)).Expect(409)
	root.Delete("/api/admin/storage/bucket").Expect(409)
	// hook: sql the environment never writes the bucket to the database
	var saved *string
	if err := s.DB().QueryRow("SELECT s3_endpoint FROM instance_settings WHERE id = 1").Scan(&saved); err != nil {
		t.Fatal(err)
	}
	if saved != nil {
		t.Fatalf("the bucket from the environment was saved: %s", *saved)
	}
}
