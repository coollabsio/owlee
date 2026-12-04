---
type: maintenance
---
Switched the container image and the release binaries to the Go server

- The Go server uses the same database, migrations, settings and API as the Rust server, so an upgrade or a rollback runs on the same volume
- The Rust server is removed from the repository, and the Go server is the only implementation
