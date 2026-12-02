use axum::body::Body;
use axum::extract::{Path, Query, Request, State};
use axum::http::StatusCode;
use axum::http::header::{self, HeaderMap, HeaderValue};
use axum::response::Response;
use http_body_util::BodyExt;
use owlee_errors::{BodyError, decode_body, normalize_event, parse_envelope};
use serde::Deserialize;
use serde_json::{Value, json};

use super::replay::{self, ReplayItems};
use super::{sourcemap_cache, store};
use crate::browser;
use crate::error::AppError;
use crate::intake::DropReason;
use crate::peer::Client;
use crate::quota;
use crate::state::AppState;

#[derive(Debug, Deserialize, Default)]
pub struct SentryQuery {
    #[serde(default)]
    pub sentry_key: Option<String>,
    #[serde(default)]
    pub sentry_version: Option<String>,
    #[serde(default)]
    pub sentry_client: Option<String>,
}

pub async fn ingest_options(headers: HeaderMap) -> Response {
    cors_response(StatusCode::OK, HeaderMap::new(), None, &headers)
}

pub async fn ingest_envelope(
    State(state): State<AppState>,
    Path(app_id): Path<String>,
    Query(query): Query<SentryQuery>,
    headers: HeaderMap,
    request: Request,
) -> Response {
    let max_body = state.config.ingest.replay_max_body_bytes;
    let (decoded, ip_key) = match read_body(&state, &app_id, &headers, request, max_body).await {
        Ok(read) => read,
        Err(response) => return response,
    };
    let envelope = match parse_envelope(&decoded) {
        Ok(envelope) => envelope,
        Err(error) => {
            tracing::warn!(error = %error, "rejected envelope");
            return ingest_error(&headers, StatusCode::BAD_REQUEST, error.to_string());
        }
    };
    let max_event = state.config.ingest.error_max_body_bytes;
    if envelope
        .items
        .iter()
        .any(|item| item.item_type == "event" && item.payload.len() > max_event)
    {
        return too_large(&headers);
    }
    let dsn_key = envelope
        .header
        .get("dsn")
        .and_then(Value::as_str)
        .and_then(public_key_from_dsn);
    let key = match resolve_key(auth_key(&headers), query.sentry_key.clone(), dsn_key) {
        Ok(key) => key,
        Err(message) => return ingest_error(&headers, StatusCode::UNAUTHORIZED, message),
    };
    let app = match store::app_for_ingest(&state.db, &app_id, &key).await {
        Ok(app) => app,
        Err(error) => return ingest_error_from(&headers, error),
    };
    if let Some(response) = admit_origin(&state, &headers, &app) {
        return response;
    }
    let replay_items = ReplayItems::of(&envelope);
    let has_event = envelope.items.iter().any(|item| item.item_type == "event");
    // A replay-only envelope takes from the replay buckets instead (D11).
    if (has_event || replay_items.is_empty())
        && let Some(response) = admit_app(&state, &headers, &app)
    {
        return response;
    }
    let mut response = None;
    let mut seen_event = false;
    for item in envelope
        .items
        .iter()
        .filter(|item| item.item_type == "event")
    {
        // An envelope carries at most one event. More would be stored for
        // a single rate-limit token.
        if seen_event {
            state.error_intake.dropped(&app.id, DropReason::Malformed);
            tracing::warn!("dropped extra event item in envelope");
            continue;
        }
        seen_event = true;
        let payload = match serde_json::from_slice::<Value>(&item.payload) {
            Ok(payload) => payload,
            Err(error) => {
                state.error_intake.dropped(&app.id, DropReason::Malformed);
                tracing::warn!(error = %error, "skipped malformed event item");
                continue;
            }
        };
        let event = normalize_event(payload);
        response = match accept_event(&state, &headers, &app, event).await {
            Ok(Accepted::Stored(id)) => Some(json_ok(&headers, json!({ "id": id }))),
            Ok(Accepted::Filtered) => None,
            Ok(Accepted::Limited(limited)) => Some(limited),
            Err(error) => {
                state
                    .error_intake
                    .dropped(&app.id, DropReason::StorageFailed);
                tracing::error!(error = %error, "failed to store sentry event");
                return ingest_error(
                    &headers,
                    StatusCode::INTERNAL_SERVER_ERROR,
                    "failed to store event".into(),
                );
            }
        };
    }
    for item in &envelope.items {
        if !matches!(
            item.item_type.as_str(),
            "event" | "replay_event" | "replay_recording" | "replay_video"
        ) {
            tracing::debug!(
                item_type = item.item_type.as_str(),
                bytes = item.payload.len(),
                "ignored envelope item"
            );
        }
    }
    let replay_limit = if replay_items.is_empty() {
        None
    } else {
        replay::intake(&state, &app, replay_items, has_event, &ip_key).await
    };
    let mut response = response.unwrap_or_else(|| json_ok(&headers, json!({})));
    if let Some(limit) = replay_limit {
        add_rate_limit(&mut response, &limit.header_entry());
    }
    response
}

