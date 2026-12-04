# Conventions for domain packages

The contract is `docs/specs/2026-11-25-go-rewrite-design.md`. Read its route
inventory for your package and all of section 5 (behavior traps) first. The Go
binary replaced the Rust binary on the same database, and the Rust server was
removed. The SQL text, the JSON, and the status codes stay as the Rust code had them, and
the rollback rehearsal (`conformance/rollback`) still runs the last Rust image
on the data Go writes. `README.md` in this directory says which Rust modules
each package ported; read them in git history before the removal.

## Database

- `a.DB` is a `*platform.Database`. `a.DB.Begin(ctx)` returns a `*platform.Tx`.
  Both are a `platform.Querier`, so a query function takes a `platform.Querier`.
- Copy the SQL text from Rust unchanged, with its `$1` placeholders. They bind
  by number on both engines, so a reused or out-of-order number works. The
  error store's `?` queries need the same `?` to `$n` rewrite that
  `errors/store.rs` has.
- Bind `int64`, `string`, `float64`, `[]byte`, or nil. Bind an id as
  `id.String()` or as a `platform.ID`. Bind a timestamp as `.Millis()`.
- Flags are BIGINT 0 or 1. Bind `platform.Bit(b)` and read with
  `platform.Flag(n)`. Never bind a Go `bool`.
- A nullable value is a nil pointer, a `sql.Null*`, `platform.NullID`, or
  `platform.NullTimestamp`. A NULL float needs no special type in Go.
- Keep `CAST(COUNT(*) AS BIGINT)` and `CAST(SUM(…) AS BIGINT)` as Rust wrote
  them. Postgres returns `numeric` for a bare `SUM`.
- A read-then-write path uses `a.DB.BeginImmediate(ctx)` wherever Rust calls
  `begin_immediate`. Write `defer tx.Rollback()` and end with `tx.Commit()`.
- Branch on `db.Backend()` only where Rust branches on `Backend`.
- `sql.ErrNoRows` is the "no row" case of `QueryRowContext(...).Scan`.

## Handlers and errors

- A handler is `func(w http.ResponseWriter, r *http.Request) error`. Return
  `app.NotFound()`, `app.Field("name", "message")`, `app.Validation(fields)`,
  `app.Conflict(detail)`, `app.Forbidden(detail)`, `app.BadRequest(detail)`,
  or `app.Limited(secs)`. Return a database error as it is: the router logs it
  and sends 500. Do not write the response and also return an error.
- Write a success with `app.WriteJSON(w, status, value)`. It prints like
  serde_json. Other JSON that Rust printed with serde (stored payloads,
  webhook bodies) goes through `app.MarshalJSON`. Struct fields print in declaration order, so declare them in the
  Rust order. A Rust `json!({…})` object and a `serde_json::Value` print keys
  sorted: use a map, or a struct with sorted fields. `Option` without
  `skip_serializing_if` prints `null`: use a pointer without `omitempty`.
- Read a JSON body with `app.DecodeJSON(r, &body)`. It returns axum's
  415, 413, 400, and 422. Keys match the tag exactly, as serde does. A field is required unless it is a pointer (an
  `Option`) or its tag has `omitempty` (the Go form of `#[serde(default)]`).
- Read a path id with `app.PathID(r, "id")`. Read other path values with
  `r.PathValue`. A query value that does not parse is `app.BadQuery(detail)`.
- Lists use `app.ParsePaging`, `Paging.Fetch`, and `app.Finish`.

## Authentication and authorization

- `a.RequireUser(r)`: the session cookie only. `a.RequireRoot(r)` and
  `a.RequireInstallationAdmin(r)` guard instance settings and `/admin/*`.
- `a.RequireMember(r)`: the session user in the workspace of the
  `X-Owlee-Workspace` header, or the owner of an API token. Call it first in
  every workspace handler.
