use std::collections::{BTreeMap, BTreeSet};

use axum::Router;
use axum::body::Body;
use axum::http::{HeaderMap, Request, StatusCode};
use http_body_util::BodyExt;
use owlee_server::s3::S3Config;
use owlee_server::{
    AppState, MapResolver, TestSession, boot, editor_session, member_session, router,
    testing_config,
};
use serde_json::{Map, Value, json};
use tower::ServiceExt;

use crate::fake_s3;

const EVENT_ID: &str = "22222222222222222222222222222222";
const REPLAY_ID: &str = "33333333333333333333333333333333";
const BUNDLE_ID: &str = "sourcemap-bundle-1";
const TRACE_ID: &str = "5b8efff798038103d269b633813fc60c";
const PRIVACY_USER: &str = "ada%40example.com";

/// Every scope a token can hold, as `api_tokens::PRODUCTS` lists them. The
/// table is private to the server, so a new scope must be added here too.
const GRANTABLE: [&str; 39] = [
    "errors:read",
    "errors:write",
    "errors:delete",
    "replays:read",
    "sourcemaps:write",
    "projects:read",
    "projects:write",
    "projects:delete",
    "status:read",
    "status:write",
    "status:delete",
    "agents:read",
    "agents:write",
    "agents:delete",
    "notifications:read",
    "notifications:write",
    "notifications:delete",
    "insights:read",
    "insights:write",
    "insights:delete",
    "domains:read",
    "domains:write",
    "domains:delete",
    "telemetry:read",
    "sources:read",
    "sources:write",
    "sources:delete",
    "workspace:read",
    "workspace:write",
    "workspace:delete",
    "members:read",
    "members:write",
    "members:delete",
    "audit:read",
    "privacy:read",
    "privacy:delete",
    "admin:read",
    "admin:write",
    "admin:delete",
];

/// For sentry-cli uploads, outside this document.
const UNDOCUMENTED_SCOPES: [&str; 1] = ["sourcemaps:write"];

