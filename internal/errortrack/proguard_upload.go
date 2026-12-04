package errortrack

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/errortrack/proguard"
	"github.com/coollabsio/owlee/internal/platform"
)

// ProGuard and R8 mapping uploads with `sentry-cli proguard upload` (alias
// `upload-proguard`) and the Sentry Android Gradle plugin: the chunk upload of
// sourcemaps.go, then the debug file assemble route, which stores ProGuard
// mappings only. A mapping is a bundle of kind 'proguard' with one
// sourcemap_files row whose debug_id is the mapping's UUID, so storage,
// retention, the list, and the delete are the ones of source maps.

// One sentry-cli call names each mapping file once.
const maxDifsPerAssemble = 32

type difRequest struct {
	Name    string   `json:"name"`
	DebugID *string  `json:"debug_id"`
	Chunks  []string `json:"chunks"`
}

func (h *handlers) registerProguard(r *app.Routes) {
	r.Open("POST /0/projects/{org}/{project}/files/difs/assemble/", h.assembleDifs)
}

// assembleDifs answers each checksum with an assemble answer. Files that are
// not ProGuard mappings get `error` with a detail, which sentry-cli prints.
func (h *handlers) assembleDifs(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	owner, err := h.uploader(r)
	if err != nil {
		return err
	}
	var request map[string]difRequest
	if err := app.DecodeJSON(r, &request); err != nil {
		var rejection *app.Error
		if errors.As(err, &rejection) && rejection.Kind == app.KindPlain {
			return app.BadRequest(rejection.Error())
		}
		return err
	}
	if len(request) > maxDifsPerAssemble {
		return app.BadRequest(fmt.Sprintf("Assemble at most %d files at once.", maxDifsPerAssemble))
	}
	apps, err := resolveUploadApps(ctx, h.a.DB, owner, []string{r.PathValue("project")})
	if err != nil {
		return err
	}
	checksums := make([]string, 0, len(request))
	for checksum := range request {
		checksums = append(checksums, checksum)
	}
	slices.Sort(checksums)
	answers := map[string]assembleAnswer{}
	for _, text := range checksums {
		file := request[text]
		checksum, err := parseSHA1(text)
		if err != nil {
			return app.BadRequest("Failed to deserialize the JSON body into the target type: checksum: " + err.Error())
		}
		for index, chunk := range file.Chunks {
			if file.Chunks[index], err = parseSHA1(chunk); err != nil {
				return app.BadRequest(fmt.Sprintf("Failed to deserialize the JSON body into the target type: chunks[%d]: %v", index, err))
			}
		}
		answer, err := h.assembleMapping(ctx, owner.WorkspaceID, apps[0], checksum, file)
		if err != nil {
			return err
		}
		answers[text] = answer
	}
	app.WriteJSON(w, http.StatusOK, answers)
	return nil
}

// mappingID is the UUID in a name of the form `/proguard/<uuid>.txt`, which
// sentry-cli sends, also when `--uuid` sets it.
func mappingID(name string) (uuid.UUID, bool) {
	base, ok := strings.CutSuffix(path.Base(name), ".txt")
	if !ok || len(base) != 36 {
		return uuid.UUID{}, false
	}
	id, err := uuid.Parse(base)
	return id, err == nil
}

// mappingKey is the bundle checksum of a mapping: the same file uploaded with
// another UUID is another mapping.
func mappingKey(checksum string, id uuid.UUID) string {
	return sha1Of([]byte(checksum + "/" + id.String()))
}

