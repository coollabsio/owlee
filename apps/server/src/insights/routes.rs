use axum::Json;
use axum::Router;
use axum::body::Body;
use axum::extract::{Path, Query, Request, State};
use axum::http::header::{self, HeaderMap, HeaderValue};
use axum::http::{Method, Response, StatusCode, Uri};
use axum::response::IntoResponse;
use owlee_insights::{
    Bounds, EventPayload, Incoming, LINK_SECTIONS, SITE_SECTIONS, clean_color, clean_destination,
    clean_host, clean_link_slug, clean_name, clean_public_slug, clean_vitals, clip, flatten,
    now_secs, parse_page, parse_user_agent, percentile, referrer_domain, same_site, sections_json,
    session_id, slugify,
};
use owlee_platform::{Database, EnvironmentMode, Id, generate_token};
use serde::Deserialize;
use serde_json::{Value, json};
use sqlx::Row;

use super::geo;
use super::record;
use crate::browser::{is_bot, origin_allowed, request_host};
use crate::error::AppError;
use crate::headers::header_str;
use crate::intake::{BodyRefusal, DropReason, read_body};
use crate::peer::Client;
use crate::quota;
use crate::state::AppState;
use crate::workspaces::{Member, ProjectFilter, Projects};

const SCRIPT: &str = include_str!("tracker.js");

pub fn api_routes() -> Router<AppState> {
    Router::new()
        .route("/sites", axum::routing::get(list_sites).post(create_site))
        .route(
            "/sites/{id}",
            axum::routing::get(get_site)
                .put(update_site)
                .delete(delete_site),
        )
        .route("/sites/{id}/analytics", axum::routing::delete(reset_site))
        .route("/sites/{id}/quota", axum::routing::put(set_site_quota))
        .route("/sites/{id}/origin", axum::routing::put(set_site_origin))
        .route("/sites/{id}/public", axum::routing::put(update_site_public))
        .route("/sites/{id}/overview", axum::routing::get(site_overview))
        .route(
            "/sites/{id}/breakdown/{dimension}",
            axum::routing::get(site_breakdown),
        )
        .route("/sites/{id}/realtime", axum::routing::get(site_realtime))
        .route("/sites/{id}/vitals", axum::routing::get(site_vitals))
        .route("/sites/{id}/events", axum::routing::get(site_events))
        .route(
            "/sites/{id}/events/{name}/properties",
            axum::routing::get(event_properties),
        )
        .route("/sites/{id}/visitors", axum::routing::get(site_visitors))
        .route(
            "/sites/{id}/visitors/{visitor_id}",
            axum::routing::get(visitor_detail),
        )
        .route(
            "/link-hosts",
            axum::routing::get(list_link_hosts).post(create_link_host),
        )
        .route(
            "/link-hosts/{id}",
            axum::routing::put(update_link_host).delete(delete_link_host),
        )
        .route("/links", axum::routing::get(list_links).post(create_link))
        .route(
            "/links/{id}",
            axum::routing::get(get_link)
                .put(update_link)
                .delete(delete_link),
        )
        .route("/links/{id}/public", axum::routing::put(update_link_public))
        .route("/links/{id}/overview", axum::routing::get(link_overview))
        .route(
            "/links/{id}/breakdown/{dimension}",
            axum::routing::get(link_breakdown),
        )
}

/// Verified domains, which gate ingest for the whole workspace.
pub fn domain_routes() -> Router<AppState> {
    Router::new()
        .route(
            "/domains",
            axum::routing::get(list_domains).post(create_domain),
        )
        .route("/domains/{id}", axum::routing::delete(delete_domain))
        .route("/domains/{id}/verify", axum::routing::post(verify_domain))
}

/// Shared stats pages. No auth.
pub fn public_api_routes() -> Router<AppState> {
    Router::new()
        .route(
            "/public/sites/{slug}/overview",
            axum::routing::get(public_site_overview),
        )
        .route(
            "/public/sites/{slug}/{dimension}",
            axum::routing::get(public_site_dimension),
        )
        .route(
            "/public/links/{slug}/overview",
            axum::routing::get(public_link_overview),
        )
        .route(
            "/public/links/{slug}/{dimension}",
            axum::routing::get(public_link_dimension),
        )
}

/// The tracker posts here from the tracked site's origin, and PostHog SDKs
/// post under `/posthog`.
pub fn ingest_routes() -> Router<AppState> {
    Router::new()
        .route("/receive", axum::routing::post(receive).options(preflight))
        .nest("/posthog", super::posthog::routes())
}

pub fn public_routes() -> Router<AppState> {
    Router::new()
        .route("/data.js", axum::routing::get(script).options(preflight))
        .route(
            "/go/{*slug}",
            axum::routing::get(short_link).head(short_link),
        )
}

pub async fn fallback(
    State(state): State<AppState>,
    method: Method,
    uri: Uri,
    headers: HeaderMap,
    client: Client,
) -> Response<Body> {
    if matches!(method, Method::GET | Method::HEAD)
        && let Some(response) = host_redirect(&state, &method, &uri, &headers, &client).await
    {
        return response;
    }
    crate::static_assets::spa(State(state), method, uri).await
}

pub(super) async fn preflight() -> Response<Body> {
    with_cors(StatusCode::NO_CONTENT.into_response())
}

async fn script() -> Response<Body> {
    let mut response = (StatusCode::OK, SCRIPT).into_response();
    response.headers_mut().insert(
        header::CONTENT_TYPE,
        HeaderValue::from_static("application/javascript; charset=utf-8"),
    );
    response.headers_mut().insert(
        header::CACHE_CONTROL,
        HeaderValue::from_static("public, max-age=3600"),
    );
    with_cors(response)
}

async fn receive(State(state): State<AppState>, request: Request) -> Response<Body> {
    let headers = request.headers().clone();
    let client = Client::of(&state.config, &headers, request.extensions());
    let bytes = match read_body(
        &headers,
        request.into_body(),
        state.config.ingest.analytics_max_body_bytes,
    )
    .await
    {
        Ok(bytes) => bytes,
        Err(BodyRefusal::TooLarge) => return with_cors(payload_too_large()),
        Err(BodyRefusal::Unreadable(_)) => return with_cors(invalid_body()),
    };
    let Ok(payload) = serde_json::from_slice::<EventPayload>(&bytes) else {
        return with_cors(invalid_body());
    };
    let ip_limit = state
        .analytics_ip_limit
        .check(&format!("analytics-ip:{}", client.limit_key));
    if !ip_limit.allowed {
        return with_cors(AppError::limited(ip_limit.retry_after_secs).into_response());
    }
    match accept_event(&state, &headers, &client, payload).await {
        Ok(status) => with_cors(status.into_response()),
        Err(error) => with_cors(error.into_response()),
    }
}

pub(super) fn invalid_body() -> Response<Body> {
    AppError::field("body", "Event JSON is invalid.").into_response()
}

pub(super) fn payload_too_large() -> Response<Body> {
    let problem = json!({
        "type": "https://owlee.io/problems/payload-too-large",
        "title": "Payload too large",
        "status": 413,
        "code": "payload_too_large",
        "detail": "Event is larger than the configured limit."
    });
    (StatusCode::PAYLOAD_TOO_LARGE, Json(problem)).into_response()
}

async fn accept_event(
    state: &AppState,
    headers: &HeaderMap,
    client: &Client,
    payload: EventPayload,
) -> Result<StatusCode, AppError> {
    if payload.kind.is_empty()
        || payload.kind.len() > 64
        || !payload
            .kind
            .chars()
            .all(|character| character.is_ascii_alphanumeric() || matches!(character, '_' | '-'))
    {
        return Err(AppError::field("type", "Invalid event type."));
    }
    let Some(site) = IntakeSite::find(state, &payload.site).await? else {
        return Err(AppError::field("site", "Unknown site."));
    };
    site.admit(state, headers).await?;
    site.store(state, headers, client, payload, Platform::default())
        .await?;
    Ok(StatusCode::ACCEPTED)
}

/// The OS and device type that a native or server SDK reports. They replace
/// the ones from the user agent, which does not describe the device.
#[derive(Debug, Default, PartialEq)]
pub(super) struct Platform {
    pub os: Option<String>,
    pub device: Option<String>,
}

/// The site that an event names with its public id.
pub(super) struct IntakeSite {
    pub id: String,
    domain: String,
    daily_quota: Option<i64>,
    workspace_id: String,
    accept_without_origin: bool,
}

impl IntakeSite {
    pub(super) async fn find(state: &AppState, public_id: &str) -> Result<Option<Self>, AppError> {
        let row = sqlx::query(
            "SELECT s.id, s.domain, s.daily_quota, s.accept_without_origin, p.workspace_id \
             FROM insight_sites s JOIN projects p ON p.id = s.project_id WHERE s.public_id = $1",
        )
        .bind(public_id)
        .fetch_optional(state.db.pool())
        .await?;
        let Some(row) = row else {
            return Ok(None);
        };
        Ok(Some(Self {
            id: row.try_get("id")?,
            domain: row.try_get("domain")?,
            daily_quota: row.try_get("daily_quota")?,
            workspace_id: row.try_get("workspace_id")?,
            accept_without_origin: row.try_get::<i64, _>("accept_without_origin")? != 0,
        }))
    }

    /// Checks the origin and the domain verification, once for each request.
    /// A request without `Origin` and `Referer` passes only when the site
    /// accepts events from apps and servers.
    pub(super) async fn admit(
        &self,
        state: &AppState,
        headers: &HeaderMap,
    ) -> Result<(), AppError> {
        let intake = &state.analytics_intake;
        let origin = header_str(headers, header::ORIGIN);
        let referer = header_str(headers, header::REFERER);
        let without_origin = self.accept_without_origin && request_host(origin, referer).is_none();
        if !without_origin {
            let allowed = allowed_hosts(&state.db, &self.id, &self.domain).await?;
            if !origin_allowed(
                origin,
                referer,
                &allowed,
                state.config.ingest.allow_localhost,
            ) {
                intake.dropped(&self.id, DropReason::OriginNotAllowed);
                return Err(AppError::Forbidden("Origin is not allowed for this site."));
            }
        }
        if state.config.environment != EnvironmentMode::Development
            && !crate::verify::covered(&state.db, &self.workspace_id, &self.domain).await?
        {
            intake.dropped(&self.id, DropReason::UnverifiedDomain);
            return Err(AppError::Forbidden(
                "Verify this domain before it can collect analytics.",
            ));
        }
        Ok(())
    }

