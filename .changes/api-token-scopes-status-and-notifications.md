---
type: added
---
API token scopes `status` and `notifications` for monitors, status pages, incidents, maintenances and notification channels

- A token limited to projects reaches only their monitors, status pages, incidents and maintenances, and cannot reach notification channels. A token reads monitor URLs without credentials and query string, and sending such a URL back keeps the saved one
