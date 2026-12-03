use axum::Router;
use axum::body::Body;
use axum::http::{Request, StatusCode};
use http_body_util::BodyExt;
use owlee_platform::{Id, TimestampMillis, hash_token};
use owlee_server::{
    AppState, Outbox, TestSession, boot, editor_session, initialize_setup_token, member_session,
    permit_signup, router, testing_config,
};
use serde_json::{Value, json};
use sqlx::Row;
use tower::ServiceExt;

struct App {
    router: Router,
    state: AppState,
    outbox: Outbox,
}

async fn app() -> App {
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join("owlee.sqlite");
    // Leak the temp dir so the sqlite file outlives the router.
    let _keep = Box::leak(Box::new(dir));
    started(testing_config(path)).await
}

async fn started(config: owlee_platform::Config) -> App {
    let mut state = boot(config).await.unwrap();
    let outbox = Outbox::default();
    state.outbox = Some(outbox.clone());
    App {
        router: router(state.clone()),
        state,
        outbox,
    }
}

async fn call(
    app: &App,
    method: &str,
    uri: &str,
    body: Option<Value>,
    cookie: Option<&str>,
    workspace: Option<Id>,
) -> (StatusCode, Value) {
    let mut request = Request::builder().method(method).uri(uri);
    if body.is_some() {
        request = request.header("content-type", "application/json");
    }
    if let Some(cookie) = cookie {
        request = request.header("cookie", cookie);
    }
    if let Some(workspace) = workspace {
        request = request.header("x-owlee-workspace", workspace.to_string());
    }
    let response = app
        .router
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
    let bytes = response.into_body().collect().await.unwrap().to_bytes();
    let json = serde_json::from_slice(&bytes).unwrap_or(Value::Null);
    (status, json)
}

/// A call from `session` inside its own workspace.
async fn scoped(
    app: &App,
    session: &TestSession,
    method: &str,
    uri: &str,
    body: Option<Value>,
) -> (StatusCode, Value) {
    call(
        app,
        method,
        uri,
        body,
        Some(&session.cookie),
        Some(session.workspace_id),
    )
    .await
}

async fn email_of(app: &App, session: &TestSession) -> String {
    let (status, me) = call(
        app,
        "GET",
        "/api/auth/me",
        None,
        Some(&session.cookie),
        None,
    )
    .await;
    assert_eq!(status, StatusCode::OK, "{me}");
    me["email"].as_str().unwrap().to_owned()
}

fn token_of(invitation: &Value) -> String {
    let url = invitation["url"].as_str().expect("invitation url");
    let (origin, token) = url.split_once("/invite/").expect("invite path");
    assert_eq!(origin, "http://127.0.0.1");
    token.to_owned()
}

fn names(list: &Value) -> Vec<&str> {
    list.as_array()
        .unwrap()
        .iter()
        .map(|item| item["name"].as_str().unwrap())
        .collect()
}

#[tokio::test]
async fn setup_gives_the_root_user_a_workspace_and_a_project() {
    let app = app().await;
    let token = initialize_setup_token(&app.state.db, TimestampMillis::now())
        .await
        .unwrap()
        .expect("fresh database issues one setup token");
    let response = app
        .router
        .clone()
        .oneshot(
            Request::builder()
                .method("POST")
                .uri("/api/setup/complete")
                .header("content-type", "application/json")
                .body(Body::from(
                    json!({
                        "token": token.token,
                        "email": "ada@coollabs.io",
                        "password": "correct-horse-battery",
                        "display_name": "Ada"
                    })
                    .to_string(),
                ))
                .unwrap(),
        )
        .await
        .unwrap();
    assert_eq!(response.status(), StatusCode::CREATED);
    let cookie = response.headers()["set-cookie"]
        .to_str()
        .unwrap()
        .split(';')
        .next()
        .unwrap()
        .to_owned();

    let (status, me) = call(&app, "GET", "/api/auth/me", None, Some(&cookie), None).await;
    assert_eq!(status, StatusCode::OK, "{me}");
    assert_eq!(me["root"], true);
    assert_eq!(me["installation_admin"], true);
    assert!(me.get("role").is_none(), "{me}");
    let workspaces = me["workspaces"].as_array().unwrap();
    assert_eq!(workspaces.len(), 1, "{me}");
    assert_eq!(workspaces[0]["name"], "My workspace");
    assert_eq!(workspaces[0]["role"], "owner");

    let workspace: Id = workspaces[0]["id"].as_str().unwrap().parse().unwrap();
    let (status, projects) = call(
        &app,
        "GET",
        "/api/projects",
        None,
        Some(&cookie),
        Some(workspace),
    )
    .await;
    assert_eq!(status, StatusCode::OK, "{projects}");
    assert_eq!(names(&projects), ["Default"]);
    assert_eq!(projects[0]["color"], "#4f46e5");
}

