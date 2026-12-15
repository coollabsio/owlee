# Owlee

Owlee is a self-hosted uptime monitor, status page, incident desk, error tracker, log and trace store, cookieless web analytics tool, and link shortener from [coolLabs](https://github.com/coollabsio), the team behind [Coolify](https://github.com/coollabsio/coolify). One Go binary serves the API, runs the checks, and hosts the React app. SQLite is the default database. Postgres is the same schema and the same queries, selected with a URL.

> [!WARNING]
> Owlee is early software, and 0.1.0 is its first release. Do not use it for systems where a failure can cause a large financial loss. From 0.1.0 on, each release migrates the database forward when it starts. There is no downgrade. A binary refuses to start on a database that a newer release migrated. Back up before you upgrade, and pin a version tag such as `ghcr.io/coollabsio/owlee:0.1.0` instead of `latest`. The API and the configuration can still change between releases. [Upgrading](docs/install.md#upgrading) has the steps.

![Dashboard](docs/screenshots/dashboard.png)

![Public status page](docs/screenshots/status-page.png)

## What it does

- HTTP and TCP monitors with an interval, a timeout, an expected status, a body assertion, and a latency line that marks a check degraded.
- A scheduler in the API process. Repeated failures move a monitor to down and open an incident. A later success resolves that automatic incident.
- Public status pages on a slug (`/status/coollabs`) or on your own hostname (`status.example.com`), with components, 90-day uptime bars, and a banner.
- Incidents with the OpenStatus timeline: investigating, identified, monitoring, resolved.
- Maintenance windows. Checks inside a window are stored and are not counted as downtime.
- Notifications. Email (SMTP), signed webhooks, Slack and Discord.
- Agents for private networks. An agent runs checks on targets that only a VPC or Docker network can reach, such as an internal database.
- Cookieless web analytics. A site gets a public id and a `/data.js` snippet. Page views, custom events, and Core Web Vitals are grouped without cookies. PostHog's SDKs for web, mobile, and servers can send events too. The client address is hashed into a visitor id and is not stored.
- A link shortener. Links live on a hostname you add, and also at `/go/{slug}` on this server, with click counts, referrers, and an optional public page.
- Error tracking. Create an error app, copy its Sentry DSN, and point an official Sentry SDK at it. Issues group on a fingerprint, with a short id such as `CHECKOUT-1`, stack traces, breadcrumbs, tags, and the raw event.
- Session replay. An error app stores the replays that the Sentry browser SDK records, plays them back, and links them to error events. Replays are off for each app until an editor turns them on.
- Mobile error tracking. Upload ProGuard and R8 mappings, and the Java frames of a shrunk Android build are readable.
- Logs. A telemetry source receives OpenTelemetry (OTLP/HTTP) logs. Search and filter them, follow a live tail, and open the logs of an error's trace.
- Traces. A telemetry source receives OTLP traces. Owlee shows a service list and a span waterfall, and links a trace to its error issue.
- A PostHog-compatible intake at `/api/posthog`. PostHog's SDKs send analytics, errors, logs, and posthog-js recordings, which are stored as replays, and get the site's feature flags, evaluated as PostHog evaluates them.
- Feature flags for PostHog SDKs, with release conditions on person properties, a rollout percentage, variants, and JSON payloads.
- Custom hostnames with automatic TLS. Caddy asks `GET /api/tls-allowed`, and Traefik reads the HTTP provider endpoint `GET /api/traefik`.
- Workspaces, invitations, and an audit log.
- API tokens with `read`, `write`, `delete`, and `admin` access per product, an MCP server, and an OpenAPI description.
- `owlee backup` copies the database while Owlee runs. An S3 bucket can hold replays and source maps.
- An update notice tells installation admins about a new release. Turn it off with `OWLEE_UPDATE_CHECK=false`.

## Planned

This feature is not built yet. The idea for metrics, logs, and traces comes from [DataCat](https://github.com/replit/datacat). Their design is in [docs/specs/2026-11-19-observability-design.md](docs/specs/2026-11-19-observability-design.md).

- Metrics. Receive OpenTelemetry (OTLP/HTTP) metrics, show charts, and alert when a value crosses a line.

## Quick start

```bash
export OWLEE_APP_KEY="$(openssl rand -base64 32)"   # once; store it with your backups
docker run -d --name owlee --restart unless-stopped -p 127.0.0.1:8080:8080 -v owlee-data:/var/lib/owlee \
  -e OWLEE_APP_KEY="$OWLEE_APP_KEY" \
  -e OWLEE_PUBLIC_ORIGIN=https://status.example.com \
  -e OWLEE_PROXY_HOPS=1 \
  ghcr.io/coollabsio/owlee:0.1.0
```

On a fresh volume the container prints `Initial setup URL` to stderr. Read it from the container logs (`docker logs owlee`), open it in a browser, and create the owner. An `https://` origin means a TLS proxy in front of Owlee, see [Reverse proxy and TLS](docs/install.md#reverse-proxy-and-tls).

On Coolify, deploy the image `ghcr.io/coollabsio/owlee:0.1.0`. With `deploy/compose.yaml`, set `OWLEE_IMAGE` to the image.

## Documentation

- [Install and run](docs/install.md): Docker, Compose, reverse proxy and TLS, Postgres, first-run setup, backups, upgrading
- [Configuration](docs/configuration.md): the environment variables
- [Using Owlee](docs/usage.md): monitors, notifications, agents, API tokens and MCP, SDKs, errors, session replay, logs, traces, analytics
- [Development](docs/development.md): run from source, `scripts/dev`, tests, migrations, layout
- [Releases](RELEASE.md): how a version is released, and how to verify its binaries and image

## Privacy

[PRIVACY.md](PRIVACY.md) lists what Owlee stores, how long it keeps it, and how to answer access and erasure requests.

## Attribution

Cookieless analytics and the link shortener reimplement [Beacon](https://github.com/ShadowArcanist/beacons) by ShadowArcanist, which is MIT licensed. Copyright (c) 2026 ShadowArcanist. The tracker in `internal/insights/tracker.js` is wire-compatible with Beacon's tracker and also defines `window.owleeEvent`. See [NOTICE](NOTICE).

## License

Apache-2.0. See [LICENSE](LICENSE). [NOTICE](NOTICE) names the third-party code that Owlee bundles: the tracker, posthog-js, and the replay player. [THIRD_PARTY_LICENSES](THIRD_PARTY_LICENSES) has the license texts of the Go modules compiled into the binary and of the packages bundled into the web app. The Docker image has the three files in `/usr/share/doc/owlee/`, and each GitHub release has them as assets.
