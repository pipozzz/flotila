# Edge, TLS & DNS

The **edge** is Caddy, running as a system job on the nodes with the meta
`flotila_edge=true`. It is the only part of flotila on the internet's
path: it gets and renews the TLS certificates, routes each domain to the
healthy instances of its service (read from the Consul catalog, so a deploy
or a failed node changes the routes within seconds), and applies what a
service asks for on the way: redirects, access rules, rate limits, a
firewall, headers, CORS, limits and error pages. Apps never handle TLS or
public ports themselves.

```
 visitor ──https──► edge node (Caddy, meta flotila_edge=true)
                      │  TLS certificate for the domain
                      │  the service's rules: redirects, access, rate limit,
                      │  firewall, headers, CORS, limits, error pages
                      ▼
                    healthy instances of the service (Consul catalog)
```

Everything is set on the service, so it travels with the app through
`flotila.yaml`, environment copies and previews:

```json
"services": [{
  "name": "web", "port": 8080,
  "domains": ["shop.example.com"],
  "redirect_from": ["www.shop.example.com"],
  "rate_limit": {"requests": 100, "per": "1m", "paths": ["/api/*", "/login"]},
  "waf": {"mode": "detect", "paranoia": 1},
  "headers": {"remove": ["Server", "X-Powered-By"], "security": {"hsts_max_age": 31536000}},
  "limits": {"max_body": "10MB"}
}]
```

