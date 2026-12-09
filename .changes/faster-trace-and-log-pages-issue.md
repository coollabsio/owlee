---
type: changed
---
Faster trace pages, issue pages, `Visitors`, the dashboard and error intake on large databases

- A trace page reads the spans and logs of its trace from an index of the trace
- Owlee refreshes the SQLite query statistics at startup and each hour, and replaces the open database connections so that every query uses them
- The issue list reads its counts and environments from indexes, and an issue's event list reads only the user of each event
- `Visitors` finds the newest sessions first, and the dashboard's 24-hour error chart reads hourly counts instead of the events
- The error intake parses an event once, and looks for secrets in one pass over its text