- Every query after it filters by `member.WorkspaceID`, directly or through a
  join on `projects.workspace_id`. A record of another workspace is
  `app.NotFound()`, never 403. Do not load a row by id alone and check after.
- A write calls `member.RequireEditor()`. A create body's `project_id` goes
  through `member.RequireProjectForCreate`. A list's `?project=` goes through
  `app.ResolveProjects`, which also applies the token's limit, and binds the
  result with `Projects.SQL` and `Projects.Args`. Errors, whose limit also
  names apps, reads `app.RequestedProject`. A lookup by id calls
  `member.RequireVisible` on the record's project, and a workspace-wide route
  calls `member.RequireUnlimited`. Port every limit check of the Rust handler,
  in the Rust order.
- `a.RequireRoot(r)` and `a.RequireInstallationAdmin(r)` accept the session or
  a token with the `admin` scope, so register their routes with
  `r.Product(app.ProductAdmin, …)`.
- Write the audit row with `app.Audit` where Rust calls `audit`.
- Agent, DSN, OTLP, and MCP credentials are yours to parse. Their header rules
  differ (spec 2.14, 2.10, 2.15). Compare secrets by `platform.HashToken`
  lookup, as Rust does.
- Rate limits are in `a.Limits`. The client address is `app.ClientOf(a.Config, r)`.
- Secrets at rest use `secretbox.Seal` and `secretbox.Open` with the same
  associated data string as Rust.

## Routes

Register in your package's `Register`. A pattern is `"METHOD /path/{name}"`,
and `{name...}` takes the rest of the path.

| Method | Prefix | Use |
|---|---|---|
| `r.Cookie` | `/api` | The default. Origin check on writes. API tokens get 403 |
| `r.Product(product, …)` | `/api` | Routes of `api_tokens::product_routes` only. The product is the row of `app.Products` whose scope the token needs. MCP reaches these routes only |
| `r.Open` | `/api` | Agent, MCP, OpenAPI, and the public reads that take no auth (`/public/*`). No origin check |
| `r.Ingest` | `/api` | Public ingest that reads the raw body with its own cap |
| `r.Root` | none | `/otlp/*`, `/data.js`, `/go/{slug...}` |

Choose the group the Rust router put the route in (`routes.rs:46-145`). A
route in the wrong group loses its CSRF or token guard.

## State and background work

- State of your package alone lives in `app.State(a, newState)`, not in a
  package variable.
- The only loop is the `status` scheduler. Work that runs on its tick is called
  from there, or through `app.Hooks` when the import order forbids the call.
- Start every goroutine with `app.Go(name, fn)`. It logs a panic and keeps the
  process, as a lost tokio task did. A loop recovers per round with
  `defer app.Recover(name)`, so one bad round does not end the loop.
- Work that outlives its request takes `app.Detached(ctx, limit)`, not
  `context.WithoutCancel`, and logs its error with `slog`. The limit is what
  ends a wait for a database connection: `database/sql` has no acquire timeout.
  Use `app.DetachedQueries` for work that only talks to the database.
  `TestBackgroundWorkIsGuarded` in `internal/server` fails on a bare `go`
  statement and on a bare `context.WithoutCancel`.
- Outbound requests use `a.HTTP.Follow`, `a.HTTP.Direct`, or `a.HTTP.Webhook`,
  each with a context deadline. They send no `Accept-Encoding`, as reqwest
  without its gzip feature. A client you build yourself sets
  `DisableCompression`.

## Tests

- HTTP tests live in an external test package (`package status_test`) and use
  `apptest.New(t)`, `env.EditorSession(t)`, `env.MemberSession(t, id)`, and
  `env.Do`. `apptest.Each` runs a test on SQLite and on Postgres when
  `OWLEE_TEST_POSTGRES_URL` is set.
- Port the Rust tests of your modules. Assert literal status codes and bodies.
- Every workspace route gets a test that a member of another workspace gets 404.
- Before you finish: `gofmt -l .`, `go build ./...`, `go vet ./...`,
  `go test ./...`.
