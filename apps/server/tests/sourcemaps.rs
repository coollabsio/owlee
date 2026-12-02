//! Source map uploads over the Sentry chunk-upload and assemble routes.

use std::io::{Cursor, Write};

use axum::Router;
use axum::body::Body;
use axum::http::{Request, StatusCode};
use flate2::Compression;
use flate2::write::GzEncoder;
use http_body_util::BodyExt;
use owlee_platform::Config;
use owlee_server::{
    AppState, TestSession, boot, editor_session, prune_expired, router, testing_config,
};
use serde_json::{Value, json};
use sha1::Digest;
use sqlx::Row;
use tower::ServiceExt;

const SENTRY_CLI: &[u8] =
    include_bytes!("../../../crates/errors/tests/fixtures/sentry-cli-bundle.zip");
const VITE_PLUGIN: &[u8] =
    include_bytes!("../../../crates/errors/tests/fixtures/vite-plugin-bundle.zip");
const SENTRY_CLI_DEBUG_ID: &str = "509dc9fd-13b2-57ff-8986-96d65da9f299";
const VITE_PLUGIN_DEBUG_ID: &str = "00ba5e44-f25a-4edb-a538-524d0b462113";
const CHUNK_SIZE: usize = 8 * 1024 * 1024;
const CHUNKS: &str = "/api/0/organizations/owlee/chunk-upload/";
const ASSEMBLE: &str = "/api/0/organizations/owlee/artifactbundle/assemble/";

struct Hit {
    status: StatusCode,
    bytes: Vec<u8>,
}

impl Hit {
    fn json(&self) -> Value {
        serde_json::from_slice(&self.bytes).unwrap_or(Value::Null)
    }
}

struct Harness {
    app: Router,
    state: AppState,
    editor: TestSession,
}

struct App {
    id: String,
    slug: String,
}

fn sqlite_config() -> Config {
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join("owlee.sqlite");
    let _keep = Box::leak(Box::new(dir));
    testing_config(path)
}

fn sha1(data: &[u8]) -> String {
    hex::encode(sha1::Sha1::digest(data))
}

fn gzip(data: &[u8]) -> Vec<u8> {
    let mut encoder = GzEncoder::new(Vec::new(), Compression::default());
    encoder.write_all(data).unwrap();
    encoder.finish().unwrap()
}

fn zip(entries: &[(&str, &[u8])]) -> Vec<u8> {
    let mut writer = zip::ZipWriter::new(Cursor::new(Vec::new()));
    for (name, data) in entries {
        writer
            .start_file(*name, zip::write::SimpleFileOptions::default())
            .unwrap();
        writer.write_all(data).unwrap();
    }
    writer.finish().unwrap().into_inner()
}

fn map_bundle(map: &[u8]) -> Vec<u8> {
    let manifest = json!({ "files": {
        "files/_/_/x.js.map": { "type": "source_map", "url": "~/x.js.map", "headers": { "debug-id": "a0000000-0000-4000-8000-000000000001" } },
    }});
    zip(&[
        ("manifest.json", manifest.to_string().as_bytes()),
        ("files/_/_/x.js.map", map),
    ])
}

fn bearer(token: &str) -> Vec<(&'static str, String)> {
    vec![("authorization", format!("Bearer {token}"))]
}

impl Harness {
    async fn new(config: Config) -> Self {
        let state = boot(config).await.expect("boot");
        let editor = editor_session(&state).await.unwrap();
        Self {
            app: router(state.clone()),
            state,
            editor,
        }
    }

    /// The editor of another workspace on the same database.
    async fn other_workspace(&self) -> TestSession {
        editor_session(&self.state).await.unwrap()
    }

    async fn send(
        &self,
        method: &str,
        uri: &str,
        body: Vec<u8>,
        headers: &[(&str, String)],
    ) -> Hit {
        let mut request = Request::builder().method(method).uri(uri);
        for (name, value) in headers {
            request = request.header(*name, value);
        }
        let response = self
            .app
            .clone()
            .oneshot(request.body(Body::from(body)).unwrap())
            .await
            .unwrap();
        let status = response.status();
        let bytes = response.into_body().collect().await.unwrap().to_bytes();
        Hit {
            status,
            bytes: bytes.to_vec(),
        }
    }

