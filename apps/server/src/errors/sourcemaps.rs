//! Source map uploads with the Sentry tools: `sentry-cli sourcemaps upload`
//! and the bundler plugins. Only API tokens with `sourcemaps:write` reach these
//! routes, so a cookie gets 401 and the routes need no CSRF guard. `{org}` is
//! ignored, because the token names its workspace. The bundle list and delete
//! of an error app are dashboard routes in `api_routes`.

use std::io::Read;

use axum::Json;
use axum::Router;
use axum::extract::rejection::JsonRejection;
use axum::extract::{DefaultBodyLimit, FromRequestParts, Multipart, Path, Query, State};
use axum::http::StatusCode;
use axum::http::request::Parts;
use axum::routing::{get, post};
use flate2::read::GzDecoder;
use owlee_errors::{BundleLimits, ParsedBundle, parse_bundle};
use owlee_platform::{Database, Id, TimestampMillis};
use percent_encoding::{AsciiSet, NON_ALPHANUMERIC, utf8_percent_encode};
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};
use sha1::Digest;
use tokio::sync::Semaphore;

use sqlx::Row;
use uuid::Uuid;

use super::http::visible;
use super::store::{self, Visible};
use crate::api_tokens::{Access, ApiProduct, ResourceLimit, Scope, authenticate, bearer};
use crate::error::AppError;
use crate::paging::{Cursor, Key, PageParams, Paged};
use crate::state::AppState;
use crate::workspaces::{Member, Role};

const BUNDLE_PAGE: i64 = 50;
const CHUNK_SIZE: usize = 8 * 1024 * 1024;
const CHUNKS_PER_REQUEST: usize = 2;
const MAX_REQUEST_SIZE: usize = CHUNK_SIZE * CHUNKS_PER_REQUEST;
const PATH_SEGMENT: &AsciiSet = &NON_ALPHANUMERIC
    .remove(b'-')
    .remove(b'_')
    .remove(b'.')
    .remove(b'~');

/// One assembly at a time holds a whole bundle in memory.
static ASSEMBLY: Semaphore = Semaphore::const_new(1);

pub fn upload_routes() -> Router<AppState> {
    Router::new()
        .route("/0/organizations/{org}/", get(organization))
        .route(
            "/0/organizations/{org}/chunk-upload/",
            get(chunk_options)
                .post(upload_chunks)
                .layer(DefaultBodyLimit::max(MAX_REQUEST_SIZE + 64 * 1024)),
        )
        .route(
            "/0/organizations/{org}/artifactbundle/assemble/",
            post(assemble),
        )
}

struct Uploader {
    workspace_id: Id,
    limit: Option<ResourceLimit>,
}

impl FromRequestParts<AppState> for Uploader {
    type Rejection = AppError;

    async fn from_request_parts(parts: &mut Parts, state: &AppState) -> Result<Self, AppError> {
        let token = bearer(&parts.headers).ok_or(AppError::Unauthorized)?;
        let owner = authenticate(state, token, TimestampMillis::now()).await?;
        let needed = Scope::new(ApiProduct::Sourcemaps, Access::Write);
        if !owner.scopes.contains(&needed) {
            return Err(AppError::MissingScope(needed));
        }
        if owner.role == Role::Member {
            return Err(AppError::Forbidden(
                "Only a workspace admin can upload source maps.",
            ));
        }
        Ok(Self {
            workspace_id: owner.workspace_id,
            limit: owner.limit,
        })
    }
}

/// 40 hex digits, kept in lowercase.
#[derive(Clone, Debug, Deserialize, Eq, PartialEq, Serialize)]
#[serde(try_from = "String", into = "String")]
struct Sha1(String);

impl Sha1 {
    fn of(data: &[u8]) -> Self {
        Self(hex::encode(sha1::Sha1::digest(data)))
    }
}

impl TryFrom<String> for Sha1 {
    type Error = String;

