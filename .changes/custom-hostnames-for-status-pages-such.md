---
type: added
---
Custom hostnames for status pages, such as `status.example.com` ([#75](https://github.com/coollabsio/owlee/issues/75))

- A status page with a `hostname` serves the page at `/` on that hostname once a verified domain of the workspace covers it. The reverse proxy routes the hostname to Owlee and holds its TLS certificate. Other sites may embed the page there, as at `/status/{slug}`, and `Domains` lists the status pages that each domain covers
