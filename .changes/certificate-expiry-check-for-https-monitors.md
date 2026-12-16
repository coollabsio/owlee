---
type: added
---
Certificate expiry check for `https://` monitors ([#94](https://github.com/coollabsio/owlee/issues/94))

- The `Certificate expiry` setting makes the check fail when fewer days than the setting are left before the TLS certificate expires, so Owlee opens an incident and notifies the channels. The API assertion type is `certificate`. Agent checks set it with `certificate_days`