async fn send(
    app: &Router,
    method: &str,
    uri: &str,
    body: Option<&Value>,
    headers: &[(&str, String)],
) -> (StatusCode, HeaderMap, Value) {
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
    let headers = response.headers().clone();
    let bytes = response.into_body().collect().await.unwrap().to_bytes();
    let json = if bytes.is_empty() {
        Value::Null
    } else {
        serde_json::from_slice(&bytes)
            .unwrap_or_else(|_| panic!("{method} {uri}: {}", String::from_utf8_lossy(&bytes)))
    };
    (status, headers, json)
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

/// Rewrites `#/components/schemas/X` to `#/$defs/X` and closes every object
/// schema with `unevaluatedProperties: false`, so a field the server sends but
/// the document lacks fails like a missing one. A member of `allOf` stays open
/// at its top (`X__open`), because its parent sees the merged properties.
fn strict(schema: &Value, open_top: bool) -> Value {
    match schema {
        Value::Object(object) => {
            let mut out = Map::new();
            for (key, value) in object {
                let value = match (key.as_str(), value) {
                    ("$ref", Value::String(target)) => {
                        let name = target
                            .strip_prefix("#/components/schemas/")
                            .unwrap_or_else(|| panic!("unexpected $ref {target}"));
                        let suffix = if open_top { "__open" } else { "" };
                        Value::String(format!("#/$defs/{name}{suffix}"))
                    }
                    ("allOf", Value::Array(members)) => {
                        Value::Array(members.iter().map(|member| strict(member, true)).collect())
                    }
                    _ => strict(value, false),
                };
                out.insert(key.clone(), value);
            }
            let is_object_schema =
                object.contains_key("properties") || object.contains_key("allOf");
            if is_object_schema && !open_top {
                out.insert("unevaluatedProperties".into(), Value::Bool(false));
            }
            Value::Object(out)
        }
        Value::Array(items) => Value::Array(items.iter().map(|item| strict(item, false)).collect()),
        other => other.clone(),
    }
}

struct Contract {
    defs: Map<String, Value>,
}

impl Contract {
    fn new(document: &Value) -> Self {
        let mut defs = Map::new();
        for (name, schema) in document["components"]["schemas"].as_object().unwrap() {
            defs.insert(name.clone(), strict(schema, false));
            defs.insert(format!("{name}__open"), strict(schema, true));
        }
        Self { defs }
    }

    /// Every violation of `schema` by `instance`, one line each.
    fn violations(&self, schema: &Value, instance: &Value) -> Vec<String> {
        let mut root = strict(schema, false);
        root["$defs"] = Value::Object(self.defs.clone());
        let validator = jsonschema::draft202012::options()
            .should_validate_formats(true)
            .build(&root)
            .expect("the schema compiles");
        validator
            .iter_errors(instance)
            .map(|error| format!("{}: {error}", error.instance_path()))
            .collect()
    }
}

fn resolve<'a>(document: &'a Value, item: &'a Value) -> &'a Value {
    match item["$ref"].as_str() {
        Some(target) => document
            .pointer(target.trim_start_matches('#'))
            .unwrap_or_else(|| panic!("dangling $ref {target}")),
        None => item,
    }
}

struct Operation {
    id: String,
    method: String,
    path: String,
    scope: String,
    parameters: Vec<Value>,
    request_schema: Option<Value>,
    /// `None` for a success with no body, such as 204.
    success: (StatusCode, Option<Value>),
}

fn operations(document: &Value) -> Vec<Operation> {
    let mut found = Vec::new();
    for (path, item) in document["paths"].as_object().unwrap() {
        let shared = item["parameters"].as_array().cloned().unwrap_or_default();
        for (method, operation) in item.as_object().unwrap() {
            if method == "parameters" {
                continue;
            }
            let mut parameters: Vec<Value> = shared
                .iter()
                .chain(operation["parameters"].as_array().into_iter().flatten())
                .map(|parameter| resolve(document, parameter).clone())
                .collect();
            parameters.dedup_by(|a, b| a["name"] == b["name"] && a["in"] == b["in"]);
            let request_schema = operation
                .pointer("/requestBody/content/application~1json/schema")
                .cloned();
            let responses = operation["responses"].as_object().unwrap();
            let (code, response) = responses
                .iter()
                .find(|(code, _)| code.starts_with('2'))
                .unwrap_or_else(|| panic!("{method} {path} documents no 2xx"));
            let schema = resolve(document, response)
                .pointer("/content/application~1json/schema")
                .cloned();
            assert!(
                schema.is_some() || code == "204",
                "{method} {path} {code} has no JSON schema"
            );
            found.push(Operation {
                id: operation["operationId"].as_str().unwrap().to_owned(),
                method: method.to_uppercase(),
                path: path.clone(),
                scope: operation["x-required-scope"]
                    .as_str()
                    .unwrap_or_else(|| panic!("{method} {path} has no x-required-scope"))
                    .to_owned(),
                parameters,
                request_schema,
                success: (code.parse().unwrap(), schema),
            });
        }
    }
    found
}

/// Deletes that must run after the other deletes, in this order: deleting a
/// link host deletes its links, deleting a site unlinks its hosts, the privacy
/// delete removes the seeded event and replay, deleting the app deletes its
/// issues, and deleting the workspace deletes everything, so it is the very
/// last operation.
const LAST_DELETES: [&str; 5] = [
    "delete_link_host",
    "delete_site",
    "delete_privacy_errors",
    "delete_error_app",
    "delete_workspace",
];

/// Reads first and deletes last, so every operation finds the seeded rows.
/// Deeper paths go first, so a replay is deleted before its app.
fn order(operation: &Operation) -> (u8, usize, std::cmp::Reverse<usize>) {
    let method = match operation.method.as_str() {
        "GET" | "HEAD" => 0,
        "DELETE" => 2,
        _ => 1,
    };
    let last = LAST_DELETES
        .iter()
        .position(|id| *id == operation.id)
        .map_or(0, |index| index + 1);
    (
        method,
        last,
        std::cmp::Reverse(operation.path.matches('/').count()),
    )
}

struct Seed {
    project_id: String,
    app_id: String,
    issue_id: String,
    event_id: String,
    /// A local HTTP target that answers `GET /health`, for monitor checks.
    target: String,
    monitor_id: String,
    agent_id: String,
    page_id: String,
    maint_page_id: String,
    incident_id: String,
    update_id: String,
    maintenance_id: String,
    channel_id: String,
    site_id: String,
    visitor_id: String,
    link_host_id: String,
    link_id: String,
    source_id: String,
    log_id: String,
    /// A project of its own, so `delete_project` leaves the others.
    spare_project_id: String,
    invitation_id: String,
    membership_id: String,
    /// A domain of its own, unverified, whose TXT record the DNS stub holds.
    domain_id: String,
    /// An account the root manages through the admin routes.
    user_id: String,
    /// A bucket on the fake S3 server, for `save_storage_bucket`.
    bucket: S3Config,
}

const SEGMENT_ID: &str = "0";

impl Seed {
    /// Ids by the resource the path names, so a route for a new resource fails here until it is seeded.
    fn path_value(&self, path: &str, name: &str) -> &str {
        match (path.split('/').nth(1), name) {
            (_, "event_id") | (Some("error-events"), "id") => &self.event_id,
            (_, "replay_id") => REPLAY_ID,
            (_, "segment_id") => SEGMENT_ID,
            (_, "bundle_id") => BUNDLE_ID,
            (_, "update_id") => &self.update_id,
            (Some("error-apps"), "id") => &self.app_id,
            (Some("error-issues"), "id") => &self.issue_id,
            (Some("monitors"), "id") => &self.monitor_id,
            (Some("agents"), "id") => &self.agent_id,
            (Some("pages"), "id") => &self.page_id,
            (Some("incidents"), "id") => &self.incident_id,
            (Some("maintenances"), "id") => &self.maintenance_id,
            (Some("notifications"), "id") => &self.channel_id,
            (Some("sites"), "id") => &self.site_id,
            (Some("sites"), "dimension") => "path",
            // An unknown event has empty properties.
            (Some("sites"), "name") => "signup",
            (Some("sites"), "visitor_id") => &self.visitor_id,
            (Some("link-hosts"), "id") => &self.link_host_id,
            (Some("links"), "id") => &self.link_id,
            (Some("links"), "dimension") => "country",
            (Some("logs"), "id") => &self.log_id,
            (Some("services"), "service") => "api",
            (Some("traces"), "trace_id") => TRACE_ID,
            (Some("telemetry-sources"), "id") => &self.source_id,
            (Some("projects"), "id") => &self.spare_project_id,
            (Some("members"), "id") => &self.membership_id,
            (Some("invitations"), "id") => &self.invitation_id,
            (Some("domains"), "id") => &self.domain_id,
            (Some("admin"), "id") => &self.user_id,
            _ => panic!("no seeded value for {{{name}}} in {path}"),
        }
    }

    /// A required query parameter, already encoded.
    fn query_value(operation_id: &str, name: &str) -> &'static str {
        match (operation_id, name) {
            ("export_privacy_errors" | "delete_privacy_errors", "user") => PRIVACY_USER,
            _ => panic!("{operation_id} needs ?{name}"),
        }
    }

    /// The URI and JSON body that call `operation` on the seeded rows.
    fn request(&self, operation: &Operation) -> (String, Option<Value>) {
        let mut uri = format!("/api{}", operation.path);
        let mut query = Vec::new();
        for parameter in &operation.parameters {
            let name = parameter["name"].as_str().unwrap();
            match parameter["in"].as_str().unwrap() {
                "path" => {
                    uri = uri.replace(
                        &format!("{{{name}}}"),
                        self.path_value(&operation.path, name),
                    );
                }
                "query" if parameter["required"] == json!(true) => {
                    query.push(format!("{name}={}", Self::query_value(&operation.id, name)));
                }
                "query" => {}
                other => panic!("{}: unexpected parameter location {other}", operation.id),
            }
        }
        if !query.is_empty() {
            uri = format!("{uri}?{}", query.join("&"));
        }
        let body = operation
            .request_schema
            .as_ref()
            .map(|_| self.body(&operation.id));
        (uri, body)
    }

    fn body(&self, operation_id: &str) -> Value {
        let target = format!("http://{}/health", self.target);
        let project_id = &self.project_id;
        match operation_id {
            "create_monitor" => json!({
                "project_id": project_id, "name": "Contract", "job_type": "http",
                "url": target, "interval_seconds": 60, "timeout_ms": 3000,
            }),
            // The token reads the URL with its secret redacted, and sending
            // it back keeps the saved `?key=`.
            "update_monitor" => json!({ "name": "Renamed", "job_type": "http", "url": target }),
            // Still active, since `run_monitor_check` returns 409 for a paused monitor.
            "set_monitor_active" => json!({ "active": true }),
            "rename_agent" => json!({ "name": "dc2" }),
            "create_agent" => json!({ "project_id": project_id, "name": "dc3" }),
            "test_monitor" => {
                json!({ "project_id": project_id, "name": "Probe", "job_type": "http", "url": target })
            }
            "create_domain" => json!({ "domain": "other.example" }),
            // The seeded membership is a member, not the owner.
            "change_member_role" => json!({ "role": "admin" }),
            "create_invitation" => json!({ "email": "second@example.com", "role": "member" }),
            // Opening registration needs a mail server.
            "set_registration" => json!({ "open": false }),
            "set_instance_quotas" => json!({ "error_daily": 100_000, "analytics_daily": 100_000 }),
            "save_smtp_settings" => json!({
                "host": "smtp.example.com", "port": 587, "username": null, "password": null,
                "from": "owlee@example.com",
            }),
            "create_user" => json!({
                "email": "contract-new@example.com", "password": "correct-horse-battery",
                "display_name": null,
            }),
            "set_user_installation_admin" => json!({ "admin": false }),
            "set_user_disabled" => json!({ "disabled": false }),
            "set_user_password" => json!({ "password": "another-horse-battery" }),
            "save_storage_bucket" => json!({
                "endpoint": self.bucket.endpoint, "region": self.bucket.region,
                "bucket": self.bucket.bucket, "prefix": self.bucket.prefix,
                "access_key_id": self.bucket.access_key_id,
                "secret_access_key": self.bucket.secret_access_key,
                "path_style": self.bucket.path_style,
            }),
            // `true` is 409 while no bucket is saved.
            "set_blob_storage" => json!({ "blobs_in_s3": false }),
            "create_status_page" => json!({
                "project_id": project_id, "title": "Contract", "slug": "contract",
                "monitor_ids": [self.monitor_id],
            }),
            "update_status_page" => {
                json!({ "title": "Status", "slug": "status", "monitor_ids": [self.monitor_id] })
            }
            "create_incident" => json!({
                "project_id": project_id, "title": "Contract", "status": "investigating",
                "impact": "minor", "message": "Looking",
            }),
            "edit_incident" => json!({ "title": "API slow", "impact": "major" }),
            "add_incident_update" => {
                json!({ "status": "monitoring", "message": "Fixed, watching." })
            }
            "edit_incident_update" => json!({ "message": "Looking into it." }),
            "create_maintenance" => self.maintenance("Contract"),
            "update_maintenance" => json!({
                "title": "Disk swap", "message": "New disks.", "page_id": self.maint_page_id,
                "monitor_ids": [], "starts_at": "2030-01-01T00:00:00.000Z",
                "ends_at": "2030-01-01T02:00:00.000Z",
            }),
            "create_notification_channel" => json!({
                "name": "Contract", "provider": "email", "config": { "to": "ops@example.com" },
                "monitor_ids": [],
            }),
            "update_notification_channel" => json!({
                "name": "Ops", "provider": "email", "config": { "to": "oncall@example.com" },
                "enabled": true, "error_issues": false, "monitor_ids": [self.monitor_id],
            }),
            "create_site" => {
                json!({ "project_id": project_id, "name": "Blog", "domain": "blog.example" })
            }
            "update_site" => {
                json!({ "name": "Docs", "domain": "docs.example", "color": "#10b981" })
            }
            "set_site_quota" => json!({ "daily_quota": 5000 }),
            "set_site_origin" => json!({ "accept_without_origin": true }),
            "update_site_public" => json!({
                "enabled": true, "slug": "docs-stats", "threshold": 0,
                "sections": ["pageviews", "visitors"],
            }),
            "create_link_host" => json!({ "hostname": "l.docs.example", "site_id": self.site_id }),
            // The same hostname, so the link stays on a verified host.
            "update_link_host" => json!({
                "hostname": "go.docs.example", "site_id": self.site_id, "note": "Docs",
            }),
            "create_link" => json!({
                "project_id": project_id, "host_id": self.link_host_id, "slug": "second",
                "destination": "https://example.org/2",
            }),
            "update_link" => json!({
                "host_id": self.link_host_id, "slug": "start",
                "destination": "https://example.org/start", "redirect_type": "permanent",
            }),
            "update_link_public" => json!({
                "enabled": true, "slug": "start-stats", "threshold": 0, "sections": ["clicks"],
            }),
            "create_telemetry_source" => json!({ "project_id": project_id, "name": "contract" }),
            "update_telemetry_source" => json!({ "name": "renamed", "dailyQuota": 1000 }),
            "create_project" => json!({ "name": "Contract two", "color": "#0ea5e9" }),
            "update_project" => json!({ "name": "Contract renamed", "color": "#4f46e5" }),
            "rename_workspace" => json!({ "name": "Contract workspace" }),
            "rename_error_app" => json!({ "name": "Contract app", "platform": "node" }),
            "create_error_app" => {
                json!({ "name": "Billing", "platform": "node", "project_id": self.project_id })
            }
            "set_error_app_quota" => json!({ "daily_quota": 5000 }),
            "set_error_app_protection" => json!({
                "allowedDomains": ["https://shop.example.com/cart"],
                "inboundFilters": ["localhost"],
                "spikeProtection": true,
            }),
            "set_error_app_replays" => {
                json!({ "enabled": true, "dailyBytes": 1_048_576, "hourlyLimit": 50 })
            }
            "bulk_update_issue_status" => json!({ "ids": [self.issue_id], "status": "ignored" }),
            "update_issue_status" => json!({ "status": "resolved" }),
            // An unknown id, so `delete_issue` still finds the seeded issue.
            "bulk_delete_issues" => json!({ "ids": ["unknown"] }),
            other => panic!("no request body for {other}"),
        }
    }

    fn maintenance(&self, title: &str) -> Value {
        maintenance_body(
            &self.project_id,
            title,
            &self.maint_page_id,
            &self.monitor_id,
        )
    }
}

