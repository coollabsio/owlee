//! A small client for S3-compatible object storage (AWS S3, Cloudflare R2, MinIO, ...) that holds large blobs
//! such as replay segments and source map files. Requests are signed with AWS Signature V4 and sent with reqwest,
//! so no AWS SDK is needed. The instance admin sets the bucket, so private endpoints such as MinIO are allowed.

use std::time::Duration;

use chrono::{DateTime, Utc};
use hmac::{Hmac, Mac};
use reqwest::header::{CONTENT_LENGTH, CONTENT_TYPE};
use reqwest::{Method, StatusCode, Url};
use sha2::{Digest, Sha256};
use thiserror::Error;
use uuid::Uuid;

/// Payload hash for requests whose body is not hashed (allowed by S3 over HTTPS and by S3-compatible servers).
const UNSIGNED_PAYLOAD: &str = "UNSIGNED-PAYLOAD";
const PAGE_SIZE: &str = "1000";
/// The most of an error or probe response that is read.
const SMALL_BODY_BYTES: u64 = 64 * 1024;
/// The most of one list page (1000 keys of up to 1 KiB each, with their XML).
const LIST_BODY_BYTES: u64 = 8 * 1024 * 1024;
/// The whole of a probe or list request, also when the server sends slowly.
const SMALL_REQUEST_TIMEOUT: Duration = Duration::from_secs(60);
/// A DELETE.
const QUICK_REQUEST_TIMEOUT: Duration = Duration::from_secs(15);

/// A bucket and the key prefix under which Owlee stores its objects.
#[derive(Clone, Eq, PartialEq)]
pub struct S3Config {
    /// `https://s3.eu-central-1.amazonaws.com`, `https://<account>.r2.cloudflarestorage.com`, `http://minio:9000`.
    pub endpoint: String,
    /// Empty means `us-east-1`.
    pub region: String,
    pub bucket: String,
    /// Key prefix; leading and trailing `/` are ignored, empty for the bucket root.
    pub prefix: String,
    pub access_key_id: String,
    pub secret_access_key: String,
    /// `endpoint/bucket/key` URLs instead of `bucket.endpoint/key` (MinIO and most self-hosted servers).
    pub path_style: bool,
}

impl std::fmt::Debug for S3Config {
    fn fmt(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        formatter
            .debug_struct("S3Config")
            .field("endpoint", &self.endpoint)
            .field("region", &self.region)
            .field("bucket", &self.bucket)
            .field("prefix", &self.prefix)
            .field("access_key_id", &self.access_key_id)
            .field("path_style", &self.path_style)
            .finish_non_exhaustive()
    }
}

