# Go rewrite: external contract

> Note (2026-12-04): Owlee is now a Go server. The Rust code that this spec names (`crates/`, `apps/server`, sqlx, axum) is removed. Read the spec as a record of the decisions. The Go packages are in `internal/`.

Owlee changes from Rust (axum + sqlx) to Go. The live deployment upgrades when it deploys a new Docker image on the same volume. Thus the Go binary must be a drop-in replacement: the same routes, bytes on the wire, bytes in the database, CLI, env vars, and image layout.

This document is the reference for the foundation agent and the domain workers. It records what the Rust code does now. It does not propose changes. Each fact has a `file:line` reference into the Rust code. Paths are relative to the repository root, except in the route table (section 1), where they are relative to `apps/server/src/`.

If this document and the Rust code disagree, the Rust code is correct. Fix this document.

## Decisions

| # | Decision | Why |
|---|---|---|
| D1 | One Go module at the repo root, `github.com/coollabsio/owlee`. Rust stays until cutover. | Rust deletion later leaves a clean tree. |
| D2 | Layout: `cmd/owlee`, `internal/platform`, `internal/server` (app state, middleware, router wiring), one package per domain, `conformance/`. | Each worker owns one directory. No shared write targets. |
| D3 | Keep the SQL text and the migrations byte for byte. No schema changes during the rewrite. | Rollback is "deploy the old tag". |
| D4 | Foundation first (one agent), then domain workers in parallel. Workers must not edit `go.mod`, `internal/platform`, or `internal/server`. | Separate before serializing shared state. |
| D5 | Conformance suite is black-box HTTP against `OWLEE_BIN`, and it is green on Rust before it judges Go. | Old value vs new value. |
| D6 | No git worktrees, no commits by agents. All work on the current checkout, disjoint directories. | Jean policy. |
| D7 | Cutover = deploy the new Docker image on the same volume. No proxy, never two processes on one SQLite file. | User decision, 2026-11-25. |
| D8 | Domain packages: `accounts` (auth, setup, admin, workspaces, members, projects, invitations, API tokens), `status` (monitors, agents, pages, incidents, maintenances, notifications, overview), `insights`, `errortrack` (errors and replay), `telemetry`, `ops` (health, meta, dashboard, MCP, OpenAPI, retention, backup). | The route table names one owner for each route. |

## 1. Route inventory

The script `/tmp/claude-0/-root-devel-owlee/05df9937-701d-48ff-88b5-21163531f782/scratchpad/routes.py` builds this table from the router source. Run `python3 -I routes.py /root/devel/owlee/apps/server/src`. The scratchpad is temporary. Copy the script into `conformance/` if you need it later.

Router assembly is in `apps/server/src/routes.rs:46-143`. The order of layers is important:

| Group | Prefix | Layers | Ref |
|---|---|---|---|
| Cookie API, non-product | `/api` | `deny_tokens` (any `Bearer owl_` gives 403 `token_not_allowed`), then `same_origin` | `routes.rs:47-115`, `api_tokens.rs:132-138` |
| Product routes (token-capable) | `/api` | `ApiProduct` extension (`errors` or `replays`), then `same_origin`. Not under `deny_tokens`. | `routes.rs:116-117`, `api_tokens.rs:107-111` |
| MCP, OpenAPI, agent | `/api` | No `same_origin`. 512 KiB JSON body limit. | `routes.rs:120-126`, `routes.rs:42` |
| Analytics and Sentry ingest | `/api` | No `same_origin`. Each handler has its own body cap. | `routes.rs:127-128` |
| Unknown `/api/*` | | 404 problem `not_found` (not the SPA) | `routes.rs:129`, `routes.rs:208-210` |
| OTLP | `/otlp/v1` | none | `routes.rs:132` |
| `/data.js`, `/go/{*slug}` | root | none | `routes.rs:133` |
| Fallback | root | Custom-domain short links, then the SPA | `routes.rs:134`, `insights/routes.rs:117-130` |
| Every route | | 60 s timeout gives 408. Security headers. Trace. | `routes.rs:136-141` |

`same_origin` (`routes.rs:147-177`) runs only on POST, PUT, PATCH, and DELETE. It skips a request that has `Authorization: Bearer owl_…`. Otherwise `Origin` must equal `OWLEE_PUBLIC_ORIGIN` byte for byte, with no trailing slash. If there is no `Origin`, the request passes unless `Sec-Fetch-Site: cross-site`. A failure gives 403 `forbidden` with a long `detail` (`error.rs:118-134`).

Auth kinds in the table:

- **public**: no credential.
- **public (sets session)**: no credential. On success the response sets the session cookie.
- **session**: the session cookie. Handlers that take `Member` also need the `X-Owlee-Workspace: <workspace uuid>` header (`workspaces.rs:23`, `workspaces.rs:99-128`). If it is missing or the user is not a member, the result is 404 `workspace_not_found`.
- **session or API token (scope)**: `Member` accepts `Authorization: Bearer owl_…` first, then the cookie (`workspaces.rs:102-105`). The method gives the access: GET and HEAD need `read`, DELETE needs `delete`, other methods need `write` (`api_tokens.rs:44-50`). `X-Owlee-Workspace` is optional for a token. If present, it must name the token's workspace, else 404 (`workspaces.rs:140-148`).
- **API token (bearer only)**: MCP. An `Origin` that is not the public origin gives 403 (`mcp.rs:255-262`).
- **agent token**: `Authorization: Bearer <token>`. The `Bearer ` prefix is case-sensitive (`routes.rs:2915-2924`).
- **DSN key**: the Sentry public key (section 2.10).
- **ingest key**: `Authorization: Bearer otlp_…`, the scheme is case-insensitive (`telemetry/otlp.rs:658-662`).

