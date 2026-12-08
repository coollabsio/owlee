# Analytics breakdown rollups design

Status: built, 2026-12-08. Follows the load measurement of commit `85e7f6f`.

## 1. Goal

The breakdown cards of a site (`Pages`, `Referrers`, `Locations`, `Technology`) and the `Referrers` card of a short
link read raw `insight_events` rows on each request. The cost of a request grows with the number of pageviews in the
range. This design moves the breakdowns of the six dimensions that the UI shows to the daily rollup table that
already exists. Then the cost of a request depends on days × distinct values, not on traffic.

The overview already reads rollups (`insight_daily`). After this change, the overview and the breakdown cards count
the same days in the same way.

## 2. Measurements

From the load test (`conformance/load`, scale 1, SQLite, 16 workers, 60,000 pageviews of one site):

- `insights.breakdown` uses 40% of the read-phase CPU after the fixes of `85e7f6f` (1,043 s in total). The load test
  asks for all 20 dimensions over 365 days. The UI asks for 4 dimensions over 90 days at most. Thus 40% is more than
  real traffic gives, but each request has the same cost.
- p50 under load: `breakdown/entry` 535 ms, `breakdown/screen` about 256 ms.
- The C `sqlite3` CLI takes 40–80 ms for one breakdown over the 60,000 rows, with the correct index
  (`insight_events_site_time`). The time is the read of each row in the range. An index cannot remove that read.
- The cost is linear in pageviews. A site with 1,000,000 pageviews in 90 days reads about 17 times more rows for each
  card. (Inferred from the linear plan, not measured.)

## 3. Scope

### In scope

- `GET /api/sites/{id}/breakdown/{path|referrer|country|browser|os|device}`.
- `GET /api/links/{id}/breakdown/{referrer|country|browser|os|device}`.
- A `visitors` count in the daily dimension rollups, written at ingest.
- An index on `insight_events (session_id, timestamp)`.
- A backfill of `visitors` for the days that still have raw events.
- The read mix of the load test.

### Not in scope

- The other dimensions: region, city, screen, language, title, hostname, query, the five `utm_*`, entry and exit. The
  UI does not show them. They stay on raw rows (D6).
- Realtime, vitals, events, visitors list and properties. These read small windows or have a `LIMIT`.
- Timezones. Rollups stay on UTC days, as the overview is.
- Postgres tuning. The same SQL runs on both engines.

## 4. Current state

| Item | Now |
|---|---|
| `insight_dimension_daily` | PK `(site_id, day, dimension, value)`, column `count`. Index `(site_id, dimension, day)`. |
| `insight_link_dimension_daily` | The same, keyed by `link_id`. |
| Writer | `countValue` in `internal/insights/record.go`, in the ingest transaction, for each pageview (site) and each click (link). `day` is the UTC midnight of the event time, as a unix second. |
| Cap | 1,000 values per owner, dimension and day. Each further value goes to `(other)`. |
| Readers | Only the public status of a site (`public.go`). |
| Retention | Never pruned (`internal/ops/retention.go`). Raw events keep `OWLEE_ANALYTICS_RETENTION_DAYS` (default 90). |
| Breakdown read | `GROUP BY` over raw rows. Returns `label`, `count` (pageviews) and `visitors` (`COUNT(DISTINCT session_id)` over the range). The range is exact to the second. |
| `session_id` | A hash of the monthly salt, the site or link id, the IP and the user agent. It is unique to one site or link. |

## 5. Design

### 5.1 Data

A migration adds `visitors BIGINT NOT NULL DEFAULT 0` to `insight_dimension_daily` and
`insight_link_dimension_daily`. `visitors` is the number of distinct `session_id` values that had a pageview (site)
or a click (link) with that value on that day.

A second statement adds `CREATE INDEX insight_events_session ON insight_events (session_id, timestamp)`. The writer
needs it (§5.2). The visitor detail page also needs it. Now it reads the rows of the site to find one session.