    async fn as_session(&self, session: &TestSession, method: &str, uri: &str, body: Value) -> Hit {
        self.send(
            method,
            uri,
            body.to_string().into_bytes(),
            &[
                ("cookie", session.cookie.clone()),
                ("x-owlee-workspace", session.workspace_id.to_string()),
                ("content-type", "application/json".to_owned()),
            ],
        )
        .await
    }

    async fn app(&self, session: &TestSession, name: &str) -> App {
        let created = self
            .as_session(
                session,
                "POST",
                "/api/error-apps",
                json!({ "name": name, "platform": "javascript", "project_id": session.project_id }),
            )
            .await;
        assert_eq!(created.status, StatusCode::OK, "{}", created.json());
        let body = created.json();
        App {
            id: body["id"].as_str().unwrap().to_owned(),
            slug: body["slug"].as_str().unwrap().to_owned(),
        }
    }

    async fn token(&self, session: &TestSession, scopes: Value, resources: Value) -> String {
        let created = self
            .as_session(
                session,
                "POST",
                "/api/api-tokens",
                json!({ "name": "CI", "scopes": scopes, "expires_in_days": null, "resources": resources }),
            )
            .await;
        assert_eq!(created.status, StatusCode::CREATED, "{}", created.json());
        created.json()["token"].as_str().unwrap().to_owned()
    }

    async fn uploader(&self, session: &TestSession) -> String {
        self.token(session, json!(["sourcemaps:write"]), Value::Null)
            .await
    }

    /// Parts are `(field, file name, bytes)`.
    async fn upload(&self, token: &str, parts: &[(&str, &str, &[u8])]) -> Hit {
        let boundary = "owlee-test-boundary-7f3a";
        let mut body = Vec::new();
        for (field, name, data) in parts {
            body.extend_from_slice(
                format!(
                    "--{boundary}\r\nContent-Disposition: form-data; name=\"{field}\"; filename=\"{name}\"\r\n\
                     Content-Type: application/octet-stream\r\n\r\n"
                )
                .as_bytes(),
            );
            body.extend_from_slice(data);
            body.extend_from_slice(b"\r\n");
        }
        body.extend_from_slice(format!("--{boundary}--\r\n").as_bytes());
        let mut headers = bearer(token);
        headers.push((
            "content-type",
            format!("multipart/form-data; boundary={boundary}"),
        ));
        self.send("POST", CHUNKS, body, &headers).await
    }

    /// Uploads `data` as one gzip chunk and returns its SHA-1.
    async fn upload_chunk(&self, token: &str, data: &[u8]) -> String {
        let name = sha1(data);
        let hit = self
            .upload(token, &[("file_gzip", &name, &gzip(data))])
            .await;
        assert_eq!(hit.status, StatusCode::OK, "{}", hit.json());
        assert!(hit.bytes.is_empty());
        name
    }

    async fn assemble(&self, token: &str, body: Value) -> Hit {
        let mut headers = bearer(token);
        headers.push(("content-type", "application/json".to_owned()));
        self.send("POST", ASSEMBLE, body.to_string().into_bytes(), &headers)
            .await
    }

    /// Uploads `bundle` as one chunk and assembles it for `projects`.
    async fn upload_bundle(&self, token: &str, bundle: &[u8], projects: Value) -> Value {
        let chunk = self.upload_chunk(token, bundle).await;
        let hit = self
            .assemble(
                token,
                json!({ "checksum": chunk, "chunks": [chunk], "projects": projects }),
            )
            .await;
        assert_eq!(hit.status, StatusCode::OK, "{}", hit.json());
        hit.json()
    }

