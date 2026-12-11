package storage

import (
	"net/http"
	"strings"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// Register adds the Admin > Storage routes. Every one is for the root user only.
func Register(r *app.Routes, a *app.App) {
	r.Product(app.ProductAdmin, "GET /admin/storage", view(a))
	r.Product(app.ProductAdmin, "PUT /admin/storage", setSwitch(a))
	r.Product(app.ProductAdmin, "PUT /admin/storage/bucket", saveBucket(a))
	r.Product(app.ProductAdmin, "DELETE /admin/storage/bucket", removeBucket(a))
}

type bucketView struct {
	Endpoint    string `json:"endpoint"`
	Region      string `json:"region"`
	Bucket      string `json:"bucket"`
	Prefix      string `json:"prefix"`
	AccessKeyID string `json:"access_key_id"`
	HasSecret   bool   `json:"has_secret"`
	PathStyle   bool   `json:"path_style"`
}

type storageView struct {
	Bucket     *bucketView `json:"bucket"`
	BlobsInS3  bool        `json:"blobs_in_s3"`
	InDatabase int64       `json:"in_database"`
	InBucket   int64       `json:"in_bucket"`
	MoveError  *string     `json:"move_error"`
	// The bucket and the switch come from OWLEE_S3_*, and the routes that change them answer 409.
	FromEnvironment bool `json:"from_environment"`
}

// fromEnvironment refuses a change to the bucket or the switch while OWLEE_S3_* sets them.
func fromEnvironment(a *app.App) error {
	if a.Config.S3 != nil {
		return app.Conflict("OWLEE_S3_* sets the bucket. Change the environment variables and restart Owlee.")
	}
	return nil
}

func writeView(w http.ResponseWriter, r *http.Request, a *app.App) error {
	settings, err := settingsOf(r.Context(), a)
	if err != nil {
		return err
	}
	counts, err := CountBlobs(r.Context(), a.DB)
	if err != nil {
		return err
	}
	out := storageView{
		BlobsInS3:       settings.BlobsInS3,
		InDatabase:      counts.InDatabase,
		InBucket:        counts.InBucket,
		MoveError:       stateOf(a).currentMoveError(),
		FromEnvironment: a.Config.S3 != nil,
	}
	if config := settings.Bucket; config != nil {
		out.Bucket = &bucketView{
			Endpoint:    config.Endpoint,
			Region:      config.Region,
			Bucket:      config.Bucket,
			Prefix:      config.Prefix,
			AccessKeyID: config.AccessKeyID,
			HasSecret:   config.SecretAccessKey != "",
			PathStyle:   config.PathStyle,
		}
	}
	app.WriteJSON(w, http.StatusOK, out)
	return nil
}

func view(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		if _, err := a.RequireRoot(r); err != nil {
			return err
		}
		return writeView(w, r, a)
	}
}

type bucketBody struct {
	Endpoint    string `json:"endpoint"`
	Region      string `json:"region,omitempty"`
	Bucket      string `json:"bucket"`
	Prefix      string `json:"prefix,omitempty"`
	AccessKeyID string `json:"access_key_id"`
	// Empty keeps the saved secret.
	SecretAccessKey string `json:"secret_access_key,omitempty"`
	PathStyle       bool   `json:"path_style,omitempty"`
}

