//! Roles, email links, password changes, sessions, and the origin check.

use axum::Router;
use axum::body::Body;
use axum::http::{Request, StatusCode};
use http_body_util::BodyExt;
use owlee_platform::{Id, TimestampMillis};
use owlee_server::{
    AppState, Outbox, boot, initialize_setup_token, member_session, permit_signup, router,
    testing_config,
};
use serde_json::{Value, json};
use sqlx::Row;
use tower::ServiceExt;

const PASSWORD: &str = "correct-horse-battery";
const ORIGIN: &str = "http://127.0.0.1";

struct Hit {
    status: StatusCode,
    body: Value,
    /// `name=value` of the session cookie the response set, if any.
    cookie: Option<String>,
    set_cookie: Vec<String>,
}

struct App {
    router: Router,
    state: AppState,
    outbox: Outbox,
    root: String,
    /// The workspace setup made for root, and its "Default" project.
    workspace: String,
    project: String,
}

impl App {
    fn scope(&self) -> [(&'static str, &str); 1] {
        [("x-owlee-workspace", self.workspace.as_str())]
    }

    /// A read-only member of root's workspace.
    async fn member(&self) -> String {
        let workspace = self.workspace.parse().unwrap();
        member_session(&self.state, workspace).await.unwrap().cookie
    }
}

async fn app() -> App {
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join("auth.sqlite");
    let _keep = Box::leak(Box::new(dir));
    let mut state = boot(testing_config(path)).await.unwrap();
    let outbox = Outbox::default();
    state.outbox = Some(outbox.clone());
    let token = initialize_setup_token(&state.db, TimestampMillis::now())
        .await
        .unwrap()
        .expect("setup token")
        .token;
    let router = router(state.clone());
    let hit = call(
        &router,
        "POST",
        "/api/setup/complete",
        Some(json!({
            "token": token,
            "email": "root@coollabs.io",
            "password": PASSWORD,
            "display_name": "Root"
        })),
        None,
        &[],
    )
    .await;
    assert_eq!(hit.status, StatusCode::CREATED, "{}", hit.body);
    permit_signup(&state.db).await.unwrap();
    let root = hit.cookie.expect("root session");
    let workspace = hit.body["workspaces"][0]["id"]
        .as_str()
        .expect("setup workspace")
        .to_owned();
    let projects = call(
        &router,
        "GET",
        "/api/projects",
        None,
        Some(&root),
        &[("x-owlee-workspace", workspace.as_str())],
    )
    .await;
    let project = projects.body[0]["id"]
        .as_str()
        .expect("default project")
        .to_owned();
    App {
        router,
        state,
        outbox,
        root,
        workspace,
        project,
    }
}

async fn call(
    app: &Router,
    method: &str,
    uri: &str,
    body: Option<Value>,
    cookie: Option<&str>,
    headers: &[(&str, &str)],
) -> Hit {
    let mut request = Request::builder().method(method).uri(uri);
    if body.is_some() {
        request = request.header("content-type", "application/json");
    }
    if let Some(cookie) = cookie {
        request = request.header("cookie", cookie);
    }
    for (name, value) in headers {
        request = request.header(*name, *value);
    }
    let response = app
        .clone()
        .oneshot(
            request
                .body(Body::from(
                    body.map(|value| value.to_string()).unwrap_or_default(),
                ))
                .unwrap(),
        )
        .await
        .unwrap();
    let status = response.status();
    let set_cookie: Vec<String> = response
        .headers()
        .get_all("set-cookie")
        .iter()
        .filter_map(|value| value.to_str().ok())
        .map(str::to_owned)
        .collect();
    let cookie = set_cookie
        .iter()
        .filter_map(|value| value.split(';').next())
        .find(|pair| pair.starts_with("owlee_session=") && pair.len() > "owlee_session=".len())
        .map(str::to_owned);
    let bytes = response.into_body().collect().await.unwrap().to_bytes();
    let body = serde_json::from_slice(&bytes).unwrap_or(Value::Null);
    Hit {
        status,
        body,
        cookie,
        set_cookie,
    }
}

fn mails(outbox: &Outbox) -> Vec<owlee_server::SentMail> {
    outbox.lock().unwrap().clone()
}

fn link_token(text: &str) -> String {
    text.split("token=")
        .nth(1)
        .and_then(|rest| rest.split_whitespace().next())
        .expect("link in mail")
        .to_owned()
}

async fn register(app: &App, email: &str) -> (Value, String) {
    let asked = call(
        &app.router,
        "POST",
        "/api/auth/register",
        Some(json!({ "email": email })),
        None,
        &[],
    )
    .await;
    assert_eq!(asked.status, StatusCode::ACCEPTED, "{}", asked.body);
    let mail = mails(&app.outbox).pop().expect("register mail");
    let done = call(
        &app.router,
        "POST",
        "/api/auth/register/complete",
        Some(json!({
            "token": link_token(&mail.text),
            "password": PASSWORD,
            "display_name": "Member"
        })),
        None,
        &[],
    )
    .await;
    assert_eq!(done.status, StatusCode::CREATED, "{}", done.body);
    (done.body, done.cookie.expect("member session"))
}

async fn login(app: &App, email: &str, password: &str) -> Hit {
    call(
        &app.router,
        "POST",
        "/api/auth/login",
        Some(json!({ "email": email, "password": password })),
        None,
        &[],
    )
    .await
}

#[tokio::test]
async fn members_get_403_on_every_mutating_route_and_still_read() {
    let app = app().await;
    let member = app.member().await;
    let id = Id::new().to_string();
    let project = app.project.as_str();
    let monitor = json!({"project_id": project, "name": "API", "job_type": "http", "url": "https://example.com"});
    let page =
        json!({"project_id": project, "title": "Status", "slug": "status", "monitor_ids": []});
    let incident = json!({"project_id": project, "title": "Down", "status": "investigating", "impact": "minor", "message": "Looking"});
    let update = json!({"status": "resolved", "message": "Fixed"});
    let maintenance = json!({
        "project_id": project, "title": "Upgrade", "message": "Short", "page_id": id, "monitor_ids": [],
        "starts_at": "2026-12-01T00:00:00.000Z", "ends_at": "2026-12-01T01:00:00.000Z"
    });
    let channel = json!({"name": "Ops", "provider": "webhook", "config": {}, "monitor_ids": []});
    let public = json!({"enabled": true, "slug": "share", "threshold": 0, "sections": []});
    let host = json!({"hostname": "go.example.com"});
    let link = json!({"project_id": project, "host_id": id, "slug": "x", "destination": "https://example.com"});
    let quota = json!({"daily_quota": 10});
    let routes: Vec<(&str, String, Option<Value>)> = vec![
        ("POST", "/api/monitors".into(), Some(monitor.clone())),
        ("PUT", format!("/api/monitors/{id}"), Some(monitor)),
        ("DELETE", format!("/api/monitors/{id}"), None),
        ("POST", format!("/api/monitors/{id}/checks"), None),
        (
            "POST",
            format!("/api/monitors/{id}/active"),
            Some(json!({"active": false})),
        ),
        (
            "POST",
            "/api/agents".into(),
            Some(json!({"project_id": project, "name": "edge"})),
        ),
        ("DELETE", format!("/api/agents/{id}"), None),
        ("POST", format!("/api/agents/{id}/token"), None),
        ("POST", "/api/pages".into(), Some(page.clone())),
        ("PUT", format!("/api/pages/{id}"), Some(page)),
        ("DELETE", format!("/api/pages/{id}"), None),
        ("POST", "/api/incidents".into(), Some(incident)),
        ("DELETE", format!("/api/incidents/{id}"), None),
        (
            "PUT",
            format!("/api/incidents/{id}"),
            Some(json!({"title": "Down", "impact": "minor"})),
        ),
        (
            "PUT",
            format!("/api/incidents/{id}/updates/{id}"),
            Some(json!({"message": "Looking"})),
        ),
        ("POST", format!("/api/incidents/{id}/updates"), Some(update)),
        (
            "POST",
            "/api/maintenances".into(),
            Some(maintenance.clone()),
        ),
        ("PUT", format!("/api/maintenances/{id}"), Some(maintenance)),
        ("DELETE", format!("/api/maintenances/{id}"), None),
        ("POST", "/api/notifications".into(), Some(channel.clone())),
        ("PUT", format!("/api/notifications/{id}"), Some(channel)),
        ("DELETE", format!("/api/notifications/{id}"), None),
        ("POST", format!("/api/notifications/{id}/test"), None),
        (
            "POST",
            "/api/sites".into(),
            Some(json!({"project_id": project, "name": "Site", "domain": "example.com"})),
        ),
        (
            "PUT",
            format!("/api/sites/{id}"),
            Some(json!({"name": "Site", "domain": "example.com"})),
        ),
        ("DELETE", format!("/api/sites/{id}"), None),
        ("PUT", format!("/api/sites/{id}/quota"), Some(quota.clone())),
        ("DELETE", format!("/api/sites/{id}/analytics"), None),
        (
            "PUT",
            format!("/api/sites/{id}/public"),
            Some(public.clone()),
        ),
        (
            "POST",
            "/api/domains".into(),
            Some(json!({"domain": "example.com"})),
        ),
        ("POST", format!("/api/domains/{id}/verify"), None),
        ("DELETE", format!("/api/domains/{id}"), None),
        ("POST", "/api/link-hosts".into(), Some(host.clone())),
        ("PUT", format!("/api/link-hosts/{id}"), Some(host)),
        ("DELETE", format!("/api/link-hosts/{id}"), None),
        ("POST", "/api/links".into(), Some(link.clone())),
        ("PUT", format!("/api/links/{id}"), Some(link)),
        ("DELETE", format!("/api/links/{id}"), None),
        ("PUT", format!("/api/links/{id}/public"), Some(public)),
        (
            "POST",
            "/api/error-apps".into(),
            Some(json!({"project_id": project, "name": "App", "platform": "php"})),
        ),
        ("DELETE", format!("/api/error-apps/{id}"), None),
        ("PUT", format!("/api/error-apps/{id}/quota"), Some(quota)),
        (
            "POST",
            "/api/error-issues/bulk".into(),
            Some(json!({"ids": [id], "status": "resolved"})),
        ),
        (
            "PATCH",
            format!("/api/error-issues/{id}"),
            Some(json!({"status": "resolved"})),
        ),
        (
            "PUT",
            "/api/admin/settings/registration".into(),
            Some(json!({"open": false})),
        ),
        (
            "PUT",
            "/api/admin/settings/quotas".into(),
            Some(json!({"error_daily": 1, "analytics_daily": 1})),
        ),
        (
            "PUT",
            "/api/admin/settings/smtp".into(),
            Some(json!({"host": "smtp.example.com", "from": "a@example.com"})),
        ),
        ("DELETE", "/api/admin/settings/smtp".into(), None),
        (
            "PUT",
            format!("/api/admin/users/{id}/admin"),
            Some(json!({"admin": true})),
        ),
        ("GET", "/api/notifications".into(), None),
        ("GET", "/api/admin/users".into(), None),
    ];
    let mut allowed = Vec::new();
    for (method, path, body) in &routes {
        let hit = call(
            &app.router,
            method,
            path,
            body.clone(),
            Some(&member),
            &app.scope(),
        )
        .await;
        if hit.status != StatusCode::FORBIDDEN {
            allowed.push(format!("{method} {path} -> {} {}", hit.status, hit.body));
        }
    }
    assert!(
        allowed.is_empty(),
        "members reached:\n{}",
        allowed.join("\n")
    );

    let agent = json!({"project_id": project, "name": "edge"});
    let denied = call(
        &app.router,
        "POST",
        "/api/agents",
        Some(agent.clone()),
        Some(&member),
        &app.scope(),
    )
    .await;
    assert_eq!(
        denied.body["detail"],
        "Only a workspace admin can change this."
    );
    let unread = call(
        &app.router,
        "GET",
        "/api/notifications",
        None,
        Some(&member),
        &app.scope(),
    )
    .await;
    assert_eq!(unread.status, StatusCode::FORBIDDEN);
    assert_eq!(
        unread.body["detail"],
        "Only a workspace admin can see this."
    );
    for path in [
        "/api/monitors",
        "/api/overview",
        "/api/agents",
        "/api/pages",
        "/api/incidents",
        "/api/maintenances",
        "/api/sites",
        "/api/error-apps",
        "/api/auth/sessions",
    ] {
        let hit = call(&app.router, "GET", path, None, Some(&member), &app.scope()).await;
        assert_eq!(hit.status, StatusCode::OK, "{path} {}", hit.body);
    }
    let created = call(
        &app.router,
        "POST",
        "/api/agents",
        Some(agent),
        Some(&app.root),
        &app.scope(),
    )
    .await;
    assert_eq!(created.status, StatusCode::CREATED, "{}", created.body);
}

#[tokio::test]
async fn members_read_monitors_without_request_headers_or_body() {
    let app = app().await;
    let member = app.member().await;
    let created = call(
        &app.router,
        "POST",
        "/api/monitors",
        Some(json!({
            "project_id": app.project,
            "name": "API", "job_type": "http", "url": "https://example.com/health?api_key=abc", "method": "POST",
            "headers": [{"name": "Authorization", "value": "Bearer secret"}],
            "body": "{\"token\":\"secret\"}"
        })),
        Some(&app.root),
        &app.scope(),
    )
    .await;
    assert_eq!(created.status, StatusCode::CREATED, "{}", created.body);
    let id = created.body["id"].as_str().expect("monitor id").to_owned();
    let detail = format!("/api/monitors/{id}");

    let admin = call(
        &app.router,
        "GET",
        &detail,
        None,
        Some(&app.root),
        &app.scope(),
    )
    .await;
    assert_eq!(
        admin.body["headers"],
        json!([{"name": "Authorization", "has_value": true}])
    );
    assert_eq!(admin.body["has_body"], true);
    assert_eq!(admin.body["url"], "https://example.com/health?api_key=abc");

    let seen = call(
        &app.router,
        "GET",
        &detail,
        None,
        Some(&member),
        &app.scope(),
    )
    .await;
    assert_eq!(seen.status, StatusCode::OK, "{}", seen.body);
    assert_eq!(seen.body["headers"], json!([]));
    assert_eq!(seen.body["has_body"], false);
    assert_eq!(seen.body["url"], "https://example.com/health");
    let list = call(
        &app.router,
        "GET",
        "/api/monitors",
        None,
        Some(&member),
        &app.scope(),
    )
    .await;
    assert_eq!(list.body[0]["headers"], json!([]));
    assert_eq!(list.body[0]["has_body"], false);
    assert_eq!(list.body[0]["url"], "https://example.com/health");
    let overview = call(
        &app.router,
        "GET",
        "/api/overview",
        None,
        Some(&member),
        &app.scope(),
    )
    .await;
    assert_eq!(overview.body["monitors"][0]["headers"], json!([]));
    assert_eq!(overview.body["monitors"][0]["has_body"], false);
}

#[tokio::test]
async fn register_sends_a_single_use_link_and_answers_the_same_for_taken_emails() {
    let app = app().await;
    let asked = call(
        &app.router,
        "POST",
        "/api/auth/register",
        Some(json!({"email": " New@Coollabs.io "})),
        None,
        &[],
    )
    .await;
    assert_eq!(asked.status, StatusCode::ACCEPTED);
    assert_eq!(asked.body, json!({}));
    assert!(asked.cookie.is_none());
    let mail = mails(&app.outbox).pop().unwrap();
    assert_eq!(mail.to, "new@coollabs.io");
    assert_eq!(mail.subject, "Finish creating your Owlee account");
    assert!(
        mail.text
            .contains("http://127.0.0.1/register/complete?token="),
        "{}",
        mail.text
    );
    let token = link_token(&mail.text);

    let stored: i64 = sqlx::query("SELECT COUNT(*) AS n FROM email_tokens WHERE token_hash = $1")
        .bind(&token)
        .fetch_one(app.state.db.pool())
        .await
        .unwrap()
        .try_get("n")
        .unwrap();
    assert_eq!(stored, 0, "the raw token is not stored");

    let weak = call(
        &app.router,
        "POST",
        "/api/auth/register/complete",
        Some(json!({"token": token, "password": "short"})),
        None,
        &[],
    )
    .await;
    assert_eq!(weak.status, StatusCode::UNPROCESSABLE_ENTITY);
    assert!(weak.body["fields"]["password"].is_string(), "{}", weak.body);

    let done = call(
        &app.router,
        "POST",
        "/api/auth/register/complete",
        Some(json!({"token": token, "password": PASSWORD})),
        None,
        &[],
    )
    .await;
    assert_eq!(done.status, StatusCode::CREATED, "{}", done.body);
    assert_eq!(done.body["email"], "new@coollabs.io");
    assert_eq!(done.body["display_name"], "new");
    assert_eq!(
        done.body["workspaces"],
        json!([]),
        "register makes no workspace"
    );
    assert_eq!(done.body["installation_admin"], false);
    let session = done
        .set_cookie
        .iter()
        .find(|value| value.starts_with("owlee_session="))
        .unwrap();
    assert!(session.contains("Max-Age=7776000"), "{session}");

    let again = call(
        &app.router,
        "POST",
        "/api/auth/register/complete",
        Some(json!({"token": token, "password": PASSWORD})),
        None,
        &[],
    )
    .await;
    assert_eq!(again.status, StatusCode::UNPROCESSABLE_ENTITY);
    assert_eq!(
        again.body["fields"]["token"],
        "This link is invalid or has expired. Ask for a new one."
    );

    let taken = call(
        &app.router,
        "POST",
        "/api/auth/register",
        Some(json!({"email": "new@coollabs.io"})),
        None,
        &[],
    )
    .await;
    assert_eq!(taken.status, asked.status);
    assert_eq!(taken.body, asked.body);
    let mail = mails(&app.outbox).pop().unwrap();
    assert_eq!(mail.subject, "You already have an Owlee account");
    assert!(!mail.text.contains("token="), "{}", mail.text);
    assert!(
        mail.text.contains("http://127.0.0.1/forgot-password"),
        "{}",
        mail.text
    );

    let old_shape = call(
        &app.router,
        "POST",
        "/api/auth/register",
        Some(json!({"email": "x@coollabs.io", "password": PASSWORD})),
        None,
        &[],
    )
    .await;
    assert_eq!(old_shape.status, StatusCode::ACCEPTED);
    assert!(old_shape.cookie.is_none(), "one-step registration is gone");
}

#[tokio::test]
async fn register_mails_stop_after_three_an_hour_per_address() {
    let app = app().await;
    for _ in 0..4 {
        let hit = call(
            &app.router,
            "POST",
            "/api/auth/register",
            Some(json!({"email": "flood@coollabs.io"})),
            None,
            &[],
        )
        .await;
        assert_eq!(hit.status, StatusCode::ACCEPTED);
    }
    assert_eq!(mails(&app.outbox).len(), 3);
}

#[tokio::test]
async fn recovery_sets_the_password_and_signs_out_every_session() {
    let app = app().await;
    let (_, first) = register(&app, "member@coollabs.io").await;
    let second = login(&app, "member@coollabs.io", PASSWORD)
        .await
        .cookie
        .unwrap();

    let unknown = call(
        &app.router,
        "POST",
        "/api/auth/recovery",
        Some(json!({"email": "nobody@coollabs.io"})),
        None,
        &[],
    )
    .await;
    assert_eq!(unknown.status, StatusCode::ACCEPTED);
    assert_eq!(unknown.body, json!({}));
    let before = mails(&app.outbox).len();
    let known = call(
        &app.router,
        "POST",
        "/api/auth/recovery",
        Some(json!({"email": "member@coollabs.io"})),
        None,
        &[],
    )
    .await;
    assert_eq!(known.status, unknown.status);
    assert_eq!(known.body, unknown.body);
    let sent = mails(&app.outbox);
    assert_eq!(sent.len(), before + 1, "only the known address gets mail");
    let mail = sent.last().unwrap();
    assert_eq!(mail.subject, "Reset your Owlee password");
    assert!(
        mail.text.contains("http://127.0.0.1/reset-password?token="),
        "{}",
        mail.text
    );

    let reset = call(
        &app.router,
        "POST",
        "/api/auth/recovery/complete",
        Some(json!({"token": link_token(&mail.text), "password": "a-brand-new-passphrase"})),
        None,
        &[],
    )
    .await;
    assert_eq!(reset.status, StatusCode::OK, "{}", reset.body);
    assert_eq!(reset.body["email"], "member@coollabs.io");
    let fresh = reset.cookie.expect("new session");

    for old in [&first, &second] {
        let hit = call(&app.router, "GET", "/api/auth/me", None, Some(old), &[]).await;
        assert_eq!(hit.status, StatusCode::UNAUTHORIZED);
    }
    let me = call(&app.router, "GET", "/api/auth/me", None, Some(&fresh), &[]).await;
    assert_eq!(me.status, StatusCode::OK);
    assert_eq!(
        login(&app, "member@coollabs.io", PASSWORD).await.status,
        StatusCode::UNAUTHORIZED
    );
    assert_eq!(
        login(&app, "member@coollabs.io", "a-brand-new-passphrase")
            .await
            .status,
        StatusCode::OK
    );

    let reused = call(
        &app.router,
        "POST",
        "/api/auth/recovery/complete",
        Some(json!({"token": link_token(&mail.text), "password": "another-new-passphrase"})),
        None,
        &[],
    )
    .await;
    assert_eq!(reused.status, StatusCode::UNPROCESSABLE_ENTITY);
    assert!(reused.body["fields"]["token"].is_string());
}

#[tokio::test]
async fn changing_the_password_keeps_this_session_and_ends_the_others() {
    let app = app().await;
    let (_, current) = register(&app, "member@coollabs.io").await;
    let other = login(&app, "member@coollabs.io", PASSWORD)
        .await
        .cookie
        .unwrap();

    let wrong = call(
        &app.router,
        "POST",
        "/api/auth/password",
        Some(json!({"current_password": "not-my-password", "new_password": "a-brand-new-passphrase"})),
        Some(&current),
        &[],
    )
    .await;
    assert_eq!(wrong.status, StatusCode::UNPROCESSABLE_ENTITY);
    assert_eq!(
        wrong.body["fields"]["current_password"],
        "The current password is wrong."
    );

    let common = call(
        &app.router,
        "POST",
        "/api/auth/password",
        Some(json!({"current_password": PASSWORD, "new_password": "ChangeMe1234"})),
        Some(&current),
        &[],
    )
    .await;
    assert_eq!(common.status, StatusCode::UNPROCESSABLE_ENTITY);
    assert_eq!(
        common.body["fields"]["new_password"],
        "password is too common"
    );

    let changed = call(
        &app.router,
        "POST",
        "/api/auth/password",
        Some(json!({"current_password": PASSWORD, "new_password": "a-brand-new-passphrase"})),
        Some(&current),
        &[],
    )
    .await;
    assert_eq!(changed.status, StatusCode::NO_CONTENT, "{}", changed.body);
    assert_eq!(
        call(
            &app.router,
            "GET",
            "/api/auth/me",
            None,
            Some(&current),
            &[]
        )
        .await
        .status,
        StatusCode::OK
    );
    assert_eq!(
        call(&app.router, "GET", "/api/auth/me", None, Some(&other), &[])
            .await
            .status,
        StatusCode::UNAUTHORIZED
    );
    assert_eq!(
        login(&app, "member@coollabs.io", "a-brand-new-passphrase")
            .await
            .status,
        StatusCode::OK
    );
}

#[tokio::test]
async fn sessions_list_and_revoke_only_the_callers_own() {
    let app = app().await;
    let (_, member) = register(&app, "member@coollabs.io").await;
    let other = login(&app, "member@coollabs.io", PASSWORD)
        .await
        .cookie
        .unwrap();

    let listed = call(
        &app.router,
        "GET",
        "/api/auth/sessions",
        None,
        Some(&member),
        &[],
    )
    .await;
    assert_eq!(listed.status, StatusCode::OK);
    let sessions = listed.body.as_array().unwrap();
    assert_eq!(sessions.len(), 2);
    assert_eq!(
        sessions
            .iter()
            .filter(|session| session["current"] == true)
            .count(),
        1
    );
    let current_id = sessions.iter().find(|s| s["current"] == true).unwrap()["id"]
        .as_str()
        .unwrap()
        .to_owned();
    let other_id = sessions.iter().find(|s| s["current"] == false).unwrap()["id"]
        .as_str()
        .unwrap()
        .to_owned();

    let root_sessions = call(
        &app.router,
        "GET",
        "/api/auth/sessions",
        None,
        Some(&app.root),
        &[],
    )
    .await;
    let root_id = root_sessions.body[0]["id"].as_str().unwrap().to_owned();
    let stolen = call(
        &app.router,
        "DELETE",
        &format!("/api/auth/sessions/{root_id}"),
        None,
        Some(&member),
        &[],
    )
    .await;
    assert_eq!(stolen.status, StatusCode::NOT_FOUND);
    assert_eq!(
        call(
            &app.router,
            "GET",
            "/api/auth/me",
            None,
            Some(&app.root),
            &[]
        )
        .await
        .status,
        StatusCode::OK
    );

    let revoked = call(
        &app.router,
        "DELETE",
        &format!("/api/auth/sessions/{other_id}"),
        None,
        Some(&member),
        &[],
    )
    .await;
    assert_eq!(revoked.status, StatusCode::NO_CONTENT);
    assert!(revoked.set_cookie.is_empty(), "{:?}", revoked.set_cookie);
    assert_eq!(
        call(&app.router, "GET", "/api/auth/me", None, Some(&other), &[])
            .await
            .status,
        StatusCode::UNAUTHORIZED
    );

    let own = call(
        &app.router,
        "DELETE",
        &format!("/api/auth/sessions/{current_id}"),
        None,
        Some(&member),
        &[],
    )
    .await;
    assert_eq!(own.status, StatusCode::NO_CONTENT);
    assert!(
        own.set_cookie
            .iter()
            .any(|value| value.starts_with("owlee_session=;")),
        "{:?}",
        own.set_cookie
    );
    assert_eq!(
        call(&app.router, "GET", "/api/auth/me", None, Some(&member), &[])
            .await
            .status,
        StatusCode::UNAUTHORIZED
    );
}

#[tokio::test]
async fn cookie_routes_refuse_other_origins_and_ingest_does_not() {
    let app = app().await;
    let agent = Some(json!({"project_id": app.project, "name": "edge"}));
    let scope = app.scope()[0];
    let foreign = call(
        &app.router,
        "POST",
        "/api/agents",
        agent.clone(),
        Some(&app.root),
        &[scope, ("origin", "https://evil.example")],
    )
    .await;
    assert_eq!(foreign.status, StatusCode::FORBIDDEN);
    assert_eq!(
        foreign.body["detail"],
        format!(
            "This request came from the origin https://evil.example, but Owlee accepts changes only from {ORIGIN}. \
             Open Owlee at {ORIGIN}, or set OWLEE_PUBLIC_ORIGIN to the address in the browser."
        )
    );
    let cross = call(
        &app.router,
        "POST",
        "/api/agents",
        agent.clone(),
        Some(&app.root),
        &[scope, ("sec-fetch-site", "cross-site")],
    )
    .await;
    assert_eq!(cross.status, StatusCode::FORBIDDEN);
    assert_eq!(
        cross.body["detail"],
        format!(
            "This request came from another site (Sec-Fetch-Site: cross-site), but Owlee accepts changes only from {ORIGIN}. \
             Open Owlee at {ORIGIN}, or set OWLEE_PUBLIC_ORIGIN to the address in the browser."
        )
    );
    let login_elsewhere = call(
        &app.router,
        "POST",
        "/api/auth/login",
        Some(json!({"email": "root@coollabs.io", "password": PASSWORD})),
        None,
        &[("origin", "https://evil.example")],
    )
    .await;
    assert_eq!(login_elsewhere.status, StatusCode::FORBIDDEN);
    let same = call(
        &app.router,
        "POST",
        "/api/agents",
        agent,
        Some(&app.root),
        &[scope, ("origin", ORIGIN), ("sec-fetch-site", "same-origin")],
    )
    .await;
    assert_eq!(same.status, StatusCode::CREATED, "{}", same.body);
    let read = call(
        &app.router,
        "GET",
        "/api/agents",
        None,
        Some(&app.root),
        &[scope, ("origin", "https://evil.example")],
    )
    .await;
    assert_eq!(read.status, StatusCode::OK);

    let project = call(
        &app.router,
        "POST",
        "/api/error-apps",
        Some(json!({"project_id": app.project, "name": "App", "platform": "php"})),
        Some(&app.root),
        &[scope],
    )
    .await;
    assert_eq!(project.status, StatusCode::OK, "{}", project.body);
    let id = project.body["id"].as_str().unwrap();
    let key = project.body["publicKey"].as_str().unwrap();
    let auth = format!("Sentry sentry_key={key}, sentry_version=7");
    let ingest = call(
        &app.router,
        "POST",
        &format!("/api/{id}/store/"),
        Some(json!({"event_id": "0123456789abcdef0123456789abcdef", "message": "boom", "platform": "php"})),
        None,
        &[("origin", "https://shop.example"), ("sec-fetch-site", "cross-site"), ("authorization", &auth)],
    )
    .await;
    assert_eq!(ingest.status, StatusCode::OK, "{}", ingest.body);
}

#[tokio::test]
async fn smtp_password_is_sealed_in_the_database() {
    let app = app().await;
    let saved = call(
        &app.router,
        "PUT",
        "/api/admin/settings/smtp",
        Some(json!({"host": "smtp.example.com", "password": "secret-pass", "from": "status@example.com"})),
        Some(&app.root),
        &[],
    )
    .await;
    assert_eq!(saved.status, StatusCode::OK, "{}", saved.body);
    assert_eq!(saved.body["smtp"]["has_password"], true);
    let stored: String = sqlx::query("SELECT smtp_password FROM instance_settings WHERE id = 1")
        .fetch_one(app.state.db.pool())
        .await
        .unwrap()
        .try_get("smtp_password")
        .unwrap();
    assert!(stored.starts_with("v1:"), "{stored}");
    assert!(!stored.contains("secret-pass"));

    sqlx::query("UPDATE instance_settings SET smtp_password = 'old-plaintext' WHERE id = 1")
        .execute(app.state.db.pool())
        .await
        .unwrap();
    let settings = call(
        &app.router,
        "GET",
        "/api/admin/settings",
        None,
        Some(&app.root),
        &[],
    )
    .await;
    assert_eq!(
        settings.body["smtp"]["has_password"], false,
        "plaintext is not used"
    );
}

#[tokio::test]
async fn a_wrong_link_token_costs_no_password_hash() {
    let app = app().await;
    register(&app, "member@coollabs.io").await;
    call(
        &app.router,
        "POST",
        "/api/auth/recovery",
        Some(json!({"email": "member@coollabs.io"})),
        None,
        &[],
    )
    .await;
    let token = link_token(&mails(&app.outbox).last().unwrap().text);
    // With no permits, a request that reaches the hash fails on the password.
    app.state.hash_permits.close();

    for uri in ["/api/auth/register/complete", "/api/auth/recovery/complete"] {
        let wrong = call(
            &app.router,
            "POST",
            uri,
            Some(json!({"token": "not-a-token", "password": PASSWORD})),
            None,
            &[],
        )
        .await;
        assert_eq!(wrong.status, StatusCode::UNPROCESSABLE_ENTITY, "{uri}");
        assert_eq!(
            wrong.body["fields"],
            json!({"token": "This link is invalid or has expired. Ask for a new one."}),
            "{uri}"
        );
    }

    let failed = call(
        &app.router,
        "POST",
        "/api/auth/recovery/complete",
        Some(json!({"token": token, "password": PASSWORD})),
        None,
        &[],
    )
    .await;
    assert_eq!(
        failed.body["fields"],
        json!({"password": "password hashing failed"})
    );
    let unused: i64 = sqlx::query(
        "SELECT COUNT(*) AS n FROM email_tokens WHERE purpose = 'recovery' AND used_at IS NULL",
    )
    .fetch_one(app.state.db.pool())
    .await
    .unwrap()
    .get("n");
    assert_eq!(unused, 1, "a hash that fails leaves the link working");
}

async fn login_from(app: &App, peer: &str, password: &str) -> StatusCode {
    let mut request = Request::builder()
        .method("POST")
        .uri("/api/auth/login")
        .header("content-type", "application/json")
        .body(Body::from(
            json!({"email": "root@coollabs.io", "password": password}).to_string(),
        ))
        .unwrap();
    let peer: std::net::IpAddr = peer.parse().unwrap();
    request
        .extensions_mut()
        .insert(axum::extract::ConnectInfo(std::net::SocketAddr::new(
            peer, 4000,
        )));
    app.router.clone().oneshot(request).await.unwrap().status()
}

#[tokio::test]
async fn wrong_passwords_lock_one_address_and_not_the_account() {
    let app = app().await;
    let attacker = "203.0.113.1";
    // Sent together: each attempt takes its token before the hash.
    let attempts = (0..8).map(|_| login_from(&app, attacker, "wrong-password-1"));
    let mut statuses: Vec<u16> = futures_util::future::join_all(attempts)
        .await
        .into_iter()
        .map(|status| status.as_u16())
        .collect();
    statuses.sort_unstable();
    assert_eq!(statuses, [401, 401, 401, 401, 401, 429, 429, 429]);

    assert_eq!(
        login_from(&app, attacker, PASSWORD).await,
        StatusCode::TOO_MANY_REQUESTS,
        "the address that guessed stays locked"
    );
    assert_eq!(
        login_from(&app, "203.0.113.2", PASSWORD).await,
        StatusCode::OK,
        "the owner signs in from another address"
    );
}

#[tokio::test]
async fn a_json_body_over_512_kib_is_refused() {
    let app = app().await;
    let post = |uri: &'static str, bytes: usize| {
        let body = json!({"email": "root@coollabs.io", "password": "p".repeat(bytes)});
        call(&app.router, "POST", uri, Some(body), None, &[])
    };
    assert_eq!(
        post("/api/auth/login", 512 * 1024).await.status,
        StatusCode::PAYLOAD_TOO_LARGE
    );
    assert_eq!(
        post("/api/agent/results", 512 * 1024).await.status,
        StatusCode::PAYLOAD_TOO_LARGE
    );
    assert_eq!(
        post("/api/auth/login", 400 * 1024).await.status,
        StatusCode::UNAUTHORIZED
    );
}

