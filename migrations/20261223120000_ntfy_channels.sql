-- One SQL file for SQLite and Postgres.
-- Notification channels may send to ntfy. SQLite cannot change a CHECK
-- constraint in place, so the table is rebuilt. Dropping it cascades to the
-- tables that reference it, so their rows are kept aside and put back.

-- only: postgres
ALTER TABLE notifications DROP CONSTRAINT notifications_provider_check;

-- only: postgres
ALTER TABLE notifications ADD CONSTRAINT notifications_provider_check
    CHECK (provider IN ('email', 'webhook', 'slack', 'discord', 'telegram', 'ntfy'));

-- only: sqlite
CREATE TABLE notifications_next (
    id TEXT PRIMARY KEY,
    workspace_id TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    provider TEXT NOT NULL CHECK (provider IN ('email', 'webhook', 'slack', 'discord', 'telegram', 'ntfy')),
    config_json TEXT NOT NULL,
    enabled BIGINT NOT NULL DEFAULT 1,
    created_at BIGINT NOT NULL,
    updated_at BIGINT NOT NULL,
    error_issues BIGINT NOT NULL DEFAULT 1
);

-- only: sqlite
INSERT INTO notifications_next
    (id, workspace_id, name, provider, config_json, enabled, created_at, updated_at, error_issues)
SELECT id, workspace_id, name, provider, config_json, enabled, created_at, updated_at, error_issues
FROM notifications;

-- only: sqlite
CREATE TABLE notification_monitors_kept AS SELECT * FROM notification_monitors;

-- only: sqlite
CREATE TABLE notification_deliveries_kept AS SELECT * FROM notification_deliveries;

-- only: sqlite
DROP TABLE notifications;

-- only: sqlite
ALTER TABLE notifications_next RENAME TO notifications;

-- only: sqlite
INSERT INTO notification_monitors SELECT * FROM notification_monitors_kept;

-- only: sqlite
INSERT INTO notification_deliveries SELECT * FROM notification_deliveries_kept;

-- only: sqlite
DROP TABLE notification_monitors_kept;

-- only: sqlite
DROP TABLE notification_deliveries_kept;
