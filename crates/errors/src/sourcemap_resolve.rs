//! Resolution of minified JavaScript frames with source maps found by debug ID.
//! The caller fetches the caches that [`sourcemap_debug_ids`] names, then
//! [`resolve_js_frames`] rewrites the raw event in place.

use std::collections::HashMap;

use serde_json::{Map, Value, json};
use symbolic_sourcemapcache::{
    ScopeLookupResult, SourceLocation, SourceMapCache, SourceMapCacheWriter,
    SourceMapCacheWriterError, SourcePosition,
};
use uuid::Uuid;

/// Frames of further debug IDs stay minified (D13).
const MAX_SOURCEMAPS_PER_EVENT: usize = 10;

const CONTEXT_LINES: usize = 5;
const MAX_CONTEXT_CHARS: usize = 150;

/// Builds a serialized `SourceMapCache`. Upload checks and lookups both use
/// it. With an empty minified source the scopes are unknown, and function
/// names come only from the map.
pub fn build_cache(minified: &[u8], map: &[u8]) -> Result<Vec<u8>, SourceMapCacheWriterError> {
    let writer = SourceMapCacheWriter::new(
        &String::from_utf8_lossy(minified),
        &String::from_utf8_lossy(map),
    )?;
    let mut bytes = Vec::new();
    writer
        .serialize(&mut bytes)
        .expect("writing to a Vec cannot fail");
    Ok(bytes)
}

/// The debug IDs whose caches [`resolve_js_frames`] needs, in frame order.
/// Empty when the event names no source map image, so most events cost nothing.
pub fn sourcemap_debug_ids(raw: &Value) -> Vec<Uuid> {
    let images = images_of(raw);
    if images.is_empty() {
        return Vec::new();
    }
    let mut ids = matched_ids(raw, &images);
    ids.truncate(MAX_SOURCEMAPS_PER_EVENT);
    ids
}

/// Rewrites each frame that matches a source map image to its original
/// location, and adds an `errors` entry for each problem. `lookup` gives the
/// serialized cache of a debug ID, or `None` when the app has no such file.
/// Returns whether the event changed.
pub fn resolve_js_frames<'c>(raw: &mut Value, lookup: impl Fn(Uuid) -> Option<&'c [u8]>) -> bool {
    let images = images_of(raw);
    if images.is_empty() {
        return false;
    }
    let caches: HashMap<Uuid, Cache<'c>> = matched_ids(raw, &images)
        .into_iter()
        .take(MAX_SOURCEMAPS_PER_EVENT)
        .map(|id| {
            let cache = match lookup(id) {
                None => Cache::Missing,
                Some(bytes) => SourceMapCache::parse(bytes).map_or(Cache::Unreadable, Cache::Ready),
            };
            (id, cache)
        })
        .collect();

    let mut errors = Errors::default();
    let mut changed = false;
    for_each_frame_mut(raw, |frame| {
        let Some(Matched {
            debug_id,
            url,
            lineno,
            colno,
        }) = match_frame(frame, &images)
        else {
            return;
        };
        let position = SourcePosition::new(lineno - 1, colno.saturating_sub(1));
        let kind = match caches.get(&debug_id) {
            None => "js_too_many_sources",
            Some(Cache::Missing) => "js_no_source",
            Some(Cache::Unreadable) => "js_invalid_source",
            Some(Cache::Ready(cache)) => match cache.lookup(position) {
                Some(location) => {
                    apply_location(frame, &location, &url);
                    changed = true;
                    return;
                }
                // Bundler runtime code has no mapping. Its minified name and
                // file change with each build, so it must not group.
                None => {
                    frame.insert("in_app".to_owned(), Value::Bool(false));
                    changed = true;
                    "js_invalid_source"
                }
            },
        };
        errors.add(kind, url, debug_id);
    });
    changed |= errors.write_to(raw);
    changed
}

enum Cache<'c> {
    Missing,
    Unreadable,
    Ready(SourceMapCache<'c>),
}

struct Matched {
    debug_id: Uuid,
    /// `abs_path` without an `async ` prefix, the image's `code_file`.
    url: String,
    lineno: u32,
    colno: u32,
}

const FRAME_LISTS: [&str; 2] = ["exception", "threads"];