#[derive(Debug, Error)]
pub enum S3Error {
    #[error("invalid object storage settings: {0}")]
    Config(String),
    #[error("object storage request failed: {0}")]
    Request(#[from] reqwest::Error),
    #[error("object storage answered {status}: {code} {message}")]
    Status {
        status: u16,
        code: String,
        message: String,
    },
    #[error("object {key} is larger than {limit} bytes")]
    TooLarge { key: String, limit: u64 },
    #[error("object storage returned an invalid response: {0}")]
    Response(String),
}

impl S3Error {
    /// A short cause for an API response: no endpoint or server text beyond the S3 error code.
    /// Log the full error.
    #[must_use]
    pub fn summary(&self) -> String {
        match self {
            Self::Config(detail) => detail.clone(),
            Self::Request(error) if error.is_timeout() => {
                "the storage endpoint did not answer in time".to_owned()
            }
            Self::Request(error) if error.is_connect() => {
                "the connection to the storage endpoint failed".to_owned()
            }
            Self::Request(_) => "the request to the storage endpoint failed".to_owned(),
            Self::Status { status, code, .. } => {
                let code = Some(code.as_str())
                    .filter(|code| {
                        !code.is_empty()
                            && code.len() <= 64
                            && code.chars().all(|c| c.is_ascii_alphanumeric())
                    })
                    .map(|code| format!(" {code}"))
                    .unwrap_or_default();
                format!("the S3 request was refused ({status}{code})")
            }
            Self::TooLarge { .. } => "the stored object is larger than expected".to_owned(),
            Self::Response(_) => "object storage returned an invalid response".to_owned(),
        }
    }
}

/// An object found by [`S3Client::list`]. `key` is relative to the configured prefix.
#[derive(Clone, Debug, Eq, PartialEq)]
pub struct S3Object {
    pub key: String,
    pub last_modified: DateTime<Utc>,
}

/// One page of [`S3Client::list`]. `next` is the token for the following page, `None` on the last one.
#[derive(Clone, Debug, Eq, PartialEq)]
pub struct S3Page {
    pub objects: Vec<S3Object>,
    pub next: Option<String>,
}

#[derive(Clone, Debug)]
pub struct S3Client {
    /// As given to [`S3Client::new`], so callers can compare it with the current settings.
    config: S3Config,
    region: String,
    /// The prefix without leading or trailing `/`.
    prefix: String,
    scheme: String,
    /// `host[:port]` of the endpoint.
    authority: String,
    client: reqwest::Client,
}

struct Target {
    url: String,
    host: String,
    path: String,
}

impl S3Client {
    pub fn new(config: S3Config) -> Result<Self, S3Error> {
        let endpoint = Url::parse(config.endpoint.trim())
            .map_err(|_| S3Error::Config("endpoint must be a URL".to_owned()))?;
        if !matches!(endpoint.scheme(), "http" | "https")
            || endpoint.query().is_some()
            || !matches!(endpoint.path(), "" | "/")
            || !endpoint.username().is_empty()
        {
            return Err(S3Error::Config(
                "endpoint must be an http(s) URL without a path".to_owned(),
            ));
        }
        let host = endpoint
            .host_str()
            .ok_or_else(|| S3Error::Config("endpoint has no host".to_owned()))?;
        let authority = match endpoint.port() {
            Some(port) => format!("{host}:{port}"),
            None => host.to_owned(),
        };
        if config.bucket.is_empty()
            || !config
                .bucket
                .chars()
                .all(|c| c.is_ascii_lowercase() || c.is_ascii_digit() || matches!(c, '-' | '.'))
        {
            return Err(S3Error::Config(
                "bucket must use lowercase letters, digits, '-' and '.'".to_owned(),
            ));
        }
        let region = match config.region.trim() {
            "" => "us-east-1".to_owned(),
            region => region.to_owned(),
        };
        let client = reqwest::Client::builder()
            .connect_timeout(Duration::from_secs(10))
            .read_timeout(Duration::from_secs(120))
            .redirect(reqwest::redirect::Policy::none())
            .build()?;
        Ok(Self {
            region,
            prefix: config.prefix.trim_matches('/').to_owned(),
            scheme: endpoint.scheme().to_owned(),
            authority,
            config,
            client,
        })
    }

    #[must_use]
    pub fn config(&self) -> &S3Config {
        &self.config
    }

    /// Writes, reads back and deletes a small object: proves the endpoint, credentials and permissions work.
    pub async fn probe(&self) -> Result<(), S3Error> {
        let key = format!(".owlee-probe/{}", Uuid::now_v7());
        let body = b"owlee storage check".to_vec();
        self.put(&key, body.clone()).await?;
        let read = self.get(&key, SMALL_BODY_BYTES).await?;
        self.delete(&key).await?;
        if read.as_deref() != Some(body.as_slice()) {
            return Err(S3Error::Response(
                "the test object read back differently".to_owned(),
            ));
        }
        Ok(())
    }

    pub async fn put(&self, key: &str, body: Vec<u8>) -> Result<(), S3Error> {
        let length = body.len() as u64;
        let response = self
            .request(Method::PUT, key, &[])
            .header(CONTENT_LENGTH, length)
            .header(CONTENT_TYPE, "application/octet-stream")
            .timeout(transfer_timeout(length))
            .body(body)
            .send()
            .await?;
        expect_success(response).await.map(drop)
    }