#[tokio::test]
async fn any_user_creates_a_workspace_with_a_default_project() {
    let app = app().await;
    let user = editor_session(&app.state).await.unwrap();

    let (status, problem) = call(
        &app,
        "POST",
        "/api/workspaces",
        Some(json!({ "name": "   " })),
        Some(&user.cookie),
        None,
    )
    .await;
    assert_eq!(status, StatusCode::UNPROCESSABLE_ENTITY, "{problem}");
    assert_eq!(problem["fields"]["name"], "Use 1 to 80 characters.");

    let (status, created) = call(
        &app,
        "POST",
        "/api/workspaces",
        Some(json!({ "name": " Side project " })),
        Some(&user.cookie),
        None,
    )
    .await;
    assert_eq!(status, StatusCode::CREATED, "{created}");
    assert_eq!(created["name"], "Side project");
    assert_eq!(created["role"], "owner");
    let created_id: Id = created["id"].as_str().unwrap().parse().unwrap();

    let (status, list) = call(
        &app,
        "GET",
        "/api/workspaces",
        None,
        Some(&user.cookie),
        None,
    )
    .await;
    assert_eq!(status, StatusCode::OK, "{list}");
    assert_eq!(names(&list), ["Test workspace", "Side project"]);

    let (status, projects) = call(
        &app,
        "GET",
        "/api/projects",
        None,
        Some(&user.cookie),
        Some(created_id),
    )
    .await;
    assert_eq!(status, StatusCode::OK, "{projects}");
    assert_eq!(names(&projects), ["Default"]);

    let (status, renamed) = call(
        &app,
        "PUT",
        "/api/workspace",
        Some(json!({ "name": "Renamed" })),
        Some(&user.cookie),
        Some(created_id),
    )
    .await;
    assert_eq!(status, StatusCode::OK, "{renamed}");
    assert_eq!(renamed["name"], "Renamed");

    let (status, _) = call(
        &app,
        "DELETE",
        "/api/workspace",
        None,
        Some(&user.cookie),
        Some(created_id),
    )
    .await;
    assert_eq!(status, StatusCode::NO_CONTENT);
    let (_, list) = call(
        &app,
        "GET",
        "/api/workspaces",
        None,
        Some(&user.cookie),
        None,
    )
    .await;
    assert_eq!(names(&list), ["Test workspace"]);
}

#[tokio::test]
async fn an_outsider_gets_404_for_a_foreign_workspace() {
    let app = app().await;
    let owner = editor_session(&app.state).await.unwrap();
    let outsider = editor_session(&app.state).await.unwrap();

    for workspace in [Some(owner.workspace_id), None] {
        let (status, problem) = call(
            &app,
            "GET",
            "/api/projects",
            None,
            Some(&outsider.cookie),
            workspace,
        )
        .await;
        assert_eq!(status, StatusCode::NOT_FOUND, "{problem}");
        assert_eq!(problem["code"], "workspace_not_found");
    }

    let (status, problem) = call(
        &app,
        "GET",
        "/api/projects",
        None,
        None,
        Some(owner.workspace_id),
    )
    .await;
    assert_eq!(status, StatusCode::UNAUTHORIZED, "{problem}");

    // The outsider is an editor of their own workspace, and still cannot touch a foreign project.
    let uri = format!("/api/projects/{}", owner.project_id);
    let (status, problem) = scoped(
        &app,
        &outsider,
        "PUT",
        &uri,
        Some(json!({ "name": "Taken over", "color": "#000000" })),
    )
    .await;
    assert_eq!(status, StatusCode::NOT_FOUND, "{problem}");
    let (status, problem) = scoped(&app, &outsider, "DELETE", &uri, None).await;
    assert_eq!(status, StatusCode::NOT_FOUND, "{problem}");
    let (_, projects) = scoped(&app, &owner, "GET", "/api/projects", None).await;
    assert_eq!(names(&projects), ["Default"]);
}

#[tokio::test]
async fn a_member_reads_projects_and_cannot_change_them() {
    let app = app().await;
    let owner = editor_session(&app.state).await.unwrap();
    let member = member_session(&app.state, owner.workspace_id)
        .await
        .unwrap();
    assert_eq!(member.project_id, owner.project_id);

    let (status, projects) = scoped(&app, &member, "GET", "/api/projects", None).await;
    assert_eq!(status, StatusCode::OK, "{projects}");
    assert_eq!(names(&projects), ["Default"]);

    let (status, problem) = scoped(
        &app,
        &member,
        "POST",
        "/api/projects",
        Some(json!({ "name": "API", "color": "#0ea5e9" })),
    )
    .await;
    assert_eq!(status, StatusCode::FORBIDDEN, "{problem}");
    let (status, problem) = scoped(&app, &member, "GET", "/api/invitations", None).await;
    assert_eq!(status, StatusCode::FORBIDDEN, "{problem}");
    let (status, problem) = scoped(&app, &member, "DELETE", "/api/workspace", None).await;
    assert_eq!(status, StatusCode::FORBIDDEN, "{problem}");
}