    /// Stores one event that [`admit`](Self::admit) let in. A bot's event is
    /// accepted and not stored.
    pub(super) async fn store(
        &self,
        state: &AppState,
        headers: &HeaderMap,
        client: &Client,
        payload: EventPayload,
        platform: Platform,
    ) -> Result<(), AppError> {
        let site_id = &self.id;
        let intake = &state.analytics_intake;
        // After the origin and verification checks, so traffic from other web
        // pages cannot use up the site's bucket. A script can still forge Origin.
        let site_limit = state
            .analytics_site_limit
            .check(&format!("analytics-site:{site_id}"));
        if !site_limit.allowed {
            intake.dropped(site_id, DropReason::SourceRateLimit);
            return Err(AppError::limited(site_limit.retry_after_secs));
        }
        let ua = header_str(headers, header::USER_AGENT).unwrap_or("");
        if ua.is_empty() || is_bot(ua) {
            return Ok(());
        }
        let global = quota::analytics_quota(&state.db).await?;
        let daily = quota::effective(global, self.daily_quota);
        if !quota::reserve(state.db.pool(), quota::ANALYTICS, site_id, daily).await? {
            intake.dropped(site_id, DropReason::DailyQuota);
            return Err(AppError::limited(quota::secs_until_utc_midnight()));
        }
        let page = payload.url.as_deref().and_then(parse_page);
        let referrer = payload
            .referrer
            .as_deref()
            .and_then(referrer_domain)
            .filter(|host| !same_site(host, &self.domain));
        let performance = payload.kind == "performance";
        let vitals = payload
            .vitals
            .filter(|_| performance)
            .map(clean_vitals)
            .unwrap_or_default();
        let data = if performance {
            Vec::new()
        } else {
            payload.data.as_ref().map(flatten).unwrap_or_default()
        };
        let metadata = payload
            .data
            .as_ref()
            .filter(|_| !performance)
            .map(Value::to_string)
            .filter(|value| value.len() <= 4096);
        let now = now_secs();
        let salt = state.insights_salt.for_time(&state.db, now).await?;
        let place = geo::locate(
            state.geo.as_deref(),
            headers,
            client.hops,
            &client.ip,
            state.config.ingest.analytics_geo,
        );
        let (browser, os, device) = parse_user_agent(ua);
        record::record(
            &state.db,
            Incoming {
                site_id: Some(site_id.clone()),
                timestamp: now,
                event_type: payload.kind,
                session_id: Some(session_id(&salt, site_id, &client.ip, ua, now)),
                pathname: page.as_ref().map(|page| scrub_path(&page.path)),
                url_query: page
                    .as_ref()
                    .and_then(|page| page.query.as_deref())
                    .map(owlee_errors::scrub_query),
                title: payload
                    .title
                    .map(|title| clip(title.trim(), 500))
                    .filter(|title| !title.is_empty()),
                hostname: payload
                    .hostname
                    .map(|host| clip(&host.to_lowercase(), 100))
                    .filter(|host| !host.is_empty()),
                utm: page.map(|page| page.utm).unwrap_or_default(),
                referrer_domain: referrer,
                country: place.country,
                region: place.region,
                city: place.city,
                browser,
                os: platform.os.or(os),
                device: platform.device.or(device),
                screen: payload
                    .screen
                    .map(|value| clip(&value, 11))
                    .filter(|value| !value.is_empty()),
                language: payload
                    .language
                    .map(|value| clip(&value, 35))
                    .filter(|value| !value.is_empty()),
                metadata,
                vitals,
                data,
                ..Incoming::default()
            },
        )
        .await
        .inspect_err(|_| intake.dropped(site_id, DropReason::StorageFailed))?;
        intake.stored(site_id);
        Ok(())
    }
}

async fn short_link(
    State(state): State<AppState>,
    method: Method,
    Path(slug): Path<String>,
    headers: HeaderMap,
    client: Client,
) -> Response<Body> {
    resolve_slug(
        &state,
        method,
        &headers,
        &client,
        None,
        slug.trim_matches('/'),
    )
    .await
}

async fn host_redirect(
    state: &AppState,
    method: &Method,
    uri: &Uri,
    headers: &HeaderMap,
    client: &Client,
) -> Option<Response<Body>> {
    let host = header_str(headers, header::HOST).and_then(|value| clean_host(value).ok())?;
    let app = origin_host(&state.config.public_origin);
    if app.as_deref() == Some(host.as_str()) {
        return None;
    }
    let workspace_id: String = sqlx::query_scalar(
        "SELECT workspace_id FROM insight_link_hosts WHERE hostname = $1 AND enabled = 1",
    )
    .bind(&host)
    .fetch_optional(state.db.pool())
    .await
    .ok()
    .flatten()?;
    // Development serves an unverified hostname, the same rule as for sites.
    if state.config.environment != EnvironmentMode::Development
        && !crate::verify::covered(&state.db, &workspace_id, &host)
            .await
            .ok()?
    {
        return None;
    }
    let slug = uri.path().trim_matches('/');
    Some(resolve_slug(state, method.clone(), headers, client, Some(&host), slug).await)
}

async fn resolve_slug(
    state: &AppState,
    method: Method,
    headers: &HeaderMap,
    client: &Client,
    host: Option<&str>,
    slug: &str,
) -> Response<Body> {
    let rows = if let Some(host) = host {
        sqlx::query(
            "SELECT l.id, l.destination, l.redirect_type FROM insight_links l \
             JOIN insight_link_hosts d ON d.id = l.host_id \
             WHERE d.hostname = $1 AND l.slug = $2 AND d.enabled = 1 AND l.enabled = 1",
        )
        .bind(host)
        .bind(slug)
        .fetch_all(state.db.pool())
        .await
    } else {
        sqlx::query(
            "SELECT l.id, l.destination, l.redirect_type FROM insight_links l \
             JOIN insight_link_hosts d ON d.id = l.host_id \
             WHERE l.slug = $1 AND d.enabled = 1 AND l.enabled = 1",
        )
        .bind(slug)
        .fetch_all(state.db.pool())
        .await
    };
    let rows = match rows {
        Ok(rows) => rows,
        Err(error) => {
            tracing::error!(%error, "link lookup failed");
            return StatusCode::SERVICE_UNAVAILABLE.into_response();
        }
    };
    if rows.len() != 1 {
        return StatusCode::NOT_FOUND.into_response();
    }
    let row = &rows[0];
    let id: String = row.try_get("id").unwrap_or_default();
    let destination: String = row.try_get("destination").unwrap_or_default();
    let kind: String = row.try_get("redirect_type").unwrap_or_default();
    let ua = header_str(headers, header::USER_AGENT).unwrap_or("");
    if method != Method::HEAD
        && !ua.is_empty()
        && !is_bot(ua)
        && state
            .insights_limits
            .link_clicks
            .check(&format!("link-click:{}", client.limit_key))
            .allowed
    {
        let ip = client.ip.clone();
        let (browser, os, device) = parse_user_agent(ua);
        let now = now_secs();
        let place = geo::locate(
            state.geo.as_deref(),
            headers,
            client.hops,
            &ip,
            state.config.ingest.analytics_geo,
        );
        let recorded = async {
            let salt = state.insights_salt.for_time(&state.db, now).await?;
            let click = Incoming {
                link_id: Some(id.clone()),
                timestamp: now,
                event_type: "click".into(),
                session_id: Some(session_id(&salt, &id, &ip, ua, now)),
                referrer_domain: header_str(headers, header::REFERER).and_then(referrer_domain),
                country: place.country,
                region: place.region,
                city: place.city,
                browser,
                os,
                device,
                ..Incoming::default()
            };
            record::record(&state.db, click).await
        };
        if let Err(error) = recorded.await {
            tracing::warn!(%error, "click was not recorded");
        }
    }
    redirect_to(&destination, kind == "permanent")
}

fn redirect_to(destination: &str, permanent: bool) -> Response<Body> {
    let Ok(location) = HeaderValue::from_str(destination) else {
        return StatusCode::INTERNAL_SERVER_ERROR.into_response();
    };
    let status = if permanent {
        StatusCode::PERMANENT_REDIRECT
    } else {
        StatusCode::TEMPORARY_REDIRECT
    };
    (
        status,
        [
            (header::LOCATION, location),
            (header::CACHE_CONTROL, HeaderValue::from_static("no-store")),
        ],
    )
        .into_response()
}

#[derive(Deserialize)]
struct SiteBody {
    name: String,
    domain: String,
    color: Option<String>,
}

/// Create bodies add the immutable owning project to the update body.
#[derive(Deserialize)]
struct Create<T> {
    project_id: String,
    #[serde(flatten)]
    body: T,
}

#[derive(Deserialize)]
struct DomainBody {
    domain: String,
}

#[derive(Deserialize)]
struct LinkHostBody {
    hostname: String,
    note: Option<String>,
    enabled: Option<bool>,
    site_id: Option<String>,
}

#[derive(Deserialize)]
struct LinkBody {
    host_id: String,
    slug: String,
    destination: String,
    redirect_type: Option<String>,
    enabled: Option<bool>,
}

#[derive(Deserialize)]
struct PublicBody {
    enabled: bool,
    slug: String,
    threshold: i64,
    sections: Vec<String>,
}

#[derive(Deserialize)]
struct RangeQuery {
    from: Option<i64>,
    to: Option<i64>,
}

async fn list_sites(
    State(state): State<AppState>,
    member: Member,
    Query(filter): Query<ProjectFilter>,
) -> Result<Json<Value>, AppError> {
    let projects = filter.resolve(&state.db, &member).await?;
    let sql = format!(
        "SELECT {SITE_COLUMNS} FROM insight_sites s JOIN projects p ON p.id = s.project_id \
         WHERE p.workspace_id = $2{} ORDER BY s.created_at",
        projects.sql("s.project_id", 3),
    );
    let query = sqlx::query(&sql)
        .bind(now_secs() - 86_400)
        .bind(member.workspace_id.to_string());
    let rows = projects.bind(query).fetch_all(state.db.pool()).await?;
    let mut sites = Vec::with_capacity(rows.len());
    for row in &rows {
        sites.push(site_json(&state, row).await?);
    }
    Ok(Json(Value::Array(sites)))
}