    fn try_from(text: String) -> Result<Self, String> {
        if text.len() == 40 && text.bytes().all(|byte| byte.is_ascii_hexdigit()) {
            Ok(Self(text.to_ascii_lowercase()))
        } else {
            Err(format!("{text:?} is not a SHA-1"))
        }
    }
}

impl From<Sha1> for String {
    fn from(sha1: Sha1) -> Self {
        sha1.0
    }
}

impl std::fmt::Display for Sha1 {
    fn fmt(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        formatter.write_str(&self.0)
    }
}

async fn organization(
    State(state): State<AppState>,
    uploader: Uploader,
    Path(org): Path<String>,
) -> Result<Json<Value>, AppError> {
    let name: String = sqlx::query_scalar("SELECT name FROM workspaces WHERE id = $1")
        .bind(uploader.workspace_id.to_string())
        .fetch_one(state.db.pool())
        .await?;
    let origin = state.config.public_origin.trim_end_matches('/');
    Ok(Json(json!({
        "id": uploader.workspace_id.to_string(),
        "slug": org,
        "name": name,
        "links": { "organizationUrl": origin, "regionUrl": origin },
    })))
}

/// zstd is never listed: the bundler plugins then compress the whole request,
/// which Owlee does not read.
async fn chunk_options(
    State(state): State<AppState>,
    _: Uploader,
    Path(org): Path<String>,
) -> Json<Value> {
    let origin = state.config.public_origin.trim_end_matches('/');
    let org = utf8_percent_encode(&org, PATH_SEGMENT);
    Json(json!({
        "url": format!("{origin}/api/0/organizations/{org}/chunk-upload/"),
        "chunkSize": CHUNK_SIZE,
        "chunksPerRequest": CHUNKS_PER_REQUEST,
        "maxRequestSize": MAX_REQUEST_SIZE,
        "maxFileSize": state.config.ingest.sourcemap_max_bundle_bytes,
        "maxWait": 60,
        "concurrency": 4,
        "hashAlgorithm": "sha1",
        "compression": ["gzip"],
        "accept": ["artifact_bundles", "artifact_bundles_v2"],
    }))
}

/// Each `file` or `file_gzip` part is one chunk, and its file name is the
/// chunk's SHA-1. Chunks are kept per workspace.
async fn upload_chunks(
    State(state): State<AppState>,
    uploader: Uploader,
    multipart: Result<Multipart, axum::extract::multipart::MultipartRejection>,
) -> Result<StatusCode, AppError> {
    let mut multipart =
        multipart.map_err(|rejection| AppError::BadRequest(rejection.body_text()))?;
    let now = TimestampMillis::now().as_millis();
    while let Some(mut field) = multipart
        .next_field()
        .await
        .map_err(|error| AppError::BadRequest(error.body_text()))?
    {
        let gzip = match field.name() {
            Some("file") => false,
            Some("file_gzip") => true,
            _ => continue,
        };
        let expected =
            Sha1::try_from(field.file_name().unwrap_or_default().to_owned()).map_err(|error| {
                AppError::BadRequest(format!(
                    "The part file name must be the chunk's SHA-1: {error}."
                ))
            })?;
        let too_large =
            || AppError::BadRequest(format!("A chunk can be at most {CHUNK_SIZE} bytes."));
        let mut raw = Vec::new();
        while let Some(bytes) = field
            .chunk()
            .await
            .map_err(|error| AppError::BadRequest(error.body_text()))?
        {
            raw.extend_from_slice(&bytes);
            if raw.len() > if gzip { MAX_REQUEST_SIZE } else { CHUNK_SIZE } {
                return Err(too_large());
            }
        }
        let data = if gzip {
            let mut data = Vec::new();
            GzDecoder::new(raw.as_slice())
                .take(CHUNK_SIZE as u64 + 1)
                .read_to_end(&mut data)
                .map_err(|_| {
                    AppError::BadRequest(format!("The chunk {expected} is not valid gzip."))
                })?;
            if data.len() > CHUNK_SIZE {
                return Err(too_large());
            }
            data
        } else {
            raw
        };
        let actual = Sha1::of(&data);
        if actual != expected {
            return Err(AppError::BadRequest(format!(
                "The chunk named {expected} has the SHA-1 {actual}."
            )));
        }
        sqlx::query(
            "INSERT INTO sourcemap_chunks (workspace_id, sha1, data, created_at) VALUES ($1, $2, $3, $4) \
             ON CONFLICT (workspace_id, sha1) DO NOTHING",
        )
        .bind(uploader.workspace_id.to_string())
        .bind(actual.0)
        .bind(data)
        .bind(now)
        .execute(state.db.pool())
        .await?;
    }
    Ok(StatusCode::OK)
}