#[tokio::test]
async fn projects_keep_unique_names_and_the_last_one_stays() {
    let app = app().await;
    let owner = editor_session(&app.state).await.unwrap();

    let (status, problem) = scoped(
        &app,
        &owner,
        "DELETE",
        &format!("/api/projects/{}", owner.project_id),
        None,
    )
    .await;
    assert_eq!(status, StatusCode::CONFLICT, "{problem}");

    let (status, api) = scoped(
        &app,
        &owner,
        "POST",
        "/api/projects",
        Some(json!({ "name": "API", "color": "#0EA5E9" })),
    )
    .await;
    assert_eq!(status, StatusCode::CREATED, "{api}");
    assert_eq!(api["color"], "#0ea5e9");

    let (status, problem) = scoped(
        &app,
        &owner,
        "POST",
        "/api/projects",
        Some(json!({ "name": "API", "color": "#000000" })),
    )
    .await;
    assert_eq!(status, StatusCode::UNPROCESSABLE_ENTITY, "{problem}");
    assert_eq!(
        problem["fields"]["name"],
        "A project with this name already exists."
    );
    let (status, problem) = scoped(
        &app,
        &owner,
        "POST",
        "/api/projects",
        Some(json!({ "name": "Web", "color": "blue" })),
    )
    .await;
    assert_eq!(status, StatusCode::UNPROCESSABLE_ENTITY, "{problem}");
    assert_eq!(problem["fields"]["color"], "Use a color like #4f46e5.");

    let api_uri = format!("/api/projects/{}", api["id"].as_str().unwrap());
    let (status, updated) = scoped(
        &app,
        &owner,
        "PUT",
        &api_uri,
        Some(json!({ "name": "Backend", "color": "#111111" })),
    )
    .await;
    assert_eq!(status, StatusCode::OK, "{updated}");
    let (_, projects) = scoped(&app, &owner, "GET", "/api/projects", None).await;
    assert_eq!(names(&projects), ["Default", "Backend"]);

    let (status, _) = scoped(&app, &owner, "DELETE", &api_uri, None).await;
    assert_eq!(status, StatusCode::NO_CONTENT);
    let (_, projects) = scoped(&app, &owner, "GET", "/api/projects", None).await;
    assert_eq!(names(&projects), ["Default"]);
}

#[tokio::test]
async fn an_invitation_is_accepted_only_by_the_invited_email() {
    let app = app().await;
    let owner = editor_session(&app.state).await.unwrap();
    let invitee = editor_session(&app.state).await.unwrap();
    let stranger = editor_session(&app.state).await.unwrap();
    let invitee_email = email_of(&app, &invitee).await;

    let (status, invitation) = scoped(
        &app,
        &owner,
        "POST",
        "/api/invitations",
        Some(json!({ "email": invitee_email, "role": "admin" })),
    )
    .await;
    assert_eq!(status, StatusCode::CREATED, "{invitation}");
    assert_eq!(invitation["email"], invitee_email);
    assert_eq!(invitation["role"], "admin");
    let token = token_of(&invitation);
    assert!(
        app.outbox.lock().unwrap().is_empty(),
        "no mail server is set"
    );

    let stored: String = sqlx::query("SELECT token_hash FROM workspace_invitations")
        .fetch_one(app.state.db.pool())
        .await
        .unwrap()
        .try_get("token_hash")
        .unwrap();
    assert_eq!(stored, hash_token(&token));

    let (status, pending) = scoped(&app, &owner, "GET", "/api/invitations", None).await;
    assert_eq!(status, StatusCode::OK, "{pending}");
    assert_eq!(pending.as_array().unwrap().len(), 1);
    assert_eq!(pending[0]["email"], invitee_email);
    assert!(pending[0].get("url").is_none(), "{pending}");

    let (status, preview) = call(
        &app,
        "GET",
        &format!("/api/invitations/{token}"),
        None,
        None,
        None,
    )
    .await;
    assert_eq!(status, StatusCode::OK, "{preview}");
    assert_eq!(
        preview,
        json!({ "workspace_name": "Test workspace", "email": invitee_email, "role": "admin", "account_exists": true, "can_register": false })
    );

    let accept = format!("/api/invitations/{token}/accept");
    let (status, problem) = call(&app, "POST", &accept, None, None, None).await;
    assert_eq!(status, StatusCode::UNAUTHORIZED, "{problem}");
    let (status, problem) = call(&app, "POST", &accept, None, Some(&stranger.cookie), None).await;
    assert_eq!(status, StatusCode::FORBIDDEN, "{problem}");
    let (status, problem) = call(
        &app,
        "GET",
        "/api/members",
        None,
        Some(&stranger.cookie),
        Some(owner.workspace_id),
    )
    .await;
    assert_eq!(status, StatusCode::NOT_FOUND, "{problem}");

    let (status, accepted) = call(&app, "POST", &accept, None, Some(&invitee.cookie), None).await;
    assert_eq!(status, StatusCode::OK, "{accepted}");
    assert_eq!(accepted["workspace_id"], owner.workspace_id.to_string());

    let (status, members) = scoped(&app, &owner, "GET", "/api/members", None).await;
    assert_eq!(status, StatusCode::OK, "{members}");
    let roles: Vec<(&str, &str)> = members
        .as_array()
        .unwrap()
        .iter()
        .map(|member| {
            (
                member["email"].as_str().unwrap(),
                member["role"].as_str().unwrap(),
            )
        })
        .collect();
    assert_eq!(
        roles,
        [
            (email_of(&app, &owner).await.as_str(), "owner"),
            (invitee_email.as_str(), "admin")
        ]
    );

    let (status, problem) = call(&app, "POST", &accept, None, Some(&invitee.cookie), None).await;
    assert_eq!(
        status,
        StatusCode::NOT_FOUND,
        "a link works once: {problem}"
    );
    let (_, pending) = scoped(&app, &owner, "GET", "/api/invitations", None).await;
    assert_eq!(pending, json!([]));

    let (status, problem) = scoped(
        &app,
        &owner,
        "POST",
        "/api/invitations",
        Some(json!({ "email": invitee_email, "role": "member" })),
    )
    .await;
    assert_eq!(status, StatusCode::UNPROCESSABLE_ENTITY, "{problem}");
    assert_eq!(
        problem["fields"]["email"],
        "This person is already a member of the workspace."
    );
}

