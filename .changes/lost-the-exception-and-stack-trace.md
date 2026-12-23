---
type: fixed
---
Lost the exception and stack trace of events from the Go SDK (sentry-go), so every issue was titled `Error` ([#99](https://github.com/coollabsio/owlee/issues/99))

- Owlee reads `exception` and `threads` as a bare list too, as the Sentry event protocol allows