    /// The object, or `None` when it does not exist. An object larger than `max_bytes` is an error.
    pub async fn get(&self, key: &str, max_bytes: u64) -> Result<Option<Vec<u8>>, S3Error> {
        let response = self
            .request(Method::GET, key, &[])
            .timeout(transfer_timeout(max_bytes))
            .send()
            .await?;
        if response.status() == StatusCode::NOT_FOUND {
            return Ok(None);
        }
        let response = expect_success(response).await?;
        match read_capped(response, max_bytes).await? {
            Some(body) => Ok(Some(body)),
            None => Err(S3Error::TooLarge {
                key: key.to_owned(),
                limit: max_bytes,
            }),
        }
    }

    /// Deletes the object. A missing object is not an error.
    pub async fn delete(&self, key: &str) -> Result<(), S3Error> {
        let response = self
            .request(Method::DELETE, key, &[])
            .timeout(QUICK_REQUEST_TIMEOUT)
            .send()
            .await?;
        if response.status() == StatusCode::NOT_FOUND {
            return Ok(());
        }
        expect_success(response).await.map(drop)
    }

    /// Up to 1000 objects whose key starts with `prefix`, in key order. `after` is the `next` of the previous
    /// page.
    pub async fn list(&self, prefix: &str, after: Option<String>) -> Result<S3Page, S3Error> {
        let strip = self.full_key("");
        let mut query = vec![
            ("list-type", "2".to_owned()),
            ("max-keys", PAGE_SIZE.to_owned()),
            ("prefix", self.full_key(prefix)),
        ];
        if let Some(token) = after {
            query.push(("continuation-token", token));
        }
        let response = self
            .request(Method::GET, "", &query)
            .timeout(SMALL_REQUEST_TIMEOUT)
            .send()
            .await?;
        let body = read_text(expect_success(response).await?, LIST_BODY_BYTES).await?;
        let objects = xml_elements(&body, "Contents")
            .into_iter()
            .map(|contents| {
                let key = xml_value(contents, "Key")
                    .ok_or_else(|| S3Error::Response("listed object without a key".to_owned()))?;
                let last_modified = xml_value(contents, "LastModified")
                    .and_then(|value| DateTime::parse_from_rfc3339(&value).ok())
                    .ok_or_else(|| S3Error::Response(format!("invalid LastModified for {key}")))?;
                Ok(S3Object {
                    key: key.strip_prefix(&strip).unwrap_or(&key).to_owned(),
                    last_modified: last_modified.with_timezone(&Utc),
                })
            })
            .collect::<Result<_, S3Error>>()?;
        let next = match xml_value(&body, "IsTruncated").as_deref() {
            Some("true") => Some(xml_value(&body, "NextContinuationToken").ok_or_else(|| {
                S3Error::Response("truncated list without a continuation token".to_owned())
            })?),
            _ => None,
        };
        Ok(S3Page { objects, next })
    }

    fn full_key(&self, key: &str) -> String {
        if self.prefix.is_empty() {
            key.to_owned()
        } else {
            format!("{}/{key}", self.prefix)
        }
    }

    /// The URL of `key` (an empty key addresses the bucket itself).
    fn target(&self, key: &str) -> Target {
        let object = if key.is_empty() {
            String::new()
        } else {
            uri_encode(&self.full_key(key), true)
        };
        let bucket = &self.config.bucket;
        let (host, path) = if self.config.path_style {
            let path = if object.is_empty() {
                format!("/{bucket}")
            } else {
                format!("/{bucket}/{object}")
            };
            (self.authority.clone(), path)
        } else {
            (format!("{bucket}.{}", self.authority), format!("/{object}"))
        };
        Target {
            url: format!("{}://{host}{path}", self.scheme),
            host,
            path,
        }
    }