/// The `owlee_session=...` pair a response set, beside its status and body.
async fn call_for_cookie(app: &App, uri: &str, body: Value) -> (StatusCode, Value, Option<String>) {
    let response = app
        .router
        .clone()
        .oneshot(
            Request::builder()
                .method("POST")
                .uri(uri)
                .header("content-type", "application/json")
                .body(Body::from(body.to_string()))
                .unwrap(),
        )
        .await
        .unwrap();
    let status = response.status();
    let cookie = response
        .headers()
        .get_all("set-cookie")
        .iter()
        .filter_map(|value| value.to_str().ok()?.split(';').next())
        .find(|pair| pair.starts_with("owlee_session="))
        .map(str::to_owned);
    let bytes = response.into_body().collect().await.unwrap().to_bytes();
    (
        status,
        serde_json::from_slice(&bytes).unwrap_or(Value::Null),
        cookie,
    )
}

#[tokio::test]
async fn only_an_admins_invitation_creates_the_account_without_mail_or_open_registration() {
    let app = app().await;
    let owner = editor_session(&app.state).await.unwrap();
    let (status, problem) = call(
        &app,
        "POST",
        "/api/auth/register",
        Some(json!({ "email": "new.person@example.com" })),
        None,
        None,
    )
    .await;
    assert_eq!(status, StatusCode::FORBIDDEN, "{problem}");
    assert_eq!(problem["code"], "registration_closed");

    let (status, invitation) = scoped(
        &app,
        &owner,
        "POST",
        "/api/invitations",
        Some(json!({ "email": "New.Person@example.com", "role": "member" })),
    )
    .await;
    assert_eq!(status, StatusCode::CREATED, "{invitation}");
    let token = token_of(&invitation);
    let (_, preview) = call(
        &app,
        "GET",
        &format!("/api/invitations/{token}"),
        None,
        None,
        None,
    )
    .await;
    assert_eq!(preview["account_exists"], false, "{preview}");
    assert_eq!(preview["can_register"], false, "{preview}");

    let register = format!("/api/invitations/{token}/register");
    let (status, problem, cookie) = call_for_cookie(
        &app,
        &register,
        json!({ "password": "correct-horse-battery" }),
    )
    .await;
    assert_eq!(
        status,
        StatusCode::FORBIDDEN,
        "a workspace owner who is not an installation admin cannot create accounts: {problem}"
    );
    assert_eq!(
        problem["detail"],
        "Only invitations from an installation admin can create an account. Register, or ask an admin to create your account, then open this link again."
    );
    assert!(cookie.is_none());

    sqlx::query("UPDATE users SET installation_admin = $1 WHERE id = $2")
        .bind(true)
        .bind(owner.user_id.to_string())
        .execute(app.state.db.pool())
        .await
        .unwrap();
    let (_, preview) = call(
        &app,
        "GET",
        &format!("/api/invitations/{token}"),
        None,
        None,
        None,
    )
    .await;
    assert_eq!(preview["can_register"], true, "{preview}");
    let (status, problem, _) = call_for_cookie(
        &app,
        "/api/invitations/not-a-token/register",
        json!({ "password": "correct-horse-battery" }),
    )
    .await;
    assert_eq!(status, StatusCode::NOT_FOUND, "{problem}");
    let (status, problem, _) =
        call_for_cookie(&app, &register, json!({ "password": "short" })).await;
    assert_eq!(status, StatusCode::UNPROCESSABLE_ENTITY, "{problem}");
    assert!(problem["fields"]["password"].is_string(), "{problem}");

    let (status, user, cookie) = call_for_cookie(
        &app,
        &register,
        json!({
            "password": "correct-horse-battery",
            "display_name": "New Person",
            "email": "attacker@example.com"
        }),
    )
    .await;
    assert_eq!(status, StatusCode::CREATED, "{user}");
    assert_eq!(user["email"], "New.Person@example.com");
    assert_eq!(user["display_name"], "New Person");
    assert_eq!(user["installation_admin"], false);
    assert_eq!(user["workspaces"][0]["id"], owner.workspace_id.to_string());
    assert_eq!(user["workspaces"][0]["role"], "member");
    let cookie = cookie.expect("signed in");
    let (status, members) = call(
        &app,
        "GET",
        "/api/members",
        None,
        Some(&cookie),
        Some(owner.workspace_id),
    )
    .await;
    assert_eq!(status, StatusCode::OK, "{members}");
    assert_eq!(members.as_array().unwrap().len(), 2);

    let (status, problem, _) = call_for_cookie(
        &app,
        &register,
        json!({ "password": "correct-horse-battery" }),
    )
    .await;
    assert_eq!(
        status,
        StatusCode::NOT_FOUND,
        "the link works once: {problem}"
    );
    let (status, problem) = call(
        &app,
        "POST",
        "/api/auth/login",
        Some(json!({ "email": "new.person@example.com", "password": "correct-horse-battery" })),
        None,
        None,
    )
    .await;
    assert_eq!(status, StatusCode::OK, "{problem}");
}