| Method | Path | Auth | Rust handler | Go package |
|---|---|---|---|---|
| `GET` | `/api/health` | public | `health` routes.rs:179 | ops |
| `GET` | `/api/health/ready` | public | `ready` routes.rs:183 | ops |
| `GET` | `/api/meta` | public | `meta` routes.rs:190 | accounts |
| `POST` | `/api/auth/register` | public | `register` routes.rs:228 | accounts |
| `POST` | `/api/auth/register/complete` | public (sets session) | `register_complete` routes.rs:282 | accounts |
| `POST` | `/api/auth/recovery` | public | `recovery` routes.rs:349 | accounts |
| `POST` | `/api/auth/recovery/complete` | public (sets session) | `recovery_complete` routes.rs:389 | accounts |
| `POST` | `/api/auth/login` | public (sets session) | `login` routes.rs:643 | accounts |
| `GET` | `/api/setup/status` | public | `setup_status` routes.rs:578 | accounts |
| `POST` | `/api/setup/complete` | public (sets session) | `setup_complete` routes.rs:592 | accounts |
| `POST` | `/api/auth/logout` | session | `logout` routes.rs:728 | accounts |
| `GET` | `/api/auth/me` | session | `me` routes.rs:738 | accounts |
| `POST` | `/api/auth/password` | session | `change_password` routes.rs:445 | accounts |
| `GET` | `/api/auth/sessions` | session | `list_sessions` routes.rs:490 | accounts |
| `DELETE` | `/api/auth/sessions/{id}` | session | `revoke_session` routes.rs:511 | accounts |
| `GET` | `/api/admin/settings` | session | `admin_settings` routes.rs:746 | accounts |
| `PUT` | `/api/admin/settings/registration` | session | `set_registration` routes.rs:759 | accounts |
| `PUT` | `/api/admin/settings/quotas` | session | `set_quotas` routes.rs:868 | accounts |
| `PUT` | `/api/admin/settings/smtp` | session | `save_smtp` routes.rs:802 | accounts |
| `DELETE` | `/api/admin/settings/smtp` | session | `delete_smtp` routes.rs:823 | accounts |
| `GET` | `/api/overview` | session | `overview` routes.rs:980 | status |
| `GET` | `/api/dashboard` | session | `show` dashboard.rs:169 | ops |
| `GET` | `/api/monitors` | session | `list_monitors` routes.rs:1048 | status |
| `POST` | `/api/monitors` | session | `create_monitor` routes.rs:1071 | status |
| `GET` | `/api/monitors/{id}` | session | `get_monitor` routes.rs:1116 | status |
| `PUT` | `/api/monitors/{id}` | session | `update_monitor` routes.rs:1124 | status |
| `DELETE` | `/api/monitors/{id}` | session | `delete_monitor` routes.rs:1164 | status |
| `POST` | `/api/monitors/test` | session | `test_monitor` routes.rs:1199 | status |
| `POST` | `/api/monitors/{id}/checks` | session | `run_check` routes.rs:1185 | status |
| `POST` | `/api/monitors/{id}/active` | session | `set_active` routes.rs:1516 | status |
| `GET` | `/api/agents` | session | `list_agents` routes.rs:1239 | status |
| `POST` | `/api/agents` | session | `create_agent` routes.rs:1257 | status |
| `PUT` | `/api/agents/{id}` | session | `rename_agent` routes.rs:1305 | status |
| `DELETE` | `/api/agents/{id}` | session | `delete_agent` routes.rs:1358 | status |
| `POST` | `/api/agents/{id}/token` | session | `rotate_agent_token` routes.rs:1333 | status |
| `GET` | `/api/pages` | session | `list_pages` routes.rs:1546 | status |
| `POST` | `/api/pages` | session | `create_page` routes.rs:1561 | status |
| `GET` | `/api/pages/{id}` | session | `get_page` routes.rs:1605 | status |
| `PUT` | `/api/pages/{id}` | session | `update_page` routes.rs:1617 | status |
| `DELETE` | `/api/pages/{id}` | session | `delete_page` routes.rs:1655 | status |
| `GET` | `/api/incidents` | session | `list_incidents` routes.rs:1715 | status |
| `POST` | `/api/incidents` | session | `create_incident` routes.rs:1753 | status |
| `GET` | `/api/incidents/{id}` | session | `get_incident` routes.rs:1805 | status |
| `PUT` | `/api/incidents/{id}` | session | `edit_incident` routes.rs:1863 | status |
| `DELETE` | `/api/incidents/{id}` | session | `delete_incident` routes.rs:1941 | status |
| `POST` | `/api/incidents/{id}/updates` | session | `add_update` routes.rs:1817 | status |
| `PUT` | `/api/incidents/{id}/updates/{update_id}` | session | `edit_update` routes.rs:1891 | status |
| `GET` | `/api/maintenances` | session | `list_maintenances` routes.rs:1973 | status |
| `POST` | `/api/maintenances` | session | `create_maintenance` routes.rs:1988 | status |
| `PUT` | `/api/maintenances/{id}` | session | `update_maintenance` routes.rs:2027 | status |
| `DELETE` | `/api/maintenances/{id}` | session | `delete_maintenance` routes.rs:2090 | status |
| `GET` | `/api/notifications` | session | `list_channels` routes.rs:2122 | status |
| `POST` | `/api/notifications` | session | `create_channel` routes.rs:2136 | status |
| `PUT` | `/api/notifications/{id}` | session | `update_channel` routes.rs:2178 | status |
| `DELETE` | `/api/notifications/{id}` | session | `delete_channel` routes.rs:2213 | status |
| `POST` | `/api/notifications/{id}/test` | session | `test_channel` routes.rs:2234 | status |
| `GET` | `/api/public/{slug}` | public | `public_page` routes.rs:2336 | status |
| `GET` | `/api/public/{slug}/incidents` | public | `public_page_incidents` routes.rs:2322 | status |
| `POST` | `/api/mcp` | API token (bearer only) | `handle` mcp.rs:255 | ops |
| `POST` | `/api/agent/checks` | agent token | `agent_checks` routes.rs:1401 | status |
| `POST` | `/api/agent/heartbeat` | agent token | `agent_heartbeat` routes.rs:1477 | status |
| `POST` | `/api/agent/results` | agent token | `agent_result` routes.rs:1492 | status |
| `GET` | `/api/admin/users` | session | `list` accounts.rs:32 | accounts |
| `POST` | `/api/admin/users` | session | `create` accounts.rs:52 | accounts |
| `DELETE` | `/api/admin/users/{id}` | session | `delete` accounts.rs:137 | accounts |
| `PUT` | `/api/admin/users/{id}/admin` | session | `set_installation_admin` accounts.rs:69 | accounts |
| `PUT` | `/api/admin/users/{id}/disabled` | session | `set_disabled` accounts.rs:99 | accounts |
| `PUT` | `/api/admin/users/{id}/password` | session | `set_password` accounts.rs:123 | accounts |
| `GET` | `/api/workspaces` | session | `list_workspaces` workspaces.rs:385 | accounts |
| `POST` | `/api/workspaces` | session | `create_workspace_route` workspaces.rs:398 | accounts |
| `PUT` | `/api/workspace` | session | `rename_workspace` workspaces.rs:420 | accounts |
| `DELETE` | `/api/workspace` | session | `delete_workspace` workspaces.rs:453 | accounts |
| `GET` | `/api/members` | session | `list_members` workspaces.rs:478 | accounts |
| `PUT` | `/api/members/{id}` | session | `update_member` workspaces.rs:530 | accounts |
| `DELETE` | `/api/members/{id}` | session | `remove_member` workspaces.rs:566 | accounts |
| `GET` | `/api/projects` | session | `list_projects` workspaces.rs:607 | accounts |
| `POST` | `/api/projects` | session | `create_project` workspaces.rs:639 | accounts |
| `PUT` | `/api/projects/{id}` | session | `update_project` workspaces.rs:674 | accounts |
| `DELETE` | `/api/projects/{id}` | session | `delete_project` workspaces.rs:717 | accounts |
| `GET` | `/api/invitations` | session | `list` invitations.rs:55 | accounts |
| `POST` | `/api/invitations` | session | `create` invitations.rs:91 | accounts |
| `GET` | `/api/invitations/{id}` | public | `preview` invitations.rs:230 | accounts |
| `DELETE` | `/api/invitations/{id}` | session | `revoke` invitations.rs:198 | accounts |
| `POST` | `/api/invitations/{id}/accept` | session | `accept` invitations.rs:266 | accounts |
| `POST` | `/api/invitations/{id}/register` | public (sets session) | `register` invitations.rs:317 | accounts |
| `GET` | `/api/sites` | session | `list_sites` insights/routes.rs:555 | insights |
| `POST` | `/api/sites` | session | `create_site` insights/routes.rs:584 | insights |
| `GET` | `/api/sites/{id}` | session | `get_site` insights/routes.rs:623 | insights |
| `PUT` | `/api/sites/{id}` | session | `update_site` insights/routes.rs:632 | insights |
| `DELETE` | `/api/sites/{id}` | session | `delete_site` insights/routes.rs:666 | insights |
| `POST` | `/api/sites/{id}/verify` | session | `verify_site` insights/routes.rs:1843 | insights |
| `PUT` | `/api/sites/{id}/quota` | session | `set_site_quota` insights/routes.rs:1815 | insights |
| `DELETE` | `/api/sites/{id}/analytics` | session | `reset_site` insights/routes.rs:684 | insights |
| `PUT` | `/api/sites/{id}/public` | session | `update_site_public` insights/routes.rs:703 | insights |
| `GET` | `/api/sites/{id}/overview` | session | `site_overview` insights/routes.rs:722 | insights |
| `GET` | `/api/sites/{id}/breakdown/{dimension}` | session | `site_breakdown` insights/routes.rs:732 | insights |
| `GET` | `/api/sites/{id}/realtime` | session | `site_realtime` insights/routes.rs:744 | insights |
| `GET` | `/api/sites/{id}/vitals` | session | `site_vitals` insights/routes.rs:801 | insights |
| `GET` | `/api/sites/{id}/events` | session | `site_events` insights/routes.rs:848 | insights |
| `GET` | `/api/sites/{id}/events/{name}/properties` | session | `event_properties` insights/routes.rs:883 | insights |
| `GET` | `/api/sites/{id}/visitors` | session | `site_visitors` insights/routes.rs:920 | insights |
| `GET` | `/api/sites/{id}/visitors/{visitor_id}` | session | `visitor_detail` insights/routes.rs:953 | insights |
| `GET` | `/api/domains` | session | `list_domains` insights/routes.rs:1001 | insights |
| `POST` | `/api/domains` | session | `create_domain` insights/routes.rs:1018 | insights |
| `PUT` | `/api/domains/{id}` | session | `update_domain` insights/routes.rs:1051 | insights |
| `DELETE` | `/api/domains/{id}` | session | `delete_domain` insights/routes.rs:1112 | insights |
| `POST` | `/api/domains/{id}/verify` | session | `verify_domain` insights/routes.rs:1084 | insights |
| `GET` | `/api/links` | session | `list_links` insights/routes.rs:1130 | insights |
| `POST` | `/api/links` | session | `create_link` insights/routes.rs:1155 | insights |
| `GET` | `/api/links/{id}` | session | `get_link` insights/routes.rs:1167 | insights |
| `PUT` | `/api/links/{id}` | session | `update_link` insights/routes.rs:1176 | insights |
| `DELETE` | `/api/links/{id}` | session | `delete_link` insights/routes.rs:1207 | insights |
| `PUT` | `/api/links/{id}/public` | session | `update_link_public` insights/routes.rs:1225 | insights |
| `GET` | `/api/links/{id}/overview` | session | `link_overview` insights/routes.rs:1244 | insights |
| `GET` | `/api/links/{id}/breakdown/{dimension}` | session | `link_breakdown` insights/routes.rs:1254 | insights |
| `GET` | `/api/public/sites/{slug}/overview` | public | `public_site_overview` insights/routes.rs:1266 | insights |
| `GET` | `/api/public/sites/{slug}/{dimension}` | public | `public_site_dimension` insights/routes.rs:1295 | insights |
| `GET` | `/api/public/links/{slug}/overview` | public | `public_link_overview` insights/routes.rs:1283 | insights |
| `GET` | `/api/public/links/{slug}/{dimension}` | public | `public_link_dimension` insights/routes.rs:1316 | insights |
| `GET` | `/api/telemetry-sources` | session | `list_sources` telemetry/sources.rs:186 | telemetry |
| `POST` | `/api/telemetry-sources` | session | `create_source` telemetry/sources.rs:207 | telemetry |
| `PATCH` | `/api/telemetry-sources/{id}` | session | `update_source` telemetry/sources.rs:258 | telemetry |
| `DELETE` | `/api/telemetry-sources/{id}` | session | `delete_source` telemetry/sources.rs:291 | telemetry |
| `POST` | `/api/telemetry-sources/{id}/rotate` | session | `rotate_token` telemetry/sources.rs:313 | telemetry |
| `GET` | `/api/logs` | session | `search` telemetry/logs.rs:215 | telemetry |
| `GET` | `/api/logs/facets` | session | `facets` telemetry/logs.rs:280 | telemetry |
| `GET` | `/api/logs/{id}` | session | `detail` telemetry/logs.rs:338 | telemetry |
| `GET` | `/api/services` | session | `services` telemetry/traces.rs:128 | telemetry |
| `GET` | `/api/services/{service}` | session | `service` telemetry/traces.rs:212 | telemetry |
| `GET` | `/api/traces` | session | `list` telemetry/traces.rs:407 | telemetry |
| `GET` | `/api/traces/{trace_id}` | session | `detail` telemetry/traces.rs:521 | telemetry |
| `GET` | `/api/privacy/errors` | session | `export_user_events` errors/http.rs:616 | errortrack |
| `DELETE` | `/api/privacy/errors` | session | `delete_user_events` errors/http.rs:631 | errortrack |
| `GET` | `/api/api-tokens` | session | `list` api_tokens.rs:247 | accounts |
| `POST` | `/api/api-tokens` | session | `create` api_tokens.rs:328 | accounts |
| `DELETE` | `/api/api-tokens/{id}` | session | `revoke` api_tokens.rs:441 | accounts |
| `POST` | `/api/api-tokens/{id}/rotate` | session | `rotate` api_tokens.rs:509 | accounts |
| `POST` | `/api/api-tokens/{id}/pause` | session | `pause` api_tokens.rs:531 | accounts |
| `POST` | `/api/api-tokens/{id}/resume` | session | `resume` api_tokens.rs:549 | accounts |
| `GET` | `/api/error-apps` | session or API token (errors:*) | `list_apps` errors/http.rs:91 | errortrack |
| `POST` | `/api/error-apps` | session or API token (errors:*) | `create_app` errors/http.rs:106 | errortrack |
| `GET` | `/api/error-apps/{id}` | session or API token (errors:*) | `get_app` errors/http.rs:122 | errortrack |
| `DELETE` | `/api/error-apps/{id}` | session or API token (errors:*) | `delete_app` errors/http.rs:224 | errortrack |
| `PUT` | `/api/error-apps/{id}/quota` | session or API token (errors:*) | `set_app_quota` errors/http.rs:137 | errortrack |
| `PUT` | `/api/error-apps/{id}/protection` | session or API token (errors:*) | `set_app_protection` errors/http.rs:167 | errortrack |
| `PUT` | `/api/error-apps/{id}/replays-settings` | session or API token (errors:*) | `set_settings` errors/replay_http.rs:40 | errortrack |
| `GET` | `/api/error-apps/{id}/replays` | session or API token (errors:*) | `list` errors/replay_http.rs:92 | errortrack |
| `GET` | `/api/error-apps/{id}/replays/{replay_id}` | session or API token (errors:*) | `detail` errors/replay_http.rs:123 | errortrack |
| `DELETE` | `/api/error-apps/{id}/replays/{replay_id}` | session or API token (errors:*) | `delete` errors/replay_http.rs:155 | errortrack |
| `GET` | `/api/error-issues` | session or API token (errors:*) | `list_issues` errors/http.rs:343 | errortrack |
| `POST` | `/api/error-issues/bulk` | session or API token (errors:*) | `bulk_update` errors/http.rs:521 | errortrack |
| `GET` | `/api/error-issues/{id}` | session or API token (errors:*) | `get_issue` errors/http.rs:399 | errortrack |
| `PATCH` | `/api/error-issues/{id}` | session or API token (errors:*) | `update_issue` errors/http.rs:539 | errortrack |
| `GET` | `/api/error-issues/{id}/events` | session or API token (errors:*) | `issue_events` errors/http.rs:476 | errortrack |
| `GET` | `/api/error-issues/{id}/events/{event_id}/neighbors` | session or API token (errors:*) | `event_neighbors` errors/http.rs:502 | errortrack |
| `GET` | `/api/error-events/{id}` | session or API token (errors:*) | `get_event` errors/http.rs:552 | errortrack |
| `GET` | `/api/error-apps/{id}/replays/{replay_id}/segments/{segment_id}` | session or API token (replays:read) | `segment` errors/replay_http.rs:136 | errortrack |
| `GET` | `/api/v1/openapi.json` | public | `v1` openapi.rs:28 | ops |
| `GET` | `/api/openapi.json` | public | `v1` openapi.rs:28 | ops |
| `POST` | `/api/receive` | public (site id in body) | `receive` insights/routes.rs:149 | insights |
| `OPTIONS` | `/api/receive` | public | `preflight` insights/routes.rs:132 | insights |
| `POST` | `/api/{app_id}/envelope` | DSN key | `ingest_envelope` errors/ingest.rs:34 | errortrack |
| `OPTIONS` | `/api/{app_id}/envelope` | DSN key | `ingest_options` errors/ingest.rs:30 | errortrack |
| `POST` | `/api/{app_id}/envelope/` | DSN key | `ingest_envelope` errors/ingest.rs:34 | errortrack |
| `OPTIONS` | `/api/{app_id}/envelope/` | DSN key | `ingest_options` errors/ingest.rs:30 | errortrack |
| `POST` | `/api/{app_id}/store` | DSN key | `ingest_store` errors/ingest.rs:150 | errortrack |
| `OPTIONS` | `/api/{app_id}/store` | DSN key | `ingest_options` errors/ingest.rs:30 | errortrack |
| `POST` | `/api/{app_id}/store/` | DSN key | `ingest_store` errors/ingest.rs:150 | errortrack |
| `OPTIONS` | `/api/{app_id}/store/` | DSN key | `ingest_options` errors/ingest.rs:30 | errortrack |
| `POST` | `/api/{app_id}/security/` | DSN key | `ingest_security` errors/ingest.rs:205 | errortrack |
| `OPTIONS` | `/api/{app_id}/security/` | DSN key | `ingest_options` errors/ingest.rs:30 | errortrack |
| `POST` | `/otlp/v1/logs` | ingest key | `logs` telemetry/otlp.rs:35 | telemetry |
| `POST` | `/otlp/v1/traces` | ingest key | `traces` telemetry/otlp.rs:39 | telemetry |
| `POST` | `/otlp/v1/metrics` | ingest key | `metrics` telemetry/otlp.rs:43 | telemetry |
| `GET` | `/data.js` | public | `script` insights/routes.rs:136 | insights |
| `OPTIONS` | `/data.js` | public | `preflight` insights/routes.rs:132 | insights |
| `GET` | `/go/{*slug}` | public | `short_link` insights/routes.rs:347 | insights |
| `HEAD` | `/go/{*slug}` | public | `short_link` insights/routes.rs:347 | insights |

