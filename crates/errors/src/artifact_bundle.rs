//! Sentry artifact bundles: a ZIP with a `manifest.json` that names each file's
//! type, URL, and headers. Only the source maps and their minified sources are
//! kept, paired by the `debug-id` header. Nothing is written to disk.

use std::collections::BTreeMap;
use std::io::{Cursor, Read, Write};

use flate2::Compression;
use flate2::write::GzEncoder;
use serde::Deserialize;
use sourcemap::DecodedMap;
use thiserror::Error;
use uuid::Uuid;
use zip::ZipArchive;

/// Sizes are counted while bytes are read, never taken from ZIP headers.
#[derive(Clone, Copy, Debug)]
pub struct BundleLimits {
    pub max_entries: usize,
    pub max_file_bytes: u64,
    pub max_total_bytes: u64,
}

impl BundleLimits {
    /// Real sentry-cli bundles inflate to about 4.4 times their size, so the
    /// total allows 10 times.
    #[must_use]
    pub fn for_bundle(bundle_bytes: usize) -> Self {
        Self {
            max_entries: 10_000,
            max_file_bytes: 50 * 1024 * 1024,
            max_total_bytes: 10 * bundle_bytes as u64,
        }
    }
}

#[derive(Debug)]
pub struct ParsedBundle {
    pub files: Vec<BundleFile>,
    /// Maps and minified sources with no valid debug ID, and minified sources with no map.
    pub skipped: u32,
}

/// One source map, gzip compressed, with its minified source when the bundle has it.
#[derive(Debug)]
pub struct BundleFile {
    pub debug_id: Uuid,
    /// The minified source's URL, else the map's.
    pub url: String,
    pub map_gz: Vec<u8>,
    pub minified_gz: Option<Vec<u8>>,
}

/// The text is the `detail` that the upload tool prints.
#[derive(Debug, Error, PartialEq, Eq)]
pub enum BundleError {
    #[error("The bundle is not a valid ZIP file: {0}")]
    Zip(String),
    #[error("The bundle has more than {max} files.")]
    TooManyEntries { max: usize },
    #[error("manifest.json is missing or invalid: {0}")]
    Manifest(String),
    #[error("{path} is in manifest.json but not in the bundle.")]
    MissingFile { path: String },
    #[error("{path} cannot be read: {reason}")]
    Unreadable { path: String, reason: String },
    #[error("{path} is larger than {max} bytes uncompressed.")]
    FileTooLarge { path: String, max: u64 },
    #[error("The files in the bundle are larger than {max} bytes uncompressed.")]
    TooLarge { max: u64 },
    #[error("{path} is not a valid source map: {reason}")]
    InvalidMap { path: String, reason: String },
}

#[derive(Deserialize)]
struct Manifest {
    files: BTreeMap<String, ManifestFile>,
}

#[derive(Deserialize)]
struct ManifestFile {
    #[serde(rename = "type")]
    kind: FileType,
    url: String,
    #[serde(default)]
    headers: BTreeMap<String, String>,
}

#[derive(Deserialize, PartialEq, Eq)]
#[serde(rename_all = "snake_case")]
enum FileType {
    SourceMap,
    MinifiedSource,
    #[serde(other)]
    Other,
}

impl ManifestFile {
    fn debug_id(&self) -> Option<Uuid> {
        self.headers
            .iter()
            .find(|(name, _)| name.eq_ignore_ascii_case("debug-id"))
            .and_then(|(_, value)| Uuid::parse_str(value.trim()).ok())
    }
}

/// Zip paths of one debug ID.
#[derive(Default)]
struct Pair<'a> {
    map: Option<&'a str>,
    minified: Option<&'a str>,
}

struct Reader<'a> {
    archive: ZipArchive<Cursor<&'a [u8]>>,
    limits: BundleLimits,
    read: u64,
}

impl Reader<'_> {
    fn read(&mut self, path: &str) -> Result<Vec<u8>, BundleError> {
        let entry = self.archive.by_name(path).map_err(|error| match error {
            zip::result::ZipError::FileNotFound => BundleError::MissingFile {
                path: path.to_owned(),
            },
            other => BundleError::Unreadable {
                path: path.to_owned(),
                reason: other.to_string(),
            },
        })?;
        let cap = self
            .limits
            .max_file_bytes
            .min(self.limits.max_total_bytes - self.read);
        let mut data = Vec::new();
        entry
            .take(cap + 1)
            .read_to_end(&mut data)
            .map_err(|error| BundleError::Unreadable {
                path: path.to_owned(),
                reason: error.to_string(),
            })?;
        let len = data.len() as u64;
        if len > self.limits.max_file_bytes {
            return Err(BundleError::FileTooLarge {
                path: path.to_owned(),
                max: self.limits.max_file_bytes,
            });
        }
        if len > cap {
            return Err(BundleError::TooLarge {
                max: self.limits.max_total_bytes,
            });
        }
        self.read += len;
        Ok(data)
    }
}

