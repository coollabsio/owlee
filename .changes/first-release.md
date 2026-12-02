---
type: added
---
Uptime monitoring, status pages, error tracking, logs, traces, web analytics and short links in one self-hosted binary

- HTTP and TCP monitors, and agents that check Postgres, MySQL, Redis, HTTP and TCP targets in private networks. Repeated failures open an incident, and a later success resolves it
- Public status pages with components, 90-day uptime bars, incidents and maintenance windows
- Notifications by email, signed webhooks, Slack and Discord
- Error tracking for the official Sentry SDKs, with source maps, session replay, spike protection and inbound filters
- OpenTelemetry (OTLP/HTTP) logs with search and live tail, and traces with a span view
- Cookieless web analytics with Core Web Vitals, and short links on your own verified domains
- Workspaces, invitations, scoped API tokens, an MCP server and an OpenAPI description
- SQLite by default, or Postgres. `owlee backup` copies the database while Owlee runs
