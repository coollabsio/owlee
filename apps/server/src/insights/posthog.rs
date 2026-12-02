//! A PostHog-compatible capture intake, so PostHog's SDKs for browsers, mobile
//! apps and servers can send analytics. The project token is the site's
//! public id. Events then pass the same checks as `POST /api/receive`.
//!
//! Only page views, screens, web vitals and custom events are kept. Identity
//! stays cookieless: `distinct_id` is ignored and the visitor hash comes from
//! the address and user agent, as for the tracker.

use axum::Json;
use axum::Router;
use axum::body::Body;
use axum::extract::{Request, State};
use axum::http::Response;
use axum::http::header::HeaderMap;
use axum::response::IntoResponse;
use axum::routing::post;
use base64::Engine;
use owlee_insights::{EventPayload, Vitals, clip};
use serde_json::{Map, Value, json};

use super::routes::{IntakeSite, Platform, invalid_body, payload_too_large, preflight, with_cors};
use crate::browser::host_of;
use crate::error::AppError;
use crate::headers::bearer;
use crate::intake::{BodyRefusal, DropReason, read_body};
use crate::peer::Client;
use crate::state::AppState;

/// Before and after gzip. A batch of 100 browser events is about 300 KiB.
const MAX_BODY: usize = 1024 * 1024;
/// PostHog's server and mobile SDKs send at most 100 events in one batch.
const MAX_EVENTS: usize = 100;

/// Mounted at `/api/posthog`, which is the host to give a PostHog SDK.
pub fn routes() -> Router<AppState> {
    let capture = || post(capture).options(preflight);
    let flags = || post(flags).get(flags).options(preflight);
    Router::new()
        .route("/e", capture())
        .route("/e/", capture())
        .route("/i/v0/e", capture())
        .route("/i/v0/e/", capture())
        .route("/batch", capture())
        .route("/batch/", capture())
        .route("/capture", capture())
        .route("/capture/", capture())
        .route("/i/v1/analytics/events", capture())
        .route("/i/v1/analytics/events/", capture())
        .route("/flags", flags())
        .route("/flags/", flags())
}

/// Owlee has no feature flags. An empty set keeps an SDK that asks at start-up
/// from logging an error.
async fn flags() -> Response<Body> {
    with_cors(
        Json(json!({
            "flags": {},
            "featureFlags": {},
            "featureFlagPayloads": {},
            "errorsWhileComputingFlags": false,
        }))
        .into_response(),
    )
}

async fn capture(State(state): State<AppState>, request: Request) -> Response<Body> {
    let headers = request.headers().clone();
    let client = Client::of(&state.config, &headers, request.extensions());
    let ip_limit = state
        .analytics_ip_limit
        .check(&format!("analytics-ip:{}", client.limit_key));
    if !ip_limit.allowed {
        return with_cors(AppError::limited(ip_limit.retry_after_secs).into_response());
    }
    let body = match read_body(&headers, request.into_body(), MAX_BODY).await {
        Ok(body) => body,
        Err(BodyRefusal::TooLarge) => return with_cors(payload_too_large()),
        Err(BodyRefusal::Unreadable(_)) => return with_cors(invalid_body()),
    };
    let Some(body) = parse_body(&body) else {
        return with_cors(invalid_body());
    };
    let response = match store_batch(&state, &headers, &client, body).await {
        // `status` answers the legacy routes and `results` the v1 route. An
        // event that v1 does not list counts as delivered.
        Ok(()) => Json(json!({ "status": 1, "results": {} })).into_response(),
        Err(error) => error.into_response(),
    };
    with_cors(response)
}

