//! PostHog SDKs send analytics to `/api/posthog`.

use std::io::Write;

use axum::Router;
use axum::body::Body;
use axum::http::{Request, StatusCode};
use http_body_util::BodyExt;
use owlee_server::{AppState, TestSession, boot, editor_session, router, testing_config};
use serde_json::{Value, json};
use sqlx::Row;
use tower::ServiceExt;

const BROWSER: &str = "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_5) AppleWebKit/537.36 Chrome/128.0.0.0 Safari/537.36";

async fn app() -> (Router, AppState, TestSession) {
    let dir = tempfile::tempdir().unwrap();
    let state = boot(testing_config(dir.path().join("owlee.sqlite")))
        .await
        .unwrap();
    std::mem::forget(dir);
    let session = editor_session(&state).await.unwrap();
    (router(state.clone()), state, session)
}

async fn send(
    app: &Router,
    uri: &str,
    headers: &[(&str, &str)],
    body: Vec<u8>,
) -> (StatusCode, Value) {
    let mut request = Request::builder().method("POST").uri(uri);
    for (name, value) in headers {
        request = request.header(*name, *value);
    }
    let response = app
        .clone()
        .oneshot(request.body(Body::from(body)).unwrap())
        .await
        .unwrap();
    let status = response.status();
    let bytes = response.into_body().collect().await.unwrap().to_bytes();
    (
        status,
        serde_json::from_slice(&bytes).unwrap_or(Value::Null),
    )
}

async fn json_call(
    app: &Router,
    session: &TestSession,
    method: &str,
    uri: &str,
    body: Value,
) -> Value {
    let request = Request::builder()
        .method(method)
        .uri(uri)
        .header("content-type", "application/json")
        .header("cookie", &session.cookie)
        .header("x-owlee-workspace", session.workspace_id.to_string())
        .body(Body::from(body.to_string()))
        .unwrap();
    let response = app.clone().oneshot(request).await.unwrap();
    assert!(
        response.status().is_success(),
        "{uri}: {}",
        response.status()
    );
    let bytes = response.into_body().collect().await.unwrap().to_bytes();
    serde_json::from_slice(&bytes).unwrap()
}

async fn events(
    state: &AppState,
    site_id: &str,
) -> Vec<(String, Option<String>, Option<String>, Option<String>)> {
    sqlx::query(
        "SELECT event_type, pathname, os, device FROM insight_events WHERE site_id = $1 ORDER BY event_type, pathname",
    )
    .bind(site_id)
    .fetch_all(state.db.pool())
    .await
    .unwrap()
    .iter()
    .map(|row| {
        (
            row.get("event_type"),
            row.get("pathname"),
            row.get("os"),
            row.get("device"),
        )
    })
    .collect()
}

fn gzip(value: &Value) -> Vec<u8> {
    let mut encoder = flate2::write::GzEncoder::new(Vec::new(), flate2::Compression::default());
    encoder.write_all(value.to_string().as_bytes()).unwrap();
    encoder.finish().unwrap()
}

#[tokio::test]
async fn posthog_js_sends_a_gzip_batch_from_the_sites_origin() {
    let (app, state, session) = app().await;
    let site = json_call(
        &app,
        &session,
        "POST",
        "/api/sites",
        json!({"project_id": session.project_id, "name": "Shop", "domain": "shop.test"}),
    )
    .await;
    let token = site["public_id"].as_str().unwrap();
    assert_eq!(site["posthog_host"], "http://127.0.0.1/api/posthog");
    let props = |extra: Value| {
        let mut base = json!({ "token": token, "distinct_id": "$posthog_cookieless", "$lib": "web", "$current_url": "https://shop.test/cart" });
        base.as_object_mut()
            .unwrap()
            .extend(extra.as_object().unwrap().clone());
        base
    };
    let batch = json!([
        { "event": "$pageview", "properties": props(json!({})) },
        { "event": "$autocapture", "properties": props(json!({})) },
        { "event": "added to cart", "properties": props(json!({ "sku": "A1" })) },
        { "event": "$pageview", "properties": { "token": "pub_someone_else", "$current_url": "https://shop.test/x" } },
    ]);
    let headers = [
        ("content-type", "text/plain"),
        ("origin", "https://shop.test"),
        ("user-agent", BROWSER),
    ];
    let (status, body) = send(
        &app,
        "/api/posthog/e/?compression=gzip-js&ver=1.200.0",
        &headers,
        gzip(&batch),
    )
    .await;
    assert_eq!(status, StatusCode::OK, "{body}");
    assert_eq!(body["status"], 1);
    let macos = Some("macOS".to_owned());
    let desktop = Some("Desktop".to_owned());
    assert_eq!(
        events(&state, site["id"].as_str().unwrap()).await,
        vec![
            (
                "added_to_cart".to_owned(),
                Some("/cart".to_owned()),
                macos.clone(),
                desktop.clone()
            ),
            (
                "pageview".to_owned(),
                Some("/cart".to_owned()),
                macos,
                desktop
            ),
        ]
    );
    let other = [
        ("content-type", "text/plain"),
        ("origin", "https://evil.test"),
        ("user-agent", BROWSER),
    ];
    let (status, _) = send(&app, "/api/posthog/e/", &other, gzip(&batch)).await;
    assert_eq!(status, StatusCode::FORBIDDEN);
}

