---
type: added
---
Renaming an error app and rotating its DSN key with `PUT /api/error-apps/{id}` and `POST /api/error-apps/{id}/rotate-key`

- The old DSN stops working at once, so update every SDK to the new DSN
