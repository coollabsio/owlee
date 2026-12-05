-- One SQL file for SQLite and Postgres.
-- Feature flags of a site, for PostHog SDKs. rules is the JSON of the
-- conditions, variants and payloads, read and written whole.
CREATE TABLE insight_flags (
    id TEXT PRIMARY KEY,
    site_id TEXT NOT NULL REFERENCES insight_sites (id) ON DELETE CASCADE,
    key TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    active BIGINT NOT NULL DEFAULT 1,
    rules TEXT NOT NULL,
    version BIGINT NOT NULL DEFAULT 1,
    created_at BIGINT NOT NULL,
    updated_at BIGINT NOT NULL,
    UNIQUE (site_id, key)
);

-- $feature_flag_called events, counted per flag, value and UTC day.
CREATE TABLE insight_flag_calls (
    flag_id TEXT NOT NULL REFERENCES insight_flags (id) ON DELETE CASCADE,
    value TEXT NOT NULL,
    day BIGINT NOT NULL,
    calls BIGINT NOT NULL,
    last_at BIGINT NOT NULL,
    PRIMARY KEY (flag_id, value, day)
);

CREATE INDEX insight_flag_calls_day ON insight_flag_calls (day);

-- The uuid of each counted $feature_flag_called event, so a batch an SDK
-- sends again counts once. Pruned with the counters.
CREATE TABLE insight_flag_call_events (
    flag_id TEXT NOT NULL REFERENCES insight_flags (id) ON DELETE CASCADE,
    uuid TEXT NOT NULL,
    day BIGINT NOT NULL,
    PRIMARY KEY (flag_id, uuid)
);

CREATE INDEX insight_flag_call_events_day ON insight_flag_call_events (day);
