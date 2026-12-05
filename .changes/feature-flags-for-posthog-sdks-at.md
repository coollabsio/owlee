---
type: added
---
Feature flags for PostHog SDKs at `/api/posthog/flags` [#76](https://github.com/coollabsio/owlee/issues/76)

- A site has flags with release conditions on person properties, a rollout percentage, variants and JSON payloads, managed in the API, MCP and the site's `Settings` tab. `/api/posthog/flags` evaluates them with PostHog's bucketing, so SDKs get the same values as from PostHog, and server SDKs can poll `/api/posthog/flags/definitions` with a `flags:read` token to evaluate locally. `$feature_flag_called` events are counted per flag, value and day
