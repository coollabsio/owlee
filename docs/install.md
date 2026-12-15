# Install and run

## Docker

Owlee needs two settings in production: `OWLEE_APP_KEY`, which encrypts the secrets saved in the database, and `OWLEE_PUBLIC_ORIGIN`, the URL people open. Make the key once and keep it with your backups. With another key, Owlee cannot read the saved secrets, and someone must enter them again.

Run the published image and pin a version:

```bash
export OWLEE_APP_KEY="$(openssl rand -base64 32)"   # once; store it with your backups
docker run -d --name owlee --restart unless-stopped -p 127.0.0.1:8080:8080 -v owlee-data:/var/lib/owlee \
  -e OWLEE_APP_KEY="$OWLEE_APP_KEY" \
  -e OWLEE_PUBLIC_ORIGIN=https://status.example.com \
  -e OWLEE_PROXY_HOPS=1 \
  ghcr.io/coollabsio/owlee:0.1.0
```

An `https://` origin means a TLS proxy in front of Owlee, so this example sets `OWLEE_PROXY_HOPS=1`. See [Reverse proxy and TLS](#reverse-proxy-and-tls). A plain `http://` origin starts with a warning, because the session cookie is not `Secure`. `latest` is the newest stable release.

To build the image from the repository instead, run `docker build -t owlee:local .` and use `owlee:local`.

With Compose, run these commands from the repository root. You can also put the variables in `deploy/.env`:

```bash
export OWLEE_APP_KEY="$(openssl rand -base64 32)"   # once; store it with your backups
export OWLEE_PUBLIC_ORIGIN=https://status.example.com
export OWLEE_IMAGE=ghcr.io/coollabsio/owlee:0.1.0
docker compose -f deploy/compose.yaml pull owlee
docker compose -f deploy/compose.yaml up -d --no-build
```

Without `OWLEE_IMAGE`, Compose builds `owlee:local` from the repository.

On a fresh volume the container prints `Initial setup URL`. Read it from the container logs (`docker logs owlee` or `docker compose -f deploy/compose.yaml logs owlee`), open it in a browser, and create the owner. Set `OWLEE_PUBLIC_ORIGIN` before the first start so the link uses the right host.

If you miss the URL, stop the container and issue another. With Postgres, Owlee can keep running.

```bash
docker stop owlee
docker run --rm -v owlee-data:/var/lib/owlee \
  -e OWLEE_PUBLIC_ORIGIN=https://status.example.com \
  -e OWLEE_APP_KEY="$OWLEE_APP_KEY" \
  ghcr.io/coollabsio/owlee:0.1.0 setup-token rotate
docker start owlee
```

With Compose, with the same variables set:

```bash
docker compose -f deploy/compose.yaml stop owlee
docker compose -f deploy/compose.yaml run --rm owlee setup-token rotate
docker compose -f deploy/compose.yaml start owlee
```

### Reverse proxy and TLS

Owlee serves plain HTTP. Put a proxy in front of it for TLS. The proxy must pass the `Host` header and add the client address to `X-Forwarded-For`.

Set `OWLEE_PROXY_HOPS` to the number of proxies in front of Owlee: `1` for one proxy, `2` when Cloudflare is also in front. `deploy/compose.yaml` sets `1`. With the default `0`, every visitor has the proxy's address and they share one rate limit. Owlee reads the header only from peers in `OWLEE_TRUSTED_PROXIES`, which defaults to loopback and private networks, including Docker's.

Publish the port on loopback only, such as `-p 127.0.0.1:8080:8080`. On a port open to the internet, a visitor could skip the proxy, set `X-Forwarded-For`, and get around the per-IP limits of sign-in and ingest. A proxy in a container on the same Docker network needs no published port.

Caddy gets a certificate on its own:

```text
status.example.com {
	reverse_proxy 127.0.0.1:8080
}
```

nginx needs a larger body limit than its default of 1 MiB, because replays can be 10 MiB and source map uploads 16 MiB:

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

Short-link hosts and status page hostnames are custom hostnames. Add a proxy block for each of them, or set up the proxy once as the next sections show. Then a new custom hostname needs no proxy change: the customer adds the DNS records, and you verify the domain in Owlee.

#### Custom hostnames with on-demand TLS

Caddy can get a certificate at the first TLS handshake of a hostname. It first asks Owlee at `/api/tls-allowed`, and Owlee allows only hostnames that it serves on a verified domain.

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

Your named sites keep their blocks. Only other hostnames go to the `https://` block. Ports 80 and 443 must reach Caddy.

Coolify with the Caddy proxy:

1. In `Servers > Proxy`, add this label to the Caddy service of the proxy compose. Replace `<owlee-container>` with the container name of the Owlee resource.

   ```text
   caddy.on_demand_tls.ask=http://<owlee-container>:8080/api/tls-allowed
   ```

2. In the Owlee resource, add these container labels. Keep the labels that Coolify makes for the Owlee domain.

   ```text
   caddy_1=https://
   caddy_1.tls.on_demand=
   caddy_1.reverse_proxy={{upstreams 8080}}
   ```

3. Restart the proxy and redeploy Owlee. To check, read `/config/caddy/Caddyfile.autosave` in the proxy container. It must have the `on_demand_tls` block and the `https://` site.

#### Custom hostnames with Traefik

Traefik, the default Coolify proxy, gets certificates only for the hostnames in its router rules. Owlee gives it those rules at `/api/traefik`, which Traefik's HTTP provider polls every 5 seconds. A new hostname gets its certificate soon after its domain is verified.

1. Set two variables on the Owlee resource and redeploy it:

   ```bash
   OWLEE_TRAEFIK_TOKEN=<openssl rand -hex 32>
   OWLEE_TRAEFIK_UPSTREAM=http://<owlee-container>:8080
   ```

   The upstream is the URL at which Traefik reaches Owlee on the Docker network. The routers use the certificate resolver `letsencrypt` and the entry points `http` and `https`, the Coolify names. Change them with `OWLEE_TRAEFIK_CERT_RESOLVER`, `OWLEE_TRAEFIK_HTTP_ENTRYPOINT` and `OWLEE_TRAEFIK_HTTPS_ENTRYPOINT`.

2. In `Servers > Proxy`, add these arguments to the `command` of the Traefik service and restart the proxy:

   ```yaml
   - '--providers.http.endpoint=http://<owlee-container>:8080/api/traefik'
   - '--providers.http.headers.Authorization=Bearer <the token>'
   ```

3. Open the Traefik dashboard or the proxy logs and look for the routers `owlee-host-1@http` and `owlee-host-1-http@http`.

## Postgres

Owlee uses SQLite by default. To use Postgres, set `OWLEE_DATABASE_URL` to a URL that starts with `postgres://` or `postgresql://`:

```bash
-e OWLEE_DATABASE_URL=postgres://owlee:<password>@db.example.com:5432/owlee
```

`deploy/compose.yaml` has a Postgres service in comments. Uncomment the `db` service, `depends_on`, the `owlee-pg` volume and `OWLEE_DATABASE_URL`, and set `OWLEE_DB_PASSWORD` in the environment.

## First-run setup

A new database has no open sign-up. On first start the server prints one line to stderr:

```text
Initial setup URL: https://status.example.com/setup?token=...
```

Open that URL and create the owner account, which is the root user. The token expires after 30 minutes. If it is lost or expired, run `owlee setup-token rotate` (on SQLite, stop Owlee first). `--origin https://status.example.com` sets the host of the URL. After the owner exists, setup cannot run again.

Open the dashboard at exactly `OWLEE_PUBLIC_ORIGIN`. Changes from another origin get `403`, and `127.0.0.1` and `localhost` are different origins.

To let people register, save a mail server in Admin, or set `OWLEE_SMTP_HOST` and `OWLEE_SMTP_FROM`, then turn on Open registration. The same mail server sends password reset links. Without it, no reset mail is sent.

New accounts are members, who can read but not change anything. The root user can make an account an installation admin, who can change everything except the instance settings and other installation admins.

Without a mail server, add people in one of these ways:

- An installation admin sends a workspace invite. The link lets a person without an account choose a name and password.
- In Admin > Users, an installation admin creates, disables, enables, or deletes accounts and sets passwords. An account that owns a workspace cannot be deleted, so disable it instead.
- On the host, use `owlee user`. On SQLite, stop Owlee first:

```bash
owlee user create --email ada@example.com --name Ada    # asks for the password
echo "$PASSWORD" | owlee user set-password --email ada@example.com --password-stdin
owlee user disable --email ada@example.com
owlee user enable --email ada@example.com
```

`owlee user set-password` also resets a lost root password.

## Back up and restore

`owlee backup <path>` copies the SQLite database to a new file while Owlee keeps running:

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

Keep `OWLEE_APP_KEY` with every backup. Without it, Owlee cannot read the saved SMTP password, notification channel settings, and monitor request headers and bodies, and someone must enter them again.

To restore a SQLite backup:

1. Stop Owlee.
2. Replace `owlee.sqlite` with the backup file.
3. Delete `owlee.sqlite-wal` and `owlee.sqlite-shm` if they exist.
4. Start Owlee with the same `OWLEE_APP_KEY`.

In Docker, run this from the directory that holds `backup.sqlite`:

```bash
docker stop owlee
docker run --rm -v owlee-data:/var/lib/owlee -v "$PWD:/restore:ro" --entrypoint sh \
  ghcr.io/coollabsio/owlee:0.1.0 -c \
  'cp /restore/backup.sqlite /var/lib/owlee/owlee.sqlite && rm -f /var/lib/owlee/owlee.sqlite-wal /var/lib/owlee/owlee.sqlite-shm'
docker start owlee
```

On Postgres, use `pg_dump` and `pg_restore`. The image has the Postgres 17 clients, which cannot dump a newer server. Stop Owlee before a restore:

```bash
pg_dump --format=custom --file=owlee.dump "$OWLEE_DATABASE_URL"
pg_restore --clean --if-exists --no-owner --dbname="$OWLEE_DATABASE_URL" owlee.dump
```

### SQL shell

`owlee db` opens the database in `sqlite3` or `psql`. Changes in the shell skip all of Owlee's checks, so make a backup first.

```bash
docker exec -it owlee /owlee db
docker compose -f deploy/compose.yaml exec owlee /owlee db
```

### Disk space

Every hour, Owlee deletes data older than its retention settings, such as `OWLEE_CHECK_RETENTION_DAYS` ([Configuration](configuration.md)). The SQLite file shrinks after that.

### Object storage

Replays and source maps are the largest data Owlee stores. By default they are in the database. To keep them in an S3-compatible bucket, such as AWS S3, Cloudflare R2, Backblaze B2, or MinIO, the root user saves the bucket in `Admin > Storage` and turns on `Store in the bucket`. Turn on `Path-style URLs` for MinIO and other services that do not support bucket names in the hostname.

- Owlee tests the bucket with one object under `.owlee-probe/` before it saves it.
- Owlee moves files to the bucket in the background. Turn the switch off to move every file back. `Admin > Storage` shows how many files are left to move and the last error.
- The bucket cannot be removed or changed while files are in it. Move them back to the database first.
- To set the bucket in the environment instead, set `OWLEE_S3_BUCKET`, `OWLEE_S3_ENDPOINT`, `OWLEE_S3_ACCESS_KEY_ID` and `OWLEE_S3_SECRET_ACCESS_KEY` ([Configuration](configuration.md)). They replace the settings in `Admin > Storage`. `OWLEE_S3_BLOBS=false` turns the switch off. Before you change the endpoint, bucket or prefix, set `OWLEE_S3_BLOBS=false`, restart, and wait until `Admin > Storage` shows that every file is in the database. Otherwise Owlee does not start.
- `owlee backup` copies only the database. Back up the bucket too, for example with versioning or replication.

## Upgrading

When a newer release is out, installation admins see `Update to v<version>` in the sidebar. Set `OWLEE_UPDATE_CHECK=false` to turn the check off.

1. Read the [release notes](https://github.com/coollabsio/owlee/releases) for every release between your version and the new one.
2. Back up the database with `owlee backup` or `pg_dump`, and keep `OWLEE_APP_KEY` with the backup.
3. Change the pinned tag, for example from `ghcr.io/coollabsio/owlee:0.1.0` to the new version, and start the new container. Migrations run when Owlee starts.

If a migration fails, Owlee does not start, and the database stays at the last migration that worked. An older release refuses a database that a newer one migrated. To go back, stop Owlee, restore the backup from step 2, and start the older tag. Data written after the upgrade is lost.