Notes on the table:

- 178 method rows. The 15 product rows (errors and replays) are equal to the paths in `apps/server/openapi/v1.json`. The script output was compared to the document, and the only extra row is `POST /api/mcp`.
- `GET /api/invitations/{id}` takes the link token as `{id}`. `DELETE /api/invitations/{id}` takes the invitation id (`invitations.rs:49-50`).
- `/api/{app_id}/security/` exists only with the trailing slash. It always returns 200 `{}` and stores nothing (`errors/ingest.rs:205-207`).
- `/api/receive` checks the site by its `public_id` in the body, then `Origin` or `Referer` (section 2.8).
- `GET /api/openapi.json` and `GET /api/v1/openapi.json` return the same document. `servers` is set to `<public_origin>/api`. Headers are `Access-Control-Allow-Origin: *` and `Cache-Control: public, max-age=300` (`openapi.rs:22-40`).

## 2. Byte formats

### 2.1 Shared token primitives

| Item | Format | Ref |
|---|---|---|
| `generate_token()` | 32 bytes from the OS RNG, base64url without padding, 43 characters | `crates/platform/src/auth.rs:82-86` |
| `hash_token(t)` | lowercase hex of SHA-256 of the UTF-8 token text, 64 characters | `crates/platform/src/auth.rs:89-106` |
| `normalize_email` | `trim()` then Unicode `to_lowercase()` | `crates/platform/src/auth.rs:94-96` |
| Ids | UUIDv7, canonical lowercase hyphenated text. Parse rejects non-canonical text and non-v7 | `crates/platform/src/id.rs:8-65` |
| Timestamps in JSON | RFC 3339, millisecond precision, `Z`. Example `2026-11-25T10:00:00.000Z`. Parse rejects sub-millisecond precision | `crates/platform/src/time.rs:51-77` |
| Timestamps in the DB | `BIGINT` Unix milliseconds, unless section 5.3 says otherwise | `crates/platform/src/time.rs:7-29` |

### 2.2 Session cookie

| Item | Value | Ref |
|---|---|---|
| Name | `__Host-owlee_session` if `OWLEE_PUBLIC_ORIGIN` starts with `https://`, else `owlee_session` | `apps/server/src/routes.rs:2991-2997`, `crates/platform/src/config.rs:398-400` |
| Value | `generate_token()` | `apps/server/src/routes.rs:3017` |
| Attributes | `HttpOnly; SameSite=Lax; Path=/; Max-Age=7776000` (90 days), `Secure` when https | `apps/server/src/routes.rs:3033-3042` |
| Logout | Removal cookie with the same name, `Path=/`, same `Secure` | `apps/server/src/routes.rs:3004-3009`, `:728-736` |
| Stored | `sessions.token_hash = hash_token(value)`. Row has `created_at`, `last_activity_at`, `idle_expires_at` (now + 30 d), `absolute_expires_at` (now + 90 d) | `apps/server/src/routes.rs:3011-3031` |
| Check | Reject if `revoked_at` is set, or now >= idle, or now >= absolute, or the user is disabled | `apps/server/src/repo.rs:409-454` |
| Sliding | If now − `last_activity_at` > 5 min, set `last_activity_at = now` and `idle_expires_at = min(now + 30 d, absolute)` | `apps/server/src/repo.rs:433-443` |
| Setup session | Setup inserts the session row in its own SQL, with the same lifetimes | `apps/server/src/setup.rs:156-186` |

### 2.3 API tokens

| Item | Value | Ref |
|---|---|---|
| Format | `owl_` + `generate_token()`, 47 characters | `apps/server/src/api_tokens.rs:23`, `:387` |
| Display prefix | first 12 characters, column `token_prefix` | `apps/server/src/api_tokens.rs:24`, `:388` |
| Stored | `api_tokens.token_hash = hash_token(full token)` | `apps/server/src/api_tokens.rs:393-401` |
| Header parse | `Authorization`, split on the first space. Scheme `bearer` in any case. Token trimmed and must start with `owl_`. Another bearer is ignored and the cookie applies. | `apps/server/src/api_tokens.rs:124-130` |
| Scopes | `errors:read`, `errors:write`, `errors:delete`, `replays:read`. Stored as a JSON array of strings in `scopes_json` | `apps/server/src/api_tokens.rs:61-89`, `:178-189` |
| Resource limit | `resources_json` is NULL or `{"projects":[uuid],"error_apps":[string]}` | `apps/server/src/api_tokens.rs:100-104` |
| Expiry choices | 7, 30, 90, 365 days, or none | `apps/server/src/api_tokens.rs:26` |
| Reject (401) | unknown, revoked, paused, expired (now >= `expires_at`), user disabled, membership gone | `apps/server/src/api_tokens.rs:150-176` |
| `last_used_at` | Update only if NULL or older than 5 min | `apps/server/src/api_tokens.rs:25`, `:167-173` |
| Rotate | New secret and prefix, same row id | `apps/server/src/api_tokens.rs:514-523` |

### 2.4 Setup, email, and invitation tokens

| Token | Format | Lifetime | Stored | URL | Ref |
|---|---|---|---|---|---|
| Setup | `generate_token()` | 30 min | `setup_tokens.token_hash` | `{origin}/setup?token={token}` | `apps/server/src/setup.rs:17`, `:53-55`, `:111-124` |
| Register | `generate_token()` | 24 h | `email_tokens`, purpose `register` | `{origin}/register/complete?token={token}` | `apps/server/src/routes.rs:223`, `:249-266`, `apps/server/src/repo.rs:550-561` |
| Recovery | `generate_token()` | 1 h | `email_tokens`, purpose `recovery` | `{origin}/reset-password?token={token}` | `apps/server/src/routes.rs:224`, `:360-376` |
| Invitation | `generate_token()` | 7 days | `workspace_invitations` token hash | `{origin}/invite/{token}` | `apps/server/src/invitations.rs:30`, `:103-105`, `:156-159` |
| Agent | `generate_token()`, no prefix | none | `agents.token_hash` | shown once as `token` | `apps/server/src/routes.rs:1266-1274`, `:1342-1354` |
| OTLP source | `otlp_` + `generate_token()`. Hint = last 4 characters | none | `telemetry_sources.token_hash` | shown once | `apps/server/src/telemetry/sources.rs:18`, `:146-150` |

