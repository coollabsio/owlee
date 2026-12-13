# Install and run

## Docker

```bash
docker build -t owlee:local .
export OWLEE_APP_KEY="$(openssl rand -base64 32)"   # once; store it with your backups
docker run -d --name owlee -p 127.0.0.1:8080:8080 -v owlee-data:/var/lib/owlee \
  -e OWLEE_APP_KEY="$OWLEE_APP_KEY" \
  -e OWLEE_PUBLIC_ORIGIN=http://localhost:8080 owlee:local
```

The image runs in production mode, so it needs `OWLEE_APP_KEY` and `OWLEE_PUBLIC_ORIGIN`. A plain `http://` origin starts with a warning, because the session cookie is not `Secure`.

`.github/workflows/release.yml` runs the CI tests, starts the image of each architecture once as a smoke test, then publishes `ghcr.io/coollabsio/owlee` for `linux/amd64` and `linux/arm64`. A push to `main` publishes the tags `main` and the seven-character commit SHA. A release tag such as `v0.1.0` publishes `0.1.0`, `0.1`, and `latest`. A pre-release tag such as `v0.2.0-rc.1` publishes only `0.2.0-rc.1`. So `latest` is the newest stable release, not the tip of `main`. The same workflow can be run by hand from the Actions tab. To check that an image was built by that workflow, run `gh attestation verify oci://ghcr.io/coollabsio/owlee:0.1.0 --repo coollabsio/owlee`.

To run the published image, pin a version:

