# Development

## Run from source

You need Go 1.27 (the `go` line of `go.mod`) and [Bun](https://bun.sh) 1.2 or newer.

```bash
cd apps/web && bun install && bun run build
export OWLEE_ENV=development   # unset means production
go run ./cmd/owlee seed
go run ./cmd/owlee serve --listen 127.0.0.1:43123
```

Open http://127.0.0.1:43123 and sign in as `test@example.com` with password `password`.

`seed` creates demo data and marks setup complete. It does nothing if an account already exists, and it refuses to run in production.

The database is `data/owlee.sqlite`. Migrations run on startup.

Without a built UI, the binary serves a placeholder page, so `go test ./...` works without Bun.

To keep variables in a file, copy `.env.example` to `.env.local`. `./scripts/dev run` reads it.

## scripts/dev

```bash
./scripts/dev setup
./scripts/dev run      # seed, then API on 127.0.0.1:43124 and Vite on 127.0.0.1:43123
./scripts/dev test
./scripts/dev build    # release binary with the UI embedded
```

`scripts/dev` sets `OWLEE_ENV=development` unless it is already set. Vite proxies `/api` to the Go process. Run `./scripts/dev` without a command for the list.

## Tests

```bash
./scripts/dev test           # go vet ./... and go test ./...
./scripts/dev conformance    # the black-box suite against bin/owlee
```

The [conformance suite](../conformance/README.md) starts the binary and drives it over HTTP and the CLI.

Postgres tests run only when `OWLEE_TEST_POSTGRES_URL` is set:

```bash
export OWLEE_TEST_POSTGRES_URL=postgres://owlee:owlee@127.0.0.1:5432/owlee_unit
```

The `internal/` packages share that database. For the conformance suite, the user must be able to create databases: each test gets its own. The MySQL probe test runs only when `OWLEE_TEST_MYSQL_URL` is set.

## Load measurement

`conformance/load` sends a large amount of each kind of data to one server, then reads the UI routes. It writes CPU, RSS, latency and failed requests per phase to `result.json`. It runs only with `OWLEE_LOAD=1` and takes about 10 minutes at scale 1. With a binary built with `-tags pprof` and `OWLEE_PPROF_LISTEN` set, it also saves heap, allocation and CPU profiles per phase:

```bash
CGO_ENABLED=0 go build -tags pprof -o /tmp/owlee-pprof ./cmd/owlee
cd conformance
OWLEE_LOAD=1 OWLEE_BIN=/tmp/owlee-pprof OWLEE_PPROF_LISTEN=127.0.0.1:6061 OWLEE_LOAD_OUT=/tmp/owlee-load \
  go test ./load -run TestLoad -v -timeout 40m
```

`OWLEE_LOAD_SCALE` multiplies the data, `OWLEE_LOAD_WORKERS` sets the concurrent senders (default 16), and `OWLEE_LOAD_KEEP_DB=1` keeps the SQLite database. It can be several GB, so set `TMPDIR` to a disk when `/tmp` is a RAM disk.

## Migrations

Make a migration with `./scripts/dev new-migration <name>`. It creates `migrations/<UTC timestamp>_<name>.sql`. Do not edit a migration after it is merged: Owlee stores the checksum of each applied migration and refuses to start when the SQL changes.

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