fn maintenance_body(project_id: &str, title: &str, page_id: &str, monitor_id: &str) -> Value {
    json!({
        "project_id": project_id, "title": title, "message": "New disks.", "page_id": page_id,
        "monitor_ids": [monitor_id], "starts_at": "2030-01-01T00:00:00.000Z",
        "ends_at": "2030-01-01T01:00:00.000Z",
    })
}

/// A cookie POST that must succeed.
async fn create(app: &Router, editor: &TestSession, uri: &str, body: Value) -> Value {
    let (status, _, created) = send(app, "POST", uri, Some(&body), &cookie(editor)).await;
    assert!(status.is_success(), "POST {uri}: {status} {created}");
    created
}

fn id(value: &Value) -> String {
    value["id"]
        .as_str()
        .unwrap_or_else(|| panic!("no id in {value}"))
        .to_owned()
}

async fn local_target() -> String {
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let address = listener.local_addr().unwrap().to_string();
    tokio::spawn(async move {
        axum::serve(
            listener,
            Router::new().route("/health", axum::routing::get(|| async { "ok" })),
        )
        .await
        .unwrap();
    });
    address
}

async fn seed(app: &Router, state: &AppState, dns: &MapResolver, editor: &TestSession) -> Seed {
    let errors = seed_errors(app, editor).await;
    seed_bundle(state, &errors.app_id, editor.workspace_id).await;
    let project = editor.project_id.to_string();

    // Status and notifications.
    let target = local_target().await;
    let monitor_id = id(&create(
        app,
        editor,
        "/api/monitors",
        json!({
            "project_id": project, "name": "API", "job_type": "http",
            "url": format!("http://{target}/health?key=s3cret"), "interval_seconds": 60,
            "timeout_ms": 3000,
        }),
    )
    .await);
    let agent_id = id(&create(
        app,
        editor,
        "/api/agents",
        json!({ "project_id": project, "name": "dc1" }),
    )
    .await);
    let page_id = id(&create(
        app,
        editor,
        "/api/pages",
        json!({
            "project_id": project, "title": "Status", "slug": "status", "monitor_ids": [monitor_id],
        }),
    )
    .await);
    // Its own page, so deleting `page_id` keeps the maintenance window.
    let maint_page_id = id(&create(
        app,
        editor,
        "/api/pages",
        json!({
            "project_id": project, "title": "Maintenance", "slug": "maint", "monitor_ids": [],
        }),
    )
    .await);
    let incident = create(app, editor, "/api/incidents", json!({
        "project_id": project, "title": "API down", "status": "investigating", "impact": "minor",
        "message": "Looking", "page_id": page_id, "monitor_id": monitor_id,
    }))
    .await;
    let maintenance_id = id(&create(
        app,
        editor,
        "/api/maintenances",
        maintenance_body(&project, "Disk swap", &maint_page_id, &monitor_id),
    )
    .await);
    // Email, because a webhook URL goes through the outbound URL check.
    let channel_id = id(&create(
        app,
        editor,
        "/api/notifications",
        json!({
            "name": "Ops", "provider": "email", "config": { "to": "ops@example.com" },
            "monitor_ids": [monitor_id],
        }),
    )
    .await);

    // Insights. The default test config accepts events without a verified domain.
    let site = create(
        app,
        editor,
        "/api/sites",
        json!({
            "project_id": project, "name": "Docs", "domain": "docs.example",
        }),
    )
    .await;
    let site_id = id(&site);
    let (status, _, body) = send(
        app,
        "POST",
        "/api/receive",
        Some(&json!({
            "site": site["public_id"], "type": "pageview", "url": "https://docs.example/start",
            "hostname": "docs.example",
        })),
        &[
            ("user-agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_5) AppleWebKit/537.36 Chrome/128.0.0.0 Safari/537.36".to_owned()),
            ("origin", "https://docs.example".to_owned()),
        ],
    )
    .await;
    assert_eq!(status, StatusCode::ACCEPTED, "{body}");
    let (_, _, visitors) = send(
        app,
        "GET",
        &format!("/api/sites/{site_id}/visitors"),
        None,
        &cookie(editor),
    )
    .await;
    let visitor_id = visitors["rows"][0]["id"]
        .as_str()
        .unwrap_or_else(|| panic!("no visitor in {visitors}"))
        .to_owned();
    let link_host_id = id(&create(
        app,
        editor,
        "/api/link-hosts",
        json!({
            "hostname": "go.docs.example", "site_id": site_id,
        }),
    )
    .await);
    // As if the TXT records of the workspace's domains resolved, so the host
    // is on a verified domain.
    sqlx::query("UPDATE domains SET verified = 1 WHERE workspace_id = $1")
        .bind(editor.workspace_id.to_string())
        .execute(state.db.pool())
        .await
        .unwrap();
    let link_id = id(&create(
        app,
        editor,
        "/api/links",
        json!({
            "project_id": project, "host_id": link_host_id, "slug": "start",
            "destination": "https://example.org",
        }),
    )
    .await);

    // Telemetry: one span and one log of the same trace, stamped now, so the
    // default ranges of the reads hold them.
    let source = create(
        app,
        editor,
        "/api/telemetry-sources",
        json!({ "project_id": project, "name": "api" }),
    )
    .await;
    let ingest = bearer(source["token"].as_str().unwrap());
    let now = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .unwrap()
        .as_nanos();
    let resource =
        json!({ "attributes": [{ "key": "service.name", "value": { "stringValue": "api" } }] });
    let spans = json!({ "resourceSpans": [{ "resource": resource, "scopeSpans": [{ "spans": [{
        "traceId": TRACE_ID, "spanId": "eee19b7ec3c1b174", "name": "GET /", "kind": 2,
        "startTimeUnixNano": now.to_string(), "endTimeUnixNano": (now + 10_000_000).to_string(),
    }] }] }] });
    let logs = json!({ "resourceLogs": [{ "resource": resource, "scopeLogs": [{ "logRecords": [{
        "timeUnixNano": now.to_string(), "severityNumber": 9, "severityText": "INFO",
        "traceId": TRACE_ID, "spanId": "eee19b7ec3c1b174", "body": { "stringValue": "served /" },
    }] }] }] });
    for (uri, body) in [("/otlp/v1/traces", spans), ("/otlp/v1/logs", logs)] {
        let (status, _, reply) = send(app, "POST", uri, Some(&body), &ingest).await;
        assert_eq!(status, StatusCode::OK, "{uri}: {reply}");
    }
    let (_, _, page) = send(app, "GET", "/api/logs", None, &cookie(editor)).await;
    let log_id = page["items"][0]["id"]
        .as_str()
        .unwrap_or_else(|| panic!("no log in {page}"))
        .to_owned();

    // The workspace. The error event above has the user the privacy routes ask about.
    let spare_project_id =
        id(&create(app, editor, "/api/projects", json!({ "name": "Contract" })).await);
    let invitation_id = id(&create(
        app,
        editor,
        "/api/invitations",
        json!({
            "email": "invitee@example.com", "role": "member",
        }),
    )
    .await);
    let member = member_session(state, editor.workspace_id).await.unwrap();
    let (_, _, members) = send(app, "GET", "/api/members", None, &cookie(editor)).await;
    let membership_id = members
        .as_array()
        .unwrap_or_else(|| panic!("members: {members}"))
        .iter()
        .find(|row| row["user_id"] == json!(member.user_id.to_string()))
        .map(id)
        .unwrap_or_else(|| panic!("no membership of the member in {members}"));

    // Not `docs.example`, which the link host needs verified.
    let domain = create(
        app,
        editor,
        "/api/domains",
        json!({ "domain": "contract.example" }),
    )
    .await;
    dns.set(
        "_owlee-verify.contract.example",
        vec![domain["verify_value"].as_str().unwrap().to_owned()],
    );

    // Admin. It owns no workspace, so `delete_user` can delete it.
    let user = create(
        app,
        editor,
        "/api/admin/users",
        json!({
            "email": "contract-user@example.com", "password": "correct-horse-battery",
            "display_name": "Contract",
        }),
    )
    .await;
    let (bucket, _fake) = fake_s3::start().await;

    Seed {
        project_id: project,
        app_id: errors.app_id,
        issue_id: errors.issue_id,
        event_id: errors.event_id,
        target,
        monitor_id,
        agent_id,
        page_id,
        maint_page_id,
        incident_id: id(&incident),
        update_id: incident["updates"][0]["id"].as_str().unwrap().to_owned(),
        maintenance_id,
        channel_id,
        site_id,
        visitor_id,
        link_host_id,
        link_id,
        source_id: id(&source),
        log_id,
        spare_project_id,
        invitation_id,
        membership_id,
        domain_id: id(&domain),
        user_id: id(&user),
        bucket,
    }
}

