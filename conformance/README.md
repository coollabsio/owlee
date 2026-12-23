# Conformance suite

Black-box tests for the `owlee` binary. Each test starts the binary named by `OWLEE_BIN` with its own database and drives it over HTTP and the CLI.

## Run

```sh
CGO_ENABLED=0 go build -o bin/owlee ./cmd/owlee
cd conformance
OWLEE_BIN=$PWD/../bin/owlee go test ./...
```

`./scripts/dev conformance` does the same. A full run takes about two minutes. Add `-short` to skip the slow agent test.

Set `SENTRY_CLI` to a sentry-cli 2.x binary to also upload source maps with it (`npm i @sentry/cli` puts one in `node_modules/.bin/sentry-cli`). Without it, that test is skipped.

To run on Postgres, also set `OWLEE_TEST_POSTGRES_URL` to a server whose user can create databases. Each test gets its own database. The default limit of 100 connections is too low, so raise `max_connections`:

```sh
docker run --rm -d --name owlee-conformance-pg -p 127.0.0.1:25432:5432 \
  -e POSTGRES_USER=owlee -e POSTGRES_PASSWORD=owlee postgres:17 -c max_connections=2000
OWLEE_TEST_POSTGRES_URL='postgres://owlee:owlee@127.0.0.1:25432/postgres?sslmode=disable' \
OWLEE_BIN=$PWD/../bin/owlee go test ./...
```

## Layout

- `harness/` starts the server (`harness.Start`) and creates callers: `Owner` completes setup, `Editor` owns its own workspace, and `Member` reads someone else's.
- One package per area (`auth/`, `flow/`, `errors/`, and so on).

Behavior without an HTTP or CLI path, such as a scheduler tick, uses environment variables, short waits, or direct SQL. Each such place has a `// hook:` comment: `grep -rn '// hook:' conformance` lists them.