    async fn count(&self, sql: &str, bind: &str) -> i64 {
        sqlx::query(sql)
            .bind(bind)
            .fetch_one(self.state.db.pool())
            .await
            .unwrap()
            .try_get::<i64, _>(0)
            .unwrap()
    }

    /// Rows of the editor's workspace. Every test shares one database.
    async fn chunk_rows(&self, sha1: &str) -> i64 {
        let workspace = self.editor.workspace_id;
        self.count(
            &format!("SELECT COUNT(*) FROM sourcemap_chunks WHERE sha1 = $1 AND workspace_id = '{workspace}'"),
            sha1,
        )
        .await
    }

    async fn bundle(&self, checksum: &str) -> Vec<sqlx::any::AnyRow> {
        sqlx::query(
            "SELECT release, dist, file_count, skipped_count FROM sourcemap_bundles WHERE checksum = $1 AND workspace_id = $2",
        )
        .bind(checksum)
        .bind(self.editor.workspace_id.to_string())
        .fetch_all(self.state.db.pool())
        .await
        .unwrap()
    }

    async fn file_rows(&self, app: &App) -> Vec<(String, String)> {
        sqlx::query("SELECT debug_id, url FROM sourcemap_files WHERE app_id = $1 ORDER BY debug_id")
            .bind(&app.id)
            .fetch_all(self.state.db.pool())
            .await
            .unwrap()
            .iter()
            .map(|row| (row.get("debug_id"), row.get("url")))
            .collect()
    }
}

async fn exercise(config: Config) {
    discovery_routes(config.clone()).await;
    authorization(config.clone()).await;
    chunk_upload(config.clone()).await;
    assemble_in_parts(config.clone()).await;
    known_checksum_links_new_apps(config.clone()).await;
    plugin_bundle_without_release(config.clone()).await;
    chunks_are_per_workspace(config.clone()).await;
    refused_bundles(config.clone()).await;
    stale_chunks_are_pruned(config).await;
}

async fn discovery_routes(config: Config) {
    let h = Harness::new(config).await;
    let token = h.uploader(&h.editor).await;
    let org = h
        .send(
            "GET",
            "/api/0/organizations/owlee/",
            Vec::new(),
            &bearer(&token),
        )
        .await;
    assert_eq!(org.status, StatusCode::OK);
    assert_eq!(
        org.json(),
        json!({
            "id": h.editor.workspace_id.to_string(),
            "slug": "owlee",
            "name": "Test workspace",
            "links": { "organizationUrl": "http://127.0.0.1", "regionUrl": "http://127.0.0.1" },
        })
    );
    let options = h.send("GET", CHUNKS, Vec::new(), &bearer(&token)).await;
    assert_eq!(options.status, StatusCode::OK);
    assert_eq!(
        options.json(),
        json!({
            "url": "http://127.0.0.1/api/0/organizations/owlee/chunk-upload/",
            "chunkSize": CHUNK_SIZE,
            "chunksPerRequest": 2,
            "maxRequestSize": 2 * CHUNK_SIZE,
            "maxFileSize": 100 * 1024 * 1024,
            "maxWait": 60,
            "concurrency": 4,
            "hashAlgorithm": "sha1",
            "compression": ["gzip"],
            "accept": ["artifact_bundles", "artifact_bundles_v2"],
        })
    );
}

