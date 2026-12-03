---
type: changed
---
Moved session replays from the error app page to their own `Replays` page in the Errors section

- The page lists the replays of all apps in the project and filters by app. The app page keeps the `Session replay` settings. The API lists replays at `GET /api/error-replays` with an optional `app_id`, and `GET /api/error-apps/{id}/replays` is removed