pub async fn ingest_store(
    State(state): State<AppState>,
    Path(app_id): Path<String>,
    Query(query): Query<SentryQuery>,
    headers: HeaderMap,
    request: Request,
) -> Response {
    let max_body = state.config.ingest.error_max_body_bytes;
    let decoded = match read_body(&state, &app_id, &headers, request, max_body).await {
        Ok((decoded, _)) => decoded,
        Err(response) => return response,
    };
    let payload: Value = match serde_json::from_slice(&decoded) {
        Ok(payload) => payload,
        Err(_) => {
            return ingest_error(
                &headers,
                StatusCode::BAD_REQUEST,
                "store body is not JSON".into(),
            );
        }
    };
    let key = match resolve_key(auth_key(&headers), query.sentry_key, None) {
        Ok(key) => key,
        Err(message) => return ingest_error(&headers, StatusCode::UNAUTHORIZED, message),
    };
    let app = match store::app_for_ingest(&state.db, &app_id, &key).await {
        Ok(app) => app,
        Err(error) => return ingest_error_from(&headers, error),
    };
    if let Some(response) = admit_origin(&state, &headers, &app) {
        return response;
    }
    if let Some(response) = admit_app(&state, &headers, &app) {
        return response;
    }
    let event = normalize_event(payload);
    match accept_event(&state, &headers, &app, event).await {
        Ok(Accepted::Stored(id)) => json_ok(&headers, json!({ "id": id })),
        Ok(Accepted::Filtered) => json_ok(&headers, json!({})),
        Ok(Accepted::Limited(response)) => response,
        Err(error) => {
            state
                .error_intake
                .dropped(&app.id, DropReason::StorageFailed);
            tracing::error!(error = %error, "failed to store sentry event");
            ingest_error(
                &headers,
                StatusCode::INTERNAL_SERVER_ERROR,
                "failed to store event".into(),
            )
        }
    }
}

pub async fn ingest_security(headers: HeaderMap) -> Response {
    json_ok(&headers, json!({}))
}

enum Accepted {
    Stored(String),
    /// An inbound filter matched. It answers 200 so the SDK neither retries nor backs off.
    Filtered,
    Limited(Response),
}