async fn authorization(config: Config) {
    let h = Harness::new(config).await;
    let shop = h.app(&h.editor, "Shop").await;
    let blog = h.app(&h.editor, "Blog").await;

    let cookie = h.as_session(&h.editor, "GET", CHUNKS, Value::Null).await;
    assert_eq!(cookie.status, StatusCode::UNAUTHORIZED);

    let errors_token = h
        .token(&h.editor, json!(["errors:write"]), Value::Null)
        .await;
    for (method, uri) in [
        ("GET", "/api/0/organizations/owlee/"),
        ("GET", CHUNKS),
        ("POST", CHUNKS),
        ("POST", ASSEMBLE),
    ] {
        let refused = h
            .send(method, uri, Vec::new(), &bearer(&errors_token))
            .await;
        assert_eq!(refused.status, StatusCode::FORBIDDEN, "{method} {uri}");
        assert_eq!(refused.json()["code"], "missing_scope");
        assert_eq!(
            refused.json()["detail"],
            "This token needs the sourcemaps:write scope."
        );
    }

    let limited = h
        .token(
            &h.editor,
            json!(["sourcemaps:write"]),
            json!({ "projects": [], "error_apps": [shop.id] }),
        )
        .await;
    let chunk = h.upload_chunk(&limited, SENTRY_CLI).await;
    for projects in [json!([blog.slug]), json!([blog.id]), json!(["no-such-app"])] {
        let hidden = h
            .assemble(
                &limited,
                json!({ "checksum": chunk, "chunks": [chunk], "projects": projects }),
            )
            .await;
        assert_eq!(hidden.status, StatusCode::NOT_FOUND, "{projects}");
    }
    let bad = h
        .assemble(
            &limited,
            json!({ "checksum": chunk, "chunks": [chunk], "projects": [] }),
        )
        .await;
    assert_eq!(bad.status, StatusCode::BAD_REQUEST);
    let bad = h
        .assemble(
            &limited,
            json!({ "checksum": "xyz", "chunks": [], "projects": [shop.slug] }),
        )
        .await;
    assert_eq!(bad.status, StatusCode::BAD_REQUEST);
    let ok = h
        .assemble(
            &limited,
            json!({ "checksum": chunk, "chunks": [chunk], "projects": [shop.slug] }),
        )
        .await;
    assert_eq!(ok.json()["state"], "ok");
}

async fn chunk_upload(config: Config) {
    let h = Harness::new(config).await;
    let token = h.uploader(&h.editor).await;
    let data = b"chunk data".as_slice();
    let right = sha1(data);

    let wrong = h.upload(&token, &[("file", &sha1(b"other"), data)]).await;
    assert_eq!(wrong.status, StatusCode::BAD_REQUEST);
    assert!(
        wrong.json()["detail"].as_str().unwrap().contains(&right),
        "{}",
        wrong.json()
    );
    let unnamed = h.upload(&token, &[("file", "chunk.bin", data)]).await;
    assert_eq!(unnamed.status, StatusCode::BAD_REQUEST);

    let zeros = vec![0; CHUNK_SIZE + 1];
    let bomb = h
        .upload(&token, &[("file_gzip", &sha1(&zeros), &gzip(&zeros))])
        .await;
    assert_eq!(bomb.status, StatusCode::BAD_REQUEST);
    assert_eq!(h.chunk_rows(&sha1(&zeros)).await, 0);

    // Larger than the 512 KiB limit of the other API routes.
    let large: Vec<u8> = (0..1_000_000u32).flat_map(u32::to_le_bytes).collect();
    let stored = h
        .upload(
            &token,
            &[("file", &sha1(&large), &large), ("file", &right, data)],
        )
        .await;
    assert_eq!(stored.status, StatusCode::OK, "{}", stored.json());
    assert_eq!(h.chunk_rows(&sha1(&large)).await, 1);

    let again = h
        .upload(&token, &[("file_gzip", &right, &gzip(data))])
        .await;
    assert_eq!(again.status, StatusCode::OK);
    assert_eq!(h.chunk_rows(&right).await, 1);
}

