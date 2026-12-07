---
type: added
---
`GET /api/traefik`, a Traefik HTTP provider endpoint that gives Traefik a router for each custom hostname

- Set `OWLEE_TRAEFIK_TOKEN` and `OWLEE_TRAEFIK_UPSTREAM`, and point `--providers.http.endpoint` at it. Each verified short-link host and status page hostname gets a TLS router with the certificate resolver and an HTTP to HTTPS redirect