async fn create_site(
    State(state): State<AppState>,
    member: Member,
    Json(Create { project_id, body }): Json<Create<SiteBody>>,
) -> Result<(StatusCode, Json<Value>), AppError> {
    member.require_editor()?;
    let project_id = owning_project(&state.db, &member, &project_id).await?;
    let id = Id::new().to_string();
    let public_id = public_token();
    let name = field("name", clean_name(&body.name))?;
    let domain = field("domain", clean_host(&body.domain))?;
    let color = match body.color {
        Some(color) => field("color", clean_color(&color))?,
        None => "#4f46e5".to_owned(),
    };
    let slug = format!("{}-{}", slugify(&name), &id[id.len().saturating_sub(6)..]);
    let slug = field("name", clean_public_slug(&slug))
        .unwrap_or_else(|_| format!("site-{}", &id[id.len().saturating_sub(6)..]));
    sqlx::query(
        "INSERT INTO insight_sites (id, project_id, public_id, name, domain, color, public_slug, public_sections, created_at) \
         VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)",
    )
    .bind(&id)
    .bind(project_id.to_string())
    .bind(&public_id)
    .bind(&name)
    .bind(&domain)
    .bind(&color)
    .bind(&slug)
    .bind(sections_json(SITE_SECTIONS))
    .bind(now_secs())
    .execute(state.db.pool())
    .await
    .map_err(map_db)?;
    crate::verify::ensure_domain(&state.db, &member.workspace_id.to_string(), &domain).await?;
    Ok((
        StatusCode::CREATED,
        Json(fetch_site(&state, member.workspace_id, &id).await?),
    ))
}

async fn get_site(
    State(state): State<AppState>,
    member: Member,
    Path(id): Path<String>,
) -> Result<Json<Value>, AppError> {
    require_site(&state.db, &member, &id).await?;
    Ok(Json(fetch_site(&state, member.workspace_id, &id).await?))
}

async fn update_site(
    State(state): State<AppState>,
    member: Member,
    Path(id): Path<String>,
    Json(body): Json<SiteBody>,
) -> Result<Json<Value>, AppError> {
    member.require_editor()?;
    require_site(&state.db, &member, &id).await?;
    let name = field("name", clean_name(&body.name))?;
    let domain = field("domain", clean_host(&body.domain))?;
    let color = match body.color {
        Some(color) => field("color", clean_color(&color))?,
        None => "#4f46e5".to_owned(),
    };
    let changed =
        sqlx::query("UPDATE insight_sites SET name = $1, domain = $2, color = $3 WHERE id = $4")
            .bind(name)
            .bind(&domain)
            .bind(color)
            .bind(&id)
            .execute(state.db.pool())
            .await
            .map_err(map_db)?
            .rows_affected();
    if changed == 0 {
        return Err(AppError::NotFound);
    }
    crate::verify::ensure_domain(&state.db, &member.workspace_id.to_string(), &domain).await?;
    Ok(Json(fetch_site(&state, member.workspace_id, &id).await?))
}

async fn delete_site(
    State(state): State<AppState>,
    member: Member,
    Path(id): Path<String>,
) -> Result<StatusCode, AppError> {
    member.require_editor()?;
    require_site(&state.db, &member, &id).await?;
    let changed = sqlx::query("DELETE FROM insight_sites WHERE id = $1")
        .bind(id)
        .execute(state.db.pool())
        .await?
        .rows_affected();
    if changed == 0 {
        return Err(AppError::NotFound);
    }
    Ok(StatusCode::NO_CONTENT)
}

async fn reset_site(
    State(state): State<AppState>,
    member: Member,
    Path(id): Path<String>,
) -> Result<StatusCode, AppError> {
    member.require_editor()?;
    require_site(&state.db, &member, &id).await?;
    for sql in [
        "DELETE FROM insight_events WHERE site_id = $1",
        "DELETE FROM insight_visits WHERE site_id = $1",
        "DELETE FROM insight_daily WHERE site_id = $1",
        "DELETE FROM insight_dimension_daily WHERE site_id = $1",
        "DELETE FROM insight_site_sessions WHERE site_id = $1",
    ] {
        sqlx::query(sql).bind(&id).execute(state.db.pool()).await?;
    }
    Ok(StatusCode::NO_CONTENT)
}

async fn update_site_public(
    State(state): State<AppState>,
    member: Member,
    Path(id): Path<String>,
    Json(body): Json<PublicBody>,
) -> Result<Json<Value>, AppError> {
    member.require_editor()?;
    require_site(&state.db, &member, &id).await?;
    save_public(
        &state.db,
        "UPDATE insight_sites SET public_enabled = $1, public_slug = $2, public_threshold = $3, public_sections = $4 WHERE id = $5",
        &id,
        &body,
        SITE_SECTIONS,
    )
    .await?;
    Ok(Json(fetch_site(&state, member.workspace_id, &id).await?))
}

async fn site_overview(
    State(state): State<AppState>,
    member: Member,
    Path(id): Path<String>,
    Query(range): Query<RangeQuery>,
) -> Result<Json<Value>, AppError> {
    require_site(&state.db, &member, &id).await?;
    Ok(Json(site_totals(&state.db, &id, range).await?))
}

async fn site_breakdown(
    State(state): State<AppState>,
    member: Member,
    Path((id, dimension)): Path<(String, String)>,
    Query(range): Query<RangeQuery>,
) -> Result<Json<Value>, AppError> {
    require_site(&state.db, &member, &id).await?;
    Ok(Json(
        json!({ "rows": breakdown(&state.db, "site_id", &id, &dimension, range, "pageview").await? }),
    ))
}

async fn site_realtime(
    State(state): State<AppState>,
    member: Member,
    Path(id): Path<String>,
) -> Result<Json<Value>, AppError> {
    require_site(&state.db, &member, &id).await?;
    let now = now_secs();
    let current: i64 = scalar(
        &state.db,
        "SELECT CAST(COUNT(DISTINCT session_id) AS BIGINT) AS n FROM insight_events \
         WHERE site_id = $1 AND timestamp >= $2 AND event_type <> 'performance'",
        &id,
        now - 5 * 60,
        0,
    )
    .await?;
    let series_rows = sqlx::query(
        "SELECT (timestamp - timestamp % 60) AS minute, CAST(COUNT(*) AS BIGINT) AS views \
         FROM insight_events WHERE site_id = $1 AND event_type = 'pageview' AND timestamp >= $2 \
         GROUP BY minute ORDER BY minute",
    )
    .bind(&id)
    .bind(now - 30 * 60)
    .fetch_all(state.db.pool())
    .await?;
    let activity = sqlx::query(
        "SELECT timestamp, event_type, pathname, country, browser, device FROM insight_events \
         WHERE site_id = $1 AND event_type <> 'performance' ORDER BY timestamp DESC LIMIT 20",
    )
    .bind(&id)
    .fetch_all(state.db.pool())
    .await?;
    let mut activity_json = Vec::new();
    for row in &activity {
        activity_json.push(json!({
            "timestamp": row.try_get::<i64, _>("timestamp")?,
            "type": row.try_get::<String, _>("event_type")?,
            "path": row.try_get::<Option<String>, _>("pathname")?,
            "country": row.try_get::<Option<String>, _>("country")?,
            "browser": row.try_get::<Option<String>, _>("browser")?,
            "device": row.try_get::<Option<String>, _>("device")?,
        }));
    }
    let mut series = Vec::new();
    for row in &series_rows {
        series.push(json!({
            "minute": row.try_get::<i64, _>("minute")?,
            "views": row.try_get::<i64, _>("views")?,
        }));
    }
    Ok(Json(json!({
        "current_visitors": current,
        "series": series,
        "activity": activity_json,
    })))
}

async fn site_vitals(
    State(state): State<AppState>,
    member: Member,
    Path(id): Path<String>,
    Query(range): Query<RangeQuery>,
) -> Result<Json<Value>, AppError> {
    require_site(&state.db, &member, &id).await?;
    let bounds = Bounds::resolve(range.from, range.to, now_secs());
    let rows = sqlx::query(
        "SELECT device, lcp, inp, cls, fcp, ttfb FROM insight_events \
         WHERE site_id = $1 AND event_type = 'performance' AND timestamp >= $2 AND timestamp <= $3 \
         ORDER BY timestamp DESC LIMIT 5000",
    )
    .bind(&id)
    .bind(bounds.from)
    .bind(bounds.to)
    .fetch_all(state.db.pool())
    .await?;
    let mut buckets: std::collections::BTreeMap<(String, String), Vec<f64>> =
        std::collections::BTreeMap::new();
    for row in &rows {
        let device: String = row
            .try_get::<Option<String>, _>("device")?
            .unwrap_or_else(|| "Desktop".into());
        for metric in ["lcp", "inp", "cls", "fcp", "ttfb"] {
            let value: Option<f64> = row.try_get(metric)?;
            if let Some(value) = value {
                buckets
                    .entry((metric.to_owned(), device.clone()))
                    .or_default()
                    .push(value);
            }
        }
    }
    let mut output = Vec::new();
    for ((metric, device), mut values) in buckets {
        values.sort_by(|left, right| left.total_cmp(right));
        output.push(json!({
            "metric": metric,
            "device": device,
            "p75": percentile(&values, 0.75),
            "samples": values.len() as i64,
        }));
    }
    Ok(Json(json!({ "rows": output })))
}

async fn site_events(
    State(state): State<AppState>,
    member: Member,
    Path(id): Path<String>,
    Query(range): Query<RangeQuery>,
) -> Result<Json<Value>, AppError> {
    require_site(&state.db, &member, &id).await?;
    let bounds = Bounds::resolve(range.from, range.to, now_secs());
    let rows = sqlx::query(
        "SELECT event_type AS name, CAST(COUNT(*) AS BIGINT) AS count, \
         CAST(COUNT(DISTINCT session_id) AS BIGINT) AS visitors, CAST(MAX(timestamp) AS BIGINT) AS last_seen \
         FROM insight_events WHERE site_id = $1 AND timestamp >= $2 AND timestamp <= $3 \
         AND event_type NOT IN ('pageview', 'performance') \
         GROUP BY event_type ORDER BY count DESC LIMIT 50",
    )
    .bind(&id)
    .bind(bounds.from)
    .bind(bounds.to)
    .fetch_all(state.db.pool())
    .await?;
    let mut output = Vec::new();
    let mut total = 0;
    for row in &rows {
        let count: i64 = row.try_get("count")?;
        total += count;
        output.push(json!({
            "name": row.try_get::<String, _>("name")?,
            "count": count,
            "visitors": row.try_get::<i64, _>("visitors")?,
            "last_seen": row.try_get::<i64, _>("last_seen")?,
        }));
    }
    Ok(Json(json!({ "total": total, "rows": output })))
}