async fn assemble_in_parts(config: Config) {
    let h = Harness::new(config).await;
    let shop = h.app(&h.editor, "Shop").await;
    let token = h.uploader(&h.editor).await;
    let checksum = sha1(SENTRY_CLI);
    let (first, second) = SENTRY_CLI.split_at(SENTRY_CLI.len() / 2);
    let chunks = json!([sha1(first), sha1(second)]);
    let body = json!({ "checksum": checksum, "chunks": chunks, "projects": [shop.slug], "version": "1.0.0", "dist": "web" });

    let none = h.assemble(&token, body.clone()).await;
    assert_eq!(none.status, StatusCode::OK);
    assert_eq!(
        none.json(),
        json!({ "state": "not_found", "missingChunks": chunks })
    );
    let empty = h
        .assemble(
            &token,
            json!({ "checksum": checksum, "chunks": [], "projects": [shop.slug] }),
        )
        .await;
    assert_eq!(
        empty.json(),
        json!({ "state": "not_found", "missingChunks": [] })
    );

    h.upload_chunk(&token, second).await;
    let half = h.assemble(&token, body.clone()).await;
    assert_eq!(
        half.json(),
        json!({ "state": "not_found", "missingChunks": [sha1(first)] })
    );

    h.upload_chunk(&token, first).await;
    let reversed = h
        .assemble(
            &token,
            json!({ "checksum": checksum, "chunks": [sha1(second), sha1(first)], "projects": [shop.slug] }),
        )
        .await;
    assert_eq!(reversed.json()["state"], "error");
    assert!(
        reversed.json()["detail"]
            .as_str()
            .unwrap()
            .contains(&checksum)
    );

    let done = h.assemble(&token, body).await;
    assert_eq!(done.json(), json!({ "state": "ok", "missingChunks": [] }));
    assert_eq!(
        h.file_rows(&shop).await,
        [(
            SENTRY_CLI_DEBUG_ID.to_owned(),
            "~/assets/index-DuDTLoMF.js".to_owned()
        )]
    );
    let bundle = h.bundle(&checksum).await.remove(0);
    assert_eq!(
        bundle.get::<Option<String>, _>("release").as_deref(),
        Some("1.0.0")
    );
    assert_eq!(
        bundle.get::<Option<String>, _>("dist").as_deref(),
        Some("web")
    );
    assert_eq!(bundle.get::<i64, _>("file_count"), 1);
    assert_eq!(bundle.get::<i64, _>("skipped_count"), 0);
    assert_eq!(h.chunk_rows(&sha1(first)).await, 0);
    assert_eq!(h.chunk_rows(&sha1(second)).await, 0);
}

async fn known_checksum_links_new_apps(config: Config) {
    let h = Harness::new(config).await;
    let shop = h.app(&h.editor, "Shop").await;
    let admin = h.app(&h.editor, "Admin").await;
    let token = h.uploader(&h.editor).await;
    let checksum = sha1(SENTRY_CLI);
    let answer = h
        .upload_bundle(&token, SENTRY_CLI, json!([shop.slug]))
        .await;
    assert_eq!(answer["state"], "ok");

    // The chunks are gone, so only the known checksum can answer `ok`.
    let again = json!({ "checksum": checksum, "chunks": [checksum], "projects": [shop.slug] });
    assert_eq!(h.assemble(&token, again).await.json()["state"], "ok");
    assert_eq!(h.bundle(&checksum).await.len(), 1);
    assert!(h.file_rows(&admin).await.is_empty());

    let linked =
        json!({ "checksum": checksum, "chunks": [checksum], "projects": [shop.slug, admin.id] });
    assert_eq!(h.assemble(&token, linked).await.json()["state"], "ok");
    assert_eq!(h.bundle(&checksum).await.len(), 1);
    assert_eq!(h.file_rows(&admin).await, h.file_rows(&shop).await);
    assert_eq!(h.file_rows(&admin).await.len(), 1);
    assert_eq!(
        h.count(
            "SELECT COUNT(*) FROM sourcemap_bundle_apps WHERE app_id = $1",
            &admin.id
        )
        .await,
        1
    );
}

async fn plugin_bundle_without_release(config: Config) {
    let h = Harness::new(config).await;
    let shop = h.app(&h.editor, "Shop").await;
    let token = h.uploader(&h.editor).await;
    let chunk = h.upload_chunk(&token, VITE_PLUGIN).await;
    let answer = h
        .assemble(
            &token,
            json!({ "checksum": chunk, "chunks": [chunk], "projects": [shop.id], "version": "undefined" }),
        )
        .await;
    assert_eq!(answer.json()["state"], "ok", "{}", answer.json());
    assert_eq!(
        h.file_rows(&shop).await,
        [(
            VITE_PLUGIN_DEBUG_ID.to_owned(),
            format!("~/{VITE_PLUGIN_DEBUG_ID}-0.js")
        )]
    );
    let bundle = h.bundle(&chunk).await.remove(0);
    assert_eq!(bundle.get::<Option<String>, _>("release"), None);
}