/// Takes the sender's rate-limit token before any of the body is read, then
/// reads and decodes at most `max_body`. A sender with a wrong key or a
/// malformed body spends tokens too. Returns the client's rate-limit key, so a
/// replay-only envelope can give its error token back.
async fn read_body(
    state: &AppState,
    claimed_app_id: &str,
    headers: &HeaderMap,
    request: Request,
    max_body: usize,
) -> Result<(Vec<u8>, String), Response> {
    let client = Client::of(&state.config, headers, request.extensions());
    let ip_limit = state
        .error_ip_limit
        .check(&format!("error-ip:{}", client.limit_key));
    if !ip_limit.allowed {
        state
            .error_intake
            .dropped_if_known(claimed_app_id, DropReason::ClientRateLimit);
        // The category is not known before the body is read.
        return Err(rate_limited(
            headers,
            ip_limit.retry_after_secs,
            "error;replay",
            "ip",
            "",
        ));
    }
    let bytes = read_limited(request, max_body, headers).await?;
    let decoded = decode_body(
        header_str(headers, header::CONTENT_ENCODING),
        &bytes,
        max_body,
    )
    .map_err(|error| {
        tracing::warn!(error = %error, "rejected error ingest body");
        match error {
            BodyError::TooLarge => too_large(headers),
            other => ingest_error(headers, StatusCode::BAD_REQUEST, other.to_string()),
        }
    })?;
    Ok((decoded, client.limit_key))
}

/// The origin check comes before the buckets, so other web pages cannot use up
/// the app's bucket. A request without `Origin` and `Referer` passes, as server
/// SDKs send neither. A script can still forge `Origin`.
fn admit_origin(state: &AppState, headers: &HeaderMap, app: &store::App) -> Option<Response> {
    let allow_all = app.allowed_domains.is_empty() || app.allowed_domains.iter().any(|d| d == "*");
    if !allow_all {
        let host = browser::request_host(
            header_str(headers, header::ORIGIN),
            header_str(headers, header::REFERER),
        );
        if host.is_some_and(|host| {
            !browser::host_allowed(
                &host,
                &app.allowed_domains,
                state.config.ingest.allow_localhost,
            )
        }) {
            state
                .error_intake
                .dropped(&app.id, DropReason::OriginNotAllowed);
            return Some(ingest_error(
                headers,
                StatusCode::FORBIDDEN,
                "origin is not allowed for this app".into(),
            ));
        }
    }
    None
}

fn admit_app(state: &AppState, headers: &HeaderMap, app: &store::App) -> Option<Response> {
    let app_limit = state
        .error_project_limit
        .check(&format!("error-app:{}", app.id));
    if !app_limit.allowed {
        state
            .error_intake
            .dropped(&app.id, DropReason::SourceRateLimit);
        return Some(rate_limited(
            headers,
            app_limit.retry_after_secs,
            "error",
            "key",
            "",
        ));
    }
    None
}

async fn accept_event(
    state: &AppState,
    headers: &HeaderMap,
    app: &store::App,
    event: owlee_errors::NormalizedEvent,
) -> Result<Accepted, String> {
    if app
        .inbound_filters
        .iter()
        .any(|filter| filter.matches(&event))
    {
        state.error_intake.dropped(&app.id, DropReason::Filtered);
        return Ok(Accepted::Filtered);
    }
    // Before the quotas, which run inside the store transaction.
    let event = sourcemap_cache::resolve(state, &app.id, event)
        .await
        .map_err(|error| error.to_string())?;
    let global = quota::error_quota(&state.db)
        .await
        .map_err(|error| error.to_string())?;
    let quota = quota::effective(global, app.daily_quota);
    let ingested = store::ingest_event(
        &state.db,
        &state.config.app_key,
        app,
        &event,
        quota,
        state.config.ingest.error_keep_first,
        state.config.ingest.error_sample_window_secs,
    )
    .await
    .map_err(|error| error.to_string())?;
    if let Some(reason) = ingested.refused {
        state.error_intake.dropped(&app.id, reason);
        let (scope, code) = match reason {
            DropReason::SpikeProtection => ("project", "spike_protection"),
            _ => ("organization", "quota_exceeded"),
        };
        return Ok(Accepted::Limited(rate_limited(
            headers,
            ingested.retry_after_secs,
            "error",
            scope,
            code,
        )));
    }
    state.error_intake.stored(&app.id);
    if let Some(alert) = ingested.alert {
        super::alert::send(state, app, alert);
    }
    Ok(Accepted::Stored(ingested.id))
}

