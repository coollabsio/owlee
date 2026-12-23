# Using Owlee

## Monitors

An `https://` monitor fails when the TLS certificate is not valid, for example expired, self-signed, or for a different hostname. To get an alert before the certificate expires, set `Certificate expiry` to a number of days. The check then fails when fewer days are left, and Owlee opens an incident and notifies your channels. With the API, add the assertion `{"type": "certificate", "compare": "gte", "target": 14}`. Owlee checks the certificate of the last response, after redirects.

When a check cannot connect, Owlee first tries to reach `1.1.1.1:443`, `8.8.8.8:443` and `9.9.9.9:443`. If none of them answer, the Owlee host has no network, so Owlee does not record the check and sends no alert. If the host cannot reach the internet by design, set hosts that it can always reach, or turn the check off:

```bash
export OWLEE_CONNECTIVITY_TARGETS=10.0.0.1:53,10.0.0.2:53   # or "off"
```

In production, monitors that the server runs refuse loopback, private, link-local, and cloud metadata addresses, and no setting changes this. To check `localhost`, a Docker service name, or another target on a private network, use an [agent](#agents).

### Heartbeats

A heartbeat monitor waits for a ping from a job, such as a backup or a queue worker. Create one, copy its ping URL, and call it when the job ends:

```bash
0 3 * * * /usr/local/bin/backup.sh; curl -fsS -m 10 --retry 5 "https://owlee.example.com/api/heartbeat/<token>?status=$?"
```

- `status` is the exit code of the job, `ok` or `fail`. Without it, the ping is a success. `GET`, `HEAD` and `POST` work.
- Owlee expects a ping each interval or at each time of the crontab, in the time zone that you set, plus the grace period (5 minutes by default). A late ping or a failure opens an incident and notifies your channels. The next good ping resolves it.
- The monitor stays pending until its first ping, so you can create it before you change the job. A paused monitor ignores pings.
- A monitor accepts 10 pings per minute. Owlee answers `429` over that.
- A person with the ping URL can report results for the monitor, but cannot read anything. `Rotate URL` makes a new one, and the old one stops working.

Sentry SDKs can send cron check-ins. Turn on `Accept cron check-ins` for the error app first. It is off by default, because the DSN key is public in browser code, and a person who has it could then create monitors and report results.

- A check-in goes to the heartbeat monitor with the same slug and environment in the project of the app. A check-in without an environment is `production`.
- A check-in with a `monitor_config` creates an unknown monitor and updates the schedule of a known one. Check-ins create at most 100 heartbeat monitors in a project.
- After an `in_progress` check-in, the run may take the maximum run time (30 minutes by default) before it counts as failed.

## Status pages

A status page is public at `/status/{slug}`. It can also have a custom hostname, such as `status.example.com`, set in the page editor or in the `hostname` field of the API. That hostname serves the page at `/`. Other paths on it return `404`, and the dashboard stays on Owlee's own hostname.

In production the hostname serves the page only after a verified domain of the workspace covers it ([Analytics](#analytics)). A draft page serves nothing. Point the hostname at the Owlee server in DNS, and let your reverse proxy route it to Owlee and hold its TLS certificate. Caddy ([Custom hostnames with on-demand TLS](install.md#custom-hostnames-with-on-demand-tls)) and Traefik ([Custom hostnames with Traefik](install.md#custom-hostnames-with-traefik)) can do this for every custom hostname with one setup.

## Notifications

Email delivery needs SMTP. Without it, each email send is recorded as skipped:

```bash
export OWLEE_SMTP_HOST=smtp.example.com
export OWLEE_SMTP_PORT=587
export OWLEE_SMTP_FROM=status@example.com
```

Webhook channels can set a secret. The body is posted as JSON with `X-Owlee-Signature: sha256=<hmac-sha256>`.

Telegram channels send through a bot:

1. Create a bot with [@BotFather](https://t.me/BotFather) and copy its token.
2. Add the bot to the group or channel. In a channel, make it an admin.
3. Find the chat ID. A group ID is a negative number. A public channel can use `@channelname`. For a forum topic in a supergroup, also set the message thread ID.
4. Use `Send test` on the channel. A wrong chat ID, or a bot that is not in the chat, shows in the delivery error.

ntfy channels publish to `https://ntfy.sh` or to your own ntfy server:

1. Enter the server URL and a topic. On `ntfy.sh`, anyone who knows the topic name can read it, so use a name that is hard to guess, or protect the topic.
2. If the topic is protected, enter an access token (`tk_...`). Owlee sends it as `Authorization: Bearer`. When you change the server URL, enter the token again.
3. Use `Send test` on the channel. A wrong token or topic access rules, or a wrong server URL, shows in the delivery error.

Down alerts have the urgent priority, new and regressed errors and incident updates have the high priority, and the other alerts have the default priority. A tap on the notification opens the issue or the monitor in Owlee.

In production, webhook, Slack, Discord, and ntfy channels refuse private and other non-public addresses. To send to a receiver on your own network, set `OWLEE_ALLOW_PRIVATE_WEBHOOKS=true`.

## Agents

An agent checks targets that the Owlee server cannot reach, for example a database on a private Docker network or a host in a VPC. It is the same binary, started on the target server or in the same network. It makes only outbound HTTPS requests to the server, so you do not open a port into the private network.

The checks live on the agent host, in environment variables or a config file. The server cannot add or change them, and passwords never leave the host.

1. In the web app, open Agents and create an agent. Copy the token, which is shown once. The dialog builds the Docker, Compose, or Linux (systemd) setup from the checks that you enter, and shows when the agent connects.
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

   Attach the container to the network of the targets. Without Docker, download the static Linux binary and check it:

   ```bash
   base=https://github.com/coollabsio/owlee/releases/latest/download
   curl -fsSL -O "$base/owlee-$(uname -m)-linux" -O "$base/SHA256SUMS"
   sha256sum -c --ignore-missing SHA256SUMS
   mv "owlee-$(uname -m)-linux" owlee && chmod +x owlee
   ```

   Set the same variables, and run `./owlee agent --server https://status.example.com --token <token>`.

   | Key | Types | Default |
   |---|---|---|
   | `name`, `type` (`http`, `tcp`, `postgres`, `mysql`, `redis`), `target` (a URL for http) | all | required |
   | `interval` (seconds, 15 or more), `timeout` (seconds), `failure_threshold` | all | 60, 10, 3 |
   | `degraded_after_ms` | all | none |
   | `user`, `password` (env only), `password_env`, `database` | postgres, mysql (`user` required); redis (`user` and password optional) | none |
   | `expected_status`, `body_contains` | http | 2xx, none |
   | `certificate_days` (the check fails when fewer days are left before the TLS certificate expires) | http with an `https://` target | none |

   A `postgres` or `mysql` check logs in and runs `SELECT 1`. A `redis` check sends `AUTH` when a password is set, then `PING`. Redis over TLS is not supported.
3. Optional: put checks in a TOML file instead, and pass it with `--config` or `OWLEE_AGENT_CONFIG`. The agent uses the checks from the file and from the environment together.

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

When the agent starts, the server creates a monitor for each new check name, updates the existing ones, and pauses the monitors of removed checks. To change a check, change the config and restart the agent. In the dashboard you can pause, resume, and delete agent monitors, and add them to status pages, but not edit them.

An agent shows as offline after 30 seconds without a heartbeat. After 2 minutes, each of its active monitors goes down, and Owlee opens an incident that names the agent and notifies your channels. When the agent reports again, the incident is resolved. You cannot delete an agent while it has monitors.

## API tokens and MCP

An API token lets a script or an AI tool (Claude Code, Cursor) read and triage errors as you. Create one in Settings > API & MCP. The token is shown once. It belongs to you in one workspace and can expire after 7, 30, 90, or 365 days, or never. In the same list you can revoke, rotate, or pause a token.

| Scope | Allows |
|---|---|
| `errors:read` | `GET` on the error apps, issues, and events |
| `errors:write` | changing them, for example an issue status |
| `errors:delete` | `DELETE`, for example an error app |
| `errors:admin` | rotating the DSN key and changing the allowed domains and inbound filters of an app |

The `agents`, `insights`, and `sources` scopes also have `admin`. Only `admin` rotates an agent or telemetry source token, makes site or link stats public, changes whether a site accepts events without an `Origin` header, and resets the stats of a site.

A workspace member can create read tokens only, and a token never does more than your current role allows. A token cannot create other tokens. A missing scope answers `403 missing_scope`, and an unknown, revoked, paused, or expired token answers `401`.

By default a token reaches every project and error app in its workspace. You can limit it to a list of projects and error apps. A listed project includes all of its apps, also apps created later.

Send the token as a bearer token:

```bash
curl -H "Authorization: Bearer $OWLEE_TOKEN" "https://owlee.example.com/api/error-issues?status=unresolved"
```

The OpenAPI 3.1 document of the token API is at `<origin>/api/v1/openapi.json`. Each operation names the scope it needs in `x-required-scope`.

The MCP endpoint is `<origin>/api/mcp` (Streamable HTTP). It takes the same bearer token. It has three tools: `search_operations` finds the API operations for a task, `read_operation` runs an operation that only reads, and `write_operation` runs one that creates, changes, or deletes. Claude Code:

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

Owlee has no SDK of its own. It accepts the Sentry SDKs for errors and replays, the PostHog SDKs for analytics, errors, web replays, and logs, and OpenTelemetry for logs and traces.

| App | Analytics | Errors | Replays | Logs and traces |
| --- | --- | --- | --- | --- |
| Website | [`/data.js`](#analytics) | Sentry browser SDK | Sentry browser SDK | - |
| Web app | `/data.js` or [posthog-js](#posthog-sdks) | Sentry browser SDK or posthog-js | Sentry browser SDK or posthog-js | OpenTelemetry, or posthog-js for logs |
| Mobile app | [PostHog mobile SDK](#posthog-sdks) | PostHog mobile SDK or Sentry mobile SDK | Not supported | PostHog mobile SDK for logs, or OpenTelemetry |
| Server | PostHog server SDK | Sentry server SDK or posthog-node | - | OpenTelemetry SDK or Collector |

- From the Sentry SDKs, Owlee stores errors, browser replays, and cron check-ins. It ignores transactions and spans, logs, user feedback, sessions, and attachments, and still answers `200`. Send traces and logs with OpenTelemetry. Check-ins feed [heartbeat monitors](#heartbeats) when the app accepts them.
- Owlee reads ProGuard and R8 mappings, but not dSYMs, so frames of a stripped iOS build show addresses only.
- If you use both a Sentry and a PostHog SDK, turn on error capture in one of them only, or each error is stored twice.

## Errors

Issues is the feed of grouped errors. A new event reopens a resolved issue. Apps shows the DSN of each error app:

```text
https://<public_key>@owlee.example.com/<project_id>
```

Set it as the DSN of a Sentry SDK. `examples/` has PHP, JavaScript, and Rust programs that read `SENTRY_DSN`.

Each issue counts every event, but keeps the full payload only of the first `OWLEE_ERROR_KEEP_FIRST` events (5), then one per `OWLEE_ERROR_SAMPLE_WINDOW_SECS` (1 hour). Events are deleted after `OWLEE_ERROR_RETENTION_DAYS` (30). Values under secret-looking keys, credentials, tokens, private keys, and card numbers are replaced with `[Filtered]`.

An error app accepts 100,000 events per UTC day by default. The root user changes this under Admin > Ingest quotas, and an app can set its own cap. Over a rate limit or the daily cap, Owlee answers `429`, and Sentry SDKs back off. The DSN key is public in browser code, so rotate it if someone else uses up your quota. The daily cap panel of an app shows how many events were stored and dropped since the server started, and why.

The Ingest protection panel of an app has three settings:

- Allowed domains. One host per line. A host also allows its subdomains, `*` allows every origin, and empty allows every origin. Requests without `Origin` or `Referer`, as server SDKs send them, always pass.
- Inbound filters. A matching event is dropped and does not count against the daily cap. Browser extension errors and web crawlers are filtered for a new app. Localhost and legacy browsers are not.
- Spike protection. On for a new app. It limits the events stored in one UTC hour to the larger of the daily cap / 24 and a limit from the counts of the last week. Events over it answer `429` until the next hour.

React Native with Hermes: upload the composed source map that the release build writes (`index.android.bundle.map`) with `sentry-cli react-native gradle`, as the @sentry/react-native Gradle step does. posthog-react-native writes its debug id as `chunkId`, so copy it to `debug_id` in the map before the upload.

ProGuard and R8 mappings: upload the mapping of each Android release build with `sentry-cli proguard upload --org owlee --project <app slug> app/build/outputs/mapping/release/mapping.txt`, or with the Sentry Android Gradle plugin and `autoUploadProguardMapping`. Set `SENTRY_URL` to Owlee's origin and `SENTRY_AUTH_TOKEN` to a token with `sourcemaps:write`. Events then show the original class, method, file, and line of each Java frame. Events that arrived before their mapping stay obfuscated. `posthog-cli proguard upload` is not supported.

### Session replay

The Sentry browser SDK records the page when you add `Sentry.replayIntegration()` and set `replaysSessionSampleRate` or `replaysOnErrorSampleRate`. It sends the replays to the same DSN. Owlee stores them only after an editor turns on `Store replays` in the Session replay panel of the app. Until then, the SDK is told to stop sending them. posthog-js recordings of a site that names the app are replays of the app too ([PostHog SDKs](#posthog-sdks)).

- Errors > Replays lists the replays of all apps. The replay page plays a replay and marks its errors on a timeline. An error event that has a replay shows `Watch replay`.
- Allowed domains and inbound filters apply to replays. Each app also has a daily byte cap and a cap on new replays per UTC hour (512 MiB and 1,000 by default). A replay over a limit is dropped, and an error event in the same envelope is still stored.
- Replays are deleted 14 days after their last part arrived (`OWLEE_REPLAY_RETENTION_DAYS`).
- Recorded scripts never run in the player, and stylesheets and fonts that the SDK could not copy into the recording do not load.
- An API token needs `replays:read` to download a recording.

## Logs

Create a telemetry source in a project. Owlee shows its token once. Point an OpenTelemetry SDK or the OpenTelemetry Collector at it:

```bash
OTEL_EXPORTER_OTLP_ENDPOINT=https://owlee.example.com/otlp
OTEL_EXPORTER_OTLP_HEADERS="Authorization=Bearer <token>"
```

- Owlee accepts OTLP/HTTP on `/otlp/v1/logs`, `/otlp/v1/traces`, and `/otlp/v1/metrics`, in protobuf or JSON, optionally gzip. gRPC is not supported. Metrics are not stored.
- Each source stores up to 1,000,000 log records per UTC day (`OWLEE_LOG_DAILY_QUOTA`), or its own cap. Over the cap, Owlee answers `429` until 00:00 UTC.
- A record keeps at most 64 attributes and a body of 16 KiB. Secrets are filtered as for errors.
- Logs are deleted after 7 days (`OWLEE_LOG_RETENTION_DAYS`).
- PostHog's SDKs can send logs to a source through a site: see [PostHog SDKs](#posthog-sdks).

The search box takes text such as `timeout` or `"connection reset"`, `service:`, `env:`, `host:`, `trace:`, `level:error` or `level:>=warn`, an attribute such as `http.route:/checkout`, and `-` before a term for "not". Terms are joined with AND. A search covers at most 7 days. Live tail shows new rows every 2 seconds.

### Traces

- `/otlp/v1/traces` stores spans. Each source stores up to 1,000,000 spans per UTC day (`OWLEE_SPAN_DAILY_QUOTA`).
- Root spans and server or consumer spans make the service numbers: requests, errors, and p50, p95, and p99 latency per minute. The operation is `METHOD /route` when the span has `http.route`, else the span name.
- Spans are deleted after 7 days (`OWLEE_TRACE_RETENTION_DAYS`). The service numbers stay for 90 days (`OWLEE_ROLLUP_RETENTION_DAYS`).
- The trace list takes the log search terms (`level:` excepted) plus `duration:>500ms` (also `>=`, `<`, `<=`, with `us`, `ms`, or `s`), `status:error`, `ok`, or `unset`, and `kind:server`, `client`, `producer`, `consumer`, or `internal`.
- The trace page shows the spans, the logs with the same trace id, and the error events of the trace. An error event shows `View trace` when spans of its trace are stored.

## Analytics

Add a site in Sites, then paste the snippet from Tracker:

```html
<script defer src="https://owlee.example.com/data.js" data-site="YOUR_PUBLIC_ID"></script>
```

The script sends no cookies. `window.owleeEvent(name, data)` records a custom event. Known bots are not counted.

Events are accepted only from the site domain, its subdomains, or a link domain attached to the site. In production a new site gets `403` until you add the TXT record shown on the site (`_owlee-verify.example.com` TXT `owlee-verify=<token>`) and press Verify. Download zone file saves the records as a BIND zone file, which most DNS hosts can import. Owlee checks verified domains again every hour and clears the flag when the token is gone.

A site accepts 1,000,000 events per UTC day by default. The root user changes this under Admin > Ingest quotas, and a site can set its own cap. Each dimension, such as path or referrer, keeps at most 1,000 distinct values per day. Others are counted as `(other)`. The quota panel of a site shows how many events were stored and dropped since the server started, and why.

Visitor ids rotate monthly, and a visit ends after 30 minutes of idle time. Raw events are deleted after 90 days (`OWLEE_ANALYTICS_RETENTION_DAYS`), and the daily totals stay. Behind a reverse proxy, set `OWLEE_PROXY_HOPS` ([Reverse proxy and TLS](install.md#reverse-proxy-and-tls)). For country, region, and city without Cloudflare, point `OWLEE_GEOIP_PATH` at a MaxMind or DB-IP city `.mmdb` file.

When public sharing is on, the pages `/share/sites/{slug}` and `/share/links/{slug}` and these routes need no session. Counts below the site's threshold are folded into Other:

```text
GET /api/public/sites/{slug}/overview?from=<unix>&to=<unix>
GET /api/public/sites/{slug}/{path|referrer|country|browser|os|device}
GET /api/public/links/{slug}/overview
GET /api/public/links/{slug}/{referrer|country|browser|os|device}
```

### PostHog SDKs

PostHog's SDKs can send analytics to a site. Use the site's public id as the project token and `https://owlee.example.com/api/posthog` as the host (shown on the site's Settings tab):

```js
posthog.init("YOUR_PUBLIC_ID", { api_host: "https://owlee.example.com/api/posthog", cookieless_mode: "always" })
```

PostHog's HTML snippet works with that host too. Events pass the same checks as `/data.js`.

- `$pageview` is a page view, and `$screen` is a page view with `$screen_name` as the path.
- `$web_vitals` gives LCP, INP, CLS, and FCP.
- An event without the `$` prefix is a custom event, and its properties without the `$` prefix are its data.
- `$exception` goes to the site's error app, if it names one (see below).
- Other `$` events, `Application Opened`, `Application Backgrounded`, and `distinct_id` are ignored.

Mobile apps and servers send no `Origin`, so the site refuses them until an editor turns on `Accept events without an Origin` in PostHog SDKs on the site's Settings tab. Events that an app queued offline count at the time they happened, up to 7 days back. Surveys, person properties, and recordings from the mobile SDKs are not supported.

Errors: to keep PostHog's `$exception` events, an editor picks an error app under `Send errors to` in PostHog SDKs on the site's Settings tab. The app must be in the site's workspace. posthog-js and the mobile SDKs then report uncaught errors without code. Each event becomes an error event of that app and follows the app's rules.

Replays: posthog-js records sessions when the site names an error app that stores replays (`Store replays` in the app's Session replay panel). A change reaches pages within 5 minutes. posthog-js does not record with `cookieless_mode: "always"`, so the PostHog SDKs panel shows a second snippet for consent:

```js
posthog.init("YOUR_PUBLIC_ID", {
  api_host: "https://owlee.example.com/api/posthog",
  cookieless_mode: "on_reject",
  opt_out_capturing_by_default: true,
})
posthog.opt_in_capturing()  // from the consent banner, when the visitor accepts
```

Until the visitor accepts, posthog-js sends cookieless analytics and records nothing. After `posthog.opt_in_capturing()`, it keeps its ids in a cookie and `localStorage` and records the session. `posthog.opt_out_capturing()` goes back to cookieless analytics. posthog-js masks every input by default: keep `maskAllInputs` on, and add `maskTextSelector` or `blockSelector` for personal text. An error of the session links to its replay.

Logs: PostHog's SDKs send logs to `/i/v1/logs` under the same host. Owlee stores them in the telemetry source that an editor picks in `Send logs to` in PostHog SDKs on the site's Settings tab. Until then, the route answers `401`. The site's public id is public, so anyone who has it can then write logs to the source. A Convex log stream (PostHog Logs or PostHog Error Tracking) takes the host `https://<owlee>/api/posthog` and the site's public id as its token. A PostHog Error Tracking stream also needs `Accept events without an Origin` on the site.

### Feature flags

A site has feature flags for its PostHog SDKs (`isFeatureEnabled`, `getFeatureFlag`, `getFeatureFlagPayload`, `onFeatureFlags`). Editors manage them on the site's Settings tab, or with `GET` and `POST /api/sites/{id}/flags` and `PUT` and `DELETE /api/sites/{id}/flags/{flag_id}` and a token with the `flags` scopes:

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

A condition matches when every property matches the `person_properties` that the SDK sends and the distinct id falls in its `rollout_percentage` (null is 100). Conditions with a `variant` are tried first, then the others in order. The value of a match is the condition's variant, else the variant whose share holds the distinct id, else `true`. No match is `false`. The operators are `exact` and `is_not`, `icontains` and `not_icontains`, `regex` and `not_regex` (RE2), `gt`, `gte`, `lt` and `lte`, and `is_set` and `is_not_set`. Owlee stores no persons, so a property that the request does not send matches only `is_not_set`. Cohorts, group flags, and experience continuity are not supported.

A user gets the same value from Owlee as from PostHog. Each flag shows how often the app read it, and with which value.

Server SDKs can evaluate flags in the process. Give them an API token with `flags:read` as the personal API key:

```js
const client = new PostHog("YOUR_PUBLIC_ID", { host: "https://owlee.example.com/api/posthog", personalApiKey: "owl_..." })
```

## Short links

Short links redirect with `307` or `308`. On Owlee's own hostname, use `/go/{slug}`. On another hostname that you added under Links, the path is the slug. In production a link hostname redirects only after its TXT record is verified, as for a [site](#analytics), and its zone file also has the CNAME record to Owlee. A slug cannot start with a path that Owlee uses, such as `api`. Bots and `HEAD` requests are not counted, and one address counts at most 30 clicks a minute.
