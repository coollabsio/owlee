---
type: added
---
`Repeat` option for maintenance windows, to run a window every day or every week ([#114](https://github.com/coollabsio/owlee/issues/114))

- A repeating window runs again 24 hours or 7 days after each start, for as long as its first run, so its local start time moves by one hour when daylight saving time changes. The `Maintenance` page, the status page and the API show the current or next run. A repeating window must end before it starts again
