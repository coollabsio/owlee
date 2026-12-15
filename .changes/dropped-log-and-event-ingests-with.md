---
type: fixed
---
Dropped log and event ingests with `storage_failed` on SQLite while hourly retention ran on a large database ([#92](https://github.com/coollabsio/owlee/issues/92))

- Retention deletes, the free page vacuum and the statistics refresh take turns with ingest writes, in small steps
