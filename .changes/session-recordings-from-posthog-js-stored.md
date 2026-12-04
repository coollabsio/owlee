---
type: added
---
Session recordings from posthog-js, stored as replays of the error app that a site names ([#50](https://github.com/coollabsio/owlee/issues/50))

- When the app stores replays, the remote config turns recording on, posthog-js sends the recordings to `/api/posthog/s/`, and the app's replay rules and caps apply. A PostHog error of the session links to its replay
