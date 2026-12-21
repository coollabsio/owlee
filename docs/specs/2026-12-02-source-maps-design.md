# Source maps design

> Note (2026-12-04): Owlee is now a Go server. The Rust code that this spec names (`crates/`, `apps/server`, sqlx, axum) is removed. Read the spec as a record of the decisions. The Go packages are in `internal/`.

Status: draft, 2026-12-02. Not built. The open questions were checked with real tools on 2026-12-02. §15 has the results.

## 1. Goal

Most Owlee error apps are web apps. Their JavaScript is bundled and minified, so a stack trace shows frames such as
`t.a at assets/index-4f2a.js:1:48213`. Two problems follow:

| # | Problem | Effect |
|---|---|---|
| P1 | Frames are not readable. | A developer cannot see the original file, line, function, or source lines. |
| P2 | Grouping uses minified names. | The fingerprint hashes `function@basename` of in-app frames (`crates/errors/src/event.rs`). Minified names and hashed file names change with each build, so each deploy opens new issues for the same bug. |

This design lets a build upload its source maps to Owlee with the Sentry tools it already uses. Owlee then resolves
JavaScript frames at ingest, before grouping.

The rules that Owlee has now stay the same:

- One Rust binary. No new service, queue, object store, or database engine. No Symbolicator.
- SQLite is the default. Postgres uses the same schema and the same SQL.
- Every row belongs to an error app, and an app belongs to a workspace. A user from another workspace gets 404.

## 2. Scope

### In scope

- S0. Sentry upload protocol: `sentry-cli sourcemaps upload` (3.x) and the Sentry bundler plugins upload to Owlee
  with no changes to the tools.
- S1. Storage, per-app list and delete, retention.
- S2. Resolution of JavaScript frames at ingest by debug ID, before the fingerprint.
- S3. Issue page: resolved frames and processing errors. Setup guide steps for JavaScript apps.

### Not in scope

- Legacy release files (`sentry-cli releases files ... upload-sourcemaps`). sentry-cli 3.0 removed them (D1).
- Lookup by release, dist, and URL for files with no debug ID (D5).
- Reprocessing of events that arrived before their source map (D9).
- The Sentry releases API (`/api/0/organizations/{org}/releases/`). The guide turns release creation off (§9).
- Native, JVM, ProGuard, and other debug files.
- Original source files of type `source`. Context lines come only from `sourcesContent` in the map.
- MCP tools and CLI commands for source maps.

## 3. Protocol facts

Facts from sentry-cli 3.8.2 (2026-10-22), Sentry server, Symbolicator, and sentry-javascript. Owlee depends on each
of them.