    fn request(
        &self,
        method: Method,
        key: &str,
        query: &[(&str, String)],
    ) -> reqwest::RequestBuilder {
        let target = self.target(key);
        let mut query: Vec<(String, String)> = query
            .iter()
            .map(|(name, value)| (uri_encode(name, false), uri_encode(value, false)))
            .collect();
        query.sort();
        let query = query
            .into_iter()
            .map(|(name, value)| format!("{name}={value}"))
            .collect::<Vec<_>>()
            .join("&");
        let url = if query.is_empty() {
            target.url
        } else {
            format!("{}?{query}", target.url)
        };
        let mut signed = vec![("host".to_owned(), target.host)];
        let authorization = sign(
            &SigningKey {
                access_key_id: &self.config.access_key_id,
                secret_access_key: &self.config.secret_access_key,
                region: &self.region,
            },
            method.as_str(),
            &target.path,
            &query,
            &mut signed,
            UNSIGNED_PAYLOAD,
            Utc::now(),
        );
        let mut builder = self.client.request(method, url);
        for (name, value) in signed {
            if name != "host" {
                builder = builder.header(name, value);
            }
        }
        builder.header(reqwest::header::AUTHORIZATION, authorization)
    }
}

/// The whole of a transfer: 60 s plus 1 s per MiB.
fn transfer_timeout(bytes: u64) -> Duration {
    Duration::from_secs(60_u64.saturating_add(bytes.div_ceil(1024 * 1024)))
}

async fn expect_success(response: reqwest::Response) -> Result<reqwest::Response, S3Error> {
    if response.status().is_success() {
        return Ok(response);
    }
    let status = response.status().as_u16();
    // The start of the body is enough for its code and message.
    let body = read_capped(response, SMALL_BODY_BYTES)
        .await
        .ok()
        .flatten()
        .map(|body| String::from_utf8_lossy(&body).into_owned())
        .unwrap_or_default();
    Err(S3Error::Status {
        status,
        code: xml_value(&body, "Code").unwrap_or_default(),
        message: xml_value(&body, "Message").unwrap_or_default(),
    })
}

/// The body, or `None` when it is longer than `limit` (the rest is not read).
async fn read_capped(
    mut response: reqwest::Response,
    limit: u64,
) -> Result<Option<Vec<u8>>, S3Error> {
    if response
        .content_length()
        .is_some_and(|length| length > limit)
    {
        return Ok(None);
    }
    let mut body = Vec::new();
    while let Some(chunk) = response.chunk().await? {
        if (body.len() + chunk.len()) as u64 > limit {
            return Ok(None);
        }
        body.extend_from_slice(&chunk);
    }
    Ok(Some(body))
}

async fn read_text(response: reqwest::Response, limit: u64) -> Result<String, S3Error> {
    let body = read_capped(response, limit)
        .await?
        .ok_or_else(|| S3Error::Response(format!("response is larger than {limit} bytes")))?;
    String::from_utf8(body).map_err(|_| S3Error::Response("response is not UTF-8".to_owned()))
}

struct SigningKey<'a> {
    access_key_id: &'a str,
    secret_access_key: &'a str,
    region: &'a str,
}