async fn event_properties(
    State(state): State<AppState>,
    member: Member,
    Path((id, name)): Path<(String, String)>,
    Query(range): Query<RangeQuery>,
) -> Result<Json<Value>, AppError> {
    require_site(&state.db, &member, &id).await?;
    let bounds = Bounds::resolve(range.from, range.to, now_secs());
    let rows = sqlx::query(
        "SELECT key, string_value, CAST(COUNT(*) AS BIGINT) AS count FROM insight_event_data \
         WHERE site_id = $1 AND event_name = $2 AND timestamp >= $3 AND timestamp <= $4 \
         GROUP BY key, string_value ORDER BY count DESC LIMIT 200",
    )
    .bind(&id)
    .bind(&name)
    .bind(bounds.from)
    .bind(bounds.to)
    .fetch_all(state.db.pool())
    .await?;
    let mut grouped: std::collections::BTreeMap<String, Vec<Value>> =
        std::collections::BTreeMap::new();
    for row in &rows {
        grouped
            .entry(row.try_get::<String, _>("key")?)
            .or_default()
            .push(json!({
                "label": row.try_get::<String, _>("string_value")?,
                "count": row.try_get::<i64, _>("count")?,
            }));
    }
    let rows = grouped
        .into_iter()
        .map(|(key, values)| json!({ "key": key, "values": values }))
        .collect::<Vec<_>>();
    Ok(Json(json!({ "rows": rows })))
}

async fn site_visitors(
    State(state): State<AppState>,
    member: Member,
    Path(id): Path<String>,
    Query(range): Query<RangeQuery>,
) -> Result<Json<Value>, AppError> {
    require_site(&state.db, &member, &id).await?;
    let bounds = Bounds::resolve(range.from, range.to, now_secs());
    let rows = sqlx::query(
        "SELECT session_id AS id, CAST(MIN(timestamp) AS BIGINT) AS first_seen, CAST(MAX(timestamp) AS BIGINT) AS last_seen, \
         CAST(SUM(CASE WHEN event_type = 'pageview' THEN 1 ELSE 0 END) AS BIGINT) AS views, \
         CAST(SUM(CASE WHEN event_type NOT IN ('pageview', 'performance') THEN 1 ELSE 0 END) AS BIGINT) AS events \
         FROM insight_events WHERE site_id = $1 AND session_id IS NOT NULL AND timestamp >= $2 AND timestamp <= $3 \
         GROUP BY session_id ORDER BY last_seen DESC LIMIT 100",
    )
    .bind(&id)
    .bind(bounds.from)
    .bind(bounds.to)
    .fetch_all(state.db.pool())
    .await?;
    let mut output = Vec::new();
    for row in &rows {
        output.push(json!({
            "id": row.try_get::<String, _>("id")?,
            "first_seen": row.try_get::<i64, _>("first_seen")?,
            "last_seen": row.try_get::<i64, _>("last_seen")?,
            "views": row.try_get::<i64, _>("views")?,
            "events": row.try_get::<i64, _>("events")?,
        }));
    }
    Ok(Json(json!({ "rows": output })))
}

async fn visitor_detail(
    State(state): State<AppState>,
    member: Member,
    Path((id, visitor_id)): Path<(String, String)>,
) -> Result<Json<Value>, AppError> {
    require_site(&state.db, &member, &id).await?;
    let rows = sqlx::query(
        "SELECT timestamp, event_type, pathname, title, metadata, country, region, city, browser, os, device, screen, language \
         FROM insight_events WHERE site_id = $1 AND session_id = $2 ORDER BY timestamp",
    )
    .bind(&id)
    .bind(&visitor_id)
    .fetch_all(state.db.pool())
    .await?;
    if rows.is_empty() {
        return Err(AppError::NotFound);
    }
    let mut activity = Vec::new();
    for row in &rows {
        activity.push(json!({
            "timestamp": row.try_get::<i64, _>("timestamp")?,
            "type": row.try_get::<String, _>("event_type")?,
            "path": row.try_get::<Option<String>, _>("pathname")?,
            "title": row.try_get::<Option<String>, _>("title")?,
            "metadata": row.try_get::<Option<String>, _>("metadata")?,
        }));
    }
    let first = &rows[0];
    let last = rows.last().unwrap_or(first);
    Ok(Json(json!({
        "visitor": {
            "id": visitor_id,
            "first_seen": first.try_get::<i64, _>("timestamp")?,
            "last_seen": last.try_get::<i64, _>("timestamp")?,
            "views": rows.iter().filter(|row| row.try_get::<String, _>("event_type").ok().as_deref() == Some("pageview")).count(),
            "country": last.try_get::<Option<String>, _>("country")?,
            "region": last.try_get::<Option<String>, _>("region")?,
            "city": last.try_get::<Option<String>, _>("city")?,
            "browser": last.try_get::<Option<String>, _>("browser")?,
            "os": last.try_get::<Option<String>, _>("os")?,
            "device": last.try_get::<Option<String>, _>("device")?,
            "screen": last.try_get::<Option<String>, _>("screen")?,
            "language": last.try_get::<Option<String>, _>("language")?,
        },
        "activity": activity,
    })))
}

async fn list_domains(
    State(state): State<AppState>,
    member: Member,
) -> Result<Json<Value>, AppError> {
    member.require_unlimited()?;
    Ok(Json(Value::Array(
        domains_json(&state.db, member.workspace_id, None).await?,
    )))
}

async fn create_domain(
    State(state): State<AppState>,
    member: Member,
    Json(body): Json<DomainBody>,
) -> Result<(StatusCode, Json<Value>), AppError> {
    member.require_editor()?;
    member.require_unlimited()?;
    let domain = field("domain", clean_host(&body.domain))?;
    let id = Id::new().to_string();
    sqlx::query(
        "INSERT INTO domains (id, workspace_id, domain, verify_token, created_at) \
         VALUES ($1, $2, $3, $4, $5)",
    )
    .bind(&id)
    .bind(member.workspace_id.to_string())
    .bind(&domain)
    .bind(generate_token())
    .bind(now_secs())
    .execute(state.db.pool())
    .await
    .map_err(map_db)?;
    Ok((
        StatusCode::CREATED,
        Json(fetch_domain(&state.db, member.workspace_id, &id).await?),
    ))
}

async fn verify_domain(
    State(state): State<AppState>,
    member: Member,
    Path(id): Path<String>,
) -> Result<Json<Value>, AppError> {
    member.require_editor()?;
    member.require_unlimited()?;
    require_domain(&state.db, member.workspace_id, &id).await?;
    if crate::verify::verify(&state, &id).await? {
        Ok(Json(
            fetch_domain(&state.db, member.workspace_id, &id).await?,
        ))
    } else {
        Err(AppError::BadRequest(
            "The TXT record does not match this domain yet.".into(),
        ))
    }
}

async fn delete_domain(
    State(state): State<AppState>,
    member: Member,
    Path(id): Path<String>,
) -> Result<StatusCode, AppError> {
    member.require_editor()?;
    member.require_unlimited()?;
    let changed = sqlx::query("DELETE FROM domains WHERE id = $1 AND workspace_id = $2")
        .bind(id)
        .bind(member.workspace_id.to_string())
        .execute(state.db.pool())
        .await?
        .rows_affected();
    if changed == 0 {
        return Err(AppError::NotFound);
    }
    Ok(StatusCode::NO_CONTENT)
}

async fn fetch_domain(db: &Database, workspace_id: Id, id: &str) -> Result<Value, AppError> {
    domains_json(db, workspace_id, Some(id))
        .await?
        .pop()
        .ok_or(AppError::NotFound)
}

/// The workspace's domains, or the one with `id`, each with the sites and
/// link hosts it covers.
async fn domains_json(
    db: &Database,
    workspace_id: Id,
    id: Option<&str>,
) -> Result<Vec<Value>, AppError> {
    let workspace_id = workspace_id.to_string();
    let sql = format!(
        "SELECT id, domain, verify_token, verified, verified_at, created_at FROM domains \
         WHERE workspace_id = $1{} ORDER BY domain",
        if id.is_some() { " AND id = $2" } else { "" },
    );
    let mut query = sqlx::query(&sql).bind(&workspace_id);
    if let Some(id) = id {
        query = query.bind(id);
    }
    let rows = query.fetch_all(db.pool()).await?;
    let sites = sqlx::query(
        "SELECT s.id, s.name, s.domain FROM insight_sites s JOIN projects p ON p.id = s.project_id \
         WHERE p.workspace_id = $1 ORDER BY s.name",
    )
    .bind(&workspace_id)
    .fetch_all(db.pool())
    .await?;
    let hosts = sqlx::query(
        "SELECT id, hostname FROM insight_link_hosts WHERE workspace_id = $1 ORDER BY hostname",
    )
    .bind(&workspace_id)
    .fetch_all(db.pool())
    .await?;
    let mut output = Vec::with_capacity(rows.len());
    for row in &rows {
        let domain: String = row.try_get("domain")?;
        let token: String = row.try_get("verify_token")?;
        let mut covered_sites = Vec::new();
        for site in &sites {
            let host: String = site.try_get("domain")?;
            if crate::verify::covers(&domain, &host) {
                covered_sites.push(json!({
                    "id": site.try_get::<String, _>("id")?,
                    "name": site.try_get::<String, _>("name")?,
                    "domain": host,
                }));
            }
        }
        let mut covered_hosts = Vec::new();
        for link_host in &hosts {
            let hostname: String = link_host.try_get("hostname")?;
            if crate::verify::covers(&domain, &hostname) {
                covered_hosts.push(json!({
                    "id": link_host.try_get::<String, _>("id")?,
                    "hostname": hostname,
                }));
            }
        }
        output.push(json!({
            "id": row.try_get::<String, _>("id")?,
            "verified": row.try_get::<i64, _>("verified")? != 0,
            "verified_at": row.try_get::<Option<i64>, _>("verified_at")?,
            "verify_name": crate::verify::record_name(&domain),
            "verify_value": crate::verify::record_value(&token),
            "created_at": row.try_get::<i64, _>("created_at")?,
            "domain": domain,
            "sites": covered_sites,
            "link_hosts": covered_hosts,
        }));
    }
    Ok(output)
}