#[tokio::test]
async fn a_new_invitation_replaces_the_old_link_and_is_mailed() {
    let app = app().await;
    permit_signup(&app.state.db).await.unwrap();
    let owner = editor_session(&app.state).await.unwrap();
    let outsider = editor_session(&app.state).await.unwrap();
    let body = json!({ "email": "Grace@Example.com", "role": "member" });

    let (status, first) =
        scoped(&app, &owner, "POST", "/api/invitations", Some(body.clone())).await;
    assert_eq!(status, StatusCode::CREATED, "{first}");
    let (status, second) = scoped(&app, &owner, "POST", "/api/invitations", Some(body)).await;
    assert_eq!(status, StatusCode::CREATED, "{second}");

    let mails = app.outbox.lock().unwrap().clone();
    assert_eq!(mails.len(), 2);
    assert_eq!(mails[1].to, "grace@example.com");
    assert!(
        mails[1].text.contains(second["url"].as_str().unwrap()),
        "{}",
        mails[1].text
    );

    let first_link = format!("/api/invitations/{}", token_of(&first));
    let (status, problem) = call(&app, "GET", &first_link, None, None, None).await;
    assert_eq!(status, StatusCode::NOT_FOUND, "{problem}");
    let second_link = format!("/api/invitations/{}", token_of(&second));
    let (status, preview) = call(&app, "GET", &second_link, None, None, None).await;
    assert_eq!(status, StatusCode::OK, "{preview}");
    assert_eq!(preview["email"], "Grace@Example.com");

    let by_id = format!("/api/invitations/{}", second["id"].as_str().unwrap());
    let (status, problem) = scoped(&app, &outsider, "DELETE", &by_id, None).await;
    assert_eq!(status, StatusCode::NOT_FOUND, "{problem}");
    let (status, _) = scoped(&app, &owner, "DELETE", &by_id, None).await;
    assert_eq!(status, StatusCode::NO_CONTENT);
    let (status, problem) = call(&app, "GET", &second_link, None, None, None).await;
    assert_eq!(status, StatusCode::NOT_FOUND, "{problem}");
}

#[tokio::test]
async fn the_owner_stays_and_a_member_can_leave() {
    let app = app().await;
    let owner = editor_session(&app.state).await.unwrap();
    let member = member_session(&app.state, owner.workspace_id)
        .await
        .unwrap();
    let other = member_session(&app.state, owner.workspace_id)
        .await
        .unwrap();

    let (_, members) = scoped(&app, &owner, "GET", "/api/members", None).await;
    let membership_of = |user_id: Id| {
        let row = members
            .as_array()
            .unwrap()
            .iter()
            .find(|row| row["user_id"] == user_id.to_string())
            .expect("membership");
        format!("/api/members/{}", row["id"].as_str().unwrap())
    };
    let owner_uri = membership_of(owner.user_id);
    let member_uri = membership_of(member.user_id);
    let other_uri = membership_of(other.user_id);

    let (status, problem) = scoped(&app, &owner, "DELETE", &owner_uri, None).await;
    assert_eq!(status, StatusCode::CONFLICT, "{problem}");
    let (status, problem) = scoped(
        &app,
        &owner,
        "PUT",
        &owner_uri,
        Some(json!({ "role": "member" })),
    )
    .await;
    assert_eq!(status, StatusCode::CONFLICT, "{problem}");

    let (status, problem) = scoped(&app, &member, "DELETE", &other_uri, None).await;
    assert_eq!(status, StatusCode::FORBIDDEN, "{problem}");
    let (status, problem) = scoped(
        &app,
        &member,
        "PUT",
        &member_uri,
        Some(json!({ "role": "admin" })),
    )
    .await;
    assert_eq!(status, StatusCode::FORBIDDEN, "{problem}");

    let (status, promoted) = scoped(
        &app,
        &owner,
        "PUT",
        &other_uri,
        Some(json!({ "role": "admin" })),
    )
    .await;
    assert_eq!(status, StatusCode::OK, "{promoted}");
    assert_eq!(promoted["role"], "admin");
    let (status, problem) = scoped(&app, &other, "DELETE", &owner_uri, None).await;
    assert_eq!(status, StatusCode::CONFLICT, "{problem}");

    let (status, _) = scoped(&app, &member, "DELETE", &member_uri, None).await;
    assert_eq!(status, StatusCode::NO_CONTENT);
    let (status, problem) = scoped(&app, &member, "GET", "/api/projects", None).await;
    assert_eq!(status, StatusCode::NOT_FOUND, "{problem}");
    let (_, members) = scoped(&app, &owner, "GET", "/api/members", None).await;
    assert_eq!(members.as_array().unwrap().len(), 2);
}

