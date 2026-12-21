package errortrack

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// Source map uploads with the Sentry tools: `sentry-cli sourcemaps upload`
// and the bundler plugins. Only API tokens with `sourcemaps:write` reach these
// routes, so a cookie gets 401 and the routes need no CSRF guard. `{org}` is
// ignored, because the token names its workspace. The bundle list and delete
// of an error app are dashboard routes.

const (
	bundlePageSize   = 50
	chunkSize        = 8 * 1024 * 1024
	chunksPerRequest = 2
	maxRequestSize   = chunkSize * chunksPerRequest
	// The body limit of the chunk upload route.
	chunkUploadBodyLimit = maxRequestSize + 64*1024
)

func (h *handlers) registerSourcemaps(r *app.Routes) {
	r.Open("GET /0/organizations/{org}/", h.organization)
	r.Open("GET /0/organizations/{org}/chunk-upload/", h.chunkOptions)
	r.Open("POST /0/organizations/{org}/chunk-upload/", h.uploadChunks)
	r.Open("POST /0/organizations/{org}/artifactbundle/assemble/", h.assemble)
	r.Product(app.ProductErrors, "GET /error-apps/{id}/sourcemaps", h.listBundles)
	r.Product(app.ProductErrors, "DELETE /error-apps/{id}/sourcemaps/{bundle_id}", h.deleteBundle)
}

// uploader is the token owner of an upload: 401 without a valid token, 403
// without `sourcemaps:write` or for a workspace member.
func (h *handlers) uploader(r *http.Request) (*app.Member, error) {
	token, ok := app.Bearer(r.Header)
	if !ok {
		return nil, app.Unauthorized()
	}
	owner, scopes, err := h.a.AuthenticateToken(r.Context(), token, platform.Now())
	if err != nil {
		return nil, err
	}
	needed := app.Scope{Product: app.ProductSourcemaps, Access: app.AccessWrite}
	if !containsScope(scopes, needed) {
		return nil, app.MissingScope(needed)
	}
	if owner.Role == app.RoleMember {
		return nil, app.Forbidden("Only a workspace admin can upload source maps.")
	}
	return owner, nil
}

func containsScope(scopes []app.Scope, needed app.Scope) bool {
	for _, scope := range scopes {
		if scope == needed {
			return true
		}
	}
	return false
}

// parseSHA1 is 40 hex digits, kept in lowercase. The error quotes the text.
func parseSHA1(text string) (string, error) {
	if len(text) == 40 {
		if _, err := hex.DecodeString(text); err == nil {
			return strings.ToLower(text), nil
		}
	}
	return "", fmt.Errorf("%s is not a SHA-1", strconv.Quote(text))
}

func sha1Of(data []byte) string {
	sum := sha1.Sum(data)
	return hex.EncodeToString(sum[:])
}

func publicOrigin(a *app.App) string {
	return strings.TrimRight(a.Config.PublicOrigin, "/")
}

func (h *handlers) organization(w http.ResponseWriter, r *http.Request) error {
	owner, err := h.uploader(r)
	if err != nil {
		return err
	}
	var name string
	if err := h.a.DB.QueryRowContext(r.Context(), "SELECT name FROM workspaces WHERE id = $1",
		owner.WorkspaceID.String()).Scan(&name); err != nil {
		return err
	}
	origin := publicOrigin(h.a)
	app.WriteJSON(w, http.StatusOK, map[string]any{
		"id":    owner.WorkspaceID.String(),
		"slug":  r.PathValue("org"),
		"name":  name,
		"links": map[string]any{"organizationUrl": origin, "regionUrl": origin},
	})
	return nil
}

// pathSegment percent-encodes all but ASCII letters, digits, and `-_.~`.
func pathSegment(text string) string {
	var out strings.Builder
	for _, b := range []byte(text) {
		alphanumeric := b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
		if alphanumeric || strings.IndexByte("-_.~", b) >= 0 {
			out.WriteByte(b)
		} else {
			fmt.Fprintf(&out, "%%%02X", b)
		}
	}
	return out.String()
}

