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

### Sample activity

Run `./scripts/dev samples` from the repository root after the first `./scripts/dev run`.
Select the `coolLabs` workspace and `All projects`. Both UIs read the same development database.
The command requires the original demo owner, website, short link and Checkout app.
It leaves existing accounts and configuration in place. The command creates a paused API token and
a demo agent. It discards their credentials.

Open `Logs`, `Traces` or `Services` to follow checkout and payment requests.
Open the payment timeout under `Errors` to see its trace and replay.
The demo site has recent visitors, signups, performance data and a feature flag.
The public reports are at `/share/sites/coollabs` and `/share/links/coolify-link`.

Run `./scripts/dev samples` again to add a fresh batch when the realtime window expires.
Runs within two minutes of a successful run skip the new batch. Sample activity counts toward development quotas.

### Compare React and Svelte

The release build ships both UIs. Svelte (New) is the default. React (Classic) stays as a fallback for one
release. A user picks it in `Profile` > `Appearance` > `Interface`, which keeps the choice in this browser.

To compare them, open the Vite URL from `OWLEE_PUBLIC_ORIGIN` in two tabs. Add `?ui=react` to one URL and
`?ui=svelte` to the other. Use `&ui=svelte` if the page already has a query string. Owlee loads the selected UI,
removes the switch from the URL, and keeps the choice for that tab across reloads. It overrides the choice in
Appearance for that tab. Both tabs use the same API and cookies. A change to workspace data in either tab affects
both.

Run these commands from `apps/web` after `bun install`.

```bash
bun run check:svelte
bun run build                    # both UIs in dist/ for the embedded UI
bun run compare:ui               # seeded development server on http://127.0.0.1:43123
```

For a custom origin, pass its full Vite URL as the last argument to `bun run compare:ui`.
The comparison needs `agent-browser` on PATH or its executable path in `AGENT_BROWSER`. It signs in with the
prefilled development account in two isolated browser sessions. It compares page titles, headings, text, local
links, control types and content dimensions for each Svelte route and an unknown path. It reports browser
errors and exits with a nonzero status on differences. Use stable seed data because live values can change between
reads. A `missing record` result compares the fallback screens. Check those routes with valid links separately.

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
apps/web        React and Svelte versions of the dashboard, public status page, and public share pages
deploy          Docker Compose
docs            Install, configuration, usage and development guides, design specs, README screenshots
examples        PHP, JavaScript, and Rust programs that send errors
```