### 5.2 Write

`record` already knows the event, the owner, `today` and `session_id`. For a pageview or a click with a session,
before the rollup writes, one query reads the values that the session already had that day:

```sql
SELECT pathname, referrer_domain, country, browser, os, device FROM insight_events
WHERE session_id = $1 AND timestamp >= $2 AND timestamp < $3 AND event_type = $4 AND id <> $5
```

`$2` is `today`, `$3` is `today + 86400`, and `$4` is `pageview` or `click`. The session has few rows in one day, so
the read is small. In Go, a value is new for the visitor when no earlier row has it. `countValue` gets a
`newVisitor` flag and adds `visitors = visitors + 1` in the same `UPDATE` or `INSERT` as `count`. It does not run an
extra statement for each dimension.

- Duplicates (`ON CONFLICT (site_id, uuid) DO NOTHING`) stop before the rollups, as now.
- A late PostHog event uses the day of its own timestamp. The query uses the same day, so the order of arrival does
  not change the result.
- A value that goes to `(other)` adds its visitor flag to `(other)`.
- The new value must be in the same column that `countValue` gets. Today, `referrer` is `referrer_domain`.

### 5.3 Read

For the in-scope dimensions, `breakdown` reads the rollup:

```sql
SELECT value, SUM(count), SUM(visitors) FROM insight_dimension_daily
WHERE site_id = $1 AND dimension = $2 AND day >= $3 AND day <= $4
GROUP BY value ORDER BY SUM(count) DESC, value LIMIT 50
```

The existing index `(site_id, dimension, day)` serves it. The read is at most days × 1,001 rows. The other
dimensions keep the raw query of today.

### 5.4 Range

The read covers whole UTC days: `firstDay(from)` to `lastDay(to)`, as the overview does. The `24h` preset then shows
yesterday and today, as the overview shows (D3).

### 5.5 Visitors over a range

`visitors` of a row is the sum of the daily unique visitors of that value. A visitor who comes back on three days
counts three times. The overview counts visitors in the same way (D2).

### 5.6 Backfill

The migration fills `visitors` for each rollup row whose day still has raw events:

```sql
UPDATE insight_dimension_daily SET visitors = (
  SELECT COUNT(DISTINCT e.session_id) FROM insight_events e
  WHERE e.site_id = insight_dimension_daily.site_id AND e.event_type = 'pageview'
    AND e.timestamp >= insight_dimension_daily.day AND e.timestamp < insight_dimension_daily.day + 86400
    AND CASE insight_dimension_daily.dimension
          WHEN 'path' THEN e.pathname WHEN 'referrer' THEN e.referrer_domain WHEN 'country' THEN e.country
          WHEN 'browser' THEN e.browser WHEN 'os' THEN e.os WHEN 'device' THEN e.device END
        = insight_dimension_daily.value)
WHERE value <> '(other)'
```

The link table gets the same statement with `link_id` and `click`. Days older than the raw retention, and `(other)`
rows, keep `visitors = 0` (D5).

### 5.7 Deletion and retention

- `DELETE /api/sites/{id}/analytics` already deletes `insight_dimension_daily`. No change.
- A site or a link that is deleted cascades, as now.
- The rollups stay unpruned. A breakdown can then show days that have no raw events any more. The overview already
  does this.

## 6. API changes

| Field | Before | After |
|---|---|---|
| `rows[].count` of the six site dimensions and five link dimensions | Pageviews or clicks in the exact range | Pageviews or clicks in the whole UTC days of the range |
| `rows[].visitors` | Distinct visitors in the range | Sum of daily unique visitors |
| Values | Any value | At most 1,000 a day for each dimension. More go to `(other)`, which can be a row. |

The OpenAPI descriptions of the two routes must say this. The change goes in one `changed` change file.

## 7. Verification

1. Equivalence test in `internal/insights`. Ingest random pageviews and clicks over several days with repeated
   visitors. Then compare the rollup breakdown with a raw query over the same whole days: equal `count`, and
   `visitors` equal to the sum over days of `COUNT(DISTINCT session_id)`. Run it on SQLite and on Postgres.