async fn read_limited(
    request: Request,
    max: usize,
    headers: &HeaderMap,
) -> Result<Vec<u8>, Response> {
    if let Some(length) = headers
        .get(header::CONTENT_LENGTH)
        .and_then(|value| value.to_str().ok())
        .and_then(|value| value.parse::<usize>().ok())
    {
        if length > max {
            return Err(too_large(headers));
        }
    }
    let mut body = request.into_body();
    let mut bytes = Vec::new();
    while let Some(frame) = body.frame().await {
        let frame = match frame {
            Ok(frame) => frame,
            Err(_) => return Err(too_large(headers)),
        };
        let Ok(data) = frame.into_data() else {
            continue;
        };
        if bytes.len().saturating_add(data.len()) > max {
            return Err(too_large(headers));
        }
        bytes.extend_from_slice(&data);
    }
    Ok(bytes)
}

fn too_large(request_headers: &HeaderMap) -> Response {
    ingest_error(
        request_headers,
        StatusCode::PAYLOAD_TOO_LARGE,
        "payload too large".into(),
    )
}

fn rate_limited(
    request_headers: &HeaderMap,
    retry_after: u64,
    categories: &str,
    scope: &str,
    reason: &str,
) -> Response {
    let retry_after = retry_after.max(1);
    let mut response = ingest_error(
        request_headers,
        StatusCode::TOO_MANY_REQUESTS,
        "rate limit exceeded".into(),
    );
    let headers = response.headers_mut();
    if let Ok(value) = HeaderValue::from_str(&retry_after.to_string()) {
        headers.insert(header::RETRY_AFTER, value);
    }
    let limit = if reason.is_empty() {
        format!("{retry_after}:{categories}:{scope}")
    } else {
        format!("{retry_after}:{categories}:{scope}:{reason}")
    };
    add_rate_limit(&mut response, &limit);
    response
}

/// Appends one entry to `X-Sentry-Rate-Limits`, which SDKs read on every response.
fn add_rate_limit(response: &mut Response, entry: &str) {
    let headers = response.headers_mut();
    let value = match headers
        .get("x-sentry-rate-limits")
        .and_then(|value| value.to_str().ok())
    {
        Some(existing) => format!("{existing}, {entry}"),
        None => entry.to_owned(),
    };
    if let Ok(value) = HeaderValue::from_str(&value) {
        headers.insert("x-sentry-rate-limits", value);
    }
    headers.insert(
        header::ACCESS_CONTROL_EXPOSE_HEADERS,
        HeaderValue::from_static("Retry-After, X-Sentry-Rate-Limits, X-Sentry-Error"),
    );
}

fn auth_key(headers: &HeaderMap) -> Option<String> {
    header_str(headers, "x-sentry-auth")
        .and_then(sentry_key_from_header)
        .or_else(|| header_str(headers, header::AUTHORIZATION).and_then(sentry_key_from_header))
}

fn sentry_key_from_header(value: &str) -> Option<String> {
    let rest = value.trim().trim_start_matches("Sentry").trim();
    for part in rest.split(',') {
        let part = part.trim();
        let Some(raw) = part
            .strip_prefix("sentry_key=")
            .or_else(|| part.strip_prefix("sentry_key:"))
        else {
            continue;
        };
        let key = raw.trim().trim_matches('"').trim();
        if !key.is_empty() {
            return Some(key.to_owned());
        }
    }
    None
}

fn public_key_from_dsn(dsn: &str) -> Option<String> {
    let after_scheme = dsn.split("://").nth(1)?;
    let userinfo = after_scheme.split('@').next()?;
    let key = userinfo.split(':').next()?.trim();
    if key.is_empty() {
        None
    } else {
        Some(percent_decode(key))
    }
}

fn percent_decode(value: &str) -> String {
    let bytes = value.as_bytes();
    let mut output = Vec::with_capacity(bytes.len());
    let mut index = 0;
    while index < bytes.len() {
        if bytes[index] == b'%' && index + 2 < bytes.len() {
            if let Ok(byte) = u8::from_str_radix(
                std::str::from_utf8(&bytes[index + 1..index + 3]).unwrap_or(""),
                16,
            ) {
                output.push(byte);
                index += 3;
                continue;
            }
        }
        output.push(bytes[index]);
        index += 1;
    }
    String::from_utf8(output).unwrap_or_else(|_| value.to_owned())
}

