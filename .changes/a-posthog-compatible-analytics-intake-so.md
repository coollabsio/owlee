---
type: added
---
A PostHog-compatible analytics intake, so PostHog SDKs for web, mobile apps and servers can send page views, screens, web vitals and custom events to a site ([#42](https://github.com/coollabsio/owlee/issues/42))

- Give an SDK the site public id as its project token and `/api/posthog` as its host. Native and server SDKs need `Accept events without an Origin` in `PostHog SDKs` on the site settings