#[derive(Deserialize)]
struct AssembleRequest {
    checksum: Sha1,
    chunks: Vec<Sha1>,
    projects: Vec<String>,
    #[serde(default)]
    version: Option<String>,
    #[serde(default)]
    dist: Option<String>,
}

#[derive(Serialize)]
#[serde(rename_all = "snake_case")]
enum AssembleState {
    Ok,
    NotFound,
    Error,
}

#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
struct AssembleAnswer {
    state: AssembleState,
    missing_chunks: Vec<Sha1>,
    #[serde(skip_serializing_if = "Option::is_none")]
    detail: Option<String>,
}

impl AssembleAnswer {
    const OK: Self = Self {
        state: AssembleState::Ok,
        missing_chunks: Vec::new(),
        detail: None,
    };

    fn missing(chunks: Vec<Sha1>) -> Self {
        Self {
            state: AssembleState::NotFound,
            missing_chunks: chunks,
            detail: None,
        }
    }

    fn error(detail: String) -> Self {
        Self {
            state: AssembleState::Error,
            missing_chunks: Vec::new(),
            detail: Some(detail),
        }
    }
}

/// Runs in the request and answers `ok`, `not_found`, or `error`. A bundle
/// already stored in the workspace is linked to the named apps.
async fn assemble(
    State(state): State<AppState>,
    uploader: Uploader,
    body: Result<Json<AssembleRequest>, JsonRejection>,
) -> Result<Json<AssembleAnswer>, AppError> {
    let Json(request) = body.map_err(|rejection| AppError::BadRequest(rejection.body_text()))?;
    if request.projects.is_empty() {
        return Err(AppError::BadRequest(
            "Name at least one project.".to_owned(),
        ));
    }
    let db = &state.db;
    let workspace_id = uploader.workspace_id;
    let apps = resolve_apps(db, &uploader, &request.projects).await?;
    if let Some(bundle_id) = known_bundle(db, workspace_id, &request.checksum).await? {
        link_bundle(db, &bundle_id, &apps).await?;
        return Ok(Json(AssembleAnswer::OK));
    }
    if request.chunks.is_empty() {
        return Ok(Json(AssembleAnswer::missing(Vec::new())));
    }
    let max = state.config.ingest.sourcemap_max_bundle_bytes;
    let too_large = || AssembleAnswer::error(format!("The bundle is larger than {max} bytes."));
    if request.chunks.len() > max.div_ceil(CHUNK_SIZE) {
        return Ok(Json(too_large()));
    }
    let mut missing = Vec::new();
    let mut total = 0;
    for chunk in &request.chunks {
        let size: Option<i64> = sqlx::query_scalar(
            "SELECT CAST(LENGTH(data) AS BIGINT) FROM sourcemap_chunks WHERE workspace_id = $1 AND sha1 = $2",
        )
        .bind(workspace_id.to_string())
        .bind(&chunk.0)
        .fetch_optional(db.pool())
        .await?;
        match size {
            Some(size) => total += usize::try_from(size).unwrap_or(usize::MAX),
            None if !missing.contains(chunk) => missing.push(chunk.clone()),
            None => {}
        }
    }
    if !missing.is_empty() {
        return Ok(Json(AssembleAnswer::missing(missing)));
    }
    if total > max {
        return Ok(Json(too_large()));
    }

    let _permit = ASSEMBLY.acquire().await.map_err(|_| AppError::Internal)?;
    // A request for the same checksum may have stored it while this one waited.
    if let Some(bundle_id) = known_bundle(db, workspace_id, &request.checksum).await? {
        link_bundle(db, &bundle_id, &apps).await?;
        return Ok(Json(AssembleAnswer::OK));
    }
    let mut zip = Vec::with_capacity(total);
    for chunk in &request.chunks {
        let data: Option<Vec<u8>> = sqlx::query_scalar(
            "SELECT data FROM sourcemap_chunks WHERE workspace_id = $1 AND sha1 = $2",
        )
        .bind(workspace_id.to_string())
        .bind(&chunk.0)
        .fetch_optional(db.pool())
        .await?;
        let Some(data) = data else {
            return Ok(Json(AssembleAnswer::missing(vec![chunk.clone()])));
        };
        zip.extend_from_slice(&data);
    }
    let joined = Sha1::of(&zip);
    if joined != request.checksum {
        return Ok(Json(AssembleAnswer::error(format!(
            "The chunks join to the SHA-1 {joined}, not the checksum {}.",
            request.checksum
        ))));
    }
    let parsed = tokio::task::spawn_blocking(move || {
        parse_bundle(&zip, BundleLimits::for_bundle(zip.len()))
    })
    .await
    .map_err(|_| AppError::Internal)?;
    let parsed = match parsed {
        Ok(parsed) => parsed,
        Err(error) => return Ok(Json(AssembleAnswer::error(error.to_string()))),
    };
    store_bundle(db, workspace_id, &request, &apps, &parsed).await?;
    Ok(Json(AssembleAnswer::OK))
}

