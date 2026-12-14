# Uptime checks and status pages

flotila can watch your sites from the outside: an **uptime check** requests
a URL or opens a TCP connection on a schedule, keeps 90 days of results and
raises the `check_down` [alert](/guide/notifications#alerts) when it keeps
failing. A **status page** shows chosen checks to your users, with 90 days
of daily uptime and the incidents you write, at `/status/<name>` or on its
own domain.

## Checks

Uptime → **New check** (deployer), or `PUT /api/checks/<project>--<name>`:

| Field | |
|---|---|
| `type` | `http` (default) or `tcp` |
| `target` | an `http://` or `https://` URL (GET, redirects followed), or `host:port` for `tcp` |
| `interval_seconds` | 30 to 86400, default 60 |
| `timeout_seconds` | 1 to 30, at most the interval, default 10 |
| `expect_status` | HTTP: accepted codes and ranges, default `200-399` (e.g. `200,204`) |
| `keyword` | HTTP: the response body must contain this text (first MiB) |
| `paused` | not run, no alert |

```sh
curl -X PUT $FLOTILA/api/checks/shop--storefront -H "Authorization: Bearer $TOKEN" \
  -d '{"target":"https://shop.example.com/","keyword":"Add to cart","interval_seconds":60}'
```

A check belongs to a project: users limited to projects see only theirs,
and a status page can show only the checks of its project.

The control plane runs the checks: every replica ticks every 10 s and the
one holding a lease (`flotila/uptime/lease`, 30 s) runs the checks that are
due, up to 16 at a time, so a check runs once per interval however many
replicas there are. Each run records the time, whether it passed, the
response time, the HTTP status and the error; a check keeps its last 120
runs, hourly sums for 48 hours and daily sums for 90 days
(`flotila/uptime/state/<id>`). **Run now** runs a check at once and records
the result (also when paused).

The checks run from inside the cluster, so they see what a visitor from
the internet would see only for public URLs going through the edge. A
check of an internal address (a database port, a service on a private
network) works as well, but does not prove the edge or DNS work.

### Alerts

`check_down` fires when a check failed a number of times in a row:
built-in rule 2 failed runs, at once. Change the threshold in Notifications
→ Alerts, or add rules for a project (scope) or one check (its name in the
App field), with their own channels. A paused or deleted check resolves its
alert.

## Status pages

Uptime → **New status page** (deployer) takes a name (the address
`/status/<name>`), a project and a title. On the page:

- **Components**: checks of the project under a public name, in the order
  you set. The page shows each one's state (operational, down, not
  monitored) and a bar per day for 90 days (green from 99.9%, yellow from
  99%, red below; grey: no runs).
- **Incidents**: Report incident takes a title, an impact (minor, major,
  maintenance), the affected components, a status (investigating,
  identified, monitoring, resolved) and a message. Post updates as it goes;
  a **resolved** update closes it. Resolved incidents stay on the public page
  for 14 days; a page keeps the 30 newest.
- **Own domain** (optional): point the domain's DNS at the edge (like an
  app's domain). The control plane adds it to the edge's variable
  (`STATUS_DOMAINS` in `nomad/jobs/flotila-edge`), and the edge serves the
  page there with its own certificate, proxying every path to the control
  plane. A domain an app already uses is refused, and on the edge an app's
  domain always wins.

The banner at the top says **All systems operational**, **Some systems are
having problems** (an open minor incident or a component down), **Major
outage** (an open major incident or every component down) or
**Maintenance in progress**.

The public page needs no sign-in and shows only titles, states, uptime and
incident text: no check targets, errors or who wrote an update. It is also
JSON at `/status/<name>/status.json` (CORS open, for your own widgets).
Public views are cached for 15 seconds; the page reloads itself every
minute.

```sh
curl -X PUT $FLOTILA/api/status-pages/shop -H "Authorization: Bearer $TOKEN" \
  -d '{"project":"shop","title":"Shop status","domain":"status.shop.example.com",
       "components":[{"name":"Storefront","check":"shop--storefront"}]}'
curl -X POST $FLOTILA/api/status-pages/shop/incidents -H "Authorization: Bearer $TOKEN" \
  -d '{"title":"Payments time out","impact":"minor","components":["Storefront"],"message":"Looking into it"}'
```

The API is listed in the [API reference](/reference/api).
Checks from each edge node (several vantage points) are not there yet.
