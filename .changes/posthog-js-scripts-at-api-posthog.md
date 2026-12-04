---
type: added
---
PostHog's posthog-js scripts at `/api/posthog/static`, so the PostHog HTML snippet and web vitals load from Owlee [#43](https://github.com/coollabsio/owlee/issues/43)

- Owlee serves `array.js`, `web-vitals.js`, `web-vitals-with-attribution.js` and `lazy-recorder.js` of one posthog-js release for any version a page asks for. Other posthog-js scripts, such as `surveys.js`, get an empty script