2. Order test. Ingest the same events in two orders, with a late PostHog event. Both orders must give the same
   rollup rows.
3. Migration test. Load raw events, run the backfill, and compare with the raw query.
4. Load test. Change the read mix to the UI mix: 4 site cards and the link referrer card over 7, 30 and 90 days.
   Keep one raw dimension (`screen`). Compare with `85e7f6f` on CPU per phase, breakdown p50/p99, and the analytics
   ingest phase. A higher ingest cost is expected because of the extra read and index. The result must show it.
5. Conformance: the insights suite must pass. The tests that expect exact-second ranges for these routes change to
   whole days.

## 8. Risks

- Ingest gets one more indexed read and one more index for each pageview or click. The analytics phase of the load
  test measures it (§7.4). If ingest CPU grows by more than 15%, compare D4 with a session-day table.
- A site with more than 1,000 paths a day loses the long tail to `(other)`. The public page already has this limit.
- Old days before the backfill show `visitors = 0` (D5).

## 9. Results

Measured on 2026-12-08. The old binary is `85e7f6f`. Both binaries ran the same load test with the UI read mix (D7),
one run each, on SQLite.

| Measure | Before | After |
|---|---|---|
| Read phase, server CPU | 1,053 s | 609 s |
| Read phase, wall time | 219 s | 126 s |
| Breakdown p50, the six card dimensions, 7–90 days | 242–567 ms | 4–19 ms |
| Breakdown p99, the same | 652–1,544 ms | 47–104 ms |
| `breakdown/screen` 90d p50 (raw rows, not changed) | 344 ms | 195 ms |
| Ingest of one pageview, serial, in-process, 3 runs each | 277–309 µs (mean 298) | 325–358 µs (mean 338) |

- The ingest cost grows by about 13%, under the 15% limit of §8. The whole-run analytics phase showed +64% CPU, but
  code that this change does not touch also used twice the CPU in that run, because other VMs shared the machine.
  The serial in-process measurement removes that noise.
- All analytics events of the load test fall on one day. A site with traffic on many days reads up to
  days × values rows, which is still independent of the number of pageviews.

## Decisions

| # | Decision | Date |
|---|---|---|
| D1 | Use the existing `insight_dimension_daily` and `insight_link_dimension_daily` and add a `visitors` column. Do not add a new family of tables. The writer, the cap and the deletion paths already exist. | 2026-12-08 |
| D2 | `visitors` in a breakdown is the sum of daily unique visitors, as in the overview. An exact distinct count over a range needs a set of sessions for each value, which is larger than the raw rows, or a HyperLogLog sketch, which needs merge code for two SQL engines. The UI shows `visitors` only in the tooltip of a row. | 2026-12-08 |
| D3 | Breakdowns cover whole UTC days, as the overview does. The overview and the cards then show the same days. Exact edges from raw rows would add back a raw read for each request. | 2026-12-08 |
| D4 | The writer finds the new visitors of a value with one read of the session's rows of that day, through a new index on `insight_events (session_id, timestamp)`. A `session_id` is unique to one site or link, so one index serves sites and links. The same index makes the visitor detail page fast. | 2026-12-08 |
| D5 | The migration backfills `visitors` from the raw events that still exist. Older days and `(other)` rows keep 0. Only owlee.coollabs.io has data, so no other upgrade path is needed. | 2026-12-08 |
| D6 | Only the six dimensions of the UI use rollups. The other fourteen dimensions, entry and exit stay on raw rows. A rollup for each of them would add up to 16 upserts for each pageview, for routes that only the API and MCP call. | 2026-12-08 |
| D7 | The load test reads the UI mix (4 cards, 7 to 90 days) and keeps one raw dimension. The old mix of 20 dimensions over 365 days overstated the share of breakdowns. | 2026-12-08 |