struct ErrorsSeed {
    app_id: String,
    issue_id: String,
    event_id: String,
}

async fn seed_errors(app: &Router, editor: &TestSession) -> ErrorsSeed {
    let project_id = editor.project_id.to_string();
    let (status, _, created) = send(
        app,
        "POST",
        "/api/error-apps",
        Some(&json!({ "name": "Checkout", "platform": "javascript", "project_id": project_id })),
        &cookie(editor),
    )
    .await;
    assert_eq!(status, StatusCode::OK, "{created}");
    let app_id = created["id"].as_str().unwrap().to_owned();
    let key = created["publicKey"].as_str().unwrap();
    let event = json!({
        "event_id": EVENT_ID,
        "level": "error",
        "platform": "javascript",
        "environment": "production",
        "release": "shop@1.4.0",
        "server_name": "web-1",
        "logger": "app",
        "sdk": { "name": "sentry.javascript.browser", "version": "8.0.0" },
        "user": { "email": "ada@example.com" },
        "tags": { "browser": "Firefox", "replayId": REPLAY_ID },
        "contexts": { "os": { "name": "Linux" } },
        "breadcrumbs": { "values": [
            { "timestamp": 1_700_000_000.0, "category": "ui.click", "message": "Pay", "level": "info" }
        ] },
        "exception": { "values": [{
            "type": "TypeError",
            "value": "cart is undefined",
            "mechanism": { "type": "onerror", "handled": false },
            "stacktrace": { "frames": [{
                "filename": "app.js",
                "function": "checkout",
                "lineno": 12,
                "colno": 4,
                "in_app": true,
                "context_line": "cart.total()",
                "pre_context": ["function checkout() {"],
                "post_context": ["}"],
            }] },
        }] },
    });
    let (status, _, body) = send(
        app,
        "POST",
        &format!("/api/{app_id}/store/"),
        Some(&event),
        &[(
            "x-sentry-auth",
            format!("Sentry sentry_key={key}, sentry_version=7"),
        )],
    )
    .await;
    assert_eq!(status, StatusCode::OK, "{body}");
    let (status, _, body) = send(
        app,
        "PUT",
        &format!("/api/error-apps/{app_id}/replays-settings"),
        Some(&json!({ "enabled": true, "dailyBytes": 536_870_912, "hourlyLimit": 1000 })),
        &cookie(editor),
    )
    .await;
    assert_eq!(status, StatusCode::OK, "{body}");
    let replay_event = json!({
        "type": "replay_event",
        "replay_id": REPLAY_ID,
        "event_id": REPLAY_ID,
        "replay_type": "session",
        "segment_id": 0,
        "timestamp": 1_700_000_001.0,
        "replay_start_timestamp": 1_700_000_000.0,
        "urls": ["https://shop.example/cart"],
        "release": "shop@1.4.0",
        "environment": "production",
        "user": { "email": "ada@example.com" },
    })
    .to_string();
    let recording = "{\"segment_id\":0}\n[{\"type\":4,\"data\":{},\"timestamp\":1700000000000}]";
    let envelope = format!(
        "{{\"event_id\":\"{REPLAY_ID}\"}}\n{{\"type\":\"replay_event\"}}\n{replay_event}\n{{\"type\":\"replay_recording\",\"length\":{}}}\n{recording}\n",
        recording.len()
    );
    let response = app
        .clone()
        .oneshot(
            Request::builder()
                .method("POST")
                .uri(format!("/api/{app_id}/envelope/?sentry_key={key}"))
                .body(Body::from(envelope))
                .unwrap(),
        )
        .await
        .unwrap();
    assert_eq!(response.status(), StatusCode::OK);
    assert!(response.headers().get("x-sentry-rate-limits").is_none());
    let (_, _, feed) = send(
        app,
        "GET",
        &format!("/api/error-issues?app_id={app_id}"),
        None,
        &cookie(editor),
    )
    .await;
    let issue_id = feed["issues"][0]["id"].as_str().unwrap().to_owned();
    let (_, _, events) = send(
        app,
        "GET",
        &format!("/api/error-issues/{issue_id}/events"),
        None,
        &cookie(editor),
    )
    .await;
    let event_id = events["items"][0]["id"].as_str().unwrap().to_owned();
    ErrorsSeed {
        app_id,
        issue_id,
        event_id,
    }
}