async fn list_link_hosts(
    State(state): State<AppState>,
    member: Member,
) -> Result<Json<Value>, AppError> {
    // A token with a limit sees the hosts of the sites it sees, and no host
    // without a site.
    let projects = ProjectFilter::default().resolve(&state.db, &member).await?;
    let visible = match projects {
        Projects::All => String::new(),
        Projects::Only(_) => format!(
            " AND site_id IN (SELECT id FROM insight_sites WHERE 1 = 1{})",
            projects.sql("project_id", 2)
        ),
    };
    let sql = format!(
        "SELECT {LINK_HOST_COLUMNS} FROM insight_link_hosts WHERE workspace_id = $1{visible} ORDER BY hostname"
    );
    let query = sqlx::query(&sql).bind(member.workspace_id.to_string());
    let rows = projects.bind(query).fetch_all(state.db.pool()).await?;
    let mut output = Vec::new();
    for row in &rows {
        output.push(link_host_json(&state, row).await?);
    }
    Ok(Json(Value::Array(output)))
}

async fn create_link_host(
    State(state): State<AppState>,
    member: Member,
    Json(body): Json<LinkHostBody>,
) -> Result<(StatusCode, Json<Value>), AppError> {
    member.require_editor()?;
    let id = Id::new().to_string();
    let hostname = link_hostname(&state, &body.hostname)?;
    let note = body.note.unwrap_or_default();
    if note.chars().count() > 200 {
        return Err(AppError::field("note", "Use at most 200 characters."));
    }
    require_host_site(&state.db, &member, body.site_id.as_deref()).await?;
    sqlx::query(
        "INSERT INTO insight_link_hosts (id, workspace_id, site_id, hostname, note, enabled, created_at) \
         VALUES ($1, $2, $3, $4, $5, $6, $7)",
    )
    .bind(&id)
    .bind(member.workspace_id.to_string())
    .bind(&body.site_id)
    .bind(&hostname)
    .bind(&note)
    .bind(i64::from(body.enabled.unwrap_or(true)))
    .bind(now_secs())
    .execute(state.db.pool())
    .await
    .map_err(map_db)?;
    crate::verify::ensure_domain(&state.db, &member.workspace_id.to_string(), &hostname).await?;
    Ok((
        StatusCode::CREATED,
        Json(fetch_link_host(&state, &id).await?),
    ))
}

async fn update_link_host(
    State(state): State<AppState>,
    member: Member,
    Path(id): Path<String>,
    Json(body): Json<LinkHostBody>,
) -> Result<Json<Value>, AppError> {
    member.require_editor()?;
    require_link_host(&state.db, &member, &id).await?;
    let hostname = link_hostname(&state, &body.hostname)?;
    require_host_site(&state.db, &member, body.site_id.as_deref()).await?;
    let changed = sqlx::query(
        "UPDATE insight_link_hosts SET hostname = $1, note = $2, enabled = $3, site_id = $4 \
         WHERE id = $5 AND workspace_id = $6",
    )
    .bind(&hostname)
    .bind(body.note.unwrap_or_default())
    .bind(i64::from(body.enabled.unwrap_or(true)))
    .bind(&body.site_id)
    .bind(&id)
    .bind(member.workspace_id.to_string())
    .execute(state.db.pool())
    .await
    .map_err(map_db)?
    .rows_affected();
    if changed == 0 {
        return Err(AppError::NotFound);
    }
    crate::verify::ensure_domain(&state.db, &member.workspace_id.to_string(), &hostname).await?;
    Ok(Json(fetch_link_host(&state, &id).await?))
}

/// A link hostname is never this server's own host, which serves the app.
fn link_hostname(state: &AppState, raw: &str) -> Result<String, AppError> {
    let hostname = field("hostname", clean_host(raw))?;
    if origin_host(&state.config.public_origin).as_deref() == Some(hostname.as_str()) {
        return Err(AppError::field(
            "hostname",
            "This is the Owlee server's own hostname. Links on it use /go/{slug}.",
        ));
    }
    Ok(hostname)
}

async fn delete_link_host(
    State(state): State<AppState>,
    member: Member,
    Path(id): Path<String>,
) -> Result<StatusCode, AppError> {
    member.require_editor()?;
    require_link_host(&state.db, &member, &id).await?;
    let changed = sqlx::query("DELETE FROM insight_link_hosts WHERE id = $1 AND workspace_id = $2")
        .bind(id)
        .bind(member.workspace_id.to_string())
        .execute(state.db.pool())
        .await?
        .rows_affected();
    if changed == 0 {
        return Err(AppError::NotFound);
    }
    Ok(StatusCode::NO_CONTENT)
}

async fn list_links(
    State(state): State<AppState>,
    member: Member,
    Query(filter): Query<ProjectFilter>,
) -> Result<Json<Value>, AppError> {
    let projects = filter.resolve(&state.db, &member).await?;
    let sql = format!(
        "{LINK_SELECT} JOIN projects p ON p.id = l.project_id \
         WHERE p.workspace_id = $1{} GROUP BY l.id, d.hostname ORDER BY l.created_at DESC",
        projects.sql("l.project_id", 2),
    );
    let query = sqlx::query(&sql).bind(member.workspace_id.to_string());
    let rows = projects.bind(query).fetch_all(state.db.pool()).await?;
    Ok(Json(Value::Array(
        rows.iter().map(link_json).collect::<Result<_, _>>()?,
    )))
}

async fn create_link(
    State(state): State<AppState>,
    member: Member,
    Json(Create { project_id, body }): Json<Create<LinkBody>>,
) -> Result<(StatusCode, Json<Value>), AppError> {
    member.require_editor()?;
    let project_id = owning_project(&state.db, &member, &project_id).await?;
    require_link_host(&state.db, &member, &body.host_id).await?;
    require_covered_host(&state.db, member.workspace_id, &body.host_id).await?;
    let id = insert_link(&state.db, project_id, &body).await?;
    Ok((
        StatusCode::CREATED,
        Json(fetch_link(&state.db, member.workspace_id, &id).await?),
    ))
}

async fn get_link(
    State(state): State<AppState>,
    member: Member,
    Path(id): Path<String>,
) -> Result<Json<Value>, AppError> {
    require_link(&state.db, &member, &id).await?;
    Ok(Json(fetch_link(&state.db, member.workspace_id, &id).await?))
}

async fn update_link(
    State(state): State<AppState>,
    member: Member,
    Path(id): Path<String>,
    Json(body): Json<LinkBody>,
) -> Result<Json<Value>, AppError> {
    member.require_editor()?;
    require_link(&state.db, &member, &id).await?;
    let slug = field("slug", clean_link_slug(&body.slug))?;
    let destination = field("destination", clean_destination(&body.destination))?;
    let redirect_type = redirect_type(body.redirect_type.as_deref())?;
    let current: String = sqlx::query_scalar("SELECT host_id FROM insight_links WHERE id = $1")
        .bind(&id)
        .fetch_one(state.db.pool())
        .await?;
    if current != body.host_id {
        require_link_host(&state.db, &member, &body.host_id).await?;
        require_covered_host(&state.db, member.workspace_id, &body.host_id).await?;
    }
    let changed = sqlx::query(
        "UPDATE insight_links SET host_id = $1, slug = $2, destination = $3, redirect_type = $4, enabled = $5 WHERE id = $6",
    )
    .bind(&body.host_id)
    .bind(slug)
    .bind(destination)
    .bind(redirect_type)
    .bind(i64::from(body.enabled.unwrap_or(true)))
    .bind(&id)
    .execute(state.db.pool())
    .await
    .map_err(map_db)?
    .rows_affected();
    if changed == 0 {
        return Err(AppError::NotFound);
    }
    Ok(Json(fetch_link(&state.db, member.workspace_id, &id).await?))
}

async fn delete_link(
    State(state): State<AppState>,
    member: Member,
    Path(id): Path<String>,
) -> Result<StatusCode, AppError> {
    member.require_editor()?;
    require_link(&state.db, &member, &id).await?;
    let changed = sqlx::query("DELETE FROM insight_links WHERE id = $1")
        .bind(id)
        .execute(state.db.pool())
        .await?
        .rows_affected();
    if changed == 0 {
        return Err(AppError::NotFound);
    }
    Ok(StatusCode::NO_CONTENT)
}

async fn update_link_public(
    State(state): State<AppState>,
    member: Member,
    Path(id): Path<String>,
    Json(body): Json<PublicBody>,
) -> Result<Json<Value>, AppError> {
    member.require_editor()?;
    require_link(&state.db, &member, &id).await?;
    save_public(
        &state.db,
        "UPDATE insight_links SET public_enabled = $1, public_slug = $2, public_threshold = $3, public_sections = $4 WHERE id = $5",
        &id,
        &body,
        LINK_SECTIONS,
    )
    .await?;
    Ok(Json(fetch_link(&state.db, member.workspace_id, &id).await?))
}

async fn link_overview(
    State(state): State<AppState>,
    member: Member,
    Path(id): Path<String>,
    Query(range): Query<RangeQuery>,
) -> Result<Json<Value>, AppError> {
    require_link(&state.db, &member, &id).await?;
    Ok(Json(link_totals(&state.db, &id, range, true).await?))
}

async fn link_breakdown(
    State(state): State<AppState>,
    member: Member,
    Path((id, dimension)): Path<(String, String)>,
    Query(range): Query<RangeQuery>,
) -> Result<Json<Value>, AppError> {
    require_link(&state.db, &member, &id).await?;
    Ok(Json(
        json!({ "rows": breakdown(&state.db, "link_id", &id, &dimension, range, "click").await? }),
    ))
}

async fn public_site_overview(
    State(state): State<AppState>,
    client: Client,
    Path(slug): Path<String>,
    Query(range): Query<RangeQuery>,
) -> Result<Json<Value>, AppError> {
    limit_public(&state, &client)?;
    let resource = public_site(&state.db, &slug).await?;
    let totals = site_totals(&state.db, &resource.id, range).await?;
    Ok(Json(public_overview(
        resource,
        totals,
        "pageviews",
        "views",
    )))
}

async fn public_link_overview(
    State(state): State<AppState>,
    client: Client,
    Path(slug): Path<String>,
    Query(range): Query<RangeQuery>,
) -> Result<Json<Value>, AppError> {
    limit_public(&state, &client)?;
    let resource = public_link(&state.db, &slug).await?;
    let totals = link_totals(&state.db, &resource.id, range, false).await?;
    Ok(Json(public_overview(resource, totals, "clicks", "clicks")))
}

async fn public_site_dimension(
    State(state): State<AppState>,
    client: Client,
    Path((slug, dimension)): Path<(String, String)>,
    Query(range): Query<RangeQuery>,
) -> Result<Json<Value>, AppError> {
    limit_public(&state, &client)?;
    let resource = public_site(&state.db, &slug).await?;
    Ok(Json(
        public_dimension(
            &state.db,
            &resource,
            "insight_dimension_daily",
            "site_id",
            &dimension,
            range,
        )
        .await?,
    ))
}

