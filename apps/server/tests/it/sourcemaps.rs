//! Source map uploads over the Sentry chunk-upload and assemble routes.

use std::io::{Cursor, Write};

use axum::Router;
use axum::body::Body;
use axum::http::{Request, StatusCode};
use flate2::Compression;
use flate2::write::GzEncoder;
use http_body_util::BodyExt;
use owlee_platform::{Config, TimestampMillis};
use owlee_server::{
    AppState, TestSession, boot, editor_session, member_session, prune_expired, router,
    testing_config,
};
use serde_json::{Value, json};
use sha1::Digest;
use sqlx::Row;
use tower::ServiceExt;

const SENTRY_CLI: &[u8] =
    include_bytes!("../../../../crates/errors/tests/fixtures/sentry-cli-bundle.zip");
const VITE_PLUGIN: &[u8] =
    include_bytes!("../../../../crates/errors/tests/fixtures/vite-plugin-bundle.zip");
/// Two Vite builds of one TypeScript file, with sentry-cli debug IDs. Build A
/// names `parseOrderTotal` `e`, build B names it `n`.
const BUILD_A: &[u8] =
    include_bytes!("../../../../crates/errors/tests/fixtures/orders-build-a.zip");
const BUILD_B: &[u8] =
    include_bytes!("../../../../crates/errors/tests/fixtures/orders-build-b.zip");