/// Setup may already have run on a reused Postgres database, so this goes
/// through `editor_session` only.
#[tokio::test]
async fn removing_an_admin_revokes_their_pending_invitations() {
    let app = app().await;
    let owner = editor_session(&app.state).await.unwrap();
    let admin = member_session(&app.state, owner.workspace_id)
        .await
        .unwrap();
    let (_, members) = scoped(&app, &owner, "GET", "/api/members", None).await;
    let membership_id = members
        .as_array()
        .unwrap()
        .iter()
        .find(|row| row["user_id"] == admin.user_id.to_string())
        .unwrap()["id"]
        .as_str()
        .unwrap()
        .to_owned();
    let uri = format!("/api/members/{membership_id}");
    let (status, body) = scoped(&app, &owner, "PUT", &uri, Some(json!({"role": "admin"}))).await;
    assert_eq!(status, StatusCode::OK, "{body}");
    let invite = json!({"email": "backdoor@example.com", "role": "admin"});
    let (status, body) = scoped(&app, &admin, "POST", "/api/invitations", Some(invite)).await;
    assert_eq!(status, StatusCode::CREATED, "{body}");

    let (status, _) = scoped(&app, &owner, "DELETE", &uri, None).await;
    assert_eq!(status, StatusCode::NO_CONTENT);
    let (_, pending) = scoped(&app, &owner, "GET", "/api/invitations", None).await;
    assert_eq!(pending, json!([]));
    let (status, _) = call(
        &app,
        "GET",
        &format!("/api/invitations/{}", token_of(&body)),
        None,
        None,
        None,
    )
    .await;
    assert_eq!(status, StatusCode::NOT_FOUND);
}

#[tokio::test]
async fn postgres_scopes_a_workspace_when_configured() {
    let Some(url) = std::env::var("OWLEE_APP_POSTGRES_URL")
        .ok()
        .filter(|url| !url.is_empty())
    else {
        return;
    };
    let mut config = testing_config(std::path::PathBuf::from(
        "data/ignored-workspaces-postgres.sqlite",
    ));
    config.database_url = Some(url);
    let app = started(config).await;
    let owner = editor_session(&app.state).await.unwrap();
    let member = member_session(&app.state, owner.workspace_id)
        .await
        .unwrap();
    let invitee = editor_session(&app.state).await.unwrap();

    let (status, problem) = scoped(
        &app,
        &owner,
        "DELETE",
        &format!("/api/projects/{}", owner.project_id),
        None,
    )
    .await;
    assert_eq!(status, StatusCode::CONFLICT, "{problem}");
    let project = json!({ "name": "API", "color": "#0ea5e9" });
    let (status, problem) = scoped(
        &app,
        &member,
        "POST",
        "/api/projects",
        Some(project.clone()),
    )
    .await;
    assert_eq!(status, StatusCode::FORBIDDEN, "{problem}");
    let (status, api) = scoped(&app, &owner, "POST", "/api/projects", Some(project)).await;
    assert_eq!(status, StatusCode::CREATED, "{api}");
    let (status, renamed) = scoped(
        &app,
        &owner,
        "PUT",
        &format!("/api/projects/{}", api["id"].as_str().unwrap()),
        Some(json!({ "name": "Backend", "color": "#111111" })),
    )
    .await;
    assert_eq!(status, StatusCode::OK, "{renamed}");
    let (status, projects) = scoped(&app, &member, "GET", "/api/projects", None).await;
    assert_eq!(status, StatusCode::OK, "{projects}");
    assert_eq!(names(&projects), ["Default", "Backend"]);

    let (status, problem) = call(
        &app,
        "GET",
        "/api/projects",
        None,
        Some(&invitee.cookie),
        Some(owner.workspace_id),
    )
    .await;
    assert_eq!(status, StatusCode::NOT_FOUND, "{problem}");

    let body = json!({ "email": email_of(&app, &invitee).await, "role": "member" });
    let (status, first) =
        scoped(&app, &owner, "POST", "/api/invitations", Some(body.clone())).await;
    assert_eq!(status, StatusCode::CREATED, "{first}");
    let (status, second) = scoped(&app, &owner, "POST", "/api/invitations", Some(body)).await;
    assert_eq!(status, StatusCode::CREATED, "{second}");
    let (status, pending) = scoped(&app, &owner, "GET", "/api/invitations", None).await;
    assert_eq!(status, StatusCode::OK, "{pending}");
    assert_eq!(pending.as_array().unwrap().len(), 1);
    let accept = format!("/api/invitations/{}/accept", token_of(&second));
    let (status, accepted) = call(&app, "POST", &accept, None, Some(&invitee.cookie), None).await;
    assert_eq!(status, StatusCode::OK, "{accepted}");
    let (status, members) = scoped(&app, &owner, "GET", "/api/members", None).await;
    assert_eq!(status, StatusCode::OK, "{members}");
    assert_eq!(members.as_array().unwrap().len(), 3);
    let (_, me) = call(
        &app,
        "GET",
        "/api/auth/me",
        None,
        Some(&invitee.cookie),
        None,
    )
    .await;
    assert_eq!(me["workspaces"].as_array().unwrap().len(), 2, "{me}");

    let (status, _) = scoped(&app, &owner, "DELETE", "/api/workspace", None).await;
    assert_eq!(status, StatusCode::NO_CONTENT);
    let (_, me) = call(
        &app,
        "GET",
        "/api/auth/me",
        None,
        Some(&invitee.cookie),
        None,
    )
    .await;
    assert_eq!(me["workspaces"].as_array().unwrap().len(), 1, "{me}");
}

