-- One SQL file for SQLite and Postgres.
-- The telemetry source that stores the logs a PostHog SDK sends with the
-- site's public id. NULL turns the logs route off for the site.
ALTER TABLE insight_sites ADD COLUMN posthog_log_source_id TEXT REFERENCES telemetry_sources (id) ON DELETE SET NULL;
