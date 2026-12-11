# Object storage design

Status: draft, 2026-12-03.

## 1. Goal

Replays and source maps are the large data in Owlee. Both are stored as blobs in the database today, so a busy
install fills the disk of the server. An instance root can now add an S3 bucket. Owlee then moves these blobs to the
bucket and keeps only their rows in the database. Orbit has the same feature for attachments; this design follows it
where it fits.

## 2. Scope

### In scope

- One S3-compatible bucket for each install, set by the root user on a new admin page, **Admin > Storage**.
- Blobs that move: replay segments (`replay_segments.data`) and source map files (`sourcemap_files.map_gz` and
  `minified_gz`).
- A switch that moves the stored blobs to the bucket, and back to the database when it is turned off.
- Deletion of objects whose rows are gone.

### Not in scope

- Error events, logs, traces, analytics, and check results. They are many small rows that Owlee filters and
  searches, so they stay in the database.
- Source map upload chunks. They are deleted after one day.
- Presigned downloads and multipart uploads. (`OWLEE_S3_*` was a non-goal until D8.)
- A bucket for each workspace, as Orbit has.

## 3. Where a blob is

Each blob table gets `location TEXT NOT NULL DEFAULT 'db'`. The values are `db` and `s3`. A row in `s3` keeps an
empty blob (`x''`) in each blob column that has an object, and `minified_gz` stays `NULL` when the file has no
minified part. The object key comes from the row, so no key column is needed:

| Rows | Key under the bucket prefix |
|---|---|
| `replay_segments` | `replays/{app_id}/{replay_id}/{segment_id}` |
| `sourcemap_files.map_gz` | `sourcemaps/{bundle_id}/{debug_id}/map` |
| `sourcemap_files.minified_gz` | `sourcemaps/{bundle_id}/{debug_id}/minified`, only when the file has one |

A source map key has the bundle id, not the app id. `link_bundle` copies a bundle's rows to more apps, and the
copies keep the bundle id, so they share the objects.

## 4. Writes and the mover

Ingest and uploads write to the database, as now (D2). A background task, the mover, runs on the scheduler leader:

- With **Store in the bucket** on, it reads up to 50 rows in `db`, puts each blob, then updates the row to `s3` with
  an empty blob. The update matches `location = 'db'` and, for source maps, the same `bundle_id`. When it changes
  no row, the row was deleted or replaced meanwhile, and the mover deletes the object it put, unless another row
  references the key.
- With the switch off and a bucket set, it reads up to 50 rows in `s3`, gets each object, writes the bytes back to
  the row with `location = 'db'`, and deletes the object when no row in `s3` references the key.
- It runs every 15 seconds while there is work, and at once after the settings change. A failure stops the pass,
  and the page shows the error. The next pass tries again.
- Every step can run twice. A crash between the put and the update leaves an object that the next pass puts again
  under the same key.

## 5. Reads

A segment or source map read checks `location`. For `s3` it gets the object with the bucket from the saved
settings. A missing object is 404 for a segment and "no source map" for symbolication. Owlee builds the client again
when the saved settings change, so every server process reads with the same bucket.

## 6. Deleting objects

Rows go by cascade when a replay, an app, a project, or a workspace is deleted, and by retention. These paths never
see the objects, so the database records the keys (D7). Triggers on `replay_segments` and `sourcemap_files` write the
keys of a row in `s3` to `blob_deletions` when the row is deleted, and when a new bundle replaces a source map row
with the same debug ID. Each mover pass first deletes the queued objects that no row in `s3` references, then moves.
Thus the objects of deleted rows go within about 15 seconds.

Once a day the leader also lists the objects under `replays/` and `sourcemaps/` and deletes each one that is older
than one day and that no row in `s3` references (D4). This catches the rest, for example an object that the mover put
just before its row was deleted. Keys of another form are left alone.

## 7. Settings and admin page

`instance_settings` gets `s3_endpoint`, `s3_region`, `s3_bucket`, `s3_prefix`, `s3_access_key_id`,
`s3_secret_access_key` (sealed with `secret_box`, associated data `instance_settings.s3_secret_access_key`),
`s3_path_style`, and `blobs_in_s3`.