async fn public_link_dimension(
    State(state): State<AppState>,
    client: Client,
    Path((slug, dimension)): Path<(String, String)>,
    Query(range): Query<RangeQuery>,
) -> Result<Json<Value>, AppError> {
    limit_public(&state, &client)?;
    let resource = public_link(&state.db, &slug).await?;
    Ok(Json(
        public_dimension(
            &state.db,
            &resource,
            "insight_link_dimension_daily",
            "link_id",
            &dimension,
            range,
        )
        .await?,
    ))
}

struct PublicResource {
    id: String,
    name: String,
    subtitle: String,
    threshold: i64,
    sections: Vec<String>,
}

impl PublicResource {
    fn shows(&self, key: &str) -> bool {
        self.sections.iter().any(|section| section == key)
    }
}

async fn site_totals(db: &Database, id: &str, range: RangeQuery) -> Result<Value, AppError> {
    let bounds = Bounds::resolve(range.from, range.to, now_secs());
    let row = sqlx::query(
        "SELECT CAST(COALESCE(SUM(pageviews), 0) AS BIGINT) AS pageviews, \
         CAST(COALESCE(SUM(visitors), 0) AS BIGINT) AS visitors, \
         CAST(COALESCE(SUM(events), 0) AS BIGINT) AS events, \
         CAST(COALESCE(SUM(visits), 0) AS BIGINT) AS visits, \
         CAST(COALESCE(SUM(bounces), 0) AS BIGINT) AS bounces, \
         CAST(COALESCE(SUM(total_time), 0) AS BIGINT) AS total_time \
         FROM insight_daily WHERE site_id = $1 AND day BETWEEN $2 AND $3",
    )
    .bind(id)
    .bind(bounds.first_day)
    .bind(bounds.last_day)
    .fetch_one(db.pool())
    .await?;
    let series_rows = sqlx::query(
        "SELECT day, pageviews, visitors, events, visits, bounces, total_time FROM insight_daily \
         WHERE site_id = $1 AND day BETWEEN $2 AND $3 ORDER BY day",
    )
    .bind(id)
    .bind(bounds.first_day)
    .bind(bounds.last_day)
    .fetch_all(db.pool())
    .await?;
    let mut by_day = std::collections::BTreeMap::new();
    for row in &series_rows {
        by_day.insert(row.try_get::<i64, _>("day")?, row);
    }
    let mut series = Vec::new();
    let mut day = bounds.first_day;
    while day <= bounds.last_day {
        if let Some(row) = by_day.get(&day) {
            series.push(json!({
                "day": day,
                "views": row.try_get::<i64, _>("pageviews")?,
                "visitors": row.try_get::<i64, _>("visitors")?,
                "events": row.try_get::<i64, _>("events")?,
                "visits": row.try_get::<i64, _>("visits")?,
                "bounces": row.try_get::<i64, _>("bounces")?,
                "time": row.try_get::<i64, _>("total_time")?,
            }));
        } else {
            series.push(json!({"day": day, "views": 0, "visitors": 0, "events": 0, "visits": 0, "bounces": 0, "time": 0}));
        }
        day += 86_400;
    }
    Ok(json!({
        "pageviews": row.try_get::<i64, _>("pageviews")?,
        "visitors": row.try_get::<i64, _>("visitors")?,
        "events": row.try_get::<i64, _>("events")?,
        "visits": row.try_get::<i64, _>("visits")?,
        "bounces": row.try_get::<i64, _>("bounces")?,
        "total_time": row.try_get::<i64, _>("total_time")?,
        "from": bounds.from,
        "to": bounds.to,
        "unit": "day",
        "series": series,
    }))
}

async fn link_totals(
    db: &Database,
    id: &str,
    range: RangeQuery,
    named: bool,
) -> Result<Value, AppError> {
    let _ = named;
    let bounds = Bounds::resolve(range.from, range.to, now_secs());
    let row = sqlx::query(
        "SELECT CAST(COALESCE(SUM(clicks), 0) AS BIGINT) AS clicks, \
         CAST(COALESCE(SUM(visitors), 0) AS BIGINT) AS visitors \
         FROM insight_link_daily WHERE link_id = $1 AND day BETWEEN $2 AND $3",
    )
    .bind(id)
    .bind(bounds.first_day)
    .bind(bounds.last_day)
    .fetch_one(db.pool())
    .await?;
    let series_rows = sqlx::query(
        "SELECT day, clicks, visitors FROM insight_link_daily WHERE link_id = $1 AND day BETWEEN $2 AND $3 ORDER BY day",
    )
    .bind(id)
    .bind(bounds.first_day)
    .bind(bounds.last_day)
    .fetch_all(db.pool())
    .await?;
    let mut by_day = std::collections::BTreeMap::new();
    for row in &series_rows {
        by_day.insert(row.try_get::<i64, _>("day")?, row);
    }
    let mut series = Vec::new();
    let mut day = bounds.first_day;
    while day <= bounds.last_day {
        if let Some(row) = by_day.get(&day) {
            series.push(json!({
                "day": day,
                "clicks": row.try_get::<i64, _>("clicks")?,
                "visitors": row.try_get::<i64, _>("visitors")?,
            }));
        } else {
            series.push(json!({"day": day, "clicks": 0, "visitors": 0}));
        }
        day += 86_400;
    }
    Ok(json!({
        "clicks": row.try_get::<i64, _>("clicks")?,
        "visitors": row.try_get::<i64, _>("visitors")?,
        "from": bounds.from,
        "to": bounds.to,
        "unit": "day",
        "series": series,
    }))
}

async fn breakdown(
    db: &Database,
    column: &str,
    id: &str,
    dimension: &str,
    range: RangeQuery,
    event_type: &str,
) -> Result<Vec<Value>, AppError> {
    let bounds = Bounds::resolve(range.from, range.to, now_secs());
    let sql = match dimension {
        "entry" | "exit" => {
            let order = if dimension == "entry" { "ASC" } else { "DESC" };
            format!(
                "SELECT value, CAST(COUNT(*) AS BIGINT) AS count, CAST(COUNT(DISTINCT session_id) AS BIGINT) AS visitors FROM ( \
                    SELECT pathname AS value, session_id, ROW_NUMBER() OVER (PARTITION BY visit_id ORDER BY timestamp {order}, id {order}) AS rn \
                    FROM insight_events WHERE {column} = $1 AND event_type = $2 AND visit_id IS NOT NULL \
                    AND timestamp >= $3 AND timestamp <= $4 \
                 ) ranked WHERE rn = 1 AND value IS NOT NULL GROUP BY value ORDER BY count DESC LIMIT 50"
            )
        }
        other => {
            let field = dimension_column(other).ok_or(AppError::NotFound)?;
            format!(
                "SELECT {field} AS value, CAST(COUNT(*) AS BIGINT) AS count, CAST(COUNT(DISTINCT session_id) AS BIGINT) AS visitors \
                 FROM insight_events WHERE {column} = $1 AND event_type = $2 AND timestamp >= $3 AND timestamp <= $4 AND {field} IS NOT NULL \
                 GROUP BY {field} ORDER BY count DESC LIMIT 50"
            )
        }
    };
    let rows = sqlx::query(&sql)
        .bind(id)
        .bind(event_type)
        .bind(bounds.from)
        .bind(bounds.to)
        .fetch_all(db.pool())
        .await?;
    let mut output = Vec::new();
    for row in &rows {
        output.push(json!({
            "label": row.try_get::<String, _>("value")?,
            "count": row.try_get::<i64, _>("count")?,
            "visitors": row.try_get::<i64, _>("visitors")?,
        }));
    }
    Ok(output)
}

fn dimension_column(name: &str) -> Option<&'static str> {
    Some(match name {
        "path" => "pathname",
        "referrer" => "referrer_domain",
        "country" => "country",
        "region" => "region",
        "city" => "city",
        "browser" => "browser",
        "os" => "os",
        "device" => "device",
        "screen" => "screen",
        "language" => "language",
        "title" => "title",
        "hostname" => "hostname",
        "query" => "url_query",
        "utm_source" => "utm_source",
        "utm_medium" => "utm_medium",
        "utm_campaign" => "utm_campaign",
        "utm_content" => "utm_content",
        "utm_term" => "utm_term",
        _ => return None,
    })
}

fn public_overview(
    resource: PublicResource,
    totals: Value,
    metric: &str,
    series_key: &str,
) -> Value {
    let show = |key: &str, value: &Value| {
        if resource.shows(key) {
            value.clone()
        } else {
            Value::Null
        }
    };
    let series = totals["series"]
        .as_array()
        .cloned()
        .unwrap_or_default()
        .into_iter()
        .map(|point| {
            json!({
                "day": point["day"].clone(),
                series_key: show(metric, &point[series_key]),
                "visitors": show("visitors", &point["visitors"]),
            })
        })
        .collect::<Vec<_>>();
    json!({
        "name": resource.name,
        "subtitle": resource.subtitle,
        "sections": resource.sections,
        metric: show(metric, &totals[metric]),
        "visitors": show("visitors", &totals["visitors"]),
        "visits": show("visitors", &totals["visits"]),
        "bounces": show("visitors", &totals["bounces"]),
        "total_time": show("visitors", &totals["total_time"]),
        "from": totals["from"].clone(),
        "to": totals["to"].clone(),
        "unit": "day",
        "series": series,
    })
}

async fn public_dimension(
    db: &Database,
    resource: &PublicResource,
    table: &str,
    id_column: &str,
    dimension: &str,
    range: RangeQuery,
) -> Result<Value, AppError> {
    const ALLOWED: [&str; 6] = ["path", "referrer", "country", "browser", "os", "device"];
    if !ALLOWED.contains(&dimension) || !resource.shows(dimension) {
        return Err(AppError::NotFound);
    }
    let bounds = Bounds::resolve(range.from, range.to, now_secs());
    let sql = format!(
        "SELECT value, CAST(SUM(count) AS BIGINT) AS total FROM {table} \
         WHERE {id_column} = $1 AND dimension = $2 AND day BETWEEN $3 AND $4 \
         GROUP BY value ORDER BY total DESC LIMIT 50"
    );
    let rows = sqlx::query(&sql)
        .bind(&resource.id)
        .bind(dimension)
        .bind(bounds.first_day)
        .bind(bounds.last_day)
        .fetch_all(db.pool())
        .await?;
    let mut other = 0;
    let mut output = Vec::new();
    for row in &rows {
        let count: i64 = row.try_get("total")?;
        if count < resource.threshold {
            other += count;
        } else {
            output.push(json!({"label": row.try_get::<String, _>("value")?, "count": count}));
        }
    }
    if other > 0 {
        output.push(json!({"label": "Other", "count": other}));
    }
    Ok(json!({ "rows": output }))
}

