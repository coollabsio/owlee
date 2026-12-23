-- One SQL file for SQLite and Postgres.
-- A maintenance window may repeat: it runs again each repeat_ms after its
-- first start. 0 is a window that runs once.

ALTER TABLE maintenances ADD COLUMN repeat_ms BIGINT NOT NULL DEFAULT 0;
