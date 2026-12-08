---
type: changed
---
Faster trace and log pages, issue lists and error intake on large SQLite databases

- Owlee refreshes the SQLite query statistics at startup and each hour, so a trace page reads only the spans and logs of its trace
