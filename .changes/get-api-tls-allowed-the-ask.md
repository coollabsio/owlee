---
type: added
---
`GET /api/tls-allowed`, the `ask` endpoint of Caddy on-demand TLS for short-link hosts and status page hostnames

- It answers `200` for a hostname that Owlee serves and that a verified domain covers, and `404` for any other hostname, so one Caddy setup covers every custom hostname
