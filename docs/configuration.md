# Configuration

Owlee reads these environment variables. Production is `OWLEE_ENV` unset or `production`. The Docker image sets `OWLEE_ENV`, `OWLEE_BIND`, `OWLEE_PORT`, and `OWLEE_DATABASE_PATH`. [`.env.example`](../.env.example) has the same list with comments. A value that does not parse stops the start with an error that names the variable, except `OWLEE_LOG`, which then falls back to `info`.

| Variable | Default | Meaning |
| --- | --- | --- |
| `OWLEE_ENV` | `production` | `development` or `production` |
| `OWLEE_BIND`, `OWLEE_PORT` | `127.0.0.1` in development, `0.0.0.0` in production; `43123` (`8080` in the image) | Listen address |
| `OWLEE_PUBLIC_ORIGIN` | required in production | The URL people open ([First-run setup](install.md#first-run-setup)) |
| `OWLEE_APP_KEY` | required in production | Encrypts saved secrets, base64 of 32 bytes |
| `OWLEE_DATABASE_PATH` | `data/owlee.sqlite` (`/var/lib/owlee/owlee.sqlite` in the image) | SQLite file |
| `OWLEE_DATABASE_URL` | none | `postgres://` URL. Selects Postgres ([Postgres](install.md#postgres)) |
| `OWLEE_LOG` | `info` | Filters the server log: `level` and `target=level`, such as `info,platform/config=debug`. A target is the Go package and file, such as `platform` or `platform/config`. `OWLEE_LOG=info,server/access=debug` adds one line per request with its method, route, status, duration and size; query strings, headers and bodies are never logged. Keep `info,` in front: a value with only `server/access=debug` turns every other log line off |
| `OWLEE_SMTP_HOST`, `OWLEE_SMTP_PORT`, `OWLEE_SMTP_USERNAME`, `OWLEE_SMTP_PASSWORD`, `OWLEE_SMTP_FROM` | none, port `587` | Mail server. `OWLEE_SMTP_FROM` is required with `OWLEE_SMTP_HOST` |
| `OWLEE_S3_BUCKET`, `OWLEE_S3_ENDPOINT`, `OWLEE_S3_ACCESS_KEY_ID`, `OWLEE_S3_SECRET_ACCESS_KEY` | none | The bucket for replays and source maps ([Object storage](install.md#object-storage)). `OWLEE_S3_BUCKET` turns it on, and the other three are required with it. They replace the bucket saved in Admin |
| `OWLEE_S3_REGION`, `OWLEE_S3_PREFIX`, `OWLEE_S3_PATH_STYLE` | `us-east-1`, none, `false` | Region, key prefix, and `endpoint/bucket/key` URLs for MinIO and other services that do not support bucket names in the hostname |
| `OWLEE_S3_BLOBS` | `true` | New replays and source maps move to the bucket. `false` moves every file back to the database |
| `OWLEE_OPEN_SIGNUP` | | Ignored. The root user opens registration in Admin |
| `OWLEE_ARGON_MEMORY_KIB` | `19456` | Memory of each new password hash (Argon2id), in KiB |
| `OWLEE_PROXY_HOPS` | `0` | Proxies in front of Owlee that add to `X-Forwarded-For` ([Reverse proxy and TLS](install.md#reverse-proxy-and-tls)) |
| `OWLEE_TRAEFIK_TOKEN` | none | Turns on `GET /api/traefik`, the Traefik HTTP provider endpoint for custom hostnames. Traefik sends it as a bearer token. 32 or more characters ([Custom hostnames with Traefik](install.md#custom-hostnames-with-traefik)) |
| `OWLEE_TRAEFIK_UPSTREAM` | required with `OWLEE_TRAEFIK_TOKEN` | The URL at which Traefik reaches Owlee, such as `http://owlee:8080` |
| `OWLEE_TRAEFIK_CERT_RESOLVER`, `OWLEE_TRAEFIK_HTTP_ENTRYPOINT`, `OWLEE_TRAEFIK_HTTPS_ENTRYPOINT` | `letsencrypt`, `http`, `https` (the Coolify names) | The certificate resolver and entry points of the routers that Owlee gives Traefik |
| `OWLEE_TRUSTED_PROXIES` | loopback and private networks | Peers whose forwarding headers are read. `none` trusts no peer |
| `OWLEE_CONNECTIVITY_TARGETS` | `1.1.1.1:443,8.8.8.8:443,9.9.9.9:443` | Hosts that prove the Owlee host has network, or `off` |
| `OWLEE_MONITOR_PRIVATE_TARGETS` | `true` in development, `false` in production | Monitors that the server runs may check loopback and private addresses. Agents do not use this setting. Monitors always refuse link-local addresses (`169.254.0.0/16`, `fe80::/10`), the cloud metadata addresses `100.100.100.200` and `fd00:ec2::254`, and IPv6 forms of these addresses (IPv4-mapped, NAT64, 6to4). Monitors that the server runs do not use `HTTP_PROXY` or `HTTPS_PROXY` |
| `OWLEE_ALLOW_PRIVATE_WEBHOOKS` | `true` in development, `false` in production | Webhook, Slack, and Discord channels may send to private addresses |
| `OWLEE_UPDATE_CHECK` | `true` | Asks the coolLabs CDN for the latest release ([Upgrading](install.md#upgrading)) |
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
| `OWLEE_ERROR_KEEP_FIRST`, `OWLEE_ERROR_SAMPLE_WINDOW_SECS` | `5`, `3600` | Full events kept per issue, then one per window ([Errors](usage.md#errors)) |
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
| `OWLEE_AGENT_SERVER`, `OWLEE_AGENT_TOKEN`, `OWLEE_AGENT_CONFIG` | none | `owlee agent`: the server URL, the token, and a TOML file ([Agents](usage.md#agents)) |
| `OWLEE_AGENT_CHECK_<n>_<KEY>` | none | `owlee agent`: one check in the environment ([Agents](usage.md#agents)) |
| `OWLEE_TEST_POSTGRES_URL`, `OWLEE_TEST_MYSQL_URL` | none | Tests only: the Postgres server for `go test` and the conformance suite, and a MySQL server for the MySQL probe test |

`deploy/compose.yaml` also reads `OWLEE_IMAGE` and `OWLEE_DB_PASSWORD`. The binary does not.