/// Rows as an upload stores them. `tests/sourcemaps.rs` covers the upload itself.
async fn seed_bundle(state: &owlee_server::AppState, app_id: &str, workspace_id: impl ToString) {
    let pool = state.db.pool();
    sqlx::query(
        "INSERT INTO sourcemap_bundles (id, workspace_id, checksum, release, dist, file_count, skipped_count, created_at) \
         VALUES ($1, $2, $3, 'shop@1.4.0', NULL, 1, 0, 1700000000000)",
    )
    .bind(BUNDLE_ID)
    .bind(workspace_id.to_string())
    .bind("0".repeat(40))
    .execute(pool)
    .await
    .unwrap();
    sqlx::query("INSERT INTO sourcemap_bundle_apps (bundle_id, app_id) VALUES ($1, $2)")
        .bind(BUNDLE_ID)
        .bind(app_id)
        .execute(pool)
        .await
        .unwrap();
    sqlx::query(
        "INSERT INTO sourcemap_files (app_id, debug_id, bundle_id, url, map_gz, minified_gz, size, last_used_at) \
         VALUES ($1, 'a0000000-0000-4000-8000-000000000001', $2, '~/app.js.map', $3, NULL, 3, 1700000000000)",
    )
    .bind(app_id)
    .bind(BUNDLE_ID)
    .bind(vec![1u8, 2, 3])
    .execute(pool)
    .await
    .unwrap();
}

