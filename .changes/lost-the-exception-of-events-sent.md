---
type: fixed
---
Lost the exception of events sent by sentry-go ([#99](https://github.com/coollabsio/owlee/issues/99))

- Owlee reads `exception` as a list or as `{values: [...]}`, so the issue title, stack and grouping use the Go SDK payload
