# Heartbeat monitors design

Status: implemented in PR [#103](https://github.com/coollabsio/owlee/pull/103), 2026-12-24.
Issues [#86](https://github.com/coollabsio/owlee/issues/86) and [#98](https://github.com/coollabsio/owlee/issues/98).
§11 lists what changed in the first version of the PR.

## 1. Goal

Each monitor today probes a target. A cron job, a backup or a queue worker has no target: it must tell Owlee that it
ran. A heartbeat monitor waits for that message. When it does not arrive in time, or it reports a failure, the monitor
goes down and opens an incident. The next good message resolves the incident.

Two rules lead the design: a job that ran must not cause an alert, and a job that did not run must always cause one.

## 2. Scope

### In scope

- A monitor type `heartbeat` with an interval or a crontab, a time zone and a grace period.
- An HTTP ping with a secret URL.
- Cron check-ins from the Sentry SDKs.
- Incidents, notifications, maintenance windows, status page components and uptime, with the code that other monitors
  use.

### Not in scope

- A start ping over HTTP, the output of a job, and charts of run times.
- Overlapping runs. A monitor follows one run at a time (D11).
- Heartbeats for agents. Agents have their own liveness check (`reconcileAgents`).
- The Sentry fields `failure_issue_threshold`, `recovery_threshold` and `owner`.

## 3. Settings

| Field | Default | Limits |
|---|---|---|
| `interval_seconds` | 86,400 | 15 seconds to 31 days. Used when `crontab` is empty |
| `crontab` | empty | 5 fields (§5) |
| `timezone` | `UTC` | IANA name. Used with `crontab` only |
| `grace_seconds` | 300 | 0 to 24 hours |
| `max_runtime_seconds` | 1,800 | 60 seconds to 7 days. Used only after an `in_progress` check-in |
| `failure_threshold` | 1 | 1 to 20 |
| `slug`, `environment` | from the name, `production` | Unique together in a project. Sentry check-ins find the monitor by them |

`url`, `method`, `headers`, `body`, `assertions`, `timeout_ms`, `expected_status` and `degraded_after_ms` do not apply.
A monitor cannot change to or from `heartbeat`. `Run check` and the unsaved test answer `409`.

## 4. Ping

`GET`, `HEAD` or `POST` on `/api/heartbeat/{token}`. Without a `status` query, a JSON body can carry `status`.
Another body, such as the log of the job, is ignored.

| `status` query | Meaning |
|---|---|
| missing, `ok`, `success`, `up`, `0` | The run succeeded |
| `fail`, `error`, `down`, `1` to `255` | The run failed |

An exit code as the status lets one line report both results:

```bash
0 3 * * * /usr/local/bin/backup.sh; curl -fsS -m 10 --retry 5 "https://owlee.example.com/api/heartbeat/<token>?status=$?"
```

| Answer | When |
|---|---|
| `204` | Recorded, or ignored because the monitor is paused |
| `400` | Another `status` |
| `404` | Unknown token |
| `429` | Over a limit |

- Limits: 10 pings per minute per monitor, and 600 per minute per client address. The address limit runs before the
  token lookup.
- The token is 32 random bytes. The database has its SHA-256 for the lookup, and the token sealed with
  `OWLEE_APP_KEY`, so that an editor can copy the URL again (D5).
- `POST /api/monitors/{id}/heartbeat-token` makes a new token, and the old URL stops at once. It needs an editor, or
  `status:write`.
- `ping_url` is in the answers to create and rotate, and in reads by a signed-in editor. It is never in a read with an
  API token.

## 5. Deadline

`next_check_at` is the deadline: the time at which the monitor counts a miss.

| Event | New deadline |
|---|---|
| Created, never pinged | None. The state is `pending`, and nothing alerts (D3) |
| Good or failed ping at `t`, interval | `t + interval + grace` |
| Good or failed ping at `t`, crontab | next occurrence after `t + 30 s`, plus grace. The 30 seconds allow for a clock that is a little early |
| `in_progress` at `t` | `t + max runtime`. It replaces the deadline, also when that is later |
| Miss | the next expected run after the missed one, plus grace. Occurrences in the past are skipped |
| Resumed | as for a ping now |
| Schedule edited | as for a ping now. While a run is in progress, its deadline stays |
| Another edit | No change |

One missed run is therefore one failure, and the uptime of a heartbeat is the share of its runs that were good.

Crontab rules:

- Lists, ranges, steps, `5/15` (from 5 to the end), month and weekday names, and `@hourly`, `@daily`, `@weekly`,
  `@monthly` and `@yearly`.
- When day of month and day of week are both restricted, a day that matches either one counts, as in cron.
- The search goes by day, then hour, then minute, over 40 years, so 29 February on a given weekday is found. An
  expression with no occurrence is a field error on save.
- A local time that does not exist on a clock change is skipped. One that occurs twice counts once.
- The binary embeds the time zone data (`time/tzdata`), so that names work in each image.

## 6. Engine

Success, failure and miss go through `record`, as the results of other monitors do. The scheduler finds a due heartbeat
with the `monitors_due` query, and does not probe.

**One transaction.** A ping and a miss can come at the same time, also in two processes on Postgres. Both therefore
start a write transaction (`BeginImmediate`), lock the monitor row (`FOR UPDATE` on Postgres), read it again, and only
then decide:

- A miss stops when `next_check_at` is now in the future: a ping was first.
- A ping always applies. It waits for the lock, and never answers `Busy`.

The in-memory `Inflight` guard and `claimMonitor` are not used for heartbeats.

**After a restart.** No ping can arrive while Owlee is down. When a deadline passed before this process started, the
process moves it to its start time plus the grace period, at least 60 seconds. `curl --retry` then delivers the ping
after a short restart. After a long stop, a run that finished in that time counts as missed, because Owlee cannot know
about it.

**Maintenance.** A miss or a failure in a maintenance window is recorded as `maintenance`. A good ping is recorded as a
success, so that a monitor that was down recovers at once and not one day later.

**Texts.** The incident title is `<name> is down`. The reason is one of:

- `No ping arrived by <time>.`
- `The job reported a failure.` With an exit code: `The job failed with exit code 2.`
- `The run did not finish within <max runtime>.`

Webhooks keep their format, with an empty `monitor.url`.

## 7. Sentry check-ins

An envelope can hold one `check_in` item ([Sentry's specification](https://develop.sentry.dev/sdk/telemetry/check-ins/)).

- An error app has a setting `Accept cron check-ins`, off by default (D8). When it is off, the item is dropped and the
  answer stays `200`.
- The monitor is the one with the same `monitor_slug` and `environment` in the project of the app. A missing
  environment is `production`. The slug is normalized as a name is: `Nightly_Sync` finds `nightly-sync`.
- `in_progress` starts a run, `ok` is a good ping, and `error` is a failed ping. Another status is ignored. `duration`
  is the latency of the result.
- `monitor_config` creates an unknown monitor and updates the schedule of a known one: `schedule`, `timezone`,
  `checkin_margin` (grace, minutes) and `max_runtime` (minutes). It never changes the name, the description, the
  channels or the paused state.
- `checkin_margin` is cut to 24 hours and `max_runtime` to 7 days. An invalid config is ignored as a whole, and the check-in still counts for a
  known monitor. A crontab clears the interval, and an interval clears the crontab.
- Check-ins create at most 100 heartbeat monitors per project. Items over 100 KiB are dropped. The per-monitor limit
  of §4 applies.
- A paused monitor ignores check-ins.
- When a valid check-in cannot be saved, the answer is `500`, so that the client can send it again. An invalid one is
  dropped, and the answer stays `200`.
- An envelope with a check-in counts against the error rate limits, also when it has replay items.

## 8. Storage

One migration adds to `monitors`: `heartbeat_slug`, `heartbeat_environment`, `heartbeat_token_hash`,
`heartbeat_token`, `grace_seconds`, `max_runtime_seconds`, `crontab`, `timezone`, `last_ping_at` and
`last_started_at`. The token hash is unique, and so is (`project_id`, `heartbeat_slug`, `heartbeat_environment`).
`error_apps` gets `accept_check_ins`.

- `next_check_at` cannot be null, so the due query skips a heartbeat with no `last_ping_at` and no `last_started_at`.
- The CHECK on `job_type` is removed, not extended (D9). SQLite must rebuild the table for this and must keep the rows
  of the tables that reference it: `check_results`, `monitor_daily_stats`, `page_components`, `maintenance_monitors`,
  `notification_monitors`, and the `monitor_id` of `incidents`.

## 9. Interface

Both interfaces (classic and new) get the same parts.

- The monitor dialog has the type `Heartbeat`, with `Interval` or `Crontab`.
- After it is created, the page shows the ping URL, a copy button, and a crontab line. The
  state reads `Waiting for the first ping`.
- The monitor page shows the last ping, the next deadline, and `Rotate URL`. It has no latency chart and no `Run check`.
- The page of an error app has `Accept cron check-ins`.
- Members and public status pages never see the ping URL.

## 10. Security

- The token is a write-only secret for one monitor. A leaked one can fake a result, but reads nothing. Proxy logs
  can hold it, so it can be rotated.
- An unknown token and the token of a deleted monitor give the same `404`.
- A DSN key is public in browser code. With check-ins accepted, a person who has it can fake results and create up to
  100 monitors in the project. This is why the setting is off by default and has a cap.
- Pings and check-ins never cause an outgoing request to an address from the caller.

## 11. Changes to PR #103

The cases below were checked on commit `541126d` of the PR, on SQLite. Those marked "read" come from its code only. All
are fixed.

| # | At `541126d` | Now | Section |
|---|---|---|---|
| C1 | A run with a maximum of 2 hours goes down at the normal deadline, although `in_progress` arrived | The start replaces the deadline | §5 |
| C2 | A daily crontab with one missed run records a failure each minute | One failure per missed run | §5 |
| C3 | A monitor that was never pinged goes down after its first interval | It stays `pending` | §5 |
| C4 | A ping that is 1 second early for its crontab expects a second ping in the same minute | 30 seconds of tolerance | §5 |
| C5 | `0 0 1 * 1` needs both days, `5/15` runs once per hour, `MON` and `@daily` are refused, 29 February is not found | The cron rules | §5 |
| C6 | A ping during another write of the same monitor is refused, and a check-in is lost. A miss can overwrite a ping that was first (read) | One transaction with a row lock | §6 |
| C7 | All deadlines that passed during a stop alert at the first tick (read) | Grace after the start | §6 |
| C8 | An SDK can store an invalid crontab or time zone in a known monitor | Validate, or ignore the config | §7 |
| C9 | Each holder of a DSN key can create monitors, with no cap (read) | Setting per app, cap of 100 | §7 |
| C10 | The environment of a check-in is ignored, so a good run in staging hides a missed one in production (read) | Environment is part of the key | §7 |
| C11 | A token with `status:read` sees `ping_url` | Create and rotate only | §4 |
| C12 | A ping to a paused monitor is `409`, so `curl -f` fails | `204` | §4 |
| C13 | After a failed ping, the next deadline has no grace period (read) | Same deadline as a good ping | §5 |
| C14 | The ping URL cannot be rotated (read) | Rotate route | §4 |

## 12. Tests

- Crontab, as a table: each rule of §5, clock changes, 29 February, an expression with no occurrence, an early ping.
- Flow, on SQLite and Postgres: never pinged, good, late, recovered, failed with an exit code, paused, resumed, edited,
  one failure per missed run, maintenance, restart after a passed deadline.
- A ping and a miss at the same time, many times: the monitor ends `up`, and no ping is refused.
- Check-ins: a long run, a run that never ends, the setting off, two environments, an invalid config, the cap.
- Access: `ping_url` is absent for members, API token reads and public pages. The old URL is `404` after a rotation.
- Migration, by hand with a seeded database of `main`: checks, daily numbers, components, maintenance links, channel links and incidents survive on SQLite.
- By hand, not done yet: both interfaces in a browser, `curl` from crontab, and one check-in each from the Python and
  JavaScript Sentry SDKs.

## Decisions

| # | Decision | Date |
|---|---|---|
| D1 | A heartbeat is a monitor type, not a new product. Incidents, notifications, maintenance, status pages and uptime then work with no second code path. | 2026-12-23 |
| D2 | Support crontab and interval from the start. Sentry SDKs send both, and an interval cannot express "weekdays at 03:00". | 2026-12-23 |
| D3 | The timer starts at the first ping. A user often creates the monitor before the job is changed, and an alert in that time is false. | 2026-12-23 |
| D4 | The failure threshold is 1 by default, not 3. A daily job with a threshold of 3 would alert after three days. | 2026-12-23 |
| D5 | Seal the ping token so that editors can copy the URL again, unlike agent tokens, which are shown once. The URL goes into crontabs on many hosts, and it can only report a result. | 2026-12-23 |
| D6 | The status is a query value that also takes an exit code. One `curl` line then reports success and failure, with no logic in the shell. | 2026-12-23 |
| D7 | Decide in a transaction that locks the row, not with the in-memory guard. A lost ping on a daily job is a false alert for a day, and Postgres can have two processes. | 2026-12-23 |
| D8 | Check-ins need a setting on the error app, off by default. The DSN key is public in browser code, and check-ins can create monitors and close incidents. | 2026-12-23 |
| D9 | Remove the CHECK on `job_type`. The Go code already refuses unknown types, and the log, trace and metric monitors of the [observability design](../../specs/2026-11-19-observability-design.md) (D17 there) then need no second rebuild of the table on SQLite. | 2026-12-23 |
| D10 | The key of a check-in is slug and environment. One monitor for all environments would let staging hide a failure in production. | 2026-12-23 |
| D11 | Follow one run at a time and ignore `check_in_id`. A table of runs is needed only for jobs that overlap. A new start replaces the old one. | 2026-12-23 |
| D12 | Do not use the connectivity check of HTTP monitors (`OWLEE_CONNECTIVITY_TARGETS`) for a miss. On a host with no internet by design, it would silently stop all heartbeat alerts. | 2026-12-23 |