const BUILD_A_DEBUG_ID: &str = "971cadad-44a3-576f-bcc6-11293df3f9dc";
const BUILD_B_DEBUG_ID: &str = "8e17cb61-443e-56f4-bdfa-10e2634b4154";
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
    key: String,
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
            key: body["publicKey"].as_str().unwrap().to_owned(),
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

    /// Sends one event in an envelope with the app's DSN key and returns
    /// the stored event as the issue page reads it.
    async fn ingest(&self, app: &App, event: &Value) -> Value {
        let item = event.to_string();
        let body = format!(
            "{{}}\n{{\"type\":\"event\",\"length\":{}}}\n{item}\n",
            item.len()
        );
        let sent = self
            .send(
                "POST",
                &format!("/api/{}/envelope/?sentry_key={}", app.id, app.key),
                body.into_bytes(),
                &[("content-type", "application/x-sentry-envelope".to_owned())],
            )
            .await;
        assert_eq!(sent.status, StatusCode::OK, "{}", sent.json());
        let id = sent.json()["id"].as_str().unwrap().to_owned();
        let read = self
            .as_session(
                &self.editor,
                "GET",
                &format!("/api/error-events/{id}"),
                Value::Null,
            )
            .await;
        assert_eq!(read.status, StatusCode::OK, "{}", read.json());
        read.json()
    }

    async fn last_used_at(&self, app: &App, debug_id: &str) -> i64 {
        sqlx::query_scalar(
            "SELECT last_used_at FROM sourcemap_files WHERE app_id = $1 AND debug_id = $2",
        )
        .bind(&app.id)
        .bind(debug_id)
        .fetch_one(self.state.db.pool())
        .await
        .unwrap()
    }

    async fn set_last_used_at(&self, app: &App, debug_id: &str, at: i64) {
        sqlx::query(
            "UPDATE sourcemap_files SET last_used_at = $1 WHERE app_id = $2 AND debug_id = $3",
        )
        .bind(at)
        .bind(&app.id)
        .bind(debug_id)
        .execute(self.state.db.pool())
        .await
        .unwrap();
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

    async fn bundle_id(&self, session: &TestSession, bundle: &[u8]) -> String {
        sqlx::query_scalar(
            "SELECT id FROM sourcemap_bundles WHERE checksum = $1 AND workspace_id = $2",
        )
        .bind(sha1(bundle))
        .bind(session.workspace_id.to_string())
        .fetch_one(self.state.db.pool())
        .await
        .unwrap()
    }

    /// The app's bundle list as the editor reads it.
    async fn bundles(&self, app: &App) -> Vec<Value> {
        let hit = self
            .as_session(
                &self.editor,
                "GET",
                &format!("/api/error-apps/{}/sourcemaps", app.id),
                Value::Null,
            )
            .await;
        assert_eq!(hit.status, StatusCode::OK, "{}", hit.json());
        assert_eq!(hit.json()["nextCursor"], Value::Null);
        hit.json()["items"].as_array().unwrap().clone()
    }

    async fn delete_bundle(&self, session: &TestSession, app: &App, bundle_id: &str) -> StatusCode {
        self.as_session(
            session,
            "DELETE",
            &format!("/api/error-apps/{}/sourcemaps/{bundle_id}", app.id),
            Value::Null,
        )
        .await
        .status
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
    stale_chunks_are_pruned(config.clone()).await;
    resolves_frames_at_ingest(config.clone()).await;
    lists_bundles_per_app(config.clone()).await;
    deletes_bundles_per_app(config.clone()).await;
    unused_source_maps_are_pruned(config.clone()).await;
    source_maps_move_to_the_bucket_and_back(config).await;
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

/// A browser event as the JavaScript SDK sends it. `frames` are `(line,
/// column, function)` from the V8 stack of the build run in Node, innermost
/// first.
fn browser_event(url: &str, debug_id: &str, frames: &[(u32, u32, &str)]) -> Value {
    let frames: Vec<Value> = frames
        .iter()
        .rev()
        .map(|(line, column, function)| {
            json!({ "filename": url, "abs_path": url, "function": function, "lineno": line, "colno": column, "in_app": true })
        })
        .collect();
    json!({
        "platform": "javascript",
        "exception": { "values": [{ "type": "TypeError", "value": "Cannot read properties of undefined (reading 'reduce')", "stacktrace": { "frames": frames } }] },
        "debug_meta": { "images": [{ "type": "sourcemap", "code_file": url, "debug_id": debug_id }] },
    })
}

/// Innermost first, as the issue page reads them.
fn frames(event: &Value) -> Vec<Value> {
    let mut frames = event["exceptions"][0]["frames"].as_array().unwrap().clone();
    frames.reverse();
    frames
}

async fn resolves_frames_at_ingest(config: Config) {
    const URL_A: &str = "https://shop.example/assets/index-DG_4suBc.js";
    const URL_B: &str = "https://shop.example/assets/index-C76C13nd.js";
    let h = Harness::new(config).await;
    let app = h.app(&h.editor, "Shop").await;
    let token = h.uploader(&h.editor).await;
    h.upload_bundle(&token, BUILD_A, json!([app.slug])).await;
    h.upload_bundle(&token, BUILD_B, json!([app.slug])).await;
    let two_days_ago = TimestampMillis::now().as_millis() - 2 * 86_400_000;
    h.set_last_used_at(&app, BUILD_A_DEBUG_ID, two_days_ago)
        .await;

    let a = h
        .ingest(
            &app,
            &browser_event(
                URL_A,
                BUILD_A_DEBUG_ID,
                &[
                    (3, 775, "t"),
                    (3, 846, "e"),
                    (3, 902, "?"),
                    (3, 23, "?"),
                    (3, 931, "?"),
                ],
            ),
        )
        .await;
    let frames_a = frames(&a);
    let parse = &frames_a[1];
    assert_eq!(parse["filename"], "../../src/main.ts");
    assert_eq!(parse["absPath"], "https://shop.example/src/main.ts");
    assert_eq!(parse["function"], "parseOrderTotal");
    assert_eq!((&parse["lineno"], &parse["colno"]), (&json!(5), &json!(10)));
    assert_eq!(parse["contextLine"], "  return sumPrices(order.items);");
    assert_eq!(parse["preContext"][3], "  const order = JSON.parse(text);");
    assert_eq!(parse["postContext"][0], "}");
    assert_eq!(parse["inApp"], true);
    assert_eq!(frames_a[0]["function"], "sumPrices");
    assert_eq!(frames_a[0]["inApp"], false);
    let raw_frame = &a["raw"]["exception"]["values"][0]["stacktrace"]["frames"][3];
    assert_eq!(
        raw_frame["data"],
        json!({ "sourcemap": URL_A, "resolved_with": "debug_id", "orig_lineno": 3, "orig_colno": 846, "orig_function": "e", "orig_abs_path": URL_A })
    );
    assert_eq!(
        a["raw"]["errors"],
        json!([{ "type": "js_invalid_source", "url": URL_A, "debug_id": BUILD_A_DEBUG_ID }])
    );
    assert_eq!(
        parse["minified"],
        json!({ "url": URL_A, "absPath": URL_A, "function": "e", "lineno": 3, "colno": 846 })
    );
    assert_eq!(
        a["processingErrors"],
        json!([{ "type": "js_invalid_source", "url": URL_A, "debugId": BUILD_A_DEBUG_ID }])
    );

    let used_at = h.last_used_at(&app, BUILD_A_DEBUG_ID).await;
    assert!(
        used_at > two_days_ago + 86_400_000,
        "a lookup marks the file used"
    );
    h.set_last_used_at(&app, BUILD_A_DEBUG_ID, two_days_ago)
        .await;

    let b = h
        .ingest(
            &app,
            &browser_event(
                URL_B,
                BUILD_B_DEBUG_ID,
                &[
                    (3, 775, "t"),
                    (3, 879, "n"),
                    (3, 961, "?"),
                    (3, 23, "?"),
                    (3, 990, "?"),
                ],
            ),
        )
        .await;
    assert_eq!(frames(&b)[1]["function"], "parseOrderTotal");
    assert_eq!(a["fingerprint"], b["fingerprint"]);
    let read = h
        .as_session(
            &h.editor,
            "GET",
            &format!("/api/error-apps/{}", app.id),
            Value::Null,
        )
        .await;
    assert_eq!(
        read.json()["issueCount"],
        json!(1),
        "both builds group into one issue"
    );

    let again = h
        .ingest(
            &app,
            &browser_event(URL_A, BUILD_A_DEBUG_ID, &[(3, 846, "e")]),
        )
        .await;
    assert_eq!(frames(&again)[0]["function"], "parseOrderTotal");
    assert_eq!(
        h.last_used_at(&app, BUILD_A_DEBUG_ID).await,
        two_days_ago,
        "a file is marked used at most once a day"
    );

    let unknown = "c0000000-0000-4000-8000-00000000000c";
    let missing = h
        .ingest(
            &app,
            &browser_event(URL_A, unknown, &[(3, 846, "e"), (3, 775, "t")]),
        )
        .await;
    assert_eq!(frames(&missing)[0]["function"], "e");
    assert_eq!(
        missing["raw"]["errors"],
        json!([{ "type": "js_no_source", "url": URL_A, "debug_id": unknown }])
    );
    assert_eq!(
        missing["processingErrors"],
        json!([{ "type": "js_no_source", "url": URL_A, "debugId": unknown }])
    );
    assert_eq!(frames(&missing)[0]["minified"], Value::Null);

    let other = h.app(&h.editor, "Other").await;
    let elsewhere = h
        .ingest(
            &other,
            &browser_event(URL_A, BUILD_A_DEBUG_ID, &[(3, 846, "e")]),
        )
        .await;
    assert_eq!(
        frames(&elsewhere)[0]["function"],
        "e",
        "maps of another app are not used"
    );
}

async fn lists_bundles_per_app(config: Config) {
    let h = Harness::new(config).await;
    let shop = h.app(&h.editor, "Shop").await;
    let admin = h.app(&h.editor, "Admin").await;
    let token = h.uploader(&h.editor).await;
    let chunk = h.upload_chunk(&token, BUILD_A).await;
    let answer = h
        .assemble(
            &token,
            json!({ "checksum": chunk, "chunks": [chunk], "projects": [shop.slug, admin.slug], "version": "shop@1.0.0", "dist": "web" }),
        )
        .await;
    assert_eq!(answer.json()["state"], "ok");
    h.upload_bundle(&token, SENTRY_CLI, json!([shop.slug]))
        .await;
    let build_a = h.bundle_id(&h.editor, BUILD_A).await;
    let sentry_cli = h.bundle_id(&h.editor, SENTRY_CLI).await;
    sqlx::query("UPDATE sourcemap_bundles SET created_at = 1700000000000 WHERE id = $1")
        .bind(&build_a)
        .execute(h.state.db.pool())
        .await
        .unwrap();
    h.set_last_used_at(&shop, BUILD_A_DEBUG_ID, 1_700_000_060_000)
        .await;
    let size: i64 =
        sqlx::query_scalar("SELECT size FROM sourcemap_files WHERE app_id = $1 AND debug_id = $2")
            .bind(&shop.id)
            .bind(BUILD_A_DEBUG_ID)
            .fetch_one(h.state.db.pool())
            .await
            .unwrap();

    let listed = h.bundles(&shop).await;
    let ids: Vec<&str> = listed
        .iter()
        .map(|bundle| bundle["id"].as_str().unwrap())
        .collect();
    assert_eq!(ids, [sentry_cli.as_str(), build_a.as_str()], "newest first");
    assert_eq!(
        listed[1],
        json!({
            "id": build_a,
            "release": "shop@1.0.0",
            "dist": "web",
            "fileCount": 1,
            "skippedCount": 0,
            "size": size,
            "createdAt": "2023-11-14T22:13:20.000Z",
            "lastUsedAt": "2023-11-14T22:14:20.000Z",
        })
    );
    assert_eq!(listed[0]["fileCount"], 1);
    assert_eq!(listed[0]["release"], Value::Null);

    let admin_listed = h.bundles(&admin).await;
    assert_eq!(admin_listed.len(), 1, "{admin_listed:?}");
    assert_eq!(admin_listed[0]["id"], build_a);
    assert_ne!(
        admin_listed[0]["lastUsedAt"], listed[1]["lastUsedAt"],
        "last use is per app"
    );
    let first = h
        .as_session(
            &h.editor,
            "GET",
            &format!("/api/error-apps/{}/sourcemaps?limit=1", shop.id),
            Value::Null,
        )
        .await
        .json();
    assert_eq!(first["items"][0]["id"], sentry_cli);
    let cursor = first["nextCursor"].as_str().unwrap();
    let second = h
        .as_session(
            &h.editor,
            "GET",
            &format!(
                "/api/error-apps/{}/sourcemaps?limit=1&cursor={cursor}",
                shop.id
            ),
            Value::Null,
        )
        .await
        .json();
    assert_eq!(second["items"][0]["id"], build_a);
    assert_eq!(second["nextCursor"], Value::Null);

    let reader = h
        .token(&h.editor, json!(["errors:read"]), Value::Null)
        .await;
    let read = h
        .send(
            "GET",
            &format!("/api/error-apps/{}/sourcemaps", shop.id),
            Vec::new(),
            &bearer(&reader),
        )
        .await;
    assert_eq!(read.status, StatusCode::OK, "{}", read.json());
    assert_eq!(read.json()["items"].as_array().unwrap().len(), 2);
    let other = h.other_workspace().await;
    let foreign = h
        .as_session(
            &other,
            "GET",
            &format!("/api/error-apps/{}/sourcemaps", shop.id),
            Value::Null,
        )
        .await;
    assert_eq!(foreign.status, StatusCode::NOT_FOUND);
}

async fn deletes_bundles_per_app(config: Config) {
    const URL_A: &str = "https://shop.example/assets/index-DG_4suBc.js";
    let event = browser_event(URL_A, BUILD_A_DEBUG_ID, &[(3, 846, "e")]);
    let resolved = |event: &Value| frames(event)[0]["function"] == "parseOrderTotal";
    let h = Harness::new(config).await;
    let shop = h.app(&h.editor, "Shop").await;
    let admin = h.app(&h.editor, "Admin").await;
    let token = h.uploader(&h.editor).await;
    h.upload_bundle(&token, BUILD_A, json!([shop.slug, admin.slug]))
        .await;
    h.upload_bundle(&token, SENTRY_CLI, json!([shop.slug]))
        .await;
    let build_a = h.bundle_id(&h.editor, BUILD_A).await;
    let sentry_cli = h.bundle_id(&h.editor, SENTRY_CLI).await;
    assert!(resolved(&h.ingest(&shop, &event).await));
    assert!(resolved(&h.ingest(&admin, &event).await));

    let reader = h
        .token(&h.editor, json!(["errors:read"]), Value::Null)
        .await;
    let path = format!("/api/error-apps/{}/sourcemaps/{build_a}", shop.id);
    let refused = h.send("DELETE", &path, Vec::new(), &bearer(&reader)).await;
    assert_eq!(refused.status, StatusCode::FORBIDDEN);
    assert_eq!(refused.json()["code"], "missing_scope");
    let member = member_session(&h.state, h.editor.workspace_id)
        .await
        .unwrap();
    assert_eq!(
        h.delete_bundle(&member, &shop, &build_a).await,
        StatusCode::FORBIDDEN
    );
    let other = h.other_workspace().await;
    assert_eq!(
        h.delete_bundle(&other, &shop, &build_a).await,
        StatusCode::NOT_FOUND
    );
    assert_eq!(
        h.delete_bundle(&h.editor, &shop, "no-such-bundle").await,
        StatusCode::NOT_FOUND
    );
    assert_eq!(
        h.delete_bundle(&h.editor, &admin, &sentry_cli).await,
        StatusCode::NOT_FOUND,
        "a bundle of another app"
    );
    let other_app = h.app(&other, "Other").await;
    let other_token = h.uploader(&other).await;
    h.upload_bundle(&other_token, VITE_PLUGIN, json!([other_app.slug]))
        .await;
    let other_bundle = h.bundle_id(&other, VITE_PLUGIN).await;
    assert_eq!(
        h.delete_bundle(&h.editor, &shop, &other_bundle).await,
        StatusCode::NOT_FOUND,
        "a bundle of another workspace"
    );
    assert_eq!(h.bundles(&shop).await.len(), 2);

    let deleter = h
        .token(&h.editor, json!(["errors:delete"]), Value::Null)
        .await;
    let deleted = h.send("DELETE", &path, Vec::new(), &bearer(&deleter)).await;
    assert_eq!(deleted.status, StatusCode::NO_CONTENT, "{}", deleted.json());
    assert!(deleted.bytes.is_empty());
    let left: Vec<Value> = h.bundles(&shop).await;
    assert_eq!(left.len(), 1);
    assert_eq!(left[0]["id"], sentry_cli);
    assert_eq!(h.bundles(&admin).await[0]["id"], build_a);
    assert_eq!(
        h.bundle(&sha1(BUILD_A)).await.len(),
        1,
        "admin still uses it"
    );
    assert!(
        !resolved(&h.ingest(&shop, &event).await),
        "the shop's cached map is gone"
    );
    assert!(resolved(&h.ingest(&admin, &event).await));
    assert_eq!(
        h.delete_bundle(&h.editor, &shop, &build_a).await,
        StatusCode::NOT_FOUND
    );

    assert_eq!(
        h.delete_bundle(&h.editor, &admin, &build_a).await,
        StatusCode::NO_CONTENT
    );
    assert!(h.bundles(&admin).await.is_empty());
    assert!(h.bundle(&sha1(BUILD_A)).await.is_empty());
    assert!(!resolved(&h.ingest(&admin, &event).await));
}

async fn unused_source_maps_are_pruned(config: Config) {
    let h = Harness::new(config).await;
    let shop = h.app(&h.editor, "Shop").await;
    let admin = h.app(&h.editor, "Admin").await;
    let token = h.uploader(&h.editor).await;
    h.upload_bundle(&token, BUILD_A, json!([shop.slug])).await;
    h.upload_bundle(&token, BUILD_B, json!([shop.slug])).await;
    h.upload_bundle(&token, SENTRY_CLI, json!([admin.slug]))
        .await;
    let now = TimestampMillis::now().as_millis();
    h.set_last_used_at(&shop, BUILD_A_DEBUG_ID, now - 91 * 86_400_000)
        .await;
    h.set_last_used_at(&shop, BUILD_B_DEBUG_ID, now - 86_400_000)
        .await;
    let removed = h
        .as_session(
            &h.editor,
            "DELETE",
            &format!("/api/error-apps/{}", admin.id),
            Value::Null,
        )
        .await;
    assert_eq!(removed.status, StatusCode::OK, "{}", removed.json());
    assert_eq!(h.bundle(&sha1(SENTRY_CLI)).await.len(), 1);

    prune_expired(&h.state).await.unwrap();
    let kept: Vec<String> = h
        .file_rows(&shop)
        .await
        .into_iter()
        .map(|(id, _)| id)
        .collect();
    assert_eq!(kept, [BUILD_B_DEBUG_ID]);
    assert!(h.bundle(&sha1(BUILD_A)).await.is_empty());
    assert_eq!(h.bundle(&sha1(BUILD_B)).await.len(), 1);
    assert!(
        h.bundle(&sha1(SENTRY_CLI)).await.is_empty(),
        "a bundle of deleted apps"
    );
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

async fn source_maps_move_to_the_bucket_and_back(config: Config) {
    const URL_A: &str = "https://shop.example/assets/index-DG_4suBc.js";
    let h = Harness::new(config).await;
    let (bucket, fake) = crate::fake_s3::start().await;
    let shop = h.app(&h.editor, "Shop").await;
    let admin = h.app(&h.editor, "Admin").await;
    let token = h.uploader(&h.editor).await;
    h.upload_bundle(&token, BUILD_A, json!([shop.slug, admin.slug]))
        .await;
    let bundle_id = h.bundle_id(&h.editor, BUILD_A).await;
    let use_bucket = |bucket: Option<owlee_server::s3::S3Config>, blobs_in_s3: bool| {
        let state = h.state.clone();
        async move {
            owlee_server::save_storage_settings(
                &state.db,
                &state.config.app_key,
                &owlee_server::StorageSettings {
                    bucket,
                    blobs_in_s3,
                },
                TimestampMillis::now(),
            )
            .await
            .unwrap();
        }
    };
    let locations = || async {
        sqlx::query_scalar::<_, String>("SELECT location FROM sourcemap_files WHERE bundle_id = $1")
            .bind(&bundle_id)
            .fetch_all(h.state.db.pool())
            .await
            .unwrap()
    };

    use_bucket(Some(bucket.clone()), true).await;
    owlee_server::move_blobs(&h.state).await.unwrap();
    assert_eq!(locations().await, ["s3", "s3"]);
    // Both apps' rows share the bundle's objects.
    let map_key = format!("owlee/sourcemaps/{bundle_id}/{BUILD_A_DEBUG_ID}/map");
    assert!(fake.get(&map_key).is_some());
    let bundle_maps = |keys: Vec<String>| {
        keys.into_iter()
            .filter(|key| key.contains(&bundle_id) && key.ends_with("/map"))
            .count()
    };
    assert_eq!(bundle_maps(fake.keys()), 1);

    // The cache was never built, so this event reads the map from the bucket.
    let event = h
        .ingest(
            &shop,
            &browser_event(URL_A, BUILD_A_DEBUG_ID, &[(3, 846, "e")]),
        )
        .await;
    assert_eq!(frames(&event)[0]["function"], "parseOrderTotal");

    // One app deletes the bundle; the other still needs the objects.
    assert_eq!(
        h.delete_bundle(&h.editor, &shop, &bundle_id).await,
        StatusCode::NO_CONTENT
    );
    assert_eq!(
        owlee_server::sweep_blobs(&h.state, i64::MAX).await.unwrap(),
        0
    );

    use_bucket(Some(bucket.clone()), false).await;
    owlee_server::move_blobs(&h.state).await.unwrap();
    assert_eq!(locations().await, ["db"]);
    let size: i64 = sqlx::query_scalar(
        "SELECT CAST(LENGTH(map_gz) AS BIGINT) FROM sourcemap_files WHERE app_id = $1",
    )
    .bind(&admin.id)
    .fetch_one(h.state.db.pool())
    .await
    .unwrap();
    assert!(size > 0);
    assert!(
        fake.keys().iter().all(|key| !key.contains("sourcemaps/")),
        "{:?}",
        fake.keys()
    );
    use_bucket(None, false).await;
}