| Route (root only) | Use |
|---|---|
| `GET /api/admin/storage` | the bucket without its secret, the switch, the counts in the database and in the bucket, the last mover error |
| `PUT /api/admin/storage/bucket` | saves the bucket after a probe that puts, gets, and deletes `.owlee-probe/<uuid>`. An empty secret keeps the saved one. `409` when the endpoint, bucket, or prefix changes while blobs are in the bucket. `422` with the error on `endpoint` when the probe fails |
| `DELETE /api/admin/storage/bucket` | removes the bucket. `409` while the switch is on or blobs are in the bucket |
| `PUT /api/admin/storage` | `{ blobs_in_s3 }`. `409` without a bucket |

The page has the bucket form (endpoint, region, bucket, prefix, access key ID, secret access key, path-style URLs),
the switch **Store in the bucket**, and a status line: files left to move, done, or the
last error. Each change writes an audit row.

## 8. Backups

`owlee backup` copies the database. Blobs in the bucket are not in it. The README says to back up the bucket too, for
example with versioning or replication, and that a restored database can reference objects that are gone.

## 9. Tests

- The S3 client against a fake S3 server (`tests/it/fake_s3.rs`), and the SigV4 signer against the AWS example.
- The mover: blobs move to the bucket and back, reads work in both places, a failing bucket keeps rows in the
  database, and a replaced source map is not marked as moved.
- Deleting a replay or the last copy of a bundle deletes its objects in the next mover pass, on SQLite and Postgres.
- The sweep deletes objects of deleted rows and keeps referenced ones.
- The routes: root only, the probe, the `409` guards, and that the secret is never returned.

## Decisions

| # | Decision | Date |
|---|---|---|
| D1 | The database is the local tier. Owlee stores no files on disk today, so a disk tier would add a directory, a volume, and a backup path for no gain. "Copy from local to S3" moves blobs from the database to the bucket. | 2026-12-03 |
| D2 | New blobs always go to the database first and the mover takes them to the bucket. Ingest never waits for S3, and an S3 call never runs inside a write transaction, which on SQLite would block every writer. Caps are checked before a blob reaches the bucket, so a public DSN key cannot write past them. The database holds the blobs of about the last minute. | 2026-12-03 |
| D3 | A `location` column with keys that come from the row, not a key column. The key is known from the primary key, so the column would repeat it. | 2026-12-03 |
| D4 | Objects of deleted rows are removed by a daily sweep, not at each delete. Cascades from replay, app, project, and workspace deletes and retention all drop rows without seeing the blobs, and a trigger cannot be written once for SQLite and Postgres. The one-day age keeps objects that the mover put a moment before. | 2026-12-03 |
| D5 | The client is Orbit's hand-written SigV4 client over reqwest, without streaming and without the public-address check. Owlee already has reqwest, so no AWS SDK is needed. Only the root user sets the bucket, and a private endpoint such as MinIO must work. | 2026-12-03 |
| D6 | No environment variables for the bucket in this version. The settings are in the database, as the mail server can be. D8 replaces it. | 2026-12-03 |
| D7 | Triggers queue the keys of deleted `s3` rows in `blob_deletions`, and the mover deletes them. Only a trigger sees cascades and retention, so no delete path can forget a key. SQLite and Postgres write triggers differently, so a migration line `-- only: sqlite` or `-- only: postgres` keeps the next statement to one engine. The drain runs in the mover pass, so it never races the mover's put of the same key. The sweep of D4 stays as the safety net. | 2026-12-09 |
| D8 | `OWLEE_S3_*` sets the bucket and the switch, and replaces D6 ([#84](https://github.com/coollabsio/owlee/issues/84)). `OWLEE_S3_BUCKET` turns it on, and the variables win over the saved bucket, so a compose file declares the whole configuration and a token with `admin:write` is not needed to set it up. The secret stays in the environment, not in the database. The routes that change the bucket or the switch answer 409, and the page only shows them. `OWLEE_S3_BLOBS` is `true` when unset, because a bucket in the environment is there to be used. At start, Owlee refuses variables that name another endpoint, bucket or prefix than a saved bucket that holds blobs, as the save route refuses that change. A change between two buckets in the environment is not checked: no copy of the old bucket is kept. | 2026-12-11 |
