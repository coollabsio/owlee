# Using Owlee

## Monitors

When a check cannot connect (DNS, connect, or timeout error), Owlee first tries a TCP connection to `1.1.1.1:443`, `8.8.8.8:443` and `9.9.9.9:443`. If none of them answer, the problem is the Owlee host's own network. Owlee then does not record the check, does not change the monitor state, and sends no alert. The result is cached for 10 seconds. If the host cannot reach the internet by design, set hosts that it can always reach, or turn the check off:

```bash
export OWLEE_CONNECTIVITY_TARGETS=10.0.0.1:53,10.0.0.2:53   # or "off"
```

## Status pages

A status page is public at `/status/{slug}` on Owlee's own hostname. It can also have a custom hostname, such as `status.example.com`, in the page editor or in the `hostname` field of the API. That hostname serves the page at `/`, and the page loads its files and data from the same hostname, so the address bar stays on your domain. Other paths on the hostname return `404`, and the dashboard and login stay on Owlee's own hostname.

A hostname belongs to one status page or one short-link host on the instance, and cannot be Owlee's own hostname. Saving it adds the hostname to **Domains** when no domain there covers it. Production serves the page only after a verified domain of the workspace covers the hostname, the same rule as for short-link hosts ([Analytics](#analytics)). A draft page serves nothing on its hostname. Point the hostname at the Owlee server in DNS, and let your reverse proxy route it to Owlee and hold its TLS certificate. Caddy ([Custom hostnames with on-demand TLS](install.md#custom-hostnames-with-on-demand-tls)) and Traefik ([Custom hostnames with Traefik](install.md#custom-hostnames-with-traefik)) can do this for every custom hostname with one setup. A status page hostname uses only letters a to z, digits, hyphens, and dots, with an international name in its `xn--` form.

## Notifications

Email delivery needs SMTP. Without it, an email channel is saved and each send is recorded as skipped:

```bash
export OWLEE_SMTP_HOST=smtp.example.com
export OWLEE_SMTP_PORT=587
export OWLEE_SMTP_FROM=status@example.com
```

Webhook channels can set a secret. The body is posted as JSON with `X-Owlee-Signature: sha256=<hmac-sha256>`.

