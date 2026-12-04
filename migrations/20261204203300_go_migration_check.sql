-- One SQL file for SQLite and Postgres.
-- The first migration that the Go server applies to a database that the Rust
-- server made. It changes no data. A row for version 20261204203300 in
-- schema_migrations, with the Go app_version, shows that the Go server reads
-- the migrations that Rust recorded and adds new ones after them.
SELECT 1;