Setup completion deletes every setup token and sets `installation_state.initialized = 1` and `root_user_id` (`apps/server/src/setup.rs:187-200`). The server prints `Initial setup URL: …` to stderr at boot when it issues a token (`apps/server/src/cli.rs:158-181`).

### 2.5 Passwords

| Item | Value | Ref |
|---|---|---|
| Algorithm | Argon2id, version 0x13 | `crates/platform/src/auth.rs:76-78` |
| Parameters | m = `OWLEE_ARGON_MEMORY_KIB` (default 19456), t = 2, p = 1, default output length (32) | `crates/platform/src/auth.rs:31-35` |
| Salt | `SaltString::generate`, 16 random bytes | `crates/platform/src/auth.rs:46-52` |
| Stored | PHC string `$argon2id$v=19$m=19456,t=2,p=1$<salt b64>$<hash b64>` (unpadded standard base64) | `crates/platform/src/auth.rs:50` |
| Verify | Parse the PHC string. Use the parameters in the string, not the config | `crates/platform/src/auth.rs:68-74` |
| Policy | 12 to 128 grapheme clusters. Reject a case-insensitive match against `common-passwords-2026-09-04.v1.txt` | `crates/platform/src/auth.rs:54-66` |
| Timing | Unknown login email hashes a dummy password once, so timing does not show account existence | `apps/server/src/routes.rs:667-673`, `:716-724` |
| Concurrency | Hashes run on a semaphore sized to the CPU count | `apps/server/src/state.rs:205-207`, `:221-233` |

### 2.6 Secret box

| Item | Value | Ref |
|---|---|---|
| Cipher | ChaCha20-Poly1305 (IETF, 12-byte nonce) | `apps/server/src/secret_box.rs:1-28` |
| Key | `OWLEE_APP_KEY`: standard base64 with padding, trimmed, exactly 32 bytes. Never generated or stored | `crates/platform/src/config.rs:479-492` |
| Stored text | `v1:` + standard base64(nonce ‖ ciphertext ‖ tag) | `apps/server/src/secret_box.rs:11`, `:25-27` |
| Open | Strip `v1:`, decode, length >= 28, decrypt. Any failure gives "no value" | `apps/server/src/secret_box.rs:32-48` |
| AAD `instance_settings.smtp_password` | SMTP password | `apps/server/src/instance_settings.rs:38` |
| AAD `monitors.headers_json:{monitor id}` | Monitor request headers (JSON) | `apps/server/src/repo.rs:105-141` |
| AAD `monitors.body:{monitor id}` | Monitor request body | `apps/server/src/repo.rs:105-141` |
| AAD `notifications.config_json:{channel id}` | Notification channel config (JSON) | `apps/server/src/repo.rs:2074-2087` |

### 2.7 Deterministic ids and hashes

| Item | Inputs | Output | Ref |
|---|---|---|---|
| Error event id (collision) | `Uuid::new_v5(NAMESPACE_OID, "{app_id}:{event_id}")` | 32 hex characters, no hyphens. If that also collides, a random v4 | `apps/server/src/errors/store.rs:792-798` |
| Error event id (normal) | Client `event_id` if it parses as a UUID, else random v4 | 32 hex characters, no hyphens | `crates/errors/src/event.rs:134-142` |
| Issue id | random v4 | hyphenated | `apps/server/src/errors/store.rs:853` |
| Error user hash | SHA-256(app key bytes ‖ `0x00` ‖ lowercase(trim(value))), first 16 bytes | 32 hex. Inputs `id`, `email`, `username`, `ip_address` in that order. `{{auto}}` is skipped | `apps/server/src/errors/store.rs:1704-1735` |
| Fingerprint | SHA-256 of the grouping material | 64 hex | `crates/errors/src/event.rs:451-508` |
| Analytics `session_id` | SHA-256(salt ‖ `"{year}-{month}"` ‖ source id ‖ ip ‖ user agent), no separators. Month is **not** zero-padded (`2026-3`). Source id is `insight_sites.id` (not `public_id`), or the link id for a click | first 16 bytes, 32 hex | `crates/insights/src/identity.rs:8-19` |
| Analytics `visit_id` | SHA-256(session_id hex text ‖ `started_at` as i64 little-endian 8 bytes) | first 16 bytes, 32 hex | `crates/insights/src/identity.rs:21-28` |
| Visit idle | A visit continues while `ts − last_at <= 1800` seconds | | `crates/insights/src/identity.rs:6`, `apps/server/src/insights/record.rs:36` |
| Analytics salt | `insight_settings` key `salt:YYYY-MM` (zero-padded, UTC), value `generate_token()`. Insert ON CONFLICT DO NOTHING, then read back. Each read deletes key `secret` and older `salt:%` keys. Rotation is monthly | | `apps/server/src/insights/mod.rs:58-86` |
| Monitor uptime day | `millis.div_euclid(86_400_000)` | | `crates/platform/src/time.rs:31-35` |

### 2.8 Analytics tracker

| Item | Value | Ref |
|---|---|---|
| Body | JSON with long keys: `site` (public id), `type`, optional `url`, `referrer`, `title`, `hostname`, `screen`, `language`, `vitals{lcp,inp,cls,fcp,ttfb}`, `data` | `crates/insights/src/event.rs:83-96` |
| Content type | Not checked. `text/plain` works | `apps/server/src/insights/routes.rs:169` |
| Size | `OWLEE_ANALYTICS_MAX_BODY_BYTES` (8 KiB). Over gives 413 | `apps/server/src/insights/routes.rs:152-197` |
| Check order | parse (422 `body`), IP bucket, `type` 1-64 of `[A-Za-z0-9_-]` (422), unknown site (422 `site`), Origin/Referer host (403), unverified site (403 except development), site bucket (429), empty or bot UA (202, nothing stored), daily quota (429, Retry-After to UTC midnight) | `apps/server/src/insights/routes.rs:149-344` |
| Success | 202, empty body | `apps/server/src/insights/routes.rs:344` |
| CORS | `Access-Control-Allow-Origin: *`, `Methods: GET, POST, OPTIONS`, `Headers: content-type`, `Max-Age: 86400`. Preflight 204 | `apps/server/src/insights/routes.rs:2076-2095`, `:132` |
| `/data.js` | `application/javascript; charset=utf-8`, `Cache-Control: public, max-age=3600` | `apps/server/src/insights/routes.rs:136-147` |
| `/go/{*slug}` | 308 if `redirect_type == "permanent"`, else 307. `Location`, `Cache-Control: no-store`. Unknown gives 404, DB error gives 503 | `apps/server/src/insights/routes.rs:397-507` |
| Custom domain | GET or HEAD on a `Host` that is not the public origin host, and that matches an enabled (and verified, or development) `insight_domains` row: the full path is the slug | `apps/server/src/insights/routes.rs:117-130`, `:365-395` |
| Geo | `cf-ipcountry`, `cf-region`, `cf-ipcity` only when proxy hops >= 2. Else MaxMind at `OWLEE_GEOIP_PATH` | `apps/server/src/insights/geo.rs:49-70`, `:97` |
| Domain verify | TXT `_owlee-verify.<host>` contains `owlee-verify=<token>` | `apps/server/src/verify.rs:18-32` |

### 2.9 Short issue ids

| Item | Value | Ref |
|---|---|---|
| Format | `{PREFIX}-{n}`, for example `CHECKOUT-1` | `apps/server/src/errors/store.rs:853-864` |
| Prefix | The app slug in uppercase, dashes kept (`my-app` gives `MY-APP`), as Sentry does. Changed on 2026-12-13: the Rust server kept the first 16 ASCII alphanumerics | `apps/server/src/errors/store.rs:1657-1669` |
| Counter | `error_apps.next_issue` (starts at 1). `UPDATE … RETURNING next_issue` inside the ingest transaction, use value − 1. The counter goes up only when the event opens a new issue, so ids have no gaps. Changed on 2026-12-13: the Rust server raised it on every stored event | `apps/server/src/errors/store.rs:853-864`, `apps/server/migrations/20261101141521_initial.sql:459` |
| Uniqueness | Slugs are unique, so the prefix is unique to an app. The index `issues_short_id` is `UNIQUE (short_id, app_id)`. Changed on 2026-12-13: the global index and the 16-character prefix let `my-app` and `myapp` collide (500) | `apps/server/migrations/20261101141521_initial.sql:488` |
| App slug | lowercase alphanumerics, runs of space, `-`, `_` become one `-`, trimmed, fallback `app`. Global unique with suffix `-2`, `-3` | `apps/server/src/errors/store.rs:1092-1125` |
| App id | Sequential integer stored as TEXT. `UPDATE error_app_counters SET next_id = next_id + 1 WHERE id = 1 RETURNING next_id`, use value − 1 | `apps/server/src/errors/store.rs:272-278` |

### 2.10 Sentry DSN and ingest

