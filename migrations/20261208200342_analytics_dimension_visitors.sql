-- One SQL file for SQLite and Postgres.
-- The breakdown cards of a site and of a short link read the daily value
-- tables. visitors is the number of visitors that had the value that day.
ALTER TABLE insight_dimension_daily ADD COLUMN visitors BIGINT NOT NULL DEFAULT 0;
ALTER TABLE insight_link_dimension_daily ADD COLUMN visitors BIGINT NOT NULL DEFAULT 0;

-- Ingest reads the events of one visitor on one day, and so does the visitor page.
CREATE INDEX insight_events_session ON insight_events (session_id, timestamp);

-- Days that still have raw events get their visitors from them. Older days,
-- and the `(other)` rows, keep 0.
UPDATE insight_dimension_daily SET visitors = (
    SELECT COUNT(DISTINCT e.session_id) FROM insight_events e
    WHERE e.site_id = insight_dimension_daily.site_id AND e.event_type = 'pageview'
      AND e.timestamp >= insight_dimension_daily.day AND e.timestamp < insight_dimension_daily.day + 86400
      AND CASE insight_dimension_daily.dimension
            WHEN 'path' THEN e.pathname WHEN 'referrer' THEN e.referrer_domain WHEN 'country' THEN e.country
            WHEN 'browser' THEN e.browser WHEN 'os' THEN e.os WHEN 'device' THEN e.device END
          = insight_dimension_daily.value)
WHERE value <> '(other)';

UPDATE insight_link_dimension_daily SET visitors = (
    SELECT COUNT(DISTINCT e.session_id) FROM insight_events e
    WHERE e.link_id = insight_link_dimension_daily.link_id AND e.event_type = 'click'
      AND e.timestamp >= insight_link_dimension_daily.day AND e.timestamp < insight_link_dimension_daily.day + 86400
      AND CASE insight_link_dimension_daily.dimension
            WHEN 'referrer' THEN e.referrer_domain WHEN 'country' THEN e.country
            WHEN 'browser' THEN e.browser WHEN 'os' THEN e.os WHEN 'device' THEN e.device END
          = insight_link_dimension_daily.value)
WHERE value <> '(other)';