fn resolve_key(
    header_key: Option<String>,
    query_key: Option<String>,
    dsn_key: Option<String>,
) -> Result<String, String> {
    let mut presented = Vec::new();
    if let Some(key) = header_key {
        presented.push(key);
    }
    if let Some(key) = query_key.filter(|key| !key.is_empty()) {
        presented.push(key);
    }
    if presented.is_empty() {
        return dsn_key.ok_or_else(|| "missing sentry public key".to_owned());
    }
    if presented.iter().skip(1).any(|key| key != &presented[0]) {
        return Err("sentry public key mismatch".into());
    }
    if let Some(dsn_key) = dsn_key {
        if dsn_key != presented[0] {
            return Err("dsn public key does not match sentry auth".into());
        }
    }
    Ok(presented.remove(0))
}

fn header_str<'a>(headers: &'a HeaderMap, name: impl header::AsHeaderName) -> Option<&'a str> {
    headers.get(name)?.to_str().ok()
}

fn json_ok(request_headers: &HeaderMap, body: Value) -> Response {
    let mut headers = HeaderMap::new();
    headers.insert(
        header::CONTENT_TYPE,
        HeaderValue::from_static("application/json"),
    );
    cors_response(
        StatusCode::OK,
        headers,
        Some(body.to_string().into_bytes()),
        request_headers,
    )
}

fn ingest_error(request_headers: &HeaderMap, status: StatusCode, message: String) -> Response {
    let mut headers = HeaderMap::new();
    headers.insert(
        header::CONTENT_TYPE,
        HeaderValue::from_static("application/json"),
    );
    if let Ok(value) = HeaderValue::from_str(&message) {
        headers.insert("x-sentry-error", value);
    }
    cors_response(
        status,
        headers,
        Some(json!({ "detail": message }).to_string().into_bytes()),
        request_headers,
    )
}

fn ingest_error_from(request_headers: &HeaderMap, error: AppError) -> Response {
    let (status, message) = match error {
        AppError::Unauthorized => (StatusCode::UNAUTHORIZED, "invalid sentry public key".into()),
        AppError::NotFound => (StatusCode::NOT_FOUND, "unknown app".into()),
        other => (StatusCode::INTERNAL_SERVER_ERROR, other.to_string()),
    };
    ingest_error(request_headers, status, message)
}

fn cors_response(
    status: StatusCode,
    mut headers: HeaderMap,
    body: Option<Vec<u8>>,
    request_headers: &HeaderMap,
) -> Response {
    headers.insert(
        header::ACCESS_CONTROL_ALLOW_ORIGIN,
        HeaderValue::from_static("*"),
    );
    headers.insert(
        header::ACCESS_CONTROL_ALLOW_METHODS,
        HeaderValue::from_static("POST, OPTIONS"),
    );
    let allow = request_headers
        .get(header::ACCESS_CONTROL_REQUEST_HEADERS)
        .and_then(|value| value.to_str().ok())
        .unwrap_or(
            "Content-Type, X-Sentry-Auth, Authorization, X-Requested-With, baggage, sentry-trace",
        );
    if let Ok(value) = HeaderValue::from_str(allow) {
        headers.insert(header::ACCESS_CONTROL_ALLOW_HEADERS, value);
    }
    headers.insert(
        header::ACCESS_CONTROL_MAX_AGE,
        HeaderValue::from_static("86400"),
    );
    let mut response = Response::builder().status(status);
    for (name, value) in headers.iter() {
        response = response.header(name, value);
    }
    response
        .body(Body::from(body.unwrap_or_default()))
        .unwrap_or_else(|_| Response::new(Body::empty()))
}
