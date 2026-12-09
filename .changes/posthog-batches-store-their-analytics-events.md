---
type: changed
---
PostHog batches store their analytics events in one database transaction on SQLite

- An event that fails does not stop the other events of its batch, and does not count against the daily quota