/// A token of the workspace owner with no resource limit, which the
/// workspace-wide routes require.
async fn token(app: &Router, editor: &TestSession, name: &str, scopes: &[&str]) -> String {
    let (status, _, created) = send(
        app,
        "POST",
        "/api/api-tokens",
        Some(&json!({ "name": name, "scopes": scopes, "expires_in_days": null })),
        &cookie(editor),
    )
    .await;
    assert_eq!(status, StatusCode::CREATED, "{created}");
    created["token"].as_str().unwrap().to_owned()
}

async fn all_scopes_token(app: &Router, editor: &TestSession) -> String {
    token(app, editor, "Contract", &GRANTABLE).await
}

/// The app, its DNS stub, and the workspace owner, made root so a token can
/// hold the `admin` scopes.
async fn sqlite_app() -> (Router, AppState, MapResolver, TestSession) {
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join("owlee.sqlite");
    let _keep = Box::leak(Box::new(dir));
    let mut state = boot(testing_config(path)).await.unwrap();
    let dns = MapResolver::default();
    state.dns = std::sync::Arc::new(dns.clone());
    let editor = editor_session(&state).await.unwrap();
    sqlx::query("UPDATE installation_state SET root_user_id = $1 WHERE id = 1")
        .bind(editor.user_id.to_string())
        .execute(state.db.pool())
        .await
        .unwrap();
    (router(state.clone()), state, dns, editor)
}