| Item | Value | Ref |
|---|---|---|
| DSN | `{scheme}://{public_key}@{host[:port][/path]}/{app_id}` from the public origin | `apps/server/src/errors/store.rs:1164-1168` |
| Public key | 16 random bytes, 32 lowercase hex | `apps/server/src/errors/store.rs:267-269` |
| Key sources | `X-Sentry-Auth`, else `Authorization`. Strip a leading `Sentry` (case-sensitive), split on `,`, accept `sentry_key=` or `sentry_key:`, trim quotes. Also `?sentry_key=`. Also the envelope header `dsn` user part (percent-decoded) | `apps/server/src/errors/ingest.rs:20-28`, `:444-498` |
| Precedence | Header and query must agree (401 "sentry public key mismatch"). If either exists and the DSN key differs, 401. DSN key only if neither exists. None: 401 "missing sentry public key". `/store` ignores the DSN | `apps/server/src/errors/ingest.rs:500-524`, `:172` |
| Lookup order | Unknown app id: 404 "unknown app". Then wrong key: 401 | `apps/server/src/errors/store.rs:239-250`, `apps/server/src/errors/ingest.rs:561-568` |
| Error body | `{"detail": msg}`, `application/json`, header `X-Sentry-Error: msg`. **Not** the problem shape | `apps/server/src/errors/ingest.rs:544-559` |
| CORS | Every response: `ACAO: *`, `ACAM: POST, OPTIONS`, `ACAH`: echo of the request headers, else `Content-Type, X-Sentry-Auth, Authorization, X-Requested-With, baggage, sentry-trace`, `Max-Age: 86400`. OPTIONS gives 200 empty | `apps/server/src/errors/ingest.rs:570-604` |
| Origin check | Only if `allowed_domains` is not empty and has no `*`. Host from `Origin`, else `Referer`. Neither: pass. Fail: 403 | `apps/server/src/errors/ingest.rs:263-288` |
| Limits | Envelope read and decode: `OWLEE_REPLAY_MAX_BODY_BYTES` (10 MiB) compressed and decoded. One `event` item or `/store` body: `OWLEE_ERROR_MAX_BODY_BYTES` (1 MiB). Over gives 413 | `apps/server/src/errors/ingest.rs:359-389`, `crates/platform/src/config.rs:151`, `:164` |
| Envelope | Line 1 header JSON (empty line = `{}`). Item header JSON with `type` and optional `length`. With `length`, exactly that many bytes plus an optional newline. Blank lines and CRLF are allowed | `crates/errors/src/envelope.rs:88-166` |
| Items | First `event` is stored. Extra events are dropped. `replay_event`, `replay_recording`, `replay_video` go to replay. Others are ignored. Bad event JSON gives 200 `{}` | `apps/server/src/errors/ingest.rs:86-137` |
| Responses | Stored: 200 `{"id":"<32 hex>"}`. Nothing stored: 200 `{}`. Duplicate: 200 with the old id | `apps/server/src/errors/store.rs:812-820` |
| Rate limits | 429 with `Retry-After: N` (N >= 1) and `X-Sentry-Rate-Limits: N:categories:scope[:reason]`, entries joined by `", "`. `Access-Control-Expose-Headers: Retry-After, X-Sentry-Rate-Limits, X-Sentry-Error`. IP: `N:error;replay:ip`. App: `N:error:key`. Daily quota: `N:error:organization:quota_exceeded` (N to UTC midnight). Spike: `N:error:project:spike_protection` (N to next hour) | `apps/server/src/errors/ingest.rs:236-242`, `:340-350`, `:399-442` |

### 2.11 Session replay

| Item | Value | Ref |
|---|---|---|
| Storage | In the DB: `replay_segments(app_id, replay_id, segment_id, time_ms, encoding, data BYTEA)` | `apps/server/migrations/20261123210619_session_replay.sql:35-42` |
| Payload | Bytes after the first `\n` of the recording item, stored as sent. zlib (first byte 0x78, valid FCHECK, no FDICT) gives encoding `deflate`. A JSON array (`[`) gives `identity`. gzip and raw deflate are refused | `crates/errors/src/replay.rs:102-112`, `:177-202` |
| Validation | `replay_id` 32 lowercase hex. `segment_id` 0..=999, equal in both items. `replay_type` `session` or `buffer`. Timestamps are float seconds, converted to ms and clamped to [received − 2 h, received + 5 min] | `crates/errors/src/replay.rs:83-160`, `apps/server/src/errors/replay_store.rs:37-41` |
| Serve | Raw bytes. `Content-Type: application/json`, `Cache-Control: no-store`, `Content-Encoding: deflate` when stored as deflate. Do not inflate | `apps/server/src/errors/replay_http.rs:135-153` |

### 2.12 Error scrubbing and clipping

These steps change the stored bytes. Run them in the same order.

- Remove `user.ip_address`, `request.cookies`, `request.env.REMOTE_ADDR` (`crates/errors/src/scrub.rs:45-64`).
- Replace values of sensitive keys with `"[Filtered]"`. Key match: lowercase, `-` to `_`, then equal to `auth` or an address header, or contains a listed word (`crates/errors/src/scrub.rs:18-106`).
- Filter query strings per key in `request.query_string` and `request.url` (`crates/errors/src/scrub.rs:109-118`).
- Scan every string for PEM keys, JWTs, `AKIA`/`ASIA` keys, Luhn-valid cards, and `Bearer`/`Basic` tokens (`crates/errors/src/scrub.rs:121-278`).
- Clip: message 8 KiB, last 50 frames, last 50 breadcrumbs, 30 tags sorted by key, tag key 32, tag value 200, 5 context lines, strings 8 KiB, arrays 100, 40 keys, depth 8 (`crates/errors/src/limit.rs:8-140`).
- Sampling: after `OWLEE_ERROR_KEEP_FIRST` (5) events per issue, store the payload at most once per `OWLEE_ERROR_SAMPLE_WINDOW_SECS` (3600). Counts still go up (`apps/server/src/errors/store.rs:930-992`).
- Boot step: `privatize_events` rewrites events with `user_key IS NULL` (`apps/server/src/errors/store.rs:1513-1550`, `apps/server/src/state.rs:137`).

### 2.13 Notifications and webhook signature

| Item | Value | Ref |
|---|---|---|
| Payload | `{"event","sent_at","monitor"?,"check"?,"incident"?,"issue"?,"message"?}`. Absent fields are omitted. snake_case. Field order is the struct order | `crates/status/src/notification.rs:36-85` |
| Events | `issue.new`, `issue.regressed`, `monitor.down`, `monitor.recovered`, `incident.updated`, `notification.test` | `crates/status/src/notification.rs:24-33` |
| Webhook | POST, `content-type: application/json`, 10 s timeout | `apps/server/src/notify.rs:229-249` |
| Signature | If the channel config `secret` is not empty: `X-Owlee-Signature: sha256=<lowercase hex HMAC-SHA256(key = secret UTF-8, msg = raw body bytes)>`. No timestamp header | `apps/server/src/notify.rs:238-242`, `crates/status/src/notification.rs:90` |
| Slack | `{"text": …}`, `&`, `<`, `>` escaped | `apps/server/src/notify.rs:266-272` |
| Discord | `{"content": first 1900 chars, "allowed_mentions": {"parse": []}}` | `apps/server/src/notify.rs:275-278` |
| Email | Plain text through SMTP | `apps/server/src/notify.rs:347-381`, `:402-463` |
| Retry | Delays 60 s, 300 s, 1800 s (4 attempts). Lease 120 s. Only transient failures (network, 5xx, 429, 408, temporary SMTP). Test events never retry | `apps/server/src/notify.rs:38-42`, `:143-191` |
| Table | `notification_deliveries`. Insert with `attempts = 1`. Claim is a compare-and-set on `next_attempt_at`. `payload_json` becomes NULL when final | `apps/server/src/repo.rs:2258-2355` |
| Issue alerts | 10 per hour per project, in memory. Excess is dropped with a log line | `apps/server/src/errors/alert.rs:12-27`, `apps/server/src/state.rs:210-213` |

### 2.14 Agent protocol

The agent is the same binary (`owlee agent`). It calls the server with `Authorization: Bearer <agent token>`. Every authenticated call sets `agents.last_seen_at = now` (`apps/server/src/repo.rs:1125-1145`).

| Call | Request | Response | Limit | Ref |
|---|---|---|---|---|
| `POST /api/agent/checks` | `{"checks":[{"name","check_type":"http\|tcp\|postgres\|mysql\|redis","target","interval_seconds","timeout_ms","failure_threshold"}]}`. At most 100. Duplicate names rejected. Userinfo is stripped from the stored target | `{"checks":[{"name","monitor_id"}]}`. Errors on field `checks` | 6/min, burst 3, key `agent:{id}` | `apps/server/src/routes.rs:1385-1475`, `:44`, `apps/server/src/state.rs:204` |
| `POST /api/agent/heartbeat` | no body | 204 | none | `apps/server/src/routes.rs:1477-1483` |
| `POST /api/agent/results` | flat: `{"monitor_id","status":"success\|degraded\|failure\|maintenance","status_code":int\|null,"latency_ms":int,"error":string\|null}`. `error` is cut to 1024 bytes on a char boundary | 204. 403 if the monitor belongs to another agent | 600/min, burst 200 | `apps/server/src/routes.rs:1485-1509`, `apps/server/src/engine.rs:20-26`, `:43`, `:156-158` |

Agent side: User-Agent `Owlee-Agent/{version}`, 15 s client timeout. Register retries every 10 s on network errors and 429, and stops on 401 or another 4xx. Heartbeat every 15 s. Each check runs on its interval, first tick at once (`apps/server/src/agent.rs:20`, `:256-380`). The protocol has no version field.

### 2.15 OTLP intake

| Item | Value | Ref |
|---|---|---|
| Paths | `POST /otlp/v1/logs`, `/otlp/v1/traces`, `/otlp/v1/metrics` | `apps/server/src/telemetry/mod.rs:44-49` |
| Auth | `Authorization: <scheme> <token>`, scheme `bearer` in any case. Lookup `token_hash` with `deleted_at IS NULL` | `apps/server/src/telemetry/otlp.rs:658-662`, `apps/server/src/telemetry/sources.rs:91-95` |
| Content-Type | MIME part before `;`, case-insensitive. `application/x-protobuf` or `application/protobuf`: protobuf. `application/json`: JSON. Other: 415 | `crates/telemetry/src/decode.rs:26-37`, `apps/server/src/telemetry/otlp.rs:49-57` |
| JSON quirks | camelCase keys. `traceId`, `spanId`, `parentSpanId` are **hex**, not base64. int64 as string or number. An id that is not even-length hex becomes `""` before decode. Go `protojson` does not do this | `crates/telemetry/src/decode.rs:105-124`, `crates/telemetry/Cargo.toml:11` |
| Size | `OWLEE_OTLP_MAX_BODY_BYTES` (4 MiB) on Content-Length, raw body, and decoded body. Over gives 413 | `apps/server/src/telemetry/otlp.rs:625-653` |
| Guard order | 415, IP bucket 429, 401, source bucket 429, body 413/400, decode 400, quota | `apps/server/src/telemetry/otlp.rs:35-205` |
| Success | 200 in the request encoding. JSON `{}`, or `{"partialSuccess":{"rejectedLogRecords":"<n>","errorMessage":…}}` (count as a string). Protobuf `Export*ServiceResponse` | `crates/telemetry/src/decode.rs:135-182` |
| Errors | `google.rpc.Status`, JSON `{"code","message"}`. 401 → 16, 429 → 8, 500/503 → 14, other → 3. 429 has `Retry-After` >= 1 | `apps/server/src/telemetry/otlp.rs:694-702` |
| Quota | Store up to the remaining room. Nothing fits: 429 with Retry-After to UTC midnight. Usage in `ingest_usage(kind 'log'\|'span', subject_id, day 'YYYY-MM-DD')` | `apps/server/src/telemetry/otlp.rs:198-205` |
| Metrics | Decoded and counted, not stored. 200 with every point rejected, message `"metrics are not stored yet"` | `apps/server/src/telemetry/otlp.rs:116-147` |
| Attributes | At most 64. Key 128 chars, value 1024 bytes, log body 16 KiB. `client.address`, `source.address`, `net.peer.ip` removed. JSON object keys sorted | `crates/telemetry/src/value.rs:9-50` |

