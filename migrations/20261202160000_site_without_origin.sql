-- One SQL file for SQLite and Postgres.
-- A site can accept events from native apps and servers, which send no Origin.
ALTER TABLE insight_sites ADD COLUMN accept_without_origin BIGINT NOT NULL DEFAULT 0;