// chunkOptions never lists zstd: the bundler plugins then compress the whole
// request, which Owlee does not read.
func (h *handlers) chunkOptions(w http.ResponseWriter, r *http.Request) error {
	if _, err := h.uploader(r); err != nil {
		return err
	}
	origin := publicOrigin(h.a)
	app.WriteJSON(w, http.StatusOK, map[string]any{
		"url":              origin + "/api/0/organizations/" + pathSegment(r.PathValue("org")) + "/chunk-upload/",
		"chunkSize":        chunkSize,
		"chunksPerRequest": chunksPerRequest,
		"maxRequestSize":   maxRequestSize,
		"maxFileSize":      h.a.Config.Ingest.SourcemapMaxBundleBytes,
		"maxWait":          60,
		"concurrency":      4,
		"hashAlgorithm":    "sha1",
		"compression":      []string{"gzip"},
		// sentry-cli 2.x uploads source maps in chunks only with `release_files`:
		// without it, a `--release` upload lists the release's files, which
		// Owlee does not serve. It uploads ProGuard mappings in chunks only
		// with `proguard`.
		"accept": []string{"release_files", "artifact_bundles", "artifact_bundles_v2", "proguard"},
	})
	return nil
}

// multipartError is the 400 of a multipart error: `Request payload is too
// large` for a body past the limit, and the error's own text otherwise.
func multipartError(err error) error {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return app.BadRequest("Request payload is too large")
	}
	return app.BadRequest(err.Error())
}

// uploadChunks stores each `file` or `file_gzip` part as one chunk. Its file
// name is the chunk's SHA-1. Chunks are kept per workspace.
func (h *handlers) uploadChunks(w http.ResponseWriter, r *http.Request) error {
	owner, err := h.uploader(r)
	if err != nil {
		return err
	}
	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "multipart/form-data" || params["boundary"] == "" {
		return app.BadRequest("Invalid `boundary` for `multipart/form-data` request")
	}
	reader := multipart.NewReader(http.MaxBytesReader(w, r.Body, chunkUploadBodyLimit), params["boundary"])
	now := platform.Now().Millis()
	tooLarge := app.BadRequest(fmt.Sprintf("A chunk can be at most %d bytes.", chunkSize))
	for {
		part, err := reader.NextRawPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return multipartError(err)
		}
		_, disposition, _ := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
		var compressed bool
		switch disposition["name"] {
		case "file":
		case "file_gzip":
			compressed = true
		default:
			continue
		}
		expected, err := parseSHA1(disposition["filename"])
		if err != nil {
			return app.BadRequest(fmt.Sprintf("The part file name must be the chunk's SHA-1: %v.", err))
		}
		limit := chunkSize
		if compressed {
			limit = maxRequestSize
		}
		raw, err := io.ReadAll(io.LimitReader(part, int64(limit)+1))
		if err != nil {
			return multipartError(err)
		}
		if len(raw) > limit {
			return tooLarge
		}
		data := raw
		if compressed {
			if data, err = gunzipChunk(raw); err != nil {
				return app.BadRequest(fmt.Sprintf("The chunk %s is not valid gzip.", expected))
			}
			if len(data) > chunkSize {
				return tooLarge
			}
		}
		actual := sha1Of(data)
		if actual != expected {
			return app.BadRequest(fmt.Sprintf("The chunk named %s has the SHA-1 %s.", expected, actual))
		}
		if _, err := h.a.DB.ExecContext(r.Context(),
			"INSERT INTO sourcemap_chunks (workspace_id, sha1, data, created_at) VALUES ($1, $2, $3, $4) "+
				"ON CONFLICT (workspace_id, sha1) DO NOTHING",
			owner.WorkspaceID.String(), actual, data, now); err != nil {
			return err
		}
	}
	w.WriteHeader(http.StatusOK)
	return nil
}

