# Uptime checks and status pages

flotila can watch your sites from the outside: an **uptime check** requests
a URL, opens a TCP connection or looks up a DNS record on a schedule, keeps 90 days of results and
raises the `check_down` [alert](/guide/notifications#alerts) when it keeps
failing. A **status page** shows chosen checks to your users, with 90 days
of daily uptime and the incidents you write, at `/status/<name>` or on its
own domain.
[Status badges](/guide/badges) put a check's uptime or a page's state into
a README.

In three steps, from nothing to a public page that tells your users
what is going on:

```sh
# 1. watch the storefront every minute; it must answer with "Add to cart"
curl -X PUT $FLOTILA/api/checks/shop--storefront -H "Authorization: Bearer $TOKEN" \
  -d '{"target":"https://shop.example.com/","keyword":"Add to cart","interval_seconds":60}'
# 2. nothing to do: check_down fires after 2 failed runs to the channels of
#    the built-in alert rule (Notifications → Alerts)
# 3. a status page with the check as a component, on its own domain
curl -X PUT $FLOTILA/api/status-pages/shop -H "Authorization: Bearer $TOKEN" \
  -d '{"project":"shop","title":"Shop status","domain":"status.shop.example.com",
       "components":[{"name":"Storefront","check":"shop--storefront"}]}'
```

| Section | For |
| --- | --- |
| [Set up a check](#set-up-a-check) | the fields of a check and how the control plane runs them |
| [Check types](#check-types) | [JSON assertions](#json-assertions), [multi-step checks](#multi-step-checks), [DNS checks](#dns-checks) and [heartbeats](#heartbeats) for jobs that must ping |
| [From the edge nodes](#from-the-edge-nodes) | running a check from every edge node's network as well |
| [TLS certificates](#tls-certificates) | failing on a bad certificate and warning before one expires |
| [Alerts](#alerts) | when `check_down` fires and where it goes |
| [Status pages](#status-pages) | components, incidents, an own domain, [feeds and embedding](#feeds-json-and-embedding), [private pages](#private-pages), [branding](#branding), [scheduled maintenance](#scheduled-maintenance) and [subscribers](#subscribers) |

## Set up a check

Uptime → **New check** (deployer), or `PUT /api/checks/<project>--<name>`:

| Field | |
|---|---|
| `type` | `http` (default), `http-steps`, `tcp`, `dns` or `heartbeat` |
| `target` | an `http://` or `https://` URL (GET, redirects followed), `host:port` for `tcp`, or the name for `dns`; `http-steps`: set to the first step's URL |
| `interval_seconds` | 30 to 86400, default 60 |
| `timeout_seconds` | 1 to 30, at most the interval, default 10; `http-steps`: 1 to 60 for all the steps, default 30 |
| `expect_status` | HTTP: accepted codes and ranges, default `200-399` (e.g. `200,204`) |
| `keyword` | HTTP: the response body must contain this text (first MiB) |
| `json` | HTTP: up to 5 assertions on the JSON body, see [JSON assertions](#json-assertions) |
| `steps` | `http-steps`: up to 10 requests in order, see [Multi-step checks](#multi-step-checks) |
| `dns` | DNS: `record`, `resolver`, `values`, `match`, see [DNS checks](#dns-checks) |
| `ignore_tls` | HTTPS: a certificate that does not verify (self-signed, expired, another name) is not a failure |
| `cert_expiry_days` | HTTPS: `cert_expiring` fires this many days before the certificate expires, default 14, `0` off; see [TLS certificates](#tls-certificates) |
| `paused` | not run, no alert |
| `locations` | where it runs from: `control-plane` (the default), `edge` (every edge node) and/or `edge:<node>`; see [From the edge nodes](#from-the-edge-nodes) |
| `down_when` | with several locations: `any` (default), `majority` or `all` of them failing |

```sh
curl -X PUT $FLOTILA/api/checks/shop--storefront -H "Authorization: Bearer $TOKEN" \
  -d '{"target":"https://shop.example.com/","keyword":"Add to cart","interval_seconds":60}'
```

A check belongs to a project: users limited to projects see only theirs,
and a status page can show only the checks of its project.

### How checks run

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
network) needs an admin to allow `checks` under
[outbound requests](/guide/hardening#outbound-requests) first (until then
it is refused, 422 when saved); it does not prove the edge or DNS work.
Loopback, link-local and cloud metadata addresses and Nomad's and
Consul's ports are always refused.

## Check types

Besides a status code and a keyword, an HTTP check can test the JSON an
API answers or walk through several requests like a user; a DNS check
watches a record; a heartbeat turns the direction around and waits for
a job to ping it.

### JSON assertions

An HTTP check of an API's health endpoint can test values in the JSON
body, not only the status and a keyword. `json` holds up to 5 assertions;
all must pass:

| Field | |
|---|---|
| `path` | keys and array indices separated by dots: `data.status`, `items.0.ok` (a key containing a dot cannot be addressed) |
| `op` | `equals` (default), `not_equals` or `exists` |
| `value` | for `equals` and `not_equals`: a string, number, boolean or `null`; a string also matches a number or boolean written the same way (`"200"` = `200`, `"true"` = `true`) |

```sh
curl -X PUT $FLOTILA/api/checks/shop--api -H "Authorization: Bearer $TOKEN" \
  -d '{"target":"https://api.shop.example.com/health","json":[
        {"path":"status","op":"equals","value":"ok"},
        {"path":"checks.0.healthy","value":true},
        {"path":"error","op":"not_equals","value":true}]}'
```

A run fails with the first assertion that does not hold, e.g. *json
status: "degraded", expected "ok"*, *json checks.0.healthy: missing* or
*response is not JSON* (the first MiB of the body is read). `not_equals`
passes when the path is missing; use `exists` to require it. The status
code is judged first: a 503 fails as *status 503* whatever the body says.

JSON assertions run on the control plane only: a check with `json`
cannot use edge `locations` (the edge probe is curl and does not parse
the body).

### Multi-step checks

An `http-steps` check makes up to 10 requests in order, e.g. signs in and
then fetches a page only a signed-in user sees. Each step is judged like
an HTTP check, and a value of one response can be used by the steps after
it. In the UI: **New check** → *Multi-step HTTP*, the step editor.

| Step field | |
|---|---|
| `name` | optional, used in the result (else the method and the URL's path) |
| `method` | `GET` (default), `POST`, `PUT`, `PATCH`, `DELETE`, `HEAD` or `OPTIONS` |
| `url` | an `http://` or `https://` URL |
| `headers` | up to 20 `{"name","value","secret"}`; a `Host` header sets the request's host |
| `body` | up to 8 KiB, sent as written (set `Content-Type` in `headers`) |
| `body_secret` | the body is write-only (it holds a password) |
| `expect_status`, `keyword`, `json` | as for an HTTP check, per step (default `200-399`) |
| `captures` | up to 10 `{"name","from","path"}`: `from` `json` takes the value at `path` in the JSON body (like [JSON assertions](#json-assertions); a string as it is, other values as JSON), `header` the response header named by `path` |

A captured value is used as <code v-pre>{{name}}</code> in the URL, header values and
body of the steps after the one that captured it (names: a letter or
`_`, then letters, digits or `_`; each captured once). That is the only
templating: nothing else in the text is interpreted, and the value is
put in as it is (no escaping). A reference to a name no earlier step
captures is refused when the check is saved. All steps share one
cookie jar, so a session cookie a sign-in sets goes with the next
requests; redirects are followed.

```sh
curl -X PUT $FLOTILA/api/checks/shop--checkout -H "Authorization: Bearer $TOKEN" \
  -d '{"type":"http-steps","interval_seconds":300,"steps":[
        {"name":"sign in","method":"POST","url":"https://shop.example.com/api/login",
         "headers":[{"name":"Content-Type","value":"application/json"}],
         "body":"{\"email\":\"monitor@example.com\",\"password\":\"…\"}","body_secret":true,
         "captures":[{"name":"token","from":"json","path":"data.token"}]},
        {"url":"https://shop.example.com/api/account","keyword":"monitor@example.com",
         "headers":[{"name":"Authorization","value":"Bearer {{token}}"}]}]}'
```

The first step that fails ends the run, and the result names it:
*step 2 (GET /api/account): status 500, expected 200-399*, *step 1 (sign
in): capture token: json data.token missing*, *step 3 (cart): timed out*.
Connection errors leave out the URL (it may hold a captured value). The
recorded status is the failing step's (or the last one's), the response
time the whole run's; `timeout_seconds` covers all the steps.

**Secrets.** Header values marked `secret` and bodies marked
`body_secret` are write-only, like a notification channel's token: the
API never returns them, and a `PUT` that leaves them empty keeps the
stored ones (matched by the step's position and the header's name). The
values of `Authorization`, `Proxy-Authorization`, `Cookie`, `X-Api-Key`
and `X-Auth-Token` are always secret. Use an account made for the
check, with as little access as it needs.

Multi-step checks run on the control plane only (the edge probe is
curl). An `https://` first step's certificate is tracked like an HTTP
check's ([TLS certificates](#tls-certificates)); `ignore_tls` applies to
every step.

### DNS checks

A `dns` check looks up a record of its target name and compares the
answer with the values you expect: that a domain still points at your
edge, that the MX or NS records were not changed, that a TXT record
(SPF, DMARC, a verification token) is still there.

| `dns` field | |
|---|---|
| `record` | `A` (default), `AAAA`, `CNAME`, `MX`, `TXT` or `NS` |
| `resolver` | `host:port` of the DNS server to ask (port 53 when left out, e.g. `1.1.1.1`); empty: the control plane's system resolver (its `/etc/resolv.conf` and hosts file) |
| `values` | up to 20 values the answer must have: addresses for `A`/`AAAA`, names for `CNAME`/`MX`/`NS` (the mail server's name, without the preference), the whole text for `TXT`; empty: any answer passes |
| `match` | `any` (default): one of the values is in the answer, or `all` of them |

```sh
curl -X PUT $FLOTILA/api/checks/shop--dns -H "Authorization: Bearer $TOKEN" \
  -d '{"type":"dns","target":"shop.example.com","interval_seconds":300,
       "dns":{"record":"A","resolver":"1.1.1.1:53","values":["203.0.113.10","203.0.113.11"]}}'
```

Addresses are compared in their short form (`2001:db8::1`), names without
case and the final dot, TXT values exactly. A run fails when the lookup
fails (*no such host*, a timeout after `timeout_seconds`) or when the
answer does not match, with what came back: *answer 198.51.100.7;
expected any of 203.0.113.10, 203.0.113.11*, or with `all`, *answer …;
missing …*. No records at all is *no A records*. A `CNAME` check of a
name without a CNAME record has no answer. The response time is the
lookup's.

DNS checks run on the control plane only: `locations` with an edge node
is refused (the edge probe runs curl). A system resolver that caches
answers (systemd-resolved, a node-local cache) may report a change late;
name an authoritative server or a public resolver in `resolver` to see it
sooner.

### Heartbeats

A **heartbeat** check makes no request: a job pings its URL when it ran,
and the check goes down when the ping does not come. Use it for cron jobs
(flotila's or any other), backups and reports that run outside flotila, or
a CI pipeline that must run every night: a job that silently stops running
is noticed.

```sh
curl -X PUT -H "Authorization: Bearer $T" $URL/api/checks/shop--nightly-export \
  -d '{"type":"heartbeat","interval_seconds":86400,"grace_seconds":1800}'
# → "ping_path": "/ping/3f9a…"
```

- `interval_seconds` is how often the job runs (30 seconds to 35 days,
  default a day) and `grace_seconds` how late a ping may be (default 5
  minutes, at most 7 days). No ping within interval + grace after the
  last one (or after the check was created) records a failure, *missed*,
  and another one every interval while none comes.
- `GET|POST|HEAD <flotila>/ping/<token>` records a successful run.
  `/start` before the job runs lets the success ping record how long the
  run took (the chart shows run times), and a missed ping after a start
  says the run did not finish. `/fail` records a failed run; the request
  body (its first 200 bytes) becomes the error.
- The token is the only secret: the API never returns it, only the
  `ping_path` to deployers of the check's project (the check page shows
  the full URL with a copy button and a crontab example). **New URL** on
  the check page (`PUT …?rotate_token=true`) replaces it; the old one
  answers 404 from then on.
- A paused heartbeat records pings but never a missed one. Alerts and
  status pages treat it like any other check.

```sh
0 3 * * * curl -fsS -m 10 https://flotila.example.com/ping/3f9a…/start; \
  ./export.sh && curl -fsS -m 10 https://flotila.example.com/ping/3f9a… \
  || curl -fsS -m 10 --data-raw "exit $?" https://flotila.example.com/ping/3f9a…/fail
```

## From the edge nodes

A check that passes on the control plane may still fail for your users
when an edge node or its network is broken. With `locations` including
`edge`, every edge node runs the check from its own network as well (or
only the nodes named `edge:<node>`):

```sh
curl -X PUT $FLOTILA/api/checks/shop--storefront -H "Authorization: Bearer $TOKEN" \
  -d '{"target":"https://shop.example.com/","locations":["control-plane","edge"],"down_when":"majority"}'
```

- Each location keeps its own results (`control-plane`, `edge:<node>`):
  the check page shows a row per location with its state, uptime and
  response time, and the recent runs say where they ran.
- `down_when` decides when the check is down: when `any` location fails
  (the default), the `majority` of them, or `all`. Only locations with a
  current result count: an edge node that stopped reporting (no result
  for three intervals and two minutes, e.g. it left the edge) shows as
  *not reporting* and is left out. The check's failures in a row are those
  of the location that tipped it, and the `check_down` alert and the
  incident it opens name the failing locations, e.g. *from edge:fra-1,
  edge:ams-1 (2 of 3 locations, down when majority)*.
- Uptime percentages count the runs of every location; status pages
  show the check's state by `down_when`.
- Edge-only checks have no **Run now**: the nodes run them at their
  interval.
- DNS checks, [multi-step checks](#multi-step-checks) and checks with
  [JSON assertions](#json-assertions) run on the control plane only.

The edge job runs them in a group of its own, `probe` (a shell loop
with curl, image `probe_image`, default `curlimages/curl:8.11.1`), next to
Caddy on every edge node: a failing probe never touches routing. Every
minute it asks the control plane which checks its node runs
(`GET /_flotila/probe/checks`, the Consul service `flotila`), runs the due
ones every 10 s, and posts what curl saw (`POST /_flotila/probe/results`);
the control plane judges the status code and keyword with the check's
settings. The probe authenticates with a token in its group's variable,
`nomad/jobs/flotila-edge/probe`, which the control plane writes when the
first check uses the edge; only that group reads it. Set
`FLOTILA_CONTROL_PLANE` there (addresses or URLs, space separated) when
the probes must reach the control plane another way. Results live in
`flotila/uptime/edge/<check>/<node>`.

An edge job installed before this release has no probe group: update the
edge on the Components page (or run `deploy/jobs/edge.nomad.hcl` again).

## TLS certificates

An `https://` check verifies the server's certificate like a browser
would: a trusted chain, the URL's host among its names, not expired. A
certificate that does not verify makes the run fail with the reason,
e.g. *certificate expired on 2026-12-18*, *certificate is not valid for
shop.example.com (it is for www.example.com)* or *certificate signed by
an unknown authority (…)*; with `ignore_tls` the run passes anyway (an
internal service with a self-signed certificate).

The control plane's runs also record the certificate the server
presented (the first one, of the target's host when redirects follow):
subject, issuer, names (DNS names and IP addresses), validity, SHA-256
fingerprint and why it does not verify. Only the latest is kept, on the
check's state, not on every run. The check page shows it in a
**TLS certificate** card (expiry, days left, issuer, names), and the
Uptime list and a status page's components (admin) mark checks whose
certificate expires soon or is invalid.
The API's views carry it as `cert` with `days_left`, `expiring` and
`valid`.

`cert_expiring` fires when the certificate expires within the check's
`cert_expiry_days` (14 by default, `0` turns it off) or has expired. It
fires once per certificate: the alert's key holds the certificate's
fingerprint, so it stays quiet until it resolves, which happens when a
renewed certificate (another fingerprint) is seen that is far enough from
its expiry; a renewed one that expires soon too fires again. Rules,
channels and silences work like for any [alert](/guide/notifications#alerts).
The platform health check *Certificates* lists the checks' certificates
that expire within their window, have expired, or do not verify, next to
the edge's own domains.

Edge locations verify the certificate too (curl): a failing one reports
the reason prefixed with *certificate:*, and `ignore_tls` makes the probe
accept any certificate (an edge job from before this release ignores
that until it is updated on the Components page). The certificate's
details come from the control plane's runs only: an edge-only check has
none; add `control-plane` to its locations to record them.

## Alerts

`check_down` fires when a check failed a number of times in a row:
built-in rule 2 failed runs, at once. Change the threshold in Notifications
→ Alerts, or add rules for a project (scope) or one check (its name in the
App field), with their own channels. A paused or deleted check resolves its
alert.

## Status pages

### Create a page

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

The page needs no sign-in (unless it is [private](#private-pages)) and shows only titles, states, uptime and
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

### Feeds, JSON and embedding

Every page has, without sign-in (a [private page](#private-pages) needs
its feed token) and on its own domain too (`/feed.atom`
and so on there), cached like the page for 15 seconds:

- **Atom** at `/status/<name>/feed.atom` and **RSS** at
  `/status/<name>/feed.rss` (`application/atom+xml`,
  `application/rss+xml`). One entry per incident and per maintenance
  window, the most recently changed first, at most 50. An incident's
  entry holds all its updates (newest first) and its `updated` time is the
  latest update, so feed readers show it again when it changes; its title
  carries the status (`Payments time out (Resolved)`). A maintenance
  window's entry says scheduled, in progress or completed. Entry ids are
  `tag:flotila.dev,2026:status/<name>/incident/<id>` (or `/maintenance/<id>`):
  they stay the same when the page moves to another domain. Links point at
  the incident on the page (`#incident-<id>`). The page links both feeds
  in its `<head>` and next to **Incidents**.
- **JSON** at `/status/<name>/status.json` (CORS open). Its shape is
  stable: fields are only added, and `version` changes if one ever has
  to change meaning.

  ```json
  {
    "version": 1,
    "page": "shop",
    "title": "Shop status",
    "description": "…",
    "status": "degraded",
    "components": [{"name": "API", "status": "up", "uptime_90d": 99.98,
                    "days": [{"date": "2026-09-22", "uptime": 100}]}],
    "incidents": [{"id": "a1b2c3d4e5f6", "title": "Payments time out", "impact": "minor",
                   "status": "identified", "components": ["Payments"],
                   "created": "…", "resolved": "…",
                   "updates": [{"time": "…", "status": "identified", "message": "…"}]}],
    "maintenance": [{"id": "9a8b7c6d5e4f", "title": "DB upgrade", "message": "…",
                     "components": ["API"], "from": "…", "until": "…", "active": false}],
    "updated": "2026-12-20T12:00:00Z",
    "subscribe": true
  }
  ```

  `status` is the page's state: `operational`, `degraded`, `outage` or
  `maintenance`; a component's `status` is `up`, `down`, `paused`,
  `pending` or `maintenance`. `incidents` are the open ones and those
  resolved in the last 14 days (open ones have no `resolved`);
  `maintenance` the windows running (`active`) or ahead. `days` are the
  90 days, oldest first, without `uptime` on a day with no runs.
- **Widget** at `/status/<name>/embed`: a tiny page without scripts (a
  colored dot, the state and the page's title, linking to the page) for a
  300×60 iframe, in the branding's accent and theme:

  ```html
  <iframe src="https://status.shop.example.com/embed" title="Shop status"
          width="300" height="60" style="border:0"></iframe>
  ```

  Browsers show it only on the sites in the page's **embed origins**
  (`embed_origins`: up to 10 https origins such as `https://shop.example.com`
  or `https://*.example.com`), through `Content-Security-Policy:
  frame-ancestors`; with none, nobody can frame it. The page itself can
  never be framed.
- **Badge** at `/status/<name>/badge.svg`: the page's state as a
  shields-style image, for READMEs. (A [badge token](/guide/badges) gives the
  same image without revealing the page's address.)

The page's settings → **Feeds and embedding** lists these addresses ready
to copy and takes the embed origins.

### Private pages

A page is public unless you pick otherwise under **Who can see it** in its
settings (`access` in the API):

- **Public** (`public`, the default): anyone with the address.
- **Password** (`password`): one shared password, for a customer under NDA
  or a partner. Visitors get a small form; the right password sets a cookie
  for 7 days (on `/status/<name>` and on the page's own domain alike). The
  password (8 to 72 characters) is stored as a bcrypt hash in its own
  variable and never shown again; leave the field empty to keep it. A new
  password signs everyone out. Wrong passwords are throttled like
  sign-ins: 10 per address and 50 per page in 5 minutes, then the form
  answers 429 for a while.
- **Project sign-in** (`sign_in`): flotila users who may view the page's
  project, like an app's [sign-in at the edge](/guide/edge#sign-in-with-flotila). Optional
  **teams** and **users** lists narrow it (`sign_in: {"teams": [...],
  "users": [...]}`); admins always pass. On `/status/<name>` the flotila
  session lets them in (without one they sign in first and come back). On
  the page's own domain they are sent to flotila's domain
  (`FLOTILA_PUBLIC_URL` or the control plane's domain the edge passes
  along), and a one-minute code brings back a cookie of that domain for 12
  hours. A disabled user, a new password or role ends it.

Everything of a private page follows the gate: the page, `status.json`,
the feeds, the widget and its `badge.svg` answer 401 to anyone not let in
(the page itself shows the form or sends to sign in). Its responses are
`Cache-Control: private, no-store` and `X-Robots-Tag: noindex`, so no
proxy or search engine keeps them. Only the uploaded logo and favicon stay
public.

Feed readers and widgets carry no cookie: a private page has a **feed
token**. The feeds, `status.json`, `/embed` and `/badge.svg` accept it as
`?token=<token>` (the page itself does not), and the page links its feeds
with it for those let in. Settings → **Feeds and embedding** lists the
addresses with the token; **Rotate token** makes a new one and the old
links stop working. Anyone who has such a link can read the page's state,
so treat it like the password (a widget's token is visible to whoever sees
the embedding page).

[Badge tokens](/guide/badges) of a private page show `private` (grey), and
new ones are refused: a badge would show the state to anyone.

Email subscribers keep getting updates (the form on the page works once a
visitor is let in); confirmation and unsubscribe links work without the
password, as they show no status.

```sh
curl -X PUT $FLOTILA/api/status-pages/partners -H "Authorization: Bearer $TOKEN" \
  -d '{"project":"shop","title":"Partner API","access":"password","password":"correct horse battery",
       "components":[{"name":"Partner API","check":"shop--api"}]}'
curl $FLOTILA/api/status-pages/partners/feed-token -H "Authorization: Bearer $TOKEN"
# → {"token":"5f3c…","urls":{"feed.atom":"https://…/status/partners/feed.atom?token=5f3c…",…}}
```

### Branding

A page's **Branding** (in its settings, with a live preview of the header)
gives it your look. Everything is a checked value: there is no custom HTML
or CSS.

- **Logo** and **favicon**: an uploaded PNG, JPEG, WebP or SVG (at most
  48 KiB as base64, about 36 KiB of image) or an https URL. Uploads are
  kept in the control plane (`flotila/uptime/page-assets/<page>/<kind>`)
  and served at `/status/<name>/logo` and `/status/<name>/favicon` (on the
  page's own domain: `/logo`, `/favicon`), cached by their hash. An SVG
  with scripts, event handlers, `javascript:` or references outside
  itself is refused; the page only ever shows it as an image.
- **Accent color** (`#rrggbb`): the line under the header, the links and
  the subscribe button.
- **Theme**: `auto` (the visitor's system setting, the default), `light`
  or `dark`.
- **Header links**: up to 5, a label of up to 40 characters and an
  `https:` or `mailto:` URL (your website, support).
- **Footer**: plain text of up to 200 characters.

The public page allows no scripts at all (`Content-Security-Policy:
default-src 'none'`), and images only from the control plane and the
hosts of the logo and favicon URLs. A PUT replaces the branding; to keep
an uploaded image, send its `hash` back (the UI does).

```sh
curl -X PUT $FLOTILA/api/status-pages/shop -H "Authorization: Bearer $TOKEN" \
  -d '{"project":"shop","title":"Shop status","components":[],
       "branding":{"logo":{"data":"data:image/png;base64,iVBORw0KGgo..."},
                   "favicon":{"url":"https://cdn.example.com/favicon.png"},
                   "accent":"#7c3aed","theme":"dark","footer":"© Shop Ltd.",
                   "links":[{"label":"Support","url":"mailto:help@shop.example.com"}]}}'
```

### Scheduled maintenance

**Schedule maintenance** on the page (deployer) takes a title, a window
(from, until; at most 30 days), the affected components (none picked: all)
and a message. While the window runs, its components show
**Maintenance**, the banner says **Maintenance in progress**, and their
checks do not run: no results, no uptime counted, no `check_down` alert.
Upcoming and running windows are listed on the public page. **Cancel** (or
**End now** once it started) removes a window.

```sh
curl -X POST $FLOTILA/api/status-pages/shop/maintenance -H "Authorization: Bearer $TOKEN" \
  -d '{"title":"Database upgrade","components":["API"],
       "from":"2026-12-28T22:00:00Z","until":"2026-12-28T23:00:00Z"}'
```

### Subscribers

A page tells its subscribers about incidents (opened, each update,
resolved), components going down and coming back, and maintenance
(scheduled, started, completed or cancelled).

- **Email**: turn on **Email subscriptions** in the page's settings and
  pick an email [notification channel](/guide/notifications): its SMTP
  server and sender send the messages, one per subscriber (the channel's
  own recipients are not used). The public page then has a form. A new
  address gets only a confirmation link until it is followed; every
  message has an unsubscribe link (and `List-Unsubscribe`, one-click). The
  links point at the page's own domain, or at flotila's public URL
  (`FLOTILA_PUBLIC_URL`, or On-call → acknowledge links) for pages
  without one: subscriptions need one of them. A page takes at most 30
  new addresses an hour per replica and 2000 subscribers.
- **Webhooks**: deployers add them in the page's **Subscribers** list (or
  an address, which also gets the confirmation). Messages are JSON
  `{"page","title","type","subject","text","time","incident","component","status"}`
  signed with `X-Flotila-Signature` like [outgoing webhooks](/guide/events);
  the secret is shown once when the webhook is added.

One loop under a lease (every 20 s) sends the queued messages
(`flotila/status-outbox/<page>/`), announces maintenance windows and
compares the components with what it saw last time. A message that fails
to send is logged and not retried.

The API is listed in the [API reference](/reference/api).
Checks from each edge node (several vantage points) are not there yet.