async fn public_site(db: &Database, slug: &str) -> Result<PublicResource, AppError> {
    let row = sqlx::query(
        "SELECT id, name, domain, public_threshold, public_sections FROM insight_sites \
         WHERE public_slug = $1 AND public_enabled = 1",
    )
    .bind(slug)
    .fetch_optional(db.pool())
    .await?
    .ok_or(AppError::NotFound)?;
    Ok(PublicResource {
        id: row.try_get("id")?,
        name: row.try_get("name")?,
        subtitle: row.try_get("domain")?,
        threshold: row.try_get("public_threshold")?,
        sections: serde_json::from_str(&row.try_get::<String, _>("public_sections")?)
            .unwrap_or_default(),
    })
}

async fn public_link(db: &Database, slug: &str) -> Result<PublicResource, AppError> {
    let row = sqlx::query(
        "SELECT l.id, d.hostname, l.slug, l.public_threshold, l.public_sections FROM insight_links l \
         JOIN insight_link_hosts d ON d.id = l.host_id \
         WHERE l.public_slug = $1 AND l.public_enabled = 1",
    )
    .bind(slug)
    .fetch_optional(db.pool())
    .await?
    .ok_or(AppError::NotFound)?;
    let hostname: String = row.try_get("hostname")?;
    let slug: String = row.try_get("slug")?;
    Ok(PublicResource {
        id: row.try_get("id")?,
        name: format!("{hostname}/{slug}"),
        subtitle: "Short link".into(),
        threshold: row.try_get("public_threshold")?,
        sections: serde_json::from_str(&row.try_get::<String, _>("public_sections")?)
            .unwrap_or_default(),
    })
}

fn limit_public(state: &AppState, client: &Client) -> Result<(), AppError> {
    let decision = state.insights_limits.public.check(&client.limit_key);
    if decision.allowed {
        Ok(())
    } else {
        Err(AppError::limited(decision.retry_after_secs))
    }
}

async fn save_public(
    db: &Database,
    sql: &str,
    id: &str,
    body: &PublicBody,
    allowed: &[&str],
) -> Result<(), AppError> {
    if !(0..=100_000).contains(&body.threshold) {
        return Err(AppError::field(
            "threshold",
            "Threshold must be between 0 and 100000.",
        ));
    }
    if body
        .sections
        .iter()
        .any(|section| !allowed.contains(&section.as_str()))
    {
        return Err(AppError::field("sections", "Unknown section."));
    }
    let slug = field("slug", clean_public_slug(&body.slug))?;
    let changed = sqlx::query(sql)
        .bind(i64::from(body.enabled))
        .bind(slug)
        .bind(body.threshold)
        .bind(serde_json::to_string(&body.sections).unwrap_or_else(|_| "[]".into()))
        .bind(id)
        .execute(db.pool())
        .await
        .map_err(map_db)?
        .rows_affected();
    if changed == 0 {
        return Err(AppError::NotFound);
    }
    Ok(())
}

async fn insert_link(db: &Database, project_id: Id, body: &LinkBody) -> Result<String, AppError> {
    let id = Id::new().to_string();
    let slug = field("slug", clean_link_slug(&body.slug))?;
    let destination = field("destination", clean_destination(&body.destination))?;
    let redirect_type = redirect_type(body.redirect_type.as_deref())?;
    let public_slug = format!("link-{}", &id[id.len().saturating_sub(8)..]);
    sqlx::query(
        "INSERT INTO insight_links (id, project_id, host_id, slug, destination, redirect_type, enabled, public_slug, public_sections, created_at) \
         VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)",
    )
    .bind(&id)
    .bind(project_id.to_string())
    .bind(&body.host_id)
    .bind(slug)
    .bind(destination)
    .bind(redirect_type)
    .bind(i64::from(body.enabled.unwrap_or(true)))
    .bind(public_slug)
    .bind(sections_json(LINK_SECTIONS))
    .bind(now_secs())
    .execute(db.pool())
    .await
    .map_err(map_db)?;
    Ok(id)
}

fn redirect_type(value: Option<&str>) -> Result<&'static str, AppError> {
    match value.unwrap_or("temporary") {
        "temporary" => Ok("temporary"),
        "permanent" => Ok("permanent"),
        _ => Err(AppError::field(
            "redirect_type",
            "Use temporary or permanent.",
        )),
    }
}

/// Every site query selects these, binding `$1` to the start of the last 24 hours. The subqueries
/// run per site on the `(site_id, timestamp)` index, so the list stays one statement.
const SITE_COLUMNS: &str = "s.id, s.project_id, s.public_id, s.name, s.domain, s.color, s.public_slug, \
     s.public_enabled, s.public_threshold, s.public_sections, s.created_at, s.daily_quota, \
     s.accept_without_origin, \
     (SELECT wp.workspace_id FROM projects wp WHERE wp.id = s.project_id) AS workspace_id, \
     (SELECT MAX(e.timestamp) FROM insight_events e WHERE e.site_id = s.id) AS last_event_at, \
     (SELECT CAST(COUNT(DISTINCT e.session_id) AS BIGINT) FROM insight_events e \
      WHERE e.site_id = s.id AND e.timestamp >= $1 AND e.event_type <> 'performance') AS visitors_24h, \
     (SELECT CAST(COUNT(*) AS BIGINT) FROM insight_events e \
      WHERE e.site_id = s.id AND e.timestamp >= $1 AND e.event_type = 'pageview') AS pageviews_24h";

async fn fetch_site(state: &AppState, workspace_id: Id, id: &str) -> Result<Value, AppError> {
    let row = sqlx::query(&format!(
        "SELECT {SITE_COLUMNS} FROM insight_sites s WHERE s.id = $2 \
         AND s.project_id IN (SELECT id FROM projects WHERE workspace_id = $3)"
    ))
    .bind(now_secs() - 86_400)
    .bind(id)
    .bind(workspace_id.to_string())
    .fetch_optional(state.db.pool())
    .await?
    .ok_or(AppError::NotFound)?;
    site_json(state, &row).await
}

async fn site_json(state: &AppState, row: &sqlx::any::AnyRow) -> Result<Value, AppError> {
    let id: String = row.try_get("id")?;
    let domain: String = row.try_get("domain")?;
    let workspace_id: String = row.try_get("workspace_id")?;
    let verified = crate::verify::covered(&state.db, &workspace_id, &domain).await?;
    let custom: Option<i64> = row.try_get("daily_quota")?;
    let global = quota::analytics_quota(&state.db).await?;
    let quota = quota::effective(global, custom);
    let used = quota::used(&state.db, quota::ANALYTICS, &id).await?;
    let dev = state.config.environment == EnvironmentMode::Development;
    Ok(json!({
        "id": id,
        "project_id": row.try_get::<String, _>("project_id")?,
        "public_id": row.try_get::<String, _>("public_id")?,
        "name": row.try_get::<String, _>("name")?,
        "domain": domain,
        "color": row.try_get::<String, _>("color")?,
        "public_slug": row.try_get::<String, _>("public_slug")?,
        "public_enabled": row.try_get::<i64, _>("public_enabled")? != 0,
        "public_threshold": row.try_get::<i64, _>("public_threshold")?,
        "public_sections": serde_json::from_str::<Vec<String>>(&row.try_get::<String, _>("public_sections")?).unwrap_or_default(),
        "created_at": row.try_get::<i64, _>("created_at")?,
        "verified": verified,
        "tracker_url": format!("{}/data.js", state.config.public_origin.trim_end_matches('/')),
        "posthog_host": format!("{}/api/posthog", state.config.public_origin.trim_end_matches('/')),
        "accept_without_origin": row.try_get::<i64, _>("accept_without_origin")? != 0,
        "last_event_at": row.try_get::<Option<i64>, _>("last_event_at")?,
        "visitors_24h": row.try_get::<i64, _>("visitors_24h")?,
        "pageviews_24h": row.try_get::<i64, _>("pageviews_24h")?,
        "ingest_open": verified || dev,
        "intake": state.analytics_intake.get(&id),
        "daily_quota": quota,
        "quota_override": custom,
        "used_today": used,
        "quota_exceeded": used >= quota,
        "resets_at": quota::resets_at(),
    }))
}

#[derive(Deserialize)]
struct QuotaBody {
    daily_quota: Option<i64>,
}

async fn set_site_quota(
    State(state): State<AppState>,
    member: Member,
    Path(id): Path<String>,
    Json(body): Json<QuotaBody>,
) -> Result<Json<Value>, AppError> {
    member.require_editor()?;
    require_site(&state.db, &member, &id).await?;
    if let Some(quota) = body.daily_quota {
        if !(1..=100_000_000).contains(&quota) {
            return Err(AppError::field(
                "daily_quota",
                "Use a daily cap from 1 to 100000000, or leave it empty to inherit.",
            ));
        }
    }
    let changed = sqlx::query(
        "UPDATE insight_sites SET daily_quota = $1 WHERE id = $2 \
         AND project_id IN (SELECT id FROM projects WHERE workspace_id = $3)",
    )
    .bind(body.daily_quota)
    .bind(&id)
    .bind(member.workspace_id.to_string())
    .execute(state.db.pool())
    .await?
    .rows_affected();
    if changed == 0 {
        return Err(AppError::NotFound);
    }
    Ok(Json(fetch_site(&state, member.workspace_id, &id).await?))
}

#[derive(Deserialize)]
struct OriginBody {
    accept_without_origin: bool,
}

async fn set_site_origin(
    State(state): State<AppState>,
    member: Member,
    Path(id): Path<String>,
    Json(body): Json<OriginBody>,
) -> Result<Json<Value>, AppError> {
    member.require_editor()?;
    require_site(&state.db, &member, &id).await?;
    let changed = sqlx::query(
        "UPDATE insight_sites SET accept_without_origin = $1 WHERE id = $2 \
         AND project_id IN (SELECT id FROM projects WHERE workspace_id = $3)",
    )
    .bind(i64::from(body.accept_without_origin))
    .bind(&id)
    .bind(member.workspace_id.to_string())
    .execute(state.db.pool())
    .await?
    .rows_affected();
    if changed == 0 {
        return Err(AppError::NotFound);
    }
    Ok(Json(fetch_site(&state, member.workspace_id, &id).await?))
}