// gunzipChunk inflates at most one byte more than a chunk may hold.
func gunzipChunk(raw []byte) ([]byte, error) {
	reader, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	reader.Multistream(false)
	return io.ReadAll(io.LimitReader(reader, chunkSize+1))
}

type assembleRequest struct {
	Checksum string   `json:"checksum"`
	Chunks   []string `json:"chunks"`
	Projects []string `json:"projects"`
	Version  *string  `json:"version"`
	Dist     *string  `json:"dist"`
}

type assembleAnswer struct {
	State         string   `json:"state"`
	MissingChunks []string `json:"missingChunks"`
	Detail        *string  `json:"detail,omitempty"`
}

var assembleOK = assembleAnswer{State: "ok", MissingChunks: []string{}}

func assembleMissing(chunks []string) assembleAnswer {
	return assembleAnswer{State: "not_found", MissingChunks: append([]string{}, chunks...)}
}

func assembleError(detail string) assembleAnswer {
	return assembleAnswer{State: "error", MissingChunks: []string{}, Detail: &detail}
}

// decodeAssemble reads the JSON body. Every rejection is a 400, including the
// plain ones that app.DecodeJSON gives another status.
func decodeAssemble(r *http.Request) (*assembleRequest, error) {
	var request assembleRequest
	if err := app.DecodeJSON(r, &request); err != nil {
		var rejection *app.Error
		if errors.As(err, &rejection) && rejection.Kind == app.KindPlain {
			return nil, app.BadRequest(rejection.Error())
		}
		return nil, err
	}
	rejected := func(field string, err error) error {
		return app.BadRequest("Failed to deserialize the JSON body into the target type: " + field + ": " + err.Error())
	}
	checksum, err := parseSHA1(request.Checksum)
	if err != nil {
		return nil, rejected("checksum", err)
	}
	request.Checksum = checksum
	for index, chunk := range request.Chunks {
		parsed, err := parseSHA1(chunk)
		if err != nil {
			return nil, rejected(fmt.Sprintf("chunks[%d]", index), err)
		}
		request.Chunks[index] = parsed
	}
	return &request, nil
}

// assemble runs in the request and answers `ok`, `not_found`, or `error`. A
// bundle already stored in the workspace is linked to the named apps.
func (h *handlers) assemble(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	owner, err := h.uploader(r)
	if err != nil {
		return err
	}
	request, err := decodeAssemble(r)
	if err != nil {
		return err
	}
	answer, err := h.assembleBundle(ctx, owner, request)
	if err != nil {
		return err
	}
	app.WriteJSON(w, http.StatusOK, answer)
	return nil
}

