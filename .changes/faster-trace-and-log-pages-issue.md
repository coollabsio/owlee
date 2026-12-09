---
type: changed
---
Faster trace and log pages, issue pages and error intake on large databases

- Owlee refreshes the SQLite query statistics at startup and each hour, so a trace page reads only the spans and logs of its trace
- The issue list reads its counts and environments from indexes, and an issue's event list reads only the user of each event
- The error intake parses an event once, and looks for secrets in one pass over its text
