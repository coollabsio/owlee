# Owlee

Owlee is a self-hosted uptime monitor, status page, error tracker, log and trace store, web analytics tool, and link shortener from [coolLabs](https://github.com/coollabsio), the team behind [Coolify](https://github.com/coollabsio/coolify). It is one Go binary with SQLite by default, or Postgres. The website is [owlee.io](https://owlee.io).

> [!WARNING]
> Owlee is early software, and 0.1.0 is its first release. Each release migrates the database forward, and there is no downgrade. Back up before you upgrade, and pin a version tag such as `ghcr.io/coollabsio/owlee:0.1.0` instead of `latest`. See [Upgrading](docs/install.md#upgrading).

![Dashboard](docs/screenshots/dashboard.png)

![Public status page](docs/screenshots/status-page.png)

## What it does

- Uptime: HTTP, TCP, and heartbeat monitors, incidents that open and resolve automatically, maintenance windows, and agents that check targets in private networks.
- Status pages: public pages with components and 90-day uptime bars, on a slug or on your own hostname.
- Notifications: email, webhooks, Slack, Discord, Telegram and ntfy.
- Errors: send events with the official Sentry SDKs. Source maps, Android mappings and session replay are supported.
- Logs and traces: send them with OpenTelemetry (OTLP/HTTP). Search logs, follow a live tail, and view traces.
- Analytics: cookieless page views, events and Core Web Vitals, with feature flags for PostHog SDKs.
- Short links: links on your own domains, with click counts.
- Teams: workspaces, invitations, an audit log, API tokens and an MCP server.

## Quick start

```bash
export OWLEE_APP_KEY="$(openssl rand -base64 32)"   # store it with your backups
docker run -d --name owlee --restart unless-stopped -p 127.0.0.1:8080:8080 -v owlee-data:/var/lib/owlee \
  -e OWLEE_APP_KEY="$OWLEE_APP_KEY" \
  -e OWLEE_PUBLIC_ORIGIN=https://status.example.com \
  -e OWLEE_PROXY_HOPS=1 \
  ghcr.io/coollabsio/owlee:0.1.0
```

Run `docker logs owlee`, open the `Initial setup URL`, and create the owner account. Put a TLS proxy in front of Owlee, see [Reverse proxy and TLS](docs/install.md#reverse-proxy-and-tls).

## Documentation

- [Install and run](docs/install.md)
- [Configuration](docs/configuration.md)
- [Using Owlee](docs/usage.md)
- [Development](docs/development.md)
- [Releases](RELEASE.md)
- [Privacy](PRIVACY.md)

## License

Apache-2.0, see [LICENSE](LICENSE). Analytics and short links are based on [Beacon](https://github.com/ShadowArcanist/beacons) by ShadowArcanist (MIT). [NOTICE](NOTICE) and [THIRD_PARTY_LICENSES](THIRD_PARTY_LICENSES) list the bundled third-party code.