fn for_each_frame(raw: &Value, mut visit: impl FnMut(&Map<String, Value>)) {
    for key in FRAME_LISTS {
        let values = raw
            .get(key)
            .and_then(|list| list.get("values"))
            .and_then(Value::as_array);
        for value in values.into_iter().flatten() {
            let frames = value
                .pointer("/stacktrace/frames")
                .and_then(Value::as_array);
            frames
                .into_iter()
                .flatten()
                .filter_map(Value::as_object)
                .for_each(&mut visit);
        }
    }
}

fn for_each_frame_mut(raw: &mut Value, mut visit: impl FnMut(&mut Map<String, Value>)) {
    for key in FRAME_LISTS {
        let values = raw
            .get_mut(key)
            .and_then(|list| list.get_mut("values"))
            .and_then(Value::as_array_mut);
        for value in values.into_iter().flatten() {
            let frames = value
                .pointer_mut("/stacktrace/frames")
                .and_then(Value::as_array_mut);
            frames
                .into_iter()
                .flatten()
                .filter_map(Value::as_object_mut)
                .for_each(&mut visit);
        }
    }
}

/// `code_file` to debug ID, from `debug_meta.images` of type `sourcemap`.
fn images_of(raw: &Value) -> HashMap<String, Uuid> {
    raw.pointer("/debug_meta/images")
        .and_then(Value::as_array)
        .into_iter()
        .flatten()
        .filter(|image| image.get("type").and_then(Value::as_str) == Some("sourcemap"))
        .filter_map(|image| {
            let code_file = image.get("code_file")?.as_str()?;
            let debug_id = Uuid::parse_str(image.get("debug_id")?.as_str()?.trim()).ok()?;
            Some((code_file.to_owned(), debug_id))
        })
        .collect()
}

/// Distinct debug IDs of the matched frames, in the order frames name them.
fn matched_ids(raw: &Value, images: &HashMap<String, Uuid>) -> Vec<Uuid> {
    let mut ids = Vec::new();
    for_each_frame(raw, |frame| {
        if let Some(matched) = match_frame(frame, images)
            && !ids.contains(&matched.debug_id)
        {
            ids.push(matched.debug_id);
        }
    });
    ids
}

/// The path of a frame: `abs_path`, else `filename`. The browser SDK sends only
/// `filename` and sets the image's `code_file` from it.
fn frame_path(frame: &Map<String, Value>) -> Option<&str> {
    frame
        .get("abs_path")
        .or_else(|| frame.get("filename"))?
        .as_str()
}

fn match_frame(frame: &Map<String, Value>, images: &HashMap<String, Uuid>) -> Option<Matched> {
    let path = frame_path(frame)?;
    if path == "native" || path == "[native code]" {
        return None;
    }
    let lineno = u32::try_from(frame.get("lineno")?.as_u64()?)
        .ok()
        .filter(|line| *line > 0)?;
    let url = path.strip_prefix("async ").unwrap_or(path);
    let debug_id = *images.get(url)?;
    let colno = frame
        .get("colno")
        .and_then(Value::as_u64)
        .map_or(0, |col| u32::try_from(col).unwrap_or(u32::MAX));
    Some(Matched {
        debug_id,
        url: url.to_owned(),
        lineno,
        colno,
    })
}

fn apply_location(frame: &mut Map<String, Value>, location: &SourceLocation, url: &str) {
    let data = json!({
        "sourcemap": url,
        "resolved_with": "debug_id",
        "orig_lineno": frame.get("lineno"),
        "orig_colno": frame.get("colno"),
        "orig_function": frame.get("function"),
        "orig_abs_path": frame_path(frame),
    });
    frame.insert("lineno".to_owned(), json!(location.line() + 1));
    frame.insert("colno".to_owned(), json!(location.column() + 1));

    if let Some(name) = location.file_name().filter(|name| !name.is_empty()) {
        let abs_path = join_paths(url, name);
        let filename = if name.starts_with("webpack:") {
            webpack_filename(name)
        } else {
            name.to_owned()
        };
        let vendor = abs_path.contains("/node_modules/")
            || filename.contains("/node_modules/")
            || (name.starts_with("webpack:") && filename.starts_with("~/"));
        if vendor {
            frame.insert("in_app".to_owned(), Value::Bool(false));
        }
        frame.insert("abs_path".to_owned(), Value::String(abs_path));
        frame.insert("filename".to_owned(), Value::String(filename));
    }

    let function = match location.scope() {
        ScopeLookupResult::NamedScope(name) => Some(name.to_owned()),
        ScopeLookupResult::AnonymousScope => Some("<anonymous>".to_owned()),
        ScopeLookupResult::Unknown => None,
    };
    if let Some(function) = function {
        frame.insert("function".to_owned(), Value::String(function));
    }

    for key in ["pre_context", "context_line", "post_context"] {
        frame.remove(key);
    }
    if let Some(source) = location.file().and_then(|file| file.source()) {
        let line = location.line() as usize;
        let first = line.saturating_sub(CONTEXT_LINES);
        let mut lines: Vec<String> = source
            .lines()
            .skip(first)
            .take(line - first + CONTEXT_LINES + 1)
            .map(|text| text.chars().take(MAX_CONTEXT_CHARS).collect())
            .collect();
        if lines.len() > line - first {
            let post = lines.split_off(line - first + 1);
            let context = lines.pop();
            frame.insert("pre_context".to_owned(), json!(lines));
            frame.insert("context_line".to_owned(), json!(context));
            frame.insert("post_context".to_owned(), json!(post));
        }
    }

    match frame.get_mut("data") {
        Some(Value::Object(existing)) => {
            if let Value::Object(added) = data {
                existing.extend(added);
            }
        }
        _ => {
            frame.insert("data".to_owned(), data);
        }
    }
}

