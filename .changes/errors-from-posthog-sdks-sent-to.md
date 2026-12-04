---
type: added
---
Errors from PostHog SDKs, sent to the error app that a site names [#48](https://github.com/coollabsio/owlee/issues/48)

- A site names an error app under `Send errors to` in `PostHog SDKs`. Its `$exception` events then become error events of that app, under the app's rules, and the remote config turns on the capture of uncaught errors. Frames of posthog-react-native with Hermes resolve with the source map whose debug id is the bundle's `chunkId`
