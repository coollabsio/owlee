//! Large blobs in an S3 bucket. New blobs go to the database, and the mover
//! takes them to the bucket while `blobs_in_s3` is on, or back while it is off.
//! A row's `location` says where its blob is; the object key comes from the row.
//! See docs/specs/2026-12-03-object-storage-design.md.

use std::sync::Mutex;
use std::sync::atomic::{AtomicBool, AtomicI64, Ordering};

use axum::Json;
use axum::extract::State;
use owlee_platform::{AppKey, Database, TimestampMillis};
use sqlx::Row;

use crate::error::AppError;
use crate::s3::{S3Client, S3Config, S3Error};
use crate::state::AppState;

pub const SECRET_AAD: &[u8] = b"instance_settings.s3_secret_access_key";
/// Rows moved per query. A pass repeats batches until nothing is left or a call fails.
const MOVE_BATCH: i64 = 50;
const MOVE_EVERY_MS: i64 = 15_000;
const SWEEP_EVERY_MS: i64 = 86_400_000;
/// The sweep keeps younger objects, so an object the mover just put is never
/// taken before its row says `s3`.
const SWEEP_MIN_AGE_MS: i64 = 86_400_000;

/// The saved bucket and switch.
#[derive(Clone, Debug, Default)]
pub struct Settings {
    pub bucket: Option<S3Config>,
    pub blobs_in_s3: bool,
}

pub async fn load_settings(db: &Database, key: &AppKey) -> Result<Settings, sqlx::Error> {
    let row = sqlx::query(
        "SELECT s3_endpoint, s3_region, s3_bucket, s3_prefix, s3_access_key_id, s3_secret_access_key, \
         s3_path_style, blobs_in_s3 FROM instance_settings WHERE id = 1",
    )
    .fetch_optional(db.pool())
    .await?;
    let Some(row) = row else {
        return Ok(Settings::default());
    };
    let endpoint: Option<String> = row.try_get("s3_endpoint")?;
    let bucket = match endpoint {
        None => None,
        Some(endpoint) => {
            let sealed: Option<String> = row.try_get("s3_secret_access_key")?;
            let secret = sealed
                .and_then(|sealed| crate::secret_box::open(key, SECRET_AAD, &sealed))
                .unwrap_or_else(|| {
                    tracing::warn!(
                        "the saved S3 secret key does not open with OWLEE_APP_KEY; the root user must enter it again in Admin"
                    );
                    String::new()
                });
            Some(S3Config {
                endpoint,
                region: row
                    .try_get::<Option<String>, _>("s3_region")?
                    .unwrap_or_default(),
                bucket: row
                    .try_get::<Option<String>, _>("s3_bucket")?
                    .unwrap_or_default(),
                prefix: row
                    .try_get::<Option<String>, _>("s3_prefix")?
                    .unwrap_or_default(),
                access_key_id: row
                    .try_get::<Option<String>, _>("s3_access_key_id")?
                    .unwrap_or_default(),
                secret_access_key: secret,
                path_style: row.try_get::<i64, _>("s3_path_style")? != 0,
            })
        }
    };
    Ok(Settings {
        bucket,
        blobs_in_s3: row.try_get::<i64, _>("blobs_in_s3")? != 0,
    })
}

/// Writes the bucket and the switch. The secret is sealed with `OWLEE_APP_KEY`.
pub async fn save_settings(
    db: &Database,
    key: &AppKey,
    settings: &Settings,
    now: TimestampMillis,
) -> Result<(), sqlx::Error> {
    let bucket = settings.bucket.as_ref();
    let text = |pick: fn(&S3Config) -> &String| bucket.map(|config| pick(config).clone());
    sqlx::query(
        "UPDATE instance_settings SET s3_endpoint = $1, s3_region = $2, s3_bucket = $3, s3_prefix = $4, \
         s3_access_key_id = $5, s3_secret_access_key = $6, s3_path_style = $7, blobs_in_s3 = $8, \
         updated_at = $9 WHERE id = 1",
    )
    .bind(text(|config| &config.endpoint))
    .bind(text(|config| &config.region))
    .bind(text(|config| &config.bucket))
    .bind(text(|config| &config.prefix))
    .bind(text(|config| &config.access_key_id))
    .bind(bucket.map(|config| crate::secret_box::seal(key, SECRET_AAD, &config.secret_access_key)))
    .bind(i64::from(bucket.is_some_and(|config| config.path_style)))
    .bind(i64::from(settings.blobs_in_s3))
    .bind(now.as_millis())
    .execute(db.pool())
    .await?;
    Ok(())
}