/// `path` relative to the minified file's URL. A path with its own scheme
/// stays as it is, and `~/` means the root of the origin.
fn join_paths(base: &str, path: &str) -> String {
    if path.contains("://") || path.starts_with("webpack:") {
        return path.to_owned();
    }
    let (origin, base_path) = match base.split_once("://") {
        Some((scheme, rest)) => {
            let (host, path) = rest.split_at(rest.find('/').unwrap_or(rest.len()));
            (format!("{scheme}://{host}"), path)
        }
        None => (String::new(), base),
    };
    let path = path.strip_prefix('~').unwrap_or(path);
    let mut segments: Vec<&str> = Vec::new();
    if !path.starts_with('/') {
        segments.extend(base_path.split('/').filter(|segment| !segment.is_empty()));
        segments.pop();
    }
    for segment in path.split('/') {
        match segment {
            "" | "." => {}
            ".." => {
                segments.pop();
            }
            segment => segments.push(segment),
        }
    }
    format!("{origin}/{}", segments.join("/"))
}

/// `webpack://<ns>/./src/x.ts` becomes `./src/x.ts`, `webpack:///x` becomes
/// `x`, and a path with `/~/` keeps the `~/` from there on.
fn webpack_filename(name: &str) -> String {
    if let Some((_, rest)) = name.split_once("/~/") {
        return format!("~/{rest}");
    }
    if let Some(rest) = name.strip_prefix("webpack:///") {
        return rest.to_owned();
    }
    if let Some((_, path)) = name
        .strip_prefix("webpack://")
        .and_then(|rest| rest.split_once('/'))
        && let Some(path) = path.strip_prefix("./")
    {
        return format!("./{path}");
    }
    name.to_owned()
}

