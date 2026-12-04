# PostHog logs design

Status: built, 2026-12-05. Issue [#51](https://github.com/coollabsio/owlee/issues/51).

## 1. Goal

PostHog's SDKs send an app's logs as OpenTelemetry logs to `POST <host>/i/v1/logs`: posthog-ios, posthog-android,
posthog-js, and Convex's PostHog log stream. They send the project token as `Authorization: Bearer <token>` or as
`?token=`. Owlee's OTLP intake (`/otlp/v1/logs`) takes only a telemetry source's secret token, so an app on a PostHog
SDK needs a second SDK, with a secret in the app binary, to send its logs to Owlee.

This design lets a site name a telemetry source. Logs that a PostHog SDK sends with the site's public id are stored in
that source, as if they came through `/otlp/v1/logs`.

## 2. Scope

### In scope

- S1. A site setting that names one telemetry source, off by default.
- S2. `POST /api/posthog/i/v1/logs` and `/i/v1/logs/`, plus `OPTIONS` for both.
- S3. The setting in the API, OpenAPI, MCP, and the site's **Settings** tab.

### Not in scope

- Mapping PostHog properties to log attributes. The SDKs already send OTLP with resource attributes.
- Traces and metrics from PostHog SDKs. They have no such route.
- `$exception` events (#48).

## 3. Data

One nullable column, in `migrations/20261205110000_site_posthog_log_source.sql`:

```sql
ALTER TABLE insight_sites ADD COLUMN posthog_log_source_id TEXT REFERENCES telemetry_sources (id) ON DELETE SET NULL;
```

Deleting a source in the dashboard only sets `deleted_at`, and the row stays until retention removes its logs. So the
delete handler also sets the column to NULL on every site that names the source. `ON DELETE SET NULL` covers the
later hard delete and the cascade from a deleted project.

## 4. API

`PUT /api/sites/{id}/posthog-logs` with `{"posthog_log_source_id": "<id>" | null}`, scope `insights:write`. The answer is the site,
which has `posthog_log_source_id`.

| Case | Answer |
|---|---|
| Not an editor | `403` |
| Site not in the workspace, or hidden by the token's project limit | `404` |
| Source not in the workspace, deleted, or hidden by the token's project limit | `404` |

## 5. Intake

The route finds the token, then the site by its public id, then the site's source. After that the request runs the
code of `/otlp/v1/logs` for that source. `telemetry.IntakeLogs` is the OTLP intake with the token step passed in, so
both routes share one path:

1. Content type, then the client IP bucket.
2. The token step: the source, or `401` with the OTLP status body.
3. The source bucket, the body limit (`OWLEE_OTLP_MAX_BODY_BYTES`, before and after gzip), the OTLP decoder, the
   filters, the source's daily cap, and the answer with `partial_success` or `429` and `Retry-After`.

gzip is read from `Content-Encoding` or, without that header, from the magic bytes. `app.DecodeBody` already did both
for `/otlp/v1/logs`, so no change was needed.

The answers carry the CORS headers of the other PostHog routes, and `Access-Control-Allow-Headers` also lists
`authorization` and `content-encoding`.

## 6. Security

The site's public id is public: it is in every page that runs the tracker or posthog-js. Once a site names a source,
anyone who has the public id can write logs to that source. This is the same as PostHog itself. The source's rate
limits and daily cap are the guard, as the daily cap is for analytics. The UI says this next to the setting.

Only an editor can set the link, and only to a source of the same workspace that the caller can see. The link cannot
reach a source of another workspace.

## 7. Tests

`internal/telemetry/posthog_test.go`: protobuf and JSON, Bearer and `?token=`, gzip by header and by magic bytes,
stored and searchable in the source; no link, unknown token, unlinked, and deleted source answer `401`; a source of
another workspace cannot be linked; the body limit and the daily cap of the source apply; `OPTIONS` answers CORS.

## 8. Decisions

| # | Decision | Date |
|---|---|---|
| D1 | The link is a column on `insight_sites`, not a table. A site sends its logs to one source, and one column is the smallest change. | 2026-12-05 |
| D2 | A site without a link, an unknown token, and a deleted source answer `401` with the OTLP status body (`invalid or missing bearer token`), as `/otlp/v1/logs` does for a wrong token. The analytics capture's `422` is a JSON error that OTLP exporters do not read. | 2026-12-05 |
| D3 | The source may be in any project of the site's workspace that the caller sees, not only the site's project. Sites and sources are both scoped by project in a workspace, and an app's analytics and logs are often kept in different projects. | 2026-12-05 |
| D4 | The setting route needs `insights:write` only, as the other site settings do. The caller must still see the source's project. | 2026-12-05 |
| D5 | The logs route skips the analytics checks: origin, domain verification, the analytics buckets, and the analytics daily cap. Mobile apps send no `Origin`, and the source's own buckets and cap apply instead. | 2026-12-05 |
| D6 | A Bearer token wins over `?token=`. The SDKs send one or the other (posthog-android sends `?token=`), so the order only matters for a hand-made request. | 2026-12-05 |
| D7 | `telemetry.IntakeLogs` takes the token step as a function, so the client IP bucket still runs before the database lookup and the PostHog route keeps the guard order of `/otlp/v1/logs`. | 2026-12-05 |
| D8 | Deleting a source clears the links at once, so the site's settings show no source that the sources page no longer lists. | 2026-12-05 |