/// One for each server process. Every process reads the settings from the
/// database, so a bucket saved on one server is used by all of them.
#[derive(Default)]
pub struct Storage {
    client: Mutex<Option<S3Client>>,
    moving: AtomicBool,
    last_move_ms: AtomicI64,
    last_sweep_ms: AtomicI64,
    move_error: Mutex<Option<String>>,
}

impl Storage {
    /// The client for the saved bucket, built again when the settings change.
    pub async fn client(&self, db: &Database, key: &AppKey) -> Result<Option<S3Client>, AppError> {
        let Some(config) = load_settings(db, key).await?.bucket else {
            return Ok(None);
        };
        let mut cached = self.client.lock().expect("storage client lock");
        if let Some(client) = cached.as_ref().filter(|client| client.config() == &config) {
            return Ok(Some(client.clone()));
        }
        let client = S3Client::new(config).map_err(|error| {
            tracing::error!(error = %error.summary(), "the saved S3 bucket is not valid");
            AppError::Internal
        })?;
        *cached = Some(client.clone());
        Ok(Some(client))
    }

    pub fn move_error(&self) -> Option<String> {
        self.move_error.lock().expect("move error lock").clone()
    }

    fn set_move_error(&self, error: Option<String>) {
        *self.move_error.lock().expect("move error lock") = error;
    }
}

/// Where a blob lives in the bucket. Keys come from the row, so the rows need no key column.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Blob {
    Segment {
        app_id: String,
        replay_id: String,
        segment_id: i64,
    },
    Map {
        bundle_id: String,
        debug_id: String,
    },
    Minified {
        bundle_id: String,
        debug_id: String,
    },
}

impl Blob {
    pub fn key(&self) -> String {
        match self {
            Self::Segment {
                app_id,
                replay_id,
                segment_id,
            } => format!("replays/{app_id}/{replay_id}/{segment_id}"),
            Self::Map {
                bundle_id,
                debug_id,
            } => format!("sourcemaps/{bundle_id}/{debug_id}/map"),
            Self::Minified {
                bundle_id,
                debug_id,
            } => format!("sourcemaps/{bundle_id}/{debug_id}/minified"),
        }
    }

    /// `None` for keys Owlee did not write, which the sweep leaves alone.
    pub fn parse(key: &str) -> Option<Self> {
        let parts: Vec<&str> = key.split('/').collect();
        let id = |part: &&str| !part.is_empty();
        match parts.as_slice() {
            ["replays", app_id, replay_id, segment_id] if id(app_id) && id(replay_id) => {
                Some(Self::Segment {
                    app_id: (*app_id).to_owned(),
                    replay_id: (*replay_id).to_owned(),
                    segment_id: segment_id.parse().ok()?,
                })
            }
            ["sourcemaps", bundle_id, debug_id, file] if id(bundle_id) && id(debug_id) => {
                let (bundle_id, debug_id) = ((*bundle_id).to_owned(), (*debug_id).to_owned());
                match *file {
                    "map" => Some(Self::Map {
                        bundle_id,
                        debug_id,
                    }),
                    "minified" => Some(Self::Minified {
                        bundle_id,
                        debug_id,
                    }),
                    _ => None,
                }
            }
            _ => None,
        }
    }

    /// Whether a row in `s3` still needs the object.
    async fn referenced(&self, db: &Database) -> Result<bool, sqlx::Error> {
        let found = match self {
            Self::Segment {
                app_id,
                replay_id,
                segment_id,
            } => {
                sqlx::query(
                    "SELECT 1 FROM replay_segments WHERE app_id = $1 AND replay_id = $2 \
                     AND segment_id = $3 AND location = 's3'",
                )
                .bind(app_id)
                .bind(replay_id)
                .bind(segment_id)
                .fetch_optional(db.pool())
                .await?
            }
            Self::Map {
                bundle_id,
                debug_id,
            }
            | Self::Minified {
                bundle_id,
                debug_id,
            } => {
                sqlx::query(
                    "SELECT 1 FROM sourcemap_files WHERE bundle_id = $1 AND debug_id = $2 \
                     AND location = 's3' LIMIT 1",
                )
                .bind(bundle_id)
                .bind(debug_id)
                .fetch_optional(db.pool())
                .await?
            }
        };
        Ok(found.is_some())
    }
}

