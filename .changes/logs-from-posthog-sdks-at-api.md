---
type: added
---
Logs from PostHog SDKs at `/api/posthog/i/v1/logs`, stored in the telemetry source that a site names in `Send logs to` ([#51](https://github.com/coollabsio/owlee/issues/51))

- The route takes the site's public id as a Bearer token or `?token=` and works as `/otlp/v1/logs` for that source, with its rate limits, body limit and daily cap. The setting is off by default, and anyone who has the public id can write logs to the source once it is on