- sentry-cli 3.x uploads only artifact bundles. It authenticates with `Authorization: Bearer <token>`. API keys are
  gone. ([sentry-cli changelog](https://github.com/getsentry/sentry-cli/blob/master/CHANGELOG.md))
- The API base is `{SENTRY_URL}/api/0/`. Every path ends in `/`.
- `sourcemaps upload` makes no org, project, or release lookup. It calls only the chunk-upload and assemble routes.
  ([`src/utils/file_upload.rs`](https://github.com/getsentry/sentry-cli/blob/master/src/utils/file_upload.rs))
- The bundler plugins (`@sentry/vite-plugin`, webpack plugin) now upload through the npm `sentry` package
  ([getsentry/toolkit](https://github.com/getsentry/toolkit)). It first calls `GET /api/0/organizations/{org}/` for
  `links.regionUrl`, and falls back to the base URL when that call fails. It requires a `compression` list in the
  chunk options. It uses zstd only when the server lists it.
- Chunk options (`GET .../chunk-upload/`): `url`, `chunkSize`, `chunksPerRequest`, `maxRequestSize`, `concurrency`,
  and `hashAlgorithm` are required. `maxFileSize`, `maxWait`, `compression`, and `accept` are optional. sentry-cli
  2.x needs `chunkSize` to be a power of two. ([Sentry `chunk.py`](https://github.com/getsentry/sentry/blob/master/src/sentry/api/endpoints/chunk.py))
- Chunk POST: multipart. The field name is `file`, or `file_gzip` for a gzip part. **The part file name is the SHA-1
  of the chunk.** Sentry answers `200` with an empty body.
- Assemble (`POST .../artifactbundle/assemble/`): body `{checksum, chunks, projects, version?, dist?}`. `projects`
  holds the `-p` values and is never empty. Answer `{state, missingChunks, detail?}`. States: `not_found`,
  `created`, `assembling`, `ok`, `error`. With no `--wait`, sentry-cli calls assemble one more time after the chunk
  upload and exits. `error` and `not_found` are fatal and print `detail`.
- Bundle: a ZIP with `manifest.json`: `{org, project?, release?, dist?, files: {<zip path>: {url, type, headers}}}`.
  `type` is `minified_source`, `source_map`, `source`, or `indexed_ram_bundle`. The debug ID is the `debug-id`
  header of each file. The `Sourcemap` header names the map of a minified file.
  ([`src/utils/source_bundle.rs`](https://github.com/getsentry/sentry-cli/blob/master/src/utils/source_bundle.rs))
- `sourcemaps inject` adds a runtime snippet that fills `window._sentryDebugIds`, adds `//# debugId=<uuid>` to the
  JS, and adds `"debugId"` to the map. ([ECMA-426 debug ID proposal](https://github.com/tc39/ecma426/blob/main/proposals/debug-id.md))
- The browser SDK sends `debug_meta.images[] = {type: "sourcemap", code_file, debug_id}`. A frame matches an image
  when `frame.abs_path == code_file`, after an `async ` prefix is removed. `@sentry/browser` 11.22 sends frames with
  `filename` and no `abs_path`, and sets `code_file` from `filename` (§16 B11).
  ([sentry-javascript `prepareEvent.ts`](https://github.com/getsentry/sentry-javascript/blob/develop/packages/core/src/utils/prepareEvent.ts),
  [symbolicator-js `lookup.rs`](https://github.com/getsentry/symbolicator/tree/master/crates/symbolicator-js))
- Event `lineno` and `colno` are 1-based. Source map positions are 0-based.
- Facts seen in the checks of §15 with `@sentry/vite-plugin` 11.22.0 (npm `sentry` 0.50.0) and sentry-cli 3.8.2:
  - sentry-cli writes zip paths with a `files/` prefix (`files/_/_/assets/x.js`). The plugin writes no prefix and
    uses file names of the form `~/<debug id>-0.js` instead of the real path. Only the manifest keys are reliable.
  - The map header is `sourcemap` from sentry-cli and `Sourcemap` from the plugin. Header names are not case
    sensitive.
  - With no release name, the plugin sends `"version": "undefined"` in assemble and `"release": "undefined"` in
    the manifest.
  - When zstd is listed, the plugin sends `Content-Encoding: zstd` on the whole chunk request, with field `file`.
  - When assemble keeps answering `not_found`, the plugin polls with no limit. 293 calls were seen before it was
    stopped, and the build hung.
  - On `error`, sentry-cli prints `detail` and exits with 1. The plugin logs "Artifact bundle assembly failed" and
    the build passes.

## 4. Upload API (S0)

Routes under the existing `/api` nest. They accept API tokens only. A cookie session gets `401`. This removes CSRF
from these routes (D3).

| Route | Answer |
|---|---|
| `GET /api/0/organizations/{org}/` | `{id, slug, name, links: {organizationUrl, regionUrl}}`. Both URLs are `OWLEE_PUBLIC_ORIGIN`. |
| `GET /api/0/organizations/{org}/chunk-upload/` | Chunk options, below. |
| `POST /api/0/organizations/{org}/chunk-upload/` | Stores chunks. `200`, empty body. |
| `POST /api/0/organizations/{org}/artifactbundle/assemble/` | Assembles a bundle. Assemble answer. |

- `{org}` is any string. The token already names its workspace (D2). The guide uses `owlee`.
- The token needs the new scope `sourcemaps:write` on every route (D4). The token form gets a "Source maps" row
  with only Write.
- An error answer is `{"detail": "..."}`, because sentry-cli prints `detail`.

Chunk options:

```json
{
  "url": "<OWLEE_PUBLIC_ORIGIN>/api/0/organizations/<org>/chunk-upload/",
  "chunkSize": 8388608,
  "chunksPerRequest": 2,
  "maxRequestSize": 16777216,
  "maxFileSize": 104857600,
  "maxWait": 60,
  "concurrency": 4,
  "hashAlgorithm": "sha1",
  "compression": ["gzip"],
  "accept": ["release_files", "artifact_bundles", "artifact_bundles_v2", "proguard"]
}
```

- Peak memory for uploads is about `concurrency * maxRequestSize`, 64 MiB.
- `compression` lists gzip only. `flate2` is already a dependency. zstd is not listed, so no tool sends it.

### Chunk POST

- The route has its own body limit of `maxRequestSize` plus 64 KiB for multipart overhead. The global 512 KiB limit
  does not apply. The 60 s request timeout stays.
- Each part: field `file` or `file_gzip`. Other fields are ignored. The part file name is the expected SHA-1. Owlee
  inflates a `file_gzip` part with a cap of `chunkSize`, computes the SHA-1 of the bytes, and refuses the request
  with `400` when it differs.
- Chunks are stored per workspace (D6). The same chunk again is a no-op.

### Assemble

1. Check the body: `checksum` is 40 hex characters, `chunks` is a list of them, `projects` is not empty. Else `400`.
2. Resolve each `projects` entry to an error app of the token's workspace, by app slug or by app id. The token's
   resource limit applies. An unknown or hidden app is `404`, so sentry-cli stops.
3. If a bundle with this `checksum` exists in the workspace, link it to the apps from step 2 and answer `ok` (D8).
4. If `chunks` is empty, or a chunk is not stored for this workspace, answer `not_found` with `missingChunks`.
5. Else join the chunks in order, check that the SHA-1 of the result equals `checksum`, and build the bundle (§5)
   in `spawn_blocking`. On success answer `ok` and delete the chunks. On failure answer `error` with a `detail`
   that names the file and the reason.

Assembly runs in the request (D7). There is no `created` or `assembling` state.

## 5. Bundle processing

Limits, each a refusal with state `error`:

| Limit | Value |
|---|---|
| Bundle size (`maxFileSize`) | 100 MiB, `OWLEE_SOURCEMAP_MAX_BUNDLE_BYTES` |
| Files in the ZIP | 10 000 |
| Sum of uncompressed file sizes | 4 times the bundle size, checked while reading, not from the ZIP header |
| One map or minified file | 50 MiB uncompressed |

Processing:

1. Read `manifest.json`. Zip paths are names only. Nothing is written to disk, so a path such as `../x` has no
   effect.
2. Pair the files by debug ID. A `source_map` file gives the map. A `minified_source` file with the same
   `debug-id` header gives the minified source and its `url`.
3. Build a `SourceMapCache` with `symbolic-sourcemapcache` (MIT) from the minified source and the map, to prove that
   the map is valid (D10). With no minified source, build it with an empty source. Scopes are then unknown, and
   function names come only from the map tokens.
4. A map that does not parse fails the bundle. A file with no debug ID is skipped and counted.
5. Store one `sourcemap_files` row per debug ID (§6) with the map and the minified source, each gzip compressed.
   Throw the built cache away. The same debug ID again in the same app replaces the row.

The cache is built again at lookup time (D11).

## 6. Storage (S1)

One migration, `just new-migration source_maps`. One SQL file for SQLite and Postgres.

```sql
CREATE TABLE sourcemap_chunks (
  workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
  sha1 TEXT NOT NULL,
  data BYTEA NOT NULL,
  created_at BIGINT NOT NULL,
  PRIMARY KEY (workspace_id, sha1)
);

CREATE TABLE sourcemap_bundles (
  id TEXT PRIMARY KEY,
  workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
  checksum TEXT NOT NULL,
  release TEXT,
  dist TEXT,
  file_count BIGINT NOT NULL,
  skipped_count BIGINT NOT NULL,
  created_at BIGINT NOT NULL,
  UNIQUE (workspace_id, checksum)
);

CREATE TABLE sourcemap_bundle_apps (
  bundle_id TEXT NOT NULL REFERENCES sourcemap_bundles(id) ON DELETE CASCADE,
  app_id TEXT NOT NULL REFERENCES error_apps(id) ON DELETE CASCADE,
  PRIMARY KEY (bundle_id, app_id)
);

CREATE TABLE sourcemap_files (
  app_id TEXT NOT NULL REFERENCES error_apps(id) ON DELETE CASCADE,
  debug_id TEXT NOT NULL,
  bundle_id TEXT NOT NULL REFERENCES sourcemap_bundles(id) ON DELETE CASCADE,
  url TEXT NOT NULL,
  map_gz BYTEA NOT NULL,
  minified_gz BYTEA,
  size BIGINT NOT NULL,
  last_used_at BIGINT NOT NULL,
  PRIMARY KEY (app_id, debug_id)
);
```

- `debug_id` is the lowercase hyphenated UUID. Input in other forms is normalized at upload and at lookup.
- A bundle linked to two apps writes `sourcemap_files` rows for each app. Two projects in one upload are rare, and a
  plain key `(app_id, debug_id)` keeps the lookup to one row.
- `size` is the sum of the two compressed blobs.
- `release` is NULL when `version` is missing or is the string `"undefined"` (D15).

### Retention

New step in `retention::prune_expired`, in 500-row batches:

- Chunks older than 24 hours.
- `sourcemap_files` rows with `last_used_at` older than `OWLEE_SOURCEMAP_RETENTION_DAYS` (default 90).
  `last_used_at` starts at upload time. A lookup updates it at most once a day for each row.
- Bundles with no `sourcemap_files` rows left.

## 7. Resolution at ingest (S2)

### Place in the pipeline

Today: `normalize_event` (fingerprint) → `accept_event` (filters, quotas) → `store::ingest_event`. New:

1. `normalize_event`, then `accept_event`, as now. Inbound filters work on minified frames, which is enough for
   them. Dropped events cost no resolution work.
2. `resolve_js_frames(&mut raw, app_id)` changes the raw event JSON in place.
3. If it changed a frame, `normalize_event` runs again on the changed raw event, so the fingerprint uses the
   original frames (D12).
4. `store::ingest_event` stores the changed raw event. The read path normalizes the stored raw event, so the UI shows
   resolved frames with no change to `http.rs`.

Both `/envelope` and `/store` call the same function.

### Frames

The function reads `debug_meta.images` with `type == "sourcemap"`, a `debug_id`, and a `code_file`. It walks
`exception.values[].stacktrace.frames` and `threads.values[].stacktrace.frames`. A frame is skipped when it has no
`abs_path` or no `lineno`, when its path is `native` or `[native code]`, or when no image has
`code_file == abs_path` (after `async ` is removed).

For a matched frame:

| Field | New value |
|---|---|
| position | Lookup at `(lineno - 1, colno.saturating_sub(1))`. Written back as `line + 1` and `column + 1`. |
| `filename` | The original source file name. `webpack://<ns>/./src/x.ts` becomes `./src/x.ts`. |
| `abs_path` | The original source path joined to the minified file URL. |
| `function` | The scope name from the cache. An anonymous scope gives `<anonymous>`. An unknown scope keeps the minified name. |
| `pre_context`, `context_line`, `post_context` | 5 lines each from `sourcesContent`, each line cut to 150 characters. Cleared when the map has no content. |
| `in_app` | `false` when the path has `/node_modules/` or a webpack path starts with `~/`. Else the SDK value. |
| `data` | `{"sourcemap": <minified file url>, "resolved_with": "debug_id", "orig_lineno", "orig_colno", "orig_function", "orig_abs_path"}` |

The `data` fields keep the minified location, so the issue page can show it.

### Processing errors

Each problem adds one entry to the event's top-level `errors` list, the Sentry field for processing errors:

| `type` | When |
|---|---|
| `js_no_source` | A frame matches an image, and no file with that debug ID exists for the app. |
| `js_invalid_source` | The lookup found no token at the position. |
| `js_too_many_sources` | The event names more than 10 debug IDs (D13). |

An entry has `type`, `url`, and `debug_id`. At most one entry per debug ID and type.

### Cost bounds

- At most 10 distinct debug IDs per event. Frames of other images stay minified.
- Built caches are kept in an in-process LRU keyed by `(app_id, debug_id)`, bounded by the cache byte size,
  `OWLEE_SOURCEMAP_CACHE_MB` (default 128). A miss reads one row, inflates it, and builds the cache. For a 3.3 MB map
  the build took 66 ms (§15). A hit costs only the lookup.
- Two misses for the same key at the same time build the cache once.
- Resolution runs in `spawn_blocking`.

## 8. Web (S3)

- **Issue page** (`components/event-view.tsx`): no change to the frame layout. A resolved frame shows a small "Source
  map" mark. Its tooltip has the minified location from `data`. A notice above the stack trace lists the `errors`
  entries, for example "No source map for `assets/index-4f2a.js` (debug ID ...)". The notice links to the app's
  source map card.
- **App page** (`pages/error-apps.tsx`): new card "Source maps". It shows a table of bundles linked to the app:
  upload time, release, file count, skipped count, and size. Each row has a Delete button. Deleting a bundle deletes
  its `sourcemap_files` rows for this app, and the bundle too when no other app uses it. The card shows an empty
  state with a link to the setup step.
- **Setup guide** (`lib/platform-guides.ts`): the `javascript` and `node` guides get an optional `sourceMaps` step
  with two tabs, Vite plugin and sentry-cli. §9 has the content.
- **API routes** (session or token with `errors:read` / `errors:delete`):
  - `GET /api/error-apps/{id}/sourcemaps`
  - `DELETE /api/error-apps/{id}/sourcemaps/{bundle_id}`

## 9. Setup guide content

Vite:

```js
sentryVitePlugin({
  url: "<OWLEE_PUBLIC_ORIGIN>",
  org: "owlee",
  project: "<app slug>",
  authToken: process.env.OWLEE_SOURCEMAPS_TOKEN,
  release: { create: false, finalize: false },
  telemetry: false,
});
```

Set `build.sourcemap` to `"hidden"`, so the browser does not load the maps. `telemetry: false` stops the plugin from
sending build data to Sentry.

sentry-cli:

```sh
export SENTRY_URL=<OWLEE_PUBLIC_ORIGIN> SENTRY_AUTH_TOKEN=<token>
sentry-cli sourcemaps inject ./dist
sentry-cli sourcemaps upload --org owlee --project <app slug> ./dist
```

The guide links to the token page with the `sourcemaps:write` scope selected. Then it tells the user to delete
`.map` files from the deploy output.

## 10. Security

- Upload routes accept only Bearer API tokens with `sourcemaps:write`. Cookies get `401`, so there is no CSRF.
- Chunks are keyed by workspace. A token of workspace A cannot assemble a chunk of workspace B, even when it knows
  the SHA-1.
- `projects` entries go through `Visible::resolve`. A token limited to app X cannot upload to app Y.
- ZIP limits in §5 stop ZIP bombs. Sizes are counted while bytes are read. Nothing is written to the file system.
- Map parsing runs in `spawn_blocking` with the size limits in §5.
- Source code in maps is sensitive. Owlee returns it only as context lines inside events, which only workspace
  members and tokens with `errors:read` can read. No route returns a raw map or source file.
- A sender with the public DSN can name any debug ID. The lookup uses only the event's own app, so it cannot read
  maps of other apps. It can put context lines of that app's sources into an event. Only members of that workspace
  see them.
- The 10-debug-ID cap and the LRU bound the CPU and memory that one event can cost.

## 11. Build order

1. S0 upload: scope, routes, chunk store, assemble, bundle processing. Test with real sentry-cli 3.8.2 and
   `@sentry/vite-plugin` against the dev server.
2. S2 resolution: `resolve_js_frames` in `crates/errors` as a pure function over `(raw event, lookup)`, then the
   pipeline change and the LRU.
3. S1 list, delete, retention.
4. S3 issue page, app card, guide steps.

## 12. Tests

- Chunk POST: a part whose file name differs from its SHA-1 is `400`. A `file_gzip` part that inflates past
  `chunkSize` is `400`. The same chunk twice gives one row.
- Assemble: missing chunks give `not_found` with exactly the missing SHA-1s. All chunks present give `ok`. The same
  checksum again gives `ok` with no second bundle. A joined checksum mismatch gives `error`. A chunk of another
  workspace counts as missing.
- Authorization: a cookie session gets `401`. A token without `sourcemaps:write` gets `403`. A token limited to app
  X with `-p <app Y>` gets `404`.
- Release: assemble with `version` `"undefined"` stores a bundle with no release.
- Bundle limits: 10 001 files, and a file that inflates past 50 MiB, each give `error`.
- Resolution, with a fixture built by Vite from a small TypeScript file:
  - A thrown error at a known line resolves to the original file, line, column, and function name.
  - `colno` 1 and `lineno` 1 map to the first token, so the 1-based to 0-based change has no off-by-one error.
  - Two builds of the same source with different minified names give the same fingerprint.
  - A frame with no matching image stays unchanged. An unknown debug ID adds one `js_no_source` entry.
  - A `node_modules` source sets `in_app` to `false`.
  - 11 debug IDs: 10 resolve, and one `js_too_many_sources` entry.
- Retention: a file unused for 91 days is deleted, and then its empty bundle. A file used yesterday stays.
- End to end (dev environment): `sentry-cli sourcemaps upload` and `vite build` with the plugin both succeed, and a
  browser error from the built app shows resolved frames.

## 13. Open questions

- Should events that came before their maps be resolved on read, without regrouping? It costs a lookup per page
  view (D9).
- What does the plugin do when a chunk POST gets `400`? Owlee lists only gzip, so a correct client never gets it.
  Check in the end-to-end test of §11 step 1.

## 14. Decisions

| # | Decision | Date |
|---|---|---|
| D1 | Upload only through artifact bundles and the chunk protocol. sentry-cli 3.0 removed legacy release files, and the bundler plugins use artifact bundles too. One protocol keeps one code path. | 2026-12-02 |
| D2 | `{org}` in the URL is ignored. Workspaces have no slug, and the token already names one workspace. Adding workspace slugs only for this route was rejected. The guide uses `owlee`. | 2026-12-02 |
| D3 | The `/api/0/` routes accept API tokens only. sentry-cli and the plugins always send a Bearer token, and with no cookie path the routes need no CSRF check. | 2026-12-02 |
| D4 | New scope `sourcemaps:write` instead of `errors:write`. A CI token is stored in many build systems. With `errors:write` a leaked token could also change issue status. The chunk options GET also needs write, because only an uploader calls it. | 2026-12-02 |
| D5 | Lookup by debug ID only, with no release, dist, and URL fallback. `sourcemaps inject` and every bundler plugin add debug IDs. The fallback needs URL rules (`~/`, query strip, `Sourcemap` header) and release matching. It can be added later if a user needs it. | 2026-12-02 |
| D6 | Chunks are scoped to the workspace, not global as in Sentry. A global store lets a token of one workspace assemble a chunk of another workspace if it knows the SHA-1. | 2026-12-02 |
| D7 | Assembly runs in the assemble request and answers `ok` or `error`. sentry-cli without `--wait` calls assemble only once after the upload, so a background job would hide failures from the build log. The 100 MiB bundle cap keeps the work inside the 60 s request timeout. | 2026-12-02 |
| D8 | An assemble call with a known checksum links the bundle to the new apps and answers `ok`. Retries and repeated CI runs converge to the same rows. | 2026-12-02 |
| D9 | Resolution happens at ingest, not at read. Grouping must use the original frames (P2), and the fingerprint is computed at ingest. Events that arrive before their maps stay minified. The bundler plugins upload during the build, before the deploy. | 2026-12-02 |
| D10 | `symbolic-sourcemapcache` (MIT) instead of only the `sourcemap` crate. It gives scope-based original function names, the method that Symbolicator uses, and a compact format that is read with no parse step on each event. | 2026-12-02 |
| D11 | Store the map and the minified source gzip compressed, and build the cache on a lookup miss. The first draft stored only the cache. The check in §15 showed that the cache is about 2 times the map (8.8 MB against 4.3 MB, 1.8 MB against 1.0 MB with gzip). Raw files also do not depend on the cache format, so a crate update needs no new upload. The cost is one build per LRU miss, 66 ms for a 3.3 MB map. | 2026-12-02 |
| D12 | Resolve after `accept_event` and normalize again, instead of resolving before the first normalize. Events dropped by filters and quotas then cost no resolution work. A second normalize is cheap compared with the lookup. | 2026-12-02 |
| D13 | At most 10 debug IDs are resolved per event. A sender with the public DSN controls `debug_meta`. A normal page loads a few bundles, so 10 is a cap that real events do not reach. | 2026-12-02 |
| D14 | No stub for the Sentry releases route. The guide sets `release: { create: false, finalize: false }`. With a release name and the default settings, the plugin calls `POST .../releases/`, logs "Failed to create release: 404", and the build still passes (§15). The releases design (#2) can add the route later. | 2026-12-02 |
| D15 | The assemble `version` `"undefined"` is stored as no release. The plugin sends that string when no release name is set (§15). | 2026-12-02 |
| D16 | Never list zstd in `compression`. With zstd listed, the plugin compresses the whole request, and if Owlee cannot read the chunks, assemble answers `not_found` again and the plugin polls with no limit (§15). | 2026-12-02 |

## 15. Check results

Checked on 2026-12-02 with a mock server that logs each request and implements §4. Tools: sentry-cli 3.8.2,
`@sentry/vite-plugin` 11.22.0 with npm `sentry` 0.50.0, Vite 8.4.1, `symbolic-sourcemapcache` 13.9.0.

| # | Check | Result |
|---|---|---|
| C1 | sentry-cli `sourcemaps inject` and `upload`, no `--wait` | Calls: chunk options GET, assemble (`not_found`), one chunk POST, assemble (`ok`). No org call. The part is `file_gzip`, and its file name is the SHA-1. Exit 0. |
| C2 | Vite plugin, `release.create: false` | Calls the org GET first, then the same 4 calls as C1. No releases call. The build passes. |
| C3 | Vite plugin, release name `1.0.0`, default release settings | `POST .../releases/` with `{version, projects}` gets `404`. The plugin logs an error, still uploads, and the build passes (D14). |
| C4 | Vite plugin, org GET answers `404`, `compression: []` | The plugin falls back to the base URL and calls the org GET 4 times. The part is `file`, not compressed. Upload passes. The org stub in §4 stays, so the build log has no failed calls. |
| C5 | Vite plugin, `compression: ["gzip", "zstd"]` | The chunk request has `Content-Encoding: zstd`, field `file`. The mock could not read it, answered `not_found`, and the plugin polled with no limit (D16). |
| C6 | Assemble answers `error` with a `detail` | sentry-cli prints the `detail` and exits with 1. The plugin logs "Artifact bundle assembly failed" with no detail, and the build passes. |
| C7 | `SourceMapCacheWriter` with an empty minified source | Works. The scope becomes unknown, so the original function name is lost. File, line, column, and context lines stay correct. |
| C8 | Lookup in the test app (`parseOrderTotal` in `src/main.ts`) | `JSON.parse` at minified 4:90259 resolves to `src/main.ts` 6:17, scope `parseOrderTotal`, with the right source line. The call site resolves to line 11, token name `parseOrderTotal`. |
| C9 | Sizes for the Owlee web build (3 bundles, Vite 7) | Minified 1.07 MB. Maps 4.34 MB (1.04 MB gzip). Caches 8.76 MB (1.85 MB gzip). Cache build time 89 ms in total, 66 ms for the 3.3 MB map (D11). |

## 16. Build notes

Places where the S0, S1, and S2 builds differ from the text above.

| # | Where | What the build does |
|---|---|---|
| B1 | §5 limits | The sum of uncompressed file sizes may be 10 times the bundle size, not 4. The real sentry-cli bundle of §15 is 286 502 bytes and inflates to 1 258 580 bytes (4.39 times), so 4 times refused it. |
| B2 | §5 step 3, D10 | S0 first checked each map with the `sourcemap` crate, because `symbolic-sourcemapcache` 13.9 brings in `smartstring` (MPL-2.0+) and the build dependency `ar_archive_writer` (Apache-2.0 WITH LLVM-exception). S2 uses `symbolic-sourcemapcache` 13.9, and the upload check builds the same cache as the lookup (`build_cache`). `deny.toml` has a license exception for each of the two crates, not a general allow, and `NOTICE` names `smartstring`. The release binary grows by 3.1 MB (9.7%), from 32.3 MB to 35.4 MB. |
| B3 | §5 step 5 | The parser gzips each map and minified source right after it checks them. Memory then holds one uncompressed pair at a time, not the whole bundle. |
| B4 | §4, §10 | Upload routes also need the token's user to be an owner or admin of the workspace, like every other write route. A member gets `403` `forbidden`. |
| B5 | §12 | Over HTTP, a file that inflates past 50 MiB is refused by the total limit (B1) first, because its bundle is small. A unit test of the parser covers the 50 MiB limit for one file. |
| B6 | §7 place in the pipeline, D12 | Resolution runs after the inbound filters and before the daily quota and spike protection. The quotas run inside the store transaction, so an event that the quota refuses still costs its resolution. |
| B7 | §7 frames, grouping | A frame that matches an image but has no token at its position stays as the SDK sent it, with its `in_app` value. The fingerprint follows Sentry's grouping rules instead: the file of a frame that points to a URL (`http://`, `https://`, `blob:`) does not count, an unknown function name (`?`, `<anonymous>`, and similar) does not count, and a frame with neither does not count. Bundler runtime frames, such as the Rolldown CommonJS wrapper in the §12 fixture, have both, so two builds still group into one issue. The first S2 build set `in_app` to `false` for these frames; that changed what the issue page shows only to fix grouping. |
| B8 | §7 cost bounds | The cache is `quick_cache` 0.7 (MIT), which evicts by a Clock-PRO variant close to S3-FIFO, not strict LRU. It has one shard, because `quick_cache` splits the capacity between shards and refuses an item larger than one shard's part. A missing file is not cached, so a map uploaded after an event is used by the next event. Reading the rows is async. Building the cache and resolving the frames run in `spawn_blocking`. |
| B9 | §6 retention | Each cached file holds the `last_used_at` that the process last read or wrote. A lookup writes the row only when that value is a day old, and the SQL also checks `last_used_at < now - 1 day`. So ingest writes at most once a day per file and process. |
| B10 | §5 step 5, §8 delete | The cache is not cleared when an upload replaces a debug ID's row. sentry-cli derives the debug ID from the file content, and the plugins make a new one for each build, so a replaced row has the same content. The S1 delete route must remove the deleted files from the cache. |
| B11 | §3, §7 frames | A frame matches an image by `abs_path`, else by `filename`. A real `@sentry/browser` 11.22 event from a Vite build had only `filename` on each frame, and with `abs_path` alone no frame resolved. Found in the dev environment test on 2026-12-02. A regression test covers it. |
| B12 | §6 | S1 adds a second migration, `source_map_indexes`, with indexes on `sourcemap_files (bundle_id)`, `sourcemap_files (last_used_at)`, and `sourcemap_bundle_apps (app_id)`. Retention and the bundle delete look up files by bundle and by last use, and the bundle list looks up links by app. |
| B13 | §8 API routes | The bundle list pages like the replay list: `{items, nextCursor}`, newest first, at most 50 per page. Each item has `id`, `release`, `dist`, `fileCount`, `skippedCount`, `size`, `createdAt`, and `lastUsedAt`. The file count, size, and last use are of the app's own files, and `lastUsedAt` is `null` when the app has none left. The delete answers `204`, and `404` for a bundle that is not linked to the app. It writes no audit event, like the other error app deletes. OpenAPI names the operations `list_sourcemap_bundles` and `delete_sourcemap_bundle`, and MCP has no tool for them. |
| B14 | §8 issue page | The event API exposes the source map fields in its normalized form, so the web does not read `raw`. Each frame has `minified`: `{url, absPath, function, lineno, colno}` from `data`, or `null`. Each event has `processingErrors`: the `errors` entries of the three `js_` types, as `{type, url, debugId}`. The fingerprint does not read them. OpenAPI is 1.2.0. |
| B15 | §8 app page | The "Source maps" card shows for every app, not only `javascript` and `node` apps, because any app can get uploads. Its empty state links to the upload step, which opens the setup guide and switches it to Browser JavaScript when the chosen platform has no upload step. |
| B16 | §9 | The token page reads `?scope=sourcemaps:write` and opens the new token form with that access chosen. The sentry-cli tab installs `@sentry/cli` and runs it with `npx`. The guide tells the user in one sentence to delete the `.map` files from the deploy output. |