/// Gets an object that a row in `s3` points to. `None` when the bucket or the object is gone.
pub async fn read(
    state: &AppState,
    blob: &Blob,
    max_bytes: u64,
) -> Result<Option<Vec<u8>>, AppError> {
    let Some(client) = state
        .storage
        .client(&state.db, &state.config.app_key)
        .await?
    else {
        tracing::error!(key = %blob.key(), "a blob is in S3 but no bucket is saved");
        return Ok(None);
    };
    client.get(&blob.key(), max_bytes).await.map_err(|error| {
        tracing::error!(key = %blob.key(), error = %error.summary(), "S3 read failed");
        AppError::Internal
    })
}

/// Rows with their blob in the database and in the bucket.
#[derive(Debug, Default, Clone, Copy, PartialEq, Eq)]
pub struct Counts {
    pub in_database: i64,
    pub in_bucket: i64,
}

pub async fn counts(db: &Database) -> Result<Counts, sqlx::Error> {
    let mut counts = Counts::default();
    for table in ["replay_segments", "sourcemap_files"] {
        let rows = sqlx::query(&format!(
            "SELECT location, CAST(COUNT(*) AS BIGINT) AS n FROM {table} GROUP BY location"
        ))
        .fetch_all(db.pool())
        .await?;
        for row in rows {
            let n: i64 = row.try_get("n")?;
            match row.try_get::<String, _>("location")?.as_str() {
                "s3" => counts.in_bucket += n,
                _ => counts.in_database += n,
            }
        }
    }
    Ok(counts)
}

/// Called by the scheduler leader each tick. Starts a mover pass every 15 seconds
/// and a sweep once a day, each detached and never two at once.
pub fn tick(state: &AppState, now: i64) {
    let storage = &state.storage;
    if now - storage.last_move_ms.load(Ordering::Relaxed) >= MOVE_EVERY_MS {
        storage.last_move_ms.store(now, Ordering::Relaxed);
        start_pass(state.clone());
    }
    if now - storage.last_sweep_ms.load(Ordering::Relaxed) >= SWEEP_EVERY_MS {
        storage.last_sweep_ms.store(now, Ordering::Relaxed);
        let state = state.clone();
        tokio::spawn(async move {
            match sweep(&state, now - SWEEP_MIN_AGE_MS).await {
                Ok(0) => {}
                Ok(deleted) => tracing::info!(deleted, "deleted S3 objects of deleted rows"),
                Err(error) => tracing::error!(error = %error.summary(), "S3 sweep failed"),
            }
        });
    }
}

/// Starts a mover pass unless one runs. Settings routes call it so a change takes effect at once.
pub fn start_pass(state: AppState) {
    if state.storage.moving.swap(true, Ordering::AcqRel) {
        return;
    }
    tokio::spawn(async move {
        let result = run_pass(&state).await;
        state.storage.moving.store(false, Ordering::Release);
        if let Err(error) = result {
            tracing::error!(%error, "moving blobs failed");
        }
    });
}