/// Each entry is an app slug or id. An app outside the workspace or the
/// token's resource limit is 404.
async fn resolve_apps(
    db: &Database,
    uploader: &Uploader,
    projects: &[String],
) -> Result<Vec<String>, AppError> {
    let visible = Visible::resolve(db, uploader.workspace_id, uploader.limit.as_ref()).await?;
    let mut apps = Vec::new();
    for project in projects {
        let id: String = sqlx::query_scalar(
            "SELECT a.id FROM error_apps a JOIN projects pr ON pr.id = a.project_id \
             WHERE pr.workspace_id = $1 AND (a.slug = $2 OR a.id = $2)",
        )
        .bind(uploader.workspace_id.to_string())
        .bind(project)
        .fetch_optional(db.pool())
        .await?
        .ok_or(AppError::NotFound)?;
        visible.require(&id)?;
        if !apps.contains(&id) {
            apps.push(id);
        }
    }
    Ok(apps)
}

async fn known_bundle(
    db: &Database,
    workspace_id: Id,
    checksum: &Sha1,
) -> Result<Option<String>, AppError> {
    Ok(sqlx::query_scalar(
        "SELECT id FROM sourcemap_bundles WHERE workspace_id = $1 AND checksum = $2",
    )
    .bind(workspace_id.to_string())
    .bind(&checksum.0)
    .fetch_optional(db.pool())
    .await?)
}

/// Copies the bundle's files to apps that do not have them yet.
async fn link_bundle(db: &Database, bundle_id: &str, apps: &[String]) -> Result<(), AppError> {
    let now = TimestampMillis::now().as_millis();
    let mut tx = db.begin_immediate().await?;
    for app in apps {
        sqlx::query(
            "INSERT INTO sourcemap_bundle_apps (bundle_id, app_id) VALUES ($1, $2) \
             ON CONFLICT (bundle_id, app_id) DO NOTHING",
        )
        .bind(bundle_id)
        .bind(app)
        .execute(&mut *tx)
        .await?;
        sqlx::query(
            "INSERT INTO sourcemap_files (app_id, debug_id, bundle_id, url, map_gz, minified_gz, size, last_used_at, location) \
             SELECT $1, debug_id, bundle_id, url, map_gz, minified_gz, size, $3, location FROM sourcemap_files \
             WHERE bundle_id = $2 \
             ON CONFLICT (app_id, debug_id) DO NOTHING",
        )
        .bind(app)
        .bind(bundle_id)
        .bind(now)
        .execute(&mut *tx)
        .await?;
    }
    tx.commit().await?;
    Ok(())
}

