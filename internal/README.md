# Go packages and what each one ports

The Rust server was removed; the Go packages are the implementation. The tables
below say which Rust module each package ported, for reading the history.
The Rust tree is in git history before the commit that removed it. `go.mod`,
`internal/platform`, `internal/app`, `internal/quota`, `internal/server`,
`internal/apptest`, and `cmd/owlee` are the shared base: a change there reaches
every package, so run all of `go test ./...` and the conformance suite after
it. Read `CONVENTIONS.md` before you write code.

## Import order

A package may import the packages above it in this list, and no package below it.

1. `internal/platform`, `internal/platform/secretbox`
2. `internal/app`, `internal/quota`, `internal/scrub`
3. `internal/storage`
4. `internal/accounts`
5. `internal/status`
6. `internal/telemetry`
7. `internal/insights`
8. `internal/errortrack`
9. `internal/ops`
10. `internal/server`, `internal/apptest`, `cmd/owlee`

A call that goes up this list is a field of `app.Hooks`. The owner sets it in `Register`.

| Hook | Set by | Called by |
|---|---|---|
| `Hooks.PruneExpired` | `ops` (`retention::prune_expired`) | the `status` scheduler, hourly |
| `Hooks.HostRedirect` | `insights` (`host_redirect` of `insights::fallback`) | `server`, before the web app is served |

## Shared base

| Rust | Go |
|---|---|
| `crates/platform/src/*` | `internal/platform` |
| `apps/server/src/secret_box.rs` | `internal/platform/secretbox` |
| `apps/server/src/migrations.rs`, the catalog of `build.rs` | `migrations/embed.go`, `server.Migrations` |
| `state.rs` | `app.App`, `app.Limits`, `server.Boot`, `apptest` |
| `error.rs` | `app.Error` |
| `limit.rs`, `intake.rs`, `headers.rs`, `peer.rs`, `paging.rs`, `outbound.rs` | `internal/app` |
| `quota.rs` | `internal/quota` |
| `decode_body` of `crates/errors/src/envelope.rs` | `app.DecodeBody` |
| serde_json printing and axum's `Json` extractor | `app.MarshalJSON`, `app.WriteJSON`, `app.DecodeJSON` |
| `routes.rs`: `router`, `same_origin`, `health`, `ready`, `api_missing` | `app.Routes`, `server.Handler` |
| `routes.rs`: `Caller`, `require_user`, `require_root`, `require_installation_admin`, `is_installation_admin`, `cookie_name`, `issue_session`, `expired_cookie` | `internal/app/auth.go` (`App.RequireCaller`) |
| `api_tokens.rs`: `bearer`, `deny_tokens`, `authenticate`, `authorize`, `PRODUCTS`, `Scope`, `ApiProduct`, `Access`, `ResourceLimit` | `internal/app/auth.go` (`App.AuthenticateToken`, `app.Products`, `app.GrantableScopes`), `app.Routes.Cookie`, `app.Routes.ServeProduct` |
| `workspaces.rs`: `Member`, `Role`, `require_project`, `Projects`, `ProjectFilter`, `audit`, `lock_workspace` | `internal/app/auth.go` (`app.Projects`, `app.ResolveProjects`, `app.RequestedProject`) |
| `repo.rs`: `User`, `user_by_id`, `user_by_email`, `authenticate`, `insert_session`, `insert_audit` | `internal/app/auth.go` |
| `instance_settings.rs`: `root_user_id` | `app.RootUserID` |
| `seed.rs`: `DEMO_EMAIL`, `DEMO_PASSWORD`, `DemoScope`, `refuse_in_production` | `internal/app`, `ops.RefuseSeedInProduction` |
| `security_headers.rs`, `static_assets.rs`, `ownership.rs` | `internal/server` |
| `cli.rs`, `main.rs` | `cmd/owlee` |

## Domain packages

