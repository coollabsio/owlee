//! Resolves JavaScript frames at ingest with the app's uploaded source maps.
//! Built caches stay in memory, keyed by app and debug ID, bounded by
//! `OWLEE_SOURCEMAP_CACHE_MB`.

use std::collections::HashMap;
use std::io::Read;
use std::sync::Arc;
use std::sync::atomic::{AtomicI64, Ordering};

use flate2::read::GzDecoder;
use owlee_errors::{
    NormalizedEvent, build_cache, normalize_event, resolve_js_frames, sourcemap_debug_ids,
};
use owlee_platform::{Database, TimestampMillis};
use quick_cache::sync::{Cache, DefaultLifecycle};
use quick_cache::{DefaultHashBuilder, OptionsBuilder, Weighter};
use uuid::Uuid;

use crate::error::AppError;
use crate::state::AppState;
use crate::storage::{self, Blob};

const DAY_MS: i64 = 86_400_000;

type Key = (String, Uuid);

pub struct SourceMapCaches {
    built: Cache<Key, Arc<Built>, ByBytes>,
}

struct Built {
    bytes: Vec<u8>,
    /// `last_used_at` as this process last wrote or read it.
    used_at: AtomicI64,
}

#[derive(Clone)]
struct ByBytes;

impl Weighter<Key, Arc<Built>> for ByBytes {
    fn weight(&self, _key: &Key, built: &Arc<Built>) -> u64 {
        built.bytes.len() as u64
    }
}

enum Miss {
    NoFile,
    Failed(AppError),
}

impl SourceMapCaches {
    #[must_use]
    pub fn new(capacity_mb: usize) -> Self {
        // One shard: quick_cache splits the capacity between shards and
        // refuses an item larger than its shard's part.
        let options = OptionsBuilder::new()
            .shards(1)
            .estimated_items_capacity(256)
            .weight_capacity(capacity_mb as u64 * 1024 * 1024)
            .build()
            .expect("every option is set");
        Self {
            built: Cache::with_options(
                options,
                ByBytes,
                DefaultHashBuilder::default(),
                DefaultLifecycle::default(),
            ),
        }
    }

    pub fn forget(&self, app_id: &str, ids: &[Uuid]) {
        for &id in ids {
            self.built.remove(&(app_id.to_owned(), id));
        }
    }

    /// The caches of the app's files with these debug IDs. Two misses for one
    /// key build it once. A missing file is not remembered, so an upload after
    /// the miss is used by the next event.
    async fn fetch(
        &self,
        state: &AppState,
        app_id: &str,
        ids: &[Uuid],
    ) -> Result<HashMap<Uuid, Arc<Built>>, AppError> {
        let mut found = HashMap::new();
        for &id in ids {
            let key = (app_id.to_owned(), id);
            match self
                .built
                .get_or_insert_async(&key, load(state, app_id, id))
                .await
            {
                Ok(built) => {
                    touch(&state.db, app_id, id, &built).await;
                    found.insert(id, built);
                }
                Err(Miss::NoFile) => {}
                Err(Miss::Failed(error)) => return Err(error),
            }
        }
        Ok(found)
    }
}

/// Resolves the event's frames, and normalizes it again when they changed, so
/// the fingerprint uses the original frames. Events with no source map image
/// return at once.
pub async fn resolve(
    state: &AppState,
    app_id: &str,
    mut event: NormalizedEvent,
) -> Result<NormalizedEvent, AppError> {
    let ids = sourcemap_debug_ids(&event.raw);
    if ids.is_empty() {
        return Ok(event);
    }
    let caches = state.sourcemap_caches.fetch(state, app_id, &ids).await?;
    let mut raw = std::mem::take(&mut event.raw);
    let (raw, changed) = tokio::task::spawn_blocking(move || {
        let changed = resolve_js_frames(&mut raw, |id| {
            caches.get(&id).map(|built| built.bytes.as_slice())
        });
        (raw, changed)
    })
    .await
    .map_err(|_| AppError::Internal)?;
    Ok(if changed {
        normalize_event(raw)
    } else {
        NormalizedEvent { raw, ..event }
    })
}

async fn load(state: &AppState, app_id: &str, id: Uuid) -> Result<Arc<Built>, Miss> {
    let (mut map_gz, mut minified_gz, used_at, location, bundle_id): (
        Vec<u8>,
        Option<Vec<u8>>,
        i64,
        String,
        String,
    ) = sqlx::query_as(
        "SELECT map_gz, minified_gz, last_used_at, location, bundle_id FROM sourcemap_files \
         WHERE app_id = $1 AND debug_id = $2",
    )
    .bind(app_id)
    .bind(id.to_string())
    .fetch_optional(state.db.pool())
    .await
    .map_err(|error| Miss::Failed(error.into()))?
    .ok_or(Miss::NoFile)?;
    if location == "s3" {
        let max = state.config.ingest.sourcemap_max_bundle_bytes as u64;
        let debug_id = id.to_string();
        let map = Blob::Map {
            bundle_id: bundle_id.clone(),
            debug_id: debug_id.clone(),
        };
        map_gz = storage::read(state, &map, max)
            .await
            .map_err(Miss::Failed)?
            .ok_or(Miss::NoFile)?;
        if minified_gz.is_some() {
            let minified = Blob::Minified {
                bundle_id,
                debug_id,
            };
            minified_gz = storage::read(state, &minified, max)
                .await
                .map_err(Miss::Failed)?;
        }
    }
    let built = tokio::task::spawn_blocking(move || {
        let minified = minified_gz.as_deref().map(gunzip).transpose()?;
        build_cache(&minified.unwrap_or_default(), &gunzip(&map_gz)?)
            .map_err(|error| error.to_string())
    })
    .await
    .map_err(|_| Miss::Failed(AppError::Internal))?;
    match built {
        Ok(bytes) => Ok(Arc::new(Built {
            bytes,
            used_at: AtomicI64::new(used_at),
        })),
        Err(error) => {
            tracing::warn!(app_id, debug_id = %id, error, "stored source map does not build");
            Err(Miss::NoFile)
        }
    }
}

fn gunzip(data: &[u8]) -> Result<Vec<u8>, String> {
    let mut out = Vec::new();
    GzDecoder::new(data)
        .read_to_end(&mut out)
        .map_err(|error| error.to_string())?;
    Ok(out)
}

/// Moves `last_used_at` forward at most once a day per file, so retention keeps
/// files in use and ingest does not write on every event.
async fn touch(db: &Database, app_id: &str, id: Uuid, built: &Built) {
    let now = TimestampMillis::now().as_millis();
    let seen = built.used_at.load(Ordering::Relaxed);
    if now - seen < DAY_MS
        || built
            .used_at
            .compare_exchange(seen, now, Ordering::Relaxed, Ordering::Relaxed)
            .is_err()
    {
        return;
    }
    let updated = sqlx::query(
        "UPDATE sourcemap_files SET last_used_at = $1 WHERE app_id = $2 AND debug_id = $3 AND last_used_at < $4",
    )
    .bind(now)
    .bind(app_id)
    .bind(id.to_string())
    .bind(now - DAY_MS)
    .execute(db.pool())
    .await;
    if let Err(error) = updated {
        tracing::warn!(app_id, debug_id = %id, error = %error, "failed to mark a source map used");
    }
}