func (h *handlers) assembleMapping(ctx context.Context, workspaceID platform.ID, appID, checksum string, file difRequest) (assembleAnswer, error) {
	db := h.a.DB
	if path.Ext(file.Name) != ".txt" {
		return assembleError("Owlee stores only ProGuard mappings as debug files. Upload JavaScript source maps with `sentry-cli sourcemaps upload`."), nil
	}
	id, named := mappingID(file.Name)
	if named {
		if linked, err := h.linkKnownMapping(ctx, workspaceID, mappingKey(checksum, id), appID); err != nil || linked {
			return assembleOK, err
		}
	}
	if len(file.Chunks) == 0 {
		return assembleError("The mapping is empty."), nil
	}
	maxBytes := h.a.Config.Ingest.SourcemapMaxBundleBytes
	tooLarge := assembleError(fmt.Sprintf("The mapping is larger than %d bytes.", maxBytes))
	if len(file.Chunks) > (maxBytes+chunkSize-1)/chunkSize {
		return tooLarge, nil
	}
	var missing []string
	total := 0
	for _, chunk := range file.Chunks {
		var size int64
		err := db.QueryRowContext(ctx,
			"SELECT CAST(LENGTH(data) AS BIGINT) FROM sourcemap_chunks WHERE workspace_id = $1 AND sha1 = $2",
			workspaceID.String(), chunk).Scan(&size)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			if !slices.Contains(missing, chunk) {
				missing = append(missing, chunk)
			}
		case err != nil:
			return assembleAnswer{}, err
		default:
			total += int(size)
		}
	}
	if len(missing) > 0 {
		return assembleMissing(missing), nil
	}
	if total > maxBytes {
		return tooLarge, nil
	}

	state := sourcemaps(h.a)
	select {
	case state.assembly <- struct{}{}:
	case <-ctx.Done():
		return assembleAnswer{}, ctx.Err()
	}
	defer func() { <-state.assembly }()
	data := make([]byte, 0, total)
	for _, chunk := range file.Chunks {
		var part []byte
		err := db.QueryRowContext(ctx, "SELECT data FROM sourcemap_chunks WHERE workspace_id = $1 AND sha1 = $2",
			workspaceID.String(), chunk).Scan(&part)
		if errors.Is(err, sql.ErrNoRows) {
			return assembleMissing([]string{chunk}), nil
		}
		if err != nil {
			return assembleAnswer{}, err
		}
		data = append(data, part...)
	}
	if joined := sha1Of(data); joined != checksum {
		return assembleError(fmt.Sprintf("The chunks join to the SHA-1 %s, not the checksum %s.", joined, checksum)), nil
	}
	if _, err := proguard.Parse(string(data)); err != nil {
		return assembleError(fmt.Sprintf("The file is not a valid ProGuard mapping: %v.", err)), nil
	}
	if !named {
		id = proguard.UUID(data)
	}
	key := mappingKey(checksum, id)
	if linked, err := h.linkKnownMapping(ctx, workspaceID, key, appID); err != nil || linked {
		return assembleOK, err
	}
	compressed := gzipBytes(data)
	var used int64
	if err := db.QueryRowContext(ctx,
		"SELECT CAST(COALESCE(SUM(f.size), 0) AS BIGINT) FROM sourcemap_files f "+
			"JOIN sourcemap_bundles b ON b.id = f.bundle_id "+
			"WHERE f.app_id = $1 AND b.kind = 'proguard' AND f.debug_id <> $2",
		appID, id.String()).Scan(&used); err != nil {
		return assembleAnswer{}, err
	}
	if capacity := int64(h.a.Config.Ingest.ProguardMaxAppBytes); used+int64(len(compressed)) > capacity {
		return assembleError(fmt.Sprintf("The app keeps %d bytes of ProGuard mappings, and this one would pass its cap of %d bytes. "+
			"Delete old mappings on the app's page.", used, capacity)), nil
	}
	if err := h.storeMapping(ctx, workspaceID, appID, key, id, compressed, file.Chunks); err != nil {
		return assembleAnswer{}, err
	}
	proguardMappings(h.a).forget(appID, []uuid.UUID{id})
	return assembleOK, nil
}

// linkKnownMapping links the workspace's mapping of this key to the app, and
// reports whether there is one.
func (h *handlers) linkKnownMapping(ctx context.Context, workspaceID platform.ID, key, appID string) (bool, error) {
	var bundleID string
	err := h.a.DB.QueryRowContext(ctx,
		"SELECT id FROM sourcemap_bundles WHERE workspace_id = $1 AND checksum = $2 AND kind = 'proguard'",
		workspaceID.String(), key).Scan(&bundleID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, linkBundle(ctx, h.a.DB, bundleID, []string{appID})
}

// storeMapping is one transaction: the bundle, its app, the file row, and the
// used chunks deleted. A UUID the app already has is replaced.
func (h *handlers) storeMapping(ctx context.Context, workspaceID platform.ID, appID, key string, id uuid.UUID, compressed []byte, chunks []string) error {
	now := platform.Now().Millis()
	bundleID := platform.NewID().String()
	tx, err := h.a.DB.BeginImmediate(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx,
		"INSERT INTO sourcemap_bundles (id, workspace_id, checksum, release, dist, file_count, skipped_count, created_at, kind) "+
			"VALUES ($1, $2, $3, NULL, NULL, 1, 0, $4, 'proguard') ON CONFLICT (workspace_id, checksum) DO NOTHING",
		bundleID, workspaceID.String(), key, now)
	if err != nil {
		return err
	}
	if inserted, err := result.RowsAffected(); err != nil || inserted == 0 {
		if err != nil {
			return err
		}
		// Another server process stored the same mapping first.
		_ = tx.Rollback()
		_, err := h.linkKnownMapping(ctx, workspaceID, key, appID)
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO sourcemap_bundle_apps (bundle_id, app_id) VALUES ($1, $2)",
		bundleID, appID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO sourcemap_files (app_id, debug_id, bundle_id, url, map_gz, minified_gz, size, last_used_at) "+
			"VALUES ($1, $2, $3, $4, $5, NULL, $6, $7) "+
			"ON CONFLICT (app_id, debug_id) DO UPDATE SET bundle_id = excluded.bundle_id, url = excluded.url, "+
			"map_gz = excluded.map_gz, minified_gz = NULL, size = excluded.size, "+
			"last_used_at = excluded.last_used_at, location = 'db'",
		appID, id.String(), bundleID, "proguard/"+id.String()+".txt", compressed, int64(len(compressed)), now); err != nil {
		return err
	}
	for _, chunk := range chunks {
		if _, err := tx.ExecContext(ctx, "DELETE FROM sourcemap_chunks WHERE workspace_id = $1 AND sha1 = $2",
			workspaceID.String(), chunk); err != nil {
			return err
		}
	}
	return tx.Commit()
}
