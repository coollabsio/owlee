-- One SQL file for SQLite and Postgres.
-- The uuid that a PostHog SDK gives each event and sends again when it resends
-- a batch. The intake skips an event whose uuid the site already has.
ALTER TABLE insight_events ADD COLUMN uuid TEXT;
CREATE UNIQUE INDEX insight_events_site_uuid ON insight_events (site_id, uuid) WHERE uuid IS NOT NULL;
