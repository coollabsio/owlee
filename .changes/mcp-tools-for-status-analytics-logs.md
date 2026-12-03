---
type: changed
---
MCP tools for every API operation, with typed arguments and tool annotations

- Each API operation is a tool with the same name, so MCP alone can set up projects, error apps, analytics sites, monitors, notification channels, status pages and OTLP sources
- A tool takes the same numbers, booleans and lists as the REST API, and `tools/list` holds only the tools the token's scopes allow
- Read tools are marked read-only and delete tools destructive, an empty answer reads `Done.`, and a failed call returns the problem JSON as an error result