```bash
docker run -d --name owlee --restart unless-stopped -p 127.0.0.1:8080:8080 -v owlee-data:/var/lib/owlee \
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

Owlee serves plain HTTP. Put a proxy in front of it for TLS. The proxy must pass the `Host` header, which link domains and status page hostnames need, and add the client address to `X-Forwarded-For`.

Owlee reads `X-Forwarded-For` only from a peer in `OWLEE_TRUSTED_PROXIES`. The default is loopback and private networks, which include Docker's networks. `OWLEE_PROXY_HOPS` is the number of proxies that add to the header, and Owlee takes the address that many entries from the right. With the default `0`, Owlee ignores the header and every visitor has the proxy's address. They then share one rate limit, analytics cannot tell them apart by address, and the server logs a warning. Set `OWLEE_PROXY_HOPS=1` for one proxy, and `2` when Cloudflare is also in front. `deploy/compose.yaml` sets `1`.

Publish the port on loopback only, such as `-p 127.0.0.1:8080:8080`, so that visitors cannot skip the proxy. Docker can forward a published port from its bridge gateway, for IPv6 clients, rootless Docker and Docker Desktop. That address is in a private network, so on a port open to the internet a visitor could set `X-Forwarded-For` to any address and get around the per-IP limits of sign-in and ingest. No route uses websockets or server-sent events, and the live tail of logs polls, so the proxy needs no streaming setup. Owlee answers `408` after 60 seconds. When `OWLEE_PUBLIC_ORIGIN` is https, Owlee sends `Strict-Transport-Security: max-age=31536000`, so the proxy does not need to set it.

Caddy gets a certificate on its own:

```text
status.example.com {
	reverse_proxy 127.0.0.1:8080
}
```

nginx needs a larger body limit than its default of 1 MiB, because replay envelopes can be 10 MiB and source map uploads 16 MiB:

```nginx
server {
    listen 443 ssl;
    server_name status.example.com;
    ssl_certificate     /etc/letsencrypt/live/status.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/status.example.com/privkey.pem;
    client_max_body_size 20m;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

Short-link hosts and status page hostnames are custom hostnames. You can add a block for each of them, or configure the proxy one time with on-demand TLS, as the next section shows.

#### Custom hostnames with on-demand TLS

Caddy can get the certificate of a hostname at its first TLS handshake. Before it does, it asks Owlee: `GET /api/tls-allowed?domain=<hostname>`. Owlee answers `200` when the hostname is an enabled short-link host or the hostname of a published status page, and a verified domain of its workspace covers it. Any other hostname gets `404`, so Caddy requests no certificate for it. After this setup, a new custom hostname needs no change to the proxy. The customer adds the DNS records, and you verify the domain in Owlee.

```text
{
	on_demand_tls {
		ask http://127.0.0.1:8080/api/tls-allowed
	}
}

status.example.com {
	reverse_proxy 127.0.0.1:8080
}

https:// {
	tls {
		on_demand
	}
	reverse_proxy 127.0.0.1:8080
}
```

Caddy uses the most specific site first, so `status.example.com` and your other sites keep their blocks. Only other hostnames go to the `https://` block. Ports 80 and 443 must reach Caddy for the ACME challenge.

**Coolify with the Caddy proxy.** The Coolify Caddy proxy is [caddy-docker-proxy](https://github.com/lucaslorentz/caddy-docker-proxy), which makes the Caddyfile from Docker labels. The proxy type applies to all resources of the server.

1. In **Servers > Proxy**, add this label to the Caddy service of the proxy compose. Global options must be labels on the proxy container. Replace `<owlee-container>` with the container name of the Owlee resource. The proxy reaches it on the Docker network.

   ```text
   caddy.on_demand_tls.ask=http://<owlee-container>:8080/api/tls-allowed
   ```

2. In the Owlee resource, add these container labels. Keep the labels that Coolify makes for the Owlee domain.

   ```text
   caddy_1=https://
   caddy_1.tls.on_demand=
   caddy_1.reverse_proxy={{upstreams 8080}}
   ```

3. Restart the proxy and redeploy Owlee. The proxy saves the Caddyfile that it made as `/config/caddy/Caddyfile.autosave` in the proxy container. Read it to make sure that it has the `on_demand_tls` block and the `https://` site.

#### Custom hostnames with Traefik

Traefik, the default Coolify proxy, has no on-demand TLS. It gets certificates only for the hostnames in its router rules. Owlee can give it those rules: Traefik's HTTP provider polls `GET /api/traefik`, every 5 seconds by default, and Owlee answers with one router for each custom hostname that it serves. A new hostname reaches Traefik at the next poll after its domain is verified, and Traefik then gets its certificate.

1. Set two variables on the Owlee resource and redeploy it:

   ```bash
   OWLEE_TRAEFIK_TOKEN=<openssl rand -hex 32>
   OWLEE_TRAEFIK_UPSTREAM=http://<owlee-container>:8080
   ```

   The upstream is the URL at which Traefik reaches Owlee on the Docker network. The routers use the certificate resolver `letsencrypt` and the entry points `http` and `https`, the names of the Coolify proxy. Change them with `OWLEE_TRAEFIK_CERT_RESOLVER`, `OWLEE_TRAEFIK_HTTP_ENTRYPOINT` and `OWLEE_TRAEFIK_HTTPS_ENTRYPOINT`, for example when the Coolify server uses another certificate resolver.

2. In **Servers > Proxy**, add these arguments to the `command` of the Traefik service and restart the proxy:

   ```yaml
   - '--providers.http.endpoint=http://<owlee-container>:8080/api/traefik'
   - '--providers.http.headers.Authorization=Bearer <the token>'
   ```

3. Open the Traefik dashboard, or the proxy logs, and look for the routers `owlee-host-1@http` and `owlee-host-1-http@http`.

Each hostname gets a TLS router with the certificate resolver, and a router on the plain HTTP entry point that redirects to HTTPS. The answer names the hostnames of every workspace, so Owlee answers `401` without the token and `404` when `OWLEE_TRAEFIK_TOKEN` is not set. Only DNS names in ASCII reach a rule.

## Postgres

Leave the SQLite path in place (it is unused for data) and set `OWLEE_DATABASE_URL`.

```bash
export OWLEE_DATABASE_URL=postgres://owlee:owlee@127.0.0.1:5432/owlee
go run ./cmd/owlee serve --listen 127.0.0.1:43123
```

The URL must start with `postgres://` or `postgresql://`. Integer columns are `BIGINT` so one SQL file decodes as a 64-bit integer on both engines.

## First-run setup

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

The root user opens registration in Admin. It stays closed until a mail server is saved there, or `OWLEE_SMTP_HOST` and `OWLEE_SMTP_FROM` are set, and the root user turns Open registration on. Clearing the saved mail server closes registration again. A person who opens `/register` enters an email address, and Owlee mails a link that works once, for 24 hours. The link opens a page where they choose a password. If the address already has an account, the mail says so instead, and the page shows the same message in both cases. `/forgot-password` mails a reset link that works once, for 1 hour, and the reset signs out every session of that account. Without a mail server, no reset mail is sent and the server logs a warning. Each address gets at most about 3 of these mails an hour.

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

Every response sends `Content-Security-Policy`, `X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff`, `Referrer-Policy: strict-origin-when-cross-origin`, `Cross-Origin-Opener-Policy: same-origin`, and a `Permissions-Policy` that turns off the camera, microphone, geolocation, and payments. Scripts, styles, images, and fonts load only from Owlee's origin. Public status pages (`/status/{slug}`, and `/` on the custom hostname of a status page) and share pages (`/share/...`) can be embedded in an iframe on any site. Every other page refuses framing. When `OWLEE_PUBLIC_ORIGIN` is https, Owlee sends `Strict-Transport-Security: max-age=31536000` ([Reverse proxy and TLS](#reverse-proxy-and-tls)).

Secrets saved in the database are encrypted with `OWLEE_APP_KEY`, base64 of 32 bytes (`openssl rand -base64 32`). Production does not start without it. Development uses a fixed public key and logs a warning. Keep the key with your backups. With another key, Owlee cannot read the saved SMTP password; it logs a warning, and the root user must enter the password again in Admin.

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
- To set the bucket in the environment instead, for example in `compose.yaml`, set `OWLEE_S3_BUCKET`, `OWLEE_S3_ENDPOINT`, `OWLEE_S3_ACCESS_KEY_ID` and `OWLEE_S3_SECRET_ACCESS_KEY` ([Configuration](configuration.md)). The variables replace the bucket and the switch in **Admin > Storage**, which then only shows them, and the secret is not saved in the database. `OWLEE_S3_BLOBS=false` turns the switch off. Owlee does not start when the variables name another endpoint, bucket or prefix than a saved bucket that holds files. Before you change the endpoint, bucket or prefix in the variables, set `OWLEE_S3_BLOBS=false`, restart, and wait until **Admin > Storage** shows that every file is in the database.
- `owlee backup` copies only the database. Back up the bucket too, for example with versioning or replication. A restored database can point to objects that are gone, and Owlee then shows those replay parts and source maps as missing.

## Upgrading

When a newer release is out, installation admins see **Update to v<version>** in the sidebar. Owlee asks `https://cdn.coollabs.io/owlee/version.json` at most once a day and sends nothing about the installation except its version in the `User-Agent`. Set `OWLEE_UPDATE_CHECK=false` to turn the check off.

1. Read the [release notes](https://github.com/coollabsio/owlee/releases) for every release between your version and the new one.
2. Back up the database with `owlee backup` or `pg_dump`, and keep `OWLEE_APP_KEY` with the backup.
3. Change the pinned tag, for example from `ghcr.io/coollabsio/owlee:0.1.0` to the new version, and start the new container. Migrations run when Owlee starts.

Each migration runs once, inside a transaction. If a migration fails, Owlee does not start, and the database stays at the last migration that worked. To go back to an older release, stop Owlee, restore the backup from step 2, and start the older tag. An older binary refuses a database that a newer one migrated, with `database schema version ... is newer than this binary`. Data written after the upgrade is lost when you restore the backup.