In production, webhook, Slack, and Discord channels refuse loopback, private, link-local, and other non-public addresses. Owlee checks the address that it connects to, after DNS, and does not follow redirects. To send to a receiver on your own network, set `OWLEE_ALLOW_PRIVATE_WEBHOOKS=true`. Development allows private addresses. Channels still refuse link-local and cloud metadata addresses, the same addresses that monitors always refuse. In production, monitors that the server runs refuse loopback, private, and other non-public addresses, and no setting changes this. To check `localhost`, a Docker service name, or another target on a private network, use an [agent](#agents). Development allows loopback and private addresses. Monitors always refuse link-local addresses (`169.254.0.0/16`, `fe80::/10`), the cloud metadata addresses `100.100.100.200` and `fd00:ec2::254`, and IPv6 forms of these addresses (IPv4-mapped, NAT64, 6to4). Monitors that the server runs do not use `HTTP_PROXY` or `HTTPS_PROXY`.

## Agents

An agent checks targets that the Owlee server cannot reach, for example a database on a private Docker network or a host in a VPC. The agent is the same binary. You start it on the target server or in the same network. It makes only outbound HTTPS requests to the server, so you do not need to open a port into the private network.

The checks are in environment variables or a config file on the agent host. The server cannot add or change agent checks, so a compromised dashboard cannot make an agent connect to other hosts. Passwords stay on the agent host. The agent judges each check and sends only the status, the status code, the latency, and the error. It never sends a response body.

1. In the web app, open **Agents** and create an agent. Copy the token. The token is shown once. The dialog builds the Docker, Compose, or Linux (systemd) setup from the checks that you enter, with a `<password>` placeholder that you replace on the host, and shows when the agent connects.
2. Start the agent. Set each check as `OWLEE_AGENT_CHECK_<n>_<KEY>` environment variables, where `<n>` is a number and `<KEY>` is a key from the table in upper case:

   ```bash
   docker run -d --name owlee-agent --restart unless-stopped --no-healthcheck \
     -e OWLEE_AGENT_SERVER=https://status.example.com \
     -e OWLEE_AGENT_TOKEN=<token> \
     -e OWLEE_AGENT_CHECK_1_NAME="Main DB" \
     -e OWLEE_AGENT_CHECK_1_TYPE=postgres \
     -e OWLEE_AGENT_CHECK_1_TARGET=localhost:5432 \
     -e OWLEE_AGENT_CHECK_1_USER=status \
     -e OWLEE_AGENT_CHECK_1_PASSWORD=... \
     -e OWLEE_AGENT_CHECK_1_DATABASE=app \
     -e OWLEE_AGENT_CHECK_1_INTERVAL=30 \
     ghcr.io/coollabsio/owlee:0.1.0 agent
   ```

   Attach the container to the network of the targets. For more checks, use `OWLEE_AGENT_CHECK_2_...`, `OWLEE_AGENT_CHECK_3_...`, and so on. Without Docker, download the static Linux binary and check it against `SHA256SUMS` of the same release:

   ```bash
   base=https://github.com/coollabsio/owlee/releases/latest/download
   curl -fsSL -O "$base/owlee-$(uname -m)-linux" -O "$base/SHA256SUMS"
   sha256sum -c --ignore-missing SHA256SUMS
   mv "owlee-$(uname -m)-linux" owlee && chmod +x owlee
   ```

   Set the same variables, and run `./owlee agent --server https://status.example.com --token <token>`. Pushing a `v*` tag publishes these binaries and `SHA256SUMS` (`.github/workflows/release.yml`). `gh attestation verify owlee --repo coollabsio/owlee` checks that the binary was built by that workflow.

   | Key | Types | Default |
   |---|---|---|
   | `name`, `type` (`http`, `tcp`, `postgres`, `mysql`, `redis`), `target` (a URL for http) | all | required |
   | `interval` (seconds, 15 or more), `timeout` (seconds), `failure_threshold` | all | 60, 10, 3 |
   | `degraded_after_ms` | all | none |
   | `user`, `password` (env only), `password_env`, `database` | postgres, mysql (`user` required); redis (`user` and password optional) | none |
   | `expected_status`, `body_contains` | http | 2xx, none |

   A `postgres` or `mysql` check logs in and runs `SELECT 1`. A `redis` check sends `AUTH` when a password is set, then `PING`. Redis over TLS is not supported.
3. Optional: put checks in a TOML file instead, and pass it with `--config` or `OWLEE_AGENT_CONFIG`. With Docker, mount the file. The agent uses the checks from the file and from the environment variables together.

   ```toml
   [[check]]
   name = "Main DB"
   type = "postgres"
   target = "localhost:5432"
   user = "status"
   password_env = "PG_PASSWORD" # the name of an environment variable, not the password
   database = "app"
   interval = 30
   ```

When the agent starts, it sends its list of checks to the server, without secrets. The server creates a monitor for each new check name, updates the monitors that already exist, and pauses the monitors of checks that are no longer in the config. History stays. To change a check, change the config and restart the agent. The agent stops at once when the server rejects the token or the config, and it shows the reason.

The server records each result with the agent name as the region, and opens or resolves incidents as it does for its own checks. In the dashboard you can pause, resume, and delete agent monitors, and add them to status pages, but you cannot edit them or run them. The agent sends a heartbeat every 15 seconds. It shows as offline when the server has not heard from it for 30 seconds. A restart of the agent or one missed heartbeat sends no alert. When the server has not heard from the agent for 2 minutes, each active monitor of the agent that is not in a maintenance window goes down, and Owlee opens an incident that names the agent and notifies your channels. Nothing checks these monitors during that time, so their real state is unknown. A monitor that was already down keeps its incident. When the agent reports again, the incident is resolved and the monitor is pending until its next result. The 2 minutes start again when the server restarts, because agents cannot report while the server is down. You can rename an agent in its details. Old checks keep the old name as their region. The agent uses `OWLEE_CONNECTIVITY_TARGETS` in the same way as the server: when its own host has no network, it does not send failed checks.

You cannot delete an agent while it has monitors.

## API tokens and MCP

An API token lets a script or an AI tool (Claude Code, Cursor) read and triage errors as you. Create one in **Settings > API & MCP**. The token is shown once. Owlee keeps only its hash and the first 12 characters, which the list shows. A token belongs to you in one workspace. It can expire after 7, 30, 90, or 365 days, or never. Revoke it in the same list. Rotate gives a token a new secret and keeps its name, scopes, limits, and expiry, and the old secret stops working at once. Pause turns a token off with `401` until you resume it, and its expiry keeps running.

| Scope | Allows |
|---|---|
| `errors:read` | `GET` on the error apps, issues, and events |
| `errors:write` | changing them, for example an issue status |
| `errors:delete` | `DELETE`, for example an error app |
| `errors:admin` | rotating the DSN key and changing the allowed domains and inbound filters of an app |

The `agents`, `insights`, and `sources` scopes also have `admin`. It is the only access that rotates an agent token or a telemetry source token, makes site or link stats public, changes whether a site accepts events without an `Origin` header, and resets the stats of a site. `write` and `delete` do not include it.

A workspace member can create read tokens only. A token never does more than your current role allows. When you leave the workspace or your account is disabled, your tokens stop working. A token works only on the error routes above. Every other route, including `/api/privacy/errors` and `/api/api-tokens`, answers `403` with the code `token_not_allowed`, so a token cannot create other tokens. A missing scope answers `403 missing_scope`. An unknown, revoked, paused, or expired token answers `401`.

By default a token reaches every project and error app in its workspace. You can limit it to a list of projects and error apps instead. A listed project includes all of its apps, also apps created later. A listed app includes only that app. The token does not see anything outside the limit. Lists leave it out, and a request for it by id answers `404`. A limited token can create an error app only in a listed project. Otherwise the answer is `403 resource_not_allowed`.

Send the token as a bearer token. The token sets the workspace, so `X-Owlee-Workspace` is optional. If you send it, it must name the same workspace, or the answer is `404`:

```bash
curl -H "Authorization: Bearer $OWLEE_TOKEN" "https://owlee.example.com/api/error-issues?status=unresolved"
```

The token API has an OpenAPI 3.1 document at `<origin>/api/v1/openapi.json`. Anyone can read it without a token, and its `servers` entry is this instance's `OWLEE_PUBLIC_ORIGIN` plus `/api`. `/api/openapi.json` serves the newest version. The source is [`openapi/v1.json`](../openapi/v1.json). Each operation names the scope it needs in `x-required-scope`, and its `operationId` is the operation name that the MCP tools use. The `v1` in the URL is the API version. A new field or route raises the minor number of `info.version` (`1.0.0` to `1.1.0`). A removed or changed field or route makes a `v2` document at a new URL, and `v1` stays while its routes exist. A server test calls every operation in the document with a token and checks the status and the response body against its schema.

The MCP endpoint is `<origin>/api/mcp` (Streamable HTTP, JSON responses, no sessions). It takes the same bearer token and not the cookie. A request with an `Origin` other than `OWLEE_PUBLIC_ORIGIN` gets `403`. The endpoint has three tools, so it works with clients that accept only a small number of tools. `search_operations` finds the API operations for a task and gives their input schemas. Without a query, it lists every operation that the token's scopes allow. `read_operation` runs an operation that only reads (`GET`), and `write_operation` runs an operation that creates, changes, or deletes. Each takes the operation name and its arguments, for example `{"operation": "get_issue", "arguments": {"id": "APP-12"}}`. A client sees `read_operation` and `write_operation` only when its token's scopes allow an operation of that kind. Claude Code:

```bash
claude mcp add --transport http owlee https://owlee.example.com/api/mcp --header "Authorization: Bearer owl_..."
```

Cursor, in `mcp.json`:

```json
{
  "mcpServers": {
    "owlee": {
      "url": "https://owlee.example.com/api/mcp",
      "headers": { "Authorization": "Bearer ${env:OWLEE_TOKEN}" }
    }
  }
}
```

## Which SDK to use

Owlee has no SDK of its own. It accepts the protocols of existing SDKs: Sentry for errors and replays, PostHog for analytics, errors, web replays, and logs, and OpenTelemetry for logs and traces.

| App | Analytics | Errors | Replays | Logs and traces |
| --- | --- | --- | --- | --- |
| Website | [`/data.js`](#analytics) | Sentry browser SDK | Sentry browser SDK | - |
| Web app | `/data.js` or [posthog-js](#posthog-sdks) | Sentry browser SDK or posthog-js | Sentry browser SDK or posthog-js | OpenTelemetry, or posthog-js for logs |
| Mobile app | [PostHog mobile SDK](#posthog-sdks) | PostHog mobile SDK or Sentry mobile SDK | Not supported | PostHog mobile SDK for logs, or OpenTelemetry |
| Server | PostHog server SDK | Sentry server SDK or posthog-node | - | OpenTelemetry SDK or Collector |

- Owlee stores only the `event` items of a Sentry envelope, and replays from the browser SDK. Owlee ignores all other items and still answers 200, so the SDK shows no error. Send traces and logs with OpenTelemetry. Owlee ignores these items:
  - Transactions and spans (tracing).
  - Logs.
  - Cron check-ins (`captureCheckIn`, `withMonitor`).
  - User feedback (`captureFeedback`, the feedback widget, `captureUserFeedback`).
  - Sessions (release health).
  - Attachments.
- The only debug files Owlee reads are ProGuard and R8 mappings, so the Java frames of an Android build shrunk by R8 are readable once its mapping is uploaded ([Errors](#errors)). Owlee does not read dSYMs, so frames of a stripped iOS build show addresses only.
- One PostHog SDK can send a site's analytics, errors, and logs. Errors and logs are off until an editor names an error app and a telemetry source for the site ([PostHog SDKs](#posthog-sdks)). Turn on error capture in one SDK only, or each error is stored twice.
- posthog-js recordings are stored as replays of the error app that the site names, when that app stores replays. Recordings from the PostHog mobile SDKs are not supported yet ([#66](https://github.com/coollabsio/owlee/issues/66)).

## Errors

**Issues** is the feed (unresolved, resolved, ignored, search, environment, sparkline). Open an issue for the histogram, tags, event navigation, stack trace, breadcrumbs, contexts, and raw JSON. A new event reopens a resolved issue. **Apps** shows the DSN of each error app:

```text
http://<public_key>@127.0.0.1:43123/<project_id>
```

SDKs post to `/api/<project_id>/envelope/` and `/api/<project_id>/store/` (with or without the trailing slash). Auth is `X-Sentry-Auth`, `Authorization: Sentry sentry_key=...`, or `?sentry_key=`. Gzip and deflate bodies are accepted. Those routes answer CORS preflight and do not use the dashboard cookie. `/api/<project_id>/security/` is accepted and ignored. Performance items, sessions, and client reports in an envelope are ignored so the SDK still gets HTTP 200.

An envelope is rejected with `413` above `OWLEE_REPLAY_MAX_BODY_BYTES` (10 MiB). An event item in it is rejected above `OWLEE_ERROR_MAX_BODY_BYTES` (1 MiB). Stack frames, breadcrumbs, tags, and messages inside an accepted event are truncated before they are stored. Values under secret-looking keys are replaced with `[Filtered]`. Bearer and basic credentials, JWTs, AWS access key ids, PEM private keys, and card numbers that pass the Luhn check are filtered in every string, the issue title included. The same project key and the same client IP each have a token bucket (`OWLEE_ERROR_RATE_PROJECT_*`, `OWLEE_ERROR_RATE_IP_*`). A full bucket or a full daily quota answers `429` with `Retry-After` and `X-Sentry-Rate-Limits`, which is what Sentry SDKs back off on. The IP bucket is checked before the body is read, so a wrong key or a large compressed body also uses it. A compressed body is rejected when it inflates past the envelope limit. One envelope stores at most one event, as in the Sentry envelope format. An event timestamp that is not a date, or that is more than one day ahead, is set to the receive time. The DSN key is public in browser code, so a person who copies it can use up the project's bucket and daily quota. Rotate the key if that happens. The client IP is the TCP peer. When that peer is in `OWLEE_TRUSTED_PROXIES`, it is the `X-Forwarded-For` entry selected by `OWLEE_PROXY_HOPS`. Every rate limit in Owlee groups an IPv6 client by its /64.

Issues still group on a fingerprint. `event_count` increases for every accepted event. The full payload is kept for the first `OWLEE_ERROR_KEEP_FIRST` events (5), then one more per `OWLEE_ERROR_SAMPLE_WINDOW_SECS` (1 hour). The issue row is the aggregate the feed shows. A background pass deletes raw `events` older than `OWLEE_ERROR_RETENTION_DAYS` (30) in batches of 500. The issue, including `event_count`, stays until it has no events left and its `last_seen` is older than the same cutoff. Then the same pass deletes it. `events(timestamp)` is indexed for that delete and for the 24-hour trend query.

Each error app may accept 100,000 events per UTC day. The root user changes this number under Admin → Ingest quotas, and an app can set its own cap. One error a second all day is about 86,400, so normal use does not reach 100,000. The apps list and the dashboard show when today's counter has hit that cap, and when it resets (00:00 UTC).

The daily cap panel of an app also shows how many events were stored and dropped since the server started, and the reason for the last drop (rate limit, daily cap, origin not allowed, inbound filter, spike protection, invalid event, or a storage error). Owlee counts only requests with a valid DSN key. The counts are kept in memory.

The **Ingest protection** panel of an app has three settings. Editors can change them.

- **Allowed domains.** One host per line. A host also allows its subdomains, and `*` allows every origin. Empty allows every origin. The host comes from `Origin`, or from `Referer` when `Origin` is missing. A request with neither header passes, because server SDKs send neither. Any other host gets `403` before the app bucket is used. In development, `localhost`, `127.0.0.1`, and `::1` also pass. The check stops other web pages, not scripts, because a script can send any `Origin`.
- **Inbound filters.** A matching event answers `200` and is not stored. It does not count against the daily cap. **Browser extension errors** and **Web crawlers** are on for a new app. **Localhost** and **Legacy browsers** are off. The crawler and legacy browser filters read the `User-Agent` in the event's `request.headers`, which browser SDKs send.
- **Spike protection.** On for a new app. It limits the events an app stores in one UTC hour to the larger of the daily cap / 24 and `3 * mean + 3 * sd` of the stored counts of the 168 hours before. An event over the limit answers `429` with `Retry-After` until the next hour and `X-Sentry-Rate-Limits: <secs>:error:project:spike_protection`. It does not count against the daily cap. Hourly counts older than 8 days are deleted.

React Native with Hermes: upload the composed source map that the release build writes (`index.android.bundle.map`, the Hermes map composed with the Metro map) with `sentry-cli react-native gradle`, as the @sentry/react-native Gradle step does. Owlee resolves the bytecode frames of @sentry/react-native and posthog-react-native (line 1, the bytecode offset as the column) by the map's debug id, and names functions from the map's `x_facebook_sources`. posthog-react-native writes its id as `chunkId`, so copy it to `debug_id` in the map before the upload.

**ProGuard and R8 mappings.** Upload the mapping of each Android release build with `sentry-cli proguard upload --org owlee --project <app slug> app/build/outputs/mapping/release/mapping.txt` (`upload-proguard` in older versions), or with the Sentry Android Gradle plugin and `autoUploadProguardMapping`. Set `SENTRY_URL` to Owlee's origin and `SENTRY_AUTH_TOKEN` to a token with `sourcemaps:write`. The plugin also builds the mapping's UUID into the app, and the Sentry Android SDK sends it in `debug_meta.images` (`type: "proguard"`). An event that names an uploaded mapping gets the original class, method, file, and line of each Java frame it names, before grouping. An inlined call becomes several frames, and the exception's class is renamed too. Two builds with different obfuscation then group into one issue. An event whose mapping is missing keeps its frames and shows a notice. Mappings are listed and deleted with the app's source maps and kept under the same rules: at most `OWLEE_SOURCEMAP_MAX_BUNDLE_BYTES` (100 MiB) for one file, deleted `OWLEE_SOURCEMAP_RETENTION_DAYS` (90) after their last use, and stored in the bucket when object storage is on. One app keeps at most `OWLEE_PROGUARD_MAX_APP_BYTES` (1 GiB, gzip compressed) of mappings. Events that arrived before their mapping stay obfuscated. `posthog-cli proguard upload` is not supported. A posthog-android frame's `map_id` is used as the mapping UUID when it is a UUID.

### Session replay

The Sentry browser SDK records the page with [rrweb](https://github.com/rrweb-io/rrweb) when you add `Sentry.replayIntegration()` and set `replaysSessionSampleRate` or `replaysOnErrorSampleRate`. It sends the replays to the same DSN. Owlee stores them only after an editor turns on **Store replays** in the **Session replay** panel of the app. Until then, the replay items answer `200` with a `replay` rate limit for one day, so the SDK stops sending them. posthog-js recordings of a site that names the app are replays of the app too ([PostHog SDKs](#posthog-sdks)).

- **Errors > Replays** lists the replays of all apps, with filters for app, page URL, release, environment, and errors. The replay page plays a replay, marks its errors on a timeline, and lists its clicks and page changes. An error event that has a replay shows **Watch replay**.
- Allowed domains and inbound filters apply to replays. Error caps, the error buckets, and spike protection do not. A replay has its own limits: a daily byte cap and a cap on new replays each UTC hour, set for each app (512 MiB and 1,000 by default), and the token buckets `OWLEE_REPLAY_RATE_APP_PER_MIN` (1,200) and `OWLEE_REPLAY_RATE_IP_PER_MIN` (120). A replay that goes over a limit is dropped with a `replay` rate limit. An error event in the same envelope is still stored.
- One part of a recording can be at most `OWLEE_REPLAY_MAX_SEGMENT_BYTES` (64 MiB) after it is inflated. All sessions in one PostHog `/s/` request share this limit. Replays are deleted `OWLEE_REPLAY_RETENTION_DAYS` (14) days after the last part arrived.
- The player runs in `/replay-player.html` with its own strict CSP. The recorded page is rebuilt in an iframe with no script permission, so recorded scripts never run, and the CSP blocks requests to other hosts. Stylesheets and fonts that the SDK could not copy into the recording therefore do not load.
- An API token needs `replays:read` to download a recording. `errors:read` gives the replay list and details.

`examples/` has PHP, Node, browser, and Rust SDK programs. Set `SENTRY_DSN` to the app's DSN.

Short-link hostnames only take over a request when the `Host` is a configured link domain and not Owlee's own origin, and only after `/api` and `/go` have already been routed. Sentry ingest stays on `/api/...`. In production a link hostname redirects only after its TXT record is verified, the same way as a site domain. A link hostname is unique on the instance. When an unverified host of another workspace has the hostname, and a verified domain of your workspace covers it, saving the hostname takes it. The other host keeps its links, is disabled, and gets the hostname `{id}.released.invalid`. An API token with a project limit cannot change or delete a link host that has links in other projects. A link slug cannot start with a path that Owlee uses, such as `api`. Each address may record 30 clicks a minute. Past that, the redirect still works and the click is not counted.

## Logs

Create a **telemetry source** in a project. Owlee shows its token one time and stores only its SHA-256. Point an OpenTelemetry SDK or the OpenTelemetry Collector at it:

```bash
OTEL_EXPORTER_OTLP_ENDPOINT=https://owlee.example.com/otlp
OTEL_EXPORTER_OTLP_HEADERS="Authorization=Bearer <token>"
```

- Owlee accepts OTLP/HTTP on `POST /otlp/v1/logs`, `/otlp/v1/traces`, and `/otlp/v1/metrics`, in protobuf (`application/x-protobuf`) and JSON (`application/json`), optionally gzip. The answer uses the encoding of the request. gRPC is not supported.
- Logs and spans are stored. Metrics are not stored yet: they answer `200` with every data point in `partial_success`.
- A wrong token is `401`, a bad body `400`, and a body above `OWLEE_OTLP_MAX_BODY_BYTES` (4 MiB, before and after gzip) `413`. A request with more than 16384 log records or spans is also `413`. Each source and each client IP has a token bucket (`OWLEE_OTLP_RATE_SOURCE_*`, `OWLEE_OTLP_RATE_IP_*`, 600 requests a minute). A full bucket is `429` with `Retry-After`.
- Each source may store `OWLEE_LOG_DAILY_QUOTA` log records per UTC day (1,000,000), or its own cap. A request that passes the cap stores what fits and reports the rest in `partial_success`. When nothing fits, the answer is `429` with `Retry-After` until 00:00 UTC.
- Owlee answers after the rows are committed. A crash after the answer loses nothing.
- A record keeps at most 64 attributes, keys of 128 characters, values of 1 KiB, and a body of 16 KiB. Longer parts are cut. Secrets are filtered as for errors, and `client.address`, `source.address`, and `net.peer.ip` are removed.
- Logs are deleted after `OWLEE_LOG_RETENTION_DAYS` (7). Deleting a source stops its intake at once. The hourly retention pass then deletes its logs in batches.
- PostHog's SDKs can send logs to a source through a site: see [PostHog SDKs](#posthog-sdks).

The search box takes `timeout` or `"connection reset"` (body text, any case), `service:`, `env:`, `host:`, `trace:`, `level:error` or `level:>=warn`, an attribute such as `http.route:/checkout`, and `-` before a term for "not". Terms are joined with AND. A search covers at most 7 days and shows 200 rows a page, newest first. Live tail asks for new rows every 2 seconds.

### Traces

- `POST /otlp/v1/traces` stores spans. A span sent again, such as by a client retry, is stored once and counted once.
- Each source may store `OWLEE_SPAN_DAILY_QUOTA` spans per UTC day (1,000,000). The source's own cap applies to logs only. Over the cap, the answer is `partial_success` and then `429`, as for logs. A span with an invalid trace or span id is dropped and reported in `partial_success`.
- A span keeps at most 64 attributes, 32 events, and 32 links, with the same cuts and filters as a log record.
- An entry span is a root span, or a server or consumer span. Entry spans make the service numbers: requests, errors (status `error`), and p50, p95, and p99 latency, for each minute. The operation is `METHOD /route` when the span has `http.route`, else the span name. A service keeps up to 200 operations; more go to `(other)`.
- Percentiles come from a histogram with fixed buckets (1 ms up to 1000 s), with linear interpolation inside a bucket. A value above 1000 s shows as 1000 s.
- Spans are deleted after `OWLEE_TRACE_RETENTION_DAYS` (7). The per-minute service numbers stay for `OWLEE_ROLLUP_RETENTION_DAYS` (90).
- The trace list shows entry spans and takes the log search terms (`level:` excepted) plus `duration:>500ms` (also `>=`, `<`, `<=`, with `us`, `ms`, or `s`), `status:error`, `ok`, or `unset`, and `kind:server`, `client`, `producer`, `consumer`, or `internal`. Text matches the span name. A search covers at most 7 days and shows 200 rows a page.
- The trace page shows up to 2,000 spans, the logs with the same trace id (up to 200), and the error events whose `contexts.trace.trace_id` is the trace id. An error event shows **View trace** when spans of its trace are stored.

## Analytics

Add a site in **Sites**, then paste the snippet from **Tracker**:

```html
<script defer src="https://owlee.example.com/data.js" data-site="YOUR_PUBLIC_ID"></script>
```

The script posts JSON to `POST /api/receive` on the same origin as `/data.js`. It sends no cookies (`credentials: 'omit'`). CORS still allows the browser to read the response from another origin. The body is rejected with `413` above `OWLEE_ANALYTICS_MAX_BODY_BYTES` (8 KiB). Known bot user agents are answered `202` and not stored.

Events are accepted only when `Origin` (or `Referer`, if `Origin` is missing) matches the site domain or a subdomain of it, or an enabled link domain attached to that site. In development, `localhost`, `127.0.0.1`, and `::1` are also accepted. Production refuses them. A new site is unverified. Development still collects, and the site page says so. Production returns `403` until you add the TXT record shown on the site (`_owlee-verify.example.com` TXT `owlee-verify=<token>`) and press Verify. **Download zone file** saves the records as a BIND zone file, which most DNS hosts can import. For a link hostname the file also has a DNS-only CNAME (or A/AAAA) record to the host of `OWLEE_PUBLIC_ORIGIN`. Owlee re-checks verified domains every `OWLEE_DOMAIN_RECHECK_SECS` (1 hour) and clears the flag when DNS answers without the token. A lookup error does not clear it. A status page hostname follows the same rule: production serves it only after a verified domain covers it ([Status pages](#status-pages)).

The same site key and the same client IP each have a token bucket. The site bucket is used only after the origin and verified checks pass, so traffic from another origin cannot block a site. The `Origin` check stops other web pages, not scripts. A script can send any `Origin`, so the counts of a site can be inflated. Per site (or link) and day, each dimension such as path or referrer keeps at most 1,000 distinct values. Other values are counted as `(other)`. A full bucket or a full daily quota answers `429` with `Retry-After`. The default is 1,000,000 per site, and the root user changes it under Admin → Ingest quotas. A million pageviews a day is a large site for this install; a site can set a lower or higher cap of its own. The counter resets at 00:00 UTC. `window.owleeEvent(name, data)` records a custom event.

The quota panel of a site also shows how many events were stored and dropped since the server started, and the reason for the last drop (rate limit, daily cap, origin not allowed, unverified domain, or a storage error). Bots are not counted as drops. A request for an unknown site or one blocked by the per-IP bucket is not counted, because no site is known for it yet. The counts are kept in memory.

### PostHog SDKs

PostHog's official SDKs can send analytics to a site. Use the site's public id as the project token and `https://owlee.example.com/api/posthog` as the host (shown on the site's **Settings** tab):

```js
posthog.init("YOUR_PUBLIC_ID", { api_host: "https://owlee.example.com/api/posthog", cookieless_mode: "always" })
```

The SDKs post to `/e/`, `/i/v0/e/`, `/batch/`, `/capture/`, and `/i/v1/analytics/events` under that host, with or without the trailing slash. The token is the body's `api_key`, `Authorization: Bearer <token>`, or `properties.token`. Plain JSON, gzip (with or without `Content-Encoding`), and the base64 that posthog-js sends from `sendBeacon` are accepted, up to 1 MiB before and after gzip and 100 events in one request. Events then pass the same checks as `/api/receive`: origin, domain verification, rate limits, daily cap, bot filter, and retention. PostHog's HTML snippet works with that host too: Owlee serves posthog-js's `array.js`, web vitals scripts, and session recorder (`lazy-recorder.js`) under `/static/`, and an empty script for the ones it does not support (`surveys.js`, ...).

- `$pageview` is a page view, from `$current_url`, `$referrer`, `$screen_width` x `$screen_height`, and `$browser_language`.
- `$screen` is a page view with `$screen_name` as the path, so an app's screens show up in Pages.
- `$web_vitals` is a performance event with LCP, INP, CLS, and FCP.
- An event without the `$` prefix is a custom event. Characters other than letters, digits, `_`, and `-` in its name become `_`. Its properties without the `$` prefix are its data.
- `$exception` goes to the site's error app, if it names one (see below), and is ignored otherwise.
- Other `$` events (`$autocapture`, `$pageleave`, `$identify`, `$set`, ...) are ignored. `Application Opened` and `Application Backgrounded` from the mobile SDKs are ignored too, so they do not end a bounce. `distinct_id` is ignored too: the visitor id is the same cookieless hash as for `/data.js`.

Mobile apps and servers send no `Origin` or `Referer`, so the site refuses them until an editor turns on **Accept events without an Origin** in **PostHog SDKs** on the site's **Settings** tab (`PUT /api/sites/{id}/origin`). A request with a foreign `Origin` is still refused. The token is public, so the rate limits and the daily cap are the guard. Events from a native or server SDK take their OS (`$os_name`, or `$os`) and device type (`$device_type`) from the event, as their user agent does not describe the device. The user agent of an app SDK (`posthog-ios/<version>`, `posthog-android/<version>`) is the same on every device, so the visitor id of its events hashes `$device_manufacturer`, `$device_model`, `$os_name`, `$os_version`, `$screen_width` x `$screen_height`, `$locale`, and `$timezone` in place of the user agent. A server SDK sends from the server's address, so its events share one visitor id unless the user agent differs. Events keep the time they happened, as PostHog computes it, so events that an app queued offline count on the day and in the visit when they happened. The SDK's `timestamp` is moved by the device's clock skew: the difference between the time the SDK sent the request (the `PostHog-Request-Timestamp` header or the body's `created_at` or `sent_at`) and the receive time. An `offset` counts back from the receive time. An event without a `timestamp`, more than 23 hours ahead, or older than 7 days (or the analytics retention, when it is shorter) gets the receive time. The visitor id still changes with the month of the receive time. `/flags` evaluates the site's feature flags (see below). `/array/<token>/config` answers the remote config that the SDKs fetch at start-up, so posthog-js keeps gzip on, loads feature flags only when the site has an active flag, and leaves autocapture, web vitals, surveys, and heatmaps off, and recordings too unless the site's error app stores replays (see below). Surveys, stored person properties, and recordings from the mobile SDKs are not supported.

PostHog's SDKs report errors as `$exception` events. To keep them, an editor picks an error app under **Send errors to** in **PostHog SDKs** on the site's **Settings** tab (`PUT /api/sites/{id}/posthog-errors` with `{"posthog_error_app_id": "<app id>"}`, or `null` to turn it off). The app must be in the site's workspace. The remote config then answers `autocaptureExceptions: true` and `errorTracking.autocaptureExceptions: true`, so posthog-js and the mobile SDKs report uncaught errors without code. Each event becomes an error event of that app and passes the app's rules: allowed domains, its rate limit, inbound filters, daily cap, spike protection, sampling, scrubbing, and retention. Nothing of it lands in analytics. `$exception_list` becomes the exceptions, the thrown error last as Sentry orders them, with their frames and `mechanism.handled`. `$exception_level` is the level, `$exception_fingerprint` the fingerprint, `distinct_id` the user id, `$app_version` the release, `$lib` the SDK, `$current_url` the request URL, and `$os`, `$browser`, and `$device_type` the contexts. `$session_id` is the `posthog_replay_id` tag, and without its dashes the `replayId` tag that links the session's replay. The frame `platform` sets the event platform (`javascript`, `node`, `java`, `dart`, or `cocoa` for `apple`). A frame's `chunk_id` is used as the debug id of its source map. An event that the app refuses is counted in the app's dropped events and does not fail the request: the SDK gets `200`, so it does not send the batch with its analytics again.

posthog-js records sessions with rrweb when the site names an error app that stores replays (**Store replays** in the app's **Session replay** panel). The remote config then answers `sessionRecording` with the endpoint `/s/` and console logs on, and no sample rate, minimum duration, or network capture. The config is cached for 5 minutes, so a change reaches pages within that time. posthog-js does not record with `cookieless_mode: "always"`. When the app stores replays, the **PostHog SDKs** panel shows a second snippet for consent:

```js
posthog.init("YOUR_PUBLIC_ID", {
  api_host: "https://owlee.example.com/api/posthog",
  cookieless_mode: "on_reject",
  opt_out_capturing_by_default: true,
})
posthog.opt_in_capturing()  // from the consent banner, when the visitor accepts
```

Until the visitor accepts, posthog-js sends cookieless analytics and records nothing. After `posthog.opt_in_capturing()`, it keeps its ids in a cookie and `localStorage` and records the session. `posthog.opt_out_capturing()` goes back to cookieless analytics.

posthog-js posts recordings to `/s/` under the same host, gzip as `text/plain`, one request for each session and window. The site's origin check and domain verification apply, then the app's replay rules: **Store replays**, allowed domains, inbound filters, the replay buckets, the daily byte cap, the hourly cap on new replays, the segment size cap, and retention. The `$session_id` without dashes is the replay id, each request is the next part of the replay, and the packed fields of posthog-js (`cv: "2024-10"`) are unpacked when they arrive, within `OWLEE_REPLAY_MAX_SEGMENT_BYTES`. The replay takes its page URLs from rrweb's page loads and posthog-js's page changes, the browser and OS from the `User-Agent`, and the user from `distinct_id`. A `$exception` of the session links to the replay, so its event shows **Watch replay**. A full bucket or cap answers `429`, a malformed recording `400`, and a site without such an app `200`, which drops the recording. posthog-js masks every input by default and Owlee keeps that default: keep `maskAllInputs` on, and add `maskTextSelector` or `blockSelector` for text that is personal. Nothing of a recording lands in analytics.

PostHog's SDKs send an app's logs as OTLP to `/i/v1/logs` under the same host, with the token as `Authorization: Bearer <token>` or `?token=`. Owlee stores them in the telemetry source that an editor picks in **Send logs to** in **PostHog SDKs** on the site's **Settings** tab (`PUT /api/sites/{id}/posthog-logs`, a source of the same workspace). Until then, and for an unknown token, the route answers `401`. Then `/api/posthog/i/v1/logs` works as `/otlp/v1/logs` for that source: protobuf or JSON, gzip with or without `Content-Encoding`, and the same answers, rate limits, body limit, daily cap, and filters. The site's public id is public, so anyone who has it can then write logs to the source. Deleting the source turns the route off. A Convex log stream (**PostHog Logs** or **PostHog Error Tracking**) takes the host `https://<owlee>/api/posthog` and the site's public id as its token. Convex checks the token once, when the stream is created, with `POST /decide` at the root of the host: Owlee answers `200` for a site's public id and `401` for a missing or unknown token, so a wrong token fails the new stream. `/api/posthog/decide` answers the same. Convex sends no `Origin`, so a **PostHog Error Tracking** stream also needs **Accept events without an Origin** on the site. Without it, Owlee refuses each batch with `403`, and Convex drops the batch while the stream stays active. Logs do not need it.

**Feature flags.** A site has feature flags for its PostHog SDKs (`isFeatureEnabled`, `getFeatureFlag`, `getFeatureFlagPayload`, `onFeatureFlags`). Editors manage them on the site's **Settings** tab, or with `GET` and `POST /api/sites/{id}/flags` and `PUT` and `DELETE /api/sites/{id}/flags/{flag_id}` and a token with the `flags` scopes:

```json
{
  "key": "new-checkout",
  "description": "",
  "active": true,
  "conditions": [
    {"properties": [{"key": "plan", "operator": "exact", "value": ["pro"]}], "rollout_percentage": 50, "variant": null}
  ],
  "variants": [{"key": "control", "rollout_percentage": 50}, {"key": "test", "rollout_percentage": 50}],
  "payloads": {"test": {"color": "green"}}
}
```

A key is unique in the site. A condition matches when every property matches the `person_properties` that the SDK sends and the distinct id falls in its `rollout_percentage` (null is 100). Conditions with a `variant` are tried first, then the others in order. The value of a match is the condition's variant, else the variant whose share holds the distinct id, else `true`. No match is `false`. The operators are `exact` and `is_not` (one value or a list, without case), `icontains` and `not_icontains`, `regex` and `not_regex` (RE2, so no look-around), `gt`, `gte`, `lt` and `lte` (numbers), and `is_set` and `is_not_set`. Owlee stores no persons, so a property the request does not send matches only `is_not_set`. Cohorts, group flags, and experience continuity are not supported.

`/flags` hashes the flag key and the distinct id as PostHog does, so a user gets the same value from Owlee and from PostHog. The answer has both the `flags` of the v2 API and the `featureFlags` and `featureFlagPayloads` of v1, leaves inactive flags out, and has `Cache-Control: no-store`. `flag_keys_to_evaluate` limits it to those keys. A missing `distinct_id` is `422`, and so is an unknown token. posthog-js in `cookieless_mode` sends the distinct id `$posthog_cookieless`, which becomes the visitor id of analytics, so a visitor keeps a value for the month. `/flags` takes the analytics rate limit of the client address but has no origin or domain check, as it stores nothing. `distinct_id` is never stored.

The SDKs send a `$feature_flag_called` event the first time the app reads a flag. Owlee counts it for the flag, its value, and its day, and stores no event. The flag shows these counts and the last call within the analytics retention. A key the site does not have is dropped.

Server SDKs can evaluate flags in the process with a personal API key. Give them an API token with `flags:read` as that key. They poll `/flags/definitions?token=<public id>` (or `/api/feature_flag/local_evaluation/`) under the same host, which answers every flag of the site in PostHog's format with an `ETag`. A token limited to projects sees only the sites of its projects.

```js
const client = new PostHog("YOUR_PUBLIC_ID", { host: "https://owlee.example.com/api/posthog", personalApiKey: "owl_..." })
```

Raw `insight_events` rows, including link clicks, older than `OWLEE_ANALYTICS_RETENTION_DAYS` (90) are deleted in batches, with their visits and per-day visitor ids. Daily rollups (`insight_daily`, `insight_link_daily`, and the dimension tables) stay, and those are what the overview reads. `insight_events(timestamp)` is indexed for the delete.

Visitor ids rotate monthly. A visit ends after 30 minutes of idle time. Set `OWLEE_PROXY_HOPS` when Owlee sits behind a reverse proxy (`1` for Traefik or Coolify, which is the default in `deploy/compose.yaml`; `2` when Cloudflare is also in front, which enables `cf-ipcountry` / `cf-region` / `cf-ipcity`). `0` ignores `X-Forwarded-For` and treats the proxy as the client, so every visitor shares one rate-limit bucket. `X-Forwarded-For` and the Cloudflare headers are read only when the TCP peer is in `OWLEE_TRUSTED_PROXIES` (comma-separated CIDRs; the default is loopback and private networks, `none` trusts no proxy, `0.0.0.0/0` is refused). A client that reaches the port directly cannot fake its address or location. Add the Cloudflare ranges only if Cloudflare connects to Owlee with no proxy between them. Point `OWLEE_GEOIP_PATH` at a MaxMind or DB-IP city `.mmdb` if you want country, region, and city without Cloudflare. DB-IP Lite data is published by [DB-IP](https://db-ip.com).

Login, registration, password reset, and setup share one limit per client IP (`OWLEE_LOGIN_RATE_IP_*`). Login also has a limit per account and client address (`OWLEE_LOGIN_RATE_ACCOUNT_*`, 5 at once and then 1 a minute), so wrong guesses from one address do not lock the owner out at another. Each attempt takes a token before the hash, and a successful login or a password reset gives them back. A second limit per account counts every address, at 5 times the rate and 20 times the burst, and caps guesses that come from many addresses. A wrong current password on the change-password form uses the limit per account and address. Both limits are checked before the password hash. A login with an unknown email still checks a hash, so the response time does not show which emails have an account. A full bucket answers `429` with `Retry-After`.

A request that runs longer than 60 seconds gets `408`. The server stops cleanly on Ctrl+C or SIGTERM (`docker stop`).

Short links redirect with `307` or `308` and `Cache-Control: no-store`. On Owlee's own hostname use `/go/{slug}`. On any other hostname that you added under **Links**, the path is the slug. `HEAD` requests and known bots follow the redirect and are not counted.

When public sharing is on, these routes need no session. Counts below the site's threshold are folded into **Other**:

```text
GET /api/public/sites/{slug}/overview?from=<unix>&to=<unix>
GET /api/public/sites/{slug}/{path|referrer|country|browser|os|device}
GET /api/public/links/{slug}/overview
GET /api/public/links/{slug}/{referrer|country|browser|os|device}
```

The matching pages are `/share/sites/{slug}` and `/share/links/{slug}`.
