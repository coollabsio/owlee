# Shared domains

Analytics sites and short-link hostnames each had their own DNS TXT check. Each row had its own random token, so a user who used `example.com` for a site and `go.example.com` for links added two TXT records and clicked Verify two times. This design moves ownership proof into one workspace-level list of domains. A user verifies a domain one time. Every site and link hostname on that domain, or on a subdomain of it, is then verified.

## Data shape

- `domains` is the ownership registry. One row is one domain that a workspace claims: `id`, `workspace_id`, `domain`, `verify_token`, `verified`, `verified_at`, `created_at`. `UNIQUE (workspace_id, domain)`.
- `insight_sites.domain` and `insight_link_hosts.hostname` keep a plain hostname. They have no verification columns. Their status is derived when Owlee reads them.
- `covers(domain, host)` is a pure function: `host == domain || host.ends_with("." + domain)`.

## Decisions

| # | Decision | Why |
|---|---|---|
| D1 | One `domains` table per workspace holds the TXT token and the `verified` flag. Sites and link hostnames lose `verified`, `verify_token`, and `verified_at`. | One proof per domain. The status cannot drift between two copies. |
| D2 | A verified domain covers itself and every subdomain. `example.com` covers `go.example.com` and `www.example.com`. | Only the owner of the zone can write `_owlee-verify.example.com`, and that owner controls every subdomain. Without this rule a site on `example.com` and links on `go.example.com` still need two checks. |
| D3 | A site or link hostname is verified when a verified domain in the same workspace covers it. Owlee derives this when it reads the row. | No status to keep in sync. Deleting or losing a domain unverifies everything under it at once. |
| D4 | `UNIQUE (workspace_id, domain)`, not a global unique. | A workspace cannot block the real owner by claiming a domain it cannot verify. Each workspace proves ownership with its own token. |
| D5 | The TXT record stays `_owlee-verify.<domain>` with value `owlee-verify=<token>`. The hourly re-check runs on `domains` only. | Same record format as before. One table to re-check. |
| D6 | `insight_domains` becomes `insight_link_hosts`, `insight_links.domain_id` becomes `host_id`, and the API moves from `/api/domains` to `/api/link-hosts`. `/api/domains` is the registry. | "Domain" now means one thing: an owned, verified zone. A link host is a hostname that serves redirects. Owlee has no installs, so no compatibility path. |
| D7 | `POST /api/sites/{id}/verify` and `POST /api/link-hosts/{id}/verify` are removed. `POST /api/domains/{id}/verify` is the only verify action. | One place to verify. |
| D8 | The Analytics sidebar gets a "Domains" item at `/domains`, next to Sites and Links. Each row shows its status, its TXT record, and the sites and link hosts it covers. | Domains are shared by both pages, so they get their own page in the same product group. |
| D9 | An unverified site or link host shows a link to `/domains?add=<host>`. It opens the Verify dialog of the domain that covers the host, or the add dialog with the host filled in when none does. | The user fixes the problem from where they see it. |
| D10 | A new link needs a link host that a verified domain covers. Development mode still serves unverified sites and hosts, as before. | Same rules as before, with the new source of truth. |
| D11 | Saving a site or link host adds its hostname to the domain list, unverified, unless a domain in the workspace already covers it. A migration does the same for rows that existed before. Deleting a domain does not bring it back until the site or host is saved again. | The user sees the domain to verify right after they add a site. A parent domain added first stops the extra rows. |