/// AWS Signature V4 for S3. Adds `x-amz-date` and `x-amz-content-sha256` to `headers` (which must contain
/// `host`, exactly as the request sends it), lower-cases and sorts them, and returns the `Authorization` value.
/// Every header in `headers` is signed, so the request must send each of them unchanged. `path` is URI-encoded;
/// `query` is encoded and sorted, empty for none.
fn sign(
    key: &SigningKey<'_>,
    method: &str,
    path: &str,
    query: &str,
    headers: &mut Vec<(String, String)>,
    payload_hash: &str,
    now: DateTime<Utc>,
) -> String {
    let amz_date = now.format("%Y%m%dT%H%M%SZ").to_string();
    let date = now.format("%Y%m%d").to_string();
    headers.push(("x-amz-date".to_owned(), amz_date.clone()));
    headers.push(("x-amz-content-sha256".to_owned(), payload_hash.to_owned()));
    for header in headers.iter_mut() {
        header.0 = header.0.to_ascii_lowercase();
    }
    headers.sort();
    let canonical_headers: String = headers
        .iter()
        .map(|(name, value)| format!("{name}:{}\n", value.trim()))
        .collect();
    let signed_headers = headers
        .iter()
        .map(|(name, _)| name.as_str())
        .collect::<Vec<_>>()
        .join(";");
    let canonical_request =
        format!("{method}\n{path}\n{query}\n{canonical_headers}\n{signed_headers}\n{payload_hash}");
    let scope = format!("{date}/{}/s3/aws4_request", key.region);
    let string_to_sign = format!(
        "AWS4-HMAC-SHA256\n{amz_date}\n{scope}\n{:x}",
        Sha256::digest(canonical_request.as_bytes())
    );
    let mut signing_key = hmac(
        format!("AWS4{}", key.secret_access_key).as_bytes(),
        date.as_bytes(),
    );
    for part in [key.region, "s3", "aws4_request"] {
        signing_key = hmac(&signing_key, part.as_bytes());
    }
    let signature = hex::encode(hmac(&signing_key, string_to_sign.as_bytes()));
    format!(
        "AWS4-HMAC-SHA256 Credential={}/{scope}, SignedHeaders={signed_headers}, Signature={signature}",
        key.access_key_id
    )
}

fn hmac(key: &[u8], data: &[u8]) -> Vec<u8> {
    let mut mac = Hmac::<Sha256>::new_from_slice(key).expect("HMAC accepts keys of any length");
    mac.update(data);
    mac.finalize().into_bytes().to_vec()
}

/// S3's URI encoding: every byte except `A-Z a-z 0-9 - _ . ~` (and `/` in paths) as `%XX`.
fn uri_encode(value: &str, keep_slash: bool) -> String {
    let mut encoded = String::with_capacity(value.len());
    for byte in value.bytes() {
        if byte.is_ascii_alphanumeric()
            || matches!(byte, b'-' | b'_' | b'.' | b'~')
            || (keep_slash && byte == b'/')
        {
            encoded.push(char::from(byte));
        } else {
            encoded.push_str(&format!("%{byte:02X}"));
        }
    }
    encoded
}

/// The inner text of every `<name>…</name>` element (S3 responses have no attributes on these elements).
fn xml_elements<'a>(xml: &'a str, name: &str) -> Vec<&'a str> {
    let open = format!("<{name}>");
    let close = format!("</{name}>");
    let mut elements = Vec::new();
    let mut rest = xml;
    while let Some(start) = rest.find(&open) {
        let after = &rest[start + open.len()..];
        let Some(end) = after.find(&close) else {
            break;
        };
        elements.push(&after[..end]);
        rest = &after[end + close.len()..];
    }
    elements
}

fn xml_value(xml: &str, name: &str) -> Option<String> {
    xml_elements(xml, name).first().map(|text| {
        text.replace("&lt;", "<")
            .replace("&gt;", ">")
            .replace("&quot;", "\"")
            .replace("&apos;", "'")
            .replace("&#39;", "'")
            .replace("&amp;", "&")
    })
}

#[cfg(test)]
mod tests {
    use chrono::TimeZone;

    use super::*;

    fn config() -> S3Config {
        S3Config {
            endpoint: "http://127.0.0.1:9000".to_owned(),
            region: String::new(),
            bucket: "owlee".to_owned(),
            prefix: String::new(),
            access_key_id: "key".to_owned(),
            secret_access_key: "secret".to_owned(),
            path_style: true,
        }
    }

    /// The "GET Object" example of AWS's "Signature Calculations for the Authorization Header" page.
    #[test]
    fn signs_the_aws_documentation_example() {
        let mut headers = vec![
            (
                "host".to_owned(),
                "examplebucket.s3.amazonaws.com".to_owned(),
            ),
            ("range".to_owned(), "bytes=0-9".to_owned()),
        ];
        let authorization = sign(
            &SigningKey {
                access_key_id: "AKIAIOSFODNN7EXAMPLE",
                secret_access_key: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
                region: "us-east-1",
            },
            "GET",
            "/test.txt",
            "",
            &mut headers,
            "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
            Utc.with_ymd_and_hms(2013, 5, 24, 0, 0, 0).unwrap(),
        );
        assert_eq!(
            authorization,
            "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request, \
             SignedHeaders=host;range;x-amz-content-sha256;x-amz-date, \
             Signature=f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"
        );
    }