async fn chunks_are_per_workspace(config: Config) {
    let h = Harness::new(config).await;
    let shop = h.app(&h.editor, "Shop").await;
    let token = h.uploader(&h.editor).await;
    let other = h.other_workspace().await;
    let other_token = h.uploader(&other).await;
    let chunk = h.upload_chunk(&other_token, SENTRY_CLI).await;
    let answer = h
        .assemble(
            &token,
            json!({ "checksum": chunk, "chunks": [chunk], "projects": [shop.slug] }),
        )
        .await;
    assert_eq!(
        answer.json(),
        json!({ "state": "not_found", "missingChunks": [chunk] })
    );
    let other_app = h.app(&other, "Theirs").await;
    let foreign = h
        .assemble(
            &token,
            json!({ "checksum": chunk, "chunks": [chunk], "projects": [other_app.slug] }),
        )
        .await;
    assert_eq!(foreign.status, StatusCode::NOT_FOUND);
}

async fn refused_bundles(config: Config) {
    let h = Harness::new(config).await;
    let shop = h.app(&h.editor, "Shop").await;
    let token = h.uploader(&h.editor).await;
    let projects = json!([shop.slug]);

    let names: Vec<String> = (0..10_001).map(|index| format!("{index}.js")).collect();
    let entries: Vec<(&str, &[u8])> = names.iter().map(|name| (name.as_str(), &b""[..])).collect();
    let crowded = h
        .upload_bundle(&token, &zip(&entries), projects.clone())
        .await;
    assert_eq!(crowded["state"], "error");
    assert_eq!(crowded["detail"], "The bundle has more than 10000 files.");

    let bomb = h
        .upload_bundle(
            &token,
            &map_bundle(&vec![b' '; 51 * 1024 * 1024]),
            projects.clone(),
        )
        .await;
    assert_eq!(bomb["state"], "error");
    assert!(
        bomb["detail"].as_str().unwrap().contains("uncompressed"),
        "{bomb}"
    );

    let invalid = h
        .upload_bundle(&token, &map_bundle(b"{\"version\":3,"), projects)
        .await;
    assert_eq!(invalid["state"], "error");
    assert!(
        invalid["detail"]
            .as_str()
            .unwrap()
            .starts_with("files/_/_/x.js.map is not a valid source map"),
        "{invalid}"
    );
    assert!(h.file_rows(&shop).await.is_empty());
}

async fn stale_chunks_are_pruned(config: Config) {
    let h = Harness::new(config).await;
    let token = h.uploader(&h.editor).await;
    let stale = h.upload_chunk(&token, b"stale").await;
    let fresh = h.upload_chunk(&token, b"fresh").await;
    let day_ago = chrono::Utc::now().timestamp_millis() - 86_400_000 - 1000;
    sqlx::query("UPDATE sourcemap_chunks SET created_at = $1 WHERE sha1 = $2")
        .bind(day_ago)
        .bind(&stale)
        .execute(h.state.db.pool())
        .await
        .unwrap();
    prune_expired(&h.state).await.unwrap();
    assert_eq!(h.chunk_rows(&stale).await, 0);
    assert_eq!(h.chunk_rows(&fresh).await, 1);
}

#[tokio::test]
async fn sqlite_sourcemaps() {
    exercise(sqlite_config()).await;
}

#[tokio::test]
async fn postgres_sourcemaps() {
    let Some(url) = std::env::var("OWLEE_APP_POSTGRES_URL")
        .ok()
        .filter(|url| url.starts_with("postgres"))
    else {
        return;
    };
    let mut config = sqlite_config();
    config.database_url = Some(url);
    exercise(config).await;
}
