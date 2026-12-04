---
type: added
---
ProGuard and R8 mappings for Android stack traces, uploaded with sentry-cli ([#67](https://github.com/coollabsio/owlee/issues/67))

- Owlee renames the exception class and the Java frames of an event that names an uploaded mapping, before grouping, so two builds of one bug group into one issue. Mappings are listed and deleted with the app's source maps