### 2.16 Compression

One decoder serves Sentry envelopes and OTLP (`crates/errors/src/envelope.rs:42-62`):

- Read only the first comma token of `Content-Encoding`, lowercase.
- `gzip` and `x-gzip`: gunzip.
- `deflate`: try zlib, then raw deflate.
- No header: gunzip if the body starts with `1f 8b`. Else identity.
- Anything else (`br`, `zstd`): 400 `unsupported content encoding: <value>`.
- Inflated size over the limit: 413.

The server does not compress responses.

## 3. Background jobs

One scheduler loop runs in `serve`. It sleeps 1 s after each tick (`apps/server/src/scheduler.rs:12-24`). Each tick does these steps in this order.

| Step | Interval | Behavior | Tables written | Ref |
|---|---|---|---|---|
| Leader lock | every tick | Upsert `scheduler_lock` row `id = 1`, `expires_at = now + 30000`. Win if expired or same owner. Owner = new UUIDv7 per process. The steps below run only for the leader | `scheduler_lock` | `apps/server/src/scheduler.rs:33`, `apps/server/src/repo.rs:2435-2449`, `apps/server/src/state.rs:149` |
| Due monitors | every tick | `active = 1 AND agent_id IS NULL AND next_check_at <= now ORDER BY next_check_at LIMIT 20`. Claim with `UPDATE … SET next_check_at = now + interval*1000 WHERE next_check_at <= now`. Run each in a detached task. No jitter. In-process inflight guard | `monitors`, `check_results`, `incidents`, `notification_deliveries` | `apps/server/src/scheduler.rs:36-50`, `apps/server/src/repo.rs:793-826`, `apps/server/src/engine.rs:66-69` |
| Agent reconcile | every tick | Grace 120000 ms after process start. A silent agent opens an automatic incident. Its return resolves it | `monitors`, `incidents` | `apps/server/src/scheduler.rs:52-56`, `apps/server/src/engine.rs:378-411` |
| Delivery retry | every tick (detached) | Due rows `LIMIT 20`, lease 120 s, see 2.13 | `notification_deliveries` | `apps/server/src/scheduler.rs:57-68`, `apps/server/src/notify.rs:80` |
| Prune | 3600000 ms, also on the first tick | `repo::prune`, then `retention::prune_expired`, then `PRAGMA incremental_vacuum` on SQLite | see below | `apps/server/src/scheduler.rs:10`, `:69-83`, `crates/platform/src/db.rs:125-132` |
| Domain recheck | `OWLEE_DOMAIN_RECHECK_SECS` (3600, minimum 60). First run one interval after start | Rows with `verified = 1 AND verify_token != ''`. Clear `verified` only on a successful answer without a match. NXDOMAIN counts as no match. DNS: UDP to the first `/etc/resolv.conf` nameserver, else `1.1.1.1`, 3 s timeout | `insight_sites`, `insight_domains` | `apps/server/src/scheduler.rs:16`, `:84-92`, `apps/server/src/verify.rs:98-110`, `apps/server/src/dns.rs:56-142` |

Prune details. Batches are 500 rows. A batch loop stops when it deletes fewer than 500 (`apps/server/src/retention.rs:122-152`).

| Table | Cutoff | Unit | Ref |
|---|---|---|---|
| `check_results.checked_at`, `notification_deliveries.created_at` | `OWLEE_CHECK_RETENTION_DAYS` (14) | ms | `apps/server/src/repo.rs:1371-1381` |
| `sessions` | revoked, or idle or absolute expiry passed | ms | `apps/server/src/retention.rs:66-72` |
| `email_tokens` | used or expired | ms | `apps/server/src/retention.rs:73-76` |
| `error_hourly_usage.hour`, replay hourly and daily usage | 8 days | Unix seconds | `apps/server/src/retention.rs:31-36` |
| Replays (`last_received_ms`), then segments first | `OWLEE_REPLAY_RETENTION_DAYS` (14) | ms | `apps/server/src/retention.rs:37-43`, `apps/server/src/errors/replay_store.rs:652-682` |
| `events.timestamp` | `OWLEE_ERROR_RETENTION_DAYS` (30) | RFC 3339 text compare | `apps/server/src/retention.rs:85-90` |
| `issues.last_seen` with no events left | same | RFC 3339 text | `apps/server/src/retention.rs:93-98` |
| `insight_events.timestamp`, `insight_visits.last_at`, `insight_site_sessions.day`, `insight_link_sessions.day` | `OWLEE_ANALYTICS_RETENTION_DAYS` (90) | Unix seconds | `apps/server/src/retention.rs:100-113` |
| `logs.time_ms` | `OWLEE_LOG_RETENTION_DAYS` (7) | ms | `apps/server/src/retention.rs:46-57` |
| `spans.start_us` | `OWLEE_TRACE_RETENTION_DAYS` (7) | µs (ms × 1000) | same |
| `span_rollups.minute` | `OWLEE_ROLLUP_RETENTION_DAYS` (90) | Unix minutes (ms div 60000) | same |
| Soft-deleted telemetry source | all rows, then the source | | `apps/server/src/telemetry/mod.rs:61-118` |
| Analytics salt | old `salt:*` and `secret` keys | | `apps/server/src/retention.rs:58-63` |

The daily aggregates `insight_daily`, `insight_dimension_daily`, `insight_link_daily`, `insight_link_dimension_daily`, and `insight_event_data` are never pruned.

Rate-limit buckets are in memory only (`apps/server/src/limit.rs:1-4`). A restart resets them.

## 4. CLI and environment

### 4.1 Subcommands

No subcommand runs `serve` (`apps/server/src/cli.rs:154-157`). Exit code 0 on success. Exit code 1 on error, with `owlee: {error}` on stderr (`apps/server/src/main.rs:21-27`). A clap parse error exits with 2. `--database <path>` overrides `OWLEE_DATABASE_PATH` (`apps/server/src/cli.rs:498-500`).

| Command | Flags | Behavior | Ref |
|---|---|---|---|
| `serve` | `--listen <SocketAddr>`, `--database` | Check the origin. Take the SQLite owner lock `<canonical db path>.lock`. Migrate. Print the setup URL. Start the scheduler. Graceful stop on SIGINT and SIGTERM | `apps/server/src/cli.rs:158-181`, `:570-590`, `apps/server/src/ownership.rs:17-68` |
| `migrate` | `--database` | Boot, print `migrations applied` | `apps/server/src/cli.rs:182-186` |
| `seed` | `--database` | Refused in production. Prints `seeded {email}` and `password: …`, or `database already has an account; left it unchanged` | `apps/server/src/cli.rs:187-197` |
| `backup <path>` | `--database` | SQLite only. Target must not exist. `VACUUM INTO $1` on a 1-connection pool, no owner lock. Prints `backed up X to Y (size)`. Postgres: error with a `pg_dump` hint | `apps/server/src/cli.rs:245-307` |
| `db` | `--database` | exec `sqlite3 <path>`, or `psql <url without password>` with `PGPASSWORD` | `apps/server/src/cli.rs:309-352` |
| `healthcheck` | none | Load the full config (production needs `OWLEE_APP_KEY`). GET `http://127.0.0.1:{OWLEE_PORT}/api/health/ready`, 3 s timeout. Non-2xx is an error | `apps/server/src/cli.rs:259-271` |
| `setup-token init\|rotate` | `--database`, `--origin` | Take the lock. Print the URL, or `setup token already exists or setup is complete` | `apps/server/src/cli.rs:213-238` |
| `user create\|disable\|enable\|set-password` | `--database`, `--email`, `--name` (create), `--password-stdin` | Take the lock. Without stdin, prompt twice with `stty -echo`. Root cannot be disabled. Audit `user.created`, `user.disabled`, `user.enabled`, `user.password_set` | `apps/server/src/cli.rs:364-480` |
| `agent` | `--server`, `--token`, `--config` (env `OWLEE_AGENT_SERVER`, `OWLEE_AGENT_TOKEN`, `OWLEE_AGENT_CONFIG`) | Run the remote check agent. Checks come from a TOML file (`deny_unknown_fields`) or `OWLEE_AGENT_CHECK_<n>_<KEY>` | `apps/server/src/cli.rs:91-98`, `:198-212`, `apps/server/src/agent.rs:24-165` |

### 4.2 Environment variables

Parse rules (`crates/platform/src/config.rs`):

- Values are trimmed. An empty value is unset (`:537-542`).
- Booleans accept `1`, `true`, `yes`, `on`, `0`, `false`, `no`, `off`. Case-sensitive. Other values are a boot error (`:767-773`).
- Integers from `parse_i64` must be >= 1, else a boot error (`:753-765`).
- There are no `_FILE` variants.
- Production overrides: bind `0.0.0.0`, localhost ingest off, private webhooks off, open signup off (`:261-266`).

