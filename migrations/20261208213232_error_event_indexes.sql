-- One SQL file for SQLite and Postgres.
-- The issue list counts the events and the users of each issue, and filters by
-- environment, from this index alone. The event row holds the payload, so a
-- read of the row costs far more than a read of the index.
CREATE INDEX events_issue_stats ON events (issue_id, timestamp, user_key, environment);
DROP INDEX events_issue_timestamp;

-- The environment filter lists the environments of an app.
CREATE INDEX events_app_environment ON events (app_id, environment);
DROP INDEX events_app;