const LINK_HOST_COLUMNS: &str = "id, workspace_id, site_id, hostname, note, enabled, created_at";

async fn fetch_link_host(state: &AppState, id: &str) -> Result<Value, AppError> {
    let row = sqlx::query(&format!(
        "SELECT {LINK_HOST_COLUMNS} FROM insight_link_hosts WHERE id = $1"
    ))
    .bind(id)
    .fetch_optional(state.db.pool())
    .await?
    .ok_or(AppError::NotFound)?;
    link_host_json(state, &row).await
}

async fn link_host_json(state: &AppState, row: &sqlx::any::AnyRow) -> Result<Value, AppError> {
    let hostname: String = row.try_get("hostname")?;
    let workspace_id: String = row.try_get("workspace_id")?;
    let verified = crate::verify::covered(&state.db, &workspace_id, &hostname).await?;
    Ok(json!({
        "id": row.try_get::<String, _>("id")?,
        "site_id": row.try_get::<Option<String>, _>("site_id")?,
        "verified": verified,
        "redirect_open": verified || state.config.environment == EnvironmentMode::Development,
        "hostname": hostname,
        "note": row.try_get::<String, _>("note")?,
        "enabled": row.try_get::<i64, _>("enabled")? != 0,
        "created_at": row.try_get::<i64, _>("created_at")?,
    }))
}

const LINK_SELECT: &str = "SELECT l.id, l.project_id, l.host_id, d.hostname, l.slug, l.destination, l.redirect_type, l.enabled, \
     l.public_slug, l.public_enabled, l.public_threshold, l.public_sections, l.created_at, \
     CAST(COALESCE(SUM(s.clicks), 0) AS BIGINT) AS total_clicks \
     FROM insight_links l JOIN insight_link_hosts d ON d.id = l.host_id \
     LEFT JOIN insight_link_daily s ON s.link_id = l.id";

async fn fetch_link(db: &Database, workspace_id: Id, id: &str) -> Result<Value, AppError> {
    let row = sqlx::query(&format!(
        "{LINK_SELECT} WHERE l.id = $1 \
         AND l.project_id IN (SELECT id FROM projects WHERE workspace_id = $2) GROUP BY l.id, d.hostname"
    ))
    .bind(id)
    .bind(workspace_id.to_string())
    .fetch_optional(db.pool())
    .await?
    .ok_or(AppError::NotFound)?;
    link_json(&row)
}

fn link_json(row: &sqlx::any::AnyRow) -> Result<Value, AppError> {
    Ok(json!({
        "id": row.try_get::<String, _>("id")?,
        "project_id": row.try_get::<String, _>("project_id")?,
        "host_id": row.try_get::<String, _>("host_id")?,
        "hostname": row.try_get::<String, _>("hostname")?,
        "slug": row.try_get::<String, _>("slug")?,
        "destination": row.try_get::<String, _>("destination")?,
        "redirect_type": row.try_get::<String, _>("redirect_type")?,
        "enabled": row.try_get::<i64, _>("enabled")? != 0,
        "public_slug": row.try_get::<String, _>("public_slug")?,
        "public_enabled": row.try_get::<i64, _>("public_enabled")? != 0,
        "public_threshold": row.try_get::<i64, _>("public_threshold")?,
        "public_sections": serde_json::from_str::<Vec<String>>(&row.try_get::<String, _>("public_sections")?).unwrap_or_default(),
        "created_at": row.try_get::<i64, _>("created_at")?,
        "total_clicks": row.try_get::<i64, _>("total_clicks")?,
    }))
}

async fn scalar(
    db: &Database,
    sql: &str,
    id: &str,
    since: i64,
    _unused: i64,
) -> Result<i64, AppError> {
    let _ = _unused;
    let row = sqlx::query(sql)
        .bind(id)
        .bind(since)
        .fetch_one(db.pool())
        .await?;
    Ok(row.try_get("n")?)
}

fn map_db(error: sqlx::Error) -> AppError {
    if error
        .as_database_error()
        .is_some_and(|db| db.is_unique_violation() || db.is_foreign_key_violation())
    {
        AppError::Conflict("That value is already in use, or it points at a missing record.".into())
    } else {
        AppError::from(error)
    }
}

/// 404 unless the site is in the workspace and the token's limit shows its project.
async fn require_site(db: &Database, member: &Member, id: &str) -> Result<(), AppError> {
    let project_id = owner(
        db,
        "SELECT s.project_id FROM insight_sites s JOIN projects p ON p.id = s.project_id \
         WHERE s.id = $1 AND p.workspace_id = $2",
        member,
        id,
    )
    .await?;
    member.require_visible(project_id)
}

/// 404 unless the link is in the workspace and the token's limit shows its project.
async fn require_link(db: &Database, member: &Member, id: &str) -> Result<(), AppError> {
    let project_id = owner(
        db,
        "SELECT l.project_id FROM insight_links l JOIN projects p ON p.id = l.project_id \
         WHERE l.id = $1 AND p.workspace_id = $2",
        member,
        id,
    )
    .await?;
    member.require_visible(project_id)
}

/// The project id `sql` returns for `id` in the member's workspace, else 404.
async fn owner(db: &Database, sql: &str, member: &Member, id: &str) -> Result<Id, AppError> {
    let project_id: String = sqlx::query_scalar(sql)
        .bind(id)
        .bind(member.workspace_id.to_string())
        .fetch_optional(db.pool())
        .await?
        .ok_or(AppError::NotFound)?;
    project_id.parse().map_err(|_| AppError::Internal)
}

/// A host belongs to its site's project. A host without a site is
/// workspace-wide: a token with a limit gets 403 on it.
async fn require_link_host(db: &Database, member: &Member, id: &str) -> Result<(), AppError> {
    let site_project: Option<String> = sqlx::query_scalar(
        "SELECT s.project_id FROM insight_link_hosts h LEFT JOIN insight_sites s ON s.id = h.site_id \
         WHERE h.id = $1 AND h.workspace_id = $2",
    )
    .bind(id)
    .bind(member.workspace_id.to_string())
    .fetch_optional(db.pool())
    .await?
    .ok_or(AppError::NotFound)?;
    match site_project {
        Some(project_id) => {
            member.require_visible(project_id.parse().map_err(|_| AppError::Internal)?)
        }
        None => member.require_unlimited(),
    }
}

/// The `site_id` a link host is created or updated with.
async fn require_host_site(
    db: &Database,
    member: &Member,
    site_id: Option<&str>,
) -> Result<(), AppError> {
    match site_id {
        Some(site_id) => require_site(db, member, site_id).await,
        None => member.require_unlimited(),
    }
}

async fn require_domain(db: &Database, workspace_id: Id, id: &str) -> Result<(), AppError> {
    require_row(
        db,
        "SELECT id FROM domains WHERE id = $1 AND workspace_id = $2",
        workspace_id,
        id,
    )
    .await
}

/// A link can move to or start on a host only after a verified domain covers it.
async fn require_covered_host(db: &Database, workspace_id: Id, id: &str) -> Result<(), AppError> {
    let workspace_id = workspace_id.to_string();
    let hostname: String = sqlx::query_scalar(
        "SELECT hostname FROM insight_link_hosts WHERE id = $1 AND workspace_id = $2",
    )
    .bind(id)
    .bind(&workspace_id)
    .fetch_optional(db.pool())
    .await?
    .ok_or(AppError::NotFound)?;
    if !crate::verify::covered(db, &workspace_id, &hostname).await? {
        return Err(AppError::field(
            "host_id",
            "Verify a domain that covers this hostname before you add links to it.",
        ));
    }
    Ok(())
}

async fn require_row(db: &Database, sql: &str, workspace_id: Id, id: &str) -> Result<(), AppError> {
    sqlx::query(sql)
        .bind(id)
        .bind(workspace_id.to_string())
        .fetch_optional(db.pool())
        .await?
        .map(|_| ())
        .ok_or(AppError::NotFound)
}

/// The `project_id` of a create body, which must name a project in the
/// workspace that the token's limit lists.
async fn owning_project(db: &Database, member: &Member, raw: &str) -> Result<Id, AppError> {
    let project_id = raw.parse::<Id>().map_err(|_| AppError::NotFound)?;
    member.require_project_for_create(db, project_id).await?;
    Ok(project_id)
}

fn field(name: &str, result: Result<String, &'static str>) -> Result<String, AppError> {
    result.map_err(|message| AppError::field(name, message))
}

fn public_token() -> String {
    let token = generate_token();
    let mut out = String::from("pub_");
    for character in token
        .chars()
        .filter(|character| character.is_ascii_alphanumeric())
        .take(20)
    {
        out.push(character);
    }
    out
}

async fn allowed_hosts(
    db: &Database,
    site_id: &str,
    domain: &str,
) -> Result<Vec<String>, AppError> {
    let mut hosts = vec![domain.to_owned()];
    let rows =
        sqlx::query("SELECT hostname FROM insight_link_hosts WHERE site_id = $1 AND enabled = 1")
            .bind(site_id)
            .fetch_all(db.pool())
            .await?;
    for row in &rows {
        let hostname: String = row.try_get("hostname")?;
        if !hosts.iter().any(|host| host == &hostname) {
            hosts.push(hostname);
        }
    }
    Ok(hosts)
}

fn origin_host(origin: &str) -> Option<String> {
    let rest = origin.split_once("://")?.1;
    clean_host(rest.split('/').next()?).ok()
}

pub(super) fn with_cors(mut response: Response<Body>) -> Response<Body> {
    let headers = response.headers_mut();
    headers.insert(
        header::ACCESS_CONTROL_ALLOW_ORIGIN,
        HeaderValue::from_static("*"),
    );
    headers.insert(
        header::ACCESS_CONTROL_ALLOW_METHODS,
        HeaderValue::from_static("GET, POST, OPTIONS"),
    );
    headers.insert(
        header::ACCESS_CONTROL_ALLOW_HEADERS,
        HeaderValue::from_static("content-type"),
    );
    headers.insert(
        header::ACCESS_CONTROL_MAX_AGE,
        HeaderValue::from_static("86400"),
    );
    response
}

/// The parsed path keeps the URL fragment, where OAuth puts `access_token=`.
fn scrub_path(path: &str) -> String {
    match path.split_once('#') {
        Some((path, fragment)) => format!("{path}#{}", owlee_errors::scrub_query(fragment)),
        None => path.to_owned(),
    }
}
