---
type: fixed
---
Counted all app users behind one network as one visitor for events from the PostHog iOS and Android SDKs ([#47](https://github.com/coollabsio/owlee/issues/47))

- The visitor id of an event from a native SDK hashes the device properties that the SDK sends, in place of its user agent
