---
type: added
---
Session recordings from posthog-js, stored as replays of the error app that a site names ([#50](https://github.com/coollabsio/owlee/issues/50))

- When the app stores replays, the remote config turns recording on, posthog-js sends the recordings to `/api/posthog/s/`, and the app's replay rules and caps apply. A PostHog error of the session links to its replay
- posthog-js records nothing with `cookieless_mode: "always"`. When the app stores replays, the `PostHog SDKs` panel shows a second snippet with `cookieless_mode: "on_reject"` and `opt_out_capturing_by_default: true`: analytics stay cookieless until the visitor accepts, and recording starts after `posthog.opt_in_capturing()`