// saveBucket saves the bucket after a probe that puts, gets, and deletes one object.
func saveBucket(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		ctx := r.Context()
		actor, err := a.RequireCaller(r)
		if err != nil {
			return err
		}
		var body bucketBody
		if err := app.DecodeJSON(r, &body); err != nil {
			return err
		}
		if err := a.EnsureRoot(ctx, actor); err != nil {
			return err
		}
		if err := fromEnvironment(a); err != nil {
			return err
		}
		saved, err := LoadSettings(ctx, a.DB, a.Config.AppKey)
		if err != nil {
			return err
		}
		secret := strings.TrimSpace(body.SecretAccessKey)
		if secret == "" {
			if saved.Bucket != nil {
				secret = saved.Bucket.SecretAccessKey
			}
			if secret == "" {
				return app.Field("secret_access_key", "Enter the secret access key.")
			}
		}
		for _, field := range [][2]string{{"endpoint", body.Endpoint}, {"bucket", body.Bucket}, {"access_key_id", body.AccessKeyID}} {
			if strings.TrimSpace(field[1]) == "" {
				return app.Field(field[0], "Enter a value.")
			}
		}
		config := Config{
			Endpoint:        strings.TrimSpace(body.Endpoint),
			Region:          strings.TrimSpace(body.Region),
			Bucket:          strings.TrimSpace(body.Bucket),
			Prefix:          strings.TrimSpace(body.Prefix),
			AccessKeyID:     strings.TrimSpace(body.AccessKeyID),
			SecretAccessKey: secret,
			PathStyle:       body.PathStyle,
		}
		if old := saved.Bucket; old != nil &&
			(old.Endpoint != config.Endpoint || old.Bucket != config.Bucket || old.Prefix != config.Prefix) {
			counts, err := CountBlobs(ctx, a.DB)
			if err != nil {
				return err
			}
			if counts.InBucket > 0 {
				return app.Conflict("Blobs are stored in the saved bucket. Turn off Store in the bucket and wait until they are back in the database before you change the endpoint, bucket, or prefix.")
			}
		}
		client, err := NewClient(config)
		if err != nil {
			return app.Field("endpoint", Summary(err))
		}
		if err := client.Probe(ctx); err != nil {
			return app.Field("endpoint", "Owlee could not write to the bucket: "+Summary(err)+".")
		}
		now := platform.Now()
		if err := SaveSettings(ctx, a.DB, a.Config.AppKey, Settings{Bucket: &config, BlobsInS3: saved.BlobsInS3}, now); err != nil {
			return err
		}
		_ = app.InsertAudit(ctx, a.DB, &actor.ID, "instance.storage_bucket_saved", "installation", nil, now)
		StartPass(ctx, a)
		return writeView(w, r, a)
	}
}

func removeBucket(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		ctx := r.Context()
		actor, err := a.RequireRoot(r)
		if err != nil {
			return err
		}
		if err := fromEnvironment(a); err != nil {
			return err
		}
		saved, err := LoadSettings(ctx, a.DB, a.Config.AppKey)
		if err != nil {
			return err
		}
		inBucket := saved.BlobsInS3
		if !inBucket {
			counts, err := CountBlobs(ctx, a.DB)
			if err != nil {
				return err
			}
			inBucket = counts.InBucket > 0
		}
		if inBucket {
			return app.Conflict("Blobs are stored in the bucket. Turn off Store in the bucket and wait until they are back in the database.")
		}
		now := platform.Now()
		if err := SaveSettings(ctx, a.DB, a.Config.AppKey, Settings{}, now); err != nil {
			return err
		}
		_ = app.InsertAudit(ctx, a.DB, &actor.ID, "instance.storage_bucket_removed", "installation", nil, now)
		return writeView(w, r, a)
	}
}

func setSwitch(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		ctx := r.Context()
		actor, err := a.RequireCaller(r)
		if err != nil {
			return err
		}
		var body struct {
			_         struct{} `body:"SwitchBody"`
			BlobsInS3 bool     `json:"blobs_in_s3"`
		}
		if err := app.DecodeJSON(r, &body); err != nil {
			return err
		}
		if err := a.EnsureRoot(ctx, actor); err != nil {
			return err
		}
		if err := fromEnvironment(a); err != nil {
			return err
		}
		saved, err := LoadSettings(ctx, a.DB, a.Config.AppKey)
		if err != nil {
			return err
		}
		if body.BlobsInS3 && saved.Bucket == nil {
			return app.Conflict("Save a bucket first.")
		}
		now := platform.Now()
		saved.BlobsInS3 = body.BlobsInS3
		if err := SaveSettings(ctx, a.DB, a.Config.AppKey, saved, now); err != nil {
			return err
		}
		action := "instance.storage_blobs_to_database"
		if body.BlobsInS3 {
			action = "instance.storage_blobs_to_bucket"
		}
		_ = app.InsertAudit(ctx, a.DB, &actor.ID, action, "installation", nil, now)
		StartPass(ctx, a)
		return writeView(w, r, a)
	}
}