async fn me(app: &App, cookie: &str) -> Hit {
    call(&app.router, "GET", "/api/auth/me", None, Some(cookie), &[]).await
}

async fn create_user(app: &App, by: &str, email: &str) -> Hit {
    call(
        &app.router,
        "POST",
        "/api/admin/users",
        Some(json!({ "email": email, "password": PASSWORD, "display_name": "Made" })),
        Some(by),
        &[],
    )
    .await
}

#[tokio::test]
async fn a_disabled_account_cannot_sign_in_and_its_sessions_stop_working() {
    let app = app().await;
    let created = create_user(&app, &app.root, "made@coollabs.io").await;
    assert_eq!(created.status, StatusCode::CREATED, "{}", created.body);
    assert_eq!(created.body["email"], "made@coollabs.io");
    assert_eq!(created.body["installation_admin"], false);
    assert_eq!(created.body["disabled"], false);
    let again = create_user(&app, &app.root, "MADE@coollabs.io").await;
    assert_eq!(again.status, StatusCode::UNPROCESSABLE_ENTITY);
    assert_eq!(
        again.body["fields"]["email"],
        "An account with this email already exists."
    );
    let id = created.body["id"].as_str().unwrap().to_owned();
    let session = login(&app, "made@coollabs.io", PASSWORD)
        .await
        .cookie
        .unwrap();
    assert_eq!(me(&app, &session).await.status, StatusCode::OK);

    let disabled = call(
        &app.router,
        "PUT",
        &format!("/api/admin/users/{id}/disabled"),
        Some(json!({ "disabled": true })),
        Some(&app.root),
        &[],
    )
    .await;
    assert_eq!(disabled.status, StatusCode::OK, "{}", disabled.body);
    assert_eq!(disabled.body["disabled"], true);
    assert_eq!(me(&app, &session).await.status, StatusCode::UNAUTHORIZED);
    let refused = login(&app, "made@coollabs.io", PASSWORD).await;
    assert_eq!(refused.status, StatusCode::FORBIDDEN);
    assert_eq!(
        refused.body["detail"],
        "This account is disabled. Ask an admin to enable it."
    );
    assert_eq!(refused.cookie, None);

    let enabled = call(
        &app.router,
        "PUT",
        &format!("/api/admin/users/{id}/disabled"),
        Some(json!({ "disabled": false })),
        Some(&app.root),
        &[],
    )
    .await;
    assert_eq!(enabled.body["disabled"], false, "{}", enabled.body);
    let session = login(&app, "made@coollabs.io", PASSWORD)
        .await
        .cookie
        .unwrap();
    assert_eq!(me(&app, &session).await.status, StatusCode::OK);

    // A session that outlived the disable, such as one made mid-request, is refused too.
    sqlx::query("UPDATE users SET disabled_at = 1 WHERE id = $1")
        .bind(&id)
        .execute(app.state.db.pool())
        .await
        .unwrap();
    assert_eq!(me(&app, &session).await.status, StatusCode::UNAUTHORIZED);
    assert_eq!(
        call(
            &app.router,
            "GET",
            "/api/monitors",
            None,
            Some(&session),
            &app.scope()
        )
        .await
        .status,
        StatusCode::UNAUTHORIZED
    );
}