#[tokio::test]
async fn an_app_without_origin_needs_the_site_switch() {
    let (app, state, session) = app().await;
    let site = json_call(
        &app,
        &session,
        "POST",
        "/api/sites",
        json!({"project_id": session.project_id, "name": "App", "domain": "app.test"}),
    )
    .await;
    let site_id = site["id"].as_str().unwrap();
    let token = site["public_id"].as_str().unwrap();
    assert_eq!(site["accept_without_origin"], false);
    let batch = json!({
        "api_key": token,
        "batch": [{
            "event": "$screen",
            "distinct_id": "device-1",
            "properties": { "$screen_name": "Settings", "$lib": "posthog-android", "$os_name": "Android", "$device_type": "Tablet" }
        }]
    });
    let headers = [
        ("content-type", "application/json"),
        ("content-encoding", "gzip"),
        ("user-agent", "posthog-android/3.20.0"),
    ];
    let (status, _) = send(&app, "/api/posthog/batch", &headers, gzip(&batch)).await;
    assert_eq!(status, StatusCode::FORBIDDEN);
    let updated = json_call(
        &app,
        &session,
        "PUT",
        &format!("/api/sites/{site_id}/origin"),
        json!({ "accept_without_origin": true }),
    )
    .await;
    assert_eq!(updated["accept_without_origin"], true);
    let (status, body) = send(&app, "/api/posthog/batch", &headers, gzip(&batch)).await;
    assert_eq!(status, StatusCode::OK, "{body}");
    // Capture v1, as the iOS and Python SDKs send it, with the token in the header.
    let v1 = json!({ "created_at": "2026-12-02T10:00:00Z", "batch": [{ "event": "$screen", "properties": { "$screen_name": "Home", "$os_name": "iOS", "$device_type": "Mobile" } }] });
    let bearer = format!("Bearer {token}");
    let headers = [
        ("content-type", "application/json"),
        ("authorization", bearer.as_str()),
        ("user-agent", "posthog-ios/3.30.0"),
    ];
    let (status, body) = send(
        &app,
        "/api/posthog/i/v1/analytics/events",
        &headers,
        v1.to_string().into_bytes(),
    )
    .await;
    assert_eq!(status, StatusCode::OK, "{body}");
    assert_eq!(
        events(&state, site_id).await,
        vec![
            (
                "pageview".to_owned(),
                Some("/Home".to_owned()),
                Some("iOS".to_owned()),
                Some("Mobile".to_owned())
            ),
            (
                "pageview".to_owned(),
                Some("/Settings".to_owned()),
                Some("Android".to_owned()),
                Some("Tablet".to_owned())
            ),
        ]
    );
    let unknown = json!({ "api_key": "pub_nope", "batch": [] });
    let (status, _) = send(
        &app,
        "/api/posthog/batch/",
        &[("content-type", "application/json")],
        unknown.to_string().into_bytes(),
    )
    .await;
    assert_eq!(status.as_u16() / 100, 4);
    let (status, flags) = send(&app, "/api/posthog/flags/?v=2", &[], b"{}".to_vec()).await;
    assert_eq!(
        (status, &flags["featureFlags"]),
        (StatusCode::OK, &json!({}))
    );
}
