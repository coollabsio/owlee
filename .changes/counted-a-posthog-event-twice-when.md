---
type: fixed
---
Counted a PostHog event twice when the SDK sent its batch again ([#46](https://github.com/coollabsio/owlee/issues/46))

- The PostHog intake skips an event whose `uuid` the site already has, and still answers that it was accepted
