//! Personal API tokens on the status and notification routes: the resource
//! limit, the role, and monitor URL secrets.

use axum::Router;
use axum::body::Body;
use axum::http::{Request, StatusCode};
use http_body_util::BodyExt;
use owlee_server::{
    AppState, TestSession, boot, editor_session, member_session, router, testing_config,
};
use serde_json::{Value, json};
use tower::ServiceExt;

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

async fn token(app: &Router, session: &TestSession, scopes: &[&str], resources: Value) -> String {
    let (status, created) = call(
        app,
        "POST",
        "/api/api-tokens",
        Some(json!({ "name": "CI", "scopes": scopes, "expires_in_days": null, "resources": resources })),
        &cookie(session),
    )
    .await;
    assert_eq!(status, StatusCode::CREATED, "{created}");
    created["token"].as_str().unwrap().to_owned()
}

fn monitor_body(project_id: &str, url: &str) -> Value {
    json!({
        "name": "API",
        "job_type": "http",
        "url": url,
        "interval_seconds": 60,
        "timeout_ms": 3000,
        "failure_threshold": 1,
        "active": false,
        "project_id": project_id,
    })
}

async fn create_monitor(app: &Router, editor: &TestSession, project_id: &str, url: &str) -> String {
    let (status, monitor) = call(
        app,
        "POST",
        "/api/monitors",
        Some(monitor_body(project_id, url)),
        &cookie(editor),
    )
    .await;
    assert_eq!(status, StatusCode::CREATED, "{monitor}");
    monitor["id"].as_str().unwrap().to_owned()
}

const ALL: [&str; 6] = [
    "status:read",
    "status:write",
    "status:delete",
    "notifications:read",
    "notifications:write",
    "notifications:delete",
];

async fn limited_tokens_stay_in_their_projects(app: &Router, state: &AppState) {
    let editor = editor_session(state).await.unwrap();
    let shop = editor.project_id.to_string();
    let (status, billing) = call(
        app,
        "POST",
        "/api/projects",
        Some(json!({ "name": "Billing" })),
        &cookie(&editor),
    )
    .await;
    assert_eq!(status, StatusCode::CREATED, "{billing}");
    let billing = billing["id"].as_str().unwrap().to_owned();
    let hidden = create_monitor(app, &editor, &shop, "https://example.com/shop").await;
    let seen = create_monitor(app, &editor, &billing, "https://example.com/billing").await;
    let token = token(
        app,
        &editor,
        &ALL[..3],
        json!({ "projects": [billing], "error_apps": [] }),
    )
    .await;
    let auth = bearer(&token);

    let (status, _) = call(app, "GET", &format!("/api/monitors/{seen}"), None, &auth).await;
    assert_eq!(status, StatusCode::OK);
    for (method, uri, body) in [
        ("GET", format!("/api/monitors/{hidden}"), None),
        (
            "POST",
            format!("/api/monitors/{hidden}/active"),
            Some(json!({ "active": false })),
        ),
        ("DELETE", format!("/api/monitors/{hidden}"), None),
    ] {
        let (status, problem) = call(app, method, &uri, body, &auth).await;
        assert_eq!(status, StatusCode::NOT_FOUND, "{method} {uri}: {problem}");
    }

    let (status, problem) = call(
        app,
        "POST",
        "/api/monitors",
        Some(monitor_body(&shop, "https://example.com/new")),
        &auth,
    )
    .await;
    assert_eq!(status, StatusCode::FORBIDDEN, "{problem}");
    assert_eq!(problem["code"], json!("resource_not_allowed"));

    let incident = |monitor_id: &str| {
        json!({
            "project_id": billing,
            "title": "Down",
            "status": "investigating",
            "impact": "minor",
            "message": "Looking",
            "monitor_id": monitor_id,
        })
    };
    let (status, problem) = call(
        app,
        "POST",
        "/api/incidents",
        Some(incident(&hidden)),
        &auth,
    )
    .await;
    assert_eq!(status, StatusCode::UNPROCESSABLE_ENTITY, "{problem}");
    let (status, created) = call(app, "POST", "/api/incidents", Some(incident(&seen)), &auth).await;
    assert_eq!(status, StatusCode::CREATED, "{created}");
}

async fn created(app: &Router, editor: &TestSession, uri: &str, body: Value) -> String {
    let (status, created) = call(app, "POST", uri, Some(body), &cookie(editor)).await;
    assert_eq!(status, StatusCode::CREATED, "{uri}: {created}");
    created["id"].as_str().unwrap().to_owned()
}

