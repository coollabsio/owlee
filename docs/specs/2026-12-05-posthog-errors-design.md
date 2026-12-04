# Errors from PostHog SDKs design

Status: built, 2026-12-05. Issue [#48](https://github.com/coollabsio/owlee/issues/48).

## 1. Goal

PostHog's SDKs report errors as `$exception` events on the same capture routes as analytics. `/api/posthog` dropped
them with every other `$` event, so an app that sends analytics through a PostHog SDK needed the Sentry SDK beside it
for its errors: a second SDK, a second user and a second session id.

This design sends a site's `$exception` events to an error app that the site names. The app's rules apply to them as
to an event from a Sentry SDK.

## 2. Scope

### In scope

- A site setting that names an error app, with an API route, the site view, the OpenAPI document and MCP, and a select
  in **PostHog SDKs** on the site's **Settings** tab.
- The mapping of a `$exception` event to a Sentry event, for posthog-js, posthog-node, posthog-android, posthog-ios,
  posthog_flutter and posthog-react-native.
- The remote config turns on the automatic capture of uncaught errors when the site names an app.

### Not in scope

- Linking an error to its PostHog session recording (#50). The session id is kept for it (§5).
- Symbolication of `apple` frames, which carry addresses only (#49). The addresses and `$debug_images` are kept.
- A source map upload route for posthog-cli. A frame's `chunk_id` is used as a debug id (D13), and no check was made
  that the ids of posthog-cli and sentry-cli agree for one build.
- PostHog's `suppressionRules`. The remote config sends an empty list, and the app's inbound filters do that job.

## 3. Setting

`insight_sites.posthog_error_app_id` is a nullable `TEXT` column that references `error_apps (id)` with
`ON DELETE SET NULL` (migration `20261205100000_site_posthog_error_app.sql`, one file for SQLite and Postgres). NULL,
the default, keeps today's behavior.

`PUT /api/sites/{id}/posthog-errors` takes `{"posthog_error_app_id": "<app id>" | null}` and answers the site. The
site view has `posthog_error_app_id`. The route is an insights route (`insights:write`), so API tokens and MCP reach
it.

- The caller must be an editor and see the site, as for the other site settings.
- The app must be in the caller's workspace, and a token with a resource limit must reach it by its project or by the
  app id, as the errors API shows apps. Any other app is `404`, the same as an app that does not exist.
- The intake reads the app only when it is in the site's workspace, whatever the column holds.

## 4. Intake

`storeBatch` in `internal/insights/posthog.go` gives each `$exception` event of a site with an app to
`app.Hooks.PosthogException`, which `errortrack` sets. A hook is needed because `insights` is above `errortrack` in the
import order.

The batch first passes the site's checks: the analytics IP limit, the origin and domain verification. Then each
`$exception` event passes the app's checks in the order of the envelope route:

1. Allowed domains, with the request's `Origin` or `Referer`.
2. The app's rate limit bucket (`error-app:<id>`).
3. The size cap `OWLEE_ERROR_MAX_BODY_BYTES` on the mapped event.
4. Inbound filters, source maps, daily cap, spike protection, keep-first sampling and storage, through the same
   `acceptEvent` as the envelope route. Scrubbing and retention apply to the stored row as to any event.

A refused event is counted in the app's dropped events. It does not change the answer: the SDK gets `200` as for the
rest of the batch. A storage failure counts as a failure of the batch, which fails only when nothing in it was stored.

## 5. Mapping

| PostHog | Sentry event |
|---|---|
| `$exception_list` items | `exception.values`, in reverse order |
| item `type`, `value`, `module` | the same keys |
| item `mechanism.handled`, `mechanism.synthetic`, `mechanism.type` | `mechanism` |
| item `stacktrace.frames` (oldest first) | `stacktrace.frames` (oldest first): `function`, `filename`, `abs_path`, `module`, `lineno`, `colno`, `in_app`, context lines, `instruction_addr`, `image_addr`, `symbol_addr`, `package` |
| frame `chunk_id` | `debug_meta.images[]` of type `sourcemap` for the frame's file |
| `$debug_images` | `debug_meta.images[]` |
| first frame `platform` | `platform`: `web:javascript` → `javascript`, `node:javascript` → `node`, `java`, `dart`, `apple` → `cocoa` |
| `$exception_level` | `level` (default `error`) |
| `$exception_fingerprint` (string or list) | `fingerprint` |
| `distinct_id` (event, then properties) | `user.id` |
| `$app_version` | `release` |
| `$session_id` | tag `posthog_replay_id` |
| `$lib`, `$lib_version` | `sdk.name`, `sdk.version` |
| `$os`/`$os_version`, `$browser`/`$browser_version`, `$device_type`/`$device_manufacturer`/`$device_model` | `contexts.os`, `contexts.browser`, `contexts.device` |
| `$current_url` | `request.url` |
| request `User-Agent`, for `$lib` `web` | `request.headers.User-Agent` |
| `uuid` | `event_id` (32 hex characters; a value that is not a UUID gets a new id) |
| `timestamp`, corrected for clock skew as for analytics | `timestamp` |
| `$exception_type`, `$exception_message` without a list | one exception |

The mapped event is printed and parsed again, so the error intake gets the same decoded value as from an envelope.

## 6. Remote config

With an app, `/api/posthog/array/<token>/config` answers `autocaptureExceptions: true` (posthog-js) and
`errorTracking: {"autocaptureExceptions": true, "suppressionRules": []}` (the mobile SDKs). Without one the answer is
unchanged.

## 7. Tests

- `internal/errortrack/posthog_test.go`: a batch with a `$exception` and a `$pageview` makes an issue with the title,
  culprit, level, platform, release, user, SDK, tag, exception order and frames, and one analytics event. A resend is
  the same event. Without a link nothing is stored. Deleting the app clears the link. An app of another workspace, an
  unknown id, and an app outside a token's limit are `404`. The remote config flips. The daily cap and the localhost
  filter refuse events, which the app counts, and the request still answers `200`.
- `internal/errortrack/posthog_unit_test.go`: Android frames and a string fingerprint, `apple` addresses and debug
  images, `chunk_id` source map images, and the old type and message properties.
- `conformance/openapi`: the new operation is seeded and checked against the router.

## Decisions

| # | Decision | Date |
|---|---|---|
| D1 | The setting is on the site, not on the error app. A PostHog SDK sends one token for everything, the site's public id, so the site is what the intake finds. | 2026-12-05 |
| D2 | The app must be in the site's workspace, not in the site's project. Sites and apps are both scoped by workspace, and a token's limit decides the rest. An app outside the caller's reach is `404`, as in every other workspace lookup. | 2026-12-05 |
| D3 | `ON DELETE SET NULL` on the column. Deleting an app turns the setting off with no code in `errortrack`, and the PostHog events are dropped again. | 2026-12-05 |
| D4 | The intake joins the app's project to the site's workspace too. No route can move an app or a site to another workspace now, and the join keeps that true if one is added. | 2026-12-05 |
| D5 | `insights` calls `errortrack` through `app.Hooks.PosthogException`. The import order forbids a direct call, and a hook is how the other upward calls are made. | 2026-12-05 |
| D6 | Map to a Sentry event and run the envelope route's own checks (`admitOrigin`, `admitApp`, `acceptEvent`), instead of a second set of rules. Every rule of the app, and every rule added later, applies. | 2026-12-05 |
| D7 | The batch passes the site's checks first (analytics IP limit, origin, domain verification), and the error IP limit is not taken again. The request is an analytics request and already paid for one per-client limit. The app's own bucket still applies per event. | 2026-12-05 |
| D8 | An event that the app refuses (domains, bucket, filter, cap, spike, size) answers `200`. A PostHog SDK retries the whole batch, so a `429` or `403` would send its analytics events again, and the SDKs do not read Sentry's rate limit headers. The app's dropped counts show the refusals. | 2026-12-05 |
| D9 | A refused event is neither stored nor a failure of the batch. The batch fails only when nothing was stored and something failed, as before. A retry is safe for errors, which dedupe by `event_id`. | 2026-12-05 |
| D10 | Reverse `$exception_list`. PostHog names the thrown error first and its causes after it. Sentry names the thrown error last, and the title, culprit and filters read the last one. | 2026-12-05 |
| D11 | The event time is the analytics event time, the SDK `timestamp` moved by the device's clock skew, so an error and the page view around it get the same clock. | 2026-12-05 |
| D12 | `$session_id` is the tag `posthog_replay_id`. Scrubbing filters every key that contains `session`, and #50 links it to a recording. | 2026-12-05 |
| D13 | A frame's `chunk_id` becomes a source map image with that id as its debug id. A map uploaded under the same debug id then resolves the frame, with no PostHog upload route. Whether posthog-cli's chunk id and sentry-cli's debug id of one build agree is not checked (§2). | 2026-12-05 |
| D14 | The request's user agent goes into `request.headers` only for posthog-js (`$lib` `web`). Other SDKs send their own name, which would mislead the legacy browser filter. | 2026-12-05 |
| D15 | The platform comes from the first frame that names one. PostHog has no event platform, and an event without frames keeps the app's platform. | 2026-12-05 |