async fn new_token(app: &App, session: &TestSession, scopes: &[&str], resources: Value) -> String {
    let (status, created) = scoped(
        app,
        session,
        "POST",
        "/api/api-tokens",
        Some(json!({ "name": "CI", "scopes": scopes, "expires_in_days": null, "resources": resources })),
    )
    .await;
    assert_eq!(status, StatusCode::CREATED, "{created}");
    created["token"].as_str().unwrap().to_owned()
}

async fn with_token(
    app: &App,
    token: &str,
    method: &str,
    uri: &str,
    body: Option<Value>,
) -> (StatusCode, Value) {
    let mut request = Request::builder()
        .method(method)
        .uri(uri)
        .header("authorization", format!("Bearer {token}"));
    if body.is_some() {
        request = request.header("content-type", "application/json");
    }
    let body = Body::from(body.map(|value| value.to_string()).unwrap_or_default());
    let response = app
        .router
        .clone()
        .oneshot(request.body(body).unwrap())
        .await
        .unwrap();
    let status = response.status();
    let bytes = response.into_body().collect().await.unwrap().to_bytes();
    (
        status,
        serde_json::from_slice(&bytes).unwrap_or(Value::Null),
    )
}

const SETTINGS_SCOPES: [&str; 8] = [
    "projects:read",
    "projects:write",
    "projects:delete",
    "workspace:read",
    "workspace:write",
    "members:read",
    "members:delete",
    "audit:read",
];

#[tokio::test]
async fn a_limited_token_sees_its_projects_and_no_workspace_settings() {
    let app = app().await;
    let owner = editor_session(&app.state).await.unwrap();
    let shop = owner.project_id.to_string();
    let (status, billing) = scoped(
        &app,
        &owner,
        "POST",
        "/api/projects",
        Some(json!({ "name": "Billing" })),
    )
    .await;
    assert_eq!(status, StatusCode::CREATED, "{billing}");
    let billing = billing["id"].as_str().unwrap().to_owned();
    let limit = json!({ "projects": [billing], "error_apps": [] });
    // Workspace-wide scopes cannot go with a resource limit.
    let (status, problem) = scoped(
        &app,
        &owner,
        "POST",
        "/api/api-tokens",
        Some(json!({ "name": "CI", "scopes": SETTINGS_SCOPES, "expires_in_days": null, "resources": limit })),
    )
    .await;
    assert_eq!(status, StatusCode::UNPROCESSABLE_ENTITY, "{problem}");
    let limited = new_token(&app, &owner, &SETTINGS_SCOPES[..4], limit).await;

    let (status, projects) = with_token(&app, &limited, "GET", "/api/projects", None).await;
    assert_eq!(status, StatusCode::OK, "{projects}");
    assert_eq!(names(&projects), ["Billing"]);
    let rename = Some(json!({ "name": "Shop" }));
    let (status, _) = with_token(
        &app,
        &limited,
        "PUT",
        &format!("/api/projects/{shop}"),
        rename,
    )
    .await;
    assert_eq!(status, StatusCode::NOT_FOUND);
    let (status, _) = with_token(
        &app,
        &limited,
        "DELETE",
        &format!("/api/projects/{shop}"),
        None,
    )
    .await;
    assert_eq!(status, StatusCode::NOT_FOUND);
    let rename = Some(json!({ "name": "Invoices" }));
    let (status, renamed) = with_token(
        &app,
        &limited,
        "PUT",
        &format!("/api/projects/{billing}"),
        rename,
    )
    .await;
    assert_eq!(status, StatusCode::OK, "{renamed}");

    let (status, workspace) = with_token(&app, &limited, "GET", "/api/workspace", None).await;
    assert_eq!(status, StatusCode::OK, "{workspace}");
    assert_eq!(workspace["id"], owner.workspace_id.to_string());
    assert_eq!(workspace["role"], "owner");

    let (status, problem) = with_token(
        &app,
        &limited,
        "POST",
        "/api/projects",
        Some(json!({ "name": "API" })),
    )
    .await;
    assert_eq!(status, StatusCode::FORBIDDEN, "{problem}");
    assert_eq!(problem["code"], "resource_not_allowed");
}

