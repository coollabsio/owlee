---
type: added
---
Heartbeat monitors that wait for a ping or a Sentry cron check-in ([#86](https://github.com/coollabsio/owlee/issues/86), [#98](https://github.com/coollabsio/owlee/issues/98))

- A job calls its ping URL when it ends, with its exit code as `?status=`. A ping that is late for its interval or crontab, or that reports a failure, opens an incident, and the next good ping resolves it. With `Accept cron check-ins` on an error app, Sentry `check_in` items create and update the heartbeat monitors of its project
