# Traffic analytics

An app with a domain has a **Traffic** tab: what reached it through the
edge over the last hour, 6 hours, day or week, counted from the edge's
access log in [central logs](/guide/logs). Nothing is sampled and nothing
new is stored: each view is a handful of queries over the log lines of
the app's domains.

- **Requests**, the share from bots (user agents that say so, `curl`,
  HTTP libraries, monitors), **server errors** (5xx, with the 4xx count),
  **latency** p50/p95/p99 as the edge measured it (to the last byte of the
  answer) and the **bytes sent**.
- **Requests by status class** over time (2xx, 3xx, 4xx, 5xx).
- **Top paths**: query strings dropped, and segments that are ids (numbers,
  UUIDs, long hex or tokens) shown as `:id`, so `/orders/7` and `/orders/8`
  count as `/orders/:id`; each with its 5xx count.
- **Status codes**, **methods**, **referrers** (other sites, by host; links
  within the app's own domains are navigation) and **user agents**.
- **Client IPs**: for admins of the project only.

A service picker narrows it to one service's domains. A service with a
[path](/guide/edge#several-services-on-one-domain) counts only the requests
under its prefix (`route_paths` in the API lists them). The project page has
a **Traffic** card with requests, 5xx, p95 and bytes per app (a domain
shared at paths counts for the app serving the rest of it).

## Turning it on

The edge writes its access log while **Access log** is on in the Edge page's
settings (or while [CrowdSec](/guide/edge#crowdsec) runs, which reads the
same log). Each request becomes one JSON line of Caddy's on the edge's
output, which the log collector ships into central logs like any other
log line. Without central logs or without the access log, the tab says
which one is missing. The setting needs the edge job of this release or
later (an upgrade installs it; **Components** shows the edge's version).

The access log adds a line per request to central logs: on a busy cluster,
plan its disk (the logs component keeps 7 days by default).

## API

```sh
curl -H "Authorization: Bearer $TOKEN" \
  "https://admin.example.com/api/apps/shop--production--web/traffic?range=24h&service=web"
curl -H "Authorization: Bearer $TOKEN" \
  "https://admin.example.com/api/projects/shop/traffic?range=7d"
curl -X PUT -H "Authorization: Bearer $TOKEN" -d '{"access_log":true}' \
  https://admin.example.com/api/edge/settings
```

The ranges are `1h`, `6h`, `24h` and `7d`; see the
[API reference](/reference/api) for the fields.
