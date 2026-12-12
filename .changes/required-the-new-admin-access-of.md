---
type: changed
breaking: true
---
Required the new `admin` access of the `errors`, `agents`, `insights` and `sources` API token scopes to rotate keys and tokens, make stats public, change which events an app or site accepts, and reset the stats of a site

- A token with `write` or `delete` gets `403 missing_scope` on these routes. Give a token that calls them the `admin` access in `Settings > API & MCP`
