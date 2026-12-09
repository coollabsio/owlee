---
type: fixed
---
Lost OTLP batches and error events with a `503` when many writes arrived at the same time on SQLite

- Write requests wait in turn for the database and no longer fail after 5 seconds
- The SQLite WAL file stays below about 100 MB while many writes arrive at the same time
