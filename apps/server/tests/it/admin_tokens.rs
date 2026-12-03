use axum::Router;
use axum::body::Body;
use axum::http::{Request, StatusCode};
use http_body_util::BodyExt;
use owlee_server::{AppState, TestSession, boot, editor_session, router, testing_config};
use serde_json::{Value, json};
use tower::ServiceExt;

async fn app() -> (Router, AppState) {
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join("admin-tokens.sqlite");
    let _keep = Box::leak(Box::new(dir));
    let state = boot(testing_config(path)).await.unwrap();
    (router(state.clone()), state)
}

async fn call(
    app: &Router,
    method: &str,
    uri: &str,
    body: Option<Value>,
    headers: &[(&str, String)],
) -> (StatusCode, Value) {
    let mut request = Request::builder().method(method).uri(uri);
    for (name, value) in headers {
        request = request.header(*name, value);
    }
    let body = match body {
        Some(body) => {
            request = request.header("content-type", "application/json");
            Body::from(body.to_string())
        }
        None => Body::empty(),
    };
    let response = app
        .clone()
        .oneshot(request.body(body).unwrap())
        .await
        .unwrap();
    let status = response.status();
    let bytes = response.into_body().collect().await.unwrap().to_bytes();
    let json = if bytes.is_empty() {
        Value::Null
    } else {
        serde_json::from_slice(&bytes).unwrap()
    };
    (status, json)
}

fn cookie(session: &TestSession) -> Vec<(&'static str, String)> {
    vec![
        ("cookie", session.cookie.clone()),
        ("x-owlee-workspace", session.workspace_id.to_string()),
    ]
}

fn bearer(token: &str) -> Vec<(&'static str, String)> {
    vec![("authorization", format!("Bearer {token}"))]
}

async fn create_token(app: &Router, session: &TestSession, scopes: &[&str]) -> (StatusCode, Value) {
    call(
        app,
        "POST",
        "/api/api-tokens",
        Some(json!({ "name": "Admin", "scopes": scopes, "expires_in_days": null })),
        &cookie(session),
    )
    .await
}

async fn token(app: &Router, session: &TestSession, scopes: &[&str]) -> String {
    let (status, created) = create_token(app, session, scopes).await;
    assert_eq!(status, StatusCode::CREATED, "{created}");
    created["token"].as_str().unwrap().to_owned()
}

async fn make_root(state: &AppState, session: &TestSession) {
    sqlx::query("UPDATE installation_state SET root_user_id = $1 WHERE id = 1")
        .bind(session.user_id.to_string())
        .execute(state.db.pool())
        .await
        .unwrap();
}

#[tokio::test]
async fn a_root_token_with_admin_write_opens_registration() {
    let (app, state) = app().await;
    let root = editor_session(&state).await.unwrap();
    make_root(&state, &root).await;
    let admin = token(&app, &root, &["admin:write"]).await;

    let (status, body) = call(
        &app,
        "PUT",
        "/api/admin/settings/smtp",
        Some(json!({ "host": "smtp.example.com", "port": 587, "from": "owlee@example.com" })),
        &bearer(&admin),
    )
    .await;
    assert_eq!(status, StatusCode::OK, "{body}");
    let (status, body) = call(
        &app,
        "PUT",
        "/api/admin/settings/registration",
        Some(json!({ "open": true })),
        &bearer(&admin),
    )
    .await;
    assert_eq!(status, StatusCode::OK, "{body}");
    assert_eq!(body["registration_open"], true, "{body}");

    let (status, body) = call(&app, "GET", "/api/admin/settings", None, &bearer(&admin)).await;
    assert_eq!(status, StatusCode::FORBIDDEN, "{body}");
    assert_eq!(body["code"], "missing_scope", "{body}");

    let other = token(&app, &root, &["errors:read"]).await;
    let (status, body) = call(&app, "GET", "/api/admin/users", None, &bearer(&other)).await;
    assert_eq!(status, StatusCode::FORBIDDEN, "{body}");
    assert_eq!(body["code"], "missing_scope", "{body}");
}

#[tokio::test]
async fn only_an_installation_admin_can_create_an_admin_token() {
    let (app, state) = app().await;
    let owner = editor_session(&state).await.unwrap();

    let (status, body) = create_token(&app, &owner, &["admin:read"]).await;
    assert_eq!(status, StatusCode::UNPROCESSABLE_ENTITY, "{body}");
    assert!(body["fields"]["scopes"].is_string(), "{body}");
}

#[tokio::test]
async fn an_installation_admin_token_stays_off_root_only_routes() {
    let (app, state) = app().await;
    let root = editor_session(&state).await.unwrap();
    make_root(&state, &root).await;
    let admin = editor_session(&state).await.unwrap();
    sqlx::query("UPDATE users SET installation_admin = $1 WHERE id = $2")
        .bind(true)
        .bind(admin.user_id.to_string())
        .execute(state.db.pool())
        .await
        .unwrap();
    let admin_token = token(&app, &admin, &["admin:read", "admin:write"]).await;

    let (status, body) = call(&app, "GET", "/api/admin/users", None, &bearer(&admin_token)).await;
    assert_eq!(status, StatusCode::OK, "{body}");
    let (status, body) = call(
        &app,
        "GET",
        "/api/admin/settings",
        None,
        &bearer(&admin_token),
    )
    .await;
    assert_eq!(status, StatusCode::FORBIDDEN, "{body}");
    assert_ne!(body["code"], "missing_scope", "{body}");
    let (status, body) = call(
        &app,
        "PUT",
        &format!("/api/admin/users/{}/admin", admin.user_id),
        Some(json!({ "admin": true })),
        &bearer(&admin_token),
    )
    .await;
    assert_eq!(status, StatusCode::FORBIDDEN, "{body}");
}