func (h *handlers) assembleBundle(ctx context.Context, owner *app.Member, request *assembleRequest) (assembleAnswer, error) {
	if len(request.Projects) == 0 {
		return assembleAnswer{}, app.BadRequest("Name at least one project.")
	}
	db := h.a.DB
	workspaceID := owner.WorkspaceID
	apps, err := resolveUploadApps(ctx, db, owner, request.Projects)
	if err != nil {
		return assembleAnswer{}, err
	}
	if linked, err := linkKnownBundle(ctx, db, workspaceID, request.Checksum, apps); err != nil || linked {
		return assembleOK, err
	}
	if len(request.Chunks) == 0 {
		return assembleMissing(nil), nil
	}
	maxBytes := h.a.Config.Ingest.SourcemapMaxBundleBytes
	tooLarge := assembleError(fmt.Sprintf("The bundle is larger than %d bytes.", maxBytes))
	if len(request.Chunks) > (maxBytes+chunkSize-1)/chunkSize {
		return tooLarge, nil
	}
	var missing []string
	total := 0
	for _, chunk := range request.Chunks {
		var size int64
		err := db.QueryRowContext(ctx,
			"SELECT CAST(LENGTH(data) AS BIGINT) FROM sourcemap_chunks WHERE workspace_id = $1 AND sha1 = $2",
			workspaceID.String(), chunk).Scan(&size)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			if !containsString(missing, chunk) {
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
	// A request for the same checksum may have stored it while this one waited.
	if linked, err := linkKnownBundle(ctx, db, workspaceID, request.Checksum, apps); err != nil || linked {
		return assembleOK, err
	}
	zipped := make([]byte, 0, total)
	for _, chunk := range request.Chunks {
		var data []byte
		err := db.QueryRowContext(ctx, "SELECT data FROM sourcemap_chunks WHERE workspace_id = $1 AND sha1 = $2",
			workspaceID.String(), chunk).Scan(&data)
		if errors.Is(err, sql.ErrNoRows) {
			return assembleMissing([]string{chunk}), nil
		}
		if err != nil {
			return assembleAnswer{}, err
		}
		zipped = append(zipped, data...)
	}
	if joined := sha1Of(zipped); joined != request.Checksum {
		return assembleError(fmt.Sprintf("The chunks join to the SHA-1 %s, not the checksum %s.", joined, request.Checksum)), nil
	}
	parsed, err := parseBundle(zipped, limitsForBundle(len(zipped)))
	if err != nil {
		return assembleError(err.Error()), nil
	}
	if err := storeBundle(ctx, db, workspaceID, request, apps, parsed); err != nil {
		return assembleAnswer{}, err
	}
	return assembleOK, nil
}

func containsString(list []string, text string) bool {
	for _, item := range list {
		if item == text {
			return true
		}
	}
	return false
}

// resolveUploadApps reads each entry as an app slug or id. An app outside the
// workspace or the token's resource limit is 404.
func resolveUploadApps(ctx context.Context, db *platform.Database, owner *app.Member, projects []string) ([]string, error) {
	visible, err := resolveVisible(ctx, db, owner.WorkspaceID, owner.Limit)
	if err != nil {
		return nil, err
	}
	var apps []string
	for _, project := range projects {
		var id string
		err := db.QueryRowContext(ctx,
			"SELECT a.id FROM error_apps a JOIN projects pr ON pr.id = a.project_id "+
				"WHERE pr.workspace_id = $1 AND (a.slug = $2 OR a.id = $2)",
			owner.WorkspaceID.String(), project).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, app.NotFound()
		}
		if err != nil {
			return nil, err
		}
		if err := visible.require(id); err != nil {
			return nil, err
		}
		if !containsString(apps, id) {
			apps = append(apps, id)
		}
	}
	return apps, nil
}

func knownBundle(ctx context.Context, db platform.Querier, workspaceID platform.ID, checksum string) (string, bool, error) {
	var id string
	err := db.QueryRowContext(ctx, "SELECT id FROM sourcemap_bundles WHERE workspace_id = $1 AND checksum = $2",
		workspaceID.String(), checksum).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return id, err == nil, err
}

// linkKnownBundle links the workspace's bundle of this checksum, and reports
// whether there is one.
func linkKnownBundle(ctx context.Context, db *platform.Database, workspaceID platform.ID, checksum string, apps []string) (bool, error) {
	bundleID, found, err := knownBundle(ctx, db, workspaceID, checksum)
	if err != nil || !found {
		return false, err
	}
	return true, linkBundle(ctx, db, bundleID, apps)
}

// linkBundle copies the bundle's files to apps that do not have them yet.
func linkBundle(ctx context.Context, db *platform.Database, bundleID string, apps []string) error {
	now := platform.Now().Millis()
	tx, err := db.BeginImmediate(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, appID := range apps {
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO sourcemap_bundle_apps (bundle_id, app_id) VALUES ($1, $2) "+
				"ON CONFLICT (bundle_id, app_id) DO NOTHING", bundleID, appID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO sourcemap_files (app_id, debug_id, bundle_id, url, map_gz, minified_gz, size, last_used_at, location) "+
				"SELECT $1, debug_id, bundle_id, url, map_gz, minified_gz, size, $3, location FROM sourcemap_files "+
				"WHERE bundle_id = $2 "+
				"ON CONFLICT (app_id, debug_id) DO NOTHING", appID, bundleID, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// storeBundle is one transaction: the bundle, its apps, one file row per app
// and debug ID, and the used chunks deleted. A debug ID the app already has is
// replaced.
func storeBundle(ctx context.Context, db *platform.Database, workspaceID platform.ID, request *assembleRequest, apps []string, parsed *parsedBundle) error {
	now := platform.Now().Millis()
	bundleID := platform.NewID().String()
	var release any
	if request.Version != nil && *request.Version != "" && *request.Version != "undefined" {
		release = *request.Version
	}
	var dist any
	if request.Dist != nil {
		dist = *request.Dist
	}
	tx, err := db.BeginImmediate(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx,
		"INSERT INTO sourcemap_bundles (id, workspace_id, checksum, release, dist, file_count, skipped_count, created_at) "+
			"VALUES ($1, $2, $3, $4, $5, $6, $7, $8) ON CONFLICT (workspace_id, checksum) DO NOTHING",
		bundleID, workspaceID.String(), request.Checksum, release, dist, int64(len(parsed.files)), parsed.skipped, now)
	if err != nil {
		return err
	}
	inserted, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if inserted == 0 {
		// Another server process stored the same bundle first.
		_ = tx.Rollback()
		_, err := linkKnownBundle(ctx, db, workspaceID, request.Checksum, apps)
		return err
	}
	for _, appID := range apps {
		if _, err := tx.ExecContext(ctx, "INSERT INTO sourcemap_bundle_apps (bundle_id, app_id) VALUES ($1, $2)",
			bundleID, appID); err != nil {
			return err
		}
		for _, file := range parsed.files {
			var minified any
			if file.minifiedGz != nil {
				minified = file.minifiedGz
			}
			size := int64(len(file.mapGz) + len(file.minifiedGz))
			if _, err := tx.ExecContext(ctx,
				"INSERT INTO sourcemap_files (app_id, debug_id, bundle_id, url, map_gz, minified_gz, size, last_used_at) "+
					"VALUES ($1, $2, $3, $4, $5, $6, $7, $8) "+
					"ON CONFLICT (app_id, debug_id) DO UPDATE SET bundle_id = excluded.bundle_id, url = excluded.url, "+
					"map_gz = excluded.map_gz, minified_gz = excluded.minified_gz, size = excluded.size, "+
					"last_used_at = excluded.last_used_at, location = 'db'",
				appID, file.debugID.String(), bundleID, file.url, file.mapGz, minified, size, now); err != nil {
				return err
			}
		}
	}
	for _, chunk := range request.Chunks {
		if _, err := tx.ExecContext(ctx, "DELETE FROM sourcemap_chunks WHERE workspace_id = $1 AND sha1 = $2",
			workspaceID.String(), chunk); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// bundleView is a bundle as one app sees it: the counts and size are of that
// app's files.
type bundleView struct {
	ID string `json:"id"`
	// `sourcemap` or `proguard`.
	Kind string `json:"kind"`
	// The UUID of a ProGuard mapping, null for a source map bundle.
	DebugID      *string                   `json:"debugId"`
	Release      *string                   `json:"release"`
	Dist         *string                   `json:"dist"`
	FileCount    int64                     `json:"fileCount"`
	SkippedCount int64                     `json:"skippedCount"`
	Size         int64                     `json:"size"`
	CreatedAt    platform.TimestampMillis  `json:"createdAt"`
	LastUsedAt   *platform.TimestampMillis `json:"lastUsedAt"`
}

type bundlePage struct {
	Items      []bundleView `json:"items"`
	NextCursor *string      `json:"nextCursor"`
}

// listBundles is the app's bundles, newest first.
func (h *handlers) listBundles(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	paging, err := app.ParsePaging(app.QueryOf(r), bundlePageSize)
	if err != nil {
		return err
	}
	found, err := h.loadApp(ctx, member, r.PathValue("id"))
	if err != nil {
		return err
	}
	afterMs, afterID, after, err := paging.IntAfter()
	if err != nil {
		return err
	}
	keyset, limit := "", "$2"
	args := []any{found.ID}
	if after {
		keyset, limit = "AND (b.created_at < $2 OR (b.created_at = $2 AND b.id < $3))", "$4"
		args = append(args, afterMs, afterID)
	}
	args = append(args, paging.Fetch())
	rows, err := h.a.DB.QueryContext(ctx,
		"SELECT b.id, b.kind, b.release, b.dist, b.skipped_count, b.created_at, "+
			"CAST(COUNT(f.debug_id) AS BIGINT) AS file_count, CAST(COALESCE(SUM(f.size), 0) AS BIGINT) AS size, "+
			"MAX(f.last_used_at) AS last_used_at, MIN(f.debug_id) AS debug_id "+
			"FROM sourcemap_bundle_apps ba JOIN sourcemap_bundles b ON b.id = ba.bundle_id "+
			"LEFT JOIN sourcemap_files f ON f.app_id = ba.app_id AND f.bundle_id = b.id "+
			"WHERE ba.app_id = $1 "+keyset+" "+
			"GROUP BY b.id, b.kind, b.release, b.dist, b.skipped_count, b.created_at "+
			"ORDER BY b.created_at DESC, b.id DESC LIMIT "+limit, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	var items []bundleView
	for rows.Next() {
		var view bundleView
		var createdAt int64
		var lastUsedAt sql.NullInt64
		var debugID *string
		if err := rows.Scan(&view.ID, &view.Kind, &view.Release, &view.Dist, &view.SkippedCount, &createdAt,
			&view.FileCount, &view.Size, &lastUsedAt, &debugID); err != nil {
			return err
		}
		if view.Kind == "proguard" {
			view.DebugID = debugID
		}
		view.CreatedAt = platform.FromMillis(createdAt)
		if lastUsedAt.Valid {
			at := platform.FromMillis(lastUsedAt.Int64)
			view.LastUsedAt = &at
		}
		items = append(items, view)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	page := app.Finish(paging, items, func(view bundleView) app.Cursor {
		return app.IntCursor(view.CreatedAt.Millis(), view.ID)
	})
	app.WriteJSON(w, http.StatusOK, bundlePage{page.Items, page.NextCursor})
	return nil
}

// deleteBundle deletes the app's files of the bundle, and the bundle once no
// app links it.
func (h *handlers) deleteBundle(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := h.a.RequireMember(r)
	if err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	found, err := h.loadApp(ctx, member, r.PathValue("id"))
	if err != nil {
		return err
	}
	bundleID := r.PathValue("bundle_id")
	tx, err := h.a.DB.BeginImmediate(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, "DELETE FROM sourcemap_bundle_apps WHERE bundle_id = $1 AND app_id = $2",
		bundleID, found.ID)
	if err != nil {
		return err
	}
	if unlinked, err := result.RowsAffected(); err != nil || unlinked == 0 {
		if err != nil {
			return err
		}
		return app.NotFound()
	}
	rows, err := tx.QueryContext(ctx,
		"DELETE FROM sourcemap_files WHERE app_id = $1 AND bundle_id = $2 RETURNING debug_id", found.ID, bundleID)
	if err != nil {
		return err
	}
	var ids []uuid.UUID
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			rows.Close()
			return err
		}
		if id, err := uuid.Parse(text); err == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		"DELETE FROM sourcemap_bundles WHERE id = $1 "+
			"AND NOT EXISTS (SELECT 1 FROM sourcemap_bundle_apps WHERE bundle_id = $1)", bundleID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	sourcemaps(h.a).forget(found.ID, ids)
	proguardMappings(h.a).forget(found.ID, ids)
	app.AuditText(ctx, h.a.DB, member, "sourcemap_bundle.deleted", "sourcemap_bundle", bundleID, platform.Now())
	w.WriteHeader(http.StatusNoContent)
	return nil
}