| Variable | Default | Notes | Ref |
|---|---|---|---|
| `OWLEE_ENV` | `production` | `production` or `development` only. `development` gives compact logs, else JSON logs | `config.rs:248-258`, `apps/server/src/main.rs:11-15` |
| `OWLEE_BIND` | dev `127.0.0.1`, prod `0.0.0.0` | IP only | `config.rs:227`, `:267-272` |
| `OWLEE_PORT` | `43123` (image sets `8080`) | u16 | `config.rs:228`, `:273-278` |
| `OWLEE_PUBLIC_ORIGIN` | `http://{bind}:{port}` (`0.0.0.0` → `127.0.0.1`) | http(s), host, no userinfo, path `/`, no query. Stored with no trailing slash. `serve` in production fails if unset. Selects secure cookies | `config.rs:374-400`, `:558-577` |
| `OWLEE_DATABASE_PATH` | `data/owlee.sqlite` (relative to cwd; image sets `/var/lib/owlee/owlee.sqlite`) | SQLite file | `config.rs:591-595` |
| `OWLEE_DATABASE_URL` | none | `postgres://` or `postgresql://`. If set, use Postgres | `config.rs:284-289`, `:403-409` |
| `OWLEE_APP_KEY` | dev `[0x0e; 32]` with a warning | Required in production. See 2.6 | `config.rs:346-356`, `:466`, `:479-492` |
| `OWLEE_OPEN_SIGNUP` | none | Parsed, then ignored. Signup is a DB setting | `config.rs:290-298` |
| `OWLEE_SMTP_HOST`, `_PORT` (587), `_USERNAME`, `_PASSWORD`, `_FROM` | none | `HOST` needs `FROM` | `config.rs:299-315` |
| `OWLEE_ARGON_MEMORY_KIB` | `19456` | u32 | `config.rs:234`, `:316-321` |
| `OWLEE_CONNECTIVITY_TARGETS` | `1.1.1.1:443,8.8.8.8:443,9.9.9.9:443` | `off` = empty | `config.rs:235`, `:597-609` |
| `OWLEE_ALLOW_PRIVATE_WEBHOOKS` | dev true, prod false | bool | `config.rs:325-330` |
| `OWLEE_PROXY_HOPS` | `0` | usize | `config.rs:331-336` |
| `OWLEE_TRUSTED_PROXIES` | `127.0.0.0/8, ::1/128, 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16, fc00::/7` | `none` = empty. CIDR or IP. `/0` is invalid | `config.rs:503-535` |
| `OWLEE_GEOIP_PATH` | none | MaxMind City file | `config.rs:343-345` |
| `OWLEE_ANALYTICS_GEO` | `city` | `city`, `region`, `country`, `off` | `config.rs:66`, `:190` |
| `OWLEE_INGEST_ALLOW_LOCALHOST` | true (prod forces false) | bool | `config.rs:57`, `:183` |
| `OWLEE_DOMAIN_RECHECK_SECS` | `3600` | minimum 60 | `config.rs:58`, `:182`, `:710` |
| `OWLEE_ERROR_MAX_BODY_BYTES` | `1048576` | | `config.rs:27`, `:151` |
| `OWLEE_ANALYTICS_MAX_BODY_BYTES` | `8192` | | `config.rs:28`, `:152` |
| `OWLEE_REPLAY_MAX_BODY_BYTES` | `10485760` | also the envelope limit | `config.rs:40`, `:164` |
| `OWLEE_REPLAY_MAX_SEGMENT_BYTES` | `67108864` | | `config.rs:41`, `:165` |
| `OWLEE_OTLP_MAX_BODY_BYTES` | `4194304` | | `config.rs:45`, `:169` |
| `OWLEE_ERROR_RATE_PROJECT_PER_MIN` / `_BURST` | `120` / `30` | per app | `config.rs:29-30`, `:153-154` |
| `OWLEE_ERROR_RATE_IP_PER_MIN` / `_BURST` | `60` / `20` | | `config.rs:31-32`, `:155-156` |
| `OWLEE_ANALYTICS_RATE_SITE_PER_MIN` / `_BURST` | `240` / `60` | | `config.rs:33-34`, `:157-158` |
| `OWLEE_ANALYTICS_RATE_IP_PER_MIN` / `_BURST` | `60` / `30` | | `config.rs:35-36`, `:159-160` |
| `OWLEE_REPLAY_RATE_APP_PER_MIN` | `1200` | burst = value / 4 | `config.rs:42`, `:166`, `apps/server/src/state.rs:174-177` |
| `OWLEE_REPLAY_RATE_IP_PER_MIN` | `120` | burst = value / 4 | `config.rs:43`, `:167`, `apps/server/src/state.rs:178-181` |
| `OWLEE_OTLP_RATE_SOURCE_PER_MIN` / `_BURST` | `600` / `120` | | `config.rs:46-47`, `:170-171` |
| `OWLEE_OTLP_RATE_IP_PER_MIN` / `_BURST` | `600` / `120` | | `config.rs:48-49`, `:172-173` |
| `OWLEE_LOGIN_RATE_IP_PER_MIN` / `_BURST` | `30` / `10` | all auth routes, key `auth-ip:{limit key}` | `config.rs:61-62`, `:186-187`, `apps/server/src/routes.rs:702-704` |
| `OWLEE_LOGIN_RATE_ACCOUNT_PER_MIN` / `_BURST` | `1` / `5` | per email + client. A wide bucket per email uses ×5 rate and ×20 burst | `config.rs:63-64`, `:188-189`, `apps/server/src/state.rs:194-201`, `apps/server/src/routes.rs:571-576`, `:653-666` |
| `OWLEE_LOG_DAILY_QUOTA` | `1000000` | per source, unless the source sets one | `config.rs:50`, `:174` |
| `OWLEE_SPAN_DAILY_QUOTA` | `1000000` | instance-wide | `config.rs:52`, `:176` |
| `OWLEE_ERROR_DAILY_QUOTA` | none | written into instance settings at boot | `config.rs:59`, `:184`, `apps/server/src/state.rs:142-144` |
| `OWLEE_ANALYTICS_DAILY_QUOTA` | none | same | `config.rs:60`, `:185`, `apps/server/src/state.rs:142-144` |
| `OWLEE_ERROR_KEEP_FIRST` | `5` | `.max(1)` | `config.rs:55`, `:180` |
| `OWLEE_ERROR_SAMPLE_WINDOW_SECS` | `3600` | `.max(1)` | `config.rs:56`, `:181` |
| `OWLEE_CHECK_RETENTION_DAYS` | `14` | | `config.rs:37`, `:161` |
| `OWLEE_ERROR_RETENTION_DAYS` | `30` | | `config.rs:38`, `:162` |
| `OWLEE_ANALYTICS_RETENTION_DAYS` | `90` | | `config.rs:39`, `:163` |
| `OWLEE_REPLAY_RETENTION_DAYS` | `14` | | `config.rs:44`, `:168` |
| `OWLEE_LOG_RETENTION_DAYS` | `7` | | `config.rs:51`, `:175` |
| `OWLEE_TRACE_RETENTION_DAYS` | `7` | | `config.rs:53`, `:177` |
| `OWLEE_ROLLUP_RETENTION_DAYS` | `90` | | `config.rs:54`, `:178` |

Fixed buckets (not configurable): public status page 600/min burst 200, agent results 600/min burst 200, agent checks 6/min burst 3, mail per address 3/hour, manual check 30/min burst 15, public analytics stats 60/min burst 60, short-link clicks 30/min burst 10 (`apps/server/src/state.rs:202-213`, `apps/server/src/insights/mod.rs:39-40`).

### 4.3 Docker image

| Item | Value | Ref |
|---|---|---|
| Base | `debian:bookworm-20261104-slim` with `ca-certificates`, `sqlite3`, `postgresql-client` | `Dockerfile:24-27` |
| User | uid and gid 65532, home `/var/lib/owlee` | `Dockerfile:28-30`, `:36` |
| Binary | `/owlee` | `Dockerfile:31` |
| Env | `OWLEE_ENV=production OWLEE_BIND=0.0.0.0 OWLEE_PORT=8080 OWLEE_DATABASE_PATH=/var/lib/owlee/owlee.sqlite` | `Dockerfile:32-35` |
| Volume, port | `VOLUME /var/lib/owlee`, `EXPOSE 8080` | `Dockerfile:37-38` |
| Healthcheck | `--interval=30s --timeout=3s --start-period=30s --start-interval=2s --retries=3 CMD ["/owlee","healthcheck"]` | `Dockerfile:41` |
| Entry | `ENTRYPOINT ["/owlee"]`, `CMD ["serve"]` | `Dockerfile:42-43` |

### 4.4 Static assets

- The SPA from `apps/web/dist` is embedded at compile time (`apps/server/src/static_assets.rs:9`).
- Only GET and HEAD. Other methods give 405. A path with `..` gives 404 (`apps/server/src/static_assets.rs:11-29`).
- An empty path or a miss without a `.` serves `index.html`. A miss with a `.` gives 404 (`apps/server/src/static_assets.rs:11-29`).
- `assets/*` gets `Cache-Control: public, max-age=31536000, immutable`. All else, `index.html` too, gets `no-cache` (`apps/server/src/static_assets.rs:38-51`).
- The CSP has hashes of the inline scripts in `index.html` (`apps/server/src/static_assets.rs:54-64`, `apps/server/src/security_headers.rs:19-100`).

Security headers on every response (`apps/server/src/security_headers.rs:43-66`): `Content-Security-Policy` (only if the handler set none), `X-Frame-Options` per path class, `X-Content-Type-Options: nosniff`, `Referrer-Policy: strict-origin-when-cross-origin` (if none), `Cross-Origin-Opener-Policy: same-origin`, `Permissions-Policy: camera=(), microphone=(), geolocation=(), payment=()`.

## 5. Behavior traps

### 5.1 Database layer

| Trap | Rust behavior | Ref |
|---|---|---|
| Migration table | `schema_migrations(version BIGINT PK, name, checksum, applied_at BIGINT ms, app_version)`. Not `_sqlx_migrations`, not a Go tool table | `crates/platform/src/db.rs:224-238` |
| Checksum | lowercase hex SHA-256 of the exact file text. Boot fails on an unknown version, a version above the binary's highest, or a checksum mismatch | `crates/platform/src/db.rs:177-179`, `:240-275` |
| Migration run | One transaction per file. Split on lines that end with `;`. Full-line `--` comments dropped. One SQL file per version for both backends (14 files) | `crates/platform/src/db.rs:277-353`, `apps/server/build.rs:25-77` |
| `app_version` | Rust writes `CARGO_PKG_VERSION`. Go must write a value, and the Rust binary must still open the DB | `apps/server/src/migrations.rs:6-13` |
| Placeholders | SQL uses `$N` on both backends. SQLite reads `$1` as a named parameter. Queries reuse a number (`VALUES ($4, $4)`) and use numbers out of order. Go drivers that bind by position break | `apps/server/src/insights/record.rs:73`, `apps/server/src/telemetry/logs.rs:241-245`, `apps/server/src/insights/routes.rs:562`, `:1757` |
| `?` rewrite | Error store writes `?` and `statement()` rewrites it to `$n`, but not inside quotes | `apps/server/src/errors/store.rs:73-93` |
| OTLP bulk insert | `?` on SQLite, `$n` on Postgres | `apps/server/src/telemetry/otlp.rs:609-628` |
| SQLite URL and pragmas | `sqlite://{path}?mode=rwc`, parent dir created. Per connection: `auto_vacuum=INCREMENTAL`, `foreign_keys=ON`, `journal_mode=WAL`, `busy_timeout=5000`, `synchronous=NORMAL` | `crates/platform/src/db.rs:70-100` |
| Pool | 8 on SQLite, 16 on Postgres. Acquire timeout 10 s | `apps/server/src/state.rs:129-133`, `crates/platform/src/db.rs:59-78` |
| Write transactions | `BEGIN IMMEDIATE` on SQLite, plain `BEGIN` on Postgres. A read-then-write path needs it to avoid `SQLITE_BUSY` | `crates/platform/src/db.rs:136-141`, `apps/server/src/insights/record.rs:7-9` |
| Integers | All integer columns are `BIGINT` and decode as int64 on both backends. Wrap `COUNT` and `SUM` in `CAST(… AS BIGINT)`. On Postgres `SUM(bigint)` is `numeric` | `crates/platform/src/db.rs:13-15`, `apps/server/src/errors/store.rs:225-226` |
| Booleans | `BIGINT` 0 or 1. Queries test `= 1`. Do not bind Go `bool` to Postgres BIGINT | `apps/server/src/repo.rs:2663-2669`, `apps/server/migrations/20261101141521_initial.sql:120` |
| Floats | `DOUBLE PRECISION`. A NULL float bind uses `OptionalF64` to avoid a float4/float8 mix | `crates/platform/src/db.rs:544-569` |
| Blobs | `BYTEA` column type on both. SQLite stores it with NUMERIC affinity | `apps/server/migrations/20261123210619_session_replay.sql:35-42` |
| Owner lock | `serve`, `user`, `setup-token` take `<canonical db path>.lock`. `backup` and `migrate` do not | `apps/server/src/ownership.rs:17-68` |