/// A cookie editor can link records of different projects. A limited token
/// sees only the links inside its limit, and no workspace-wide channels.
async fn limited_tokens_see_only_links_in_their_limit(app: &Router, state: &AppState) {
    let editor = editor_session(state).await.unwrap();
    let shop = editor.project_id.to_string();
    let billing = created(app, &editor, "/api/projects", json!({ "name": "Billing" })).await;
    let shop_monitor = create_monitor(app, &editor, &shop, "https://example.com/shop").await;
    let billing_monitor =
        create_monitor(app, &editor, &billing, "https://example.com/billing").await;
    let both = json!([shop_monitor, billing_monitor]);
    let page = |project: &str, slug: &str| json!({ "project_id": project, "title": slug, "slug": slug, "monitor_ids": both });
    let shop_page = created(app, &editor, "/api/pages", page(&shop, "shop-status")).await;
    let billing_page = created(app, &editor, "/api/pages", page(&billing, "billing-status")).await;
    let incident = |project: &str, title: &str, monitor: &str, page: &str| {
        json!({
            "project_id": project, "title": title, "status": "investigating", "impact": "minor",
            "message": "Looking", "monitor_id": monitor, "page_id": page,
        })
    };
    created(
        app,
        &editor,
        "/api/incidents",
        incident(&shop, "Shop down", &billing_monitor, &shop_page),
    )
    .await;
    let billing_incident = created(
        app,
        &editor,
        "/api/incidents",
        incident(&billing, "Billing down", &shop_monitor, &shop_page),
    )
    .await;
    created(
        app,
        &editor,
        "/api/maintenances",
        json!({
            "project_id": billing, "title": "Upgrade", "message": "Short", "page_id": shop_page,
            "monitor_ids": both, "starts_at": "2030-01-01T00:00:00.000Z", "ends_at": "2030-01-01T01:00:00.000Z",
        }),
    )
    .await;
    created(
        app,
        &editor,
        "/api/notifications",
        json!({ "name": "Ops", "provider": "webhook", "config": { "url": "https://example.com/hook" }, "monitor_ids": [billing_monitor] }),
    )
    .await;
    let token = token(
        app,
        &editor,
        &["status:read"],
        json!({ "projects": [billing], "error_apps": [] }),
    )
    .await;
    let auth = bearer(&token);

    let (status, monitor) = call(
        app,
        "GET",
        &format!("/api/monitors/{billing_monitor}"),
        None,
        &auth,
    )
    .await;
    assert_eq!(status, StatusCode::OK, "{monitor}");
    assert_eq!(
        monitor["status_pages"][0]["id"],
        json!(billing_page),
        "{monitor}"
    );
    assert_eq!(
        monitor["status_pages"].as_array().unwrap().len(),
        1,
        "{monitor}"
    );
    assert_eq!(monitor["incidents"], json!([]), "{monitor}");
    assert_eq!(monitor["open_incident_id"], Value::Null, "{monitor}");
    assert_eq!(monitor["alert_channels"], json!([]), "{monitor}");

    let (_, page) = call(
        app,
        "GET",
        &format!("/api/pages/{billing_page}"),
        None,
        &auth,
    )
    .await;
    let components: Vec<&Value> = page["components"]
        .as_array()
        .unwrap()
        .iter()
        .map(|component| &component["monitor_id"])
        .collect();
    assert_eq!(components, [&json!(billing_monitor)], "{page}");

    let (_, incident) = call(
        app,
        "GET",
        &format!("/api/incidents/{billing_incident}"),
        None,
        &auth,
    )
    .await;
    assert_eq!(incident["monitor_id"], Value::Null, "{incident}");
    assert_eq!(incident["page_id"], Value::Null, "{incident}");
    let (_, incidents) = call(app, "GET", "/api/incidents", None, &auth).await;
    assert_eq!(
        incidents["items"][0]["monitor_id"],
        Value::Null,
        "{incidents}"
    );

    let (_, maintenances) = call(app, "GET", "/api/maintenances", None, &auth).await;
    assert_eq!(maintenances[0]["page_id"], Value::Null, "{maintenances}");
    assert_eq!(
        maintenances[0]["monitor_ids"],
        json!([billing_monitor]),
        "{maintenances}"
    );
}

async fn tokens_never_see_monitor_url_secrets(app: &Router, state: &AppState) {
    let editor = editor_session(state).await.unwrap();
    let project = editor.project_id.to_string();
    let secret = "https://example.com/health?key=hunter2";
    let id = create_monitor(app, &editor, &project, secret).await;
    let token = token(app, &editor, &ALL, Value::Null).await;
    let auth = bearer(&token);

    let (status, monitor) = call(app, "GET", &format!("/api/monitors/{id}"), None, &auth).await;
    assert_eq!(status, StatusCode::OK, "{monitor}");
    assert_eq!(monitor["url"], json!("https://example.com/health"));
    let (_, list) = call(app, "GET", "/api/monitors", None, &auth).await;
    assert_eq!(list[0]["url"], json!("https://example.com/health"));

    // Sending the redacted URL back keeps the saved query string.
    let mut body = monitor_body(&project, "https://example.com/health");
    body["name"] = json!("Renamed");
    let (status, updated) = call(
        app,
        "PUT",
        &format!("/api/monitors/{id}"),
        Some(body),
        &auth,
    )
    .await;
    assert_eq!(status, StatusCode::OK, "{updated}");
    assert_eq!(updated["url"], json!("https://example.com/health"));
    let (_, seen) = call(
        app,
        "GET",
        &format!("/api/monitors/{id}"),
        None,
        &cookie(&editor),
    )
    .await;
    assert_eq!(seen["url"], json!(secret));
    assert_eq!(seen["name"], json!("Renamed"));
}

