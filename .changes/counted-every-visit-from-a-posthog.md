---
type: fixed
---
Counted every visit from a PostHog mobile SDK as not a bounce, because `Application Opened` and `Application Backgrounded` were stored as custom events ([#52](https://github.com/coollabsio/owlee/issues/52))

- Owlee ignores these two lifecycle events. `Application Installed`, `Application Updated` and `Deep Link Opened` are still custom events
