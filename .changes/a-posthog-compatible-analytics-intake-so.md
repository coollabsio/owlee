---
type: added
---
A PostHog-compatible analytics intake, so PostHog SDKs for web, mobile apps and servers can send page views, screens, web vitals and custom events to a site ([#42](https://github.com/coollabsio/owlee/issues/42), [#45](https://github.com/coollabsio/owlee/issues/45))

- Give an SDK the site public id as its project token and `/api/posthog` as its host. Native and server SDKs need `Accept events without an Origin` in `PostHog SDKs` on the site settings
- An event counts at the time it happened, corrected for the device's clock, so screens that an app queued offline land on their own day and visit. Events older than 7 days or more than 23 hours ahead count at the receive time
