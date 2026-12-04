---
type: added
---
PostHog remote config at `/api/posthog/array/<token>/config`, so posthog-js keeps gzip on and PostHog SDKs log no error at start-up [#44](https://github.com/coollabsio/owlee/issues/44)

- The config turns off feature flags, autocapture, web vitals, surveys, and heatmaps, and session recordings unless the site's error app stores replays. An unknown token gets `404`
