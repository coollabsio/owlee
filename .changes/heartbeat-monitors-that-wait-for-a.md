---
type: added
---
Heartbeat monitors that wait for a ping or a Sentry cron check-in

- A job pings a unique URL on an interval plus grace period. A late or failed ping opens an incident, and the next good ping resolves it. Sentry `check_in` envelope items update the matching heartbeat monitor.
