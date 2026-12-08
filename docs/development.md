# Development

## Run from source

You need Go 1.27 (the `go` line of `go.mod`) and [Bun](https://bun.sh) 1.2 or newer.

```bash
cd apps/web && bun install && bun run build
export OWLEE_ENV=development   # unset means production
go run ./cmd/owlee seed
go run ./cmd/owlee serve --listen 127.0.0.1:43123
```

Open http://127.0.0.1:43123.

`seed` creates a local demo and does nothing if an account already exists. It also marks setup complete, so a seeded database does not print a setup URL:

- email `test@example.com`
- password `password`
- a coolLabs status page, a demo analytics site (`coolify.io`, public id `pub_coollabs_demo`), short links at `/go/coolify` and `/go/docs`, and demo error apps (`Checkout`, `API`) with sample events

`./scripts/dev run` runs `seed` before it starts the server. `scripts/dev` sets `OWLEE_ENV=development` unless it is already set. `seed` refuses to run in production, which is also the mode when `OWLEE_ENV` is unset. A fresh database uses the setup URL below, not this password.

The database file is `data/owlee.sqlite`. The Docker default is `/var/lib/owlee/owlee.sqlite`. A custom `OWLEE_DATABASE_PATH` is used as written. Migrations run on startup.

Without Bun on the PATH, `go test ./...` still works. The binary embeds a placeholder page when `apps/web/dist` is missing, so it compiles before the UI is built.

Copy `.env.example` to `.env.local` if you want the variables written down. The process reads the environment directly. `./scripts/dev run` sources `.env.local` when that file exists.

## scripts/dev

```bash
./scripts/dev setup
./scripts/dev run      # API on 127.0.0.1:43124, Vite on 127.0.0.1:43123
./scripts/dev test
./scripts/dev build    # release binary with the UI embedded
```

`scripts/dev` only wraps the Go and Bun commands. The same commands are `bun install --frozen-lockfile` in `apps/web`, `go test ./...`, and `CGO_ENABLED=0 go build -o bin/owlee ./cmd/owlee` after `bun run build`. `./scripts/dev conformance` runs the black-box suite in [`conformance/`](../conformance/README.md) against the binary. Run `./scripts/dev` without a command for the list.

Frontend dev proxies `/api` to the Go process. Production does not proxy: the binary serves both.

## Tests

```bash
./scripts/dev test           # go vet ./... and go test ./...
./scripts/dev conformance    # the black-box suite against bin/owlee
```

Unit tests in `internal/` cover assertions, the failure threshold, uptime math (maintenance is excluded), slugs, incident resolution, and the migration runner. The [conformance suite](../conformance/README.md) starts the binary and drives it over HTTP and the CLI: setup tokens, registration and SMTP settings, read-only members, email links for registration and password reset, sessions, the origin check, checks, incidents, status pages, signed webhooks, agents, error ingest, API tokens and their scopes, the MCP endpoint, and analytics with short links.

Postgres tests run only when `OWLEE_TEST_POSTGRES_URL` is set:

```bash
export OWLEE_TEST_POSTGRES_URL=postgres://owlee:owlee@127.0.0.1:5432/owlee_unit
```

The `internal/` packages share that database, and `./scripts/dev test` migrates it first. For the conformance suite, the URL names a server whose user can create databases: each test gets a database of its own.

## Load measurement

`conformance/load` sends a large amount of each kind of data to one server: errors, analytics, PostHog, OTLP logs and traces, replays and source maps. Then it reads the UI routes. For each phase, it reports CPU, RSS, latency and failed requests in `result.json`. It runs only with `OWLEE_LOAD=1` and takes about 10 minutes at scale 1. A binary built with `-tags pprof` also serves the Go profiles at `OWLEE_PPROF_LISTEN`, and the test saves the heap, allocation and CPU profiles of each phase:

```bash
CGO_ENABLED=0 go build -tags pprof -o /tmp/owlee-pprof ./cmd/owlee
cd conformance
OWLEE_LOAD=1 OWLEE_BIN=/tmp/owlee-pprof OWLEE_PPROF_LISTEN=127.0.0.1:6061 OWLEE_LOAD_OUT=/tmp/owlee-load \
  go test ./load -run TestLoad -v -timeout 40m
```

`OWLEE_LOAD_SCALE` multiplies the data, `OWLEE_LOAD_WORKERS` sets the concurrent senders (default 16), and `OWLEE_LOAD_KEEP_DB=1` keeps a copy of the SQLite database for `EXPLAIN QUERY PLAN`. The database can be several GB, so set `TMPDIR` to a disk when `/tmp` is a RAM disk.

## Migrations

A migration is applied once, inside a transaction, and its SHA-256 is stored in `schema_migrations`. A later binary with different SQL for that version refuses to start. Make a new migration with `./scripts/dev new-migration <name>`. It makes `migrations/<UTC timestamp>_<name>.sql`, so parallel branches do not collide. The binary embeds the files and refuses a version that is not a timestamp or a duplicate version. Do not edit a migration after it is merged.

## How this maps to Orbit

Owlee follows [Orbit](https://github.com/coollabsio/orbit)'s layout and leaves out its realtime stack (websockets, live sync, collaborative editing).

| Orbit | Owlee |
| --- | --- |
| `apps/server` binary embeds the web app | `cmd/owlee`, binary name `owlee` |
| `crates/platform` (config, db, auth, migrations) | `internal/platform` |
| `crates/orbit` domain rules | `internal/status` |
| `apps/web` Vite, React, Tailwind | `apps/web` |
| SQLite file, or Postgres via `ORBIT_DATABASE_URL` | SQLite file, or Postgres via `OWLEE_DATABASE_URL` |
| `MigrationRunner`, checksums in `schema_migrations` | same |
| Argon2id passwords, random session tokens | same, sessions stored in the database |
| Initial setup URL, `setup-token rotate`, closed registration | same: one-time `/setup?token=`, then the root user opens registration in Admin after SMTP |
| `platform::jobs` worker | `scheduler`: a lease row plus the check loop |
| `scripts/dev`, multi-stage Dockerfile, `deploy/compose.yaml` | same roles |

The domain follows [OpenStatus](https://github.com/openstatusHQ/openstatus): monitors, check history, status pages and components, incident timelines, maintenance, and a notification provider list. Hosted regions and billing are not in this MVP. The Owlee process runs its own checks with `region = local`. [Agents](usage.md#agents) are the private locations: their results use the agent name as the region.

The interface takes Coolify's dark shell with a blue accent in place of Coolify's purple. The public page takes the OpenStatus layout: one banner, a component list with uptime bars, maintenance, and incidents.

## Layout

```
cmd/owlee       The owlee binary: serve, agent mode, and the CLI commands
internal        API, scheduler, checker, error ingest, analytics, short links, repositories; see internal/README.md
migrations      SQL migrations for SQLite and Postgres
openapi         The OpenAPI document of the token API
conformance     Black-box test suite that runs the binary
apps/web        React dashboard, public status page, and public share pages
deploy          Docker Compose
docs            Install, configuration, usage and development guides, design specs, README screenshots
examples        PHP, JavaScript, and Rust programs that send errors
```
