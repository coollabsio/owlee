# Owlee

Owlee is a self-hosted uptime monitor, status page, incident desk, error tracker, and cookieless web analytics tool from [coolLabs](https://github.com/coollabsio), the team behind [Coolify](https://github.com/coollabsio/coolify). One Go binary serves the API, runs the checks, and hosts the React app. SQLite is the default database. Postgres is the same schema and the same queries, selected with a URL.

> [!WARNING]
> Owlee is early software, and 0.1.0 is its first release. Do not use it for systems where a failure can cause a large financial loss. From 0.1.0 on, each release migrates the database forward when it starts. There is no downgrade. A binary refuses to start on a database that a newer release migrated. Back up before you upgrade, and pin a version tag such as `ghcr.io/coollabsio/owlee:0.1.0` instead of `latest`. The API and the configuration can still change between releases. [Upgrading](#upgrading) has the steps.

![Dashboard](docs/screenshots/dashboard.png)

![Public status page](docs/screenshots/status-page.png)

## What it does

- HTTP and TCP monitors with an interval, a timeout, an expected status, a body assertion, and a latency line that marks a check degraded.
- A scheduler in the API process. Repeated failures move a monitor to down and open an incident. A later success resolves that automatic incident.
- Public status pages on a slug (`/status/coollabs`) with components, 90-day uptime bars, and a banner.
- Incidents with the OpenStatus timeline: investigating, identified, monitoring, resolved.
- Maintenance windows. Checks inside a window are stored and are not counted as downtime.
- Notifications. Email (SMTP), signed webhooks, Slack and Discord.
- Agents for private networks. An agent runs checks on targets that only a VPC or Docker network can reach, such as an internal database.
- Cookieless web analytics. A site gets a public id and a `/data.js` snippet. Page views, custom events, and Core Web Vitals are grouped without cookies. PostHog's SDKs for web, mobile, and servers can send events too. The client address is hashed into a visitor id and is not stored.
- A link shortener. Links live on a hostname you add, and also at `/go/{slug}` on this server, with click counts, referrers, and an optional public page.
- Error tracking. Create an error app, copy its Sentry DSN, and point an official Sentry SDK at it. Issues group on a fingerprint, with a short id such as `CHECKOUT-1`, stack traces, breadcrumbs, tags, and the raw event.
- Session replay. An error app stores the replays that the Sentry browser SDK records, plays them back, and links them to error events. Replays are off for each app until an editor turns them on.
- Mobile error tracking. Upload ProGuard and R8 mappings, and the Java frames of a shrunk Android build are readable.
- Logs. A telemetry source receives OpenTelemetry (OTLP/HTTP) logs. Search and filter them, follow a live tail, and open the logs of an error's trace.
- Traces. A telemetry source receives OTLP traces. Owlee shows a service list and a span waterfall, and links a trace to its error issue.
- A PostHog-compatible intake at `/api/posthog`. PostHog's SDKs send analytics, errors, logs, and posthog-js recordings, which are stored as replays.

## Planned

This feature is not built yet. The idea for metrics, logs, and traces comes from [DataCat](https://github.com/replit/datacat). Their design is in [docs/specs/2026-11-19-observability-design.md](docs/specs/2026-11-19-observability-design.md).

- Metrics. Receive OpenTelemetry (OTLP/HTTP) metrics, show charts, and alert when a value crosses a line.

## Run it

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

### Postgres

Leave the SQLite path in place (it is unused for data) and set `OWLEE_DATABASE_URL`.

```bash
export OWLEE_DATABASE_URL=postgres://owlee:owlee@127.0.0.1:5432/owlee
go run ./cmd/owlee serve --listen 127.0.0.1:43123
```

The URL must start with `postgres://` or `postgresql://`. Integer columns are `BIGINT` so one SQL file decodes as a 64-bit integer on both engines. A migration is applied once, inside a transaction, and its SHA-256 is stored in `schema_migrations`. A later binary with different SQL for that version refuses to start. Make a new migration with `./scripts/dev new-migration <name>`. It makes `migrations/<UTC timestamp>_<name>.sql`, so parallel branches do not collide. The binary embeds the files and refuses a version that is not a timestamp or a duplicate version. Do not edit a migration after it is merged.

Copy `.env.example` to `.env.local` if you want the variables written down. The process reads the environment directly. `./scripts/dev run` sources `.env.local` when that file exists.

Email delivery needs SMTP. Without it, an email channel is saved and each send is recorded as skipped:

```bash
export OWLEE_SMTP_HOST=smtp.example.com
export OWLEE_SMTP_PORT=587
export OWLEE_SMTP_FROM=status@example.com
```

Webhook channels can set a secret. The body is posted as JSON with `X-Owlee-Signature: sha256=<hmac-sha256>`.

In production, webhook, Slack, and Discord channels refuse loopback, private, link-local, and other non-public addresses. Owlee checks the address that it connects to, after DNS, and does not follow redirects. To send to a receiver on your own network, set `OWLEE_ALLOW_PRIVATE_WEBHOOKS=true`. Development allows private addresses. Monitors have their own setting, `OWLEE_MONITOR_PRIVATE_TARGETS` ([Configuration](#configuration)).

### First-run setup

A new database has no open sign-up. The login page does not offer "Create one". On first start the server prints one line to stderr (standard error, not the JSON logs):

```text
Initial setup URL: http://127.0.0.1:43123/setup?token=...
```

Open that URL and create the owner account. That account is the root user. Do not keep a copy of the token. It expires after 30 minutes, and a later start does not print it again while it is still valid. After the owner exists, setup cannot run again and public registration stays closed.

If the token is lost or expired before use, replace it. On SQLite, stop Owlee first (the server owns the database file). On Postgres the command can run while Owlee is up:

```bash
owlee setup-token rotate
# optional: owlee setup-token rotate --origin https://status.example.com
```

`setup-token init` prints a URL only when setup is unfinished and no unused token is stored. Rotation invalidates the previous unused token.

The root user opens registration in Admin. It stays closed until a mail server is saved there, or `OWLEE_SMTP_HOST` and `OWLEE_SMTP_FROM` are set, and the root user turns Open registration on. Clearing the saved mail server closes registration again. `OWLEE_OPEN_SIGNUP` is ignored. A person who opens `/register` enters an email address, and Owlee mails a link that works once, for 24 hours. The link opens a page where they choose a password. If the address already has an account, the mail says so instead, and the page shows the same message in both cases. `/forgot-password` mails a reset link that works once, for 1 hour, and the reset signs out every session of that account. Without a mail server, no reset mail is sent and the server logs a warning. Each address gets at most about 3 of these mails an hour.

New accounts are members. A member can read everything but cannot create, change, or delete anything, and cannot see notification channels, which hold webhook URLs and tokens. The root user can mark another account as an installation admin, which can change everything except the instance settings and other installation admins. Every account can change its own password in Account settings, which signs out its other sessions, and can sign out any of its sessions there.

Without a mail server or open registration, add people in either of two ways. When an installation admin sends a workspace invite to an address with no account, the link lets the person choose a name and password, which creates a member account and joins the workspace. The link works once. An invite from a workspace owner who is not an installation admin needs an existing account, so the person registers first or asks an admin. In Admin > Users, an installation admin can create an account with an email and password, disable or enable it, set a new password, or delete it. Disabling and setting a password sign the account out everywhere. A disabled account keeps its data and memberships but cannot sign in. An account that owns a workspace cannot be deleted, so disable it instead. Only the root user can change another installation admin, and the root account itself cannot be changed. On the host, `owlee user` creates, disables, and enables accounts and sets passwords. On SQLite, stop Owlee first:

```bash
owlee user create --email ada@example.com --name Ada    # asks for the password
echo "$PASSWORD" | owlee user set-password --email ada@example.com --password-stdin
owlee user disable --email ada@example.com
owlee user enable --email ada@example.com
```

`owlee user set-password` also works on the root account, so a lost root password can be reset without mail.

Requests that change data with the session cookie must come from `OWLEE_PUBLIC_ORIGIN`. A `POST`, `PUT`, `PATCH`, or `DELETE` with another `Origin`, or with no `Origin` and `Sec-Fetch-Site: cross-site`, gets `403`. Open the dashboard at exactly that origin (`127.0.0.1` and `localhost` are different origins). Error ingest, `POST /api/receive`, `/api/posthog`, the agent routes, and requests with an `Authorization: Bearer owl_...` API token are not checked. `/api/mcp` does its own `Origin` check. The `403` names the origin it received and the one it expected. When `OWLEE_PUBLIC_ORIGIN` is `https://`, the session cookie is `__Host-owlee_session`, otherwise `owlee_session`. It lasts at most 90 days.

In production, `owlee serve` does not start without `OWLEE_PUBLIC_ORIGIN`. Any command refuses a value that is not a bare `http://` or `https://` origin, such as one with a path. A loopback host or plain `http://` starts with a warning, for a test machine or a LAN install.

Every response sends `Content-Security-Policy`, `X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff`, `Referrer-Policy: strict-origin-when-cross-origin`, `Cross-Origin-Opener-Policy: same-origin`, and a `Permissions-Policy` that turns off the camera, microphone, geolocation, and payments. Scripts, styles, images, and fonts load only from Owlee's origin. Public status pages (`/status/{slug}`) and share pages (`/share/...`) can be embedded in an iframe on any site. Every other page refuses framing. Owlee does not send `Strict-Transport-Security`. Set it at the TLS proxy if you want it ([Reverse proxy and TLS](#reverse-proxy-and-tls)).

Secrets saved in the database are encrypted with `OWLEE_APP_KEY`, base64 of 32 bytes (`openssl rand -base64 32`). Production does not start without it. Development uses a fixed public key and logs a warning. Keep the key with your backups. With another key, Owlee cannot read the saved SMTP password; it logs a warning, and the root user must enter the password again in Admin.

When a check cannot connect (DNS, connect, or timeout error), Owlee first tries a TCP connection to `1.1.1.1:443`, `8.8.8.8:443` and `9.9.9.9:443`. If none of them answer, the problem is the Owlee host's own network. Owlee then does not record the check, does not change the monitor state, and sends no alert. The result is cached for 10 seconds. If the host cannot reach the internet by design, set hosts that it can always reach, or turn the check off:

```bash
export OWLEE_CONNECTIVITY_TARGETS=10.0.0.1:53,10.0.0.2:53   # or "off"
```

## Development

```bash
./scripts/dev setup
./scripts/dev run      # API on 127.0.0.1:43124, Vite on 127.0.0.1:43123
./scripts/dev test
./scripts/dev build    # release binary with the UI embedded
```

`scripts/dev` only wraps the Go and Bun commands. The same commands are `bun install --frozen-lockfile` in `apps/web`, `go test ./...`, and `CGO_ENABLED=0 go build -o bin/owlee ./cmd/owlee` after `bun run build`. `./scripts/dev conformance` runs the black-box suite in [`conformance/`](conformance/README.md) against the binary. Run `./scripts/dev` without a command for the list.

Frontend dev proxies `/api` to the Go process. Production does not proxy: the binary serves both.

## Tests

```bash
./scripts/dev test           # go vet ./... and go test ./...
./scripts/dev conformance    # the black-box suite against bin/owlee
```

Unit tests in `internal/` cover assertions, the failure threshold, uptime math (maintenance is excluded), slugs, incident resolution, and the migration runner. The [conformance suite](conformance/README.md) starts the binary and drives it over HTTP and the CLI: setup tokens, registration and SMTP settings, read-only members, email links for registration and password reset, sessions, the origin check, checks, incidents, status pages, signed webhooks, agents, error ingest, API tokens and their scopes, the MCP endpoint, and analytics with short links.

Postgres tests run only when `OWLEE_TEST_POSTGRES_URL` is set:

```bash
export OWLEE_TEST_POSTGRES_URL=postgres://owlee:owlee@127.0.0.1:5432/owlee_unit
```

The `internal/` packages share that database, and `./scripts/dev test` migrates it first. For the conformance suite, the URL names a server whose user can create databases: each test gets a database of its own.

## Docker

```bash
docker build -t owlee:local .
export OWLEE_APP_KEY="$(openssl rand -base64 32)"   # once; store it with your backups
docker run -d --name owlee -p 8080:8080 -v owlee-data:/var/lib/owlee \
  -e OWLEE_APP_KEY="$OWLEE_APP_KEY" \
  -e OWLEE_PUBLIC_ORIGIN=http://localhost:8080 owlee:local
```

The image runs in production mode, so it needs `OWLEE_APP_KEY` and `OWLEE_PUBLIC_ORIGIN`. A plain `http://` origin starts with a warning, because the session cookie is not `Secure`.

`.github/workflows/image.yml` runs the CI tests, then publishes `ghcr.io/coollabsio/owlee` for `linux/amd64` and `linux/arm64`. A push to `main` publishes the tags `main` and the seven-character commit SHA. A release tag such as `v0.1.0` publishes `0.1.0`, `0.1`, and `latest`. A pre-release tag such as `v0.2.0-rc.1` publishes only `0.2.0-rc.1`. So `latest` is the newest stable release, not the tip of `main`. The same workflow can be run by hand from the Actions tab.

To run the published image, pin a version:

```bash
docker run -d --name owlee --restart unless-stopped -p 8080:8080 -v owlee-data:/var/lib/owlee \
  -e OWLEE_APP_KEY="$OWLEE_APP_KEY" \
  -e OWLEE_PUBLIC_ORIGIN=https://status.example.com \
  -e OWLEE_PROXY_HOPS=1 \
  ghcr.io/coollabsio/owlee:0.1.0
```

An `https://` origin means a TLS proxy in front of Owlee, so this example sets `OWLEE_PROXY_HOPS=1`. See [Reverse proxy and TLS](#reverse-proxy-and-tls).

The image listens on `0.0.0.0:8080`, stores SQLite in `/var/lib/owlee`, and uses `owlee healthcheck` for the container check. `deploy/compose.yaml` is the same shape as Orbit's compose file, with Postgres left as a commented service. It refuses to start until `OWLEE_APP_KEY` and `OWLEE_PUBLIC_ORIGIN` are set, in the shell or in `deploy/.env`. Without `OWLEE_IMAGE`, it builds `owlee:local` from the repository. To use the published image instead, run these commands from the repository root:

```bash
export OWLEE_APP_KEY="$(openssl rand -base64 32)"   # once; store it with your backups
export OWLEE_PUBLIC_ORIGIN=https://status.example.com
export OWLEE_IMAGE=ghcr.io/coollabsio/owlee:0.1.0
docker compose -f deploy/compose.yaml pull owlee
docker compose -f deploy/compose.yaml up -d --no-build
```

On a fresh volume the container prints `Initial setup URL` to stderr. Read it from the container logs (`docker logs` or `docker compose logs owlee`), open it in a browser, and create the owner. Set `OWLEE_PUBLIC_ORIGIN` to the URL you will open before the first start so the printed link uses that host. The token is not stored in the image.

If you miss the URL, stop the container (required for the default SQLite volume; leave Owlee running when `OWLEE_DATABASE_URL` is Postgres) and issue another:

```bash
docker stop owlee
docker run --rm -v owlee-data:/var/lib/owlee \
  -e OWLEE_PUBLIC_ORIGIN=https://status.example.com \
  -e OWLEE_APP_KEY="$OWLEE_APP_KEY" \
  ghcr.io/coollabsio/owlee:0.1.0 setup-token rotate
```

With Compose, from the repository root, with the same variables set:

```bash
docker compose -f deploy/compose.yaml stop owlee
docker compose -f deploy/compose.yaml run --rm owlee setup-token rotate
docker compose -f deploy/compose.yaml start owlee
```

### Reverse proxy and TLS

Owlee serves plain HTTP. Put a proxy in front of it for TLS. The proxy must pass the `Host` header, which link domains need, and add the client address to `X-Forwarded-For`.

Owlee reads `X-Forwarded-For` only from a peer in `OWLEE_TRUSTED_PROXIES`. The default is loopback and private networks, which include Docker's networks. `OWLEE_PROXY_HOPS` is the number of proxies that add to the header, and Owlee takes the address that many entries from the right. With the default `0`, Owlee ignores the header and every visitor has the proxy's address. They then share one rate limit, analytics cannot tell them apart by address, and the server logs a warning. Set `OWLEE_PROXY_HOPS=1` for one proxy, and `2` when Cloudflare is also in front. `deploy/compose.yaml` sets `1`.

Publish the port on loopback only, such as `-p 127.0.0.1:8080:8080`, so that visitors cannot skip the proxy. No route uses websockets or server-sent events, and the live tail of logs polls, so the proxy needs no streaming setup. Owlee answers `408` after 60 seconds. Owlee does not send `Strict-Transport-Security`, so set it at the proxy.

Caddy gets a certificate on its own:

```text
status.example.com {
	reverse_proxy 127.0.0.1:8080
	header Strict-Transport-Security "max-age=31536000"
}
```

nginx needs a larger body limit than its default of 1 MiB, because replay envelopes can be 10 MiB and source map uploads 16 MiB:

```nginx
server {
    listen 443 ssl;
    server_name status.example.com;
    ssl_certificate     /etc/letsencrypt/live/status.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/status.example.com/privkey.pem;
    add_header Strict-Transport-Security "max-age=31536000" always;
    client_max_body_size 20m;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

Add the same block for each link domain that you add for short links.

## Back up and restore

`owlee backup <path>` copies the SQLite database to a new file while Owlee keeps running. It uses SQLite's `VACUUM INTO`, which reads one consistent snapshot, including writes that are still in the `-wal` file. It refuses to replace an existing file, and it prints the size of the copy.

```bash
owlee backup /var/backups/owlee-$(date +%Y%m%d-%H%M%S).sqlite
```

In Docker, write the copy inside the volume, then copy it out of the container:

```bash
name="backup-$(date +%Y%m%d-%H%M%S).sqlite"
docker exec owlee /owlee backup "/var/lib/owlee/$name"
docker cp "owlee:/var/lib/owlee/$name" .
docker exec owlee rm "/var/lib/owlee/$name"
```

With Compose, use `docker compose -f deploy/compose.yaml exec owlee /owlee backup ...` for the second line.

Keep `OWLEE_APP_KEY` with every backup. Owlee encrypts the saved SMTP password, the notification channel settings, and the monitor request headers and bodies with that key. With another key, Owlee cannot read them. It logs a warning, and someone must enter them again.

To restore a SQLite backup:

1. Stop Owlee.
2. Replace `owlee.sqlite` with the backup file.
3. Delete `owlee.sqlite-wal` and `owlee.sqlite-shm` if they exist. They belong to the replaced file.
4. Start Owlee with the same `OWLEE_APP_KEY`.

In Docker, a short-lived container with the same volume does steps 2 and 3. It runs as the image's `owlee` user, so the restored file keeps the right owner. Run it from the directory that holds `backup.sqlite`:

```bash
docker stop owlee
docker run --rm -v owlee-data:/var/lib/owlee -v "$PWD:/restore:ro" --entrypoint sh \
  ghcr.io/coollabsio/owlee:0.1.0 -c \
  'cp /restore/backup.sqlite /var/lib/owlee/owlee.sqlite && rm -f /var/lib/owlee/owlee.sqlite-wal /var/lib/owlee/owlee.sqlite-shm'
docker start owlee
```

On Postgres, `owlee backup` exits with an error that names `pg_dump`. Use the Postgres tools. The image has the clients of Postgres 17, and its `pg_dump` cannot dump a newer server. Stop Owlee before a restore:

```bash
pg_dump --format=custom --file=owlee.dump "$OWLEE_DATABASE_URL"
pg_restore --clean --if-exists --no-owner --dbname="$OWLEE_DATABASE_URL" owlee.dump
```

### SQL shell

`owlee db` opens the configured database in an interactive shell: `sqlite3` for SQLite, `psql` for Postgres. The Docker image has both clients. The Postgres password goes to `psql` in `PGPASSWORD`, not on the command line. Changes that you make in the shell skip all of Owlee's checks. Make a backup first.

```bash
docker exec -it owlee /owlee db
docker compose -f deploy/compose.yaml exec owlee /owlee db
```

### Disk space

Every hour, Owlee deletes monitor check results older than `OWLEE_CHECK_RETENTION_DAYS` (14, at least 1), and error and analytics rows older than their own retention settings. After that pass, SQLite returns the freed pages to the file system with `PRAGMA incremental_vacuum`, so the file shrinks. On Postgres, autovacuum makes the space of deleted rows reusable.

### Object storage

Replays and source maps are the largest data Owlee stores. By default they are blobs in the database. To keep them out of the database, the root user saves an S3-compatible bucket in **Admin > Storage** and turns on **Store in the bucket**. AWS S3, Cloudflare R2, Backblaze B2, and MinIO work. Turn on **Path-style URLs** for services that do not support bucket names in the hostname, such as MinIO.

- Owlee tests the bucket before it saves it: it writes, reads, and deletes one object under `.owlee-probe/`. The secret access key is encrypted with `OWLEE_APP_KEY`, as the SMTP password is.
- New replays and source maps go to the database first. A background task moves them to the bucket every 15 seconds, so the database holds only the newest ones. Turn the switch off to move every file back to the database. **Admin > Storage** shows how many files are left to move and the last error.
- Objects are stored as `replays/<app>/<replay>/<segment>` and `sourcemaps/<bundle>/<debug id>/map` (and `.../minified`) under the prefix. Once a day, Owlee deletes the objects of replays and source maps that were deleted more than one day ago.
- The bucket cannot be removed or changed while files are in it. Move them back to the database first.
- `owlee backup` copies only the database. Back up the bucket too, for example with versioning or replication. A restored database can point to objects that are gone, and Owlee then shows those replay parts and source maps as missing.

## Upgrading

When a newer release is out, installation admins see **Update to v<version>** in the sidebar. Owlee asks `https://cdn.coollabs.io/owlee/version.json` at most once a day and sends nothing about the installation except its version in the `User-Agent`. Set `OWLEE_UPDATE_CHECK=false` to turn the check off.

1. Read the [release notes](https://github.com/coollabsio/owlee/releases) for every release between your version and the new one.
2. Back up the database with `owlee backup` or `pg_dump`, and keep `OWLEE_APP_KEY` with the backup.
3. Change the pinned tag, for example from `ghcr.io/coollabsio/owlee:0.1.0` to the new version, and start the new container. Migrations run when Owlee starts.

Each migration runs once, inside a transaction. If a migration fails, Owlee does not start, and the database stays at the last migration that worked. To go back to an older release, stop Owlee, restore the backup from step 2, and start the older tag. An older binary refuses a database that a newer one migrated, with `database schema version ... is newer than this binary`. Data written after the upgrade is lost when you restore the backup.

## Configuration

Owlee reads these environment variables. Production is `OWLEE_ENV` unset or `production`. The Docker image sets `OWLEE_ENV`, `OWLEE_BIND`, `OWLEE_PORT`, and `OWLEE_DATABASE_PATH`. [`.env.example`](.env.example) has the same list with comments. A value that does not parse stops the start with an error that names the variable, except `OWLEE_LOG`, which then falls back to `info`.

| Variable | Default | Meaning |
| --- | --- | --- |
| `OWLEE_ENV` | `production` | `development` or `production` |
| `OWLEE_BIND`, `OWLEE_PORT` | `127.0.0.1` in development, `0.0.0.0` in production; `43123` (`8080` in the image) | Listen address |
| `OWLEE_PUBLIC_ORIGIN` | required in production | The URL people open ([First-run setup](#first-run-setup)) |
| `OWLEE_APP_KEY` | required in production | Encrypts saved secrets, base64 of 32 bytes |
| `OWLEE_DATABASE_PATH` | `data/owlee.sqlite` (`/var/lib/owlee/owlee.sqlite` in the image) | SQLite file |
| `OWLEE_DATABASE_URL` | none | `postgres://` URL. Selects Postgres ([Postgres](#postgres)) |
| `OWLEE_LOG` | `info` | Filters the server log: `level` and `target=level`, such as `info,platform/config=debug`. A target is the Go package and file, such as `platform` or `platform/config` |
| `OWLEE_SMTP_HOST`, `OWLEE_SMTP_PORT`, `OWLEE_SMTP_USERNAME`, `OWLEE_SMTP_PASSWORD`, `OWLEE_SMTP_FROM` | none, port `587` | Mail server. `OWLEE_SMTP_FROM` is required with `OWLEE_SMTP_HOST` |
| `OWLEE_OPEN_SIGNUP` | | Ignored. The root user opens registration in Admin |
| `OWLEE_ARGON_MEMORY_KIB` | `19456` | Memory of each new password hash (Argon2id), in KiB |
| `OWLEE_PROXY_HOPS` | `0` | Proxies in front of Owlee that add to `X-Forwarded-For` ([Reverse proxy and TLS](#reverse-proxy-and-tls)) |
| `OWLEE_TRUSTED_PROXIES` | loopback and private networks | Peers whose forwarding headers are read. `none` trusts no peer |
| `OWLEE_CONNECTIVITY_TARGETS` | `1.1.1.1:443,8.8.8.8:443,9.9.9.9:443` | Hosts that prove the Owlee host has network, or `off` |
| `OWLEE_MONITOR_PRIVATE_TARGETS` | `true` | Monitors that the server runs may check loopback and private addresses. Link-local and cloud metadata addresses are always refused |
| `OWLEE_ALLOW_PRIVATE_WEBHOOKS` | `true` in development, `false` in production | Webhook, Slack, and Discord channels may send to private addresses |
| `OWLEE_UPDATE_CHECK` | `true` | Asks the coolLabs CDN for the latest release ([Upgrading](#upgrading)) |
| `OWLEE_GEOIP_PATH` | none | City `.mmdb` file for analytics locations |
| `OWLEE_ANALYTICS_GEO` | `city` | Finest location stored: `city`, `region`, `country`, or `off` |
| `OWLEE_INGEST_ALLOW_LOCALHOST` | `true` in development, `false` in production | Analytics accepts `localhost` origins |
| `OWLEE_DOMAIN_RECHECK_SECS` | `3600` | How often verified domains are checked again (60 or more) |
| `OWLEE_CHECK_RETENTION_DAYS` | `14` | Days of monitor check results |
| `OWLEE_ERROR_RETENTION_DAYS` | `30` | Days of error events |
| `OWLEE_ANALYTICS_RETENTION_DAYS` | `90` | Days of raw analytics events |
| `OWLEE_REPLAY_RETENTION_DAYS` | `14` | Days of replays after their last part |
| `OWLEE_SOURCEMAP_RETENTION_DAYS` | `90` | Days a source map stays after its last use |
| `OWLEE_LOG_RETENTION_DAYS`, `OWLEE_TRACE_RETENTION_DAYS` | `7`, `7` | Days of logs and spans |
| `OWLEE_ROLLUP_RETENTION_DAYS` | `90` | Days of the per-minute service numbers |
| `OWLEE_ERROR_DAILY_QUOTA`, `OWLEE_ANALYTICS_DAILY_QUOTA` | `100000`, `1000000` | Events per error app or site per UTC day, until the root user saves quotas in Admin |
| `OWLEE_LOG_DAILY_QUOTA`, `OWLEE_SPAN_DAILY_QUOTA` | `1000000`, `1000000` | Log records and spans per telemetry source per UTC day |
| `OWLEE_ERROR_KEEP_FIRST`, `OWLEE_ERROR_SAMPLE_WINDOW_SECS` | `5`, `3600` | Full events kept per issue, then one per window ([Errors](#errors)) |
| `OWLEE_ERROR_MAX_BODY_BYTES`, `OWLEE_ANALYTICS_MAX_BODY_BYTES` | 1 MiB, 8 KiB | Body limit of an error event and an analytics event |
| `OWLEE_REPLAY_MAX_BODY_BYTES`, `OWLEE_REPLAY_MAX_SEGMENT_BYTES` | 10 MiB, 64 MiB | Envelope limit, and the inflated size of one replay part |
| `OWLEE_OTLP_MAX_BODY_BYTES` | 4 MiB | OTLP body limit, before and after gzip |
| `OWLEE_SOURCEMAP_MAX_BUNDLE_BYTES`, `OWLEE_SOURCEMAP_CACHE_MB` | 100 MiB, `128` | Largest source map bundle, and the memory for built source map caches |
| `OWLEE_PROGUARD_MAX_APP_BYTES` | 1 GiB | Compressed ProGuard mappings one error app may keep |
| `OWLEE_ERROR_RATE_PROJECT_PER_MIN`, `OWLEE_ERROR_RATE_PROJECT_BURST` | `120`, `30` | Error events per error app |
| `OWLEE_ERROR_RATE_IP_PER_MIN`, `OWLEE_ERROR_RATE_IP_BURST` | `60`, `20` | Error events per client address |
| `OWLEE_REPLAY_RATE_APP_PER_MIN`, `OWLEE_REPLAY_RATE_IP_PER_MIN` | `1200`, `120` | Replay envelopes per error app and per client address |
| `OWLEE_ANALYTICS_RATE_SITE_PER_MIN`, `OWLEE_ANALYTICS_RATE_SITE_BURST` | `240`, `60` | Analytics events per site |
| `OWLEE_ANALYTICS_RATE_IP_PER_MIN`, `OWLEE_ANALYTICS_RATE_IP_BURST` | `60`, `30` | Analytics events per client address |
| `OWLEE_OTLP_RATE_SOURCE_PER_MIN`, `OWLEE_OTLP_RATE_SOURCE_BURST` | `600`, `120` | OTLP requests per telemetry source |
| `OWLEE_OTLP_RATE_IP_PER_MIN`, `OWLEE_OTLP_RATE_IP_BURST` | `600`, `120` | OTLP requests per client address |
| `OWLEE_LOGIN_RATE_IP_PER_MIN`, `OWLEE_LOGIN_RATE_IP_BURST` | `30`, `10` | Login, registration, reset, and setup per client address |
| `OWLEE_LOGIN_RATE_ACCOUNT_PER_MIN`, `OWLEE_LOGIN_RATE_ACCOUNT_BURST` | `1`, `5` | Failed passwords per account and client address |
| `OWLEE_AGENT_SERVER`, `OWLEE_AGENT_TOKEN`, `OWLEE_AGENT_CONFIG` | none | `owlee agent`: the server URL, the token, and a TOML file ([Agents](#agents)) |
| `OWLEE_AGENT_CHECK_<n>_<KEY>` | none | `owlee agent`: one check in the environment ([Agents](#agents)) |
| `OWLEE_TEST_POSTGRES_URL`, `OWLEE_TEST_MYSQL_URL` | none | Tests only: the Postgres server for `go test` and the conformance suite, and a MySQL server for the MySQL probe test |

`deploy/compose.yaml` also reads `OWLEE_IMAGE` and `OWLEE_DB_PASSWORD`. The binary does not.

## Agents

An agent checks targets that the Owlee server cannot reach, for example a database on a private Docker network or a host in a VPC. The agent is the same binary. You start it on the target server or in the same network. It makes only outbound HTTPS requests to the server, so you do not need to open a port into the private network.

The checks are in environment variables or a config file on the agent host. The server cannot add or change agent checks, so a compromised dashboard cannot make an agent connect to other hosts. Passwords stay on the agent host. The agent judges each check and sends only the status, the status code, the latency, and the error. It never sends a response body.

1. In the web app, open **Agents** and create an agent. Copy the token. The token is shown once.
2. Start the agent. Set each check as `OWLEE_AGENT_CHECK_<n>_<KEY>` environment variables, where `<n>` is a number and `<KEY>` is a key from the table in upper case:

   ```bash
   docker run -d --name owlee-agent --restart unless-stopped --no-healthcheck \
     -e OWLEE_AGENT_SERVER=https://status.example.com \
     -e OWLEE_AGENT_TOKEN=<token> \
     -e OWLEE_AGENT_CHECK_1_NAME="Main DB" \
     -e OWLEE_AGENT_CHECK_1_TYPE=postgres \
     -e OWLEE_AGENT_CHECK_1_TARGET=localhost:5432 \
     -e OWLEE_AGENT_CHECK_1_USER=status \
     -e OWLEE_AGENT_CHECK_1_PASSWORD=... \
     -e OWLEE_AGENT_CHECK_1_DATABASE=app \
     -e OWLEE_AGENT_CHECK_1_INTERVAL=30 \
     ghcr.io/coollabsio/owlee:0.1.0 agent
   ```

   Attach the container to the network of the targets. For more checks, use `OWLEE_AGENT_CHECK_2_...`, `OWLEE_AGENT_CHECK_3_...`, and so on. Without Docker, download the static Linux binary and check it against `SHA256SUMS` of the same release:

   ```bash
   base=https://github.com/coollabsio/owlee/releases/latest/download
   curl -fsSL -O "$base/owlee-$(uname -m)-linux" -O "$base/SHA256SUMS"
   sha256sum -c --ignore-missing SHA256SUMS
   mv "owlee-$(uname -m)-linux" owlee && chmod +x owlee
   ```

   Set the same variables, and run `./owlee agent --server https://status.example.com --token <token>`. Pushing a `v*` tag publishes these binaries and `SHA256SUMS` (`.github/workflows/release.yml`).

   | Key | Types | Default |
   |---|---|---|
   | `name`, `type` (`http`, `tcp`, `postgres`, `mysql`, `redis`), `target` (a URL for http) | all | required |
   | `interval` (seconds, 15 or more), `timeout` (seconds), `failure_threshold` | all | 60, 10, 3 |
   | `degraded_after_ms` | all | none |
   | `user`, `password` (env only), `password_env`, `database` | postgres, mysql (`user` required); redis (`user` and password optional) | none |
   | `expected_status`, `body_contains` | http | 2xx, none |

   A `postgres` or `mysql` check logs in and runs `SELECT 1`. A `redis` check sends `AUTH` when a password is set, then `PING`. Redis over TLS is not supported.
3. Optional: put checks in a TOML file instead, and pass it with `--config` or `OWLEE_AGENT_CONFIG`. With Docker, mount the file. The agent uses the checks from the file and from the environment variables together.

   ```toml
   [[check]]
   name = "Main DB"
   type = "postgres"
   target = "localhost:5432"
   user = "status"
   password_env = "PG_PASSWORD" # the name of an environment variable, not the password
   database = "app"
   interval = 30
   ```

When the agent starts, it sends its list of checks to the server, without secrets. The server creates a monitor for each new check name, updates the monitors that already exist, and pauses the monitors of checks that are no longer in the config. History stays. To change a check, change the config and restart the agent. The agent stops at once when the server rejects the token or the config, and it shows the reason.

The server records each result with the agent name as the region, and opens or resolves incidents as it does for its own checks. In the dashboard you can pause, resume, and delete agent monitors, and add them to status pages, but you cannot edit them or run them. The agent sends a heartbeat every 15 seconds. It shows as offline when the server has not heard from it for 30 seconds. A restart of the agent or one missed heartbeat sends no alert. When the server has not heard from the agent for 2 minutes, each active monitor of the agent that is not in a maintenance window goes down, and Owlee opens an incident that names the agent and notifies your channels. Nothing checks these monitors during that time, so their real state is unknown. A monitor that was already down keeps its incident. When the agent reports again, the incident is resolved and the monitor is pending until its next result. The 2 minutes start again when the server restarts, because agents cannot report while the server is down. You can rename an agent in its details. Old checks keep the old name as their region. The agent uses `OWLEE_CONNECTIVITY_TARGETS` in the same way as the server: when its own host has no network, it does not send failed checks.

You cannot delete an agent while it has monitors.

## API tokens and MCP

An API token lets a script or an AI tool (Claude Code, Cursor) read and triage errors as you. Create one in **Settings > API & MCP**. The token is shown once. Owlee keeps only its hash and the first 12 characters, which the list shows. A token belongs to you in one workspace. It can expire after 7, 30, 90, or 365 days, or never. Revoke it in the same list. Rotate gives a token a new secret and keeps its name, scopes, limits, and expiry, and the old secret stops working at once. Pause turns a token off with `401` until you resume it, and its expiry keeps running.

| Scope | Allows |
|---|---|
| `errors:read` | `GET` on the error apps, issues, and events |
| `errors:write` | changing them, for example an issue status |
| `errors:delete` | `DELETE`, for example an error app |

A workspace member can create read tokens only. A token never does more than your current role allows. When you leave the workspace or your account is disabled, your tokens stop working. A token works only on the error routes above. Every other route, including `/api/privacy/errors` and `/api/api-tokens`, answers `403` with the code `token_not_allowed`, so a token cannot create other tokens. A missing scope answers `403 missing_scope`. An unknown, revoked, paused, or expired token answers `401`.

By default a token reaches every project and error app in its workspace. You can limit it to a list of projects and error apps instead. A listed project includes all of its apps, also apps created later. A listed app includes only that app. The token does not see anything outside the limit. Lists leave it out, and a request for it by id answers `404`. A limited token can create an error app only in a listed project. Otherwise the answer is `403 resource_not_allowed`.

Send the token as a bearer token. The token sets the workspace, so `X-Owlee-Workspace` is optional. If you send it, it must name the same workspace, or the answer is `404`:

```bash
curl -H "Authorization: Bearer $OWLEE_TOKEN" "https://owlee.example.com/api/error-issues?status=unresolved"
```

The token API has an OpenAPI 3.1 document at `<origin>/api/v1/openapi.json`. Anyone can read it without a token, and its `servers` entry is this instance's `OWLEE_PUBLIC_ORIGIN` plus `/api`. `/api/openapi.json` serves the newest version. The source is [`openapi/v1.json`](openapi/v1.json). Each operation names the scope it needs in `x-required-scope`, and its `operationId` is the MCP tool name where a tool exists. The `v1` in the URL is the API version. A new field or route raises the minor number of `info.version` (`1.0.0` to `1.1.0`). A removed or changed field or route makes a `v2` document at a new URL, and `v1` stays while its routes exist. A server test calls every operation in the document with a token and checks the status and the response body against its schema.

The MCP endpoint is `<origin>/api/mcp` (Streamable HTTP, JSON responses, no sessions). It takes the same bearer token and not the cookie. A request with an `Origin` other than `OWLEE_PUBLIC_ORIGIN` gets `403`. The tools are `list_error_apps`, `list_issues`, `get_issue`, `list_issue_events`, `get_event`, and `update_issue_status`, and a client sees only the tools that its token's scopes allow. Claude Code:

```bash
claude mcp add --transport http owlee https://owlee.example.com/api/mcp --header "Authorization: Bearer owl_..."
```

Cursor, in `mcp.json`:

```json
{
  "mcpServers": {
    "owlee": {
      "url": "https://owlee.example.com/api/mcp",
      "headers": { "Authorization": "Bearer ${env:OWLEE_TOKEN}" }
    }
  }
}
```

## Which SDK to use

Owlee has no SDK of its own. It accepts the protocols of existing SDKs: Sentry for errors and replays, PostHog for analytics, errors, web replays, and logs, and OpenTelemetry for logs and traces.

| App | Analytics | Errors | Replays | Logs and traces |
| --- | --- | --- | --- | --- |
| Website | [`/data.js`](#analytics) | Sentry browser SDK | Sentry browser SDK | - |
| Web app | `/data.js` or [posthog-js](#posthog-sdks) | Sentry browser SDK or posthog-js | Sentry browser SDK or posthog-js | OpenTelemetry, or posthog-js for logs |
| Mobile app | [PostHog mobile SDK](#posthog-sdks) | PostHog mobile SDK or Sentry mobile SDK | Not supported | PostHog mobile SDK for logs, or OpenTelemetry |
| Server | PostHog server SDK | Sentry server SDK or posthog-node | - | OpenTelemetry SDK or Collector |

- Owlee stores only the `event` items of a Sentry envelope, and replays from the browser SDK. Sentry transactions, spans, and logs are ignored: send traces and logs with OpenTelemetry.
- The only debug files Owlee reads are ProGuard and R8 mappings, so the Java frames of an Android build shrunk by R8 are readable once its mapping is uploaded ([Errors](#errors)). Owlee does not read dSYMs, so frames of a stripped iOS build show addresses only.
- One PostHog SDK can send a site's analytics, errors, and logs. Errors and logs are off until an editor names an error app and a telemetry source for the site ([PostHog SDKs](#posthog-sdks)). Turn on error capture in one SDK only, or each error is stored twice.
- posthog-js recordings are stored as replays of the error app that the site names, when that app stores replays. Recordings from the PostHog mobile SDKs are not supported yet ([#66](https://github.com/coollabsio/owlee/issues/66)).

## Errors

**Issues** is the feed (unresolved, resolved, ignored, search, environment, sparkline). Open an issue for the histogram, tags, event navigation, stack trace, breadcrumbs, contexts, and raw JSON. A new event reopens a resolved issue. **Apps** shows the DSN of each error app:

```text
http://<public_key>@127.0.0.1:43123/<project_id>
```

SDKs post to `/api/<project_id>/envelope/` and `/api/<project_id>/store/` (with or without the trailing slash). Auth is `X-Sentry-Auth`, `Authorization: Sentry sentry_key=...`, or `?sentry_key=`. Gzip and deflate bodies are accepted. Those routes answer CORS preflight and do not use the dashboard cookie. `/api/<project_id>/security/` is accepted and ignored. Performance items, sessions, and client reports in an envelope are ignored so the SDK still gets HTTP 200.

An envelope is rejected with `413` above `OWLEE_REPLAY_MAX_BODY_BYTES` (10 MiB). An event item in it is rejected above `OWLEE_ERROR_MAX_BODY_BYTES` (1 MiB). Stack frames, breadcrumbs, tags, and messages inside an accepted event are truncated before they are stored. Values under secret-looking keys are replaced with `[Filtered]`. Bearer and basic credentials, JWTs, AWS access key ids, PEM private keys, and card numbers that pass the Luhn check are filtered in every string, the issue title included. The same project key and the same client IP each have a token bucket (`OWLEE_ERROR_RATE_PROJECT_*`, `OWLEE_ERROR_RATE_IP_*`). A full bucket or a full daily quota answers `429` with `Retry-After` and `X-Sentry-Rate-Limits`, which is what Sentry SDKs back off on. The IP bucket is checked before the body is read, so a wrong key or a large compressed body also uses it. A compressed body is rejected when it inflates past the envelope limit. One envelope stores at most one event, as in the Sentry envelope format. An event timestamp that is not a date, or that is more than one day ahead, is set to the receive time. The DSN key is public in browser code, so a person who copies it can use up the project's bucket and daily quota. Rotate the key if that happens. The client IP is the TCP peer. When that peer is in `OWLEE_TRUSTED_PROXIES`, it is the `X-Forwarded-For` entry selected by `OWLEE_PROXY_HOPS`. Every rate limit in Owlee groups an IPv6 client by its /64.

Issues still group on a fingerprint. `event_count` increases for every accepted event. The full payload is kept for the first `OWLEE_ERROR_KEEP_FIRST` events (5), then one more per `OWLEE_ERROR_SAMPLE_WINDOW_SECS` (1 hour). The issue row is the aggregate the feed shows. A background pass deletes raw `events` older than `OWLEE_ERROR_RETENTION_DAYS` (30) in batches of 500. The issue, including `event_count`, stays until it has no events left and its `last_seen` is older than the same cutoff. Then the same pass deletes it. `events(timestamp)` is indexed for that delete and for the 24-hour trend query.

Each error app may accept `OWLEE_ERROR_DAILY_QUOTA` events per UTC day (100,000) until the root user sets another number under Admin → Ingest quotas, or the app sets its own cap. One error a second all day is about 86,400, so normal use does not reach 100,000. The apps list and the dashboard show when today's counter has hit that cap, and when it resets (00:00 UTC).

The daily cap panel of an app also shows how many events were stored and dropped since the server started, and the reason for the last drop (rate limit, daily cap, origin not allowed, inbound filter, spike protection, invalid event, or a storage error). Owlee counts only requests with a valid DSN key. The counts are kept in memory.

The **Ingest protection** panel of an app has three settings. Editors can change them.

- **Allowed domains.** One host per line. A host also allows its subdomains, and `*` allows every origin. Empty allows every origin. The host comes from `Origin`, or from `Referer` when `Origin` is missing. A request with neither header passes, because server SDKs send neither. Any other host gets `403` before the app bucket is used. `localhost`, `127.0.0.1`, and `::1` pass when `OWLEE_INGEST_ALLOW_LOCALHOST` is on. The check stops other web pages, not scripts, because a script can send any `Origin`.
- **Inbound filters.** A matching event answers `200` and is not stored. It does not count against the daily cap. **Browser extension errors** and **Web crawlers** are on for a new app. **Localhost** and **Legacy browsers** are off. The crawler and legacy browser filters read the `User-Agent` in the event's `request.headers`, which browser SDKs send.
- **Spike protection.** On for a new app. It limits the events an app stores in one UTC hour to the larger of the daily cap / 24 and `3 * mean + 3 * sd` of the stored counts of the 168 hours before. An event over the limit answers `429` with `Retry-After` until the next hour and `X-Sentry-Rate-Limits: <secs>:error:project:spike_protection`. It does not count against the daily cap. Hourly counts older than 8 days are deleted.

React Native with Hermes: upload the composed source map that the release build writes (`index.android.bundle.map`, the Hermes map composed with the Metro map) with `sentry-cli react-native gradle`, as the @sentry/react-native Gradle step does. Owlee resolves the bytecode frames of @sentry/react-native and posthog-react-native (line 1, the bytecode offset as the column) by the map's debug id, and names functions from the map's `x_facebook_sources`. posthog-react-native writes its id as `chunkId`, so copy it to `debug_id` in the map before the upload.

**ProGuard and R8 mappings.** Upload the mapping of each Android release build with `sentry-cli proguard upload --org owlee --project <app slug> app/build/outputs/mapping/release/mapping.txt` (`upload-proguard` in older versions), or with the Sentry Android Gradle plugin and `autoUploadProguardMapping`. Set `SENTRY_URL` to Owlee's origin and `SENTRY_AUTH_TOKEN` to a token with `sourcemaps:write`. The plugin also builds the mapping's UUID into the app, and the Sentry Android SDK sends it in `debug_meta.images` (`type: "proguard"`). An event that names an uploaded mapping gets the original class, method, file, and line of each Java frame it names, before grouping. An inlined call becomes several frames, and the exception's class is renamed too. Two builds with different obfuscation then group into one issue. An event whose mapping is missing keeps its frames and shows a notice. Mappings are listed and deleted with the app's source maps and kept under the same rules: at most `OWLEE_SOURCEMAP_MAX_BUNDLE_BYTES` (100 MiB) for one file, deleted `OWLEE_SOURCEMAP_RETENTION_DAYS` (90) after their last use, and stored in the bucket when object storage is on. One app keeps at most `OWLEE_PROGUARD_MAX_APP_BYTES` (1 GiB, gzip compressed) of mappings. Events that arrived before their mapping stay obfuscated. `posthog-cli proguard upload` is not supported. A posthog-android frame's `map_id` is used as the mapping UUID when it is a UUID.

### Session replay

The Sentry browser SDK records the page with [rrweb](https://github.com/rrweb-io/rrweb) when you add `Sentry.replayIntegration()` and set `replaysSessionSampleRate` or `replaysOnErrorSampleRate`. It sends the replays to the same DSN. Owlee stores them only after an editor turns on **Store replays** in the **Session replay** panel of the app. Until then, the replay items answer `200` with a `replay` rate limit for one day, so the SDK stops sending them. posthog-js recordings of a site that names the app are replays of the app too ([PostHog SDKs](#posthog-sdks)).

- **Errors > Replays** lists the replays of all apps, with filters for app, page URL, release, environment, and errors. The replay page plays a replay, marks its errors on a timeline, and lists its clicks and page changes. An error event that has a replay shows **Watch replay**.
- Allowed domains and inbound filters apply to replays. Error caps, the error buckets, and spike protection do not. A replay has its own limits: a daily byte cap and a cap on new replays each UTC hour, set for each app (512 MiB and 1,000 by default), and the token buckets `OWLEE_REPLAY_RATE_APP_PER_MIN` (1,200) and `OWLEE_REPLAY_RATE_IP_PER_MIN` (120). A replay that goes over a limit is dropped with a `replay` rate limit. An error event in the same envelope is still stored.
- One part of a recording can be at most `OWLEE_REPLAY_MAX_SEGMENT_BYTES` (64 MiB) after it is inflated. Replays are deleted `OWLEE_REPLAY_RETENTION_DAYS` (14) days after the last part arrived.
- The player runs in `/replay-player.html` with its own strict CSP. The recorded page is rebuilt in an iframe with no script permission, so recorded scripts never run, and the CSP blocks requests to other hosts. Stylesheets and fonts that the SDK could not copy into the recording therefore do not load.
- An API token needs `replays:read` to download a recording. `errors:read` gives the replay list and details.

`examples/` has PHP, Node, browser, and Rust SDK programs. Set `SENTRY_DSN` to the app's DSN.

Short-link hostnames only take over a request when the `Host` is a configured link domain and not Owlee's own origin, and only after `/api` and `/go` have already been routed. Sentry ingest stays on `/api/...`. In production a link hostname redirects only after its TXT record is verified, the same way as a site domain. A link slug cannot start with a path that Owlee uses, such as `api`. Each address may record 30 clicks a minute. Past that, the redirect still works and the click is not counted.

## Logs

Create a **telemetry source** in a project. Owlee shows its token one time and stores only its SHA-256. Point an OpenTelemetry SDK or the OpenTelemetry Collector at it:

```bash
OTEL_EXPORTER_OTLP_ENDPOINT=https://owlee.example.com/otlp
OTEL_EXPORTER_OTLP_HEADERS="Authorization=Bearer <token>"
```

- Owlee accepts OTLP/HTTP on `POST /otlp/v1/logs`, `/otlp/v1/traces`, and `/otlp/v1/metrics`, in protobuf (`application/x-protobuf`) and JSON (`application/json`), optionally gzip. The answer uses the encoding of the request. gRPC is not supported.
- Logs and spans are stored. Metrics are not stored yet: they answer `200` with every data point in `partial_success`.
- A wrong token is `401`, a bad body `400`, and a body above `OWLEE_OTLP_MAX_BODY_BYTES` (4 MiB, before and after gzip) `413`. Each source and each client IP has a token bucket (`OWLEE_OTLP_RATE_SOURCE_*`, `OWLEE_OTLP_RATE_IP_*`, 600 requests a minute). A full bucket is `429` with `Retry-After`.
- Each source may store `OWLEE_LOG_DAILY_QUOTA` log records per UTC day (1,000,000), or its own cap. A request that passes the cap stores what fits and reports the rest in `partial_success`. When nothing fits, the answer is `429` with `Retry-After` until 00:00 UTC.
- Owlee answers after the rows are committed. A crash after the answer loses nothing.
- A record keeps at most 64 attributes, keys of 128 characters, values of 1 KiB, and a body of 16 KiB. Longer parts are cut. Secrets are filtered as for errors, and `client.address`, `source.address`, and `net.peer.ip` are removed.
- Logs are deleted after `OWLEE_LOG_RETENTION_DAYS` (7). Deleting a source stops its intake at once. The hourly retention pass then deletes its logs in batches.
- PostHog's SDKs can send logs to a source through a site: see [PostHog SDKs](#posthog-sdks).

The search box takes `timeout` or `"connection reset"` (body text, any case), `service:`, `env:`, `host:`, `trace:`, `level:error` or `level:>=warn`, an attribute such as `http.route:/checkout`, and `-` before a term for "not". Terms are joined with AND. A search covers at most 7 days and shows 200 rows a page, newest first. Live tail asks for new rows every 2 seconds.

### Traces

- `POST /otlp/v1/traces` stores spans. A span sent again, such as by a client retry, is stored once and counted once.
- Each source may store `OWLEE_SPAN_DAILY_QUOTA` spans per UTC day (1,000,000). The source's own cap applies to logs only. Over the cap, the answer is `partial_success` and then `429`, as for logs. A span with an invalid trace or span id is dropped and reported in `partial_success`.
- A span keeps at most 64 attributes, 32 events, and 32 links, with the same cuts and filters as a log record.
- An entry span is a root span, or a server or consumer span. Entry spans make the service numbers: requests, errors (status `error`), and p50, p95, and p99 latency, for each minute. The operation is `METHOD /route` when the span has `http.route`, else the span name. A service keeps up to 200 operations; more go to `(other)`.
- Percentiles come from a histogram with fixed buckets (1 ms up to 1000 s), with linear interpolation inside a bucket. A value above 1000 s shows as 1000 s.
- Spans are deleted after `OWLEE_TRACE_RETENTION_DAYS` (7). The per-minute service numbers stay for `OWLEE_ROLLUP_RETENTION_DAYS` (90).
- The trace list shows entry spans and takes the log search terms (`level:` excepted) plus `duration:>500ms` (also `>=`, `<`, `<=`, with `us`, `ms`, or `s`), `status:error`, `ok`, or `unset`, and `kind:server`, `client`, `producer`, `consumer`, or `internal`. Text matches the span name. A search covers at most 7 days and shows 200 rows a page.
- The trace page shows up to 2,000 spans, the logs with the same trace id (up to 200), and the error events whose `contexts.trace.trace_id` is the trace id. An error event shows **View trace** when spans of its trace are stored.

## Analytics

Add a site in **Sites**, then paste the snippet from **Tracker**:

```html
<script defer src="https://owlee.example.com/data.js" data-site="YOUR_PUBLIC_ID"></script>
```

The script posts JSON to `POST /api/receive` on the same origin as `/data.js`. It sends no cookies (`credentials: 'omit'`). CORS still allows the browser to read the response from another origin. The body is rejected with `413` above `OWLEE_ANALYTICS_MAX_BODY_BYTES` (8 KiB). Known bot user agents are answered `202` and not stored.

Events are accepted only when `Origin` (or `Referer`, if `Origin` is missing) matches the site domain or a subdomain of it, or an enabled link domain attached to that site. In development, `localhost` and `127.0.0.1` are also accepted (`OWLEE_INGEST_ALLOW_LOCALHOST`, on in development and off in production). A new site is unverified. Development still collects, and the site page says so. Production returns `403` until you add the TXT record shown on the site (`_owlee-verify.example.com` TXT `owlee-verify=<token>`) and press Verify. **Download zone file** saves the records as a BIND zone file, which most DNS hosts can import. For a link hostname the file also has a DNS-only CNAME (or A/AAAA) record to the host of `OWLEE_PUBLIC_ORIGIN`. Owlee re-checks verified domains every `OWLEE_DOMAIN_RECHECK_SECS` (1 hour) and clears the flag when DNS answers without the token. A lookup error does not clear it. Status pages have no custom hostname, so there is nothing to verify there.

The same site key and the same client IP each have a token bucket. The site bucket is used only after the origin and verified checks pass, so traffic from another origin cannot block a site. The `Origin` check stops other web pages, not scripts. A script can send any `Origin`, so the counts of a site can be inflated. Per site (or link) and day, each dimension such as path or referrer keeps at most 1,000 distinct values. Other values are counted as `(other)`. A full bucket or a full daily quota answers `429` with `Retry-After`. The default is `OWLEE_ANALYTICS_DAILY_QUOTA` (1,000,000 per site). A million pageviews a day is a large site for this install; a site can set a lower or higher cap of its own. The counter resets at 00:00 UTC. `window.owleeEvent(name, data)` records a custom event.

The quota panel of a site also shows how many events were stored and dropped since the server started, and the reason for the last drop (rate limit, daily cap, origin not allowed, unverified domain, or a storage error). Bots are not counted as drops. A request for an unknown site or one blocked by the per-IP bucket is not counted, because no site is known for it yet. The counts are kept in memory.

### PostHog SDKs

PostHog's official SDKs can send analytics to a site. Use the site's public id as the project token and `https://owlee.example.com/api/posthog` as the host (shown on the site's **Settings** tab):

```js
posthog.init("YOUR_PUBLIC_ID", { api_host: "https://owlee.example.com/api/posthog", cookieless_mode: "always" })
```

The SDKs post to `/e/`, `/i/v0/e/`, `/batch/`, `/capture/`, and `/i/v1/analytics/events` under that host, with or without the trailing slash. The token is the body's `api_key`, `Authorization: Bearer <token>`, or `properties.token`. Plain JSON, gzip (with or without `Content-Encoding`), and the base64 that posthog-js sends from `sendBeacon` are accepted, up to 1 MiB before and after gzip and 100 events in one request. Events then pass the same checks as `/api/receive`: origin, domain verification, rate limits, daily cap, bot filter, and retention. PostHog's HTML snippet works with that host too: Owlee serves posthog-js's `array.js`, web vitals scripts, and session recorder (`lazy-recorder.js`) under `/static/`, and an empty script for the ones it does not support (`surveys.js`, ...).

- `$pageview` is a page view, from `$current_url`, `$referrer`, `$screen_width` x `$screen_height`, and `$browser_language`.
- `$screen` is a page view with `$screen_name` as the path, so an app's screens show up in Pages.
- `$web_vitals` is a performance event with LCP, INP, CLS, and FCP.
- An event without the `$` prefix is a custom event. Characters other than letters, digits, `_`, and `-` in its name become `_`. Its properties without the `$` prefix are its data.
- `$exception` goes to the site's error app, if it names one (see below), and is ignored otherwise.
- Other `$` events (`$autocapture`, `$pageleave`, `$identify`, `$set`, ...) are ignored. `Application Opened` and `Application Backgrounded` from the mobile SDKs are ignored too, so they do not end a bounce. `distinct_id` is ignored too: the visitor id is the same cookieless hash as for `/data.js`.

Mobile apps and servers send no `Origin` or `Referer`, so the site refuses them until an editor turns on **Accept events without an Origin** in **PostHog SDKs** on the site's **Settings** tab (`PUT /api/sites/{id}/origin`). A request with a foreign `Origin` is still refused. The token is public, so the rate limits and the daily cap are the guard. Events from a native or server SDK take their OS (`$os_name`, or `$os`) and device type (`$device_type`) from the event, as their user agent does not describe the device. The user agent of an app SDK (`posthog-ios/<version>`, `posthog-android/<version>`) is the same on every device, so the visitor id of its events hashes `$device_manufacturer`, `$device_model`, `$os_name`, `$os_version`, `$screen_width` x `$screen_height`, `$locale`, and `$timezone` in place of the user agent. A server SDK sends from the server's address, so its events share one visitor id unless the user agent differs. Events keep the time they happened, as PostHog computes it, so events that an app queued offline count on the day and in the visit when they happened. The SDK's `timestamp` is moved by the device's clock skew: the difference between the time the SDK sent the request (the `PostHog-Request-Timestamp` header or the body's `created_at` or `sent_at`) and the receive time. An `offset` counts back from the receive time. An event without a `timestamp`, more than 23 hours ahead, or older than 7 days (or the analytics retention, when it is shorter) gets the receive time. The visitor id still changes with the month of the receive time. `/flags` answers an empty flag set. `/array/<token>/config` answers the remote config that the SDKs fetch at start-up, so posthog-js keeps gzip on and leaves feature flags, autocapture, web vitals, surveys, and heatmaps off, and recordings too unless the site's error app stores replays (see below). Surveys, feature flags, person properties, and recordings from the mobile SDKs are not supported.

PostHog's SDKs report errors as `$exception` events. To keep them, an editor picks an error app under **Send errors to** in **PostHog SDKs** on the site's **Settings** tab (`PUT /api/sites/{id}/posthog-errors` with `{"posthog_error_app_id": "<app id>"}`, or `null` to turn it off). The app must be in the site's workspace. The remote config then answers `autocaptureExceptions: true` and `errorTracking.autocaptureExceptions: true`, so posthog-js and the mobile SDKs report uncaught errors without code. Each event becomes an error event of that app and passes the app's rules: allowed domains, its rate limit, inbound filters, daily cap, spike protection, sampling, scrubbing, and retention. Nothing of it lands in analytics. `$exception_list` becomes the exceptions, the thrown error last as Sentry orders them, with their frames and `mechanism.handled`. `$exception_level` is the level, `$exception_fingerprint` the fingerprint, `distinct_id` the user id, `$app_version` the release, `$lib` the SDK, `$current_url` the request URL, and `$os`, `$browser`, and `$device_type` the contexts. `$session_id` is the `posthog_replay_id` tag, and without its dashes the `replayId` tag that links the session's replay. The frame `platform` sets the event platform (`javascript`, `node`, `java`, `dart`, or `cocoa` for `apple`). A frame's `chunk_id` is used as the debug id of its source map. An event that the app refuses is counted in the app's dropped events and does not fail the request: the SDK gets `200`, so it does not send the batch with its analytics again.

posthog-js records sessions with rrweb when the site names an error app that stores replays (**Store replays** in the app's **Session replay** panel). The remote config then answers `sessionRecording` with the endpoint `/s/` and console logs on, and no sample rate, minimum duration, or network capture. The config is cached for 5 minutes, so a change reaches pages within that time. posthog-js does not record with `cookieless_mode: "always"`. When the app stores replays, the **PostHog SDKs** panel shows a second snippet for consent:

```js
posthog.init("YOUR_PUBLIC_ID", {
  api_host: "https://owlee.example.com/api/posthog",
  cookieless_mode: "on_reject",
  opt_out_capturing_by_default: true,
})
posthog.opt_in_capturing()  // from the consent banner, when the visitor accepts
```

Until the visitor accepts, posthog-js sends cookieless analytics and records nothing. After `posthog.opt_in_capturing()`, it keeps its ids in a cookie and `localStorage` and records the session. `posthog.opt_out_capturing()` goes back to cookieless analytics.

posthog-js posts recordings to `/s/` under the same host, gzip as `text/plain`, one request for each session and window. The site's origin check and domain verification apply, then the app's replay rules: **Store replays**, allowed domains, inbound filters, the replay buckets, the daily byte cap, the hourly cap on new replays, the segment size cap, and retention. The `$session_id` without dashes is the replay id, each request is the next part of the replay, and the packed fields of posthog-js (`cv: "2024-10"`) are unpacked when they arrive, within `OWLEE_REPLAY_MAX_SEGMENT_BYTES`. The replay takes its page URLs from rrweb's page loads and posthog-js's page changes, the browser and OS from the `User-Agent`, and the user from `distinct_id`. A `$exception` of the session links to the replay, so its event shows **Watch replay**. A full bucket or cap answers `429`, a malformed recording `400`, and a site without such an app `200`, which drops the recording. posthog-js masks every input by default and Owlee keeps that default: keep `maskAllInputs` on, and add `maskTextSelector` or `blockSelector` for text that is personal. Nothing of a recording lands in analytics.

PostHog's SDKs send an app's logs as OTLP to `/i/v1/logs` under the same host, with the token as `Authorization: Bearer <token>` or `?token=`. Owlee stores them in the telemetry source that an editor picks in **Send logs to** in **PostHog SDKs** on the site's **Settings** tab (`PUT /api/sites/{id}/posthog-logs`, a source of the same workspace). Until then, and for an unknown token, the route answers `401`. Then `/api/posthog/i/v1/logs` works as `/otlp/v1/logs` for that source: protobuf or JSON, gzip with or without `Content-Encoding`, and the same answers, rate limits, body limit, daily cap, and filters. The site's public id is public, so anyone who has it can then write logs to the source. Deleting the source turns the route off.

Raw `insight_events` rows, including link clicks, older than `OWLEE_ANALYTICS_RETENTION_DAYS` (90) are deleted in batches, with their visits and per-day visitor ids. Daily rollups (`insight_daily`, `insight_link_daily`, and the dimension tables) stay, and those are what the overview reads. `insight_events(timestamp)` is indexed for the delete.

Visitor ids rotate monthly. A visit ends after 30 minutes of idle time. Set `OWLEE_PROXY_HOPS` when Owlee sits behind a reverse proxy (`1` for Traefik or Coolify, which is the default in `deploy/compose.yaml`; `2` when Cloudflare is also in front, which enables `cf-ipcountry` / `cf-region` / `cf-ipcity`). `0` ignores `X-Forwarded-For` and treats the proxy as the client, so every visitor shares one rate-limit bucket. `X-Forwarded-For` and the Cloudflare headers are read only when the TCP peer is in `OWLEE_TRUSTED_PROXIES` (comma-separated CIDRs; the default is loopback and private networks, `none` trusts no proxy, `0.0.0.0/0` is refused). A client that reaches the port directly cannot fake its address or location. Add the Cloudflare ranges only if Cloudflare connects to Owlee with no proxy between them. Point `OWLEE_GEOIP_PATH` at a MaxMind or DB-IP city `.mmdb` if you want country, region, and city without Cloudflare. DB-IP Lite data is published by [DB-IP](https://db-ip.com).

Login, registration, password reset, and setup share one limit per client IP (`OWLEE_LOGIN_RATE_IP_*`). Login also has a limit per account and client address (`OWLEE_LOGIN_RATE_ACCOUNT_*`, 5 at once and then 1 a minute), so wrong guesses from one address do not lock the owner out at another. Each attempt takes a token before the hash, and a successful login or a password reset gives them back. A second limit per account counts every address, at 5 times the rate and 20 times the burst, and caps guesses that come from many addresses. A wrong current password on the change-password form uses the limit per account and address. Both limits are checked before the password hash. A login with an unknown email still checks a hash, so the response time does not show which emails have an account. A full bucket answers `429` with `Retry-After`.

A request that runs longer than 60 seconds gets `408`. The server stops cleanly on Ctrl+C or SIGTERM (`docker stop`).

Short links redirect with `307` or `308` and `Cache-Control: no-store`. On Owlee's own hostname use `/go/{slug}`. On any other hostname that you added under **Links**, the path is the slug. `HEAD` requests and known bots follow the redirect and are not counted.

When public sharing is on, these routes need no session. Counts below the site's threshold are folded into **Other**:

```text
GET /api/public/sites/{slug}/overview?from=<unix>&to=<unix>
GET /api/public/sites/{slug}/{path|referrer|country|browser|os|device}
GET /api/public/links/{slug}/overview
GET /api/public/links/{slug}/{referrer|country|browser|os|device}
```

The matching pages are `/share/sites/{slug}` and `/share/links/{slug}`.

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

The domain follows [OpenStatus](https://github.com/openstatusHQ/openstatus): monitors, check history, status pages and components, incident timelines, maintenance, and a notification provider list. Hosted regions and billing are not in this MVP. The Owlee process runs its own checks with `region = local`. [Agents](#agents) are the private locations: their results use the agent name as the region.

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
docs            README screenshots
examples        PHP, JavaScript, and Rust programs that send errors
```

## Privacy

[PRIVACY.md](PRIVACY.md) lists what Owlee stores, how long it keeps it, and how to answer access and erasure requests.

## Attribution

Cookieless analytics and the link shortener reimplement [Beacon](https://github.com/ShadowArcanist/beacons) by ShadowArcanist, which is MIT licensed. Copyright (c) 2026 ShadowArcanist. The tracker in `internal/insights/tracker.js` is wire-compatible with Beacon's tracker and also defines `window.owleeEvent`. See [NOTICE](NOTICE).

Point Coolify at `ghcr.io/coollabsio/owlee:0.1.0`. `OWLEE_IMAGE` is the compose override. The source repository is `https://github.com/coollabsio/owlee`. API problem URLs use `https://owlee.io/problems/...`.

## License

Apache-2.0. See [LICENSE](LICENSE). [NOTICE](NOTICE) names the third-party code that Owlee bundles: the tracker, posthog-js, and the replay player. The Docker image has both files in `/usr/share/doc/owlee/`, and each GitHub release has them as assets.
