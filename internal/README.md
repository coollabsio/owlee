# Go packages

`go.mod`, `internal/platform`, `internal/app`, `internal/quota`, `internal/server`,
`internal/apptest`, and `cmd/owlee` are the shared base: a change there reaches
every package, so run all of `go test ./...` and the conformance suite after
it. Read `CONVENTIONS.md` before you write code.

## Import order

A package may import the packages above it in this list, and no package below it.

1. `internal/platform`, `internal/platform/secretbox`
2. `internal/app`, `internal/quota`, `internal/scrub`, `internal/strictjson`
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
| `Hooks.PruneExpired` | `ops` (retention) | the `status` scheduler, hourly |
| `Hooks.HostRedirect` | `insights` (custom-domain short links) | `server`, before the web app is served |
| `Hooks.StatusPageMeta`, `Hooks.StatusPageHost` | `status` (public status pages) | `server`, for the HTML of a status page and of its custom hostname |
| `Hooks.PosthogException` | `errortrack` (the error intake) | `insights`, for a `$exception` event of a site that names an error app |
| `Hooks.PosthogRecording` | `errortrack` (the replay intake) | `insights`, for the `$snapshot` events of a site that names an error app |

## Shared base

| Package | Holds |
|---|---|
| `internal/platform` | config, database, migrations runner, IDs, time, password and token hashing, logging |
| `internal/platform/secretbox` | encryption of secrets at rest |
| `migrations` | the embedded SQL migrations (`server.Migrations`) |
| `internal/app` | `app.App`, `app.Limits`, `app.Error`, routes and route groups, authentication and authorization (`auth.go`), request body checks (`body_check.go`), JSON output (`app.MarshalJSON`, `app.WriteJSON`), paging, outbound HTTP, background work |
| `internal/quota` | ingest quotas |
| `internal/scrub` | secret and personal data filters |
| `internal/strictjson` | a strict JSON parser with exact error texts |
| `internal/server` | boot, security headers, static assets |
| `cmd/owlee` | the command line |

## Domain packages

| Package | Holds |
|---|---|
| `accounts` | setup, auth, sessions, users, invitations, workspaces, API tokens, instance settings, domain verification and hostnames, update check, SMTP transport |
| `status` | monitors, checks, the scheduler, agents, status pages, incidents, maintenances, notification channels and deliveries, public status reads |
| `insights` | web analytics, PostHog intake, short links, bot and browser detection |
| `errortrack` | Sentry-compatible error and replay intake, issues, source maps |
| `telemetry` | OTLP logs and traces |
| `ops` | dashboard, MCP, OpenAPI, retention, demo seed |
| `storage` | the S3 client, bucket settings, `/admin/storage*`, the mover and the sweep (`storage.Tick`, which the `status` scheduler calls each tick), and `storage.Read` for blobs in `s3` |

`errortrack/sourcemap` builds the lookup cache for a minified file and its
source map, and finds the function name of a position with its own JavaScript
lexer and parser (`scopes_parse*.go`). `TestScopesOracle` compares the names
with the output of the reference implementation when `SCOPES_ORACLE` names that
output.

Notes on the split:

- `status` sends channel mail through the SMTP transport that `accounts` exports.
- `status` imports `accounts` for domain verification of status page hostnames. `accounts` also holds `CleanHost`, `DNSName` and `HostInUse`, which status pages and short-link hosts share, so a hostname serves one of them only. Its proxy endpoints list the custom hostnames of both: `GET /api/tls-allowed` (Caddy on-demand TLS) and `GET /api/traefik` (Traefik HTTP provider).
- `insights` imports `accounts` for domain verification.
- `errortrack` imports `insights` for host and bot checks (`HostOf`, `IsBot`, `IsLocalHost`, `RequestHost`, `HostAllowed`), `ParseUserAgent`, and `HeaderText`. It imports `status` to deliver notifications and `telemetry` to check whether a trace has spans.
- `ops` imports `status` for `PageBanner` and `WithoutSecrets` (the dashboard), and calls `App.AuthenticateToken` for MCP.
- `internal/scrub` is called by `errortrack`, `telemetry`, and `insights`. Its four functions (`RawEvent`, `IsSensitive`, `Query`, `Text`) keep their signatures.
- `ops` embeds the OpenAPI document through `openapi` (`openapi.V1`).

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