async fn served_document(app: &Router) -> Value {
    let (status, _, document) = send(app, "GET", "/api/v1/openapi.json", None, &[]).await;
    assert_eq!(status, StatusCode::OK);
    document
}

#[tokio::test]
async fn every_documented_operation_matches_the_router() {
    let (app, state, dns, editor) = sqlite_app().await;
    let seed = seed(&app, &state, &dns, &editor).await;
    let token = all_scopes_token(&app, &editor).await;
    let document = served_document(&app).await;
    let contract = Contract::new(&document);

    let mut operations = operations(&document);
    operations.sort_by_key(order);
    assert_eq!(
        operations.len(),
        135,
        "the walk found every operation in the document"
    );

    let mut failures = BTreeMap::new();
    for operation in &operations {
        let (uri, body) = seed.request(operation);
        if let (Some(schema), Some(body)) = (&operation.request_schema, &body) {
            let violations = contract.violations(schema, body);
            assert!(
                violations.is_empty(),
                "{} request body: {violations:#?}",
                operation.id
            );
        }
        let (status, _, response) = send(
            &app,
            &operation.method,
            &uri,
            body.as_ref(),
            &bearer(&token),
        )
        .await;
        let (expected, schema) = &operation.success;
        let mut problems = Vec::new();
        if status != *expected {
            problems.push(format!(
                "status {status}, documented {expected}: {response}"
            ));
        } else if let Some(schema) = schema {
            problems.extend(contract.violations(schema, &response));
        } else if response != Value::Null {
            problems.push(format!("documented no body, got {response}"));
        }
        if !problems.is_empty() {
            failures.insert(
                format!("{} {} ({})", operation.method, operation.path, operation.id),
                problems,
            );
        }
    }
    assert!(
        failures.is_empty(),
        "the router disagrees with openapi/v1.json: {failures:#?}"
    );
}

/// For each operation, a token without its `x-required-scope` gets 403
/// `missing_scope`, and a token with only that scope gets past the scope
/// check. The scope check runs before the handler, so the call without the
/// scope changes nothing. The call with it runs for real, in the contract
/// order, so each delete still finds its row.
#[tokio::test]
async fn each_operation_needs_its_documented_scope() {
    let (app, state, dns, editor) = sqlite_app().await;
    let seed = seed(&app, &state, &dns, &editor).await;
    let document = served_document(&app).await;
    let mut operations = operations(&document);
    operations.sort_by_key(order);

    let documented: BTreeSet<&str> = operations.iter().map(|op| op.scope.as_str()).collect();
    let expected: BTreeSet<&str> = GRANTABLE
        .into_iter()
        .filter(|scope| !UNDOCUMENTED_SCOPES.contains(scope))
        .collect();
    assert_eq!(
        documented, expected,
        "every grantable scope reaches a documented operation, and only those"
    );

    let mut only = BTreeMap::new();
    let mut without = BTreeMap::new();
    for scope in &documented {
        let others: Vec<&str> = GRANTABLE.into_iter().filter(|s| s != scope).collect();
        only.insert(
            *scope,
            token(&app, &editor, &format!("Only {scope}"), &[scope]).await,
        );
        without.insert(
            *scope,
            token(&app, &editor, &format!("Without {scope}"), &others).await,
        );
    }

    let mut failures = BTreeMap::new();
    for operation in &operations {
        let (uri, body) = seed.request(operation);
        let scope = operation.scope.as_str();
        let mut problems = Vec::new();
        let (status, _, response) = send(
            &app,
            &operation.method,
            &uri,
            body.as_ref(),
            &bearer(&without[scope]),
        )
        .await;
        if status != StatusCode::FORBIDDEN || response["code"] != "missing_scope" {
            problems.push(format!("without {scope}: {status} {response}"));
        }
        let (status, _, response) = send(
            &app,
            &operation.method,
            &uri,
            body.as_ref(),
            &bearer(&only[scope]),
        )
        .await;
        if matches!(status, StatusCode::UNAUTHORIZED | StatusCode::FORBIDDEN) {
            problems.push(format!("with only {scope}: {status} {response}"));
        }
        if !problems.is_empty() {
            failures.insert(
                format!("{} {} ({})", operation.method, operation.path, operation.id),
                problems,
            );
        }
    }
    assert!(
        failures.is_empty(),
        "x-required-scope is wrong: {failures:#?}"
    );
}

