-- One SQL file for SQLite and Postgres.
-- The lease of the S3 mover. One pass or sweep at a time, on any server, moves or
-- deletes objects; it renews the lease while it runs and stops when it loses it.
CREATE TABLE mover_lock (
    id BIGINT PRIMARY KEY CHECK (id = 1),
    owner TEXT NOT NULL,
    expires_at BIGINT NOT NULL
);