#[derive(Debug, thiserror::Error)]
pub enum MoveError {
    #[error("{}", .0.summary())]
    S3(#[from] S3Error),
    #[error("database: {0}")]
    Db(#[from] sqlx::Error),
}

impl MoveError {
    pub fn summary(&self) -> String {
        match self {
            Self::S3(error) => error.summary(),
            Self::Db(_) => "a database error stopped the move".to_owned(),
        }
    }
}

/// Moves every blob to where the settings want it. Returns the number of rows moved.
/// The page shows the error until a later pass succeeds.
pub async fn run_pass(state: &AppState) -> Result<u64, MoveError> {
    let settings = load_settings(&state.db, &state.config.app_key).await?;
    let Some(config) = settings.bucket else {
        state.storage.set_move_error(None);
        return Ok(0);
    };
    let client = S3Client::new(config)?;
    let limits = Limits::from(state);
    let result = if settings.blobs_in_s3 {
        drain(|| out_batch(&state.db, &client)).await
    } else {
        drain(|| in_batch(&state.db, &client, limits)).await
    };
    state
        .storage
        .set_move_error(result.as_ref().err().map(MoveError::summary));
    result
}

async fn drain<F, Fut>(mut batch: F) -> Result<u64, MoveError>
where
    F: FnMut() -> Fut,
    Fut: Future<Output = Result<u64, MoveError>>,
{
    let mut moved = 0;
    loop {
        let n = batch().await?;
        if n == 0 {
            return Ok(moved);
        }
        moved += n;
    }
}

#[derive(Clone, Copy)]
struct Limits {
    segment: u64,
    sourcemap: u64,
}

impl From<&AppState> for Limits {
    fn from(state: &AppState) -> Self {
        Self {
            segment: state.config.ingest.replay_max_body_bytes as u64,
            sourcemap: state.config.ingest.sourcemap_max_bundle_bytes as u64,
        }
    }
}

/// Puts up to one batch of each table into the bucket. Returns the rows handled.
async fn out_batch(db: &Database, client: &S3Client) -> Result<u64, MoveError> {
    let mut handled = 0;
    let segments = sqlx::query(
        "SELECT app_id, replay_id, segment_id, data FROM replay_segments WHERE location = 'db' LIMIT $1",
    )
    .bind(MOVE_BATCH)
    .fetch_all(db.pool())
    .await?;
    for row in segments {
        let (app_id, replay_id, segment_id): (String, String, i64) = (
            row.try_get("app_id")?,
            row.try_get("replay_id")?,
            row.try_get("segment_id")?,
        );
        let blob = Blob::Segment {
            app_id: app_id.clone(),
            replay_id: replay_id.clone(),
            segment_id,
        };
        client.put(&blob.key(), row.try_get("data")?).await?;
        let marked = sqlx::query(
            "UPDATE replay_segments SET location = 's3', data = $4 \
             WHERE app_id = $1 AND replay_id = $2 AND segment_id = $3 AND location = 'db'",
        )
        .bind(&app_id)
        .bind(&replay_id)
        .bind(segment_id)
        .bind(Vec::<u8>::new())
        .execute(db.pool())
        .await?
        .rows_affected();
        if marked == 0 {
            // Deleted while it was being put.
            client.delete(&blob.key()).await?;
        }
        handled += 1;
    }
    let files = sqlx::query(
        "SELECT app_id, debug_id, bundle_id, map_gz, minified_gz FROM sourcemap_files \
         WHERE location = 'db' LIMIT $1",
    )
    .bind(MOVE_BATCH)
    .fetch_all(db.pool())
    .await?;
    for row in files {
        let app_id: String = row.try_get("app_id")?;
        let debug_id: String = row.try_get("debug_id")?;
        let bundle_id: String = row.try_get("bundle_id")?;
        let minified: Option<Vec<u8>> = row.try_get("minified_gz")?;
        let map = Blob::Map {
            bundle_id: bundle_id.clone(),
            debug_id: debug_id.clone(),
        };
        let minified_blob = Blob::Minified {
            bundle_id: bundle_id.clone(),
            debug_id: debug_id.clone(),
        };
        client.put(&map.key(), row.try_get("map_gz")?).await?;
        if let Some(minified) = minified {
            client.put(&minified_blob.key(), minified).await?;
        }
        // The same bundle_id: a newer bundle that replaced the file meanwhile keeps its blob here.
        let marked = sqlx::query(
            "UPDATE sourcemap_files SET location = 's3', map_gz = $4, \
             minified_gz = CASE WHEN minified_gz IS NULL THEN NULL ELSE $4 END \
             WHERE app_id = $1 AND debug_id = $2 AND bundle_id = $3 AND location = 'db'",
        )
        .bind(&app_id)
        .bind(&debug_id)
        .bind(&bundle_id)
        .bind(Vec::<u8>::new())
        .execute(db.pool())
        .await?
        .rows_affected();
        if marked == 0 {
            for blob in [map, minified_blob] {
                if !blob.referenced(db).await? {
                    client.delete(&blob.key()).await?;
                }
            }
        }
        handled += 1;
    }
    Ok(handled)
}

/// Gets up to one batch of each table back into the database. Returns the rows handled.
async fn in_batch(db: &Database, client: &S3Client, limits: Limits) -> Result<u64, MoveError> {
    let mut handled = 0;
    let segments = sqlx::query(
        "SELECT app_id, replay_id, segment_id FROM replay_segments WHERE location = 's3' LIMIT $1",
    )
    .bind(MOVE_BATCH)
    .fetch_all(db.pool())
    .await?;
    for row in segments {
        let (app_id, replay_id, segment_id): (String, String, i64) = (
            row.try_get("app_id")?,
            row.try_get("replay_id")?,
            row.try_get("segment_id")?,
        );
        let blob = Blob::Segment {
            app_id: app_id.clone(),
            replay_id: replay_id.clone(),
            segment_id,
        };
        match client.get(&blob.key(), limits.segment).await? {
            Some(data) => {
                sqlx::query(
                    "UPDATE replay_segments SET location = 'db', data = $4 \
                     WHERE app_id = $1 AND replay_id = $2 AND segment_id = $3 AND location = 's3'",
                )
                .bind(&app_id)
                .bind(&replay_id)
                .bind(segment_id)
                .bind(data)
                .execute(db.pool())
                .await?;
            }
            None => {
                tracing::warn!(key = %blob.key(), "a replay segment is missing in S3; its row is deleted");
                sqlx::query(
                    "DELETE FROM replay_segments \
                     WHERE app_id = $1 AND replay_id = $2 AND segment_id = $3 AND location = 's3'",
                )
                .bind(&app_id)
                .bind(&replay_id)
                .bind(segment_id)
                .execute(db.pool())
                .await?;
            }
        }
        client.delete(&blob.key()).await?;
        handled += 1;
    }
    let files = sqlx::query(
        "SELECT app_id, debug_id, bundle_id, minified_gz IS NOT NULL AS has_minified \
         FROM sourcemap_files WHERE location = 's3' LIMIT $1",
    )
    .bind(MOVE_BATCH)
    .fetch_all(db.pool())
    .await?;
    for row in files {
        let app_id: String = row.try_get("app_id")?;
        let debug_id: String = row.try_get("debug_id")?;
        let bundle_id: String = row.try_get("bundle_id")?;
        let has_minified = flag(&row, "has_minified")?;
        let map = Blob::Map {
            bundle_id: bundle_id.clone(),
            debug_id: debug_id.clone(),
        };
        let minified_blob = Blob::Minified {
            bundle_id: bundle_id.clone(),
            debug_id: debug_id.clone(),
        };
        let map_gz = client.get(&map.key(), limits.sourcemap).await?;
        let minified = if has_minified {
            client.get(&minified_blob.key(), limits.sourcemap).await?
        } else {
            None
        };
        match map_gz {
            Some(map_gz) => {
                sqlx::query(
                    "UPDATE sourcemap_files SET location = 'db', map_gz = $4, minified_gz = $5 \
                     WHERE app_id = $1 AND debug_id = $2 AND bundle_id = $3 AND location = 's3'",
                )
                .bind(&app_id)
                .bind(&debug_id)
                .bind(&bundle_id)
                .bind(map_gz)
                .bind(minified)
                .execute(db.pool())
                .await?;
            }
            None => {
                tracing::warn!(key = %map.key(), "a source map is missing in S3; its row is deleted");
                sqlx::query(
                    "DELETE FROM sourcemap_files \
                     WHERE app_id = $1 AND debug_id = $2 AND bundle_id = $3 AND location = 's3'",
                )
                .bind(&app_id)
                .bind(&debug_id)
                .bind(&bundle_id)
                .execute(db.pool())
                .await?;
            }
        }
        // Other apps that share the bundle may still read these objects.
        for blob in [map, minified_blob] {
            if !blob.referenced(db).await? {
                client.delete(&blob.key()).await?;
            }
        }
        handled += 1;
    }
    Ok(handled)
}

/// `minified_gz IS NOT NULL` is a boolean on Postgres and an integer on SQLite.
fn flag(row: &sqlx::any::AnyRow, column: &str) -> Result<bool, sqlx::Error> {
    row.try_get::<bool, _>(column)
        .or_else(|_| row.try_get::<i64, _>(column).map(|value| value != 0))
}

/// Deletes objects older than `before_ms` that no row in `s3` needs. Returns how many.
pub async fn sweep(state: &AppState, before_ms: i64) -> Result<u64, MoveError> {
    let Some(client) = load_settings(&state.db, &state.config.app_key)
        .await?
        .bucket
        .map(S3Client::new)
        .transpose()?
    else {
        return Ok(0);
    };
    let mut deleted = 0;
    for prefix in ["replays/", "sourcemaps/"] {
        let mut after = None;
        loop {
            let page = client.list(prefix, after).await?;
            for object in page.objects {
                if object.last_modified.timestamp_millis() >= before_ms {
                    continue;
                }
                let Some(blob) = Blob::parse(&object.key) else {
                    continue;
                };
                if !blob.referenced(&state.db).await? {
                    client.delete(&object.key).await?;
                    deleted += 1;
                }
            }
            match page.next {
                Some(next) => after = Some(next),
                None => break,
            }
        }
    }
    Ok(deleted)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn keys_round_trip_and_foreign_keys_are_ignored() {
        for blob in [
            Blob::Segment {
                app_id: "a1".into(),
                replay_id: "r1".into(),
                segment_id: 3,
            },
            Blob::Map {
                bundle_id: "b1".into(),
                debug_id: "d1".into(),
            },
            Blob::Minified {
                bundle_id: "b1".into(),
                debug_id: "d1".into(),
            },
        ] {
            assert_eq!(Blob::parse(&blob.key()), Some(blob));
        }
        for key in [
            ".owlee-probe/x",
            "replays/a1/r1/x",
            "replays/a1//1",
            "sourcemaps/b1/d1/other",
            "backups/db",
        ] {
            assert_eq!(Blob::parse(key), None, "{key}");
        }
    }
}

pub fn routes() -> axum::Router<AppState> {
    use axum::routing::{get, put};
    axum::Router::new()
        .route("/admin/storage", get(view).put(set_switch))
        .route(
            "/admin/storage/bucket",
            put(save_bucket).delete(remove_bucket),
        )
}

#[derive(serde::Serialize)]
struct BucketView {
    endpoint: String,
    region: String,
    bucket: String,
    prefix: String,
    access_key_id: String,
    has_secret: bool,
    path_style: bool,
}

#[derive(serde::Serialize)]
struct StorageView {
    bucket: Option<BucketView>,
    blobs_in_s3: bool,
    in_database: i64,
    in_bucket: i64,
    move_error: Option<String>,
}

async fn storage_view(state: &AppState) -> Result<Json<StorageView>, AppError> {
    let settings = load_settings(&state.db, &state.config.app_key).await?;
    let counts = counts(&state.db).await?;
    Ok(Json(StorageView {
        bucket: settings.bucket.map(|config| BucketView {
            has_secret: !config.secret_access_key.is_empty(),
            endpoint: config.endpoint,
            region: config.region,
            bucket: config.bucket,
            prefix: config.prefix,
            access_key_id: config.access_key_id,
            path_style: config.path_style,
        }),
        blobs_in_s3: settings.blobs_in_s3,
        in_database: counts.in_database,
        in_bucket: counts.in_bucket,
        move_error: state.storage.move_error(),
    }))
}

async fn view(
    State(state): State<AppState>,
    caller: crate::routes::Caller,
) -> Result<Json<StorageView>, AppError> {
    crate::routes::require_root(&state, caller).await?;
    storage_view(&state).await
}

#[derive(serde::Deserialize)]
struct BucketBody {
    endpoint: String,
    #[serde(default)]
    region: String,
    bucket: String,
    #[serde(default)]
    prefix: String,
    access_key_id: String,
    /// Empty keeps the saved secret.
    #[serde(default)]
    secret_access_key: String,
    #[serde(default)]
    path_style: bool,
}

/// Saves the bucket after a probe that puts, gets, and deletes one object.
async fn save_bucket(
    State(state): State<AppState>,
    caller: crate::routes::Caller,
    Json(body): Json<BucketBody>,
) -> Result<Json<StorageView>, AppError> {
    let actor = crate::routes::require_root(&state, caller).await?;
    let saved = load_settings(&state.db, &state.config.app_key).await?;
    let secret = match body.secret_access_key.trim() {
        "" => saved
            .bucket
            .as_ref()
            .map(|config| config.secret_access_key.clone())
            .filter(|secret| !secret.is_empty())
            .ok_or_else(|| AppError::field("secret_access_key", "Enter the secret access key."))?,
        secret => secret.to_owned(),
    };
    for (name, value) in [
        ("endpoint", &body.endpoint),
        ("bucket", &body.bucket),
        ("access_key_id", &body.access_key_id),
    ] {
        if value.trim().is_empty() {
            return Err(AppError::field(name, "Enter a value."));
        }
    }
    let config = S3Config {
        endpoint: body.endpoint.trim().to_owned(),
        region: body.region.trim().to_owned(),
        bucket: body.bucket.trim().to_owned(),
        prefix: body.prefix.trim().to_owned(),
        access_key_id: body.access_key_id.trim().to_owned(),
        secret_access_key: secret,
        path_style: body.path_style,
    };
    if let Some(old) = &saved.bucket {
        let moved = (
            old.endpoint.as_str(),
            old.bucket.as_str(),
            old.prefix.as_str(),
        ) != (
            config.endpoint.as_str(),
            config.bucket.as_str(),
            config.prefix.as_str(),
        );
        if moved && counts(&state.db).await?.in_bucket > 0 {
            return Err(AppError::Conflict(
                "Blobs are stored in the saved bucket. Turn off Store in the bucket and wait until they are back in the database before you change the endpoint, bucket, or prefix.".into(),
            ));
        }
    }
    let client = S3Client::new(config.clone())
        .map_err(|error| AppError::field("endpoint", error.summary()))?;
    client.probe().await.map_err(|error| {
        AppError::field(
            "endpoint",
            format!("Owlee could not write to the bucket: {}.", error.summary()),
        )
    })?;
    let now = TimestampMillis::now();
    let settings = Settings {
        bucket: Some(config),
        blobs_in_s3: saved.blobs_in_s3,
    };
    save_settings(&state.db, &state.config.app_key, &settings, now).await?;
    audit(&state, actor.id, "instance.storage_bucket_saved", now).await;
    start_pass(state.clone());
    storage_view(&state).await
}

async fn remove_bucket(
    State(state): State<AppState>,
    caller: crate::routes::Caller,
) -> Result<Json<StorageView>, AppError> {
    let actor = crate::routes::require_root(&state, caller).await?;
    let saved = load_settings(&state.db, &state.config.app_key).await?;
    if saved.blobs_in_s3 || counts(&state.db).await?.in_bucket > 0 {
        return Err(AppError::Conflict(
            "Blobs are stored in the bucket. Turn off Store in the bucket and wait until they are back in the database.".into(),
        ));
    }
    let now = TimestampMillis::now();
    save_settings(&state.db, &state.config.app_key, &Settings::default(), now).await?;
    audit(&state, actor.id, "instance.storage_bucket_removed", now).await;
    storage_view(&state).await
}

#[derive(serde::Deserialize)]
struct SwitchBody {
    blobs_in_s3: bool,
}

async fn set_switch(
    State(state): State<AppState>,
    caller: crate::routes::Caller,
    Json(body): Json<SwitchBody>,
) -> Result<Json<StorageView>, AppError> {
    let actor = crate::routes::require_root(&state, caller).await?;
    let saved = load_settings(&state.db, &state.config.app_key).await?;
    if body.blobs_in_s3 && saved.bucket.is_none() {
        return Err(AppError::Conflict("Save a bucket first.".into()));
    }
    let now = TimestampMillis::now();
    let settings = Settings {
        blobs_in_s3: body.blobs_in_s3,
        ..saved
    };
    save_settings(&state.db, &state.config.app_key, &settings, now).await?;
    let action = if body.blobs_in_s3 {
        "instance.storage_blobs_to_bucket"
    } else {
        "instance.storage_blobs_to_database"
    };
    audit(&state, actor.id, action, now).await;
    start_pass(state.clone());
    storage_view(&state).await
}

async fn audit(state: &AppState, actor: owlee_platform::Id, action: &str, now: TimestampMillis) {
    let _ =
        crate::repo::insert_audit(&state.db, Some(actor), action, "installation", None, now).await;
}