/// Fails on the first map that does not parse, naming its zip path. Each map
/// and minified source is compressed as soon as it is checked, so memory holds
/// only one raw pair at a time.
pub fn parse_bundle(zip: &[u8], limits: BundleLimits) -> Result<ParsedBundle, BundleError> {
    let archive =
        ZipArchive::new(Cursor::new(zip)).map_err(|error| BundleError::Zip(error.to_string()))?;
    if archive.len() > limits.max_entries {
        return Err(BundleError::TooManyEntries {
            max: limits.max_entries,
        });
    }
    let mut reader = Reader {
        archive,
        limits,
        read: 0,
    };
    let manifest: Manifest = match reader.read("manifest.json") {
        Ok(bytes) => serde_json::from_slice(&bytes)
            .map_err(|error| BundleError::Manifest(error.to_string()))?,
        Err(BundleError::MissingFile { .. }) => {
            return Err(BundleError::Manifest(
                "the bundle has no manifest.json".to_owned(),
            ));
        }
        Err(error) => return Err(error),
    };

    let mut skipped = 0;
    let mut pairs: BTreeMap<Uuid, Pair> = BTreeMap::new();
    for (path, file) in &manifest.files {
        if file.kind == FileType::Other {
            continue;
        }
        let Some(debug_id) = file.debug_id() else {
            skipped += 1;
            continue;
        };
        let pair = pairs.entry(debug_id).or_default();
        if file.kind == FileType::SourceMap {
            pair.map = Some(path);
        } else {
            pair.minified = Some(path);
        }
    }

    let mut files = Vec::new();
    for (debug_id, pair) in pairs {
        let Some(map_path) = pair.map else {
            skipped += 1;
            continue;
        };
        let map = reader.read(map_path)?;
        let minified = pair.minified.map(|path| reader.read(path)).transpose()?;
        check_map(&map).map_err(|error| BundleError::InvalidMap {
            path: map_path.to_owned(),
            reason: error.to_string(),
        })?;
        let url_path = pair.minified.unwrap_or(map_path);
        files.push(BundleFile {
            debug_id,
            url: manifest.files[url_path].url.clone(),
            map_gz: gzip(&map),
            minified_gz: minified.as_deref().map(gzip),
        });
    }
    Ok(ParsedBundle { files, skipped })
}

/// The decoding that `symbolic-sourcemapcache` does before it builds a cache.
fn check_map(map: &[u8]) -> Result<(), sourcemap::Error> {
    if let DecodedMap::Index(index) = sourcemap::decode_slice(map)? {
        index.flatten()?;
    }
    Ok(())
}

fn gzip(data: &[u8]) -> Vec<u8> {
    let mut encoder = GzEncoder::new(Vec::new(), Compression::default());
    encoder
        .write_all(data)
        .expect("writing to a Vec cannot fail");
    encoder.finish().expect("writing to a Vec cannot fail")
}

#[cfg(test)]
mod tests {
    use std::io::Write;

    use flate2::read::GzDecoder;
    use zip::write::SimpleFileOptions;

    use super::*;

    const SENTRY_CLI: &[u8] = include_bytes!("../tests/fixtures/sentry-cli-bundle.zip");
    const VITE_PLUGIN: &[u8] = include_bytes!("../tests/fixtures/vite-plugin-bundle.zip");
    const MAP: &str = r#"{"version":3,"sources":["a.ts"],"names":[],"mappings":"AAAA"}"#;

    fn bundle(entries: &[(&str, &[u8])]) -> Vec<u8> {
        let mut writer = zip::ZipWriter::new(Cursor::new(Vec::new()));
        for (name, data) in entries {
            writer
                .start_file(*name, SimpleFileOptions::default())
                .unwrap();
            writer.write_all(data).unwrap();
        }
        writer.finish().unwrap().into_inner()
    }

    fn manifest(files: serde_json::Value) -> Vec<u8> {
        serde_json::json!({ "files": files })
            .to_string()
            .into_bytes()
    }

    fn gunzip(data: &[u8]) -> String {
        let mut text = String::new();
        GzDecoder::new(data).read_to_string(&mut text).unwrap();
        text
    }

    fn parse(zip: &[u8]) -> Result<ParsedBundle, BundleError> {
        parse_bundle(zip, BundleLimits::for_bundle(zip.len()))
    }

