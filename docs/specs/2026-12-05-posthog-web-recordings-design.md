# Web recordings from posthog-js design

Status: built, 2026-12-05. Issue [#50](https://github.com/coollabsio/owlee/issues/50).

## 1. Goal

posthog-js records sessions with rrweb, as the Sentry browser SDK does. Owlee answered `sessionRecording: false` and
served an empty `lazy-recorder.js`, so a web app that sends analytics and errors through posthog-js needed the Sentry
SDK beside it for replays.

This design stores posthog-js recordings as replays of the error app that a site names for its `$exception` events
(#48), under the app's replay rules, and links the session's errors to them.

## 2. Scope

### In scope

- `POST /api/posthog/s/` (and `/s`, and `OPTIONS`), the route posthog-js sends recordings to.
- The remote config turns recording on when the site's app stores replays.
- `lazy-recorder.js` of posthog-js 1.457.10, embedded and served under `/api/posthog/static/`.
- The link from a PostHog `$exception` to its replay, and page changes on the replay timeline.

### Not in scope

- Recordings from the PostHog mobile SDKs (#66).
- A setting for console logs, sample rate or minimum duration. The app has none (D6).
- One replay per tab. posthog-js shares one `$session_id` between the tabs of a browser, so two tabs open at once are
  one replay (D5).

## 3. Wire format

Read from posthog-js 1.457.10 (`lib/src`, `dist/lazy-recorder.js`).

- The recorder sends `$snapshot` events through the normal capture path with `_url` `<api_host>/s/`, batch key
  `recordings`, and one batch group per `$session_id` and `$window_id`. So one request holds the snapshots of one
  session and window.
- The body is a JSON array of events (`timestampMode: 'body'`, each with `sent_at`), not `{api_key, batch}`. With
  `gzip-js` it is raw gzip with `Content-Type: text/plain` and no `Content-Encoding`. From `sendBeacon` it is base64
  as `text/plain` with `?compression=base64`. Without gzip support it is plain JSON.
- An event is `{uuid, event: "$snapshot", properties, sent_at}`. `properties` holds `$snapshot_data` (an array of rrweb
  events), `$snapshot_bytes`, `$session_id` (UUIDv7), `$window_id`, `$snapshot_host`, `$lib`, `$lib_version`, `token`
  and `distinct_id`. There is no `$current_url`.
- Event compression `cv: "2024-10"` replaces, in an rrweb event, the `data` of a full snapshot (type 2), and `texts`,
  `attributes`, `removes` and `adds` of a mutation (type 3, source 0), and `adds` and `removes` of a style sheet change
  (type 3, source 8), with gzip of their JSON as a latin1 string: one character per byte, not base64.
- The recorder adds custom events (type 5) `$pageview` and `$url_changed` with `payload.href`, and console plugin
  events (type 6, `rrweb/console@1`) when console logs are on.
- posthog-js retries a request that answers `5xx` or no status, and does not retry `4xx`.
- posthog-js does not send `$snapshot` in cookieless mode, so `cookieless_mode: "always"` records nothing.

## 4. Remote config

When the site names an app in its workspace and the app stores replays, `/array/<token>/config` answers
`sessionRecording: {"endpoint": "/s/", "consoleLogRecordingEnabled": true}`. Otherwise it stays `false`. The answer
has no `masking`, so posthog-js keeps its defaults (`maskAllInputs: true`), and no `networkPayloadCapture`, with
`capturePerformance: false`, so no network requests are recorded. The answer is cached for 5 minutes as before.

## 5. Intake

`recordings` in `internal/insights/posthog.go`:

1. The `replay-ip:<client>` bucket, before the body is read: the bucket of Sentry envelopes with replay items alone.
2. The body, up to `OWLEE_REPLAY_MAX_BODY_BYTES` before and after gzip, through `parsePosthogBody`.
3. The token, the site, and `admit` (origin and domain verification), as for capture.
4. Without an app, `200` and nothing is stored. Otherwise the `$snapshot` events with the request's token go to
   `app.Hooks.PosthogRecording`, which `errortrack` sets.

`posthogRecording` in `internal/errortrack/posthog_replay.go` applies the app's rules in the order of a replay-only
envelope: allowed domains (`403`), the `replay-app:<id>` bucket (`429`), **Store replays** (`200`, dropped as
`replays_disabled`), then for each segment the inbound filters and `storeSegment` with the app's hourly and daily
caps (`429` with `Retry-After`). A malformed recording is `400`.

## 6. Segments

- The replay id is the `$session_id` parsed as a UUID, lowercase, without dashes. Anything else is refused, so no
  storage key is built from client text.
- Each request is the next segment of its session: `storeSegment` locks the replay row with an `UPDATE`, then takes
  `MAX(segment_id) + 1`. Segment 0 is the start of the replay.
- Packed fields are inflated on the server with Go's gzip. All fields of one segment share one budget of
  `OWLEE_REPLAY_MAX_SEGMENT_BYTES`, read with a limit, so a small field cannot inflate past it. The segment is then
  printed as one JSON array of plain rrweb events, checked with the size and depth checks of a Sentry recording, and
  stored zlib compressed (`deflate`), which the segment route already serves. The player needs no change.
- `$window_id` is not kept (D5).
- Metadata: the segment's first and last rrweb timestamps are the start and end. URLs come from Meta events
  (`data.href`) and the `$pageview` and `$url_changed` events, scrubbed as other replay URLs. The browser and OS come
  from the request's `User-Agent`, the user from `distinct_id`. The filters read the first URL, else
  `https://<$snapshot_host>/`, and the `User-Agent`. There is no release or environment.

## 7. Errors and timeline

`posthogToSentry` sets the tag `replayId` to the replay id when `$session_id` is a UUID, beside `posthog_replay_id`.
`replayId` is the tag the Sentry SDK sets and the store reads into `events.replay_id`, so the event shows **Watch
replay** and the replay page marks the error.

`replayTimeline` in `apps/web/src/lib/replay.ts` also reads Meta events and the `$pageview` and `$url_changed` custom
events as navigations, and leaves out a navigation to the page shown just before it.

## 8. Tests

- `internal/errortrack/posthog_replay_test.go`: a gzip `text/plain` request with a fixture built from the wire format
  makes a replay with the session's id, its start, duration, URLs, browser and user, and a segment with no `cv` left
  and the packed fields as JSON. A second request is segment 1. A `$exception` of the session links. No link and
  replays off store nothing. A bad session id is `400`, another origin `403`. The hourly and daily caps answer `429`.
  A packed field that inflates past the segment limit is `400`. Six concurrent requests of one session take segments 0
  to 5.
- `internal/insights/http_test.go`: `lazy-recorder.js` is served.
- `apps/web/src/lib/replay.test.ts`: page loads and posthog-js page changes on the timeline, once each.

## Decisions

| # | Decision | Date |
|---|---|---|
| D1 | Recordings go to the error app the site names for `$exception` events, with no second setting. Errors and replays of a session then live in one app, and the link works. | 2026-12-05 |
| D2 | `insights` calls `errortrack` through `app.Hooks.PosthogRecording`, as `PosthogException` does. The import order forbids a direct call. | 2026-12-05 |
| D3 | The per-IP limit is the replay IP bucket, not the analytics one. Recordings are many requests a minute and would use up a visitor's analytics bucket. The site's origin and domain checks still apply first. | 2026-12-05 |
| D4 | Unpack `cv: "2024-10"` on the server and store plain rrweb events, zlib compressed. The player and the segment route stay as they are, and the byte caps count what is stored. | 2026-12-05 |
| D5 | One replay per `$session_id`, and `$window_id` is dropped. The error link only has the session id, and the player cannot use the window id. Two tabs open at once in one session play as one replay. | 2026-12-05 |
| D6 | Console logs on, and no sample rate or minimum duration. The app has no such settings, and the replay caps bound the volume. | 2026-12-05 |
| D7 | A refusal by a cap or bucket is `429`, a malformed recording `400`, origin `403`. posthog-js does not retry `4xx`, so a refused part is not sent again. No link and replays off are `200`, so the SDK drops the part silently until its config turns recording off. | 2026-12-05 |
| D8 | The segment id is the next one under a row lock, not a client value. posthog-js sends no segment index, and two requests of one session can arrive at once. | 2026-12-05 |
| D9 | The session id must parse as a UUID before it becomes a replay id, so no client text reaches a storage key. | 2026-12-05 |
| D10 | Serve posthog-js's own `lazy-recorder.js` (253,497 bytes, 78,814 gzip), embedded like `array.js` and updated by `scripts/update-posthog-js.sh`. It bundles PostHog's rrweb fork and fflate, both MIT, named in `NOTICE`. | 2026-12-05 |
