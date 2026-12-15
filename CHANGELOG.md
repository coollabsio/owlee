# Changelog

`scripts/release.sh` writes the change files of `.changes/` into this file, see [RELEASE.md](RELEASE.md). The release
workflow takes the notes of a GitHub release from the section of its version.

## [Unreleased]

## [v0.1.0] - 2026-12-15

### Added

- A check builder, Docker, Compose and systemd setup snippets, and a live connection status to the `New agent` dialog
  - The dialog builds the agent config from the checks you enter and shows when the agent connects. Passwords stay a `<password>` placeholder that you replace on the host
- A monthly reminder for installation admins to sponsor Owlee
  - A card in the bottom corner links to GitHub Sponsors and other ways to support. Any choice hides it until the next calendar month in that browser
- Uptime monitoring, status pages, error tracking, logs, traces, web analytics and short links in one self-hosted binary
  - HTTP and TCP monitors, and agents that check Postgres, MySQL, Redis, HTTP and TCP targets in private networks. Repeated failures open an incident, and a later success resolves it
  - Public status pages with components, 90-day uptime bars, incidents and maintenance windows. A status page can have its own hostname, such as `status.example.com`, when a verified domain of the workspace covers it
  - Notifications by email, signed webhooks, Slack and Discord
  - Error tracking for the official Sentry SDKs, with source maps, ProGuard and R8 mappings for Android, session replay, spike protection and inbound filters
  - OpenTelemetry (OTLP/HTTP) logs with search and live tail, and traces with a span view
  - Cookieless web analytics with Core Web Vitals, and short links on your own verified domains
  - Custom hostnames work with Caddy on-demand TLS through `GET /api/tls-allowed`, or with Traefik through the HTTP provider endpoint `GET /api/traefik` (`OWLEE_TRAEFIK_TOKEN`, `OWLEE_TRAEFIK_UPSTREAM`)
  - A PostHog-compatible intake at `/api/posthog`: PostHog SDKs for web, mobile apps and servers send events to an analytics site, and their errors, logs and posthog-js recordings to the error app and telemetry source that the site names. `POST /decide` checks a project token with `401` for an unknown token, also at the root of the host for clients that drop the host's path
  - Feature flags for PostHog SDKs at `/api/posthog/flags`, with release conditions on person properties, a rollout percentage, variants and JSON payloads, managed in the API, MCP and the site's `Settings` tab. Flags use PostHog's bucketing, so SDKs get the same values as from PostHog, and server SDKs can poll `/api/posthog/flags/definitions` with a `flags:read` token to evaluate locally [#76](https://github.com/coollabsio/owlee/issues/76)
  - Workspaces, invitations, an audit log, API tokens with `read`, `write`, `delete` and `admin` access per product, an MCP server whose three tools search and run the API operations, and an OpenAPI description
  - SQLite by default, or Postgres. `owlee backup` copies the database while Owlee runs. An S3 bucket in `Admin > Storage` or in `OWLEE_S3_*` can hold replays and source maps
  - `Admin > Users` shows the accounts with their workspaces and last activity
  - An update notice tells installation admins about a new release. Owlee asks the coolLabs CDN at most once a day, and `OWLEE_UPDATE_CHECK=false` turns the check off

### Changed

- Help text under page and card titles to an info icon next to the title
  - The text opens on hover, keyboard focus or a tap. Counts, dates and other facts about the item stay under the title

[?12l[?25h
