-- One SQL file for SQLite and Postgres.
-- Heartbeat monitors wait for a ping or a Sentry cron check-in. A late ping,
-- a failure ping, or a run that stays in progress past max_runtime opens an
-- incident through the same path as the other monitors.
-- The CHECK on job_type goes away: the server refuses unknown types, and the
-- next type then needs no rebuild of the table on SQLite.

-- Check-ins can create monitors and the DSN key is public, so each app opts in.
ALTER TABLE error_apps ADD COLUMN accept_check_ins BIGINT NOT NULL DEFAULT 0;

ALTER TABLE monitors ADD COLUMN heartbeat_slug TEXT;
ALTER TABLE monitors ADD COLUMN heartbeat_environment TEXT;
ALTER TABLE monitors ADD COLUMN heartbeat_token_hash TEXT;
ALTER TABLE monitors ADD COLUMN heartbeat_token TEXT;
ALTER TABLE monitors ADD COLUMN grace_seconds BIGINT NOT NULL DEFAULT 0;
ALTER TABLE monitors ADD COLUMN max_runtime_seconds BIGINT NOT NULL DEFAULT 0;
ALTER TABLE monitors ADD COLUMN crontab TEXT NOT NULL DEFAULT '';
ALTER TABLE monitors ADD COLUMN timezone TEXT NOT NULL DEFAULT '';
ALTER TABLE monitors ADD COLUMN last_ping_at BIGINT;
ALTER TABLE monitors ADD COLUMN last_started_at BIGINT;

CREATE UNIQUE INDEX monitors_heartbeat_token ON monitors (heartbeat_token_hash);
CREATE UNIQUE INDEX monitors_heartbeat_slug ON monitors (project_id, heartbeat_slug, heartbeat_environment);

-- only: postgres
ALTER TABLE monitors DROP CONSTRAINT monitors_job_type_check;

-- only: sqlite
CREATE TABLE check_results_kept AS SELECT * FROM check_results;

-- only: sqlite
CREATE TABLE monitor_daily_stats_kept AS SELECT * FROM monitor_daily_stats;

-- only: sqlite
CREATE TABLE page_components_kept AS SELECT * FROM page_components;

-- only: sqlite
CREATE TABLE maintenance_monitors_kept AS SELECT * FROM maintenance_monitors;

-- only: sqlite
CREATE TABLE notification_monitors_kept AS SELECT * FROM notification_monitors;

-- only: sqlite
CREATE TABLE incidents_monitor_kept AS SELECT id, monitor_id FROM incidents;

-- only: sqlite
CREATE TABLE monitors_next (
    id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    job_type TEXT NOT NULL,
    url TEXT NOT NULL,
    method TEXT NOT NULL DEFAULT 'GET',
    headers_json TEXT NOT NULL DEFAULT '[]',
    body TEXT NOT NULL DEFAULT '',
    timeout_ms BIGINT NOT NULL,
    interval_seconds BIGINT NOT NULL,
    degraded_after_ms BIGINT,
    expected_status BIGINT,
    assertions_json TEXT NOT NULL DEFAULT '[]',
    follow_redirects BIGINT NOT NULL DEFAULT 1,
    failure_threshold BIGINT NOT NULL DEFAULT 3,
    active BIGINT NOT NULL DEFAULT 1,
    state TEXT NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'up', 'degraded', 'down')),
    consecutive_failures BIGINT NOT NULL DEFAULT 0,
    last_checked_at BIGINT,
    next_check_at BIGINT NOT NULL,
    created_at BIGINT NOT NULL,
    updated_at BIGINT NOT NULL,
    agent_id TEXT REFERENCES agents (id),
    check_type TEXT,
    state_changed_at BIGINT NOT NULL DEFAULT 0,
    agent_lost_at BIGINT,
    heartbeat_slug TEXT,
    heartbeat_environment TEXT,
    heartbeat_token_hash TEXT,
    heartbeat_token TEXT,
    grace_seconds BIGINT NOT NULL DEFAULT 0,
    max_runtime_seconds BIGINT NOT NULL DEFAULT 0,
    crontab TEXT NOT NULL DEFAULT '',
    timezone TEXT NOT NULL DEFAULT '',
    last_ping_at BIGINT,
    last_started_at BIGINT
);

-- only: sqlite
INSERT INTO monitors_next (
    id, project_id, name, description, job_type, url, method, headers_json, body,
    timeout_ms, interval_seconds, degraded_after_ms, expected_status, assertions_json,
    follow_redirects, failure_threshold, active, state, consecutive_failures, last_checked_at,
    next_check_at, created_at, updated_at, agent_id, check_type, state_changed_at, agent_lost_at,
    heartbeat_slug, heartbeat_environment, heartbeat_token_hash, heartbeat_token, grace_seconds, max_runtime_seconds,
    crontab, timezone, last_ping_at, last_started_at
)
SELECT
    id, project_id, name, description, job_type, url, method, headers_json, body,
    timeout_ms, interval_seconds, degraded_after_ms, expected_status, assertions_json,
    follow_redirects, failure_threshold, active, state, consecutive_failures, last_checked_at,
    next_check_at, created_at, updated_at, agent_id, check_type, state_changed_at, agent_lost_at,
    heartbeat_slug, heartbeat_environment, heartbeat_token_hash, heartbeat_token, grace_seconds, max_runtime_seconds,
    crontab, timezone, last_ping_at, last_started_at
FROM monitors;

-- only: sqlite
DROP TABLE monitors;

-- only: sqlite
ALTER TABLE monitors_next RENAME TO monitors;

-- only: sqlite
CREATE INDEX monitors_due ON monitors (active, next_check_at);

-- only: sqlite
CREATE INDEX monitors_project ON monitors (project_id);

-- only: sqlite
CREATE UNIQUE INDEX monitors_agent_name ON monitors (agent_id, name);

-- only: sqlite
CREATE UNIQUE INDEX monitors_heartbeat_token ON monitors (heartbeat_token_hash);

-- only: sqlite
CREATE UNIQUE INDEX monitors_heartbeat_slug ON monitors (project_id, heartbeat_slug, heartbeat_environment);

-- only: sqlite
INSERT INTO check_results SELECT * FROM check_results_kept;

-- only: sqlite
INSERT INTO monitor_daily_stats SELECT * FROM monitor_daily_stats_kept;

-- only: sqlite
INSERT INTO page_components SELECT * FROM page_components_kept;

-- only: sqlite
INSERT INTO maintenance_monitors SELECT * FROM maintenance_monitors_kept;

-- only: sqlite
INSERT INTO notification_monitors SELECT * FROM notification_monitors_kept;

-- only: sqlite
UPDATE incidents SET monitor_id = (
    SELECT monitor_id FROM incidents_monitor_kept WHERE incidents_monitor_kept.id = incidents.id
);

-- only: sqlite
DROP TABLE check_results_kept;

-- only: sqlite
DROP TABLE monitor_daily_stats_kept;

-- only: sqlite
DROP TABLE page_components_kept;

-- only: sqlite
DROP TABLE maintenance_monitors_kept;

-- only: sqlite
DROP TABLE notification_monitors_kept;

-- only: sqlite
DROP TABLE incidents_monitor_kept;