/// Stores what it can. It fails only when it stored nothing, so an SDK that
/// retries the batch does not count an event twice.
async fn store_batch(
    state: &AppState,
    headers: &HeaderMap,
    client: &Client,
    body: Value,
) -> Result<(), AppError> {
    let (token, events) = unpack(body, bearer(headers));
    let Some(token) = token else {
        return Err(AppError::field("api_key", "Project token is missing."));
    };
    let Some(site) = IntakeSite::find(state, &token).await? else {
        return Err(AppError::field("api_key", "Unknown project token."));
    };
    site.admit(state, headers).await?;
    for _ in events.len().min(MAX_EVENTS)..events.len() {
        state
            .analytics_intake
            .dropped(&site.id, DropReason::Malformed);
    }
    let mut first_error = None;
    let mut stored = false;
    for event in events.iter().take(MAX_EVENTS) {
        if event_token(event).is_some_and(|other| other != token) {
            continue;
        }
        let Some((payload, platform)) = map_event(&token, event) else {
            continue;
        };
        match site.store(state, headers, client, payload, platform).await {
            Ok(()) => stored = true,
            Err(error) => {
                first_error.get_or_insert(error);
            }
        }
    }
    match first_error {
        Some(error) if !stored => Err(error),
        _ => Ok(()),
    }
}

/// Plain or gzip JSON, or the base64 that posthog-js sends from `sendBeacon`
/// or as the `data` field of a form.
fn parse_body(bytes: &[u8]) -> Option<Value> {
    if let Ok(value) = serde_json::from_slice(bytes) {
        return Some(value);
    }
    let text = std::str::from_utf8(bytes).ok()?.trim();
    let encoded = match text.split('&').find_map(|pair| pair.strip_prefix("data=")) {
        Some(data) => percent_encoding::percent_decode_str(data)
            .decode_utf8()
            .ok()?
            .into_owned(),
        None => text.to_owned(),
    };
    let decoded = base64::engine::general_purpose::STANDARD
        .decode(encoded.trim())
        .ok()?;
    serde_json::from_slice(&decoded).ok()
}

/// The request's project token and its events. The token comes from the
/// `Authorization` header (v1), the body's `api_key`, or the first event.
fn unpack(body: Value, bearer: Option<&str>) -> (Option<String>, Vec<Value>) {
    let (top, events) = match body {
        Value::Array(events) => (None, events),
        Value::Object(mut map) => {
            let top = token_in(&map);
            match map.remove("batch") {
                Some(Value::Array(events)) => (top, events),
                _ => (top, vec![Value::Object(map)]),
            }
        }
        _ => (None, Vec::new()),
    };
    let token = bearer
        .map(str::to_owned)
        .or(top)
        .or_else(|| events.first().and_then(event_token));
    (token, events)
}

fn token_in(map: &Map<String, Value>) -> Option<String> {
    ["api_key", "token"]
        .iter()
        .find_map(|key| map.get(*key).and_then(Value::as_str))
        .filter(|token| !token.is_empty())
        .map(str::to_owned)
}

/// posthog-js puts the token in `properties.token`.
fn event_token(event: &Value) -> Option<String> {
    let map = event.as_object()?;
    token_in(map).or_else(|| token_in(map.get("properties")?.as_object()?))
}

/// Maps one PostHog event to a tracker event, or `None` for an event that
/// Owlee does not keep, such as `$autocapture`, `$set` or `$identify`.
fn map_event(token: &str, event: &Value) -> Option<(EventPayload, Platform)> {
    let name = event.get("event")?.as_str()?;
    let empty = Map::new();
    let props = event
        .get("properties")
        .and_then(Value::as_object)
        .unwrap_or(&empty);
    let text = |key: &str| {
        props
            .get(key)
            .and_then(Value::as_str)
            .map(str::trim)
            .filter(|value| !value.is_empty())
            .map(str::to_owned)
    };
    let current_url = text("$current_url");
    let screen = text("$screen_name").map(|name| screen_path(&name));
    let mut payload = EventPayload {
        site: token.to_owned(),
        kind: String::new(),
        hostname: current_url.as_deref().and_then(host_of),
        url: current_url.or(screen.clone()),
        // posthog-js sends `$direct` for no referrer.
        referrer: text("$referrer").filter(|referrer| !referrer.starts_with('$')),
        title: text("title"),
        screen: screen_size(props),
        language: text("$browser_language").or_else(|| text("$locale")),
        vitals: None,
        data: None,
    };
    match name {
        "$pageview" => payload.kind = "pageview".to_owned(),
        "$screen" => {
            payload.kind = "pageview".to_owned();
            payload.url = Some(screen?);
            payload.hostname = None;
        }
        "$web_vitals" => {
            let vital = |metric: &str| {
                props
                    .get(&format!("$web_vitals_{metric}_value"))
                    .and_then(Value::as_f64)
            };
            let vitals = Vitals {
                lcp: vital("LCP"),
                inp: vital("INP"),
                cls: vital("CLS"),
                fcp: vital("FCP"),
                ttfb: None,
            };
            if [vitals.lcp, vitals.inp, vitals.cls, vitals.fcp]
                .iter()
                .all(Option::is_none)
            {
                return None;
            }
            payload.kind = "performance".to_owned();
            payload.vitals = Some(vitals);
        }
        name if name.starts_with('$') => return None,
        name => {
            payload.kind = event_type(name)?;
            let data: Map<String, Value> = props
                .iter()
                .filter(|(key, _)| {
                    !key.starts_with('$') && !matches!(key.as_str(), "token" | "distinct_id")
                })
                .map(|(key, value)| (key.clone(), value.clone()))
                .collect();
            payload.data = (!data.is_empty()).then_some(Value::Object(data));
        }
    }
    Some((payload, platform(props)))
}