    #[test]
    fn summaries_keep_only_the_status_and_a_plain_code() {
        let refused = S3Error::Status {
            status: 403,
            code: "AccessDenied".to_owned(),
            message: "secret detail from the server".to_owned(),
        };
        assert_eq!(
            refused.summary(),
            "the S3 request was refused (403 AccessDenied)"
        );
        let odd = S3Error::Status {
            status: 500,
            code: "<script>".to_owned(),
            message: String::new(),
        };
        assert_eq!(odd.summary(), "the S3 request was refused (500)");
    }

    #[test]
    fn builds_path_style_and_virtual_host_urls_under_the_prefix() {
        for prefix in ["owlee", "owlee/", "/owlee/"] {
            let client = S3Client::new(S3Config {
                prefix: prefix.to_owned(),
                ..config()
            })
            .unwrap();
            let target = client.target("blobs/a b");
            assert_eq!(target.url, "http://127.0.0.1:9000/owlee/owlee/blobs/a%20b");
            assert_eq!(target.host, "127.0.0.1:9000");
        }
        let root = S3Client::new(config()).unwrap();
        assert_eq!(root.target("a").url, "http://127.0.0.1:9000/owlee/a");

        let client = S3Client::new(S3Config {
            endpoint: "https://s3.eu-central-1.amazonaws.com/".to_owned(),
            path_style: false,
            ..config()
        })
        .unwrap();
        assert_eq!(
            client.target("").url,
            "https://owlee.s3.eu-central-1.amazonaws.com/"
        );
    }

    #[test]
    fn an_empty_region_signs_for_us_east_1_and_the_config_stays_as_given() {
        let client = S3Client::new(config()).unwrap();
        assert_eq!(client.region, "us-east-1");
        assert_eq!(client.config(), &config());
    }

    #[test]
    fn rejects_invalid_endpoints_and_buckets() {
        for endpoint in [
            "https://s3.example.com/bucket",
            "ftp://s3.example.com",
            "s3.example.com",
            "https://s3.example.com?x=1",
            "https://user@s3.example.com",
        ] {
            let result = S3Client::new(S3Config {
                endpoint: endpoint.to_owned(),
                ..config()
            });
            assert!(matches!(result, Err(S3Error::Config(_))), "{endpoint}");
        }
        for bucket in ["", "Owlee", "owlee files", "owlee_files"] {
            let result = S3Client::new(S3Config {
                bucket: bucket.to_owned(),
                ..config()
            });
            assert!(matches!(result, Err(S3Error::Config(_))), "{bucket:?}");
        }
        for endpoint in [
            "http://minio:9000",
            "https://s3.example.com/",
            "http://10.0.0.5",
        ] {
            assert!(
                S3Client::new(S3Config {
                    endpoint: endpoint.to_owned(),
                    ..config()
                })
                .is_ok(),
                "{endpoint}"
            );
        }
    }

    #[test]
    fn debug_hides_the_secret() {
        assert!(!format!("{:?}", config()).contains("secret"));
    }

    #[test]
    fn reads_list_results_and_unescapes_keys() {
        let xml = "<ListBucketResult><IsTruncated>false</IsTruncated>\
            <Contents><Key>a&amp;b</Key><LastModified>2026-10-08T12:00:00.000Z</LastModified></Contents>\
            <Contents><Key>c</Key></Contents></ListBucketResult>";
        let contents = xml_elements(xml, "Contents");
        assert_eq!(contents.len(), 2);
        assert_eq!(xml_value(contents[0], "Key").as_deref(), Some("a&b"));
        assert_eq!(xml_value(xml, "IsTruncated").as_deref(), Some("false"));
    }
}