#[tokio::test]
async fn an_admin_password_reset_signs_out_every_session() {
    let app = app().await;
    let created = create_user(&app, &app.root, "made@coollabs.io").await;
    let id = created.body["id"].as_str().unwrap().to_owned();
    let first = login(&app, "made@coollabs.io", PASSWORD)
        .await
        .cookie
        .unwrap();
    let second = login(&app, "made@coollabs.io", PASSWORD)
        .await
        .cookie
        .unwrap();
    let uri = format!("/api/admin/users/{id}/password");

    let weak = call(
        &app.router,
        "PUT",
        &uri,
        Some(json!({ "password": "short" })),
        Some(&app.root),
        &[],
    )
    .await;
    assert_eq!(weak.status, StatusCode::UNPROCESSABLE_ENTITY);
    assert!(weak.body["fields"]["password"].is_string(), "{}", weak.body);
    assert_eq!(me(&app, &first).await.status, StatusCode::OK);

    let set = call(
        &app.router,
        "PUT",
        &uri,
        Some(json!({ "password": "a-brand-new-passphrase" })),
        Some(&app.root),
        &[],
    )
    .await;
    assert_eq!(set.status, StatusCode::NO_CONTENT, "{}", set.body);
    assert_eq!(me(&app, &first).await.status, StatusCode::UNAUTHORIZED);
    assert_eq!(me(&app, &second).await.status, StatusCode::UNAUTHORIZED);
    assert_eq!(
        login(&app, "made@coollabs.io", PASSWORD).await.status,
        StatusCode::UNAUTHORIZED
    );
    assert_eq!(
        login(&app, "made@coollabs.io", "a-brand-new-passphrase")
            .await
            .status,
        StatusCode::OK
    );
}