/// A screen name as a path, so an app's screens show up under Pages.
fn screen_path(name: &str) -> String {
    let name = name
        .replace('%', "%25")
        .replace('?', "%3F")
        .replace('#', "%23");
    if name.starts_with('/') {
        name
    } else {
        format!("/{name}")
    }
}

fn screen_size(props: &Map<String, Value>) -> Option<String> {
    let side = |key: &str| {
        props
            .get(key)
            .and_then(Value::as_f64)
            .filter(|value| value.is_finite() && *value > 0.0 && *value < 100_000.0)
            .map(|value| value.round() as i64)
    };
    Some(format!(
        "{}x{}",
        side("$screen_width")?,
        side("$screen_height")?
    ))
}

/// A tracker event type is `[A-Za-z0-9_-]`, and PostHog names often have spaces.
fn event_type(name: &str) -> Option<String> {
    let kind: String = name
        .trim()
        .chars()
        .take(64)
        .map(|character| {
            if character.is_ascii_alphanumeric() || matches!(character, '_' | '-') {
                character
            } else {
                '_'
            }
        })
        .collect();
    (!kind.is_empty()).then_some(kind)
}

/// Mobile and server SDKs report the device, as their user agent does not
/// describe it. posthog-js (`$lib` is `web`) keeps the user agent, as the tracker
/// does, so both name an OS the same way.
fn platform(props: &Map<String, Value>) -> Platform {
    if props.get("$lib").and_then(Value::as_str) == Some("web") {
        return Platform::default();
    }
    let text = |key: &str| {
        props
            .get(key)
            .and_then(Value::as_str)
            .map(str::trim)
            .filter(|value| !value.is_empty())
            .map(|value| clip(value, 30))
    };
    Platform {
        os: text("$os_name").or_else(|| text("$os")),
        device: text("$device_type"),
    }
}

#[cfg(test)]
mod tests {
    use std::io::Write;

    use super::*;

    fn mapped(event: Value) -> Option<(EventPayload, Platform)> {
        map_event("pub_x", &event)
    }

    #[test]
    fn a_pageview_keeps_the_page_and_drops_a_direct_referrer() {
        let (payload, platform) = mapped(json!({
            "event": "$pageview",
            "properties": {
                "$current_url": "https://shop.example.com/cart?utm_source=x",
                "$referrer": "$direct",
                "$screen_width": 1440, "$screen_height": 900,
                "$browser_language": "en-US",
                "$lib": "web", "$os": "Mac OS X",
                "title": "Cart",
            }
        }))
        .unwrap();
        assert_eq!(payload.kind, "pageview");
        assert_eq!(
            payload.url.as_deref(),
            Some("https://shop.example.com/cart?utm_source=x")
        );
        assert_eq!(payload.hostname.as_deref(), Some("shop.example.com"));
        assert_eq!(payload.referrer, None);
        assert_eq!(payload.screen.as_deref(), Some("1440x900"));
        assert_eq!(payload.language.as_deref(), Some("en-US"));
        assert_eq!(payload.title.as_deref(), Some("Cart"));
        assert_eq!(platform, Platform::default());
    }