| Package | Rust modules in `apps/server/src` | Crate |
|---|---|---|
| `accounts` | `accounts.rs`, `setup.rs`, `invitations.rs`, `workspaces.rs` (routes and queries), `api_tokens.rs` (routes), `instance_settings.rs`, `verify.rs`, `dns.rs`, `update_check.rs`. From `routes.rs`: `meta`, every `/auth/*`, `/setup/*`, `/admin/settings*`, and `/admin/update` handler, and the helpers after `user_response`. From `repo.rs`: the user, session, email-token, and invitation queries. From `present.rs`: `UserResponse`. From `notify.rs`: `effective_smtp`, `send_account_mail`, and the SMTP transport | none |
| `status` | `checker.rs`, `scheduler.rs`, `engine.rs`, `agent.rs`, `connectivity.rs`, `notify.rs` (channels, deliveries, retries), `present.rs`, the rest of `repo.rs`. From `routes.rs`: `overview`, monitors, agents, pages, incidents, maintenances, notifications, `/public/*`, `/agent/*` | `crates/status` |
| `insights` | `insights/*`, `browser.rs` | `crates/insights` |
| `errortrack` | `errors/*` | `crates/errors`, and `scrub.rs` into `internal/scrub` |
| `telemetry` | `telemetry/*` | `crates/telemetry` |
| `ops` | `dashboard.rs`, `mcp.rs`, `openapi.rs`, `retention.rs`, `seed.rs` | none |
| `storage` | `storage.rs`, `s3.rs`: the S3 client, the bucket settings, `/admin/storage*`, the mover and the sweep (`storage.Tick`, which the `status` scheduler calls each tick), and `storage.Read` for blobs in `s3` | none |

Source maps in `errortrack`:

| Rust | Go |
|---|---|
| `errors/sourcemaps.rs` | `errortrack/sourcemaps.go` |
| `errors/sourcemap_cache.rs` | `errortrack/sourcemap_cache.go` (`readSourcemapBlobs` reads the blobs of a row in `s3` through `storage.Read`) |
| `crates/errors/src/artifact_bundle.rs` | `errortrack/artifact_bundle.go` |
| `crates/errors/src/sourcemap_resolve.rs` | `errortrack/sourcemap_resolve.go` |
| crates `symbolic-sourcemapcache` (writer, lookup), `sourcemap` (decoding) | `errortrack/sourcemap`: `sourcemap.go`, `decode.go`, `json.go` |
| crate `js-source-scopes` (`SourceContext`, `NameResolver`, `ScopeIndex`) | `errortrack/sourcemap/scopes.go` |
| `extract_scope_names` of `js-source-scopes`, over the `swc_ecma_parser` lexer and parser | `errortrack/sourcemap/scopes_parse*.go`. `TestScopesOracle` compares it with the Rust crate when `SCOPES_ORACLE` names the oracle's output |

Notes on the split:

- `status` sends channel mail through the SMTP transport that `accounts` exports.
- `insights` imports `accounts` for domain verification (`verify.rs`).
- `errortrack` imports `insights` for `browser.rs` (`HostOf`, `IsBot`, `IsLocalHost`, `RequestHost`, `HostAllowed`), `clean_host` (`CleanHost`), `parse_user_agent` (`ParseUserAgent`), and the header reading of axum's `to_str` (`HeaderText`). It imports `status` for `notify::deliver` and `telemetry` for `trace_has_spans`.
- `ops` imports `status` for `PageBanner` and `WithoutSecrets` (the dashboard), and calls `App.AuthenticateToken` for MCP.
- `internal/scrub` is called by `errortrack`, `telemetry`, and `insights`. Its three signatures are fixed.
- `ops` embeds the OpenAPI document through `openapi` (`openapi.V1`).
- Files a package embeds from the Rust tree (`insights/tracker.js`, the `isbot` patterns) are copied into the Go package, because the Rust tree was deleted.

## Fixed entry points

`server` and `cmd/owlee` call these. Keep the names and signatures.

| Package | Function |
|---|---|
| every domain package | `Register(r *app.Routes, a *app.App)` |
| `accounts`, `insights`, `errortrack` | `Boot(ctx, a) error`, after migrations, in every command |
| `status` | `Start(ctx, a)`, the scheduler loop, in `serve` only |
| `status` | `RunAgent(ctx, server, token, configPath, targets) error` |
| `accounts` | `SetupURL`, `InitializeSetupToken`, `RotateSetupToken`, `CreateAccount`, `DisableAccount`, `ResetPassword` |
| `insights`, `errortrack` | `SeedDemo(ctx, a, scope) error` |
| `ops` | `Seed(ctx, a) (bool, error)`, `RefuseSeedInProduction` |
