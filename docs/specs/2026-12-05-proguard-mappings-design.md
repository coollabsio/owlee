# ProGuard and R8 mappings design

Status: built, 2026-12-05. Issue [#67](https://github.com/coollabsio/owlee/issues/67), split from
[#49](https://github.com/coollabsio/owlee/issues/49).

## 1. Goal

R8 shrinks an Android release build and renames its classes and methods (`com.example.shop.a.a`). A stack trace of
that build cannot be read, and the names change with each build, so the same bug opens a new issue after each
release. R8 writes a text mapping from obfuscated names to original ones. This design lets a build upload the mapping
with the Sentry tools it already uses, and resolves Java frames at ingest, before the fingerprint, as source maps do
(`2026-12-02-source-maps-design.md`).

The rules of the source maps design stay: one binary, no Symbolicator, resolution at ingest, the same storage and
retention, a list per app.

## 2. Scope

### In scope

- Upload with `sentry-cli proguard upload` (alias `upload-proguard`) and the Sentry Android Gradle plugin, which runs
  sentry-cli.
- Storage, list, delete, retention, and size caps.
- Resolution of the exception class and the Java frames of events that name the mapping's UUID.

### Not in scope

- `posthog-cli proguard upload` (D9).
- Other debug files: dSYMs, ELF, PDB, JVM source bundles (#49).
- R8's outline frames and `rewriteFrame` rules, and dropping synthesized frames. Frames keep what the mapping lines
  give.
- Events that arrived before their mapping.

## 3. Protocol facts

From sentry-cli 3.8.2 (Rust) and `@sentry/cli` 4.0.1 (JavaScript, getsentry/toolkit), and rust-proguard.

- Both CLIs upload a mapping through the chunk upload that source maps use, then call
  `POST /api/0/projects/{org}/{project}/files/difs/assemble/` with
  `{<sha1 of the file>: {"name": "/proguard/<uuid>.txt", "chunks": [<sha1>...]}}`. `debug_id` is left out.
- The answer is `{<sha1>: {state, missingChunks, detail?, dif?}}`. sentry-cli calls assemble, uploads the chunks named
  in `missingChunks` of `not_found` answers, and calls assemble once more. It does not wait for `created` or
  `assembling`. `ok` without `dif` prints `UPLOADED <uuid>`. `error` prints `detail`, and the command exits with 1.
- The UUID is UUIDv5 over the whole file, in the namespace UUIDv5("guardsquare.com") of the DNS namespace. `--uuid`
  forces another UUID, which the Gradle plugin may do. The name always carries the UUID.
- sentry-cli 3.x reads no `accept` list from the chunk options. sentry-cli 2.x needs `proguard` in it to upload in
  chunks. Without it, 2.x uses the legacy `files/dsyms/` route, which Owlee does not have.
- The Sentry Android SDK sends `debug_meta.images[] = {"type": "proguard", "uuid": "<uuid>"}`. Java frames are caller
  first, with `module` (the class), `function`, `filename` (R8 writes `SourceFile`), and `lineno`. The exception has
  `type` (the simple class name) and `module` (the package).
- posthog-android sends `map_id` on each frame: its `releaseIdentifier`, which its Gradle plugin sets to its own UUID.
  `posthog-cli` uploads with that id through PostHog's symbol set API (§D9).

## 4. Upload

| Route | Answer |
|---|---|
| `POST /api/0/projects/{org}/{project}/files/difs/assemble/` | One assemble answer per checksum. |

- Auth is the source map upload's: a Bearer token with `sourcemaps:write` of a workspace owner or admin.
- `{project}` is an app slug or id of the token's workspace, within the token's limit. Else `404`.
- A body with more than 32 files is `400`. A checksum or chunk that is not a SHA-1 is `400`.
- A name that does not end in `.txt` is `error` before its chunks are sent: "Owlee stores only ProGuard mappings as
  debug files."
- Then, per file: a known mapping links to the app, missing chunks give `not_found`, the joined chunks must match the
  checksum, and the text must parse (§5). The UUID is the one in the name, else computed from the content.
- Assembly holds the source map assembly lock, so one upload at a time holds a whole file in memory.
- The chunk options list `proguard` in `accept`.

## 5. Mapping format

`internal/errortrack/proguard` reads the text format:

- Class line: `original.Class -> obfuscated:`.
- Member line, indented:
  `[start:end:]type [original.Class.]method(args)[:originalStart[:originalEnd]] -> obfuscated`. A line without `(`
  is a field and is skipped.
- `#` lines are comments. R8's `# {"id":"sourceFile","fileName":"Main.kt"}` after a class line names its file.
- A file with a line over 64 KiB, or with no class line, is refused.

`Parse` indexes the class lines once: obfuscated name to original name and the byte range of the member lines. A
lookup parses the member lines of one class. A lookup `(class, method, line)`:

1. The members of that obfuscated name whose range holds the line, in file order. Several are an inline chain,
   innermost first. The line of each is `originalStart + line - start`, or `originalStart` when the original range is
   one line or missing.
2. Else the first member with no range.
3. With no line: the outermost member of the first range group, as retrace does.
4. Else the original class with the method name unchanged.

The file is the class's `sourceFile`, else `<Outer>.java`, `<Name>.kt` for a `NameKt` class, or the extension of the
outer class's file, as rust-proguard makes it.

## 6. Storage

One migration adds `kind` (`sourcemap` or `proguard`) to `sourcemap_bundles`. A mapping is a bundle of kind
`proguard` with one `sourcemap_files` row: `debug_id` is the UUID, `map_gz` the gzip text, `url`
`proguard/<uuid>.txt`. The bundle checksum is SHA-1(`<file sha1>/<uuid>`), so one file uploaded under two UUIDs is
two mappings (D3).

- The object storage mover, retention (`OWLEE_SOURCEMAP_RETENTION_DAYS`), the list, and the delete work on these
  rows unchanged.
- One file is at most `OWLEE_SOURCEMAP_MAX_BUNDLE_BYTES` (100 MiB) before compression.
- One app keeps at most `OWLEE_PROGUARD_MAX_APP_BYTES` (1 GiB) of compressed mappings. An upload past it is `error`.
- The source map lookup reads only rows of `sourcemap` bundles, and the mapping lookup only rows of `proguard`
  bundles.

## 7. Resolution at ingest

`resolveProguard` runs in `acceptEvent` after `resolveSourcemaps`, so after the inbound filters and before the quotas,
and normalizes the event again when it changed anything.

- It reads at most 5 distinct UUIDs from `debug_meta.images` of type `proguard` (`uuid`, else `debug_id`). An event
  with none costs nothing.
- Only the event's app's mappings are read.
- The exception's `module` + `type` is renamed when a mapping names the class.
- Each frame of `exception.values[].stacktrace` and `threads.values[].stacktrace` with `module` and `function` and no
  `platform` other than `java` is looked up. Its original frames replace it, caller first: `module`, `function`,
  `lineno` (removed when unknown), and `filename` and `abs_path` set to the file. `data` gets `proguard` (the UUID)
  and `orig_module`, `orig_function`, `orig_lineno`, `orig_filename`. A frame of a class the mapping does not name
  stays as it is.
- An image whose mapping the app does not have adds `{"type": "proguard_missing_mapping", "mapping_uuid"}` to
  `errors`, Sentry's name for it.
- Parsed mappings are kept in an LRU per (app, UUID), bounded by `OWLEE_SOURCEMAP_CACHE_MB` on its own, with the
  text as most of the weight. A missing mapping is not cached. `last_used_at` moves at most once a day.

The event API's frame `minified` gets `kind` (`sourcemap` or `proguard`); for ProGuard, `url` is the obfuscated class.
`processingErrors` gets `proguard_missing_mapping` with an empty `url` and the UUID as `debugId`. The bundle list gets
`kind` and `debugId`. OpenAPI is 1.5.0. The issue page marks resolved frames "ProGuard" and the app page shows a Type
column.

## 8. PostHog

posthog-android frames carry `map_id`. When it is a UUID, the mapping becomes a ProGuard image of the event. A mapping
uploaded with `sentry-cli proguard upload --uuid <map id>` then resolves those frames. A `map_id` that is not a UUID is
ignored.

## 9. Security

- Upload auth, chunk scoping per workspace, and the app check are those of source maps.
- The UUID in a name or an image must parse as a UUID. No file path or object key is built from client text: the
  object key is `sourcemaps/<bundle id>/<uuid>/map`.
- The lookup is keyed by the event's own app, so an event cannot use another app's mapping.
- Sizes are bounded: 32 files per call, the chunk count and joined size of a file, 64 KiB per line, 5 mappings per
  event, the per-app cap, and the LRU.

## 10. Tests

- `internal/errortrack/proguard`: the UUID matches sentry-cli, lines and ranges, an inline chain with another class's
  file, overloads by line, a member without line info, a frame without a line, inner and Kotlin file names, refusals.
- `internal/errortrack`: frame rewrite and expansion, two builds give one fingerprint, an unknown UUID adds the note
  and leaves frames, frames of other classes and platforms stay, at most 5 images, the UUID from the upload name,
  posthog `map_id`.
- `conformance/sourcemaps/proguard_test.go`: upload as sentry-cli does, resolve, group two builds, unknown UUID,
  another app, list and delete, refusals, the per-app cap.
- Checked by hand with sentry-cli 3.8.2 and `@sentry/cli` 4.0.1 against a built server: `proguard upload`,
  `upload-proguard` again (nothing to upload), `upload-proguard --uuid`, and `debug-files upload` of an ELF file,
  which prints the refusal and exits with 1.

## Decisions

| # | Decision | Date |
|---|---|---|
| D1 | Store a mapping in the source map tables with a `kind` column, instead of new tables. Storage in the bucket, retention, the list, and the delete then need no new code, and the list shows both. | 2026-12-05 |
| D2 | Take the UUID from the upload name, and compute it from the content only when the name has none. The Gradle plugin and `--uuid` force a UUID that the content does not give, and the SDK sends that one. | 2026-12-05 |
| D3 | The bundle checksum of a mapping includes its UUID. The same file under a forced UUID must be found by that UUID too. | 2026-12-05 |
| D4 | Refuse other debug files by name (`.txt`) before their chunks are sent, with `error` and a detail. sentry-cli prints the detail and exits with 1, so a build does not upload dSYMs for nothing. | 2026-12-05 |
| D5 | Parse member lines per lookup and keep only the text and a class index in memory. A 50 MB mapping is then about 50 MB in the cache, and an event costs the parse of a few class sections. | 2026-12-05 |
| D6 | A per-app cap on compressed mappings (`OWLEE_PROGUARD_MAX_APP_BYTES`, 1 GiB) that refuses new uploads, instead of evicting old ones. Retention frees space after 90 days, and the app page deletes mappings. | 2026-12-05 |
| D7 | Follow rust-proguard for lines, inline chains, and file names, so frames read as in Sentry and retrace. Outlines, `rewriteFrame` rules, and synthesized frames are left out: they change which frames show, not their names, so grouping holds. | 2026-12-05 |
| D8 | Mark resolved frames through `data` as source maps do, and report a missing mapping as Sentry's `proguard_missing_mapping` in `errors`, so the issue page shows both with the existing parts. | 2026-12-05 |
| D9 | No `posthog-cli proguard upload`. It needs PostHog's release API and its symbol set API (bulk start, presigned uploads, bulk finish), more than a small route. A posthog-android `map_id` that is a UUID is read as a mapping UUID instead. | 2026-12-05 |