#[tokio::test]
async fn mcp_tools_are_documented_operations() {
    let (app, _state, _dns, editor) = sqlite_app().await;
    let token = all_scopes_token(&app, &editor).await;
    let document = served_document(&app).await;
    let (status, _, reply) = send(
        &app,
        "POST",
        "/api/mcp",
        Some(&json!({ "jsonrpc": "2.0", "id": 1, "method": "tools/list" })),
        &bearer(&token),
    )
    .await;
    assert_eq!(status, StatusCode::OK, "{reply}");
    let tools: Vec<&str> = reply["result"]["tools"]
        .as_array()
        .unwrap()
        .iter()
        .map(|tool| tool["name"].as_str().unwrap())
        .collect();
    // Clients call tools by name, so these names never change.
    for name in [
        "add_incident_update",
        "create_error_app",
        "create_incident",
        "create_link",
        "create_maintenance",
        "create_monitor",
        "create_notification_channel",
        "create_project",
        "create_site",
        "create_status_page",
        "create_telemetry_source",
        "get_event",
        "get_event_properties",
        "get_incident",
        "get_issue",
        "get_link_overview",
        "get_log",
        "get_log_facets",
        "get_monitor",
        "get_service",
        "get_site",
        "get_site_breakdown",
        "get_site_overview",
        "get_site_realtime",
        "get_site_vitals",
        "get_status_page",
        "get_trace",
        "get_workspace",
        "list_audit_events",
        "list_domains",
        "list_error_apps",
        "list_incidents",
        "list_invitations",
        "list_issue_events",
        "list_issues",
        "list_links",
        "list_maintenances",
        "list_members",
        "list_monitors",
        "list_projects",
        "list_replays",
        "list_services",
        "list_site_events",
        "list_sites",
        "list_status_pages",
        "list_telemetry_sources",
        "list_traces",
        "rename_error_app",
        "rename_workspace",
        "run_monitor_check",
        "search_logs",
        "set_monitor_active",
        "test_monitor",
        "test_notification_channel",
        "update_issue_status",
        "update_link",
        "update_monitor",
        "update_project",
        "update_site",
        "update_telemetry_source",
        "verify_domain",
    ] {
        assert!(tools.contains(&name), "{name} is missing from {tools:?}");
    }
    // The server builds every tool, and parses its x-required-scope, before
    // tools/list answers, so an unknown scope fails the call above. A token
    // with every scope sees each documented operation as exactly one tool.
    let operations: Vec<&str> = document["paths"]
        .as_object()
        .unwrap()
        .values()
        .filter_map(Value::as_object)
        .flat_map(|item| item.values())
        .filter_map(|operation| operation["operationId"].as_str())
        .collect();
    let mut sorted = tools.clone();
    sorted.sort_unstable();
    let mut expected = operations.clone();
    expected.sort_unstable();
    assert_eq!(sorted, expected);

    let listed = |name: &str| {
        reply["result"]["tools"]
            .as_array()
            .unwrap()
            .iter()
            .find(|tool| tool["name"] == name)
            .unwrap()["annotations"]
            .clone()
    };
    assert_eq!(
        listed("list_monitors"),
        json!({
            "title": "List monitors",
            "readOnlyHint": true,
            "destructiveHint": false,
            "idempotentHint": true,
            "openWorldHint": false,
        })
    );
    let delete = listed("delete_monitor");
    assert_eq!(delete["readOnlyHint"], false);
    assert_eq!(delete["destructiveHint"], true);
    let create = listed("create_monitor");
    assert_eq!(create["readOnlyHint"], false);
    assert_eq!(create["destructiveHint"], false);
    assert_eq!(create["idempotentHint"], false);
    assert_eq!(listed("update_monitor")["idempotentHint"], true);
}

#[tokio::test]
async fn the_document_is_public_and_names_this_instance() {
    let (app, _state, _dns, editor) = sqlite_app().await;
    let token = all_scopes_token(&app, &editor).await;
    for uri in ["/api/v1/openapi.json", "/api/openapi.json"] {
        for headers in [Vec::new(), bearer(&token)] {
            let (status, response_headers, document) = send(&app, "GET", uri, None, &headers).await;
            assert_eq!(status, StatusCode::OK, "{uri}: {document}");
            assert_eq!(document["openapi"], "3.1.0");
            assert_eq!(document["info"]["version"], "1.4.0");
            assert_eq!(
                document["servers"],
                json!([{ "url": "http://127.0.0.1/api" }])
            );
            assert_eq!(response_headers["access-control-allow-origin"], "*");
            assert_eq!(response_headers["cache-control"], "public, max-age=300");
            assert_eq!(response_headers["content-type"], "application/json");
        }
    }
}