| Section | For |
| --- | --- |
| [TLS certificates](#tls-certificates) | ACME over HTTP-01 or DNS-01, wildcards, and [your own certificates](#own-certificates) |
| [The Edge page](#the-edge-page) | nodes, certificates, routes and settings in one place |
| [Routing](#routing) | [several services on one domain](#several-services-on-one-domain), [redirects and rewrites](#redirects-and-rewrites), [response headers](#response-headers), [CORS](#cors), [limits and timeouts](#limits-and-timeouts), [maintenance and error pages](#maintenance-and-error-pages) |
| [Access control](#access-control) | [IP allowlists and basic auth](#access-rules-redirects-ip-allowlist-basic-auth), [sign-in with flotila](#sign-in-with-flotila), [client certificates](#client-certificates), [rate limiting](#rate-limiting), the [web application firewall](#web-application-firewall), [CrowdSec](#crowdsec) |
| [TCP and UDP services](#tcp-and-udp-services) | databases, game servers and other protocols on ports 10000-10999 |
| [In front of the edge](#in-front-of-the-edge) | [a CDN or load balancer](#behind-a-cdn-or-load-balancer) and [edge DNS](#edge-dns) records for the edge nodes |

## TLS certificates

Caddy gets a certificate for every domain over ACME (Let's Encrypt by default). By
default it proves a domain over HTTP-01, which needs the domain's DNS to
point at the edge already; with DNS-01 it proves domains through your DNS
provider's API instead, which also allows wildcard certificates. The
settings are keys of the edge's variable:

```sh
# build the edge image (add DNS providers via DNS_MODULES)
docker build -t registry.example.com/flotila-caddy deploy/caddy

# DNS-01: default provider, per-zone overrides, wildcards; other keys = env for Caddy
nomad var put -force nomad/jobs/flotila-edge \
  ACME_EMAIL=ops@example.com \
  ACME_DNS='cloudflare {env.CF_API_TOKEN}' CF_API_TOKEN=... \
  DNS_ZONES='firma.sk=route53
example.org=digitalocean {env.DO_AUTH_TOKEN}' \
  AWS_ACCESS_KEY_ID=... AWS_SECRET_ACCESS_KEY=... AWS_REGION=eu-central-1 DO_AUTH_TOKEN=... \
  WILDCARDS='*.apps.example.com'
```

Changing the variable restarts the edge allocs (each after a random delay of up to 30 s, so they rarely restart together).
Without any DNS settings Caddy uses HTTP-01. Details in [Design](/reference/design).

A cluster that hosts other people's domains can require each project to prove a domain
with a TXT record first: [Custom domains](/guide/domains).

### Own certificates

Some domains need a certificate from a company CA or a purchased one
instead of Let's Encrypt. A project's admin uploads it on the project's
**Certificates** card (paste the PEM or pick the files), or through the API:

```sh
curl -X POST https://admin.example.com/api/projects/shop/certificates \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d "$(jq -n --rawfile c fullchain.pem --rawfile k key.pem \
        '{certificate: $c, key: $k, domains: ["shop.example.com"]}')"
```

- **certificate**: the PEM chain, the server's certificate first, then
  each intermediate (each signed by the next); the root may be left out.
- **key**: its private key, unencrypted PEM (RSA of at least 2048 bits,
  ECDSA or Ed25519). Decrypt one with `openssl pkey -in key.pem -out plain.pem`.
- **domains**: the names it is for, each covered by the certificate's DNS
  names; `*.example.com` is a wildcard. Without it: the certificate's own names.

flotila checks it before storing it: the key matches the certificate, the
chain is in order, the names are covered, and it has not expired; it shows
the subject, issuer, names, expiry and SHA-256 fingerprint. A project may
only upload certificates for names it may use: with
[domain verification](/guide/domains) on, a verified claim of the project
(or a name it already serves) for each; and never for a site another
project serves, or a name another project's certificate has.

The edge serves a site with the uploaded certificate for its name or,
failing that, for the wildcard of its parent (`a.example.com` →
`*.example.com`, one label only); everything else keeps ACME. Of two
certificates for one name (a renewal uploaded before the old one is
removed) the one that expires last wins. Removing one gives its sites back
to ACME.

- **Storage**: the chain and key are in the Nomad variable
  `nomad/jobs/flotila-edge/caddy`, which only the edge's Caddy tasks can
  read (Nomad encrypts variables at rest); the API never returns the key.
  The edge renders each into its secrets directory and reloads Caddy
  within moments of a change, without a restart.
- **Limits**: 16 KiB per certificate with its key, 16 certificates and
  56 KiB for the whole cluster (one Nomad variable holds them all).
- **Expiry**: uploaded certificates do not renew. The `cert_expiring`
  [alert](/guide/notifications#alerts) fires 14 days before the end (and
  once expired), the Edge page and the certificates
  [health check](/guide/cluster#health-checks) mark them, and project digests list them.
  Upload the renewed one, then remove the old one.
- The edge job must be the one of this release (an older one ignores
  uploads; the Edge page shows them as *pending*): update it on the
  **Components** page.
- A wildcard certificate also covers a name below it that another project
  starts to serve later, unless that name has a certificate of its own.

## The Edge page

**Edge** in the UI (admin) shows the edge in one place:

- **Nodes**: the nodes with meta `flotila_edge=true`, their addresses, whether
  each is healthy (ready, not draining, its https port answers), and its
  Caddy allocation (state, uptime, restarts, last event).
- **Certificates**: for every domain the edge serves, what a browser gets:
  valid, expiring (under 14 days), expired, not trusted (e.g. Let's Encrypt
  staging), for another name, or none yet. flotila checks this from the
  outside with a TLS handshake against a healthy edge node (it has no access
  to Consul, where the certificates are), every 2 minutes at most, or on
  **Check again**. For a domain without a good certificate it also shows
  Caddy's last certificate error from that node's log (an ACME challenge
  that failed, a DNS record that does not point at the edge, a rate limit).
  Each says where it comes from: ACME, or [uploaded](#own-certificates).
- **Routes**: every domain and where it goes: an app's service, a redirect
  (`redirect_from`), or a status page; with maintenance, IP rules, basic
  auth, error pages, response headers, CORS origins and wildcard certificates marked, running instances,
  and the TCP ports. A service with a [path](#several-services-on-one-domain) shows it after the
  domain. Two services claiming one domain and path are marked as a conflict.
- **Settings**: the ACME email, the trusted proxies and client IP headers
  (see [Behind a CDN](#behind-a-cdn-or-load-balancer)) and the access log
  ([traffic analytics](/guide/traffic)) can be changed there;
  the certificate authority, DNS provider, zones, wildcards and the names of
  the credentials in the variable are shown (never their values).
- **Web application firewall**: the requests the [WAF](#web-application-firewall)
  matched, per domain and the newest 100 (when a service has one).
- [Edge DNS](#edge-dns), the [unknown app page](#maintenance-and-error-pages)
  and [CrowdSec](#crowdsec).

The same through the API: `GET /api/edge`, `GET /api/edge/routes`,
`GET /api/edge/certificates[?refresh=true]`, `GET /api/edge/waf`,
`PUT /api/edge/settings`.

## Routing

How requests for a domain reach a service, and what the edge changes on the way.

### Several services on one domain

A web service's `path` gives it only a prefix of its domains, so one domain
can be shared by services of one app, or by apps of one project (app →
Edit → a service → **Path**):

```json
"services": [
  {"name": "web", "port": 8080, "domains": ["shop.example.com"]},
  {"name": "api", "port": 3000, "domains": ["shop.example.com"],
   "path": "/api", "strip_prefix": true}
]
```

- The edge sends a request to the service with the longest path it matches
  (the path itself or anything below it: `/api` and `/api/...`, not
  `/apidocs`; case-insensitive), and everything else to the domain's
  service without a path. A domain with only paths answers the rest with
  the [unknown app page](#maintenance-and-error-pages) (404).
- `strip_prefix`: the service gets the request without the prefix
  (`/api/users` → `/users`, `/api` → `/`) and the prefix in
  `X-Forwarded-Prefix`. Without it the service sees the full path.
- A path: starts with `/`, no trailing `/`, letters, digits and `. _ ~ -`
  between the slashes, at most 100 characters; `/` is the same as none.
  `/_flotila` is the edge's own.
- Each domain and path belongs to one service: the same pair twice (in one
  app or across apps) is refused (422). Apps share a domain only within one
  project; [domain verification](/guide/domains) applies per domain as
  always. A `redirect_from` domain cannot be anybody's domain.
- The service's own rules apply to its paths only: IP allowlist, basic auth,
  rate limit, firewall, response headers, CORS, limits and timeouts,
  maintenance and error pages, canary weights. `rate_limit.paths` match the full path (before the prefix
  is stripped).
- Per-domain features stay with the domain's service without a path and are
  refused with a path: `sign_in` (the sign-in cookie and callback belong to
  the domain), `sleep_after` (idle time is counted and the service woken by
  host), `slo` and autoscaling on `requests_per_second` (the edge's request
  metrics are per host), `redirect_from`. Traffic analytics of a service
  with a path count only its prefix; the domain's service without a path,
  the app's request charts and alerts count the whole domain.

The edge job must be the one from this release (update it on the
Components page) before a service gets a path: an older edge renders one
site per service and fails to load two for one domain.

### Redirects and rewrites

A web service can have the edge redirect old paths or change the path the
app gets (app → Edit → a service → **Redirects and rewrites**), without
code in the app:

```json
"redirects": [
  {"from": "/old-pricing", "to": "/pricing"},
  {"from": "/blog/*", "to": "https://blog.example.com/{path}", "code": 308}
],
"rewrites": [
  {"from": "/v1/*", "to": "/api/v1/{path}"},
  {"from": "/healthz", "to": "/internal/health"}
]
```

- `from`: a path (`/old-pricing`) or a prefix ending in `*` (`/blog/*`
  matches `/blog/` and everything below it, not `/blog` itself: add a
  rule for that). Matched without regard to case, like
  [path routing](#several-services-on-one-domain), against the path as the
  visitor sends it. Letters, digits and `. _ ~ ! $ & ' ( ) + , ; = : @ / -`;
  no `%`, spaces, quotes or braces; `*` only at the end; not under
  `/_flotila`.
- `to`: for a redirect a path or an `http(s)://` URL (a query and fragment
  may follow), for a rewrite a path (no query, `%` or `*`). `{path}` in it,
  once, is what the `*` matched: `/blog/2024/hello` →
  `https://blog.example.com/2024/hello`. No other braces.
- `code` (redirects): `301` (default), `302`, `307` or `308`.
- At most 100 redirects and rewrites together (and about 3000 characters
  of rules, which the edge carries in the service's Consul metadata).

How the edge applies them, inside the service's route:

- After the access rules (maintenance, IP allowlist, rate limit, WAF,
  sign-in or basic auth), so a protected service does not reveal where its
  paths lead. Response headers and CORS apply to the redirects too.
- Redirects first: the first rule that matches answers, and the request
  never reaches the app (also while no instance is healthy). The visitor's
  query string is not carried over to the target.
- Then the rewrites, in order: each one sees the path the ones before it
  left, so rules can chain. The query string stays. The app sees only the
  new path (its access log too).
- With [several services on one domain](#several-services-on-one-domain)
  each service has its own rules and only sees requests for its path:
  `from` starts with the service's `path` (`/api/old/*` for a service at
  `/api`). Rules run before `strip_prefix`: a rewrite's `to` under the
  prefix has it removed like any request, one outside it reaches the app
  as it is.

A [static site](/guide/builds#static-sites) has `source.static.redirects`
of the same shape (`from`, `to`, `code`), served by the site's own Caddy in
the container (`{path}` there is the whole path). The service's
`redirects` run at the edge for any web service and can carry the matched
rest; use them for apps, or when the rules should not need a new build.

The Edge page's routes show the number of redirects and rewrites, and the
rules when you point at them. Any edge image works: the edge uses only
Caddy's built-in `path_regexp` matcher and the `redir` and `rewrite`
directives.

### Response headers

A web service can have the edge set or remove headers on its responses
(app → Edit → a service → **Response headers**), for headers the app
cannot easily send itself (a static site, a third-party image):

```json
"headers": {
  "set": {"Cache-Control": "public, max-age=3600",
          "Content-Security-Policy": "default-src 'self'; img-src * data:"},
  "remove": ["Server", "X-Powered-By"],
  "security": {"hsts_max_age": 31536000, "include_subdomains": false,
               "frame_options": "SAMEORIGIN",
               "referrer_policy": "strict-origin-when-cross-origin"}
}
```

- `set`: headers put on every response, replacing what the app sent. The
  edge applies them as the response is written, so they also hold for the
  edge's own answers (maintenance page, 403 of the IP allowlist, 429 of the
  rate limit).
- `remove`: headers dropped from every response (the app's `X-Powered-By`,
  `Server`, which Caddy itself also sends).
- `security`: a preset of `Strict-Transport-Security: max-age=<hsts_max_age>`
  (default a year, `includeSubDomains` with `include_subdomains`),
  `X-Content-Type-Options: nosniff`, `Referrer-Policy` (default
  `strict-origin-when-cross-origin`) and `X-Frame-Options` (`SAMEORIGIN`
  or `DENY`). Each is set only when the app did not send it; a header in
  `set` replaces the preset's, one in `remove` drops it. `{}` takes the
  defaults.
- Names: letters, digits and dashes, written canonically
  (`cache-control` is stored as `Cache-Control`). Hop-by-hop headers
  (`Connection`, `Transfer-Encoding`, `Upgrade`, …), `Content-Length`,
  `Content-Encoding`, `Date` and flotila's `X-Flotila-*` cannot be changed;
  `Set-Cookie` can be removed but not set.
- Values: printable ASCII up to 400 bytes, without `"`, `\`, `{` and `}`
  (the edge's configuration would read them as syntax or placeholders).
- At most 20 headers set and removed together; a name cannot be both.

Headers apply to every domain of the service. The Edge page's routes show
how many headers each domain gets and whether the security preset is on.
Any edge image works: Caddy's `header` directive is built in.

### CORS

A web service can have the edge handle cross-origin requests from
browsers (app → Edit → a service → **CORS**), so a frontend on another
domain can call the API without the app knowing about CORS:

```json
"cors": {
  "origins": ["https://app.example.com", "https://*.example.com", "http://localhost:3000"],
  "methods": ["GET", "POST", "PUT", "DELETE"],
  "headers": ["Content-Type", "Authorization"],
  "expose": ["X-Request-Id"],
  "credentials": true,
  "max_age": 600
}
```

- `origins`: a scheme, a host and an optional port, no path
  (`https://app.example.com`, `http://localhost:3000`). A wildcard is one
  label below a domain: `https://*.example.com` allows
  `https://shop.example.com` but neither `https://example.com` nor
  `https://a.b.example.com`. `["*"]` alone allows any origin. Origins are
  stored lowercase without a trailing `/`; at most 20.
- `methods`: what a preflight allows (default `GET, HEAD, POST, PUT,
  PATCH, DELETE`).
- `headers`: request headers a script may send. Without them the edge
  allows whatever the preflight asks for (`Access-Control-Request-Headers`).
- `expose`: response headers a script may read
  (`Access-Control-Expose-Headers`).
- `credentials`: cookies and `Authorization` with the request
  (`Access-Control-Allow-Credentials: true`). Not with `["*"]`: list the
  origins instead.
- `max_age`: seconds a browser caches a preflight's answer (default 600,
  at most 86400).

How the edge answers:

- A preflight (`OPTIONS` with `Access-Control-Request-Method`) is answered
  by the edge with `204` and never reaches the app: with
  `Access-Control-Allow-Origin` (the request's origin), `-Methods`,
  `-Headers`, `-Max-Age` for an allowed origin, without them for any other
  (the browser then blocks the request). Preflights are answered before
  maintenance, the IP allowlist, the rate limit, the WAF and sign-in or
  basic auth (browsers send no credentials with them).
- Other requests from an allowed origin get `Access-Control-Allow-Origin`
  with that origin (`*` for `["*"]`), plus `-Credentials` and
  `-Expose-Headers` when set. The app's own `Access-Control-*` headers are
  replaced, and removed for an origin that is not allowed, so the edge's
  list is the one that counts.
- Every response of the service gets `Vary: Origin`, so caches keep the
  answers to different origins apart.
- With [several services on one domain](#several-services-on-one-domain) each service of a domain has its own
  CORS (or none): `/api` can allow a frontend while `/` does not.

The response headers of the service cannot set or remove
`Access-Control-*` or `Vary` while CORS is on. The Edge page's routes show
the allowed origins. Any edge image works: the edge uses only Caddy's
built-in matchers and the `header` and `respond` directives.

### Limits and timeouts

A web service can cap the size of request bodies and set the edge's
timeouts toward its instances (app → Edit → a service → **Limits and
timeouts**):

```json
"limits": {
  "max_body": "10MB",
  "dial_timeout": "2s",
  "read_timeout": "5m",
  "write_timeout": "1m"
}
```

- `max_body`: the largest request body, a number and a unit as Caddy
  reads it: `KB`, `MB`, `GB` (powers of 1000) or `KiB`, `MiB`, `GiB`
  (powers of 1024), 1 KiB to 10 GiB. A request whose `Content-Length` is
  larger is answered `413` before anything reads its body (the WAF, sign-in
  or the app); a body without a length (chunked uploads) is cut at the
  limit and answered `413` as well. Default: no limit.
- `dial_timeout`: how long the edge waits to connect to an instance before
  it tries another (100ms to 1m, default 1s: a dead node does not answer at
  all, so the edge gives up fast).
- `read_timeout`: the longest wait for the next read from the app: its
  response headers, or the next part of a response already started (1s to
  24h; default none). A response that has not started by then is answered
  `504`. It is a wait between reads, so a long download that keeps sending
  is not cut, but a stream (server-sent events, long polling, WebSockets)
  that stays quiet longer than it is.
- `write_timeout`: the longest wait to send the next part of the request to
  the app (1s to 24h; default none).

Open WebSockets stay up when routes change (another deploy, an app going to
sleep); one that is still open 24 hours after the change is closed.

Durations are Go's (`500ms`, `30s`, `1m30s`, `2h`) and stored in their
short form (`90s` becomes `1m30s`). The timeouts apply to the service's own
instances (and a canary's), not to the control plane's pages (sign-in,
waking a sleeping service). With [several services on one
domain](#several-services-on-one-domain) each service has its own limits.

A request that times out before the response starts counts as a failure
of that instance, as an unreachable one does: the edge sends it no requests
for 30 seconds (with one instance, the service answers `503` meanwhile). Set `read_timeout`
above the slowest response the app should still give (a report, an export),
not at its usual latency. A body cut at `max_body` without a
`Content-Length` counts the same way, so clients that upload large files
should send their length (browsers and most HTTP clients do).

The Edge page's routes show a service's limits. Any edge image works: the
edge uses Caddy's built-in `request_body` and `reverse_proxy` timeouts.

### HTTP cache

A web service can have the edge keep its responses and answer repeated
requests without the app (app → Edit → a service → **HTTP cache**):

```json
"cache": {
  "enabled": true,
  "ttl": "10m",
  "exclude": ["/api/me", "/cart/*"]
}
```

- Only `GET` and `HEAD` requests without a `Cookie`, `Authorization`,
  `Range` or `Upgrade` header (and not asking for server-sent events) use
  the cache. Everything else goes to the app as before.
- The app's `Cache-Control` decides how long a response is kept
  (`s-maxage`, `max-age` or `Expires`). `ttl` is the time for responses
  that say nothing (1s to 7d, default `5m`). A response with `no-store`,
  `private` or a `Set-Cookie` header is never kept; send
  `Cache-Control: no-store` from pages that must always be fresh.
- `exclude`: up to 10 path patterns that are never cached (an exact path,
  or `*` at the start or end: `/api/*`, `*.json`), matched on the full
  request path, before any rewrite.
- Responses larger than 1 MiB pass through without being kept.
- Every response of a cached service carries `X-Flotila-Cache: HIT`,
  `MISS` or `BYPASS` (and the standard `Cache-Status`), so `curl -I` shows
  what happened. `BYPASS` means the request did not use the cache; a
  response the cache may not keep (`no-store`, `private`, `Set-Cookie`)
  says `MISS` every time.
- Without `Cache-Control`, cacheable statuses such as `404` and `301` are
  kept for `ttl` too: send `Cache-Control: no-store` with errors that
  should not stay.
- On cached requests the edge drops `Accept-Encoding` (it compresses what
  it serves itself) and URL override headers (`X-Original-URL`,
  `X-Rewrite-URL`, `X-HTTP-Method-Override`, `X-Forwarded-Prefix`,
  `X-Forwarded-Port`, `X-Forwarded-Server`), which the key does not carry.
- Not with [client certificates](#client-certificates): responses may
  depend on the certificate.

**Every deploy starts with an empty cache**: the cache key includes a
version of the service's rendered job, which any change that makes a new
job version (image, env, settings, a redeploy) changes; scaling and
autoscaling bounds do not.
While the new version rolls out, a request may still reach an old instance
and be kept under the new key until its time is up, so keep `ttl` short
for content that changes with deploys. The cache is off while a canary or
blue-green deploy waits for promotion, and while no instance is healthy.
There is no purge button yet: redeploy to empty it.

Each edge node keeps its own cache in memory, shared by every cached
service: the edge job's `cache_mb` variable (default 128) is added to
Caddy's memory and is how many MB of responses fit; the least used go
first. The edge buffers a response in memory
while it decides whether to keep it, so exclude downloads, exports and
streams.

The cache needs edge image `2.11-6` or later (the `cache-handler` module):
update the edge on the Components page; until then (the edge job's
template or image older) a save that turns the cache on is refused. Before
`2.11-8` the edge kept responses only up to 128 KiB.

A response with `Cache-Control: no-cache` is kept for `ttl` too: browsers ask
the edge each time, and the edge answers from its cache. That suits static
sites, whose pages change with a deploy, which empties the cache. Where pages
change without one, send `no-store`, `exclude` them or lower the `ttl`.

### Maintenance and error pages

The edge can answer for a web service itself. In the UI: app → Edit → a
service → **Maintenance & error pages**; the app page has a
**Maintenance…** button per service (it asks first; *End maintenance* is one
click), the CLI `flotila maintenance on|off`.

```json
"services": [{
  "name": "web", "port": 8080,
  "domains": ["shop.example.com"],
  "maintenance": {
    "enabled": true,
    "message": "We are moving to a new database. Back at 14:00.",
    "allow_ips": ["203.0.113.0/24"]
  },
  "error_pages": {
    "502": "The shop answered with an error. Please try again.",
    "503": "The shop is starting up. Try again in a minute.",
    "504": "The shop is taking too long. Please try again."
  }
}]
```

- `maintenance`: while `enabled`, every request gets a maintenance page
  (`503`, `Retry-After: 300`, not cached) with the `message` (plain text, up
  to 300 characters; without one a generic message). Clients in
  `allow_ips` still reach the app, so you can check it before opening it
  again; the service's own `allow_ips` and basic auth still apply to them.
  The instances keep running: switching maintenance changes only the
  service's Consul registration, so nothing restarts. `enabled: false`
  keeps the message and addresses for next time.
- `error_pages`: messages on the pages the edge shows when it gets no
  proper answer from the service: `502` (the app's answer was not valid
  HTTP), `503` (no healthy instance, or none could be reached), `504` (the
  app took too long). Plain text, up to 300 characters; the edge puts it
  into a small page of its own. Errors the app returns itself (its own
  500 or 503) pass through unchanged.

Messages are HTML escaped (line breaks become `<br>`) before they reach the
edge. Like the access rules, both need a domain and travel with the
service's Consul registration, so they work while the control plane is down,
and while no instance is healthy (that is when a 503 page matters).

**Unknown app.** A request for a domain that no app has gets `404 unknown
app` over plain HTTP and on wildcard domains (`WILDCARDS`; over HTTPS
without a wildcard there is no certificate for it, so the browser shows a TLS
error first). An admin can replace it with a whole HTML page: Edge page →
**Unknown app page**, or `PUT /api/edge/pages {"unknown_app": "<html>…"}`
(up to 32 KiB). It is stored as `UNKNOWN_APP_PAGE` in the edge's variable;
Caddy placeholders such as `{http.request.host}` work, those that read the
edge's environment or files (`{$…}`, `{env.…}`, `{file.…}`) are refused.

These pages need the edge job of this release (it renders the new Consul
meta); an older edge ignores them and keeps proxying.

**Status pages** on their own domain are edge sites too: see
[Uptime and status pages](/guide/uptime#status-pages).

## Access control

Who may reach a service at all, checked at the edge before a request gets to the app.

### Access rules: redirects, IP allowlist, basic auth

A web service can ask the edge to do more than proxy to it (see also
[rate limiting](#rate-limiting)). In the UI: app →
Edit → a service → **Access**.

```json
"services": [{
  "name": "web", "port": 8080,
  "domains": ["shop.example.com"],
  "redirect_from": ["www.shop.example.com", "shop.example.org"],
  "allow_ips": ["203.0.113.0/24", "198.51.100.7"],
  "basic_auth": [{"user": "qa", "password": "a long password"}]
}]
```

- `redirect_from`: these domains answer with a permanent redirect (308) to
  the service's first domain, path and query kept. Each gets its own
  certificate. Up to 10.
- `allow_ips`: IP addresses or CIDR ranges (IPv4 or IPv6); a request from
  anywhere else gets `403 forbidden`, before any password prompt. Addresses
  are stored as ranges (`198.51.100.7` → `198.51.100.7/32`). Behind a CDN
  or load balancer, set [`TRUSTED_PROXIES`](#behind-a-cdn-or-load-balancer)
  so the rule checks the visitor's address, not the proxy's.
- `basic_auth`: users the browser asks for (up to 10). The password (8 to
  72 characters) is stored only as a bcrypt hash: `GET` returns
  `password_hash`, never the password. Sending a user back with its
  `password_hash`, or without a password, keeps it; the same password again
  (Terraform, `flotila.yaml`, a template's param) keeps the same hash, so
  the job does not change and a plan shows no change.

All three need a domain, and apply to every domain of the service. The rules
travel with the service's Consul registration (meta and tags), so they keep
working when the control plane is down, like the routes themselves.
Terraform: the same attributes on a `flotila_app` service (`password` is
sensitive).

### Sign-in with flotila

Internal tools (an admin panel, Grafana, a staging site) often need "only
our people", and basic auth means shared passwords. With `sign_in`, the
edge lets through only flotila users who can see the app's project, with
whatever sign-in they use for flotila: password with 2FA, passkeys or
[single sign-on](/guide/sign-in). In the UI: app → Edit → a service →
**Access** → **Sign in with flotila**.

```json
"services": [{
  "name": "web", "port": 3000,
  "domains": ["grafana.example.com"],
  "sign_in": {"teams": ["ops"], "users": ["ann"]}
}]
```

- `sign_in: {}` lets in every user with at least the viewer role in the
  project (account role, a [project binding](/guide/access) or a team's).
- `teams` and `users` narrow it: a user must also be in one of the teams
  or among the users. Admins always get through.
- The app gets the user's name in the `X-Flotila-User` request header
  (the edge removes any the client sends), so it can skip its own login.
- It cannot be combined with `basic_auth`, and needs a domain.

How it works: the edge asks the control plane about each request (Caddy's
`forward_auth` to `/_flotila/auth/check`). Without a valid cookie, a page
load goes to flotila's own domain (`/_flotila/auth/start`), which signs the
user in first when needed, then comes back to the app's domain with a
one-minute code (`/_flotila/auth/callback`) that becomes a cookie for that
domain. The cookie lasts 12 hours; a disabled user, a new password or role
ends it within 30 seconds. `/_flotila/auth/logout` on the app's domain
signs out of it. Requests other than GET get 401 instead of a redirect.

flotila needs to know its own address: the control plane's `domain`
(the edge passes it along), or `FLOTILA_PUBLIC_URL`. Unlike the other
access rules, this one needs the control plane at request time: while no
replica runs, the edge answers 503 for these services.

### Client certificates

A web service can let in only clients with a TLS certificate from your own
CA (mutual TLS): partners calling an API, devices, internal tools (app →
Edit → a service → **Client certificates**):

```json
"client_auth": {
  "mode": "require",
  "ca": "-----BEGIN CERTIFICATE-----\n…\n-----END CERTIFICATE-----\n"
}
```

- `ca`: the PEM certificates of the CAs that issue the client certificates
  (1 to 10, 32 KiB of PEM at most). Only CA certificates: each needs the
  basic constraint `CA:TRUE` (and, with a key usage, certificate signing),
  RSA keys of at least 2048 bits, and none may have expired when it is
  added. Keys, client certificates and text around the PEM are refused. They
  are stored once each, sorted, so the same set in another order is the same
  setting. To rotate a CA, add the new one next to the old one, move the
  clients over, then remove the old one.
- `mode`: `require` (default): the TLS handshake fails without a certificate
  that one of the CAs issued (and that has not expired), so nothing reaches
  the app. `verify_if_given`: the edge asks for a certificate and verifies
  one that is sent, but a client without one gets through too.

The app gets the verified certificate as request headers:

| Header | Value |
| --- | --- |
| `X-Client-Cert-Subject` | the subject, e.g. `CN=alice,O=Acme` |
| `X-Client-Cert-Issuer` | the issuer, e.g. `CN=Acme Clients CA` |
| `X-Client-Cert-Fingerprint` | the SHA-256 of the certificate (DER), hex |

The edge removes these headers from every request before it sets them
(also spelled with underscores, like `X_Client_Cert_Subject`, which
CGI-style servers read as the same header), so a client cannot send its
own. They are set only for a verified
certificate: with `verify_if_given`, a request without a certificate
arrives **without** them, and the app must check `X-Client-Cert-Subject`
itself on everything that needs a client certificate. Use `require` unless
the app has public parts.

Client certificates are part of the TLS handshake, which knows the host
but not the path, so they apply to whole domains:

- Every service on a domain ([several services on one
  domain](#several-services-on-one-domain)) needs the same `client_auth`
  (mode and CAs); a save that would make them differ is refused (422), in
  one app and across the apps of a project. To turn it on for a domain
  several apps share, take the domain off the other apps, save the first
  one with `client_auth`, then add the domain back to the others with the
  same setting (or give the whole domain to one app).
- A service's `redirect_from` domains, a sleeping service's waking page
  and status pages are not covered: they never reach the app.
- Once any site uses client certificates, the edge requires the TLS name
  (SNI) of every connection to match its `Host` header, so a connection
  opened for one domain cannot be reused for another that needs a
  certificate. Clients that send no SNI, or another name than the host,
  are refused.

An edge job from before client certificates would ignore them, so turning
them on is refused (422) until the edge is updated on the **Components**
page. If the edge cannot find a service's CAs (a save still on its way),
the service's routes answer `503` instead of going without a client
certificate. The CAs' expiry raises the
`cert_expiring` [alert](/guide/notifications#alerts) 14 days before the end
(and once expired: then no client certificate they issued is accepted).

- **Storage**: CA certificates are public; the app's record keeps the PEM
  (GET `/api/apps/{id}` returns it, with each CA's subject, issuer, expiry
  and fingerprint under `client_cas`). The edge reads them from the Nomad
  variable `nomad/jobs/flotila-edge/caddy/caddy`, one entry per CA set,
  60 KiB for the whole cluster. A save keeps the previous CA set there
  until the app's next save, so the instances still running while a new
  set deploys keep theirs (rotating a CA never answers `503`).
- The app page shows a *mTLS* chip with the CAs, and the Edge page's routes
  the mode. With an [uploaded certificate](#own-certificates) for the domain
  both apply.

A client certificate for testing, with OpenSSL:

```sh
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 365 \
  -subj "/CN=Acme Clients CA" -addext basicConstraints=critical,CA:TRUE \
  -addext keyUsage=critical,keyCertSign,cRLSign -keyout ca.key -out ca.pem
openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -subj "/CN=alice" \
  -keyout alice.key -out alice.csr
openssl x509 -req -in alice.csr -CA ca.pem -CAkey ca.key -days 90 \
  -extfile <(printf "extendedKeyUsage=clientAuth") -out alice.pem
curl --cert alice.pem --key alice.key https://api.example.com/
```

### Country rules

A web service can serve only some countries, or refuse some (app → Edit →
a service → **Edge** → Countries):

```json
"geo": {"allow": ["DE", "AT", "CH"]}
"geo": {"deny": ["RU", "BY"]}
```

- `allow` or `deny`, not both: ISO 3166-1 alpha-2 codes (`DE`, `US`;
  lower case is stored upper case), up to 100. Continents and other
  groupings are not accepted: list the countries.
- Clients refused get `403 forbidden` from the edge, after the IP
  allowlist and before the rate limit, basic auth and sign-in.
- The country is the client IP's in the edge's country database. Behind a
  CDN set [`TRUSTED_PROXIES`](#behind-a-cdn-or-load-balancer), or every
  visitor has the CDN's country.
- An address the database does not know (private ranges, new allocations)
  has no country: an `allow` list refuses it, a `deny` list serves it.
- The app page shows the rule as a chip, the Edge page's routes too.

**The country database.** Country rules need one. An admin turns it on with
one click on the Edge page (**Country database → Turn on**), or:

```sh
curl -X PUT https://admin.example.com/api/edge/settings -H "Authorization: Bearer $TOKEN" \
  -d '{"geo_db": "dbip"}'
```

- That is [DB-IP's IP to Country Lite](https://db-ip.com/db/download/ip-to-country-lite),
  free under CC BY 4.0: credit DB-IP where your service's users see it, e.g.
  on its privacy or about page.
- DB-IP publishes a new file every month and keeps the last two. flotila
  moves the edge to the new one between 2 and 5 h UTC: the edge nodes
  restart one at a time, so with a single edge node the sites are away for
  a few seconds. A database set by hand to a DB-IP URL is kept current too.
- **Another database**: **Use another database** on the Edge page, or
  `geo_db_url` (a MaxMind-format country database, `.mmdb` or `.mmdb.gz`,
  no archive) and `geo_db_sha256` (`sha256sum` of that file). MaxMind's
  GeoLite2-Country works under its license: download the `.tar.gz` with
  your license key, extract `GeoLite2-Country.mmdb` and host it yourself.
  flotila does not update such a file, and it must stay at its URL: the
  edge downloads it whenever its job changes or a node starts it.
- Saving downloads the file once to check it, then re-registers the edge job
  with it (`geo_db_url` and `geo_db_sha256` of `deploy/jobs/edge.nomad.hcl`);
  each edge node downloads it as a Nomad artifact, verified against the
  checksum, and restarts, one node at a time.
- Without a database a save that adds or changes country rules is refused.
  The database cannot be removed while services have rules; were it gone
  anyway (the edge job registered by hand without it), an `allow` list
  refuses everyone and a `deny` list nobody. The health check *Country
  database* fails then.
- The edge image needs the `caddy-maxmind-geolocation` module: edge image
  `2.11-7` and later (update the edge on the Components page; saving the
  database moves an edge that follows the release to it).

### Rate limiting

A web service can cap how many requests each client IP sends to its
domains (app → Edit → a service → **Access** → Rate limit):

```json
"rate_limit": {"requests": 100, "per": "1m", "paths": ["/api/*", "/login"]}
```

- `requests` per `per` (a window of whole seconds, `1s` to `24h`; `60s`
  is stored as `1m`), from 1 to 1,000,000.
- `paths` (optional, up to 10): only requests to these are counted and
  limited; Caddy path patterns: an exact path, or `*` at the start or the
  end (`/api/*`, `*.php`). Without `paths`, every request counts.
- Over the limit the edge answers `429 Too Many Requests` with
  `Retry-After` (seconds until the window lets the next one through),
  after the IP allowlist and before basic auth, so a password prompt cannot
  be hammered either.
- The client is the visitor's address: behind a CDN set
  [`TRUSTED_PROXIES`](#behind-a-cdn-or-load-balancer), or every visitor
  shares the CDN's few addresses and its limit.
- Each edge node counts on its own (a sliding window in its memory): with
  DNS spreading clients over 3 edge nodes, a client that switches between
  them gets up to 3 times the limit. A restart of the edge starts the
  counts over.

The Edge page's routes show the limit and how many requests to the domain
were answered `429` in the last hour (from the edge's metrics in the
autoscaler's Prometheus; the app's own 429 answers count too). The edge
image needs the `caddy-ratelimit` module: edge image `2.11-4` and later
(update the edge on the Components page).

### Web application firewall

A web service can have the edge filter its requests with the
[OWASP Core Rule Set](https://coreruleset.org/) (CRS) through
[Coraza](https://coraza.io/) (app → Edit → a service → **Access** → Web
application firewall):

```json
"waf": {"mode": "detect", "paranoia": 1, "exclude": [942100]}
```

- `mode`: `detect` only logs what the rules match; `block` answers
  `403 Forbidden` to a request whose anomaly score reaches the CRS
  threshold (5: one critical match). Start with `detect`, watch the
  matches for a few days of real traffic, exclude the rules that misfire
  for the app, then switch to `block`.
- `paranoia`: the CRS paranoia level, 1 (default) to 4. Higher levels add
  rules that catch more attacks and misfire more often on normal traffic.
- `exclude`: rule IDs (up to 100) removed for this service, e.g. `942100`
  when a field of the app legitimately holds SQL-like text.
- The WAF runs after the IP allowlist and the rate limit and before basic
  auth. Request bodies are checked up to 12.5 MB; a larger body (an
  upload) passes with its first part checked. Responses are not inspected,
  so streamed responses (server-sent events, live logs) stay streamed.
- Each service with a firewall loads the rule set into every edge node
  (about 20 MB of memory each; services with the same mode, paranoia and
  exclusions share one), and every request costs some CPU at the edge. The
  edge job reserves 256 MB: with many different settings, raise its
  `memory` in `deploy/jobs/edge.nomad.hcl`.

The Edge page lists what the WAF matched, read from the end of every edge
node's log: per domain the requests it **blocked**, the ones it **would
block** (detect mode) and the ones that matched a rule without reaching the
threshold, with each domain's most matched rules (the candidates for
`exclude`), and the newest 100 requests with their rules. The log is
Caddy's own on each node, so after an edge restart the list starts over.
The edge image needs the `coraza-caddy` module: edge image `2.11-5` and
later (update the edge on the Components page).

### CrowdSec

[CrowdSec](https://www.crowdsec.net/) bans addresses that scan for files,
probe for known vulnerabilities or brute-force logins, and the edge blocks
them (403) on every node. It is off by default; turn it on under
**Edge → CrowdSec** in the UI, or:

```sh
curl -X PUT https://admin.example.com/api/crowdsec -H "Authorization: Bearer $TOKEN" \
  -d '{"enabled":true,"community":true}'
```

What runs (namespace `flotila-system`, image `crowdsecurity/crowdsec`):

- `flotila-crowdsec`: CrowdSec's Local API, one instance, decisions in a
  database on its sticky disk, Consul service `flotila-crowdsec`.
- `flotila-crowdsec-agent`: an agent on every edge node. It reads the
  edge's access log from Docker (the Caddy containers' output) with the
  collections `crowdsecurity/caddy`, `crowdsecurity/http-cve` and
  `crowdsecurity/base-http-scenarios`, and reports to the Local API.
  Requests to the build registry's domain are left out: Docker's normal
  ones look like password guessing. One scenario is taken out,
  `http-admin-interface-probing`: it bans an address after three 403 or 404
  answers under paths like `/admin`, which an app's own admin page gives while
  you set it up. The nodes need Docker volumes enabled
  in the Nomad client (`bootstrap.sh` does that), as for central logs.
- The edge (image 2.11-3 or newer) gets the bouncer's key
  (`CROWDSEC_API_KEY` in `nomad/jobs/flotila-edge`) and, once the Local API
  is healthy in Consul, checks every request against the decisions (pulled
  every 15 seconds, so a check costs no round trip) and writes an access log
  for the agents. While the Local API is down the edge lets everything
  through: CrowdSec never takes the sites down.

Settings:

- `community` (default on): share what your edge bans with CrowdSec and
  block the addresses on the community blocklist (CrowdSec's Central API).
  Off: only your own agents' and admins' decisions.
- `enroll_key`: enroll the Local API in the
  [CrowdSec console](https://app.crowdsec.net) (Security Engines → Enroll)
  to see alerts and decisions there; `"-"` forgets the key. Needs
  `community`.

- `allow`: up to 20 addresses or ranges that are never blocked, **Never
  blocked** on the page, with **Add my address**. Saving the list lifts the
  bans on them, also a banned range that contains one. The list stays when
  CrowdSec moves to another node or is turned off and on.

The page lists the addresses blocked now (by the agents and by admins; the
community blocklist is not listed), with **Unblock**, and **Block an
address** bans an address or range by hand for a while. Bans by scenarios
last 4 hours (CrowdSec's default).

The client address: CrowdSec and the bouncer use the address the edge sees
as the client, so behind a CDN or load balancer set `TRUSTED_PROXIES`
([above](#behind-a-cdn-or-load-balancer)); otherwise the proxy's own
address would be banned. Private addresses are never banned (CrowdSec's
whitelist). The build registry's domain is left out, and so are flotila's own
UI requests (`/api/` and `/assets/` on its domain) except refused sign-ins, so
working in the UI does not look like a crawl. TCP and UDP services (`tcp_port`, `udp_port`) are not checked. The access log also
reaches [central logs](/guide/logs) (job `flotila-edge`).

Turning it off removes the edge's key first (the edge stops checking), then
stops both jobs; their decisions go with them.

## TCP and UDP services

Not everything is HTTP: a service can take a TCP or UDP port of the edge.

### TCP services

A service that does not speak HTTP (SSH for git, MQTT, a database you
connect to from outside) can be published as plain TCP: set its
`tcp_port`, or choose **TCP** as the service type in the app form.

```yaml
services:
  - name: mqtt
    port: 1883          # where the container listens
    tcp_port: 10883     # where every edge node listens
    allow_ips: [203.0.113.0/24]
```

- Ports are 10000-10999 (bootstrap.sh opens that range on edge nodes);
  each one belongs to a single service in the cluster.
- The edge forwards connections to the instances that pass a TCP check,
  without TLS: use the protocol's own (MQTT over TLS, `sslmode=require`).
- `allow_ips` closes connections from other addresses. Behind a TCP load
  balancer the edge sees the balancer's address, not the client's.
- No domains, basic auth or redirects; DNS for the edge nodes is enough
  (`mqtt.example.com` → the edge, then port 10883).
- Copies of an environment and pull request previews get the lowest free
  port.

Needs edge image 2.11-2 or newer (caddy-l4); `deploy/install.sh` updates it.

### UDP services

Game servers, DNS, WireGuard, syslog or a TURN server speak UDP: set the
service's `udp_port`, or give a UDP port in the app form (service type
**TCP / UDP**).

```yaml
services:
  - name: dns
    port: 53            # where the container listens (UDP, and TCP if it does)
    udp_port: 10053     # where every edge node listens for UDP
    tcp_port: 10054     # optional: the same service over TCP too
    allow_ips: [203.0.113.0/24]
```

- The range is the TCP services' 10000-10999 (bootstrap.sh opens it for
  UDP too), and one port belongs to one service whatever the protocol:
  `udp_port` cannot be a port another service, or the same one, holds as
  `tcp_port` (409 from another app, 422 within one).
- The edge sorts datagrams into flows by the client's address and port;
  each flow goes to one instance until it has been idle for 30 seconds,
  then its next datagram may go to another.
- Nomad cannot check UDP: a service with only a `udp_port` has no health
  check and counts as healthy while it runs. Give it a
  [`health`](/guide/concepts#health-checks) check of its own (a command,
  or `tcp` when it also listens on TCP) so that the edge and deploys
  wait for it to be ready. With a `tcp_port` as well, the TCP check is
  the default.
- `allow_ips` drops datagrams from other addresses. Behind a load
  balancer the edge sees the balancer's address.
- The app page and the Edge page show the port as `udp/:10053`; clones,
  environment copies and previews get the lowest free port.

Edge nodes behind a cloud firewall need the UDP range opened there too.

### Automatic edge ports

A fixed port collides when the same app is deployed twice (a template, a
second environment). `tcp_port: auto` and `udp_port: auto` ask the save
for the lowest free port of the range instead; the app's record keeps the
number it got, and saving `auto` again keeps it (unless another app has
taken it meanwhile). A plan of `flotila.yaml` shows the port the save
would give. In the app form, type `auto` into a public port field.

```yaml
services:
  - name: mqtt
    port: 1883
    tcp_port: auto      # 10000-10999, picked at save
```

Templates saved from an app turn its edge ports into `auto`.

### Extra ports

An app that listens on more than one port in one process (a web UI and
SMTP, a web page and an RTMP ingest, an app and its admin listener) keeps
one `port` for HTTP and lists the others as the service's `extra_ports`:

```yaml
services:
  - name: web
    port: 8025                  # HTTP, domains, the health check
    domains: [mail.example.com]
    extra_ports:
      - name: smtp              # inside the cluster only
        port: 1025
      - name: rtmp
        port: 1935
        tcp_port: auto          # also on every edge node (TCP)
```

<div v-pre>

- Each extra port is a Consul service of its own,
  `<app id>-<service>--<name>`: other apps reach it with the
  [service address references](/guide/env#references)
  `${{mail.web--smtp.HOSTPORT}}` (and `HOST`, `PORT`, `INTERNAL_URL`).
- `tcp_port` / `udp_port` publish it at the edge like a TCP or UDP
  service: the same range, and one port belongs to one service or extra
  port in the cluster. The service's `allow_ips` applies to them.
- No domain and no health check of their own: the service's check covers
  the task. The edge forwards to every running instance.
- Names: lowercase letters, digits and single dashes, at most 20
  characters, unique in the service; at most 10 extra ports; a port is
  neither the service's `port` nor another extra port's. The service needs
  a `port`.
- A repository config file (`source.config_path`) may list extra ports but
  not their `tcp_port`/`udp_port`, which belong to the environment.
- The app page shows them as chips, the Edge page lists published ones as
  `<service>--<name>`; clones and environment copies get the lowest free
  edge ports. The app form has them under the service's **Edge** group.

</div>

## In front of the edge

What sits between your users and the edge nodes: a CDN or a load balancer, and the DNS records that point at the nodes.

### Behind a CDN or load balancer

With Cloudflare (proxied DNS) or a cloud load balancer in front of the
edge, every request comes from the proxy's address. Tell the edge which
proxies to trust: on the Edge page (Settings), or in the same variable as
the DNS settings:

```sh
nomad var get nomad/jobs/flotila-edge   # keep the existing keys in the put below
nomad var put -force nomad/jobs/flotila-edge ... \
  TRUSTED_PROXIES='173.245.48.0/20 103.21.244.0/22 ...' \
  CLIENT_IP_HEADERS='CF-Connecting-IP X-Forwarded-For'
```

- `TRUSTED_PROXIES`: CIDR ranges (space or comma separated), or
  `private_ranges` for a load balancer on the private network. For
  Cloudflare use its published list (https://www.cloudflare.com/ips/) and
  update it when that changes.
- `CLIENT_IP_HEADERS` (optional): where the client address is, in order;
  default `X-Forwarded-For`.

Only requests from those ranges are believed; the forwarded chain is read
from the right (`trusted_proxies_strict`), so a client cannot spoof its
address by sending its own `X-Forwarded-For`. The visitor's address then
applies to `allow_ips`, and apps get it in `X-Forwarded-For`.

### Edge DNS

Every node with meta `flotila_edge=true` runs the edge, so any of them can
take the traffic. Edge DNS keeps A records with the public addresses of the
healthy ones, so a node that dies drops out of DNS without a floating IP or
a load balancer. The providers are Cloudflare, AWS Route 53, Hetzner DNS
and DigitalOcean.

Set it up under **Edge → Edge DNS** in the UI, or:

```sh
curl -X PUT https://admin.example.com/api/edge/dns -H "Authorization: Bearer $TOKEN" \
  -d '{"provider":"cloudflare","token":"<cloudflare token>","names":["edge.example.com","example.com"],"ttl":60}'
```

- `provider`: `cloudflare` (default), `route53`, `hetzner` or
  `digitalocean`.
- `names` (1-10): host names whose A records flotila owns. Point app
  domains at one with a CNAME (`shop.example.com CNAME edge.example.com`);
  an apex name (`example.com`) can be listed directly. Their zones must be
  at the provider.
- `token`, and `key_id` for Route 53: the credentials. flotila checks they
  can see a zone for every name before saving; the token is never shown
  again, and an empty one keeps the stored one (for the same provider and
  key).

| Provider | Credentials |
|---|---|
| Cloudflare | API token with **Zone:Read** and **DNS:Edit** on the zones |
| AWS Route 53 | `key_id` (access key ID) and `token` (secret access key) of an IAM user allowed `route53:ListHostedZonesByName`, `route53:ListResourceRecordSets` and `route53:ChangeResourceRecordSets` on the public hosted zones |
| Hetzner DNS | Hetzner Cloud API token (read & write) of the project that holds the zones (DNS in the Hetzner Console, not the old dns.hetzner.com) |
| DigitalOcean | API token with `domain:read` and `domain:update` (or full access) |

Route 53 and Hetzner keep a name's addresses as one record set: flotila
adds and removes addresses in it.
- `ttl`: 30-86400 seconds, default 60. Resolvers keep the old answer this
  long, so 60 lets a failed node drop out within about two minutes.
- `enabled: false` pauses updates; the records stay as they are.

Every 30 seconds one control-plane replica checks each edge node: ready and
not draining in Nomad, a running `flotila-edge` allocation on it, and its
public address answering on the edge's https port (443). The address comes
from node meta `flotila_public_ip`, which `bootstrap.sh` sets (`--public-ip`
behind NAT; on other clusters set it in the Nomad client's `meta`).

- A node leaves DNS after **2 failed checks in a row** (about a minute) and
  comes back after one good check.
- New addresses are added before old ones are removed.
- When no node is healthy the records are left as they are (never an empty
  answer, which would take every domain down); the status says so.
- The records are DNS only (Cloudflare: not proxied) and, where the
  provider has record comments (Cloudflare, Hetzner), carry
  `managed by flotila (edge DNS)`. Records of the same name that flotila
  did not create are replaced too: the name is flotila's. At Cloudflare,
  records that already had the right address get the `ttl` and lose the
  proxy; elsewhere they keep the TTL they had, so set it to 60 yourself
  before you hand a name over.
- Removing the edge DNS settings leaves the records in DNS.

With Cloudflare's proxy (orange cloud) in front instead, Cloudflare does the
failover itself only with its paid load balancing; edge DNS is for
DNS-only setups.
