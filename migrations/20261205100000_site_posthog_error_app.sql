-- One SQL file for SQLite and Postgres.
-- The error app that takes the `$exception` events of the site's PostHog SDKs.
-- NULL keeps them dropped. Deleting the app clears the link.
ALTER TABLE insight_sites ADD COLUMN posthog_error_app_id TEXT REFERENCES error_apps (id) ON DELETE SET NULL;
