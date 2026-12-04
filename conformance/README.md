# Conformance suite

Black-box tests for the `owlee` binary. Each test starts the binary named by `OWLEE_BIN` as a subprocess on a free port with its own database, then drives it over HTTP and the CLI. The suite judges the Rust and the Go implementation with the same assertions.

## Run

Against the Rust binary:

```sh
cargo build --release -p owlee-server
cd conformance
OWLEE_BIN=$PWD/../target/release/owlee go test ./...
```

Against the Go binary, point `OWLEE_BIN` at it instead.

The full run takes about two minutes. One test waits out the 120 second agent grace period. Add `-short` to skip it.

To run on Postgres, also set `OWLEE_TEST_POSTGRES_URL` to a server URL whose user can create databases. Each test gets a fresh database, dropped when the test ends. Tests run in parallel and each server opens its own pool, so the default limit of 100 connections is too low. Start the server with a higher `max_connections`:

```sh
docker run --rm -d --name owlee-conformance-pg -p 127.0.0.1:25432:5432 \
  -e POSTGRES_USER=owlee -e POSTGRES_PASSWORD=owlee postgres:17 -c max_connections=2000
OWLEE_TEST_POSTGRES_URL='postgres://owlee:owlee@127.0.0.1:25432/postgres?sslmode=disable' \
OWLEE_BIN=$PWD/../target/release/owlee go test ./...
```

The harness reads `/proc` to confirm that the started process owns its port, so another test's server never answers in its place. Off Linux it skips that check.

## Layout

- `harness/` starts the server (`harness.Start`) and creates callers. `Owner` completes setup with the token from the `Initial setup URL` line on stderr. `Editor` and `Member` are invited accounts. `Editor` owns its own workspace and `Member` reads someone else's.
- One package per area (`auth/`, `flow/`, `errors/`, and so on). Each package ports one Rust integration test file in `apps/server/tests/`.
- `differential/` runs the same requests against two binaries and compares every response and stored row. Set `OWLEE_RUST_BIN` and `OWLEE_GO_BIN`; without both it skips.
- `rollback/rehearse.sh` is the upgrade and rollback rehearsal of the live deployment on one Docker volume: the Rust image creates data, the Go image takes over, then the Rust image reads what Go wrote. Run `rollback/rehearse.sh sqlite`, `postgres`, or `all` (default). It needs Docker, curl, jq, and openssl.
- `tools/routes.py` prints the route inventory from the Rust router source. `tools/checkrefs.py` checks the `file:line` references in the Go rewrite spec.

Some behavior has no HTTP or CLI path, such as time passing or a scheduler tick. Those tests use environment variables, short real waits, or direct SQL on the test database. Each such place carries a `// hook:` comment, so `grep -rn '// hook:' conformance` lists them all.