/// At most one entry per type and debug ID.
#[derive(Default)]
struct Errors(Vec<(&'static str, String, Uuid)>);

impl Errors {
    fn add(&mut self, kind: &'static str, url: String, debug_id: Uuid) {
        if !self
            .0
            .iter()
            .any(|(seen, _, id)| *seen == kind && *id == debug_id)
        {
            self.0.push((kind, url, debug_id));
        }
    }

    fn write_to(self, raw: &mut Value) -> bool {
        if self.0.is_empty() {
            return false;
        }
        let Some(event) = raw.as_object_mut() else {
            return false;
        };
        let entry = event
            .entry("errors")
            .or_insert_with(|| Value::Array(Vec::new()));
        if !entry.is_array() {
            *entry = Value::Array(Vec::new());
        }
        let list = entry.as_array_mut().expect("set to an array above");
        list.extend(self.0.into_iter().map(|(kind, url, debug_id)| {
            json!({ "type": kind, "url": url, "debug_id": debug_id.to_string() })
        }));
        true
    }
}

#[cfg(test)]
mod tests {
    use std::io::Read;

    use flate2::read::GzDecoder;

    use super::*;
    use crate::{BundleLimits, normalize_event, parse_bundle};

    const BUILD_A: &[u8] = include_bytes!("../tests/fixtures/orders-build-a.zip");
    const BUILD_B: &[u8] = include_bytes!("../tests/fixtures/orders-build-b.zip");

    fn gunzip(data: &[u8]) -> Vec<u8> {
        let mut out = Vec::new();
        GzDecoder::new(data).read_to_end(&mut out).unwrap();
        out
    }

    /// The debug ID and cache of the one file in a bundle.
    fn bundle_cache(zip: &[u8]) -> (Uuid, Vec<u8>) {
        let file = parse_bundle(zip, BundleLimits::for_bundle(zip.len()))
            .unwrap()
            .files
            .remove(0);
        let minified = gunzip(file.minified_gz.as_ref().unwrap());
        (
            file.debug_id,
            build_cache(&minified, &gunzip(&file.map_gz)).unwrap(),
        )
    }

    const URL_A: &str = "https://shop.example/assets/index-DG_4suBc.js";
    const URL_B: &str = "https://shop.example/assets/index-C76C13nd.js";
    const MAIN_TS: [&str; 8] = [
        "import { sumPrices } from \"order-lib\";",
        "",
        "function parseOrderTotal(text: string): number {",
        "  const order = JSON.parse(text);",
        "  return sumPrices(order.items);",
        "}",
        "",
        "document.body.textContent = String(parseOrderTotal(location.hash.slice(1)));",
    ];

    /// A browser event with one exception. `frames` are `(line, column,
    /// function)` innermost first, as a V8 stack prints them.
    fn event(images: &[(&str, Uuid)], url: &str, frames: &[(u32, u32, &str)]) -> Value {
        let frames: Vec<Value> = frames
            .iter()
            .rev()
            .map(|(line, column, function)| {
                json!({ "filename": url, "abs_path": url, "function": function, "lineno": line, "colno": column, "in_app": true })
            })
            .collect();
        let images: Vec<Value> = images
            .iter()
            .map(|(code_file, id)| json!({ "type": "sourcemap", "code_file": code_file, "debug_id": id.to_string() }))
            .collect();
        json!({
            "platform": "javascript",
            "exception": { "values": [{ "type": "TypeError", "value": "Cannot read properties of undefined (reading 'reduce')", "stacktrace": { "frames": frames } }] },
            "debug_meta": { "images": images },
        })
    }

    /// The V8 stacks of the two builds, from running them in Node.
    fn build_a_event(debug_id: Uuid) -> Value {
        let frames = [
            (3, 775, "t"),
            (3, 846, "e"),
            (3, 902, "?"),
            (3, 23, "?"),
            (3, 931, "?"),
        ];
        event(&[(URL_A, debug_id)], URL_A, &frames)
    }

    fn build_b_event(debug_id: Uuid) -> Value {
        let frames = [
            (3, 775, "t"),
            (3, 879, "n"),
            (3, 961, "?"),
            (3, 23, "?"),
            (3, 990, "?"),
        ];
        event(&[(URL_B, debug_id)], URL_B, &frames)
    }

    /// Innermost first.
    fn frames(raw: &Value) -> Vec<Value> {
        let mut frames = raw["exception"]["values"][0]["stacktrace"]["frames"]
            .as_array()
            .unwrap()
            .clone();
        frames.reverse();
        frames
    }

    fn resolve(raw: &mut Value, caches: &[(Uuid, &[u8])]) -> bool {
        resolve_js_frames(raw, |id| {
            caches
                .iter()
                .find(|(known, _)| *known == id)
                .map(|(_, bytes)| *bytes)
        })
    }

    /// Generated column 0 of line 1 maps to `a.ts` line 1, column 1 to line
    /// 6, and line 2 to line 11. Line 6 is 200 characters long.
    fn hand_cache() -> Vec<u8> {
        let mut lines: Vec<String> = (1..=14).map(|line| format!("line {line}")).collect();
        lines[5] = "x".repeat(200);
        let map = json!({
            "version": 3,
            "sources": ["webpack://shop/./src/a.ts"],
            "sourcesContent": [lines.join("\n")],
            "names": [],
            "mappings": "AAAA,CAKA;AAKA",
        });
        build_cache(b"", map.to_string().as_bytes()).unwrap()
    }

    fn id(index: u32) -> Uuid {
        Uuid::from_u128(0xa000_0000_0000_4000_8000_0000_0000_0000 + u128::from(index))
    }

    #[test]
    fn resolves_a_real_vite_build() {
        let (debug_id, cache) = bundle_cache(BUILD_A);
        let mut raw = build_a_event(debug_id);
        assert_eq!(sourcemap_debug_ids(&raw), [debug_id]);
        assert!(resolve(&mut raw, &[(debug_id, &cache)]));
        let frames = frames(&raw);

        let parse = &frames[1];
        assert_eq!(parse["filename"], "../../src/main.ts");
        assert_eq!(parse["abs_path"], "https://shop.example/src/main.ts");
        assert_eq!(parse["function"], "parseOrderTotal");
        assert_eq!((&parse["lineno"], &parse["colno"]), (&json!(5), &json!(10)));
        assert_eq!(parse["pre_context"], json!(MAIN_TS[0..4]));
        assert_eq!(parse["context_line"], MAIN_TS[4]);
        assert_eq!(parse["post_context"], json!(MAIN_TS[5..8]));
        assert_eq!(parse["in_app"], true);
        assert_eq!(
            parse["data"],
            json!({ "sourcemap": URL_A, "resolved_with": "debug_id", "orig_lineno": 3, "orig_colno": 846, "orig_function": "e", "orig_abs_path": URL_A })
        );

        let library = &frames[0];
        assert_eq!(library["filename"], "../../node_modules/order-lib/index.js");
        assert_eq!(library["function"], "sumPrices");
        assert_eq!(library["in_app"], false);

        assert_eq!(frames[2]["function"], "<anonymous>");
        assert_eq!(
            (&frames[2]["lineno"], &frames[2]["colno"]),
            (&json!(8), &json!(36))
        );

        for runtime in &frames[3..] {
            assert_eq!(runtime["abs_path"], URL_A);
            assert_eq!(runtime["in_app"], false);
            assert!(runtime.get("data").is_none());
        }
        assert_eq!(
            raw["errors"],
            json!([{ "type": "js_invalid_source", "url": URL_A, "debug_id": debug_id.to_string() }])
        );
    }

    /// `@sentry/browser` 11.22 sends `filename` and no `abs_path`.
    #[test]
    fn resolves_frames_that_have_only_a_filename() {
        let (debug_id, cache) = bundle_cache(BUILD_A);
        let mut raw = build_a_event(debug_id);
        for_each_frame_mut(&mut raw, |frame| {
            frame.remove("abs_path");
        });
        assert!(resolve(&mut raw, &[(debug_id, &cache)]));
        let parse = &frames(&raw)[1];
        assert_eq!(parse["function"], "parseOrderTotal");
        assert_eq!(parse["abs_path"], "https://shop.example/src/main.ts");
        assert_eq!(parse["data"]["orig_abs_path"], URL_A);
    }

    #[test]
    fn two_builds_of_the_same_source_group_together() {
        let (id_a, cache_a) = bundle_cache(BUILD_A);
        let (id_b, cache_b) = bundle_cache(BUILD_B);
        let mut a = build_a_event(id_a);
        let mut b = build_b_event(id_b);
        assert_ne!(
            normalize_event(a.clone()).fingerprint,
            normalize_event(b.clone()).fingerprint
        );
        resolve(&mut a, &[(id_a, &cache_a)]);
        resolve(&mut b, &[(id_b, &cache_b)]);
        assert_eq!(
            normalize_event(a).fingerprint,
            normalize_event(b).fingerprint
        );
    }

    #[test]
    fn first_position_maps_to_the_first_token() {
        let cache = hand_cache();
        let mut raw = event(&[(URL_A, id(0))], URL_A, &[(1, 1, "t")]);
        resolve(&mut raw, &[(id(0), &cache)]);
        let frame = &frames(&raw)[0];
        assert_eq!((&frame["lineno"], &frame["colno"]), (&json!(1), &json!(1)));
        assert_eq!(frame["context_line"], "line 1");
        assert_eq!(frame["pre_context"], json!([]));
        assert_eq!(frame["filename"], "./src/a.ts");
        assert_eq!(frame["abs_path"], "webpack://shop/./src/a.ts");
        assert_eq!(frame["function"], "t", "no minified source, so no scope");
    }

    #[test]
    fn context_is_five_lines_each_way_and_cut() {
        let cache = hand_cache();
        let mut raw = event(&[(URL_A, id(0))], URL_A, &[(1, 2, "t")]);
        resolve(&mut raw, &[(id(0), &cache)]);
        let frame = &frames(&raw)[0];
        assert_eq!(frame["lineno"], 6);
        assert_eq!(frame["context_line"], "x".repeat(150));
        assert_eq!(
            frame["pre_context"],
            json!(["line 1", "line 2", "line 3", "line 4", "line 5"])
        );
        assert_eq!(
            frame["post_context"],
            json!(["line 7", "line 8", "line 9", "line 10", "line 11"])
        );
    }

    #[test]
    fn unmatched_frames_stay_and_unknown_debug_ids_add_one_error() {
        let cache = hand_cache();
        let mut raw = event(&[(URL_A, id(0)), (URL_B, id(1))], URL_A, &[(1, 1, "t")]);
        let frames_of = raw
            .pointer_mut("/exception/values/0/stacktrace/frames")
            .unwrap();
        let other = json!({ "abs_path": "https://shop.example/vendor.js", "function": "v", "lineno": 1, "colno": 1 });
        let missing = json!({ "abs_path": format!("async {URL_B}"), "function": "m", "lineno": 1, "colno": 5 });
        let frames_of = frames_of.as_array_mut().unwrap();
        frames_of.extend([other.clone(), missing.clone(), missing.clone()]);

        assert!(resolve(&mut raw, &[(id(0), &cache)]));
        let frames = frames(&raw);
        assert_eq!(frames[2], other);
        assert_eq!(frames[0], missing);
        assert_eq!(
            raw["errors"],
            json!([{ "type": "js_no_source", "url": URL_B, "debug_id": id(1).to_string() }])
        );
    }

    #[test]
    fn resolves_ten_debug_ids_at_most() {
        let cache = hand_cache();
        let urls: Vec<String> = (0..11)
            .map(|index| format!("https://shop.example/{index}.js"))
            .collect();
        let images: Vec<(&str, Uuid)> = (0..11)
            .map(|index| (urls[index].as_str(), id(index as u32)))
            .collect();
        let mut raw = event(&images, &urls[0], &[]);
        let frames_of: Vec<Value> = urls
            .iter()
            .map(|url| json!({ "abs_path": url, "function": "t", "lineno": 1, "colno": 1 }))
            .collect();
        raw["exception"]["values"][0]["stacktrace"]["frames"] = json!(frames_of);

        assert_eq!(
            sourcemap_debug_ids(&raw),
            (0..10).map(id).collect::<Vec<_>>()
        );
        resolve_js_frames(&mut raw, |_| Some(&cache[..]));
        let resolved = raw["exception"]["values"][0]["stacktrace"]["frames"]
            .as_array()
            .unwrap()
            .iter()
            .filter(|frame| frame["data"]["resolved_with"] == "debug_id")
            .count();
        assert_eq!(resolved, 10);
        assert_eq!(
            raw["errors"],
            json!([{ "type": "js_too_many_sources", "url": urls[10], "debug_id": id(10).to_string() }])
        );
    }

    #[test]
    fn events_without_images_do_no_lookup() {
        let mut raw = event(&[], URL_A, &[(3, 846, "e")]);
        let before = raw.clone();
        assert!(sourcemap_debug_ids(&raw).is_empty());
        assert!(!resolve_js_frames(&mut raw, |_| panic!(
            "no lookup expected"
        )));
        assert_eq!(raw, before);
    }

    #[test]
    fn joins_source_paths_to_the_minified_url() {
        for (base, path, joined) in [
            (
                "https://a.example/assets/x.js",
                "../../src/main.ts",
                "https://a.example/src/main.ts",
            ),
            (
                "https://a.example/assets/x.js",
                "./y.ts",
                "https://a.example/assets/y.ts",
            ),
            (
                "https://a.example/assets/x.js",
                "~/z.ts",
                "https://a.example/z.ts",
            ),
            (
                "https://a.example/assets/x.js",
                "/z.ts",
                "https://a.example/z.ts",
            ),
            ("app:///main.js", "../src/a.ts", "app:///src/a.ts"),
            ("/srv/app/dist/x.js", "../src/a.ts", "/srv/app/src/a.ts"),
            (
                "https://a.example/x.js",
                "webpack://shop/./src/a.ts",
                "webpack://shop/./src/a.ts",
            ),
        ] {
            assert_eq!(join_paths(base, path), joined, "{base} + {path}");
        }
        for (name, filename) in [
            ("webpack://shop/./src/a.ts", "./src/a.ts"),
            (
                "webpack:///../node_modules/x/y.js",
                "../node_modules/x/y.js",
            ),
            ("webpack://shop/~/lodash/index.js", "~/lodash/index.js"),
        ] {
            assert_eq!(webpack_filename(name), filename);
        }
    }
}
