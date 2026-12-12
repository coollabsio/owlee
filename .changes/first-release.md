---
type: added
---
Uptime monitoring, status pages, error tracking, logs, traces, web analytics and short links in one self-hosted binary

- HTTP and TCP monitors, and agents that check Postgres, MySQL, Redis, HTTP and TCP targets in private networks. Repeated failures open an incident, and a later success resolves it
- Public status pages with components, 90-day uptime bars, incidents and maintenance windows. A status page can have its own hostname, such as `status.example.com`, when a verified domain of the workspace covers it
- Notifications by email, signed webhooks, Slack and Discord
- Error tracking for the official Sentry SDKs, with source maps, ProGuard and R8 mappings for Android, session replay, spike protection and inbound filters
- OpenTelemetry (OTLP/HTTP) logs with search and live tail, and traces with a span view
- Cookieless web analytics with Core Web Vitals, and short links on your own verified domains
- Custom hostnames work with Caddy on-demand TLS through `GET /api/tls-allowed`, or with Traefik through the HTTP provider endpoint `GET /api/traefik` (`OWLEE_TRAEFIK_TOKEN`, `OWLEE_TRAEFIK_UPSTREAM`)
- A PostHog-compatible intake at `/api/posthog`: PostHog SDKs for web, mobile apps and servers send events to an analytics site, and their errors, logs and posthog-js recordings to the error app and telemetry source that the site names. `POST /decide` checks a project token with `401` for an unknown token, also at the root of the host for clients that drop the host's path
- Workspaces, invitations, an audit log, scoped API tokens, an MCP server whose three tools search and run the API operations, and an OpenAPI description
- SQLite by default, or Postgres. `owlee backup` copies the database while Owlee runs. An S3 bucket in `Admin > Storage` or in `OWLEE_S3_*` can hold replays and source maps
- `Admin > Users` shows the accounts with their workspaces and last activity
- An update notice tells installation admins about a new release. Owlee asks the coolLabs CDN at most once a day, and `OWLEE_UPDATE_CHECK=false` turns the check off