#[tokio::test]
async fn the_audit_log_pages_newest_first_for_editors() {
    let app = app().await;
    let owner = editor_session(&app.state).await.unwrap();
    let member = member_session(&app.state, owner.workspace_id)
        .await
        .unwrap();
    let token = new_token(&app, &owner, &SETTINGS_SCOPES, Value::Null).await;
    for name in ["API", "Web"] {
        let (status, _) = with_token(
            &app,
            &token,
            "POST",
            "/api/projects",
            Some(json!({ "name": name })),
        )
        .await;
        assert_eq!(status, StatusCode::CREATED);
    }
    let (status, renamed) = with_token(
        &app,
        &token,
        "PUT",
        "/api/workspace",
        Some(json!({ "name": "Renamed" })),
    )
    .await;
    assert_eq!(status, StatusCode::OK, "{renamed}");
    let (_, workspace) = with_token(&app, &token, "GET", "/api/workspace", None).await;
    assert_eq!(workspace["name"], "Renamed");

    let mut actions = Vec::new();
    let mut uri = "/api/audit?limit=2".to_owned();
    loop {
        let (status, page) = with_token(&app, &token, "GET", &uri, None).await;
        assert_eq!(status, StatusCode::OK, "{page}");
        for item in page["items"].as_array().unwrap() {
            assert_eq!(item["actor"]["id"], owner.user_id.to_string());
            actions.push(item["action"].as_str().unwrap().to_owned());
        }
        match page["next_cursor"].as_str() {
            Some(cursor) => uri = format!("/api/audit?limit=2&cursor={cursor}"),
            None => break,
        }
    }
    let ours: Vec<&str> = actions
        .iter()
        .map(String::as_str)
        .filter(|action| action.starts_with("project.") || action.starts_with("workspace."))
        .collect();
    assert_eq!(
        ours,
        ["workspace.renamed", "project.created", "project.created"]
    );

    let (status, cookie_page) = scoped(&app, &owner, "GET", "/api/audit", None).await;
    assert_eq!(status, StatusCode::OK, "{cookie_page}");
    let (status, problem) = scoped(&app, &member, "GET", "/api/audit", None).await;
    assert_eq!(status, StatusCode::FORBIDDEN, "{problem}");
}

fn membership_of(members: &Value, session: &TestSession) -> String {
    members
        .as_array()
        .unwrap()
        .iter()
        .find(|row| row["user_id"] == session.user_id.to_string())
        .unwrap()["id"]
        .as_str()
        .unwrap()
        .to_owned()
}

#[tokio::test]
async fn an_admin_token_invites_and_changes_roles_but_only_the_owner_deletes_the_workspace() {
    let app = app().await;
    let owner = editor_session(&app.state).await.unwrap();
    let admin = member_session(&app.state, owner.workspace_id)
        .await
        .unwrap();
    let member = member_session(&app.state, owner.workspace_id)
        .await
        .unwrap();
    let (_, members) = scoped(&app, &owner, "GET", "/api/members", None).await;
    let admin_uri = format!("/api/members/{}", membership_of(&members, &admin));
    let member_uri = format!("/api/members/{}", membership_of(&members, &member));
    let promote = Some(json!({ "role": "admin" }));
    let (status, _) = scoped(&app, &owner, "PUT", &admin_uri, promote.clone()).await;
    assert_eq!(status, StatusCode::OK);
    let scopes = ["members:read", "members:write"];
    let token = new_token(&app, &admin, &scopes, Value::Null).await;

    let invite = json!({ "email": "new@example.com", "role": "member" });
    let (status, invitation) =
        with_token(&app, &token, "POST", "/api/invitations", Some(invite)).await;
    assert_eq!(status, StatusCode::CREATED, "{invitation}");
    let (_, pending) = scoped(&app, &owner, "GET", "/api/invitations", None).await;
    assert_eq!(pending[0]["email"], "new@example.com", "{pending}");

    let owner_role = Some(json!({ "role": "owner" }));
    let (status, _) = with_token(&app, &token, "PUT", &member_uri, owner_role).await;
    assert_eq!(status, StatusCode::UNPROCESSABLE_ENTITY);
    let (status, changed) = with_token(&app, &token, "PUT", &member_uri, promote).await;
    assert_eq!(status, StatusCode::OK, "{changed}");
    assert_eq!(changed["role"], "admin");

    // An admin cannot choose `workspace:delete` (see api_tokens), and the route
    // itself refuses anyone but the owner.
    let (status, problem) = scoped(&app, &admin, "DELETE", "/api/workspace", None).await;
    assert_eq!(status, StatusCode::FORBIDDEN, "{problem}");
    assert_eq!(problem["code"], "forbidden");
    let owner_token = new_token(&app, &owner, &["workspace:delete"], Value::Null).await;
    let (status, _) = with_token(&app, &owner_token, "DELETE", "/api/workspace", None).await;
    assert_eq!(status, StatusCode::NO_CONTENT);
    let (status, _) = scoped(&app, &owner, "GET", "/api/workspace", None).await;
    assert_eq!(status, StatusCode::NOT_FOUND);
}

#[tokio::test]
async fn an_admin_token_that_removes_its_own_member_stops_working() {
    let app = app().await;
    let owner = editor_session(&app.state).await.unwrap();
    let admin = member_session(&app.state, owner.workspace_id)
        .await
        .unwrap();
    let (_, members) = scoped(&app, &owner, "GET", "/api/members", None).await;
    let own = members
        .as_array()
        .unwrap()
        .iter()
        .find(|row| row["user_id"] == admin.user_id.to_string())
        .unwrap()["id"]
        .as_str()
        .unwrap()
        .to_owned();
    let uri = format!("/api/members/{own}");
    let (status, _) = scoped(&app, &owner, "PUT", &uri, Some(json!({ "role": "admin" }))).await;
    assert_eq!(status, StatusCode::OK);
    let token = new_token(
        &app,
        &admin,
        &["members:read", "members:delete", "workspace:read"],
        Value::Null,
    )
    .await;
    let (status, _) = with_token(&app, &token, "DELETE", &uri, None).await;
    assert_eq!(status, StatusCode::NO_CONTENT);
    let (status, _) = with_token(&app, &token, "GET", "/api/workspace", None).await;
    assert_eq!(status, StatusCode::UNAUTHORIZED);
}