/// One transaction: the bundle, its apps, one file row per app and debug ID,
/// and the used chunks deleted. A debug ID the app already has is replaced.
async fn store_bundle(
    db: &Database,
    workspace_id: Id,
    request: &AssembleRequest,
    apps: &[String],
    parsed: &ParsedBundle,
) -> Result<(), AppError> {
    let now = TimestampMillis::now().as_millis();
    let bundle_id = Id::new().to_string();
    let release = request
        .version
        .as_deref()
        .filter(|version| !version.is_empty() && *version != "undefined");
    let mut tx = db.begin_immediate().await?;
    let inserted = sqlx::query(
        "INSERT INTO sourcemap_bundles (id, workspace_id, checksum, release, dist, file_count, skipped_count, created_at) \
         VALUES ($1, $2, $3, $4, $5, $6, $7, $8) ON CONFLICT (workspace_id, checksum) DO NOTHING",
    )
    .bind(&bundle_id)
    .bind(workspace_id.to_string())
    .bind(&request.checksum.0)
    .bind(release)
    .bind(request.dist.as_deref())
    .bind(parsed.files.len() as i64)
    .bind(i64::from(parsed.skipped))
    .bind(now)
    .execute(&mut *tx)
    .await?
    .rows_affected();
    if inserted == 0 {
        // Another server process stored the same bundle first.
        drop(tx);
        if let Some(bundle_id) = known_bundle(db, workspace_id, &request.checksum).await? {
            link_bundle(db, &bundle_id, apps).await?;
        }
        return Ok(());
    }
    for app in apps {
        sqlx::query("INSERT INTO sourcemap_bundle_apps (bundle_id, app_id) VALUES ($1, $2)")
            .bind(&bundle_id)
            .bind(app)
            .execute(&mut *tx)
            .await?;
        for file in &parsed.files {
            let size = file.map_gz.len() + file.minified_gz.as_ref().map_or(0, Vec::len);
            sqlx::query(
                "INSERT INTO sourcemap_files (app_id, debug_id, bundle_id, url, map_gz, minified_gz, size, last_used_at) \
                 VALUES ($1, $2, $3, $4, $5, $6, $7, $8) \
                 ON CONFLICT (app_id, debug_id) DO UPDATE SET bundle_id = excluded.bundle_id, url = excluded.url, \
                 map_gz = excluded.map_gz, minified_gz = excluded.minified_gz, size = excluded.size, \
                 last_used_at = excluded.last_used_at, location = 'db'",
            )
            .bind(app)
            .bind(file.debug_id.to_string())
            .bind(&bundle_id)
            .bind(&file.url)
            .bind(&file.map_gz)
            .bind(file.minified_gz.as_deref())
            .bind(size as i64)
            .bind(now)
            .execute(&mut *tx)
            .await?;
        }
    }
    for chunk in &request.chunks {
        sqlx::query("DELETE FROM sourcemap_chunks WHERE workspace_id = $1 AND sha1 = $2")
            .bind(workspace_id.to_string())
            .bind(&chunk.0)
            .execute(&mut *tx)
            .await?;
    }
    tx.commit().await?;
    Ok(())
}

/// A bundle as one app sees it: the counts and size are of that app's files.
#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
pub struct BundleView {
    id: String,
    release: Option<String>,
    dist: Option<String>,
    file_count: i64,
    skipped_count: i64,
    size: i64,
    created_at: TimestampMillis,
    last_used_at: Option<TimestampMillis>,
}

#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
pub struct BundlePage {
    items: Vec<BundleView>,
    next_cursor: Option<String>,
}