#[tokio::test]
async fn only_admins_manage_accounts_and_only_root_manages_admins() {
    let app = app().await;
    let member = app.member().await;
    let member_id = me(&app, &member).await.body["id"]
        .as_str()
        .unwrap()
        .to_owned();
    let root_id = me(&app, &app.root).await.body["id"]
        .as_str()
        .unwrap()
        .to_owned();
    let admin_body = create_user(&app, &app.root, "admin@coollabs.io").await.body;
    let admin_id = admin_body["id"].as_str().unwrap().to_owned();
    let promoted = call(
        &app.router,
        "PUT",
        &format!("/api/admin/users/{admin_id}/admin"),
        Some(json!({ "admin": true })),
        Some(&app.root),
        &[],
    )
    .await;
    assert_eq!(promoted.status, StatusCode::OK, "{}", promoted.body);
    let admin = login(&app, "admin@coollabs.io", PASSWORD)
        .await
        .cookie
        .unwrap();

    let actions = |id: &str| {
        [
            (
                "PUT",
                format!("/api/admin/users/{id}/disabled"),
                Some(json!({ "disabled": true })),
            ),
            (
                "PUT",
                format!("/api/admin/users/{id}/password"),
                Some(json!({ "password": "a-brand-new-passphrase" })),
            ),
            ("DELETE", format!("/api/admin/users/{id}"), None),
        ]
    };
    let member_create = create_user(&app, &member, "x@coollabs.io").await;
    assert_eq!(member_create.status, StatusCode::FORBIDDEN);
    for (method, uri, body) in actions(&admin_id) {
        let hit = call(&app.router, method, &uri, body, Some(&member), &[]).await;
        assert_eq!(hit.status, StatusCode::FORBIDDEN, "member {method} {uri}");
    }
    let other = create_user(&app, &app.root, "other@coollabs.io").await.body;
    for (method, uri, body) in actions(other["id"].as_str().unwrap()) {
        let hit = call(&app.router, method, &uri, body, Some(&member), &[]).await;
        assert_eq!(hit.status, StatusCode::FORBIDDEN, "member {method} {uri}");
    }

    for (method, uri, body) in actions(&root_id) {
        let hit = call(
            &app.router,
            method,
            &uri,
            body.clone(),
            Some(&app.root),
            &[],
        )
        .await;
        assert_eq!(hit.status, StatusCode::CONFLICT, "root {method} {uri}");
        assert_eq!(hit.body["detail"], "The root account cannot be changed.");
    }

    let second_admin = create_user(&app, &admin, "second@coollabs.io").await;
    assert_eq!(
        second_admin.status,
        StatusCode::CREATED,
        "{}",
        second_admin.body
    );
    let peer_id = second_admin.body["id"].as_str().unwrap().to_owned();
    call(
        &app.router,
        "PUT",
        &format!("/api/admin/users/{peer_id}/admin"),
        Some(json!({ "admin": true })),
        Some(&app.root),
        &[],
    )
    .await;
    for (method, uri, body) in actions(&peer_id) {
        let hit = call(&app.router, method, &uri, body, Some(&admin), &[]).await;
        assert_eq!(
            hit.status,
            StatusCode::FORBIDDEN,
            "admin on admin {method} {uri}"
        );
        assert_eq!(
            hit.body["detail"],
            "Only the root user can change an installation admin."
        );
    }

    let disabled = call(
        &app.router,
        "PUT",
        &format!("/api/admin/users/{member_id}/disabled"),
        Some(json!({ "disabled": true })),
        Some(&admin),
        &[],
    )
    .await;
    assert_eq!(disabled.status, StatusCode::OK, "{}", disabled.body);

    let owner = owlee_server::editor_session(&app.state).await.unwrap();
    let refused = call(
        &app.router,
        "DELETE",
        &format!("/api/admin/users/{}", owner.user_id),
        None,
        Some(&admin),
        &[],
    )
    .await;
    assert_eq!(refused.status, StatusCode::CONFLICT);
    assert_eq!(
        refused.body["detail"],
        "This account owns a workspace: Test workspace. Only the owner can delete a workspace, so disable the account instead."
    );

    let deleted = call(
        &app.router,
        "DELETE",
        &format!("/api/admin/users/{member_id}"),
        None,
        Some(&admin),
        &[],
    )
    .await;
    assert_eq!(deleted.status, StatusCode::NO_CONTENT, "{}", deleted.body);
    let list = call(
        &app.router,
        "GET",
        "/api/admin/users",
        None,
        Some(&admin),
        &[],
    )
    .await;
    let emails: Vec<&str> = list
        .body
        .as_array()
        .unwrap()
        .iter()
        .map(|user| user["email"].as_str().unwrap())
        .collect();
    assert_eq!(emails.len(), 5, "{emails:?}");
    assert!(
        !emails.iter().any(|email| email.starts_with("member-")),
        "{emails:?}"
    );
}
