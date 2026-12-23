---
type: fixed
---
Uptime bars showed a day as down when one check failed that day [#101](https://github.com/coollabsio/owlee/issues/101)

- A day is red only when every check failed, and today only while the monitor is down. A day with some failed checks is a yellow `partial` outage