    #[test]
    fn a_screen_is_a_page_and_a_native_sdk_names_the_device() {
        let (payload, platform) = mapped(json!({
            "event": "$screen",
            "properties": {
                "$screen_name": "Settings?tab#1",
                "$lib": "posthog-ios", "$os_name": "iOS", "$device_type": "Mobile",
                "$screen_width": 393.0, "$screen_height": 852.0, "$locale": "de-DE",
            }
        }))
        .unwrap();
        assert_eq!(payload.kind, "pageview");
        let page = owlee_insights::parse_page(payload.url.as_deref().unwrap()).unwrap();
        assert_eq!(page.path, "/Settings?tab#1");
        assert_eq!(page.query, None);
        assert_eq!(payload.screen.as_deref(), Some("393x852"));
        assert_eq!(payload.language.as_deref(), Some("de-DE"));
        assert_eq!(
            platform,
            Platform {
                os: Some("iOS".into()),
                device: Some("Mobile".into())
            }
        );
        assert!(mapped(json!({ "event": "$screen", "properties": {} })).is_none());
    }

    #[test]
    fn web_vitals_become_a_performance_event() {
        let (payload, _) = mapped(json!({
            "event": "$web_vitals",
            "properties": { "$web_vitals_LCP_value": 1800.5, "$web_vitals_CLS_value": 0.02 }
        }))
        .unwrap();
        assert_eq!(payload.kind, "performance");
        let vitals = payload.vitals.unwrap();
        assert_eq!(
            (vitals.lcp, vitals.cls, vitals.inp),
            (Some(1800.5), Some(0.02), None)
        );
        assert!(mapped(json!({ "event": "$web_vitals", "properties": {} })).is_none());
    }

    #[test]
    fn a_custom_event_keeps_only_its_own_properties() {
        let (payload, _) = mapped(json!({
            "event": "plan upgraded",
            "properties": { "plan": "pro", "seats": 3, "token": "pub_x", "distinct_id": "u1", "$lib": "posthog-node" }
        }))
        .unwrap();
        assert_eq!(payload.kind, "plan_upgraded");
        assert_eq!(payload.data, Some(json!({ "plan": "pro", "seats": 3 })));
    }

    #[test]
    fn other_dollar_events_are_dropped() {
        for name in [
            "$autocapture",
            "$pageleave",
            "$set",
            "$identify",
            "$create_alias",
        ] {
            assert!(
                mapped(json!({ "event": name, "properties": {} })).is_none(),
                "{name}"
            );
        }
    }

    #[test]
    fn the_token_comes_from_the_header_the_body_or_the_first_event() {
        let batch = json!({ "api_key": "pub_a", "batch": [{ "event": "a" }, { "event": "b" }] });
        let (token, events) = unpack(batch.clone(), None);
        assert_eq!((token.as_deref(), events.len()), (Some("pub_a"), 2));
        assert_eq!(unpack(batch, Some("pub_b")).0.as_deref(), Some("pub_b"));
        let browser = json!([{ "event": "$pageview", "properties": { "token": "pub_c" } }]);
        assert_eq!(unpack(browser, None).0.as_deref(), Some("pub_c"));
        let single = json!({ "api_key": "pub_d", "event": "$pageview" });
        let (token, events) = unpack(single, None);
        assert_eq!(
            (token.as_deref(), events[0]["event"].as_str()),
            (Some("pub_d"), Some("$pageview"))
        );
    }

    #[test]
    fn bodies_can_be_base64_or_a_form_field() {
        let json = r#"[{"event":"$pageview"}]"#;
        let encoded = base64::engine::general_purpose::STANDARD.encode(json);
        assert!(parse_body(encoded.as_bytes()).is_some());
        let form = format!(
            "data={}",
            percent_encoding::utf8_percent_encode(&encoded, percent_encoding::NON_ALPHANUMERIC)
        );
        assert!(parse_body(form.as_bytes()).is_some());
        assert!(parse_body(b"not json").is_none());
        let mut gzip = flate2::write::GzEncoder::new(Vec::new(), flate2::Compression::default());
        gzip.write_all(json.as_bytes()).unwrap();
        let decoded = owlee_errors::decode_body(None, &gzip.finish().unwrap(), MAX_BODY).unwrap();
        assert!(parse_body(&decoded).is_some());
    }
}