### 5.2 JSON

| Trap | Rust behavior | Ref |
|---|---|---|
| Casing per surface | snake_case: accounts, status, insights, webhook payloads, agent. camelCase: errors API (`shortId`, `trend24h`, `nextCursor`), replay API, telemetry API (`createdAt`, `timeMs`). Nested `IntakeCounts` in telemetry `SourceView` is snake_case (`last_drop`) | `apps/server/src/errors/http.rs:50-89`, `:316-323`, `apps/server/src/telemetry/sources.rs:108-110`, `apps/server/src/intake.rs:31-41` |
| Request casing | Errors: `NewApp`, `QuotaBody` snake_case. `ProtectionBody` (`allowedDomains`) and `ReplaySettingsBody` camelCase. Telemetry source quota field is `dailyQuota` | `apps/server/src/errors/http.rs:42-48`, `:132-163`, `apps/server/src/errors/replay_http.rs:33-34`, `apps/server/src/telemetry/sources.rs:268` |
| Timestamps | `TimestampMillis` fields are RFC 3339 strings with ms. Some fields are raw ints: logs `timeMs` (int ms), traces `startMs` and `durationMs` (float ms), insights times (int seconds) | `crates/platform/src/time.rs:51-61` |
| Null fields | serde writes `null` for `None` unless `skip_serializing_if`. For example `next_cursor: null` is present | `apps/server/src/paging.rs:140-144` |
| Key order | serde writes struct fields in declaration order. `serde_json::Value` objects have **sorted** keys (no `preserve_order`). Webhook HMAC covers these exact bytes | `crates/telemetry/src/value.rs:9-50`, `apps/server/src/notify.rs:231-242` |
| Partial update | Some PATCH bodies tell "absent" from `null` (`Option<Option<i64>>`) | `apps/server/src/telemetry/sources.rs:251-256` |

### 5.3 Time units

| Data | Unit | Ref |
|---|---|---|
| Most `*_at` columns (sessions, tokens, monitors, sources) | Unix ms | `crates/platform/src/time.rs:7-9` |
| `events.timestamp`, `issues.last_seen` (errors) | RFC 3339 text with ms and `Z`. Compared as text. Future times clamped to now | `crates/errors/src/event.rs:146-175` |
| `spans.start_us`, `duration_us`, `duration_sum_us` | µs | `crates/telemetry/src/spans.rs:198-208` |
| `span_rollups.minute` | Unix minutes (`start_us div 60_000_000`) | `crates/telemetry/src/spans.rs:265-295` |
| `logs.time_ms` | ms | `crates/telemetry/src/logs.rs:150-158` |
| `insight_events.timestamp`, `insight_visits.*`, `verified_at` | Unix seconds | `apps/server/src/verify.rs:51-95` |
| `insight_*_daily.day`, `*_sessions.day` | Unix seconds at UTC midnight (`ts − ts mod 86400`) | `crates/insights/src/lib.rs:25-27` |
| `error_hourly_usage.hour`, `replay_*_usage` | Unix seconds | `apps/server/src/errors/replay_store.rs:72-122` |
| `ingest_usage.day` | text `YYYY-MM-DD` | `apps/server/src/telemetry/otlp.rs:198-205` |
| `monitors.next_check_at`, intervals | ms, interval stored in seconds | `apps/server/src/repo.rs:810-826` |

### 5.4 Errors

| Trap | Rust behavior | Ref |
|---|---|---|
| Shape | RFC 9457 fields `{"type","title","status","code","detail","fields"?}`. `type` is `https://owlee.io/problems/<slug>`. `fields` only for 422 | `crates/platform/src/problem.rs:1-79` |
| Content type | `application/json`, **not** `application/problem+json` | `apps/server/src/error.rs:231` |
| Codes | `unauthorized` 401, `invalid_login` 401, `forbidden` 403, `token_not_allowed` 403, `missing_scope` 403, `resource_not_allowed` 403, `registration_closed` 403, `not_found` 404, `workspace_not_found` 404, `conflict` 409, `setup_unavailable` 409, `email_not_configured` 409, `invalid_setup_token` 401, `bad_request` 400, `validation_failed` 422, `too_many_requests` 429, `host_offline` 503, `internal_error` 500 | `apps/server/src/error.rs:94-238` |
| DB errors | Any `sqlx::Error` gives 500 `internal_error`, logged | `apps/server/src/error.rs:87-92` |
| Bad JSON body | No custom rejection. axum's `Json` gives plain-text bodies: 415 without `Content-Type: application/json`, 400 for syntax errors, 422 for type errors. The conformance suite must pin the status, and probably not the text | (no handler, grep for `JsonRejection` is empty) |
| Bad path id | `Path<Id>` with a non-UUIDv7 gives axum's plain-text 400 | `crates/platform/src/id.rs:52-65` |
| Ingest errors | Sentry `{"detail"}` with `X-Sentry-Error` (2.10). OTLP `google.rpc.Status` (2.15). Analytics problem shape | |
| Timeout | 408 with an empty body | `apps/server/src/routes.rs:136-139` |

### 5.5 Pagination

| Item | Value | Ref |
|---|---|---|
| Cursor | base64url without padding of JSON `{"k":<int or string>,"id":"<[A-Za-z0-9_-]+>"}`. Key `k` first, then `id`. Max 512 characters | `apps/server/src/paging.rs:20-52` |
| Bad cursor | 400 `bad_request` "The cursor is not valid for this list". Also a text cursor on an int list and the reverse | `apps/server/src/paging.rs:54-104` |
| Params | `?cursor=&limit=`. Empty cursor = first page. Limit clamped to 1..max, default max | `apps/server/src/paging.rs:58-65`, `:127-138` |
| Probe | Fetch limit + 1. `next_cursor` from the last returned row only when more rows exist | `apps/server/src/paging.rs:106-124` |
| Envelope | `{"items":[…],"next_cursor":…}`. Errors issue feed uses `{"issues","environments","counts","nextCursor"}`. Replay page uses `{"items","nextCursor"}`. Public page incidents use `incidents_next_cursor` | `apps/server/src/paging.rs:140-144`, `apps/server/src/errors/http.rs:316-323`, `apps/server/src/errors/replay_http.rs:86-90`, `apps/server/src/present.rs:650` |
| Logs | Page 200, default range 15 min, max 7 days, `from` and `to` in ms. `after=<uuid>` is live tail. Floor UUID `{ms hex[0..8]}-{ms hex[8..12]}-7000-8000-000000000000` | `apps/server/src/telemetry/logs.rs:20-22`, `:180-279` |
| Traces | Cursor `k = start_us`, `id = trace_id (32) + span_id (16) + source_id` | `apps/server/src/telemetry/traces.rs:401-467` |

### 5.6 Rate limits and client address

| Item | Value | Ref |
|---|---|---|
| Algorithm | Token bucket in memory. Starts full. Allow if level >= 1, then take 1. `Retry-After = ceil((1 − level) / rate)`, minimum 1. Max 10000 keys, then evict | `apps/server/src/limit.rs:18-120` |
| Headers | Only `Retry-After` (seconds) on 429. No `X-RateLimit-*` headers. Sentry adds `X-Sentry-Rate-Limits` | `apps/server/src/error.rs:96-237` |
| Login | Take tokens before the hash. A correct password forgets the account bucket and refunds the wide bucket | `apps/server/src/routes.rs:650-688` |
| Client IP | Use `X-Forwarded-For` only if the TCP peer is in `OWLEE_TRUSTED_PROXIES` and `OWLEE_PROXY_HOPS` > 0. The client is the hops-th entry from the right over all header lines. No address gives `0.0.0.0` | `apps/server/src/peer.rs:29-88` |
| Limit key | IPv4 address, or the IPv6 /64 as `{network}/64`. IPv4-mapped IPv6 becomes IPv4 | `apps/server/src/peer.rs:90-98` |
| Cloudflare geo | Trusted only when hops >= 2 | `apps/server/src/insights/geo.rs:49-70` |

### 5.7 Other traps

- Unknown `/api/*` paths return the 404 problem. Other unknown paths go to custom-domain links, then to the SPA (`apps/server/src/routes.rs:129-134`).
- `/api/meta` returns `demo` credentials only in development after setup (`apps/server/src/routes.rs:190-206`).
- `register` and `recovery` always return 202 `{}`, so the response does not show if an account exists (`apps/server/src/routes.rs:226-381`).
- Email validation: one `@`, non-empty parts, a `.` in the domain, no whitespace, max 200 bytes (`apps/server/src/routes.rs:3085-3095`).
- Display name: trimmed, max 80 chars. Blank gives the email local part (`apps/server/src/routes.rs:3050-3083`).
- Analytics dimensions keep 1000 distinct values per day. Overflow goes to `(other)` (`apps/server/src/insights/record.rs:255-309`).
- Bounce counts update `insight_daily` on the visit start day (`apps/server/src/insights/record.rs:59`).
- Prune runs on the first tick at boot. Domain recheck waits one interval (`apps/server/src/scheduler.rs:10-16`).
- An empty or bot User-Agent on `/api/receive` gives 202 and stores nothing (`apps/server/src/insights/routes.rs:253-259`).
