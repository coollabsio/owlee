# Privacy

Owlee is self-hosted. You, the operator, are the data controller, and Owlee sends no data to its authors. This page lists what an install stores and how to answer requests from the people in that data.

## Analytics

The `/data.js` tracker sets no cookies and uses no local storage.

Each event stores the page path and query string (sensitive parameters filtered, as in error events, also in the `#fragment`), page title, hostname, UTM tags, referrer domain, browser, operating system, device type, screen size, language, Web Vitals, and any custom event data your site sends.

The IP address is never stored. The visitor id is a hash of the site, the IP address, the user agent, and a salt that changes every calendar month (UTC). Owlee deletes the old salt within an hour of the new month, so nobody can recompute last month's visitor ids, not even with database access.

PostHog's SDKs can send analytics to `/api/posthog`. Owlee ignores their `distinct_id` and computes the same visitor id. For the mobile and native SDKs, which send one user agent for every device, Owlee hashes the device properties instead: manufacturer, model, OS name and version, locale, time zone, and screen size.

posthog-js with `cookieless_mode: "always"` sets no cookies. With `cookieless_mode: "on_reject"`, posthog-js keeps its ids in a cookie and in `localStorage` after the visitor opts in, and records the session, so ask for consent before you call `posthog.opt_in_capturing()`.

Location comes from Cloudflare headers or a GeoIP database, if you configure one. `OWLEE_ANALYTICS_GEO` sets how much is kept:

| Value | Stored |
| --- | --- |
| `city` (default) | Country, region, and city |
| `region` | Country and region |
| `country` | Country |
| `off` | No location |

Analytics data cannot be tied to a person, so access and erasure requests have nothing to return for it.

## Errors

Error events come from the Sentry SDKs, or are `$exception` events from PostHog's SDKs, whose `distinct_id` becomes `user.id`. Before an event is stored, Owlee removes:

- `user.ip_address`, `request.cookies`, and `request.env.REMOTE_ADDR`.
- The values of the headers `X-Forwarded-For`, `X-Real-IP`, `Forwarded`, `CF-Connecting-IP`, and `True-Client-IP`, which become `[Filtered]`.
- The value of any field whose name contains `password`, `passwd`, `secret`, `token`, `api_key`, `apikey`, `authorization`, `cookie`, `session`, `csrf`, `xsrf`, `credit_card`, `card_number`, `private_key`, or `access_key`, or is exactly `auth`, ignoring case, `-`, and `_`. This covers headers, query strings, request bodies, and stack-frame variables. The value becomes `[Filtered]`.

`user.id`, `user.email`, and `user.username` are stored. Your SDK sends them only if you set them.

Owlee also keeps a keyed hash of each of `user.id`, `user.email`, `user.username`, and `user.ip_address` that the event has, lowercased first. The key is `OWLEE_APP_KEY`, so a list of emails or addresses cannot reverse them. The first hash counts affected users.

## Session replay

The Sentry browser SDK and posthog-js can record replays. Owlee stores them only for an app where an editor turned on `Store replays`. A posthog-js recording is stored as a replay of the error app that the site names, and its `distinct_id` becomes `user.id`.

- A replay holds what the user saw and did, as far as the SDK did not mask it. Owlee cannot check the masking. Keep the SDK defaults: `maskAllText`, `maskAllInputs`, and `blockAllMedia` in the Sentry SDK, and `maskAllInputs` in posthog-js.
- Owlee stores no IP address for a replay.
- The replay list shows `user.username`, else `user.email`, else `user.id`. Owlee keeps a keyed hash of each, as for error events.
- Owlee filters sensitive query parameters in the URLs it lists for a replay, but does not change the recording: URLs, clicks, and page text inside it stay as the SDK sent them.

## Telemetry

Logs and spans come from the OpenTelemetry SDKs and Collectors you point at a telemetry source. Before a log or span is stored, Owlee:

- removes the attributes `client.address`, `source.address`, and `net.peer.ip`, in the record and in its resource;
- replaces with `[Filtered]` the value of any attribute, at any depth, whose name matches the sensitive names for errors;
- filters bearer and basic credentials, JWTs, AWS access key ids, PEM private keys, and card numbers in the log body, span name, status message, event names, and every attribute value.

Everything else stays as sent, such as user ids or emails your code puts in a log line. Telemetry has no user key, so access and erasure requests do not cover it. Delete it by deleting its source, or let retention remove it.

## Outbound connections

Owlee connects to the monitor targets, notification channels, object storage bucket, and DNS servers you configure, and makes two other connections:

- The update check. When an installation admin opens the dashboard, Owlee fetches `https://cdn.coollabs.io/owlee/version.json`, at most once a day, with a plain `GET` that sends only the Owlee version in the `User-Agent`. Set `OWLEE_UPDATE_CHECK=false` to turn it off.
- Connectivity probes. When a check cannot connect, Owlee opens and closes a TCP connection to `1.1.1.1:443`, `8.8.8.8:443`, and `9.9.9.9:443` without sending data, and caches the result for 10 seconds. Set other targets, or `off`, in `OWLEE_CONNECTIVITY_TARGETS`.

## Retention

| Data | Kept for |
| --- | --- |
| Error events | `OWLEE_ERROR_RETENTION_DAYS`, 30 days by default |
| Analytics events, visits, and visitor ids | `OWLEE_ANALYTICS_RETENTION_DAYS`, 90 days by default |
| Session replays | `OWLEE_REPLAY_RETENTION_DAYS`, 14 days after the last part arrived |
| Logs | `OWLEE_LOG_RETENTION_DAYS`, 7 days by default |
| Spans | `OWLEE_TRACE_RETENTION_DAYS`, 7 days by default |
| Per-minute service numbers from spans (counts and latency buckets) | `OWLEE_ROLLUP_RETENTION_DAYS`, 90 days by default |
| Issue rows and analytics daily rollups | Until you delete the error app or site |

Issues and daily rollups hold counts, titles, and top values such as pages and countries, but no visitor ids or user keys.

## Access and erasure requests

Sign in as an admin and open `Settings → Privacy requests`. Enter the id, email, username, or IP address the person's events were sent with, in any letter case.

- `Export JSON` downloads every stored error event for that value across all error apps, and lists the session replays with that user with a download link for each part.
- `Delete events` removes those events and replays. Issue counts and titles stay. A title comes from the exception message, so check it if your messages can contain personal data.
- A replay with no user fields cannot be found this way. Delete it from the replay page.

The API has the same actions: `GET` and `DELETE /api/privacy/errors?user=<value>`.