    #[test]
    fn reads_real_tool_bundles() {
        for (zip, debug_id, url) in [
            (
                SENTRY_CLI,
                "509dc9fd-13b2-57ff-8986-96d65da9f299",
                "~/assets/index-DuDTLoMF.js",
            ),
            (
                VITE_PLUGIN,
                "00ba5e44-f25a-4edb-a538-524d0b462113",
                "~/00ba5e44-f25a-4edb-a538-524d0b462113-0.js",
            ),
        ] {
            let parsed = parse(zip).unwrap();
            assert_eq!(parsed.skipped, 0);
            assert_eq!(parsed.files.len(), 1);
            let file = &parsed.files[0];
            assert_eq!(file.debug_id.to_string(), debug_id);
            assert_eq!(file.url, url);
            assert!(gunzip(&file.map_gz).contains("parseOrderTotal"));
            assert!(gunzip(file.minified_gz.as_ref().unwrap()).contains(debug_id));
        }
    }

    #[test]
    fn pairs_by_debug_id_and_counts_skipped_files() {
        let id = "B4A1F2C3-0000-4000-8000-000000000001";
        let zip = bundle(&[
            (
                "manifest.json",
                &manifest(serde_json::json!({
                    "a.js.map": { "type": "source_map", "url": "~/a.js.map", "headers": { "Debug-Id": id } },
                    "b.js.map": { "type": "source_map", "url": "~/b.js.map", "headers": { "debug-id": "not-a-uuid" } },
                    "c.js": { "type": "minified_source", "url": "~/c.js", "headers": { "debug-id": "c0000000-0000-4000-8000-000000000003" } },
                    "d.js.map": { "type": "source_map", "url": "~/d.js.map", "headers": { "debug-id": "d0000000-0000-4000-8000-000000000004" } },
                    "e.js": { "type": "source", "url": "~/e.js", "headers": {} },
                })),
            ),
            ("a.js.map", MAP.as_bytes()),
            ("d.js.map", MAP.as_bytes()),
        ]);
        let parsed = parse(&zip).unwrap();
        assert_eq!(parsed.skipped, 2);
        let found: Vec<(String, &str, bool)> = parsed
            .files
            .iter()
            .map(|file| {
                (
                    file.debug_id.to_string(),
                    file.url.as_str(),
                    file.minified_gz.is_some(),
                )
            })
            .collect();
        assert_eq!(
            found,
            [
                (
                    "b4a1f2c3-0000-4000-8000-000000000001".to_owned(),
                    "~/a.js.map",
                    false
                ),
                (
                    "d0000000-0000-4000-8000-000000000004".to_owned(),
                    "~/d.js.map",
                    false
                ),
            ]
        );
    }

    #[test]
    fn an_invalid_map_names_its_path() {
        let zip = bundle(&[
            (
                "manifest.json",
                &manifest(serde_json::json!({
                    "files/x.js.map": { "type": "source_map", "url": "~/x.js.map", "headers": { "debug-id": "a0000000-0000-4000-8000-000000000001" } },
                })),
            ),
            ("files/x.js.map", b"{\"version\":3,\"mappings\":"),
        ]);
        let error = parse(&zip).unwrap_err();
        assert!(
            error
                .to_string()
                .starts_with("files/x.js.map is not a valid source map"),
            "{error}"
        );
    }

    #[test]
    fn refuses_too_many_entries() {
        let names: Vec<String> = (0..10_001).map(|index| format!("{index}.txt")).collect();
        let entries: Vec<(&str, &[u8])> =
            names.iter().map(|name| (name.as_str(), &b""[..])).collect();
        assert_eq!(
            parse(&bundle(&entries)).unwrap_err(),
            BundleError::TooManyEntries { max: 10_000 }
        );
    }

    #[test]
    fn counts_inflated_bytes_while_reading() {
        let big = vec![b' '; 2048];
        let zip = bundle(&[
            (
                "manifest.json",
                &manifest(serde_json::json!({
                    "x.js.map": { "type": "source_map", "url": "~/x.js.map", "headers": { "debug-id": "a0000000-0000-4000-8000-000000000001" } },
                })),
            ),
            ("x.js.map", &big),
        ]);
        let limits = BundleLimits {
            max_entries: 10,
            max_file_bytes: 1024,
            max_total_bytes: 1 << 20,
        };
        assert_eq!(
            parse_bundle(&zip, limits).unwrap_err(),
            BundleError::FileTooLarge {
                path: "x.js.map".to_owned(),
                max: 1024
            }
        );
        let limits = BundleLimits {
            max_file_bytes: 1 << 20,
            max_total_bytes: 1024,
            ..limits
        };
        assert_eq!(
            parse_bundle(&zip, limits).unwrap_err(),
            BundleError::TooLarge { max: 1024 }
        );
    }
}
