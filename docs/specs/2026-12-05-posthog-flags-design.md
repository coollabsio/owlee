# PostHog feature flags design

Status: built, 2026-12-05. Issue [#76](https://github.com/coollabsio/owlee/issues/76).

## 1. Goal

PostHog's SDKs have feature flags (`isFeatureEnabled`, `getFeatureFlag`, `getFeatureFlagPayload`, `onFeatureFlags`).
An app that sends its analytics, errors and logs to Owlee through them still needs a second service for rollouts and
kill switches, because `/api/posthog/flags` answers an empty set and the remote config says `hasFeatureFlags: false`.

This design adds flags to a site. `/api/posthog/flags` evaluates them as PostHog does, so a user gets the same answer
from Owlee and from PostHog, and server SDKs can poll the definitions and evaluate in process.

## 2. Scope

### In scope

- S1. Flags on a site: key, description, active, release conditions, optional variants, a JSON payload per value.
- S2. Management in the API, OpenAPI, MCP (a tool per operation, from OpenAPI) and the site's **Settings** tab.
- S3. `POST`/`GET /api/posthog/flags` (v1 and v2 answers), with the PostHog bucketing.
- S4. Cookieless requests: the sentinel `$posthog_cookieless` buckets on Owlee's visitor hash.
- S5. `hasFeatureFlags: true` in the remote config when the site has an active flag.
- S6. Usage: `$feature_flag_called` counted per flag, value and day.
- S7. `GET /api/posthog/flags/definitions` (and the older `/api/posthog/api/feature_flag/local_evaluation/`) for
  local evaluation, with an `ETag`.

### Not in scope

- Experiments, early access features, surveys.
- Cohorts and conditions on stored person properties. Owlee keeps no persons.
- Group flags (`aggregation_group_type_index`) and `group_properties`. They need a group type mapping per site.
- Experience continuity (`ensure_experience_continuity` stores a hash key per person).

## 3. Decisions

| # | Decision | Why |
|---|---|---|
| D1 | One table `insight_flags`, the rules as one JSON column (`conditions`, `variants`, `payloads`) | The rules are read and written whole. The evaluator, the API and the definitions read one Go type |
| D2 | The API has its own flat shape; the definitions endpoint converts it to PostHog's `filters` | `filters.groups` / `multivariate` / payloads as JSON strings are awkward to write by hand and in MCP |
| D3 | A new token product `flags` (`flags:read`, `flags:write`, `flags:delete`) | The definitions key lives in a server's environment. `flags:read` with a project limit reads flags and nothing else |
| D4 | Bucketing: SHA-1 of `<key>.<distinct_id><salt>`, first 15 hex digits over `0xfffffffffffffff`; variants with salt `variant` | Same answer as PostHog's flags service (`rust/feature-flags/src/flags/flag_matching_utils.rs`) and its local evaluation |
| D5 | Conditions match only the `person_properties` of the request. A missing property matches only `is_not_set` | Owlee stores no persons. Same as PostHog when it has no stored properties |
| D6 | `$posthog_cookieless` becomes the site's visitor hash (address, user agent, monthly salt) | Same as the analytics visitor id. Buckets move when the salt changes each month, as PostHog's daily cookieless hash moves |
| D7 | `distinct_id` is read only to hash and never stored or logged | Analytics stays cookieless |
| D8 | The flags answer carries both the v2 `flags` and the v1 `featureFlags`/`featureFlagPayloads`, whatever `v` is | Every SDK finds the keys it reads. One answer shape to test |
| D9 | `metadata.id` and the definitions `id` are integers derived from the flag's text id | posthog-ios and posthog-android decode `id` as an integer |
| D10 | Usage is a counter table `insight_flag_calls (flag_id, value, day, calls, last_at)`, pruned with analytics retention | No event rows. Only keys of existing flags count, so junk keys add no rows |
| D10a | `insight_flag_call_events (flag_id, uuid, day)` keeps the uuid of each counted call, pruned with the counters | An SDK sends a batch again with the same uuids. As for analytics events (#61), each counts once |
| D11 | An unknown token on `/flags` is `422 api_key`, as on capture | A wrong token shows in the SDK log instead of reading as "every flag off" |
| D12 | `/flags` takes the analytics IP bucket but no origin or domain check | It stores nothing. The public id already reveals the flags in PostHog too |
| D13 | Regular expressions use Go RE2 | No backtracking on request input. Look-around patterns are refused at write time |
| D14 | `/flags` keeps the compiled rules of each flag version in memory (at most 4096 versions, then it starts again empty) | A request takes about 0.4 ms; a typical regex compiles in 4 µs, but 400 regexes of 1000 characters take about 17 ms per flag. An update increases `version`, so the cache is never stale |

## 4. Data

`migrations/20261205130000_insight_flags.sql`:

- `insight_flags`: `id`, `site_id` (cascade), `key` (unique per site), `description`, `active`, `rules` (JSON),
  `version` (starts at 1, +1 on each update), `created_at`, `updated_at`.
- `insight_flag_calls`: `flag_id` (cascade), `value`, `day`, `calls`, `last_at`, primary key `(flag_id, value, day)`.
- `insight_flag_call_events`: `flag_id` (cascade), `uuid`, `day`, primary key `(flag_id, uuid)`.

## 5. API

Scope `flags:*`. Every route checks the site as the other site routes do: another workspace or a hidden project is
`404`, a write needs an editor.

| Route | Answer |
|---|---|
| `GET /api/sites/{id}/flags` | The site's flags, by key |
| `POST /api/sites/{id}/flags` | `201` and the flag. A key the site has is `409` |
| `PUT /api/sites/{id}/flags/{flag_id}` | The flag, with `version` + 1 |
| `DELETE /api/sites/{id}/flags/{flag_id}` | `204` |

Body and answer:

```json
{
  "key": "new-checkout",
  "description": "",
  "active": true,
  "conditions": [
    {"properties": [{"key": "plan", "operator": "exact", "value": ["pro"]}], "rollout_percentage": 50, "variant": null}
  ],
  "variants": [{"key": "control", "rollout_percentage": 50}, {"key": "test", "rollout_percentage": 50}],
  "payloads": {"test": {"color": "green"}}
}
```

The answer adds `id`, `site_id`, `version`, `created_at`, `updated_at`, `last_called_at` and `calls`
(`[{"value", "count"}]` within analytics retention).

Rules:

- `key`: 1–200 characters of `A-Z a-z 0-9 _ -`.
- `conditions`: 1–20. `rollout_percentage` 0–100 or null (100). `properties`: 0–20.
- Operators: `exact`, `is_not` (a value or a list), `icontains`, `not_icontains`, `regex`, `not_regex`, `gt`, `gte`,
  `lt`, `lte`, `is_set`, `is_not_set` (no value).
- `variants`: none, or 2–20 with unique keys and percentages that sum to 100. A condition's `variant` names one.
- `payloads`: keyed by `true` for a boolean flag or by a variant key. Each value is any JSON, at most 10 KiB encoded.

## 6. Evaluation

For each active flag (inactive flags are left out of the answer, as in PostHog):

1. Walk the conditions, the ones with a `variant` first. A condition matches when every property matches and the
   flag hash is at most `rollout_percentage / 100`.
2. On a match the value is the condition's variant, else the variant whose cumulative range holds the variant hash,
   else `true` for a flag without variants.
3. No match is `false`. The reason is `condition_match`, `out_of_rollout_bound` (the properties of some condition
   matched) or `no_condition_match`.

`flag_keys_to_evaluate`, when it is a non-empty list, limits the answer to those keys. A missing `distinct_id` is
`422 distinct_id`. The answer has `Cache-Control: no-store`.

## 7. Local evaluation

`GET /api/posthog/flags/definitions?token=<public id>` with `Authorization: Bearer owl_…` holding `flags:read`.
The answer is PostHog's body (`flags`, `group_type_mapping: {}`, `cohorts: {}`) with every flag, inactive ones as
`active: false`. The `ETag` is a hash of the body. `If-None-Match` with that value answers `304`.

## 8. Usage

`$feature_flag_called` events (`$feature_flag`, `$feature_flag_response`) pass the site's admission checks as other
events, then add one to the counter of the flag, the value (`true`, `false` or the variant) and the event's day. The
event is not stored. A key the site does not have is dropped. An event whose `uuid` the flag already counted adds
nothing.