/// The app's bundles, newest first.
pub async fn list_bundles(
    State(state): State<AppState>,
    member: Member,
    Path(id): Path<String>,
    Query(page): Query<PageParams>,
) -> Result<Json<BundlePage>, AppError> {
    let paging = page.parse(BUNDLE_PAGE)?;
    let app = store::get_app(&state.db, member.workspace_id, &id).await?;
    visible(&state, &member).await?.require(&app.id)?;
    let after = paging.int_after()?;
    let (keyset, limit) = if after.is_some() {
        (
            "AND (b.created_at < $2 OR (b.created_at = $2 AND b.id < $3))",
            "$4",
        )
    } else {
        ("", "$2")
    };
    let sql = format!(
        "SELECT b.id, b.release, b.dist, b.skipped_count, b.created_at, \
         CAST(COUNT(f.debug_id) AS BIGINT) AS file_count, CAST(COALESCE(SUM(f.size), 0) AS BIGINT) AS size, \
         MAX(f.last_used_at) AS last_used_at \
         FROM sourcemap_bundle_apps ba JOIN sourcemap_bundles b ON b.id = ba.bundle_id \
         LEFT JOIN sourcemap_files f ON f.app_id = ba.app_id AND f.bundle_id = b.id \
         WHERE ba.app_id = $1 {keyset} \
         GROUP BY b.id, b.release, b.dist, b.skipped_count, b.created_at \
         ORDER BY b.created_at DESC, b.id DESC LIMIT {limit}"
    );
    let mut query = sqlx::query(&sql).bind(&app.id);
    if let Some((after_ms, after_id)) = after {
        query = query.bind(after_ms).bind(after_id);
    }
    let rows = query
        .bind(paging.fetch())
        .fetch_all(state.db.pool())
        .await?;
    let items = rows
        .iter()
        .map(|row| {
            Ok(BundleView {
                id: row.try_get("id")?,
                release: row.try_get("release")?,
                dist: row.try_get("dist")?,
                file_count: row.try_get("file_count")?,
                skipped_count: row.try_get("skipped_count")?,
                size: row.try_get("size")?,
                created_at: TimestampMillis::from_millis(row.try_get("created_at")?),
                last_used_at: row
                    .try_get::<Option<i64>, _>("last_used_at")?
                    .map(TimestampMillis::from_millis),
            })
        })
        .collect::<Result<Vec<_>, sqlx::Error>>()?;
    let Paged { items, next_cursor } = paging.finish(items, |bundle| {
        Cursor::new(Key::Int(bundle.created_at.as_millis()), bundle.id.clone())
    });
    Ok(Json(BundlePage { items, next_cursor }))
}

/// Deletes the app's files of the bundle, and the bundle once no app links it.
pub async fn delete_bundle(
    State(state): State<AppState>,
    member: Member,
    Path((id, bundle_id)): Path<(String, String)>,
) -> Result<StatusCode, AppError> {
    member.require_editor()?;
    let app = store::get_app(&state.db, member.workspace_id, &id).await?;
    visible(&state, &member).await?.require(&app.id)?;
    let mut tx = state.db.begin_immediate().await?;
    let unlinked =
        sqlx::query("DELETE FROM sourcemap_bundle_apps WHERE bundle_id = $1 AND app_id = $2")
            .bind(&bundle_id)
            .bind(&app.id)
            .execute(&mut *tx)
            .await?
            .rows_affected();
    if unlinked == 0 {
        return Err(AppError::NotFound);
    }
    let debug_ids: Vec<String> = sqlx::query_scalar(
        "DELETE FROM sourcemap_files WHERE app_id = $1 AND bundle_id = $2 RETURNING debug_id",
    )
    .bind(&app.id)
    .bind(&bundle_id)
    .fetch_all(&mut *tx)
    .await?;
    sqlx::query(
        "DELETE FROM sourcemap_bundles WHERE id = $1 \
         AND NOT EXISTS (SELECT 1 FROM sourcemap_bundle_apps WHERE bundle_id = $1)",
    )
    .bind(&bundle_id)
    .execute(&mut *tx)
    .await?;
    tx.commit().await?;
    let ids: Vec<Uuid> = debug_ids.iter().filter_map(|id| id.parse().ok()).collect();
    state.sourcemap_caches.forget(&app.id, &ids);
    Ok(StatusCode::NO_CONTENT)
}
