//! An in-memory S3 server for tests: path-style URLs and only the requests Owlee sends. It checks that requests
//! are signed with access key `key`, not the signature itself (the signer has its own test against AWS's
//! example).

use std::collections::BTreeMap;
use std::sync::{Arc, Mutex, MutexGuard};

use axum::Router;
use axum::body::Bytes;
use axum::extract::{Request, State};
use axum::http::{HeaderMap, Method, StatusCode, header};
use axum::response::{IntoResponse, Response};
use chrono::{DateTime, Utc};
use owlee_server::s3::S3Config;
use percent_encoding::percent_decode_str;

/// The objects of a running fake, by full key (with the configured prefix).
#[derive(Clone)]
pub struct FakeS3(Arc<Mutex<Inner>>);

struct Inner {
    objects: BTreeMap<String, (Vec<u8>, DateTime<Utc>)>,
    fail: bool,
    page_size: usize,
}

impl FakeS3 {
    pub fn keys(&self) -> Vec<String> {
        self.lock().objects.keys().cloned().collect()
    }

    pub fn get(&self, full_key: &str) -> Option<Vec<u8>> {
        self.lock()
            .objects
            .get(full_key)
            .map(|(bytes, _)| bytes.clone())
    }

    /// While on, every request answers 500 `InternalError`.
    pub fn fail(&self, on: bool) {
        self.lock().fail = on;
    }

    /// The most keys one list page returns, below the `max-keys` the client asks for.
    pub fn page_size(&self, keys: usize) {
        self.lock().page_size = keys;
    }

    fn lock(&self) -> MutexGuard<'_, Inner> {
        self.0
            .lock()
            .unwrap_or_else(std::sync::PoisonError::into_inner)
    }
}

/// Starts the server on a free local port and returns a bucket configuration for it (bucket `owlee`, prefix
/// `owlee`, access key `key`).
pub async fn start() -> (S3Config, FakeS3) {
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0")
        .await
        .expect("bind fake S3");
    let address = listener.local_addr().expect("fake S3 address");
    let fake = FakeS3(Arc::new(Mutex::new(Inner {
        objects: BTreeMap::new(),
        fail: false,
        page_size: 1000,
    })));
    let router = Router::new().fallback(serve).with_state(fake.clone());
    tokio::spawn(async move { axum::serve(listener, router).await });
    let config = S3Config {
        endpoint: format!("http://{address}"),
        region: "us-east-1".to_owned(),
        bucket: "owlee".to_owned(),
        prefix: "owlee".to_owned(),
        access_key_id: "key".to_owned(),
        secret_access_key: "secret".to_owned(),
        path_style: true,
    };
    (config, fake)
}

async fn serve(State(fake): State<FakeS3>, request: Request) -> Response {
    let method = request.method().clone();
    let headers = request.headers().clone();
    let path = request.uri().path().to_owned();
    let query: BTreeMap<String, String> = request
        .uri()
        .query()
        .unwrap_or_default()
        .split('&')
        .filter_map(|pair| pair.split_once('='))
        .map(|(name, value)| (decode(name), decode(value)))
        .collect();
    let body = axum::body::to_bytes(request.into_body(), usize::MAX)
        .await
        .unwrap_or_default();
    let mut inner = fake.lock();
    if inner.fail {
        return error(StatusCode::INTERNAL_SERVER_ERROR, "InternalError");
    }
    if !headers
        .get(header::AUTHORIZATION)
        .and_then(|value| value.to_str().ok())
        .is_some_and(|value| value.starts_with("AWS4-HMAC-SHA256 Credential=key/"))
    {
        return error(StatusCode::FORBIDDEN, "AccessDenied");
    }
    let key = path
        .trim_start_matches('/')
        .split_once('/')
        .map(|(_, key)| decode(key))
        .unwrap_or_default();
    match method {
        Method::GET if query.get("list-type").is_some_and(|value| value == "2") => {
            list(&inner, &query).into_response()
        }
        Method::PUT => {
            inner.objects.insert(key, (body.to_vec(), Utc::now()));
            StatusCode::OK.into_response()
        }
        Method::GET | Method::HEAD => match inner.objects.get(&key) {
            Some((bytes, modified)) => {
                let mut headers = HeaderMap::new();
                headers.insert(
                    header::LAST_MODIFIED,
                    modified.to_rfc2822().parse().expect("valid header"),
                );
                (headers, Bytes::from(bytes.clone())).into_response()
            }
            None => error(StatusCode::NOT_FOUND, "NoSuchKey"),
        },
        Method::DELETE => {
            inner.objects.remove(&key);
            StatusCode::NO_CONTENT.into_response()
        }
        _ => StatusCode::METHOD_NOT_ALLOWED.into_response(),
    }
}

/// ListObjectsV2. The continuation token is the last key of the previous page.
fn list(inner: &Inner, query: &BTreeMap<String, String>) -> String {
    let prefix = query.get("prefix").cloned().unwrap_or_default();
    let max_keys = query
        .get("max-keys")
        .and_then(|value| value.parse().ok())
        .unwrap_or(1000_usize)
        .min(inner.page_size);
    let after = query.get("continuation-token");
    let mut matching = inner
        .objects
        .iter()
        .filter(|(name, _)| name.starts_with(&prefix))
        .filter(|(name, _)| after.is_none_or(|after| name.as_str() > after.as_str()))
        .peekable();
    let mut contents = String::new();
    let mut last = None;
    for (name, (bytes, modified)) in matching.by_ref().take(max_keys) {
        contents.push_str(&format!(
            "<Contents><Key>{}</Key><LastModified>{}</LastModified><Size>{}</Size></Contents>",
            escape(name),
            modified.to_rfc3339_opts(chrono::SecondsFormat::Millis, true),
            bytes.len()
        ));
        last = Some(name);
    }
    let truncated = match (matching.peek(), last) {
        (Some(_), Some(last)) => format!(
            "<IsTruncated>true</IsTruncated><NextContinuationToken>{}</NextContinuationToken>",
            escape(last)
        ),
        _ => "<IsTruncated>false</IsTruncated>".to_owned(),
    };
    format!("<ListBucketResult>{truncated}{contents}</ListBucketResult>")
}

fn error(status: StatusCode, code: &str) -> Response {
    (
        status,
        format!("<Error><Code>{code}</Code><Message>fake S3</Message></Error>"),
    )
        .into_response()
}

fn decode(value: &str) -> String {
    percent_decode_str(value).decode_utf8_lossy().into_owned()
}

fn escape(value: &str) -> String {
    value
        .replace('&', "&amp;")
        .replace('<', "&lt;")
        .replace('>', "&gt;")
}