async fn member_tokens_cannot_write(app: &Router, state: &AppState) {
    let editor = editor_session(state).await.unwrap();
    let member = member_session(state, editor.workspace_id).await.unwrap();
    let role = |role: &'static str| {
        sqlx::query("UPDATE memberships SET role = $1 WHERE workspace_id = $2 AND user_id = $3")
            .bind(role)
            .bind(editor.workspace_id.to_string())
            .bind(member.user_id.to_string())
            .execute(state.db.pool())
    };
    // Write scopes need an admin at creation. The token keeps them after a demotion.
    role("admin").await.unwrap();
    let token = token(app, &member, &ALL, Value::Null).await;
    role("member").await.unwrap();

    let (status, problem) = call(
        app,
        "POST",
        "/api/monitors",
        Some(monitor_body(
            &editor.project_id.to_string(),
            "https://example.com",
        )),
        &bearer(&token),
    )
    .await;
    assert_eq!(status, StatusCode::FORBIDDEN, "{problem}");
    assert_eq!(problem["code"], json!("forbidden"));
}

/// Agents have their own product: their create and rotate return the agent's secret.
async fn agent_tokens_create_agents(app: &Router, state: &AppState) {
    let editor = editor_session(state).await.unwrap();
    let shop = editor.project_id.to_string();
    let billing = created(app, &editor, "/api/projects", json!({ "name": "Billing" })).await;
    let body = |project: &str| json!({ "project_id": project, "name": "Rack 1" });

    let status_token = token(app, &editor, &ALL, Value::Null).await;
    let (status, problem) = call(
        app,
        "POST",
        "/api/agents",
        Some(body(&shop)),
        &bearer(&status_token),
    )
    .await;
    assert_eq!(status, StatusCode::FORBIDDEN, "{problem}");
    assert_eq!(problem["code"], json!("missing_scope"));
    assert_eq!(
        problem["detail"],
        json!("This token needs the agents:write scope.")
    );

    let auth = bearer(
        &token(
            app,
            &editor,
            &["agents:read", "agents:write"],
            json!({ "projects": [billing], "error_apps": [] }),
        )
        .await,
    );
    let (status, problem) = call(app, "POST", "/api/agents", Some(body(&shop)), &auth).await;
    assert_eq!(status, StatusCode::FORBIDDEN, "{problem}");
    assert_eq!(problem["code"], json!("resource_not_allowed"));
    let (status, agent) = call(app, "POST", "/api/agents", Some(body(&billing)), &auth).await;
    assert_eq!(status, StatusCode::CREATED, "{agent}");
    let secret = agent["token"].as_str().unwrap().to_owned();
    assert!(!secret.is_empty());
    let id = agent["id"].as_str().unwrap();
    let (status, rotated) = call(
        app,
        "POST",
        &format!("/api/agents/{id}/token"),
        None,
        &auth,
    )
    .await;
    assert_eq!(status, StatusCode::OK, "{rotated}");
    assert_ne!(rotated["token"], json!(secret));
    let (status, agents) = call(app, "GET", "/api/agents", None, &auth).await;
    assert_eq!(status, StatusCode::OK, "{agents}");
    assert_eq!(agents[0]["id"], json!(id), "{agents}");
}

async fn sqlite_app() -> (Router, AppState) {
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join("owlee.sqlite");
    let _keep = Box::leak(Box::new(dir));
    let state = boot(testing_config(path)).await.unwrap();
    (router(state.clone()), state)
}

#[tokio::test]
async fn sqlite_limited_tokens_stay_in_their_projects() {
    let (app, state) = sqlite_app().await;
    limited_tokens_stay_in_their_projects(&app, &state).await;
}

#[tokio::test]
async fn sqlite_limited_tokens_see_only_links_in_their_limit() {
    let (app, state) = sqlite_app().await;
    limited_tokens_see_only_links_in_their_limit(&app, &state).await;
}

#[tokio::test]
async fn sqlite_tokens_never_see_monitor_url_secrets() {
    let (app, state) = sqlite_app().await;
    tokens_never_see_monitor_url_secrets(&app, &state).await;
}

#[tokio::test]
async fn sqlite_agent_tokens_create_agents() {
    let (app, state) = sqlite_app().await;
    agent_tokens_create_agents(&app, &state).await;
}

#[tokio::test]
async fn sqlite_member_tokens_cannot_write() {
    let (app, state) = sqlite_app().await;
    member_tokens_cannot_write(&app, &state).await;
}
