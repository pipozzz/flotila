# flotila — design

A lightweight, HA-by-design PaaS on HashiCorp Nomad.

## Principles

1. **Nomad is the database.** All platform state (apps, domains, env, backup
   config) lives in Nomad Variables (`flotila/apps/<name>`), replicated by
   Nomad's Raft. No Postgres, no Redis for the control plane.
2. **The control plane is stateless and off the data path.** `flotila` is a
   single Go binary (API + embedded UI) that runs as a Nomad job with
   `count >= 2`. If every copy dies, running apps, routing, TLS and backups
   keep working; you just can't change anything until it comes back.
3. **Everything is a Nomad job.** Apps, the edge LB, builds, backups and
   cluster snapshots are plain Nomad jobs you can inspect with `nomad job status`.
   No hidden agents.
4. **HA by default.** App jobs get `count >= 2`, `distinct_hosts`/spread,
   rolling updates with canary + `auto_revert`. Single-instance is opt-in.

## Components

```
            floating IP / DNS RR / cloud LB
                     │
     ┌───────────────┼───────────────┐
  edge node A     edge node B     edge node C      ← Caddy, Nomad *system* job
     │  routes rendered by Nomad template from the Consul catalog (tag "flotila")
     ▼
  app allocs (service jobs, count>=2, spread across nodes)

  flotila API/UI (service job, count 2)  ──►  Nomad API  ──►  Nomad Variables (Raft)
  periodic jobs: nomad snapshot → S3, per-app DB/volume backups → S3 (restic)
```

### Edge / load balancer
- Caddy runs as a `system` job on nodes with `meta.flotila_edge = "true"`,
  ports 80/443 on the host network. Its admin API is a unix socket inside
  the container, not the default `localhost:2019`: in host networking that
  port is shared with any other Caddy on the node, and a template reload
  could load the edge's config into it.
- **Consul is required** (service discovery + cert storage). App services
  register with `provider = "consul"`; the Caddyfile is a Nomad `template`
  over the Consul catalog: every service tagged `flotila` with
  `flotila.domain=<host>` becomes a site with `reverse_proxy` to its
  **passing** instances only (Consul health-aware `service` lookup). A failing
  health check drops the instance from the edge in ~10 s without a restart of
  anything; routing never involves the control plane.
- **TLS in HA**: all Caddy instances share certificate storage in **Consul**
  (`caddy-tlsconsul`, image from `deploy/caddy/Dockerfile`), so exactly one
  node obtains each cert (Consul lock) and the others reuse it. Consul is
  Raft-replicated like Nomad: no single point of failure. Edge runs in host
  networking and talks to the local Consul agent. Upstream tlsconsul can't lock
  wildcard names (`*` is not a valid Consul key); our build patches it
  (`*` → `wildcard_`, pinned commit).
- **Access rules** (redirects, IP allowlist, basic auth) ride on the
  service's Consul registration like the domains: tag
  `flotila.redirect=<from> <to>`, meta `flotila_allow` and
  `flotila_auth_<n>` (`user base64(bcrypt)`). The edge template turns them
  into a `route` (allowlist → `basic_auth` → `reverse_proxy`, in that
  order) and redirect sites, so they need neither the control plane nor a
  secret store at request time. Only bcrypt hashes leave the API: catalog
  readers (with Consul ACLs: tokens with service read) see hashes, never
  passwords. Meta values are limited to 512 bytes, hence one key per user
  and a length cap on `allow_ips`. The allowlist matches Caddy's
  `client_ip`: the connecting address, or with `TRUSTED_PROXIES` (edge
  variable) the address forwarded by those proxies, read right to left
  (`trusted_proxies_strict`) so clients cannot spoof it.
- **Sign-in at the edge** (`sign_in`) is the one access rule that asks
  the control plane per request: meta `flotila_sso` turns on a Caddy
  `forward_auth` to `/_flotila/auth/check` on the control-plane
  upstreams (the same `range service "flotila"` as the waking page), which
  also passes the control plane's own domain (`X-Flotila-Admin`) for the
  redirect. Who may pass depends on users, teams and bindings, which only
  the control plane knows and which change without a deploy; copying them
  into meta would leak them to catalog readers and go stale. The cookie
  is per domain (a code minted on flotila's domain, traded on the app's,
  since a browser cookie cannot span unrelated domains) and stateless:
  user, domain, expiry and the user's session generation, HMAC-signed with
  a key derived from the session key, so no new secret and no record per
  sign-in. Checks are cached 30 s per replica (the edge asks on every
  request); the domain → service map is reloaded every 10 s. Without a
  running replica, those services answer 503 rather than open up.
- **Maintenance and error pages** ride the same way: meta
  `flotila_maint` (+ `flotila_maint_allow`) and `flotila_page_<code>`.
  The control plane escapes the message to HTML once (braces too, since
  Caddy expands `{placeholders}` in a response body: `{env.X}` would leak
  the edge's secrets) into one line without quotes, so the template only
  pastes it into a page of its own; the 512-byte meta limit is why
  messages are short text, not whole pages. The template reads the meta
  from every instance (`service "x|any"`), not only the passing ones, so
  the 503 page and maintenance work exactly when nothing is healthy.
  Switching maintenance is a service meta change, which Nomad applies in
  place: no instance restarts. Errors the app itself returns pass
  through: only the edge's own 502/503/504 (`handle_errors`, and the "no
  healthy instance" answer) are replaced. The page for unknown hosts is a
  whole HTML page, so it lives in the edge's variable
  (`UNKNOWN_APP_PAGE`, kept out of the edge's env) and goes into a
  Caddyfile heredoc; `{$…}`, `{env.…}`, `{file.…}` and the heredoc marker
  are refused.
- **Log alerts** (`log_match`) are a kind of alert whose observations are
  per rule (`observation.rule`): every rule has its own filter, so a rule
  must not match another rule's lines in the same scope. The filter comes
  from fields through the log search's `logFilter` (apps and databases
  only), never from LogsQL in the rule: rules are admin-only today, but a
  stored query would be the one place a user's LogsQL runs. One stats
  query per rule per alert check (20 s) instead of a stream: VictoriaLogs
  answers counts over a window cheaply, and the alert machinery already
  handles pending, firing, resolving and an unreachable source (unknown
  keys keep their state).
- **Uptime checks and status pages** run in the control plane, not in a
  job: a check is a small HTTP request or TCP dial, and the control plane
  already has the lease machinery to run each one exactly once. One lease
  for all checks (`flotila/uptime/lease`, 30 s) instead of one per check:
  fewer Raft writes, and the holder keeps the last run times in memory
  (on takeover it reads them back from the stored results). Results are
  one variable per check, capped (120 runs, 48 hourly and 90 daily sums)
  to stay under the 64 KiB variable limit; uptime percentages come from
  the sums, so 90 days cost the same as one. `check_down` is an ordinary
  alert kind (consecutive failures, observed from the stored state), so
  rules, scopes, channels and silences apply unchanged. Status pages are
  served by the control plane without authentication (only titles,
  states, uptime and incident text, cached 15 s); a page's own domain is
  an edge site from the edge variable (`STATUS_DOMAINS`) that rewrites
  every path to `/status/_domain/…` and proxies to the control plane's
  Consul service, which picks the page by the Host header, so the admin
  UI is not reachable on that domain. The edge renders it only when no
  app serves the domain (two sites for one host would break the reload).
- **Status page subscribers** are one variable each
  (`flotila/status-subs/<page>/<id>`), not a list in the page record: the
  page is capped at 56 KiB for incidents, and a subscriber list grows
  with visitors. Writes that should notify (incidents, maintenance) only
  queue a message in an outbox variable; one loop under a lease sends
  them, so an API request never waits on SMTP and two replicas never
  send twice. Component changes are diffs against a stored "seen" map,
  so a takeover does not re-announce. Email is double opt-in with a
  random token per subscriber (no HMAC to rotate), and the links in
  emails come from the page's domain or flotila's public URL, never the
  request's Host. Webhooks are added only by deployers: a public form
  that posts to any URL would make the control plane an SSRF tool.
  Maintenance windows live in the page record (a handful) with a `told`
  marker written by check-and-set before the message is queued, so each
  transition is announced once; checks of components in a window are
  skipped by the uptime loop and the `check_down` observation.
- **Status page branding** is values, never markup: a logo and favicon
  (upload or https URL), a `#rrggbb` accent, a theme, up to 5
  https/mailto links and a plain-text footer, all escaped by the page's
  template; the accent goes into CSS only after the regexp. Uploads live
  in their own variable per page and kind
  (`flotila/uptime/page-assets/<page>/<kind>`, base64 at most 48 KiB):
  two images would not fit next to the incidents in the 64 KiB page
  variable. The record keeps the type, size and hash; a PUT that sends
  the hash back keeps the upload, and the page links `logo?v=<hash>` so
  the image can be cached as immutable. An SVG is shown only as an
  `<img>` (scripts never run there) and the image route answers with
  `CSP: sandbox`, and on top of that SVGs with scripts, handlers or
  external references are refused. The page's CSP forbids scripts and
  allows images only from itself and the hosts of the image URLs.
- **Status page feeds and the widget** are built from the same cached
  public view as the page (one entry per incident with all its updates,
  not one per update: an incident stays one item in a reader, and its
  `updated` time moves). Entry ids are `tag:flotila.dev,2026:status/...`
  URIs, not page URLs, so a page that gains or changes its own domain
  does not show every entry again. The widget is a separate route with
  its own CSP: `frame-ancestors` lists the page's `embed_origins` (empty:
  `'none'`), while the full page stays `frame-ancestors 'none'` so it
  cannot be clickjacked (its subscribe form). Feeds and `badge.svg` show
  nothing the page does not.
- **Private status pages** keep their secrets (bcrypt hash, a
  generation, the feed token) in a variable of their own
  (`flotila/uptime/page-access/<page>`), not in the page's record, so no
  API response that returns the page (PUT, incidents, maintenance, list)
  can carry them; the record holds only `access` and the sign-in lists,
  and the secrets are written before a record names a private access
  (a missing secret fails closed). The cached view is shared, but the gate
  runs on every request before anything of it is written, and every
  response of a private page is `private, no-store` + `noindex` so nothing
  on the way keeps a copy (another replica may still serve the old
  public view for up to the cache's 15 s after a page turns private).
  Cookies are the edge sign-in's signed tickets with their own kinds and
  the page's name as the scope, so neither can stand in for the other;
  the password ticket carries the password's generation (a new password
  ends them), the user ticket the user's. A sign_in page on its own
  domain borrows the edge's one-minute code dance; on `/status/<page>`
  the session itself is enough. Feed readers and widgets cannot carry a
  cookie, hence one rotatable feed token per page, accepted only on the
  machine routes. Badge tokens of a private page show `private`: a
  badge's whole point is being shown to anyone.
- **Heartbeat checks** are the same records with `type: heartbeat`: the
  job pings `/ping/<token>` on any replica, so pings update the check's
  state with check-and-set (`UpdateCheckState`), and the lease holder of
  the uptime loop records a *missed* result once the interval plus grace
  passed (then once per interval), through the same check-and-set. A
  random token in the URL rather than the check's ID plus a signature:
  jobs only need `curl`, and rotation is a new token. Lookup by token
  scans the checks (a handful per cluster), compared in constant time.
- **DNS checks and JSON assertions** run on the control plane only. The
  edge probe stays curl in a shell loop (no flotila binary on the edge,
  no version coupling), and curl can neither resolve a chosen record type
  through a chosen server nor parse JSON; sending the body back to the
  control plane would cost a request body per run per node. So putCheck
  refuses edge `locations` for both instead of silently running half the
  check. The lookup goes through Go's `net.Resolver` (a custom `Dial` for
  `resolver`), behind the package variable `dnsLookup` so unit tests need
  no network. The JSON path is a tiny dot evaluator (keys, array
  indices) rather than JSONPath/JMESPath: five assertions on a health
  endpoint need no library, and a string value also matches the number or
  boolean written the same way because the form sends text.
- **Multi-step HTTP checks** (`http-steps`) reuse the HTTP check's
  request and judgement (`doHTTP`) per step with one client and cookie
  jar, so a step behaves exactly like an http check. Templating is only
  `{{name}}` of values earlier steps captured, checked when the check is
  saved (a typo fails the PUT, not every run); a template language would
  let a check's text do more than fill in a token. Secret header values
  and bodies live in the check's own record like a heartbeat's token and
  follow the notification channels' write-only rule (empty on PUT keeps
  the stored value, matched by step position and header name): no
  separate secrets variable, as only the control plane reads checks.
  Errors drop the request URL (`url.Error.Err`) because an expanded URL
  can hold a captured token. Control plane only, like JSON assertions.
- **Uptime checks from the edge** run in a group of the edge job, not in
  per-round batch jobs (too slow for 30 s intervals) nor in Caddy's group
  (a crashing probe would restart the allocation that routes traffic).
  The probe is curl in a shell loop (an image flotila already uses, so the
  edge job does not follow the control plane's version): it pulls the
  node's checks from the control plane every minute and posts what curl
  saw (exit code, status, times, keyword found), and the control plane
  judges it with the same `judgeHTTP` as its own runs, so expect and
  keyword rules live in Go once. Talking to the control plane rather than
  writing variables: the edge's workload identity can only read its own
  `nomad/jobs/flotila-edge/*`. The token is one shared secret in the probe
  group's variable (not the edge's, whose change would restart Caddy),
  written by the control plane on the first edge check; a per-node token
  would add nothing, as any edge node already holds the edge's secrets.
  Results are one variable per check and node
  (`flotila/uptime/edge/<check>/<node>`), each capped like the control
  plane's, and written with check-and-set since any replica takes a
  report. `down_when` counts only locations with a current result, so a
  node leaving the edge does not hold a check down; the failures in a
  row are those of the location that tipped the verdict, so `check_down`
  thresholds keep their meaning with one location.
- **Certificates of uptime checks** are verified by the check itself, not
  by Go's handshake: the TLS config skips the built-in verification and a
  `VerifyConnection` callback verifies the chain and the name of the host
  being requested (an IP target has no SNI, so `ServerName` would be
  empty), then fails the handshake unless the check has `ignore_tls`. That
  way an expired or self-signed certificate is still seen and recorded,
  and the reason reads like a person wrote it. Only the latest certificate
  is kept, on the check's state (results stay small). `cert_expiring` puts
  the certificate's fingerprint into the alert key, so the ordinary
  pending/firing state does the "once per certificate" without a record
  of its own: a renewal changes the key and resolves the old alert. The
  edge probe keeps one curl line format; certificate details would need
  curl's multi-line `%{certs}` per run, so the edge only verifies (and
  `ignore_tls` reaches it as the list's type `http-insecure`, which older
  probes treat as `http`).
- **MCP for AI agents** (`POST /api/mcp`) is a thin layer over the API,
  not a second one: each tool sends a request through the API's own routes
  with the caller's Authorization header, so need(...) does the role,
  project scope, read-only guard and audit, and a tool cannot do what its
  token could not do with curl. JSON-RPC is implemented in place (a
  handful of methods) instead of an SDK dependency; answers are plain JSON
  without the optional event stream or sessions, which keeps any replica
  able to serve any message. A context value marks tool requests so the
  audit says `via …+mcp`; it cannot come from outside.
- **Event log and webhooks**: the log is numbered segments of 50 events
  in Nomad Variables (`flotila/events/seg/<n>`, 200 kept): event `seq`
  lives in segment `(seq-1)/50`, so a cursor needs no index, and an append
  is one check-and-set write of the newest segment, which assigns the
  numbers (no counter to reserve and then leave a gap for readers to skip
  past). `audit` events are queued per replica and appended in batches
  off the request path; everything else comes from the notify loop after
  its claim, so each deploy or alert is logged once. Webhooks are per
  project with a cursor each (`flotila/webhooks/state/<id>`), delivered by
  the lease holder in order with backoff: a failing receiver delays only
  its own webhook, and at-least-once with a stable `X-Flotila-Delivery`
  (the seq) is simpler than exactly-once across replicas. Signatures
  follow the common `t=…,v1=HMAC(t.body)` form so receivers can reject
  replays. Webhooks are admin-only: their URL is where a project's audit
  trail goes.
- **Audit hash chain**: each event stores `prev` (the hash of event
  `seq-1`) and `hash` (SHA-256 over its JSON without `hash`), computed in
  the same check-and-set append that numbers it. A new segment reads the
  last hash of the segment before. The chain runs across segments in `seq`
  order rather than per day: a cursor, an export or a webhook consumer
  then checks any range the same way. Times are stored in UTC without the
  monotonic clock so a JSON round trip hashes the same. Verification skips
  segments dropped by retention, and reports a gap inside the kept range as
  a break. It is a plain hash, not an HMAC: a key would have to live
  somewhere flotila (and so whoever has its Nomad access) can read. A
  chain only proves anything against a copy outside, so the design leans
  on export (JSON lines with the chain) and webhooks to put the hashes
  elsewhere, instead of pretending a self-held key is a protection.
- **Audit log streaming** (`server/auditstream.go`, `server/auditsinks.go`):
  sinks are cluster-wide and admin-only (they carry every project's audit
  trail) and reuse the webhook model (a cursor per sink, one lease holder)
  instead of a collector job: the control plane already reads the log,
  and a sink is then off the write path by construction (it only reads
  stored segments, so a dead SIEM delays itself, never `emit`). The
  cursor moves only after the sink accepted a batch: at-least-once, with
  duplicates after a crash documented and dedupable by `seq` rather than
  exactly-once machinery. S3 objects are named by the hour and the
  `seq` of their first event, and a batch never spans an hour, so a
  retry starts at the same event and overwrites its object. A failing
  sink is retried forever (audit events are never given up, unlike
  webhooks); what is lost is what retention drops first, counted and
  alerted instead of silently skipped: the stream reads the log from the
  leader with `store.EventsAfterStrict`, which never reads across a gap
  in the numbers (also when a segment is dropped during a round). The events go out exactly as
  stored, with `prev`/`hash`, so the receiver checks completeness
  without trusting flotila. Credentials live in a separate item of the
  sink's variable, so the record type that the API returns cannot carry
  them. Syslog verifies TLS by default and plain TCP is allowed but
  flagged; outbound dials refuse loopback/link-local/multicast addresses
  at connect time (after DNS) because sinks point at internal networks
  where a private-address ban would make them useless.

- **Outbound requests to addresses users give** go through one guard,
  `internal/netguard`, instead of a check per feature. The address is
  checked where the connection is made: the guard resolves the name
  itself, checks every address, dials the checked one, and the
  `net.Dialer`'s `Control` checks the socket address again. A check of the
  URL when it is saved is only for a quick 422: names resolve differently
  later (DNS rebinding) and each redirect hop dials anew, so both are
  caught at connect time. Loopback, link-local, cloud metadata and
  Nomad's/Consul's ports are refused for every caller; private networks
  split the callers by who sets the address: an admin's integrations
  (channels, sinks, SSO, Git, registries, backup storage) and a project's
  secret stores live on the private network by design and may reach it,
  while what deployers, users or a project's admin point anywhere
  (webhooks, checks, contacts, GitOps URLs, log drains) needs a cluster
  admin's opt-in per kind in `flotila/outbound-policy`, read at each
  connection (cached 30 s, unread = refused). A guarded client ignores
  `HTTP(S)_PROXY`: through a proxy the guard would only see the proxy.
  Internal addresses flotila takes from Nomad and Consul (VictoriaLogs,
  Prometheus, allocations) are not user input and stay unguarded; what a
  job does on a node (edge probes, database imports, log drains through
  the collector) is checked when saved only. Tests reach their fakes on
  127.0.0.1 through `AllowLoopbackForTests`, set from `_test.go` files,
  so a production binary cannot turn it on. Upgrades must not break what
  worked: migration 3 fills the policy record once (only while it is
  missing) with the kinds whose stored targets already name a private
  address or a name resolving to one, and writes it even with none, so a
  fresh cluster ends with nothing allowed and a rerun changes nothing.

- **Components** are a fixed list in the control plane (job ID, namespace,
  what needs it), not discovered from job meta: the page must also show
  what is missing, and older installs did not tag their jobs. Health
  counts only allocations of the current job version, so a rollout in
  progress shows as degraded rather than healthy. Removing purges the job
  but keeps its variable, so a reinstall needs no settings again.
  Installing runs the same HCL files install.sh does, built into the
  binary (`deploy/embed.go`) and parsed by Nomad with the form's values
  as a variables file: one spec, not a second copy rendered in Go, and a
  release's control plane installs that release's components. A Nomad
  plan before registering shows the diff. Credentials stay in the jobs'
  variables and out of the form; ACL policies of components are not
  created by the control plane, which cannot write policies.
- **The Raft snapshot job lives in `flotila-ops`, out of the control
  plane's reach** (#578). Its identity may save a snapshot, and a
  snapshot is the whole cluster (variables, ACL tokens), so whoever can
  register, exec into or read the variables of that job has the cluster.
  The control plane writes in `flotila-system` (backup jobs, builds), so
  the job moved to a namespace where its policy grants only `list-jobs`/
  `read-job` (the Components page). Nomad 2.0 split `snapshot-save` out of
  management, so the job uses its workload identity and no token is
  stored at all: policy `flotila-snapshot` (`snapshot-save`) bound to the
  task that saves, `flotila-snapshot-repo` (the repository settings) to
  the one that uploads, so neither has both; on older Nomad
  install.sh keeps a management token in the job's variable in
  `flotila-ops`. A systemd timer on the servers with a root-only token
  file was the alternative: it keeps working without Nomad's scheduler,
  but every server would need the token and restic, and the Components
  page, failure events and key rotation's drain could not see its runs.
  It reads the repository settings across namespaces (`nomadVar
  "nomad/jobs@flotila-system"`, granted by its policy) instead of a copy
  in `flotila-ops`, which the control plane could not keep in step with
  repository changes and key rotations; only the RESTIC_*/AWS_* items are
  rendered, so nothing else the control plane writes there reaches the
  task. The token-holding task gets no template input from
  `flotila-system`. Moving is in install.sh (bootstrap.sh runs it), so
  re-running either migrates: install in `flotila-ops`, then stop and
  purge the old job and delete its token variable; exact job ID checks,
  because Nomad's CLI matches IDs by prefix (`flotila-snapshots-*`).
- **Raft snapshots are encrypted to an operator key before restic stores
  them** (#590). A snapshot holds Nomad's ACL tokens, and the repository
  is the same one the database backups use, whose password the control
  plane holds (it writes the backup jobs): with only restic's encryption,
  whoever controls the control plane could read a snapshot and get a
  management token. Each snapshot is therefore also encrypted with age
  (X25519) to a recipient, the public half of a key pair whose private
  half (the identity) only the operator keeps, outside the cluster. One
  repository stays (a second one just for snapshots would be another set
  of credentials to keep and rotate). The recipient is a job variable of
  `flotila-snapshot`, rendered into its env and meta (`flotila.encryption`,
  `flotila.recipient`): the control plane can read it (Components page,
  health check `snapshots`) but cannot change it, because it cannot
  register jobs in `flotila-ops`; it is public anyway. bootstrap.sh makes
  the pair once (`flotila snapshot keygen` from the release's image, so no
  extra binary to pin and verify; the file is age-keygen's format, so the
  `age` CLI decrypts too), writes the identity root-only to
  `/etc/flotila/snapshot-key-<time>.txt` and prints it once with a request
  to move it off; re-runs, install.sh and a restored cluster keep the
  installed job's recipient, `--snapshot-recipient age1…` brings the
  operator's own and `new` rotates (older snapshots keep needing the older
  identity). The encryption runs in the job: a prestart task with the
  flotila image (distroless, no shell) copies its static binary into the
  alloc directory, restic's task encrypts the snapshot in place before
  `restic backup`, so the stored path stays `/alloc/data/nomad.snap` and a
  restore tells new from old by the age header (older snapshots restore
  as before). Encrypted snapshots do not deduplicate in restic; Raft
  snapshots are small and kept 48 hourly + 30 daily, so that is accepted.
- **Rendered jobs never reach the host from user input**: a unit test
  walks every job kind with a hostile app and every database kind and
  refuses privileged mode, capabilities, devices, host namespaces,
  security options, absolute bind mounts and platform host volumes outside
  a short allow list with reasons. The old app backup kind `volume` (a
  host path) is the one user-shaped bind: only a global admin sets or
  changes its path.
- **No bind mounts on the nodes** (#589): bootstrap.sh sets the Docker
  plugin's `volumes.enabled = false` unless `--host-binds`, so a stolen
  job-registering token cannot mount `/`. What the platform needs comes as
  Nomad host volumes the control plane's ACL policy names: aliases made by
  the `flotila-alias` dynamic host volume plugin (a volume whose directory
  is another volume's, or the volumes directory: no copy, no claim on the
  service's volume, which keeps its single-writer claim; volumes cannot be
  shared across namespaces and their capabilities cannot change while
  claimed, so claiming the service volume itself was out), and the static
  `flotila-docker` with the Docker socket hard-linked into a directory (a
  host volume is a directory; a oneshot unit tied to docker.socket links it
  again). Snapshot paths stay `/data/<service>/<volume>` (the alias is
  mounted there), so old snapshots restore and retention groups stay the
  same. Nodes not set up again keep bind mounts: volume jobs choose per
  node from the plugin attribute (the re-render loop runs again when the
  set of such nodes changes), system jobs have a group per mode chosen by
  the node meta `flotila_docker_volume`. CrowdSec's jobs are in the
  re-render too (they were registered only by the setting's PUT, so an
  upgraded cluster kept agents with only the bind group, #639). When a
  node's meta flips, Nomad places the new group there but does not stop
  the old group's allocation (constraints are checked again only for a
  new job version), so two collectors would store every line twice: the
  re-render tick stops an allocation of the other mode on a node that
  already runs its own (`server/socketgroups.go`). A new alias right
  after the node's client restarted stays pending for seconds, so
  `ensureAlias` waits up to 30 s (else the backup stayed bound for the
  30-minute retry and failed).
  An update is installing this release's file again: a component is
  behind when its job's images differ from those of the file parsed with
  its current values (parsing is cached per file and values, the page
  polls). Image variables move to the new default only when they followed
  the installing release's default (stored with the values) or, for a
  hand install, the same repository; values come from the stored ones,
  else from the job submission Nomad keeps (flotila registers with a
  submission too). No separate version catalogue: the release is the
  catalogue.
- **Image scanning** runs Trivy in a batch job in `flotila-system`, not in
  the control plane: Trivy is a large binary with its own database, and a
  scan pulls whole images, which belongs on a client node with disk. One
  job scans up to 10 images so the vulnerability database is downloaded
  once per job, not per image; one lease holder (`flotila/scans/lease`)
  starts at most one job at a time and keeps it in `flotila/scans/state`
  (check-and-set), so a crashed replica's job is collected by the next.
  The job prints a line format with counts and the 150 most severe
  findings per image, read back from its log like restore drills, so no
  storage or callback is needed. Results are per image, not per app
  (`flotila/scans/images/<sha256 prefix>`): apps with the same image share
  one scan, and a result survives the app for 30 days, so rolling back to
  an earlier image still finds it. Trivy pulls from the registry with
  credentials copied into the job's own variable only for the run (no
  Docker socket in the job). The deploy policy checks only stored results:
  blocking unscanned images would make every new tag wait for a scan, and
  a scan needs the image pushed anyway.
- **SBOMs** come from the same Trivy run (`--list-all-pkgs`, package lines
  in the log), not from the build: images deployed by tag (not built by
  flotila) get one too, and there is one tool and one pull per image. The
  packages are stored apart from the scan result (gzipped JSON in
  `flotila/scans/sbom/<hash>`, cut to fit a variable) because the Security
  page lists every result; CycloneDX is rendered on download from that
  list rather than stored, so the stored format stays small and ours.
- **License policy** (`app/license.go`, `server/licenses.go`): license
  rules are part of the guardrail policies, not a scanning setting, so they
  get environments, deny/warn and the global/project split for free. They
  are checked only when an image is new to an app (putApp, prepareBuild),
  unlike the other rules that run on every save: a license changes only
  with the image, and a rule added later must not block an env change or a
  secret rotation; what breaks it now is listed instead. An image without
  an SBOM warns by default (`missing: warn`): scans run after the deploy,
  so denying would hold every new tag; `missing: deny` exists for image
  apps (the refused image is queued for a scan, which also scans images
  no app runs yet when asked for), but builds only warn, as a build
  deploys before any scan sees it. Identifiers match by SPDX's
  equivalences (case, `X+` = `X-or-later`, bare GNU ids = `-only`).
  Package licenses are parsed as SPDX expressions with a small parser
  (OR: any alternative, AND: every part, WITH counts as the license); a
  text that is not one counts as `unknown`, so it can be denied rather
  than silently pass. The CSV export quotes formula-like cells, as the
  package data comes from whoever built the image.
- **Node pool policy** (`node_pools` in `app/policy.go`): a guardrail
  rule rather than an ACL on pools, so it gets environments, deny/warn,
  plan and the violations list for free. A policy is checked on its own,
  so a project's policy (its admins') only narrows the global ones; the
  global list scopes a policy by `projects` (`!name` excludes) and
  `{project}` in a pattern, so one global policy reserves a pool per
  project without listing every project. `default` is a pool like any
  other (no placement = `default`, `prefer` = the pool and `default`) and
  the app's one-off jobs count with the pool `render.batchPool` gives
  them (`App.BatchPool`), since they run there.
- **The Edge page** reads no Consul: the control plane's ACL is Nomad
  only, and giving it Consul KV access (where the certificates and their
  private keys live) for a status page is the wrong trade. Routes come
  from the app records the edge's catalog is built from; certificates are
  checked from the outside, a TLS handshake per domain against one healthy
  edge node with the domain as SNI, which is also what a visitor sees (a
  certificate that is in Consul but not served would not help). Why one is
  missing comes from Caddy's own log of that node (JSON lines of the `tls`
  loggers), read through Nomad. Results are cached for 2 minutes and one
  check runs at a time.
- **Domain verification** (`flotila/domain-settings`, claims in
  `flotila/domain-claims/<project>`) is enforced where names enter the
  system, putApp (domains and `redirect_from`) and putProject
  (`*.<previews.domain>`), not in the edge: every path that writes an app
  (UI, API, apply, GitOps, repository config, templates, previews) goes
  through putApp, so the edge's template and its ACME requests only ever see
  proven names and need no second copy of the rule. The proof is a TXT
  record `_flotila-challenge.<domain>` with a random value per claim,
  looked up once from the control plane when the user presses Verify. It is
  not polled: a TXT name holds several values, so per-claim values let two
  claims (and two projects racing for one name) prove independently, and a
  one-time proof is what other platforms ask for too. Wildcards are proven at
  their apex because `_flotila-challenge.*.example.com` cannot be created in
  most DNS providers. Ownership is the most specific verified claim (an
  exact name beats a wildcard, a longer wildcard a shorter one), which
  lets a zone's owner delegate one subdomain to another project without a
  separate grant. Turning it on writes grandfathered exact claims for the
  names in use, and putApp always lets an app keep the names it already
  has, so switching it on never stops a running site; a claim an app's
  names depend on cannot be deleted while verification is on. Off by
  default: a single-team cluster gains nothing from it.
- **The apps domain** (`flotila/apps-domain`, #602) gives every web
  service a working URL, `<name>-<env>-<project>.<apps domain>`, from one
  wildcard DNS record the admin creates once. Certificates stay per name
  through the edge's normal ACME HTTP challenge: a wildcard certificate
  would need DNS credentials at the edge and a DNS challenge, while the
  per-name ones are issued in seconds by the path every domain already
  takes, so nothing in the edge changes. The names belong to the cluster
  rather than a project: they skip the TXT claims (no project could prove
  them anyway, the zone is the cluster's), claims under the apps domain
  are refused, and uniqueness is the route check every domain has (first
  app wins, other projects get a 422). The label is generated from the
  ID's parts so a person can read it; over 63 characters it is cut and
  ends with a hash of the whole name, and a label someone typed by hand
  for another app makes the generator use a hash of the app's ID, so
  `"auto"` always resolves to the same name for the same app. Only one
  label below the apps domain is allowed because the wildcard record
  covers no deeper names. The name is filled in where an app is made
  (the form, templates, `flotila init`, `"auto"` in the API), not
  invented at deploy time: it is stored in the app like any domain, so
  export, plans, previews and the edge need no special case.
- **TCP services** (a service's `tcp_port`) use caddy-l4 in the same edge:
  tag `flotila.tcp=<port>` and a TCP health check instead of the HTTP one;
  the template renders a global `layer4` block with a listener per port,
  `proxy` to the passing instances, `remote_ip` for `allow_ips` (no
  forwarded address in TCP). The block appears only when such a service
  exists, so an edge on an older image breaks only when one is created.
  Ports are a fixed range (10000-10999) that bootstrap.sh opens on edge
  nodes: below Nomad's dynamic ports, so the edge (host network) never
  competes with allocations for them, and the firewall stays static. The
  API keeps ports unique (409); the template still takes the first service
  of a port twice, because a duplicate listener would stop the whole edge.
  Environment copies and previews get the lowest free port, as they get
  their own domains.
- **UDP services** (a service's `udp_port`) are the same caddy-l4 block with
  `udp/:<port>` listeners and `udp/<address>:<port>` upstreams (tag
  `flotila.udp=<port>`): caddy-l4 sorts datagrams into flows per client
  address, each flow proxied to one passing instance until idle (30 s).
  TCP and UDP share one port range and one uniqueness map (a port belongs
  to one service whatever its protocol, so a port number on the Edge page
  or in a 409 always means one thing). Nomad and Consul cannot check UDP,
  so a UDP-only service registers without a check unless it has its own
  `health` (a command, or TCP when it also listens on TCP): healthy while
  it runs, which is what the edge and a deploy then go by. Nothing else
  changes on the nodes: the edge runs on the host network, Nomad's
  Docker driver publishes a task's ports for both TCP and UDP, and
  bootstrap.sh opens the range for UDP as well.
- **Extra ports** (a service's `extra_ports`, #659): more ports of the
  same app task, for images that listen on two ports in one process
  (Mailpit's SMTP, Owncast's RTMP). Running the image twice as two
  services would split state and double the memory; giving a service a
  list of ports instead of one would touch every HTTP feature that means
  "the port". So `port` stays the HTTP port (domains, health check, edge
  features) and each extra port is a dynamic port of the group (label
  `x_<name>`, Nomad labels take no dashes) with its own Consul service
  `<app id>-<svc>--<name>` and no check: Consul then counts its instances
  as passing while the task runs, and the service's own check is what
  restarts or fails a deploy. `--` cannot occur in a service name, so the
  name never meets another service's, and the reference syntax needed no
  change: `${{app.svc--name.HOSTPORT}}` is the service segment
  `svc--name`, split by the resolver. An extra port with a `tcp_port` or
  `udp_port` gets the edge's tags on its own Consul service, so the
  layer4 block needed no change; its ports join the one uniqueness map
  through `Service.EdgePorts`.
- **`tcp_port: auto`**: a template cannot know a free port, and a fixed one
  collides on its second deploy. `app.EdgePortNum` reads `"auto"` as -1;
  putApp (and plans, like `domains: [auto]`) replaces it before Validate
  with the port the same setting (service, extra port, protocol) had in
  the stored record, else the lowest free one. The record never keeps
  `auto`, so the edge, exports and Terraform see numbers only. Two saves
  racing for one port still meet `checkTCPPorts`' 409, as with fixed ports.
- **DNS-01, any provider** (settings in Nomad variable `nomad/jobs/flotila-edge`):
  - `ACME_DNS` – default provider for all sites, e.g. `cloudflare {env.CF_API_TOKEN}`
  - `DNS_ZONES` – per-zone override, one `zone=provider config` per line;
    first suffix match wins, e.g. `firma.sk=route53`, `example.org=digitalocean {env.DO_AUTH_TOKEN}`
  - `WILDCARDS` – e.g. `*.apps.example.com`; one wildcard cert covers every app below it
  - every other key (tokens: `CF_API_TOKEN`, `AWS_*`, `DO_AUTH_TOKEN`, …) is
    exported as env to Caddy only – secrets never land in the Caddyfile
  - `CF_API_TOKEN` alone (no `ACME_DNS`) = Cloudflare shortcut
  - New provider = add `github.com/caddy-dns/<name>` to the `DNS_MODULES`
    build arg and rebuild; built in: cloudflare, route53, digitalocean, hetzner.
- Consul ACLs: the edge reads `CONSUL_HTTP_TOKEN` from `nomad/jobs/flotila-edge`
  (bootstrap.sh creates it: `key:write` on `flotila/caddytls/`, `session:write`
  for locks, reads of agent, nodes and services).
- Dead upstreams: `dial_timeout 1s` + `lb_try_duration` retries, so a crashed
  node costs at most one slow request per 30 s instead of every Nth request.
- Frontend failover: edge DNS (`server/edgedns.go`, `internal/edgedns`):
  the control plane keeps A records (Cloudflare, Route 53, Hetzner,
  DigitalOcean behind one small interface; Route 53 and Hetzner keep a
  name's addresses as one record set, rewritten per change; Route 53 is
  signed with our own SigV4, `internal/sigv4`, no AWS SDK) with the public addresses
  (node meta `flotila_public_ip`) of the healthy edge nodes: ready, a
  running edge alloc, a TCP answer on the https port. Lease-based loop every
  30 s; a node leaves after 2 failed checks; adds before removes; with no
  healthy node the records stay (an empty answer is worse than a stale
  one). DNS round robin, so clients retry another address and TTL bounds
  the failover time. Alternatives left to the user: keepalived VIP,
  floating IP, provider LB.
- Managed DNS records of app domains (`server/manageddns.go`,
  `edgedns.Reconcile`): per project opt-in, A records with the addresses
  edge DNS has in DNS (not its names as CNAME targets: an apex cannot be a
  CNAME and not every provider flattens), through edge DNS's credentials
  (no second secret). Ownership is a list, not a guess: the record IDs and
  addresses flotila created, kept in `flotila/dns-records/<project>`; the
  providers' comments are only for humans. A name with any other A record
  is never touched (conflict + alert), so flotila cannot hijack or delete
  what someone else made, even on a name the project owns. Only names
  proven by a TXT claim (grandfathered claims excluded, the project the
  sole owner, no other project's app on it) are managed, so a project
  cannot point a name it does not control. Records are deleted when a name
  is unwanted on two passes in a row (a bad read never deletes); the trash
  keeps them (restore must work, the names stay reserved), purge removes
  them. Removals run before additions in a pass, so a name moving between
  projects frees first. A provider's 429 pauses the whole loop with a
  doubling backoff kept per replica.

### CrowdSec at the edge
`server/crowdsec.go`, `internal/crowdsec` (LAPI client as the machine),
`render/crowdsec.go`. One Local API job (decisions on its sticky disk;
machine and bouncer registered by the image from env: `AGENT_PASSWORD`,
`BOUNCER_KEY_edge`, written by the control plane into the job's own
variable) and a system job of agents on the edge nodes that read the Caddy
containers' output through the Docker socket (no shared log files, so no
host paths in the edge job). The bouncer is compiled into the edge image
and pulls decisions in stream mode (no per-request LAPI call). The edge
template enables it, and the access log, only while the LAPI is healthy in
Consul, so a dead LAPI never blocks traffic or Caddy's start. Off: edge key
first, then the jobs. The control plane lists decisions through
`/v1/alerts?has_active_decision=true&include_capi=false` (the community
blocklist would be thousands of rows) and bans with an alert of origin
`flotila`. Enabling refuses an edge image older than 2.11-3: the env change
restarts Caddy, which would not start with an unknown directive.

### GitHub App connections
`server/github.go`, `internal/github`. Created from a manifest (no keys to
copy): the browser posts it to GitHub, GitHub redirects back with a code
that flotila trades for the private key and webhook secret (stored in
`flotila/github/apps/<name>`). The callback has no session (the cookie is
SameSite=Strict and GitHub's redirect is cross-site); a one-time random
state started by an admin, valid an hour, authenticates it. Installations
are read live (app JWT), not stored. A build of a `source.github` app gets
an installation token restricted to its repository and `contents: read`
(about an hour) in the build job's variable, and its ref resolved to a
commit, so the build and the commit status refer to the same commit. One
webhook per connection routes push events to the apps following the branch
and pull_request events to previews (once per project). The reconciler
reports each app's newest build as a commit status; a check-and-set record
in `flotila/github/reports/<app>` keeps replicas from repeating it.
"Deployed" waits for the job's Nomad deployment (*Rolling out* while it
runs, *Deploy failed* when it fails), not just for the new image being
submitted. The same transitions drive a GitHub deployment per build (its
ID in `flotila/github/deployments/<app>`): created at the first deploy
state, then in_progress, success or failure, so GitHub's Environments page
is fed by what flotila already tracks instead of a second loop. The
deployments permission is asked for with its own token request, so an app
installed before flotila asked for it keeps its commit statuses and only
loses the deployments. GitLab and Gitea have their own deployment models
(and none in Gitea's API to speak of); they keep commit statuses.

### Git connections (GitLab, Gitea/Forgejo)
`server/gitconns.go`, `internal/gitforge` (fake: `gitforge/forgetest`). An
access token per instance in `flotila/git/connections/<name>` (with a
generated webhook secret), checked on save. Neither forge has GitHub's
app model with per-repository short-lived tokens, so builds clone with the
connection's token (`GIT_USER`/`GIT_TOKEN` in the build job's variable:
`oauth2` for GitLab, the token owner's login for Gitea) and the docs say to
use a token of a user that sees only what flotila builds. There is no
installation to receive events, so saving a `source.git` app adds a
repository webhook (`/hooks/git/<name>`, idempotent by URL); the token
therefore needs maintainer rights. Pushes, merge/pull requests, preview
comments and commit statuses share the GitHub code paths (`repoEvent`,
`previewComment`, `reportGitHub` with a sender per host); GitLab
authenticates hooks with `X-Gitlab-Token`, Gitea/Forgejo with an HMAC of
the body.

### Apps
`App` → one Nomad service job (ID `<project>--<environment>--<name>`), one
task group per `Service`: docker task running the app image (the service's
command replaces CMD), env from `nomad/jobs/<id>` (shared by all groups),
`update { canary, auto_revert }`, `spread` on `node.unique.id`. The healthy deadline is the
service's `start_timeout` (3 min by default) and at least 10 min on a
job's first version (`App.FirstVersion`, set when the job does not exist):
that deadline counts the image pull and the restart when a new database
registers and the link template renders again, so a heavy image failed
its first deployment although it came up moments later. A service with
a port gets port `http` and a Consul service `<id>-<service>` with an HTTP
check and the flotila tags; a worker has neither and is healthy once running.
Linked database passwords are written once per service to
`nomad/jobs/<id>/<service>`, the only sub-path a task group can read.

Start order (`Service.DependsOn`, `app/depends.go`, `render/depends.go`):
a prestart task `depends-on` (busybox) per group with dependencies, one
Nomad template per dependency over its Consul service (`service "x"` =
passing instances, `"x|any"` for `started`). A template with no instance
renders empty and renders again when one appears (`change_mode noop`), so
the script only waits for a non-empty file: the container needs no Consul
address or token, and the task's Consul identity (`consulReader`) covers
ACLs like the link template's. A prestart task rather than a delay in the
app's own entrypoint, because it holds on every start and works with any
image; Nomad's own lifecycle orders tasks only within a group. Workers
have no Consul service, so only services with a port can be waited for.
Databases are named by their environment name, not ID, so the field means
the same in a copied environment and in `flotila.yaml`; the PITR/upgrade
switch renames it with the link. The waiter gives up after the start
timeout and the group's healthy deadline gets that much more.
A deploy also waits for each linked database whose job is still starting
(registered, not stopped, no healthy running allocation: `startingLinks`,
read from Nomad since the control plane has no Consul client): the link
template renders once and then only on a change, so rendered before the
database's service exists the task would start without the link's
variables (#622). It is a transient `App.WaitLinks` merged by
`App.StartDependencies`, not stored in the spec, so a later deploy with
the database running renders no waiter; a database that is gone or
stopped is not waited for, as before.

Names exclude `--` and `.`, so IDs never collide and volume names stay
unique. Records from before projects keep their ID (= name), Consul name and
volume names; on load they are normalised (one `web` service, project
`default` unless labelled, environment `production`) and the control plane
registers their projects at start.

Volumes: dynamic host volumes `<id>.<volume>-data` (`web`) or
`<id>.<service>.<volume>-data`, plugin `mkdir`, uid/gid as parameters; a
service's volumes are all created on the node of its first one. The job mounts
them single-node-single-writer and drops the canary, like a database.

Lists answer in one pass (#550). The UI polls `GET /api/apps`, `/api/addons`
and `/api/projects` every 10 s per tab, so their cost grows with the fleet
and the number of open browsers. They read each record once (specs only,
`store.GetSpecs`/`GetDBs`, eight reads in flight: Nomad Variables have no
bulk read), take statuses and running counts from one job list (the stubs
carry the job summary), the databases' nodes from one host volume and one
node list, and read a job only for apps with autoscaled services (the live
count is in the job, not the stub). When the job list fails they fall back
to reading each job, so an answer never loses its statuses. The project
list counts every project from one pass instead of reading the whole fleet
once per project (with 30 projects and 400 records: about 30,000 variable
reads per poll before, 460 after). The app list carries each app's links
(`addons: [{addon, env}]`) so the environment map draws its wires without a
request per app. The UI side: `inEnv` indexes the fleet by environment once
per refresh, long tables show 50 rows with "Show more" and filter after a
150 ms pause (`lib/lists.svelte.js`); `?mock&large` and `test/ui/perf.mjs`
measure it.

### Registry credentials
Pull credentials are stored per registry host (`flotila/registries/<host>`,
dots and colons mapped to `_` and `~`). Docker's driver takes them only from
the job spec or from node configuration; neither suits secrets that an admin
changes in the UI. So every app task has an env template that renders
`FLOTILA_REGISTRY_USERNAME/PASSWORD` from its own workload-identity path
`nomad/jobs/<job>/<group>/app` (empty when the path is missing, which the
driver treats as an anonymous pull), and the driver's `auth` block
interpolates them. The control plane copies the host's credentials to those
paths on every app PUT and build deploy, and to all apps of the host when the
credentials change, so a change needs no redeploy. The price: the values are
in the task's environment, hence read-only pull tokens.

### Env groups and references
Groups live in `flotila/envgroups/<project>/<environment or _>/<name>`
(spec and values as JSON in one variable, read only by the control plane).
The app's own `nomad/jobs/<app>` keeps its env as written, references and
all, since it is the source of truth the API edits. A task can read only
its job's, group's and task's paths, and the group path (the link
variable) is the one free per service: before each deploy the control
plane resolves the env (groups merged under the app's, `${{app.KEY}}`
replaced) and writes it there as one JSON item `_env` next to the link
passwords; the env template then ranges over `parseJSON` of it instead of
the app's own path. Database references cannot be resolved by the
control plane (the address is known only on the node through Consul), so
`KEY=${{db.URL}}` becomes a link rendered by the link template, and a
reference must be the whole value. A digest of the resolved env goes into
the job meta (`flotila.envref`; the existing `flotila.env` is a modify
index, because a hash of one secret can be brute-forced, while this one
covers many values, and a change in another record has no index here):
it makes a change a new job version, and comparing it with the running
job finds the apps to redeploy after a group or a referenced app changed.
That redeploy is an ordinary rollout with an empty patch and a reason, so
it gets batching, health gating, notifications and the UI for free.
References resolve strictly on save (422) but leniently when refreshing
(an app that cannot resolve any more keeps running what it has).

A service's address (`${{api.HOSTPORT}}`, `${{api.worker.HOST}}`, #634) is
known only on the node too, but unlike a database reference it may sit in
a longer value (`http://${{api.HOSTPORT}}/v1`): such a value is split at
its address references, the text around (which may hold other resolved
values, even secrets) goes into the link variable as one JSON item
`_addrs` (env name → segments), and a separate template
`secrets/addrs.env` (change mode restart, splay) names only the Consul
services and prints `segment + address + segment` for the first healthy
instance. The job spec therefore still carries no env text. Config files
use the same split as database references (`FileDBRef.Addr`). For
`${{api.KEY}}` without a service the app's env wins over the four address
keys, so existing references keep their meaning. An address may not pass
through another app's env value (that value would have to be a template
of its own), and an empty catalog leaves the variable out rather than
blocking, like a link. The alternative, a private overlay network between
apps (Consul Connect, a shared bridge), would need sidecars or host
networking changes on every node; the catalog is already there.

### External secrets
Secret stores are project records (`flotila/secretstores/<project>/<name>`,
spec plus one item per credential). `${{secret:store:path#key}}` is a third
kind of reference in the same resolver: the control plane fetches the value
while resolving and it lands only in the resolved env (`_env` in the link
variable, readable by the service's tasks), never in the app record or the
API. The alternative, tasks fetching secrets themselves (Nomad's Vault
integration or a sidecar), would need per-store setup on every node and
would not cover 1Password or Infisical; fetching in the control plane keeps
it to one HTTP client per kind and reuses the digest: a changed secret
changes `flotila.envref`, so the refresh loop (lease
`flotila/secretrefresh/lease`, every minute, a project at most every
`refresh_minutes` of its shortest store) is just `refreshEnv`. A session
caches logins and secret documents during one resolve, so an app with many
keys from one path costs one read. Errors never carry response bodies
(which could hold secrets), only status codes.

### Cron jobs
Each cron entry of an app is its own periodic batch job `<app id>--cron-<name>`
(app IDs have exactly two separators, legacy ones none, so it collides with
neither an app nor another app's cron). A task can read only its own job's
variables, so the control plane writes a copy of the app's env to
`nomad/jobs/<cron job>` and of the link passwords to `…/<cron job>/cron`
on every PUT; the job is re-registered whenever the app's image changes
(deploy, build reconcile, rollback). Periodic children read their parent's
variables, like backup runs. `prohibit_overlap`, no restarts and no
reschedules: a run either works or is reported (`cron_failed`, from dead
children with failed or lost allocations, carrying the parent's meta).
Copies of an environment get the entries suspended (`periodic.enabled =
false`), since a cron job acts on the outside world.

- **Run history** (`server/cronruns.go`, `store/cronruns.go`): Nomad's
  job GC removes children after hours, so one replica under a lease copies
  each run into `flotila/cron-runs/<app>/<entry>` twice (seen running, then
  final with exit code and log tail) and never touches a final run again,
  which keeps the loop to one job list plus allocation reads for unfinished
  runs. One variable per entry, bounded (30 days, 150 runs, log tails 1 KiB
  on the newest 20, and a 48 KiB size check that drops the oldest) instead
  of one per run or per day: the Cron tab and the alerts read it in one
  call, and Nomad caps a variable at 64 KiB. The tail is read with
  `ReadAt` from the end of the newest log file, never the whole file.
- **cron_missed and cron_slow are alerts (conditions), not events**: they
  last until the next good run, so they resolve. Both are opt-in per entry
  (`grace`, `max_duration`). Missed is judged from the latest of the newest
  run's start, the history's `since` and the periodic job's submit time
  (a save, a resume or a new image re-registers it), so a resumed or new
  entry is not "missed" for times it could not have run; the next
  scheduled time after that plus the grace is the deadline. A run that
  Nomad collected while still recorded as running becomes `lost`, so a
  stale record cannot keep `cron_slow` firing.

### Terminal
`GET …/exec` upgrades to a websocket (gorilla/websocket, already a Nomad API
dependency) and runs `Allocations().Exec` with a TTY, piping frames both
ways; a ping every 30 s keeps proxies from closing idle sessions, and the
edge proxies websockets as is. Browsers send cookies on cross-site websocket
opens, so cookie sessions must come from the same origin; API tokens travel
as a subprotocol because a browser cannot set headers on a websocket.


### Proxy
`flotila proxy` carries one TCP connection per websocket: the CLI listens
locally and opens a websocket per accepted connection, and the control
plane dials the instance's host port (the allocation's port for the
`db`/`pool`/`http` label, the address Consul publishes), so database
protocols need no knowledge in flotila and no port is opened at the edge.
The control plane is already on the cluster network, as the edge is. One
websocket per connection keeps it simple (no multiplexing protocol) and
lets GUI clients that open several connections work. Same rules as the
terminal: `need()` (deployer, project scope, as for credentials; admins
only get a shell in a database), an audit entry per tunnel, 30 minutes
idle timeout, pings to keep proxies in between from cutting it.
### Notifications
No queue and no extra component. Each replica, every 20 s, lists finished
deployments (Nomad deployments of flotila apps and databases), builds (build
job versions) and backup runs (dead children of `flotila-backup-*` and
`flotila-snapshot` without a completed task) from the last 24 h. Keys not yet
in `flotila/notify-state` are added with a check-and-set write; only the
replica whose write succeeds delivers them. So delivery is at most once: a
replica dying between the write and the send loses those messages.

Channel kinds are small senders in the control plane, no library each:
email is `net/smtp` (STARTTLS by default and required when chosen, so a
downgrade fails instead of sending the password in clear; 5xx replies are
not retried), ntfy a JSON publish with a priority from the event, Teams an
Adaptive Card for a workflow webhook (the old Office 365 connectors are
retired), PagerDuty the Events API v2: an alert's condition key is the
dedup key, so its resolution closes the incident it opened, and events
that are not failures go to the change events endpoint instead of paging
someone. A PagerDuty test triggers and resolves at once. Mattermost and
Google Chat are plain webhook posts like Slack (the URL is the secret,
https only). Gotify may be plain http on a private address only (a
self-hosted server on the LAN or a tailnet often has no certificate; on a
public address the token would cross the internet in clear); the check is
on the literal address or an internal-looking name, not a DNS lookup.
Pushover maps the severity to its priorities and gives firing critical
alerts the emergency priority with a tag derived from the alert's
condition key, so the alert's resolution cancels the repeats
(`receipts/cancel_by_tag`) instead of leaving phones ringing until expire.
Matrix uses the client-server API with a bot account's access token
rather than an appservice or a Matrix SDK (one `PUT` per message); the
transaction ID is a hash of the event, so `post`'s retries of the same
event are deduplicated by the homeserver instead of posting twice, and
info events go as `m.notice` so the default push rules keep them quiet.
Encryption is out of scope (it would need the olm/megolm state an SDK
keeps). Opsgenie mirrors PagerDuty: the alias is the alert's condition
key (slashes turned into colons, since the close request names it in the
path), so a resolution closes what the firing created; Opsgenie has no
change events, so successes and tests create a P5 alert and close it at
once. The region is a setting rather than a URL, so the API key is only
ever sent to Opsgenie's own hosts.

Message templates (`server/notifytemplates.go`) are text/template, not
html/template: most channels take text or their own Markdown, so escaping
is per channel kind and applied to what each action prints, by appending a
hidden `_esc` command to every printing action of the parsed tree (the way
html/template rewrites pipelines), so the admin's literal text stays markup
while values from events (app names, details, log lines) cannot ping
`<!channel>`, add links or break Markdown. Matrix's HTML is built from the
rendered text with everything escaped, JSON bodies are encoded by flotila,
so no template ever writes raw HTML or JSON. text/template cannot be
interrupted, so the work is bounded rather than timed out: the parse tree
is checked against an allow list (no `range`, `define`/`template`/`block`,
`call`, `printf`), the data is a map of strings (no methods), `print` and
the helpers stop at the 8 KiB output cap, and the writer fails past it; the
200 ms deadline is a last guard that falls back to the built-in text. A
template only produces text: the channel's destination and the webhook's
event fields are never templated. The preview's send goes out as a `test`
event so PagerDuty and Opsgenie close it at once.

Personal notifications (`flotila/notify-prefs/<user>`,
`server/notifyprefs.go`) ride on the same claim: the replica whose write
won delivers the fresh events to the channels and then to each user who
subscribes, so a user needs no dedup record of their own and a restart
resends nothing. Access is checked at delivery with the user's identity
built as for a request (`identityFor`), not when the subscription is
saved, so a removed binding or project limit stops notices at once;
`approval_requested` and `access_requested` go only to those who may
decide them (`mayApprove`, `mayDecide`). "Deploys I started" needs to know
who deployed: putApp stamps the deploy record (`flotila/deploys/<app>`)
with the caller, and the event carries the job version to find it; builds
and background deploys have no user. Quiet hours hold notices in
`flotila/notify-held/<user>` (the newest 50); every replica checks each
tick, and the check-and-set delete of that variable decides which one sends
the summary, at most once like the rest. Alerts in a project where the user
is on call now skip the quiet hours. There is no admin route to another
user's preferences: they are a user's own choice, unlike contact methods,
which on-call needs admins to fix.

Alerts are conditions, not events, and use the same variable: `pending`
(condition key → first seen) and `firing` (sent, kept to send the end).
Each check lists the conditions (nodes, job summaries, allocations, and
memory/disk from the autoscaler's Prometheus, found through Nomad service
discovery since the control plane has no Consul access); a condition that
lasted its time fires, one that disappeared resolves. A source that could
not be read leaves its conditions as they were, so a Prometheus outage
neither resolves nor resets anything. Crash loops count restarts and failed
instances per service: with Nomad's default restart policy one instance
restarts at most twice before it fails and is replaced.

Rules sit between what is measured and what is sent. Each check gathers
observations (every service's memory use, every node's disk, the edge's
5xx share and p95 latency per service, nodes and services that are down)
and the rules turn the ones over their threshold, in their scope, into
conditions. There is one built-in rule per kind, named after it, that
exists without being stored (so upgrades and fresh installs need no
migration); storing a rule under that name overrides it, deleting it goes
back to the defaults. A built-in rule's conditions keep the keys alerts had
before rules existed (`kind/target`), so an upgrade neither resolves nor
re-sends what is firing; other rules add `#rule` to the key. A rule may
name channels, which then get its alerts whatever they subscribe to; the
firing record keeps them, so the resolution goes to the same place.
Silences (a rule, or one alert's key, until a time) do not stop the
tracking: a muted alert still fires and resolves, it is recorded in the
history as muted and not sent, and its resolution stays unsent too.
History is one variable of the last 100 records (a variable holds 64 KiB),
written by the replica that won the state write.

### On-call and escalation

Channels answer "where does this go"; on-call answers "who has to wake
up". A rule's `escalation` names a policy (per project), the policy's
levels name schedules, users or channels, and users are reached through
contact methods they set themselves (a channel of their own; email goes
through an email channel's SMTP server so users need no SMTP settings).
Incidents are opened and resolved by the replica that won the notify
state write, right where alerts are sent, so an alert pages exactly once;
the escalation is a separate loop under its own lease that only touches
open, unacknowledged incidents whose next level is due. Each incident is
one variable written with check-and-set: an acknowledgement racing the
escalation wins (the escalation's write fails and is not retried). Who is
on call is computed, not stored: layers of rotations (a later layer wins
where its weekly window applies), overrides above them, evaluated in the
schedule's time zone; the timeline is the same function sampled per
minute. The acknowledge link carries a random token kept apart from the
incident JSON the API returns; its GET only shows a button because chat
apps fetch links for previews. Links need the address flotila is reached
at (`FLOTILA_PUBLIC_URL` or the on-call settings); without it messages
have no link and people acknowledge in the UI.

- **Inbound alerts** (Alertmanager, Grafana, generic JSON at
  `/hooks/alerts/<token>`) open the same incidents, so outside alerts
  use the same schedules, policies and ack links. The endpoint is stored
  by its token's hash like a deploy hook. Dedup is a variable per
  endpoint and alert key (`flotila/inbound-alerts/open/…`) created with
  check-and-set: Alertmanager in HA sends the same alert from each peer
  to any replica, and the CAS create makes exactly one of them open the
  incident (the loser updates it). A stale record (the incident resolved
  by hand or expired) is dropped with a CAS delete and the firing opens
  a new incident. The call is answered 202 after parsing and the paging
  runs in the background (one call at a time per endpoint on a replica,
  so the last payloads and the order of firing/resolved hold), because
  senders time out and retry while flotila delivers to slow chat
  webhooks; read-only mode answers 503 so the sender retries later.
  Sender-supplied links are kept only when http(s), since the UI renders
  them.
- **Timelines and postmortems.** The timeline is the incident's own log
  with typed entries (opened, page per target and channel with its
  result, escalated, update, ack, resolved, note, postmortem), written
  in the same check-and-set write that changes the incident, so it can
  never disagree with the state. It lives in the incident variable, not
  a variable of its own: a second variable would need its own CAS and
  could lose entries on a crash between the writes. To stay inside the
  64 KiB of a variable it keeps the first entry and the newest ones (200
  entries and about 32 KiB) and counts what it dropped. Postmortems are a
  separate variable (`flotila/postmortems/<incident>`), edited by
  admins while the incident may still be escalating; the incident only
  carries the postmortem's state, which also exempts it from the 90-day
  cleanup so a postmortem never points at nothing. Postmortem text is
  Markdown rendered by the UI into elements (never HTML); status pages
  stay plain text, so publishing sends a plain-text digest and remembers
  the update it wrote (by its time) to rewrite it on the next publish
  instead of stacking updates. MTTA/MTTR are computed from the incident
  records on request, not from the event log: incidents hold both the
  ack and resolve times and are few.
- **Calendar export.** Calendars are computed on request from the same
  function as pages (no stored shift list that could drift from the
  schedule), written with the standard library (CRLF, folding at 75
  octets without splitting a UTF-8 character, TEXT escaping): a calendar
  library would be a dependency for about forty lines. The window is
  whole UTC days (the past week to 90 days ahead), so polls within a day
  return the same events, and UIDs are a hash of schedule, user and start
  so a client updates events instead of duplicating them. A schedule's
  calendar is an ordinary signed-in API read (a file to import); calendar
  apps cannot sign in, so a user's own feed is a secret URL kept by its
  token's hash like badges, one per user (a new one replaces it), and
  served with the user's access as of the request (identityFor), not as
  of its creation, so a project removed from the user drops out and a
  disabled user's feed answers 404 like an unknown token. Shifts are
  evaluated minute by minute with the schedule's location loaded once
  (loading it per minute made 97 days take seconds); the feed skips
  schedules the user is in no layer or override of.

### Deploy history and diffs

Nomad keeps a few job versions with diffs, but they are job specs (env
lives in variables, links are templates) and are garbage collected, so
flotila records its own: `deployApp` writes one variable per deploy
(`flotila/deploys/<app>/<seq>`, the last 30) when the registration made
a new job version, holding the image, the build, the build's commit and
the app record with env values replaced by short SHA-256 hashes (enough
to tell "changed", never shown; the record itself stays server side like
the verification snapshot). The diff flattens two records into paths
(lists of named items by name, so reordering services is no change) and
compares values. Commits come from the build log's `flotila: commit`
line, kept per image (`flotila/deploy-commits/<app>`) because a rollback
deploys an older image without a new build, and are listed by the
repository connection's compare API at request time (nothing about the
repository is stored). Approvals reuse the same diff by applying the
waiting body to the current record the way the handler would.

### Deploy failure explanations

"deploy_failed: Failed due to unhealthy allocations" is what Nomad says,
and finding the cause means reading placement metrics, task events and
logs. flotila does that reading on request (`GET …/explain`) instead of
storing anything: the deployment, the job's evaluations and allocations
hold the answer while they exist, and an explanation computed from them
cannot drift from Nomad's state. The causes are checked from the most
specific down: a blocked evaluation (placement, only for the job's
current version: a newer version replaces it), a driver failure that
mentions the image, an OOM kill, a non-zero exit, an instance running but
unhealthy, and only then the deadline itself. The hint is a sentence per
cause, filled with the service's own numbers (its memory, its check's path)
so it points at the setting to change. The notify loop asks once per failed
deployment and keeps the line in memory for an hour.
### Traffic analytics

Request counts per app could come from the edge's Prometheus metrics, but
those are per host and status only: paths, referrers and user agents need
the access log. flotila already ships every container's output to
VictoriaLogs, so the edge only has to write the log (`ACCESS_LOG`, or
CrowdSec's) and the control plane asks LogsQL for the numbers
(`unpack_json` of Caddy's line, a host regexp for the app's domains, then
`stats`). No second store, no ingestion pipeline of its own and no
retention to manage: the logs component's retention is the traffic
history. Paths are normalised after the query (the top 500 raw URIs
merged into `:id` forms) because LogsQL has no per-segment rewrite;
referrers are grouped by host for the same reason. Client IPs are personal
data, so only the project's admins get them.

### Volume backups
- `backup.kind: volumes` backs up the services' dynamic host volumes. The
  volumes live in the `default` namespace and the running service holds
  their single-writer claim, so the backup job (in `flotila-system`) cannot
  claim them: it claims an alias of each (`flotila-vol-<volume ID>`, plugin
  `flotila-alias`, read-only) mounted at the same path, or on a node
  without the plugin bind-mounts the host path read-only, with a
  constraint to the volumes' node, read from Nomad's host volume API when
  the app is saved. One task group per service, one snapshot each (tag
  `flotila-svc=<service>`); groups run at once, so the first run's
  `restic init` may race and prunes use `--retry-lock`.
- Restore: `App.Restoring` renders the service at count 0 (kept across
  saves like the schedule state), the handler waits for its allocations to
  stop, then a restore job writes into the volumes through their aliases
  (read-write; or the bind-mounted host paths on an older node). The
  build reconcile loop ends the restore when the job is terminal (or none
  started within an hour, or after 6 hours) and registers the app again.
  The data is read while the service runs (crash-consistent at best);
  pausing it for every backup was rejected: a nightly outage for every
  stateful app.

### Volume usage
- Sizes come from an hourly batch job (`flotila-volume-usage-<time>` in
  `flotila-system`, under a lease), one task group per node running `du`
  and `df` over the volumes' host paths bind-mounted read-only, read back
  from its log like image scans. Rejected: Nomad's host volume API (its
  `CapacityBytes` is what the plugin reported at creation; `mkdir`
  reports nothing, and there is no usage field); `du` through exec in the
  services' containers (distroless and scratch images lack it, and a
  stopped or sleeping service's volume would never be measured); a
  sysbatch job writing a variable (it would need a policy of its own to
  write outside its job's path, and a variable per node to avoid races).
  The bind mounts need what volume backups already need (Docker
  `volumes.enabled`) and no ACL change: the control plane registers jobs
  in `flotila-system` and reads their logs already.
- One variable per owner (`flotila/volumes/usage/<app or db>`): costs,
  project usage and alerts read a project's or every owner's sizes with a
  prefix list, and one variable for everything would hit the variable size
  limit at a few dozen volumes. History is one point per UTC day (the
  day's last measurement), 30 days; growth is over up to a week of it, so
  an hourly spike does not read as a trend.
- Volumes still on disk after their app was deleted keep their record
  (they fill the node all the same); the record goes with the volume.

### Builds
- `flotila-build-<app>` batch job in `flotila-system`; every build is a new job
  version (meta: build id, ref, target image), so build history is Nomad's
  job version history. The job (rootless, daemonless BuildKit) fetches
  `repo` at `ref` with git (token from the job's own variable, never in the
  job spec; also a BuildKit secret for the Dockerfile) and pushes
  `<registry>/<app>:<build id>`.
- Build cache: BuildKit's registry cache in the same registry
  (`<registry>/<app>:buildcache`, `mode=max`, an OCI image manifest so zot
  stores it like any image; `ignore-error` so a registry that refuses it
  does not fail the build). In the registry rather than on a node because
  builds run on any node and a rootless daemonless BuildKit keeps no state
  between runs. A rebuild without the cache only skips the import, so it
  also refreshes the stored cache; `source.cache: false` skips both. Job
  meta `flotila.cache` records the mode per build.
- Build image retention (`server/imageretention.go`) is flotila's, not
  zot's: only flotila knows what is in use (app records of every app, so a
  preview or environment copy running another app's image counts; deploy
  records, which are the rollback window; the images of job versions with
  live allocations; builds newer than the deployed one, held by approvals
  or freezes). zot's own retention (count + pulled within) could delete a
  rollback target, so its policy now keeps every tag and only drops
  untagged manifests; its GC frees the blobs. Only tags shaped like build
  IDs are candidates; a tag is deleted by its manifest digest (the
  distribution API's only portable delete), which removes every tag on it,
  so a digest any kept tag shares (the cache, a hand-made tag, a newer
  build of the same content) is protected. Unknown state deletes nothing:
  an app record that fails to read aborts the run, an unreadable tag is
  kept. Deleted apps are found through the catalog (no record, no job) and
  lose their build tags; their cache stays. Hourly under one lease; the
  settings and the last run sit in separate variables so a save never
  races the loop.
- Watch paths (`source.watch_paths`, `server/watchpaths.go`): a push is
  matched against the changed files of the push payload, which costs no API
  call; only when the payload is truncated (fewer commits than its total,
  GitHub's 2048 cap) or lists no files does the webhook ask the connection's
  compare API, once per event for all apps of the repository. Unknown
  changes fail open (the push builds): a skipped build that should have run
  ships stale code silently, an extra build only costs time. The decision
  is made in the webhook, before any job, so a skipped push leaves no job
  version; it is recorded in `flotila/skipped-builds/<app>` (newest 20,
  check-and-set since pushes reach any replica) and merged into the builds
  list by ID, which sorts by time like build IDs. Manual builds, deploy
  hooks and previews never look at the patterns: asking for a build means
  wanting one. The glob matcher is our own (stdlib `path.Match` per segment
  plus `**`) so the semantics are fixed and documented, with a directory
  pattern covering what is under it as in `.gitignore`.
- Build arguments and secrets (`source.build_args`, `source.build_secrets`;
  `app/buildargs.go`, `render/buildargs.go`, `server/buildargs.go`): a
  build secret is a name, not a value, so the value has one home (the
  app's env, with env groups, history and rotation) and the record, the
  deploy diff and the job spec hold names only. The build job cannot read
  `nomad/jobs/<app>` (workload identity reaches only its own job's
  paths), so each build start copies just the named values (resolved like
  a deploy) into the build group's variable
  `nomad/jobs/flotila-build-<app>/build`, separate from the task's
  REGISTRY_AUTH variable and the job's git token so neither write wipes
  the other. A template per name renders a file under `/secrets/build`,
  passed as `--secret id=NAME,src=...`: BuildKit mounts it per `RUN` and
  never into a layer. Build argument values are plain config (shown in
  diffs) and travel base64-encoded in the script, so neither shell
  quoting nor Nomad's `${...}` interpolation of task args can change
  them. Railpack takes every plan variable as a BuildKit secret, so for
  it both become secrets (`railpack prepare --env`, values from the env
  or the files). A missing name is refused at save (422), and checked
  again at build start since env groups can change in between.
- Multi-platform builds (`source.platforms`; `app/platforms.go`,
  `render/buildargs.go` `platformFlags`, `render/placement.go`
  `archConstraint`, `server/platforms.go`): one BuildKit build with
  `--opt platform=a,b` pushes an image index, rather than one build job
  per platform on a native node: no node of each architecture is needed
  to build, at the price of QEMU emulation, which the build node must
  have (binfmt handlers; flotila does not install them, since that needs
  a privileged container on the host). The build checks
  `buildctl debug workers` first, so a missing emulator fails in seconds
  with the platform and the node named instead of an exec format error
  deep in a step. Placement follows the platforms (a constraint on
  `${attr.cpu.arch}`, Go's architecture names, mapped from the allow
  list), not the image's actual index: the constraint applies from the
  next deploy, so an image built before the platforms changed may meet a
  node it does not run on until the next build. Without platforms nothing
  is constrained, as before, although a native build only runs on its
  own architecture: a mixed cluster opts in. The save check only refuses
  pools that have nodes and none of the architectures; autoscaled pools
  are trusted because their servers' architecture is unknown until they
  join. Followers (`from_app`) get no constraint since the render sees
  only their own record. Signing covers the index and each platform's
  manifest (cosign's `--recursive`), so a verifier that resolved one
  platform's digest also finds a signature; retention deletes only the
  index and leaves the platform manifests to the registry's garbage
  collection (a platform manifest may be shared by a kept index), but
  removes their `.sig` tags when no kept index has them.
- Builder `auto` (default): the Dockerfile when the context has one,
  Railpack otherwise. Railpack (CLI pinned by version and sha256, downloaded
  by the build; its BuildKit frontend image at the same version) writes a
  plan the frontend turns into the image, so apps need no Dockerfile. Apps
  built from git get `PORT` = the service port (Heroku/Railway convention)
  unless their env sets it. Chosen over Cloud Native Buildpacks: no
  builder images of gigabytes, no lifecycle daemon, plain BuildKit.
- Uploaded sources (`flotila deploy -dir`, `server/uploads.go`): the
  replica that takes the tar.gz keeps it in a temporary file and registers a
  build whose script downloads it from that replica (its address in the
  cluster, a one-time token in the URL) instead of cloning. Nothing shared
  holds it: Nomad variables are too small, and the build registry would need
  the registry login in the control plane's ACL policy (it lives next to
  backup secrets in `nomad/jobs` of `flotila-system`). The price is that a
  replica restarting between upload and download fails that build; deploying
  again fixes it. Unused uploads are swept after 30 minutes.
- Config in the repository (`source.config_path`, `app/repoconfig.go`,
  `server/repoconfig.go`): the build prints the file into its log as one
  base64 line (the job's meta `flotila.config` says it will), and the
  reconciler (or a manual deploy of that build) applies it through
  `putApp`, so validation, quotas, links and env history are the ones of
  any save; the build's image is stored first because putApp keeps a git
  app's image. The log rather than a variable or the image: the build job
  has no Nomad token, and a label in the image would need a registry read
  from the control plane. Environment fields (domains, TCP port,
  redirects) are not taken from the repository: whoever can push a branch
  with a preview could otherwise take over a domain. Env values in the
  file are as public as the code; secrets stay in flotila (declared keys). An
  invalid file fails the deploy, not the build, and is kept in
  `App.RepoConfig` (overlaid on the builds list as failed).
- Apps that deploy another app's builds (`source.from_app`,
  `app/fromapp.go`, `server/fromapp.go`): a follower is a git app without
  a repository whose build job is its source's. The reconciler treats it
  like any git app, reading the source's build job instead of its own, so a
  build reaches the follower through the follower's own freeze, approval
  (`holdBuild`), signature and scan checks, and the follower's `Build`
  marks what it acted on independently of the source; rollback is the
  ordinary deploy of a build from the (shared) builds list. No new loop and
  no fan-out at the source: that would have been a second deploy path with
  its own gating. The field lives in `source` (the image is the platform's,
  like a git app's, and putApp keeps it), with every other source field
  empty, and `App.Builds()` separates the apps that build from followers
  wherever "has a source" meant "builds" (webhooks, previews, uploads,
  build notifications, retention's repositories). Chains are refused
  rather than resolved: one level keeps the gating and the builds list
  unambiguous and rules out cycles. A source with a config file in the
  repository must have acted on a build before followers take it, so a
  build its file refused is deployed nowhere. Deleting the source detaches
  followers into image apps (keeping `PORT`, which only git apps get from
  the renderer) instead of refusing the delete or deleting them too; image
  retention keeps what any app whose image comes from a repository still
  runs or can roll back to.
- Release command (`app.release`, `server/release.go`): `deployApp` of an
  image other than `app.released` registers `<app>--release` (batch, no
  restarts, image + attempt in meta, env and link copies in its own
  variables, like cron) instead of the app job. The same reconciler loop
  deploys once that image's run succeeded and records it in `released`;
  replicas doing it at once register the same specs. Released lives in the
  app record (not only in Nomad, which garbage-collects dead batch jobs),
  so a later env change does not re-run it. Retry = a new attempt number,
  i.e. a new job version.
  The release is registered only once every linked database has a healthy
  allocation (the pool group for a pooled link): its link template renders
  once, from the Consul catalog at that moment, and a database created in
  the same apply is not registered yet, so the command would start with an
  empty address and, with no restarts, fail for good. Until then the
  reconciler finds no release for the image and starts it (`deployApp`)
  when the databases are up.
- One-off runs (`server/runs.go`, `render/run.go`): each run is its own batch
  job `<app>--run-<id>` with the release job's setup; its state lives only
  in Nomad (job meta: command, user, deadline; the allocation: status and
  exit code), so there is no record to keep in step. Interactive runs
  cannot attach a terminal to a task's main process, so the task sleeps
  until the deadline and the command runs through exec (the same websocket
  as the shell); the exec handler removes the run when the session ends,
  which also covers a closed browser. The reconciler stops runs past their
  deadline and purges finished ones an hour later, with their variables.
- Every control-plane replica runs an idempotent reconciler: latest build
  succeeded and differs from the deployed image -> store + register app job.
  No leader election needed; if all replicas are down, the next one catches up.
- Registry: zot (`flotila-registry`), one instance, S3 (R2) or the
  allocation's sticky disk, exposed via the edge with TLS. One instance
  because zot replicas on one bucket need its scale-out cluster (fixed
  members, a shared cache), which is not self-healing; a restart only
  pauses builds and new pulls. Retention and GC run inside zot (no
  periodic job). flotila writes its storage and a generated login (bcrypt
  htpasswd) into `nomad/jobs/flotila-registry`, adds the login to the
  registry credentials (pulls), and writes REGISTRY_AUTH into each build
  task's own variable `nomad/jobs/flotila-build-<app>/build/build` (the
  control plane cannot write the namespace-wide `nomad/jobs`). Builds push
  to `FLOTILA_REGISTRY` when set, else to the managed address or domain.
- Registry out of the box (bootstrap.sh): on the first node's private
  address, port 5000, **plain HTTP**, with every node's Docker listing it in
  `insecure-registries`. The alternatives were TLS from the edge (needs a
  public DNS name and sends pulls out and back through the edge) and TLS
  with a cluster CA (the CA in every node's `certs.d`, BuildKit's config,
  Trivy and the control plane's registry client: four trust stores to keep
  in step, and a certificate to renew). The private network is already
  what Nomad, Consul and every task port trust; the host firewall keeps
  port 5000 off the public interface (DOCKER-USER), and on one server the
  address is the dummy `10.250.0.1` nothing outside reaches. What plain
  HTTP gives away (logins and image bytes readable on the private wire) is
  bounded by two logins: `flotila` pushes and deletes (builds, retention,
  signatures), `flotila-pull` only reads and is the one nodes and app tasks
  get (pull credentials are in a task's environment, so the old single
  login let any app overwrite any image). zot's `accessControl` gives the
  push user every action and everyone else (authenticated) `read`. Never a
  public address: `managedRegistry()` drops an address outside RFC 1918 /
  100.64/10, bootstrap.sh skips it with `--allow-public`. install.sh only
  writes the address (`flotila/registry/managed`, `install: true`); the
  control plane's `ManagedRegistry` loop generates the logins in Go
  (bcrypt) and registers the job through the Components install path, then
  clears `install`, so a removal on the Components page sticks and a
  re-run of bootstrap.sh does not undo it. The job runs on the node with
  the address (constraint on `attr.unique.network.ip-address`, a static
  port): the address is in every built image's name, so it cannot float.
  Joining nodes get it from the join bundle (item `registry`).
- Registry logins per project (`server/registry_projects.go`): zot's
  htpasswd + `accessControl` rather than a token service, because zot
  reloads both files on change (the job's `config.json` and `htpasswd`
  templates are `noop`; a hash of everything else in the variable sits in
  a `restart` template), so a project's logins cost no restart. Repository
  names are app IDs, so one glob `<project>--**` per project covers apps,
  previews, copies and followers; `segRe` names never contain `--`, and zot
  takes the longest matching pattern, so a project's rule wins over `**`
  and another project's never matches. Every pattern repeats the shared
  logins (the longest match decides alone). Two logins per project, not
  one: the pull password is in every app task's environment, so it must
  not push. Login names `prj-<p>-push`/`prj-<p>-pull` cannot collide
  across projects (different suffixes). The record keeps the bcrypt hashes,
  so the htpasswd item is a pure function of the records and is rewritten
  only when a project or password changes (salts would make every pass a
  reload). Logins are made on demand (a build or a pull copy of the
  project, CAS create of the record, then the variable recomputed from all
  records and written check-and-set) and by the loop for every project;
  the loop removes records of missing projects only after 10 minutes (the
  project list is a stale read). The mode is decided by the registered job
  (its template names `ACCESS_CONTROL`): with an older job a project user
  could not push, so everything keeps the shared logins until the loop has
  re-registered the job (once per control-plane version), and the flip
  moves every app's pull copy in one pass (copies are variables, so no
  redeploy).

### Backups
- **Cluster**: periodic job `flotila-snapshot` takes `nomad operator snapshot save`
  in a prestart task, encrypts it to the operator's age recipient (see
  the snapshot key above), then restic pushes it to S3.
- **Apps**: an app with `backup` set gets `flotila-backup-<app>`: a prestart
  task dumps (pg_dump / mysqldump / a host volume path) into the alloc dir,
  restic pushes to S3 with retention. Restore is a one-off job: a postgres
  dump goes back into the DSN it was taken from (`pg_restore --clean`, one
  transaction); a host path is written back with `restic restore --delete`
  on the node the backup ran on (recorded as snapshot tag `flotila-node=`),
  while the app keeps running. The backup job of a host path is not pinned
  to a node: use it for paths that are the same on every node (shared
  mount) or pin the data yourself.
- **Point-in-time recovery** (postgres, `backup.pitr`): a service job per
  database in `flotila-system` (`flotila-wal-<id>`) receives the WAL over
  the network with `pg_receivewal` and a replication slot, like the dump
  reaches the database, so the database's own job never holds repository
  credentials; restic uploads the WAL directory every minute (tag
  `<id>.wal`; each segment is stored once, so the newest snapshot holds the
  whole retention). The slot is capped (`max_slot_wal_keep_size` 1 GB) so a
  dead stream cannot fill the database's disk; a heartbeat commit every
  30 s guarantees a commit after any target, which recovery needs to stop
  there. The scheduled backup adds a `pg_basebackup` snapshot (`<id>.base`).
  A restore goes into a **new database**, never over the running one: the
  running one would have to stop, and a wrong target would cost the data
  that is still good. The new database's record carries `origin` (status
  `restoring`); a one-off job in the volume's namespace (`flotila-pitr-<id>`,
  with a copy of the repository credentials in its own variable until it
  ends) writes base backup, WAL and recovery settings onto the new volume,
  the reconcile loop then registers the database job, and its setup task
  resets the recovery settings after promotion, sets the new password and
  renames the database inside Postgres. `POST /api/addons/{id}/switch` then
  moves the environment's apps (links, references, the environment's own
  groups) through the normal app PUT.
- **Pinned backups**: a pin is the restic tag `flotila-pinned`, and every
  scheduled `forget` (dumps, PITR base backups, volume backups, the second
  repository's copy) adds `--keep-tag flotila-pinned`: retention itself
  keeps them, so a control plane that is down or a record that is lost
  never lets a pinned snapshot go. The note and who pinned it live in
  `flotila/backup-pins/<id>`, not in restic (tags are comma-separated
  words in the repository, readable by anyone with its keys). restic
  rewrites a snapshot to change its tags (new ID, `original` = the first
  one), so pins are recorded by the first ID. A pinned manual backup cannot
  pass anything to the periodic job it forces (`PeriodicForce` has no
  meta), so the forced child job is recorded as pending and the reconcile
  loop, once it is dead, tags the snapshots of that name taken between its
  allocations' start and end (in the second repository too), claiming the
  pending entry check-and-set first. Tagging the run's snapshots from the
  backup script instead (a flag in the job's variable) was rejected: a
  scheduled run starting at the same time would pick it up, and clearing
  the variable while the backup runs restarts its task.
- **Restoring single tables**: no scratch database. Postgres dumps are
  custom format, so a list file of the chosen `TABLE`/`TABLE DATA` entries
  makes `pg_restore -L` write just them as SQL; awk renames the `CREATE
  TABLE` and `COPY` lines (each on a line of its own, data lines skipped)
  and fails unless it renamed both of every table, so a copy is never loaded
  under the live name; `psql --single-transaction` makes a failure change
  nothing. MySQL dumps are text, filtered by mysqldump's per-table
  comments; foreign keys and check constraints are dropped from new
  copies because their names are unique per database. Replace keeps the
  live structure and swaps rows (DELETE + the backup's data, triggers and
  FK actions off, one transaction): restoring a table's DDL would drop
  indexes and grants pg_restore -t does not bring back. Its safety copy is
  taken inside the same job (prestart dump, a restic task that writes a
  marker the restore task waits for), not by forcing the scheduled backup:
  no loop or record has to carry the restore over a wait, and it backs up
  only what changes. It is tagged `pre-restore--<db>`, not with the
  database's tag, so `forget --keep-daily` never takes it for the day's full
  backup. Names are plain identifiers checked against the snapshot's list
  (a job, cached per database in `flotila/backup-tables/<db>` so the
  restore after the dialog needs none) and again by the script.
- **Restore drills** (`backup.drill`, any kind): a periodic job per
  database in `flotila-system` (`flotila-drill-<id>`) restores the newest
  snapshot into a throwaway database inside its own allocation and runs a
  check. The throwaway database is the database's own task (same image and
  settings, the password from a copy in the drill job's variable) as a
  prestart sidecar, its data in the task directory instead of a volume and
  no port published; the drill task joins its network namespace
  (`network_mode = container:…`, like the postgres setup task) and loads the
  dump with the same script as a real restore, so the drill tests the
  restore path that would be used, not a stand-in. MongoDB's real server
  listens on another port than the entrypoint's temporary one, so the drill
  never talks to a half-initialised server. The child jobs are garbage
  collected within hours, so the reconcile loop records each finished run
  (status, snapshot, the check's output or the failing log's end) in
  `flotila/drills/<id>` with check-and-set, and the notify loop reports
  from those records (`drill_failed`, `drill_succeeded`).
- **Database users per link** (a link's `role`): the user is derived
  from the app ID (`app.LinkUser`, stable, short enough for MySQL), its
  password lives in `flotila/db-users/<db>` (control plane only) and in
  the app's link variables under `user--<db>`, next to the shared one, so
  the link template only picks another item and user. Users are created
  and granted through exec as the superuser, the same path as rotation
  and insights: no network access from the control plane to databases.
  The desired set is computed from all apps' links on every save of a
  linked app (idempotent SQL: create or alter, revoke, grant), which also
  re-grants tables created since; users no longer wanted are dropped
  then. Postgres ownership is the hard part: only the owner (or a member)
  may alter a table, so one link per database is the owner and gets the
  shared user's tables reassigned; the others get default privileges for
  the tables the shared user and the owner create. Membership in the
  superuser role was not used: it would allow `SET ROLE` to the superuser.
- **Databases inside an add-on** (a link's `database`): the server is the
  only record. Saving an app makes the database and grants its user; the
  list, the backup and the restore ask the server what is there, so nothing
  can drift, and nothing is ever dropped without a person asking. Backups
  write a file per database into the one snapshot instead of a snapshot
  each: one schedule, one retention, one restore. `pg_dumpall` was not used:
  it cannot restore one database, and its roles are flotila's to manage.
  A restore remakes tables without their grants, so a marker
  (`flotila/db-resync/<db>`) makes the loop apply the users again once the
  restore job ends. Postgres gives `CONNECT` to everyone by default: the
  main database is closed only once a link names another one, with the roles
  that existed granted first, so nobody loses access they had.
- **Database users made by hand** are link users without an app: their
  password sits in the same `flotila/db-users/<db>` under the name, and a
  record under `_manual_<name>` (names start with a letter, so the two
  never clash) marks them, so the sync that drops users no link wants
  keeps them and grants them with the same SQL (one code path for rights,
  owner uniqueness across both). Their names are refused when they look
  like a link user's (`u_<x>_<6 hex>`) or another flotila-made user's
  (`flotila_*`, `tmp_*`), so a later link can never collide. The record
  is written before the SQL runs, so a crash leaves a user the next sync
  makes; a failed create removes it again. Rotation has no grace period:
  the person asked for the old password to stop. Following the database's
  rotation is opt-in (`rotate_with_addon`), since nobody but the rotating
  caller learns the new password.
- **Data masking** (`Database.Masking`): the rules belong to the source
  database and run in each copy made from it (preview data, environment
  copies, clones with `mask`), as one more step of the preview-data loop
  after the restore (status `masking`), so copies of every origin share
  one path, lease and status record. The SQL is generated from validated
  identifiers and quoted literals, runs through exec as the superuser in
  one transaction (psql `-c` with all statements, mysql with
  `START TRANSACTION`), and values are derived with MD5 so equal inputs
  stay equal across tables. A failing rule fails the fill instead of
  leaving a copy that looks done. Masking runs after the restore rather
  than in the dump stream: the restore path stays the one backups use,
  at the cost of a window in which the copy holds real rows.
- **Database refresh** (`Database.Refresh`, `server/dbrefresh.go`): set
  on the target, not the source, because the target is the one whose data
  is replaced and whose environment decides whether that is allowed. It
  reuses the restore job and the masking SQL, but keeps its own record
  (`flotila/db-refresh/<db>`, a run with a lease plus history) instead of
  the preview-data record: that one describes a copy's single fill and is
  dropped with the copy, while a refresh repeats on a schedule into a
  long-lived database. The schedule is a cron in UTC, started with a
  check-and-set on `LastScheduled` like maintenance (a new schedule never
  catches up the past). `stop_apps` uses the app pause, recorded as
  `refresh:<db>`, and resumes only apps still paused by it, so a pause
  someone made meanwhile survives. Setting or changing it needs the
  project's admin (a deployer could otherwise pull production data into
  an environment they control), and protected environments are refused
  both on save and at the start of each run, since protecting an
  environment later does not touch its databases' settings.
- **Importing an external database** (`app/dbimport.go`,
  `render/dbimport.go`, `server/dbimport.go`): the dump runs as a job in
  the database's own image, not in the control plane, because the client
  tools are there and the data never passes through flotila; its load is
  the restore's own script (`restoreScript`), so an import behaves like a
  restore of a file someone else made (postgres in one transaction, redis
  by replication from a throwaway server). The URL is parsed in the control
  plane, which refuses query parameters outside a per-kind allow list (a
  `password=`, `sslkey=` or `passfile=` would bring secrets or files of
  their own), and its parts go into the job's own variable, the password
  separately (`PGPASSWORD`, `MYSQL_PWD`, `REDISCLI_AUTH`, a mongo config
  file), so no command line or job spec carries it. The variable is
  removed when the run ends, and output is only shown while it exists,
  with both passwords replaced: once it is gone the passwords to replace
  are unknown, so the run keeps its own redacted tail instead. Redis
  sources that refuse `SYNC` (managed services) are copied key by key
  with `DUMP` and `RESTORE` through Lua, hex-encoded so redis-cli's text
  output is binary-safe, into a throwaway server whose `SAVE` becomes the
  same `dump.rdb`, so both paths end in the same atomic load. Row-count
  differences are reported, not failed on: unlike a major upgrade's copy,
  the source is someone else's live database.
- **Database minor updates** (`Database.Updates`, `app/dbupdates.go`,
  `server/dbupdates.go`): "same major" is a per-kind count of leading tag
  numbers (postgres, redis, valkey: one; the others: two, because MySQL,
  MariaDB, MongoDB and ClickHouse ship features in their second number),
  and only tags of the same shape count (`registry.NewestInSeries`), so
  `-alpine` never becomes Debian and a release candidate never wins. A
  floating tag (`17-alpine`) is reported, not rewritten: pinning it would
  change what the owner chose. The update is an in-place tag change
  through the database's own job, not a copy like a major upgrade, because
  minor versions read the same data directory; the backup before it is
  the safety net, not a second database. Replicas move before the primary
  through a platform field (`Database.Updating`: the members already on
  the new tag) that `render/ha.go` reads per group, so the job stays one
  job and a PUT meanwhile re-renders the same half-way state; the version
  itself only changes for the primary's step. Each step waits for the
  deployment of exactly the job version it registered (Nomad's auto-revert
  makes a newer one), and a failure writes the old tag back into the
  record, since otherwise the next save would deploy the failed tag again.
  Checks claim the record with a check-and-set on `checked`, so one replica
  asks the registry; the window starts an update once per tag (a failed
  tag waits for a newer one or a person), and the tag lister is a server
  field so tests never reach a real registry.
- **Database health alerts** (`server/dbhealth.go`, `store/dbhealth.go`):
  measured by their own loop under a lease, not inside the alert loop,
  because the alert loop runs on every replica every 20 s and must stay
  cheap and never block on exec; the loop writes the latest values into
  `flotila/db-health/<db>` and the alert loop only reads them, the same
  split as the transaction ID age. A minute per database bounds the exec
  traffic (one exec per database, one more per replica). A postgres
  replica's lag is zero when it applied all the WAL it received:
  `now() - pg_last_xact_replay_timestamp()` alone grows on an idle
  primary and would fire on a healthy replica. A replica that stopped
  replicating is observed as over any threshold, since its lag is
  unbounded; one whose exec failed is skipped (unknown is not lagging). The
  longest transaction leaves out backups' dumps (a long transaction by
  design) and maintenance statements, and its statement text stays out of
  alert details (they go to chat channels); the database page shows it
  only to deployers with the `addons` scope, like the insights.
- **Volume data in copies** (preview data mode `volumes`,
  `server/volumedata.go`): the record is queued before the copy is made,
  and putApp creates an app with a waiting record already held
  (`App.Filling`, rendered like a volume restore: count 0), so no
  instance ever writes into a volume that is about to be overwritten and
  the deploy of the copy simply waits. The restore is the existing
  volume restore job pointed at the source app's snapshot: snapshots
  store paths as `/data/<service>/<volume>`, not host paths, so they
  restore into any app with the same service and volume names. Services
  are filled one at a time because an app has one restore job ID.
- **Project digests** (`Project.Digest`, `server/digest.go`): the
  summary is computed from what is already recorded (the event log for
  deploys, builds, alerts and incidents with the DORA code for the
  delivery numbers, uptime sums, SLO measurement, the cost estimate, the
  edge's last certificate check) at send time, not collected as it
  happens, so a digest can be previewed for any period and adds no
  bookkeeping to the other loops. Delivery reuses the channels: an event
  `digest` whose text is the summary, with an HTML part for email
  (multipart/alternative). The per-project state keeps only the due time
  last sent, which makes the loop idempotent across replicas and restarts.
- **Health checks** (`server/health.go`): each check reuses what a page
  already computes (the cluster view, the edge's certificate probes, the
  components' state, backup job children, drill records) through the
  handlers called in-process, so the checks and the pages cannot
  disagree. Clocks come from each node's host stats timestamp against
  this replica's (less half the round trip). The hourly run keeps only
  the last statuses and the transitions to fail in `flotila/health`;
  notifications read those like other recorded events, at most one per
  check a day, so a flapping check does not page every hour.
- **Password rotation** (`Database.Rotate`): the running server takes the
  new password from the rotation itself (exec on the primary: `ALTER USER`,
  `ACL SETUSER`), so with rotation on the db task's password template is
  rendered with `change_mode = noop`: a variable change must not restart
  the database (the env only matters when the data directory is created,
  and a restart later reads the new value anyway). That costs one restart
  when rotation is turned on, and a rotation refuses (409) until the
  running job has the noop template. A run claims
  `flotila/db-rotations/<id>` with check-and-set and writes the new
  password into it before touching the database (`pending`, `applied`), so
  a replica that dies midway leaves enough for the loop to finish: before
  `applied` a failure changes nothing and is recorded, after it the
  variables are retried until they take it (the database already has it).
  Then the database's variable (`SetDBVars`, keeping the replica keys),
  `syncDBBackup`, and every link variable `nomad/jobs/<job>/<group>` with an
  item named after the database: services, cron, release and run jobs,
  found by listing instead of from the app records so jobs of any kind are
  covered; their templates restart the apps with a splay. `${{db.URL}}`
  references change the resolved env's digest, and `refreshEnv` redeploys
  those apps. MySQL (`RETAIN CURRENT PASSWORD`) and Redis (a second ACL
  password) keep the old one for a 5 minute grace, ended by the loop;
  Postgres and MariaDB have no dual passwords, so new connections with the
  old one fail until each app restarts: the trade-off is documented rather
  than hidden behind a second user, which would change the user name apps
  connect with. Replicas are refused for now (each member's password and
  the replication user would need the same dance).
- **Disaster recovery**: `bootstrap.sh --restore` loads a snapshot into a
  new first node. The snapshot replaces the whole Raft state, so the new
  node's ACL bootstrap is reset (the old tokens come back), its client
  re-introduces itself with a fresh identity (the old node IDs and keyring
  are restored), the old nodes are purged and their volumes dropped from
  the state; databases are then saved again (new volume) and restored from
  their backups. install.sh, run after it, writes the new cluster's
  secrets (control-plane token, edge Consul token, join bundles) over the
  restored ones. An encrypted snapshot is decrypted first with the
  identity from `--snapshot-key` (by the release image's flotila binary);
  the restored snapshot job keeps the old recipient, so the same key goes
  on opening the new cluster's snapshots.

### Users and access
- Users in `flotila/users/<name>` (role, PBKDF2-SHA256 hash, 600k rounds),
  API tokens in `flotila/tokens/<user>/<id>` (only a SHA-256 of the 192-bit
  secret). Nothing in memory: any replica serves any request.
- Sessions are cookies `user|gen|exp|id` + HMAC with a cluster key in
  `flotila/system` (created once, check-and-set). The user is loaded on every
  request, so a role change, password change (`gen` bump) or deletion applies
  immediately on all replicas. `id` names the session's record in
  `flotila/sessions/<user>` (one variable per user, check-and-set, at most 50
  records, expired ones pruned on write): created, last seen (written at
  most every 5 minutes), address, user agent, how it signed in. Deleting the
  record revokes the session; each replica remembers a found record for 10 s,
  so a revocation reaches all replicas within that time at the cost of one
  variable read per session per replica per 10 s. A sign-in whose record
  cannot be written (no quorum, read-only) still gets a cookie, without the
  id, as before records existed: sign-in must keep working when the cluster
  is degraded. Such sessions (and those of older releases) are ended by
  "revoke all", which also bumps `gen`.
- Cookie: HttpOnly, SameSite=Strict, Secure behind TLS; cross-origin writes
  refused. API tokens go in `Authorization`, never in a cookie.
- Failed logins: 5 per account and 20 per address in 5 minutes, per replica.
  (An attacker can lock an account's password login for 5 minutes; tokens and
  `FLOTILA_TOKEN` are unaffected.)
- **Sign-in history** in `flotila/signins/<user>` (one variable per user,
  check-and-set; `server/signins.go`, `store/signins.go`): the newest 100
  attempts of 90 days, at most 50 of them failures, so a flood of wrong
  passwords never pushes real sign-ins out, and up to 40 devices (agent
  summary + /24 or /48 network, last seen) apart from the entries, so
  failures cannot evict a known device and cause false "new device" mail;
  about 25 KiB at worst. Only attempts on existing accounts are written:
  a guessed username creates nothing (an attacker cannot fill Raft with
  records), and the per-replica throttle caps the writes per account. The
  first recorded sign-in sets the baseline (`since`) and is not "new", so
  upgrading does not mail every user. `auth_failures` fires on the attempt
  that makes the fifth failure since the last success within 15 minutes:
  the check-and-set write makes that one attempt on one replica, so no
  claim in the notify variable is needed, and both events are sent by the
  replica that served the sign-in rather than found by the notify loop
  (scanning every user's history every 20 s would cost more than the
  events are worth). The user's email is their email contact methods, else
  an SSO-linked email, through an existing email channel's SMTP: users have
  no email field of their own. CI token exchanges are not recorded: they
  have no account and are already `LOGIN` audit events.
- **Token IP allowlists and the session policy** (`server/clientaddr.go`,
  `server/sessionpolicy.go`): `allow_ips` is checked in `authenticate`
  after the secret (only the holder learns where it works), with 403 (the
  credential is good, the place is not) and a `DENY-IP` audit event at most
  once a minute per credential and address, so a leaked token hammered
  from elsewhere cannot flood the event log. The address is not
  `clientIP` (first `X-Forwarded-For` entry, fine for history and the login
  limiter): `X-Forwarded-For` counts only from a trusted peer (loopback,
  private ranges, the cluster's Nomad nodes, the edge's `TRUSTED_PROXIES`,
  `FLOTILA_TRUSTED_PROXIES`) and is read right to left, so a client that
  reaches the control plane directly or sends its own header cannot pick
  an allowed address; a proxy we do not know makes every request look like
  it comes from the proxy, which fails closed. A token with a list only
  makes tokens inside it and cannot edit lists, or a stolen token could
  mint an unrestricted one. The session policy reuses the session record:
  idle is measured against `last_seen`, already written check-and-set at
  most every 5 minutes, so enforcing it costs no extra writes (the idle
  minimum of 15 minutes keeps that granularity harmless); it is checked
  when a replica re-reads the record (every 10 s), the policy itself is
  cached 30 s, and a read error keeps the last policy (sessions go on
  without quorum, as sign-in does).
- **Step-up re-authentication** (`server/reauth.go`, #704): one table of
  ServeMux patterns (some with a condition: purges) like the scopes table,
  checked in `need()` for browser sessions only; tokens are scoped instead,
  and asking a script for a password would only push people to the root
  token. The time is the session record's `reauth_at` (the sign-in sets
  it), so a confirmation needs no new state and is revocable with the
  session; replicas cache it with the record and read the leader before a
  refusal, so a confirmation through another replica counts at once. The
  window defaults to 10 minutes and lives in the session policy (an
  omitted `reauth_minutes` on a PUT keeps it, so older clients do not turn
  it off). SSO confirms with a fresh round trip (`prompt=login`/
  `max_age=0`, SAML `ForceAuthn`); the session is named in the signed
  state at the start (the strict cookie does not come back on the IdP's
  redirect) and the provider must vouch for that account, never another
  or a new one. The UI retries the request once after the dialog, so no
  form needs to know about it.
- **API token scopes** (`server/scopes.go`): one table maps each ServeMux
  pattern behind `need()` to a scope, and `need()` checks it against
  `r.Pattern`, instead of a third argument on 460 `need()` calls; a unit
  test reads `server.go` so a new route without a scope fails CI, and a
  scoped token on a route missing from the table is refused (fail closed).
  Scopes only take away (the role check runs first), `read` comes with any
  scope so a `deploy` token can follow its own deploy, and identities
  without scopes (sessions, the root token, hooks, workers) skip the check.
  The one route that is two kinds of work, saving an app, is `deploy` with
  a check in `putApp` (where PATCH, apply, promote, clone and approvals
  all end) that refuses an env that differs from the stored one without
  `env`; a PUT that omits `env` keeps it, so image-only CI needs only
  `deploy`. MCP and in-process calls carry the caller's identity, so they
  inherit the scopes; a CI rule's scopes are read from the rule on every
  request, like its allowlist, so narrowing a rule narrows tokens already
  given.
- **API rate limits** (`server/ratelimits.go`): token buckets in each
  replica's memory, not in Nomad Variables: a shared counter would mean a
  Raft write per request, which is the load the limits exist to prevent.
  The price is that a client spread over N replicas gets up to N times the
  limit, which is documented and fine for "runaway client" protection.
  Buckets are keyed by credential (session ID, token ID, CI rule, deploy
  hook), not by user, so one user's noisy CI token does not lock them out
  of the UI. The check sits in `need()` right after authentication (a
  forbidden request still costs a token) and failed authentication counts
  against the client address like the routes without sign-in, so guessing
  tokens is throttled too. The root token, dev mode and in-process calls
  (`s.internal`, marked by a context key) are exempt so environment copies
  and `apply` cannot trip over their own fan-out; MCP tool calls are
  counted because the outer `/api/mcp` request is not. Edge calls
  (`/_flotila/...`) are not limited: every request to a `sign_in` app
  passes through them from one edge address. Defaults are high (1200
  reads/min) because the UI polls; refusals are audited once a minute per
  credential and class so a runaway client cannot flood the event log.
- **Two-factor policy** (`server/twofapolicy.go`): the verdict is worked
  out per request from the user record `authenticate` already reads and the
  policy cached 30 s, so nothing is stored per user and enrolling lifts the
  limit at the next request. Only browser sessions are limited: tokens are
  made for automation that cannot answer a second factor, and their own
  limits (expiry, allowlists) cover them. A limited session is still a
  session (not a 401), so the user can enroll without signing in again;
  `need()` lets through only `/api/me`, TOTP, passkey and session routes,
  and the paths that authenticate on their own (MCP, the edge's sign-in,
  private status pages) refuse it too, or a limited session could reach
  apps behind `sign_in`. Token creation is refused while limited, or the
  limit could be stepped around with a token. The grace period counts from
  `since` (set when the policy is turned on, kept while it stays on) or the
  account's creation, so a new hire gets the full period. A stored policy
  that does not validate reads as off: a broken record must not lock every
  user out, and the root token is never limited.
- **Token expiry** (`server/tokens.go`): `expires_at` on the token record,
  checked in `authenticate` after the secret, so only the holder learns the
  token expired. The maximum lifetime (`flotila/token-policy`) is checked
  at creation only and never rewrites old records: a cluster that sets it
  later must not cut off CI tokens made under the old rules without
  warning; admins find them in the unused list instead. `last_used` is a
  check-and-set write on the token's own record (a plain write could
  re-create a token revoked a moment earlier), at most once an hour per
  token and replica, in the background, skipped in read-only mode: a
  request never waits on Raft for it, and a busy CI token costs one write
  an hour, not one per request. Expiry events come from the notify loop
  (`tokenEvents` over every token, a stale prefix list), keyed
  `token/<id>/expiring-7d|expiring-1d|expired` and found only while the
  moment is inside the loop's 24-hour window, so the claim's seen keys
  (kept 25 hours) make each one fire once. The owner gets them even
  without preferences (event field `owner`, `notifyUsers`), by their
  subscribed `via` or else email; preferences of other users never carry
  them, since they have no project to scope them by.
- `FLOTILA_TOKEN` stays a break-glass admin ("root"). With no token and no
  users the API is open, but only with `FLOTILA_DEV=true`: a production
  control plane refuses to start without a token (`CheckStartup`), since
  an empty variable would otherwise open the cluster until someone made a
  user. **Hardening** (`server/hardening.go`): the root token can be
  restricted to break-glass use, which means a reason header on every
  request (a websocket subprotocol for browsers) rather than refusing it:
  the point of the token is that it always gets an operator in, so the
  restriction only applies while an enabled admin user exists, and the
  mode is cached 30 s per replica and treated as restricted when it was
  never read (a replica never loosens it on a Nomad error). Uses are
  reported once a minute per address and reason per replica, because a
  browser session is hundreds of requests; writes carry the reason in the
  audit log one by one. The admin allowlist lives in the edge variable
  (`ADMIN_ALLOW`), not in flotila's job, so changing it never restarts the
  control plane and bootstrap.sh can write it without the API (the way
  back after a lockout); the edge enforces it on the `flotila` route only,
  leaving open the paths that carry their own secret, and a value that is
  not a list of addresses closes the UI rather than being pasted into the
  Caddyfile. The control plane does not enforce the list itself: on the
  private network it must stay reachable (the documented way in), and
  that network is trusted anyway (docs/guide/hardening.md).
- Every write is logged: `audit user=… via=session|token|root method path`.
- **Browser security headers** (`server/secheaders.go`, #703) are set
  before the handler runs rather than filled in on the way out: a handler
  with its own policy (status pages, the embed widget, badges) just
  replaces them with `Set`, and streaming and websocket handlers keep the
  plain ResponseWriter (no wrapper that has to forward Flusher/Hijacker).
  The UI's CSP has no inline scripts (the theme script is a file,
  `web/public/theme.js`); styles stay `'unsafe-inline'` because xterm.js
  adds `<style>` elements and the templates use style attributes, which
  cannot run code. The headless Chrome tests read `uiCSP` from the Go
  source and serve the build with it, failing on any
  `securitypolicyviolation`, so a change that needs a looser policy shows
  up there first.
- A token narrower than its account (limited to projects, or capped to a
  role below admin) creates no tokens and changes no allowlists: a token's
  own limits are not copied onto what it makes, so letting it make one
  would hand it the account's full access. Tokens an expiring token makes
  for its own account expire no later than it. Sign-in throttling and the
  addresses in sign-in history and sessions use the same client address as
  allowlists (`X-Forwarded-For` only through trusted proxies).
- **2FA (TOTP)** for password sign-ins: RFC 6238 (SHA-1, 6 digits, 30 s,
  ±1 step), the last used step is stored so a code works once; 10 recovery
  codes stored as SHA-256. Using a code (and a passkey sign-in challenge)
  is written check-and-set on the user's record (`store.UpdateUser`), the
  check repeated on the record being written: two replicas given the same
  code at once must not both accept it. Confirming 2FA bumps `gen` (other sessions end).
  API tokens are a second factor of their own and are not asked; only a
  password session can change its own 2FA. While read-only (an upgrade is
  migrating) a TOTP code signs in without being recorded and recovery codes
  are refused, since nothing can be written.
- **Passkeys** (WebAuthn) on the user record, verified by `internal/webauthn`
  with the standard library. With attestation "none" the registration is
  only as trusted as the signed-in user making it, so the browser's
  exported public key (SPKI, `getPublicKey()`) is taken instead of decoding
  the CBOR COSE key: no CBOR code, no dependency. Checked: client data
  (type, challenge, origin = the public URL), RP ID hash, user present
  (verified for passwordless), the attested credential ID, the signature
  and the counter (a non-zero counter must grow: cloned authenticator).
  Challenges travel in a signed state (5 min), so any replica finishes what
  another started; an accepted sign-in challenge is stored on the user until
  it expires (once only). Passwordless sign-in uses discoverable
  credentials and a random user handle (not the name). For users with TOTP
  a password sign-in's 401 carries a "2fa" passkey request; it is issued only
  after the password was right. Adding a passkey needs a session younger
  than 15 minutes or the password: a stolen cookie must not become a
  lasting credential.
- **SSO** providers in `flotila/sso/<name>`: any OpenID Connect issuer
  (authorization code + PKCE S256, nonce; the ID token comes straight from
  the token endpoint over TLS, so its signature is not checked, OIDC Core
  3.1.3.7) or GitHub OAuth (verified emails, orgs). The state travels in a
  signed cookie (`Path=/api/sso/`, SameSite=Lax, 10 min), so any replica can
  finish a sign-in another one started. A user is linked by email/login
  (`sso` on the user) and the provider's subject is pinned on first use;
  `auto_create` makes accounts only when the provider is limited by domain,
  org or group. SSO leaves 2FA to the provider and ends in a normal session.
- **Invites** in `flotila/invites/<sha256 of the token>` (`server/invites.go`,
  `store/invites.go`): the token (32 random bytes) is never stored, like
  deploy hooks and badges. Accepting is a check-and-set delete of the
  record read from the leader, then a check-and-set create of the user:
  two posts of one link make one account, and a name taken in between puts
  the invite back. The public routes count unknown and expired tokens as
  failed sign-ins of the address (the login limiter), so links cannot be
  guessed at speed. An invite's TOTP secret is handed out signed with the
  session key and bound to the invite's hash, so the client cannot choose
  its own and any replica can check it. SSO acceptance puts the token into
  the signed sign-in state (OIDC, GitHub and SAML alike) and links the
  identity to the new account at the callback; the provider's limits still
  apply and `auto_create` is not involved, so an invite never widens who
  the provider lets in. There is no cluster-wide "2FA required" setting
  yet, so the invite carries `require_2fa`. A used invite is deleted, not
  marked: `invite_accepted` in the event log is its record.
- **Browser login of the CLI** (`server/cliauth.go`, `store/cliauth.go`)
  is a device flow like OAuth's, without OAuth: the CLI asks without
  signing in and gets a short user code (8 letters without vowels) and a
  32-byte device secret; the record is named by the code's hash and keeps
  only the secret's hash. The user code is what a human compares: the UI
  page shows it next to the computer's name and address, so a login link
  someone else sends is recognisable as not yours. Approving takes a
  browser session (an API token could otherwise mint tokens for others) and
  makes an ordinary API token, so expiry, scopes, revocation and the token
  policy need nothing new. The token is stored only sealed to an X25519 key
  the CLI made for this login (`internal/seal`), so the record never holds
  a usable token, and the poll that shows the secret takes it with a
  check-and-set delete: handed out once. Creating requests and wrong
  secrets count in the login limiter per address (IPv6 per /64), and at
  most 500 wait; expired ones are removed by the next request (found by
  their create time), so no loop is needed. A token approved at the last
  moment waits 2 minutes past the expiry for its poll; one nobody
  collected is revoked when its request is removed.
- **SAML** providers keep the IdP's metadata in the provider record
  (fetched from `metadata_url` on save, so a rotated certificate needs a
  save). Signature checking (goxmldsig, through gosaml2) is the one part of
  sign-in flotila does not write itself: XML signatures are easy to get
  wrong (wrapping, canonicalization). Only SP-initiated sign-in: the
  AuthnRequest ID goes into the signed state cookie, and the assertion's
  `InResponseTo` must match it. The IdP posts the response cross-site,
  where a SameSite=Lax cookie is not sent, so the ACS validates the
  response, puts the identity into a signed 2-minute blob and redirects
  (303) to a GET of the callback, a top-level navigation that carries the
  cookie; only there are the two compared and the session issued.
- **SCIM** per provider at `/api/scim/<name>/v2`, outside `need()` (the
  caller is the IdP, with the provider's token, stored as SHA-256 in the
  provider record), but with the same read-only guard and audit
  (`scim:<name>`). Users are flotila accounts (`scim` = the provider,
  `disabled`), groups are teams marked with the provider: SCIM owns their
  name and members and `PUT /api/teams` keeps those, while bindings stay
  the admins'. SCIM never sets roles, so a compromised IdP token can
  create viewers (or the provider's `auto_create` role) and lock people
  out, but not raise anyone's role. `disabled` is checked wherever a user
  is loaded for a request (session, token, password and SSO sign-in) and
  bumps `gen`.
- **SSO group mappings** (`group_mappings` on the provider,
  `server/ssogroups.go`): unlike SCIM they do set roles, but only what an
  admin wrote into the mapping, so the provider decides who, never how
  much. Ownership is what makes removal safe: the per-provider record on
  the user (`sso_groups`: last groups, the teams it added, its project
  roles) is the only thing a sync may take back. Project roles therefore
  stay in that record, apart from `bindings`, and `identityFor`/`topRole`
  add them in: a sync can neither raise nor lower a binding an admin set,
  and an admin's edit cannot be clobbered. Team memberships must live in
  the team (teams are read per request), so the record lists the ones the
  provider added; one that existed before is never claimed, and one that
  another provider of the same user also gave stays until both drop it.
  A failed sync refuses the sign-in (a revoked group must not keep its
  role). Mapping changes, provider removal and unlinking re-run the sync
  from the stored groups at once instead of waiting for each user's next
  sign-in, so a removed mapping is not a latent grant.

### Projects

A project (`flotila/projects/<name>`) lists its environments; apps and
databases belong to one environment of one project, which is part of their
ID and cannot change. Copying an environment re-runs the normal create
handlers as the calling user, so validation and scoping are the same as by
hand. A user record may list `projects`: the middleware then
refuses (403) any `/api/apps/{name}` or `/api/addons/{name}` request for a
resource of another project, lists are filtered, and writes must be inside
the user's projects. Links and clone sources are checked the
same way; a cross-project link made by an admin stays editable. The user is
loaded on every request, so a change applies at once. Projects do not
isolate workloads from each other at runtime (same Nomad namespace, same
network): they limit who can operate what through flotila. Environments
are not Nomad namespaces either; that would isolate them better but move
variables, volumes and ACL policies per namespace.

**Roles in projects** (bindings on the user and on teams) only raise the
account role in one project, so the old `role` + `projects` records keep
their meaning and no migration was needed. Teams live in one variable
(`flotila/teams`, an item per team) so authenticating a user costs one
more stale read, not one per team. `need()` works out the project a request
is about from its path (the stored app or database, the first part of a
new ID, or `{project}`) and checks the role there; requests about no
single project use the account role. Handlers that take a project from the
body check it with `sees()`, which also requires the route's role in that
project, so a viewer binding cannot be used to deploy with a deployer role
from elsewhere. Rollouts and watches store the projects where their creator
may deploy, not the ones they see. Deployer routes whose project is in the
body or in a stored record (rollouts, watches, checks, status pages,
templates, apply) use `needAny`: the best role in any project gets the
request in, and the handler scopes each project with `sees()` (and
`everywhere()` instead of "no project limit" for the shortcut that skips
per-project checks). `needAny` refuses admin routes by construction. Tokens can be
limited to projects (then they see nothing else and are read-only
outside any project) and capped by role; a quota change needs a global
admin, since a quota is what limits a project's own admins.

Quotas (`quota` on the project) are checked by flotila on every save of
an app or database, not by Nomad: Nomad's resource quotas are an
Enterprise feature and per namespace, and every project shares
`default`. Reserved = instances × resources (an autoscaled service at its
max, since the autoscaler may get there without a save) plus databases;
short jobs (cron, release, runs) are left out. A save is refused only when
it grows a resource past the limit, so lowering a limit never blocks
unrelated changes or stops anything. Two saves at the same moment can both
pass (no lock across records); the limit is a guard rail, not
accounting. Dynamic host volumes have no size flotila controls, so
`volume_gb` limits what they hold as last measured (hourly), and only new
volumes are refused at it: a write cannot be refused for data an app
already wrote, and stopping a service for its disk use would be an outage
the quota was meant to prevent. A volume not measured yet counts 0 rather
than a guess, so the check never refuses on an invented size; the price is
up to an hour in which the sum can pass the limit. The same numbers feed
the `quota_exceeded` alert (percent of the quota, 100 by default) so the
owner hears about it before the next new volume is refused. Running usage comes from the autoscaler's
Prometheus when it is there.

### Image watches
Every replica looks every minute; a due watch is taken with a lease
(check-and-set) like a rollout. A check lists tags once per repository,
picks per app the newest tag its policy allows and groups apps by target
image, one rollout per group (`selector.apps` restricts a rollout to those
IDs). The result is kept per app with the rollout it started, which is how
a failed tag is not retried and how notifications are sent once.

### Templates
A template expands to the databases and apps of one environment and goes
through the projects-as-code plan and apply, so it is validated like a file
and creates nothing a plan would not. New host volumes are pinned to the
node with the most free CPU and memory: the job follows its volume, and
Nomad alone may pick a full node, leaving the job unplaceable.

Built-in templates pin an image tag (the `version` param) rather than
`latest`, so a deploy today and one next month run the same code until a
rollout by the `template` label moves them. They never generate an admin
password: a secret param is never shown again, so a generated password
would lock the owner out; the apps whose first visitor becomes the admin
(Metabase, Gitea, listmonk, Directus) say so in their notes. Schema setup
runs where the app expects it: listmonk's install is a release command
(it waits for the new database and runs once per image), the others
migrate on start, with `depends_on` their database so the first start
does not crash-loop while it comes up. Outline keeps attachments on a
volume (`FILE_STORAGE=local`) instead of an s3 service: one fewer moving
part, and volume backups (`backup.kind: volumes`) cover it. Gitea's SSH stays off
because a `tcp_port` service cannot share the web service's volume.

The same rules hold for Grafana, Vaultwarden, Nextcloud, Mattermost,
PocketBase and Forgejo. Grafana is the one exception to "no admin
password": its image always starts with `admin`/`admin` and forces a
change at the first sign-in, so the notes say to sign in right away rather
than inventing a password nobody could read back. Vaultwarden's sign-ups
are a plain param (`signups`, default `true`) because the first account
must be able to register; the notes say to close it. Nextcloud gets its
database and Redis by env parts and an empty web installer that only asks
for the admin, with the whole `/var/www/html` on one volume (the image
copies itself there on first start, so its `start_timeout` is 10 min).
Mattermost keeps `config.json` on its own volume (System Console changes
survive a restart) and moves plugins into the data volume rather than a
volume per directory. PocketBase has no official image; the template uses
`ghcr.io/muchobien/pocketbase`, the most used community build, whose
entrypoint serves `/pb_data` on 8090. Forgejo is Gitea's template with
`FORGEJO__` keys and the image from codeberg.org.

Paperless-ngx, NocoDB, Baserow, Docmost, Immich and Actual Budget follow
them too. Each app takes its databases in the shape it reads: Paperless
by env parts and its own `PAPERLESS_REDIS`, Immich's Redis by parts
(its `REDIS_URL` must be an `ioredis://` base64 blob), the rest the
plain URLs. Paperless and Baserow answer only their public host (Django's
`ALLOWED_HOSTS`, Baserow's Caddy), so their health checks send it with
`health.host`. Immich gets the pgvector image through the database's
`extensions: [vector]`; it creates the extension itself as the
database's superuser. Immich prefers VectorChord, which no image flotila
offers, but its server still accepts plain pgvector. Its machine learning
server is not a sidecar: sidecar tasks get their own Docker network
address, not the app's `localhost`, and apps have no private network.
It is a second app, `<name>-ml`, created only when the `machine_learning`
param says so (a param's `options` and an entry's `when`), and the server
finds it through a service address reference. `when` drops whole entries
and `{when, value, else}` env values after expansion, so a template stays
one YAML document rather than gaining a template language.

Template registries are read over plain HTTPS (a GitHub repository through
raw.githubusercontent.com at a ref), not git: the control plane image has
no git and a registry is just `index.json` plus files. The index carries a
sha256 per file, so one ed25519 signature over the index covers every
template; a public key is optional per registry, and a commit or tag as
`ref` pins it. A refresh writes the templates into Nomad Variables
(`flotila/template-cache/<registry>/<name>`, one variable each: a whole
registry in one could pass the variable size limit) and listing or
deploying only reads that cache, so the gallery works when GitHub is down
and every replica sees the same version. A failed fetch keeps the last good
copy; a file that does not match its hash keeps its old copy only. A
template is addressed as `registry:name`; a bare name resolves custom, then
registries, then built in, so a registry can ship a newer Ghost under the
same name (the label `template=ghost` stays, and rollouts by label still
find every Ghost) while the built-in templates are the offline fallback.
Changing a registry's URL, ref or key drops its cache: nothing fetched
under the old trust may stay.

An app saved as a template (`templates.FromApp`) carries no env value by
default: every value becomes a param, secret-looking keys a generated
secret, and only a project admin may ask for current values as defaults,
because a saved template is readable by every user (the gallery is
global) and the API otherwise never returns env values. Values sit in
the params' defaults, never in the app's body: Expand fills once, so a
value that looks like `${x}` stays literal; a `${x}` already in the app's
settings becomes a param `x` whose default is `${x}` for the same reason.
Linked databases are renamed after the instance (`shop-db` of `shop` is
`${name}-db`, depends_on follows) and domains are required params with no
default, since the current ones are taken. What names this app's place or
holds secrets (basic_auth, env groups, a backup source) is left
out with a note rather than copied into something another project deploys;
edge ports become `auto`, so each deploy takes a free one.

### Projects as code
Plan compares a canonical form of each app and database (defaults filled,
links by name, env by key) built from the file and from the stored record;
apply sends the file's entries to the normal PUT/DELETE handlers, so there
is one validation path. The plan ID is a hash of the changes and the bodies
apply would send; apply recomputes the plan and refuses if it differs.
Secrets never leave the server: export writes nulls, and null in the file
resolves to the stored value on the server. Env groups are planned like
apps (`env_group` changes, ID `project/name` or `project/env/name`) and
ordered around them: written before the apps, since an app may only take
a group that exists, and deleted after the apps, since a group in use
cannot be deleted.

### Ephemeral environments

An environment with a TTL is an ordinary copy plus a record in
`flotila/ephemeral/<project>/<env>` (expiry, who, from where). The record,
not the project, carries the expiry: the project record is written by
admins and by IaC and should not change on its own, and a separate record
gets the usual check-and-set lease, so one replica removes an expired
environment (through `removeEnvironment`, the same path as tearing it down
by hand, as the worker `ttl` with admin rights in that project). A removed
environment's record stays a day with status `removed`, so the
notification collector, which reads records rather than a queue, can
report `env_expired`; `env_expiring` is derived from the expiry the same
way, keyed by it, so an extension warns again. Data fills reuse preview
data (`queueEnvData`).

### GitOps
A project that follows a file in git (`server/gitops.go`) reuses plan and
apply rather than adding a reconciler: a check reads the file, runs
`makePlan` and, in mode apply, `runPlan`, as the worker identity
`gitops:<project>`. Its role is deployer by default, so protected
environments turn changes into approvals and freezes hold exactly as for a
person, and project settings need an explicit `role: admin`. The record
(`flotila/gitops/<project>`) holds the config and the last check, and its
own lease, so any replica checks a project and only one at a time; pushes
arrive through the connections' existing webhooks and mark it due, the
interval covers URLs and lost webhooks. What is applied is keyed by the
file's hash, not the commit: a commit that does not touch the file
changes nothing, and drift (a change made in the UI) is reported rather
than undone, because undoing a human's fix during an incident is worse
than a stale file; `self_heal` opts into that. Secrets stay out of git:
`${NAME}` is the CLI's and refused here, `null` keeps the stored value.
Files come from the forges' contents APIs with the connections' tokens,
so the control plane needs no git binary.

- **Sealed values** (`internal/seal`, `server/seal.go`): secrets that must
  be in the file are encrypted to one cluster key pair (X25519, private key
  in `flotila/seal-key`, newest first) as NaCl sealed boxes, the
  construction Kubernetes' Sealed Secrets and GitHub's secrets API use:
  anyone with the public key seals, offline, and only the control plane
  opens. One key for the cluster rather than one per project keeps rotation
  and backup to one variable; the payload binds the env key name and
  optionally the project inside the ciphertext, which gives the scoping a
  per-project key would (a value pasted under another key or into another
  project's file is refused) without a key per project to rotate. Opening
  happens once at the top of `makePlan`, so the diff, the plan ID, approvals
  and apply all see plain values exactly as if the file had them: a
  re-sealed value is no change, and nothing downstream knows sealing
  exists. Rotation prepends a key and keeps the old ones for opening; old
  keys are deleted only by hand, because the server cannot know which
  files in which repositories still hold their values. The format carries
  a version (`sealed:v1:`) so a later construction can coexist. `POST
  /api/seal` seals on the server for the UI, since browsers have no
  XSalsa20; the value crosses TLS to the one party that can open it anyway.
- Pull request plans (`server/gitopsprs.go`) run the same read-only
  `makePlan` on the request's file and keep no comment IDs: the comment
  is found again by a hidden marker per project, so one comment per
  request survives restarts and replicas, and a human can delete it to get
  a fresh one. The record keeps only the open requests that were planned
  (dropped on close), which is also how a request that stops changing the
  file gets one last update without listing comments on every unrelated
  request. "Changes the file" comes from the host's changed files
  (merge-base diff), not the file's content against the branch, so a
  request is not blamed for edits merged after it branched. The status
  context is `flotila/plan/<project>` because two projects may follow
  files in one repository. Forks are skipped: the plan names the
  project's apps and settings and would be posted where the fork's author
  reads it.

### docker-compose import
`internal/compose` converts a compose file into a `flotila.yaml`, never into
API calls: the result goes through plan/apply like any file, so there is no
second validation path. Database images (postgres, mysql/mariadb, redis)
become databases and env vars that point at them become links; services
with the same image and build merge into one app with several services.
Anything without an equivalent is a warning, not an error.

### Heroku and Render import
`internal/paasimport` follows the compose importer: a `flotila.yaml` and
warnings, never API calls. Heroku apps and Render's native runtimes are
built from git with Railpack (the buildpack equivalent: language
detection, and `RAILPACK_BUILD_CMD` carries Render's `buildCommand`), so
a missing repository is a `${GIT_REPO}` placeholder rather than a guessed
image. Secrets the platform would generate are generated at conversion,
because flotila.yaml has no generator and the file is the only output;
values the platform asks for at setup become `${NAME}` placeholders that
plan refuses to send unfilled. A Render cron job has no service: it joins
the app built from the same code (runtime, repo, branch, root) as a cron
entry, or gets an app of its own with a count-0 service, since a cron
entry belongs to an app. `fromService` references to services become
`${{app.web.HOST}}`-style service addresses or `${{app.KEY}}`.

### Install from bare servers
`deploy/bootstrap.sh` (POSIX sh, idempotent: state in `/etc/flotila`) installs
Docker, Nomad and Consul from the vendor repositories, keeps Nomad, Consul and
task ports on the private address, enables Nomad ACLs with client
introduction tokens, gossip encryption and mTLS (Nomad RPC + HTTPS API,
Consul RPC with auto-encrypt for client agents; CAs made on the first node)
and an iptables host firewall, then runs `deploy/install.sh` on
the first node. A node joins with a 24 h ACL token that reads only the
Nomad variable `bootstrap/join` (gossip keys, agent certificates, an
introduction token) over HTTPS, trusting the server by a pinned public key:
no secrets in the join command, and no CA key leaves the first node.
`--client` nodes read `bootstrap/join-client` instead (no server
certificates). The agent certificates are shared per role (one server, one
client certificate); per-node certificates would need the CA online.
Consul ACLs deny by default; anonymous may read nodes and services (DNS,
humans on a node). Nomad gives a template no token at all unless its task
has a `consul {}` block, so tasks that look up services carry one (the edge;
in `render`: apps with database links, DB backups and restores) and get a
token through workload identity (auth method `nomad-workloads`, JWKS from
the local Nomad server; role `nomad-<namespace>-tasks`: read nodes and
services). Job services register with per-service identities. Agents share
one token. The edge's own token (KV `flotila/caddytls/`, sessions for its
locks) is `CONSUL_HTTP_TOKEN` in its variable. Nothing but the edge can read
KV: certificates and keys live there. The first three nodes become servers. Release images are
multi-arch on GHCR (`release.yml` on `v*` tags; the edge image is versioned
separately in `deploy/caddy/VERSION` and published by `edge.yml`, since
compiling Caddy with its plugins is the slow part of a release and it
rarely changes); tested in systemd
containers (`test/bootstrap`).

- **One server with only a public address: a dummy interface, not
  `--allow-public`.** Most first installs are one cheap VPS. Binding Nomad and
  Consul to the public address would put their APIs one firewall rule away
  from the internet; a dummy interface (`flotila0`, `10.250.0.1/32`, a
  systemd oneshot before Docker/Consul/Nomad) gives them an address no other
  machine routes to, so the cluster code (advertise addresses, task ports,
  Consul catalog, firewall by interface) is the same as on a private network
  and the firewall stays closed. Chosen automatically only on a fresh first
  node without a private address; a joining node without one still stops.
  The price: such a node cannot take more nodes (no join command, no
  autoscaling join settings) until it gets a private network and moves to it
  with `--private-ip` (`test/bootstrap/single.sh` walks through it).
- **Preflight before anything is installed, sized from the job files.** The
  memory/CPU/disk numbers are the `resources`/`ephemeral_disk` blocks of
  `deploy/jobs` summed per what this run installs (logs, autoscaler, backups,
  tracing), plus the Nomad client's `reserved` block. Failing late (a logs
  store that never places on a 2 GB VPS) is worse than failing first with the
  fix. Hard failures are what breaks the install (memory, disk, ports 80/443,
  outbound HTTPS, a clock minutes off); DNS of `--domain` only warns because
  a CDN or NAT legitimately points it elsewhere. `--skip-preflight` exists for
  the cases the numbers do not know.
- **`reserved` is computed once and kept in node.env.** CPU MHz read from
  cpufreq or `/proc/cpuinfo` moves with frequency scaling; recomputing on each
  run would rewrite nomad.hcl and restart Nomad on a no-op re-run. Only fresh
  nodes get one: a node from an older bootstrap.sh keeps 0 (no block), since
  an upgrade run by the node agent must not shrink what a full cluster can
  place.
  `CENTRAL_LOGS`/`APP_AUTOSCALING`/`LOGS_MAX_DISK_MB` are kept the same way, so
  a later run (or an upgrade by the node agent) does not install what a small
  server was set up without.
- **The summary reads flotila's own health checks** (`GET /api/health/checks`
  with the install token, the same as `flotila doctor`) instead of a second set
  of checks in shell; the CLI is not on the server. On a single node the Raft
  and edge single-point-of-failure warnings are labelled as expected.

### Cluster autoscaling
An autoscaling group adds between min and max servers to a Nomad node pool,
counting only those it made (counting people's own nodes too made a group
with a low range deaf to load; migration 6 converted the ranges),
with Hetzner Cloud servers (`internal/autoscale`: the decision as a pure
function, and the Hetzner API client; `server/autoscaling.go`: the loop).
Like nomploy's autoscaling groups, and not the Nomad Autoscaler: its
Hetzner plugin is a stale community project, and flotila already has what
the decision needs (Nomad's view of the pool) and a lease per item for
running exactly once. The model is a desired count: converge first (add a
server, or drain and delete one the group made), and only at desired let
load move it by one per cooldown: CPU or memory *reserved* by allocations
over a threshold, or an evaluation blocked for room in the pool, raises
it; reserved load under both down thresholds that would still fit on one
node less lowers it. Reserved rather than used resources, because the
scheduler places by reservations: a pool can be full while idle. Servers
the group made carry the label `flotila-group=<name>`, and only those are
ever deleted; nodes are matched to servers by name (= hostname = Nomad node
name). A new server's user data runs `bootstrap.sh --join --client
--node-pool`, with a join JWT and an introduction token the control plane
makes for that node name (so its policy has `node` write), both valid only
as long as the server may take to join. The control plane cannot create
ACL tokens (that needs a management token), so bootstrap.sh on the first
node sets up a Nomad JWT auth method `flotila-join` trusting an ECDSA P-256 key (Nomad reads no Ed25519 keys)
it keeps with the pin and script URL in `flotila/cluster/join`; flotila
signs JWTs with it on the stdlib (`server/jointoken.go`) and the new node
logs one in as a 10-minute token with the policy `flotila-join-client`
(read the client bundle only). That keeps every credential in user data
short-lived without a rotation loop, and a JWT per server rather than one
shared secret. Before v0.28.0 bootstrap.sh stored a non-expiring ACL token
instead; the control plane still uses it while no key is stored, and the
next bootstrap.sh run revokes it (by name, so repeating is safe), unless
it installs a release older than join JWTs (`--version`). The user data is
readable from the server's metadata service; containers are firewalled off
it. No SSH from the control plane: nothing to keep in it but the Hetzner
token, which is a cloud account of its own (`flotila/clouds/<name>`) that
groups name: one token per project, replaced in one place, and the group
form lists the project's real options through it (and a changed group is
checked against them) instead of asking for IDs from the Hetzner console. A server that has not joined in 20 minutes is deleted, so a broken
image or script costs one server per attempt, not a pile of them.

- DigitalOcean groups (`autoscale.DigitalOcean`, fake `autoscale/dotest`)
  sit behind the same `cloud` interface as Hetzner, bound to the group's
  template in `cloudFor`, so the loop and `Decide` do not know the
  provider. A group's provider is which template it carries (`hetzner` or
  `digitalocean`), checked against its account's provider rather than
  stored twice. DigitalOcean has no label selector that fences deletes, and
  one API token sees every droplet of the team, so a droplet counts as the
  group's only with both `flotila-autoscaling` and `flotila-group:<group>`
  and the `<group>-` name prefix, and `Delete` re-reads the droplet and
  refuses otherwise (the ID in a removal record is not trusted on its own);
  user tags may not start with `flotila`. The API base URL is a package
  variable only tests and the bootstrap fake change
  (`FLOTILA_TEST_DIGITALOCEAN_ENDPOINT`, logged as a warning), redirects
  are not followed and pages are asked for by number, so the token never
  goes anywhere but DigitalOcean. Errors of a failed create pass through
  `redactSecrets` (user data, join token, introduction token) before they
  reach the group's events.

### Cluster page
`server/cluster.go`. Nodes, Raft servers (autopilot health, so the
control plane's policy has `operator` read), drain, eligibility. Adding a
node prints the same client join command the autoscaler puts in user data,
with a 24 h join JWT and a 24 h introduction token for the pool: the admin runs it on the new
machine, so flotila needs no SSH access and keeps no keys. Removing a node
purges it from Nomad only when it is down (a live one would register
again); Raft servers are left to their own agents. Upgrades of the
agents on the nodes are not done from here yet: they need root on each
machine, which the control plane deliberately does not have: see Rolling
upgrades.

The placement mode (binpack or spread, `server/schedulermode.go`) is
switched by the agent on the first node with the management token kept
there, not by the control plane: Nomad's `operator` write, which the
setting needs, also saves snapshots and reads the keyring, so it would hand
every secret to whoever takes over a replica. The agent accepts only the two
values and applies a request once, so a later change by hand lasts.

A rebalance (`server/rebalance.go`) moves what already runs. The plan is a
greedy one over reserved CPU and memory per pool, shown before anything
happens and compared again at the start. Nomad has no "move there": the old
node is made ineligible until the replacement is placed, so nothing goes back
to it (a sticky disk always would), and Nomad picks the node. The closed node
is in the record before it is closed, so a replica that dies in between leaves
the opening to the next one. The disk of a moved instance is fetched by the
new node's Nomad client from the old one's over HTTPS under the name
`client.global.nomad`; server nodes use their server certificate there, which
therefore carries both names (`server_cert` in `deploy/bootstrap.sh` signs
older ones again with the same key).

### Rolling upgrades
`server/upgrades.go`, the agent in `deploy/bootstrap.sh`. A node agent
(`flotila-agent`, systemd) polls `flotila/cluster/ops/<node id>` every
15 s and reports in `flotila/cluster/agents/<node id>`; its ACL token
(in the join bundles) reads operations and writes reports only. The
agent knows two operations and builds every command itself: Nomad and
Consul package versions (`x.y.z`, HashiCorp's apt repository), or
bootstrap.sh of a flotila release (from GitHub, `--version` on the first
node). So whoever can write operations (the control plane) can choose a
published version, not run commands as root. Polling rather than a
push: nodes need no listening port, and an agent that is down simply
times the step out.

The run lives in `flotila/cluster/upgrade`; every replica advances it
with check-and-set and no lease: an operation's ID is the run, step and
attempt, and an agent carries out each ID once, so two replicas sending
the same step is harmless. A step is done when the agent reported
success (with the versions it now has), the node is ready and Raft is
healthy; then the next node gets its operation. Servers first, the
leader last (one leader election), then clients; flotila upgrades start
on the first node, since its bootstrap.sh applies the release's ACL
policies and jobs, including the control plane doing the upgrade: the
run continues on the new replicas. Nomad and Consul restart in place:
Docker tasks keep running and Nomad picks them up again, so nodes are
not drained.

### Scheduled node maintenance
`server/nodemaint.go`, `store/nodemaint.go`. A window is a record of its
own (`flotila/node-maintenance/<id>`), not state on the Nomad node: Nomad
has no notion of a future drain, and a record keeps the reason, who
ended it and the history for notifications after the node is gone. The
loop (30 s, every replica) needs no global lease: each status change
(scheduled → active → ended) is a check-and-set write with the writer's
lease, then the Nomad call, then `applied`; a replica that loses the
write skips, one whose lease ran out is retried by another. "End now"
runs the same step in the request. Ending lifts any drain and marks the
node eligible (whoever drained it meanwhile): the window owns the node
for its time. node_down is muted by checking the active windows in
`alertConditions` rather than creating a silence, so nothing is left
behind when a window is cancelled or ends early. The single-node check
(no other ready, eligible node in the pool) runs at scheduling and again
at the start, since the cluster may have changed; `force` skips both. A
rolling upgrade working on the node goes first (the window waits) since
its step checks that the node is ready and Nomad restarts there.

### Node meta
`server/nodemeta.go`. Labels go through Nomad's dynamic node meta API
(`/v1/client/metadata`), not a flotila record: Nomad keeps them in the
client's state, the scheduler reads them for `spread` and `${meta.*}`
constraints at once, and they survive a control plane that is gone. The
cost is that the node must be up (the client applies it) and Node.Info
lags up to 10 s (the client batches its updates), so reads for the
dialog and the change's response come from the client, while the node
list shows Node.Info's merged meta. Removing a configuration key is a
dynamic null that hides it; the dialog shows it as removed with Restore
rather than pretending it is gone. Keys flotila sets are limited to the
placement key format (`app.metaKeyRe`) so a label is always usable by
`placement.spread`; removing accepts any existing key. `flotila_*` and
`connect.*` need `confirm` instead of being refused: an admin may move
the edge or fix a public IP here, but not by a slip. No new ACL: the
control plane's `node` write (autoscaling, drain) already covers it.

### Scheduled deploys
`server/scheduleddeploys.go`, `store/scheduleddeploys.go`. A scheduled
deploy stores the PATCH body itself, not the app it would produce: it
merges into whatever the app is when it runs, so edits made meanwhile
survive (env keys one by one, services by name), and validation, quotas,
policies and signatures are checked against that app. It runs through
`asHook` (the deploy hooks' in-process call of `need()` → `gate()` →
`patchApp`) as an identity named after its creator, limited to the app's
project, with the lower of the role recorded at creation and the user's
role now: scheduling is not a way to keep a role you lose, and an API
token's lower role or project limit carries over. The root token, CI
tokens and hooks have no user record to re-check, so their recorded role
is used. Freezes are never overridden: a 423 (or a read-only 503) leaves
it pending and the loop retries it every minute for a week after its
time; a protected environment holds it as an approval and it counts as
done. One record per change (`flotila/scheduled-deploys/<app>/<id>`,
the patch in its own item so lists never carry env values); the loop
takes a global lease and each run is also a check-and-set claim with a
lease, so a cancel and a run cannot both win and a replica that dies
mid-run is taken over.

### Release pipelines
`server/pipelines.go`, `app/pipeline.go`, `store/pipelines.go`. A
pipeline is a field of the project, not a record of its own, so it moves
with the project's PUT and Terraform, and an environment's teardown drops
its stage. The promotion is the promote
path's handler called in-process through `need()` as `pipeline:<project>`
with the deployer role in that project only, never admin: a protected
environment therefore always holds it as an approval and a freeze always
refuses it (the loop waits, as the gate's own freeze check would), and
the audit log names the pipeline. The soak counts from Nomad's
deployment, not from the deploy record: "healthy for two hours" means the
deployment of the running version turned successful two hours ago and the
job still runs the record's image, so any later deploy of the stage,
an env change too, starts it again (stricter than tracking the image
alone, and it needs no state of its own). Conditions are read only once
the soak is over, so the SLO query to Prometheus runs for few apps. The
state record keeps only what the loop did (promotions, the approval it
waits for, holds); the status is computed live on each GET, so a viewer
never sees a status older than Nomad's. Events come from that record like
scheduled deploys' (`pipeline_held` once per hold kind and image); a
rejected approval holds that image until the source gets a new one, so a
declined promotion is not asked again every 30 seconds.

### App autoscaling
Services scale with the Nomad Autoscaler rather than a loop of flotila's
own: it is the standard way on Nomad, keeps scaling going while the
control plane is down, and its scaling events land in Nomad (the app page
reads them). flotila renders the `scaling` block (target-value checks:
CPU/memory from nomad-apm, requests per second from Prometheus) and runs
the autoscaler plus a small Prometheus in `flotila-system`. Requests come
from Caddy's per-host counters at the edge; per instance needs the
instance count, which Prometheus gets from Nomad's per-allocation memory
gauge (one series per running allocation), so it needs nothing but the
edge and the Nomad agents, found through Consul templates. A deploy keeps
the autoscaler's count: flotila copies the live count of each scaled group
into the job and registers it against the job's modify index (Nomad's
PreserveCounts is all-or-nothing per job, and other services' counts must
still change).

- **Custom metric targets** (`autoscale.metric`, `app/scalemetric.go`)
  stay a Prometheus target-value check rather than a scaler of flotila's
  own, so scaling still runs without the control plane once the value is
  in Prometheus. An app metric is the same structured query as charts and
  alert rules (`MetricQuery`, `flotila_app` written by the control plane,
  no `by`), so a policy only reads its own app's series. Queue depths need
  a reader: instead of an exporter task per database (one more job, its
  own credentials, a port), the replica holding a lease reads every queue
  every 20 s through exec in the database's task, the insights' path
  (redis-cli EVAL with `TYPE` + `LLEN`/`ZCARD`/`SCARD`/`XLEN`, the
  RabbitMQ management API on 127.0.0.1), and exports
  `flotila_autoscale_queue_depth` on its own `/metrics`, which the
  autoscaler's Prometheus already scrapes. Every replica is scraped, so
  the check takes `max` over them, and a replica drops a value it has not
  refreshed for 90 s, so one that lost the lease stops exporting a stale
  depth. The cost: queue scaling stops with the control plane (the
  autoscaler then has no data and keeps the count). Totals (a queue, a
  rate, a sum) are divided by the running instances in the query; an
  average, maximum or quantile is taken as per instance. NATS JetStream
  pending counts are not read yet.

### Rollouts
A rollout record (`flotila/rollouts/<id>`) holds the selector, the patch and
each target's state (pending → backing_up → deploying → healthy | unchanged
| failed). Every replica looks every 5 s; it takes a 30 s lease by a
check-and-set write and advances the current batch as far as it can without
waiting, then writes the state. Each action is safe to repeat (forcing a
backup, PUT of the same spec), so a lost write only repeats a step. A
target is healthy when the Nomad deployment of exactly the job version it
produced succeeds; a failed one is followed by Nomad's auto-revert (a newer
version), which is why the version is matched and not "the latest". Before
a change the target stores the old values of the keys the patch touches;
on failure they are applied back, so the stored app matches the reverted
instances.

### Canary and blue-green deploys
A service's `deploy.strategy` maps onto Nomad's own canaries: `update {
canary = 1 }` (canary) or `canary = count` (blue_green) with
`auto_promote = false`, and `canary_tags` that add `flotila.canary`. The
edge template splits a service's passing instances by that tag. The new
version's share comes from the service meta `flotila_weight`, which the
job sets. A live change is written to the edge variable's `CANARY_WEIGHTS`
item instead (`consul-name=NN`). Changing the job would create a new
version, and that cancels the deployment being watched. Caddy's
`weighted_round_robin` serves each upstream its weight's count of requests
in a row, so the template reduces the weights by their greatest common
divisor; 10 % to one canary next to one stable instance becomes 9:1, not
90:10. A request with the `X-Flotila-Canary: 1` header or the
`flotila_canary=1` cookie always goes to the new version.

Promotion is `PromoteAll` on the deployment. Abort is `Fail`, and the job's
`auto_revert` then restores the previous version. The store keeps the
previous spec beside the current one (item `previous`, env values
included), so an abort also puts the stored app back and the record
matches what runs. The weights item for the service is cleared either way.
Auto-promotion (`auto_promote_seconds`) is a 10 s loop under one lease.
It counts from the newest healthy timestamp of the placed canaries and
aborts instead of promoting while a non-silenced alert names the app.
A rollout that deploys a staged service waits for promotion like any
deployment, within its 30 min step timeout. Services with volumes cannot
use either strategy: two instances cannot share a single-writer volume.

### Deploy verification

A service's `verify` checks a new version after Nomad calls it healthy.
The health check decides routing and restarts, so it must stay cheap;
the verification path may exercise the database and the version's real
config, and runs only for a window. The control plane requests it on the
instances directly (the allocation's host port), not through the edge,
so a failure points at an instance and does not depend on DNS or TLS.
It still sends the first domain as `Host` and `X-Forwarded-Proto: https`.

Rolling back needs what the deploy before deployed, which the store's
`previous` item is not: that item changes with every write of the
record, including the control plane's own (schedules, sleep, builds
store the image before the config). So every deploy of a verifying app
(the hook is in `deployApp`, which every path goes through) writes what
it deployed into `flotila/verify/<app>`, and the snapshot it replaces
becomes the rollback target when the spec changed beyond instance counts.
The rollback stores that record again and deploys it, rather than
Nomad's job revert, so the stored config and what runs agree. That
deploy starts no verification of its own (a rollback that fails its
checks would otherwise loop). One record per app, check-and-set with a
lease, under the same rules as rollouts. Rollouts wait for it, so a
batch stops at the first app whose new version fails its checks.

### Sleeping idle apps

A web service with `sleep_after` scales to 0 when the edge saw no request
for its domains in that time, and wakes on the next request. The decision
uses the request counter the edge already exports to the autoscaler's
Prometheus (`caddy_http_requests_total` per host), so there is no new
agent; without those metrics nothing sleeps (an empty answer must not read
as "idle"). One replica decides, under the lease `flotila/sleep/lease`.

The sleep state is platform-owned (`App.Sleeping`, `App.Woken`) and kept
across PUTs, so a deploy of a sleeping service renders it with count 0
(also canary 0 and its scaling policy off) instead of waking it. A sleeping
service has no healthy instance, so the edge's catalog template would drop
its domains; the edge variable's `SLEEPING` item keeps them as sites that
proxy to the control plane's `/wake/_domain/...`, which wakes the service
and answers a self-refreshing 503 page. Woken services stay in the list for
a grace period (and the service meta `flotila_sleep` makes the app site
fall back to the control plane while no instance passes), so the requests
during the start see the page instead of a 502. The edge variable is
written before the job, so a domain is never missing from both. Events
`app_sleep`/`app_wake` are derived from the records' timestamps like the
other record-backed events, so no extra writes happen.

### Global services

A service's `mode: global` runs one instance on every eligible node.
Nomad has this as the `system` job type, and a job's type belongs to the
job, not to a group, so a global service cannot be a group of the app's
service job. Two ways out: a second job per app for its global services
(`<id>--global`), or the app's one job becoming a system job. The second
won: every part of flotila that reads an app's job by its ID (status,
logs, exec, files, explain, deploy history, the deployment endpoint,
pause, trash, delete, rollouts, usage, costs) keeps working unchanged,
and the job's own variable paths (`nomad/jobs/<id>/<svc>`) stay where
env, links, files and pull credentials already are; a second job would
need its own copies of all of them and a lookup in each of those places.
The price is that an app's services run either all global or all
replicated (422 otherwise): a per-node agent next to a web service is an
app of its own, which is also how operators think of one.

The group is rendered like any service's, then loses what a system job
has not (count, spreads, affinities, scaling, canaries, auto-revert); so
count, autoscale, schedule, sleep_after, canary/blue-green, verify,
placement prefer/spread are refused, and volumes too (one host volume
per node is out of scope). A pause cannot set a count to 0: the groups
get a constraint on a node ID no node has (`render.NowhereNode`), which
stops every instance while the job stays registered. Switching an app
between the modes changes the job's type, which Nomad refuses in place:
`registerApp` purges the old job first. Quotas and the desired counts in
the app list and live usage count one instance per ready node of the
service's pool (the cached node list). A global service gets no host
access: it is an ordinary container on every node, not a node agent.

### Pausing apps

A pause is a flag on the record (`App.Paused`, platform-owned and kept
across PUTs like the sleep state), not a change of the services' counts:
the renderer gives every group count 0, canary 0 and its scaling policy
off while it is set, so a deploy, rollout or build of a paused app records
the new version without starting it, and the user's `count` is never
rewritten. Only an autoscaled service's live count would be lost (Nomad
keeps it in the job, and the job now says 0), so `paused_counts` records
each service's count at the pause and the resume deploys autoscaled groups
with it (`App.ResumeCounts`, not stored). The edge needs no new mechanism:
a paused app's domains join the `SLEEPING` list, and `/wake/_domain/`
answers them with a maintenance page instead of waking anything (the
Consul-meta maintenance page cannot work: a service with no instance has
no registration to carry it). Pause and resume take the lock sleeps,
wakes and schedule changes take, and the sleep and schedule loops skip a
paused app, so none of them can start an instance behind its back; a
resume applies the schedule entry in force itself. Alerts skip paused
apps explicitly instead of relying on count 0 (crash_loop looks at the
last 15 minutes, which a pause does not erase). `app_paused` is derived
from the record like `app_sleep`; the pause's time is kept in `resumed`
after a resume, so a pause shorter than the notify loop still produces
both events.

Environment schedules (`server/envschedule.go`) reuse the app's pause and
resume instead of a state of their own: a scheduled pause is an ordinary
pause with `origin: "schedule"`, so everything that knows a paused app
(edge page, alerts, quotas, saves keeping the pause) works unchanged, and a
scheduled resume ends only those pauses, never one made by hand. The
schedule is edge-triggered, not level-triggered: its record keeps the
entry applied (`state`, with `done`, the apps it reached), the loop acts
only on apps not yet in `done`, and a newer entry starts a new state. That
is what makes a manual resume (of one app, or an override of the whole
environment) last until the next entry, lets apps created later get the
entry in force, and retries failures without redoing the rest. Schedules
live in their own variable per environment, not on the project record, so
the loop's frequent state writes never race a project PUT. Freezes do not
hold them (a pause is not a deploy); protected environments refuse them,
because a schedule would change apps there without an approval.
### Trash

A trashed app or database is a moved record, not a flag on the live one:
`flotila/apps/<id>` (or `flotila/dbs/<id>`) goes, its variable items go to
`flotila/trash/<project>/<env>/<name>` (the ID's parts: the full ID after
the project could pass Nomad's 128 characters). Every list, loop, quota,
cost and route check already reads only the live prefix, so none of them
needs to know about the trash; the few that clean up after deleted things
(image retention, temporary credentials) ask it. A delete is split into
`stopApp`/`stopDB` (what runs: the job and with it Consul and the edge,
backup, cron and build jobs, work in progress) and the rest; the trash
does the first, the purge both, so a purge is exactly the old delete. Env,
files, passwords and link variables stay under the ID, so a new app or
database of that name is refused (409) while the entry exists. A restore
writes the record back and runs the same spec through `putApp`/`putDB`
(as an update: env, files, a git app's image and the platform-owned state
come from the record); the conflicts a new app would hit (routes, domain
claims, edge ports, quota) are checked first against the record as if it
were new, because `putApp` grandfathers what the "old" record had. A failed
save stops it again and moves the record back. Entries carry their own
check-and-set lease (`restoring`/`purging`), so the expiry loop, a manual
purge and a restore never work on one at once. Tearing down an environment
or a project skips the trash and purges its entries: the environment the
record names is gone.

### Deploy markers on charts

Markers are derived, never stored: an app's deploy records (one per new
job version, with who, version, image and commit) already say what was
deployed, so each is classified by its spec diff against the record
before (only `restarted` = restart, only counts/autoscale/`scheduled` =
scale, `paused` added/removed = pause/resume, only sleep fields =
sleep/wake, an image deployed before the previous one = rollback, else
deploy). The records keep 30 deploys, so the event log (10,000 events)
covers what is older than the oldest record and what makes no record
(failed deploys, in-place restarts, database changes, updates, failovers);
events of kinds the records hold are taken only before the oldest record,
which avoids drawing one change twice. The log is scanned newest first to
the window's start once per replica and cached 30 s (a page asks for every
chart at once); the UI shares one answer per window across charts. A
window is at most 31 days and answers the newest 200 markers.

### Project dashboards

A dashboard stores layout and names, never queries or IDs: a panel says
`environment` + `app` (or a database, a check's name, a shared search's
ID, a saved chart's ID), and the control plane resolves the names inside
the project in the URL and builds the PromQL and LogsQL itself, through
the same chart specs, saved-chart queries and `logFilter` as the
features' own pages. A dashboard of one project therefore cannot point at
another's data, even by a crafted save; the names are checked on save
(422) and again on every read, so a panel whose app was deleted (or a
project re-created under the same name) shows a problem and loads nothing.
Panel data is one request per panel with the caller's identity, not one
for the whole dashboard: panels load, fail and refresh on their own, and
a slow Prometheus query does not hold up an uptime check. Node panels show
cluster-wide data that viewers of a project do not otherwise see, so they
load for admins only and only admins add or change one (a deployer may
move it); a log count is read with the `logs` token scope. Saves are
check-and-set on a version counted in the record (409 to the second
editor), because layouts are edited for minutes and silently overwriting
someone's arrangement is worse than asking them to reload. Limits (20
dashboards, 50 panels, 64 KiB) bound one request's fan-out and the
variable's size.

### Idle apps

The idle report stores nothing it can derive: requests come from the
edge's access log the way traffic analytics reads it, deploys from the
deploy records' variable metadata (one list per project, their creation
times, no reads), CPU from the metrics history, the cost from the cost
estimate. Its verdict is deliberately one-sided: an app is idle only when
every signal that applies says so, and a signal whose source is missing
or reaches back less than half the window is unknown, which makes the app
unknown rather than idle. Calling a busy app idle invites someone to
pause or delete it; calling an idle app unknown only costs money. Bots
(the traffic analytics' user agent rule) do not count as use, because
crawlers and monitors keep every public site "busy". A domain shared at
paths is counted per host for the app serving the rest of it, which can
only overcount, in the safe direction; apps served only at paths get a
query of their own. The loop keeps just the idle apps per project, with
when each was first found and when its `app_idle` last went out, so the
event goes out once per window an app stays idle and the digest reads the
record instead of running the report again.

### Bulk actions on apps

`POST /api/apps/bulk` adds no logic of its own: each app is an in-process
call of the single-app route wrapped in `need()` with the caller's
identity (the deploy hooks' `hookIDKey`), so the role in each app's
project, the read-only guard, the audit entry, the approvals gate, freezes,
policies and quotas are exactly those of the app page, and a protected
environment answers 202 per app. That is why the answer is a result per
app with the route's status code and the request itself is 200: a bulk
change is not atomic, and a partial result is normal (some apps held,
some skipped). Apps run four at a time (each deploy registers a job) and
at most 50 per request. Actions that would change nothing (counts or env
already set, keys absent) are skipped before the call, so they make no
deploy and no empty approval; a pause of a paused app, the route's 409,
also counts as skipped. `restart` is Nomad's allocation restart of the
running instances, not a deploy: no job version, every instance at once,
for a stuck app; `redeploy` is `PATCH restarted`, the rolling way.

### Rate limiting at the edge

`rate_limit` is caddy-ratelimit's handler inside the site's route, fed by
two meta values on the service's Consul registration like the other access
rules, so it works without the control plane. The zone is named after the
Consul service: one counter set per service, shared by its domains. Counts
stay on each edge node (the module can share them through storage, which
here is Consul KV: a write per request is not something Consul should
carry), so the limit is per node; that is stated, not hidden. The key is
`{client_ip}`, which honours `trusted_proxies`. The integration test runs
the edge image of `deploy/caddy/VERSION`, which edge.yml publishes only
after merge: a branch that bumps it falls back to the previous image and
skips the subtests that need the new one (they run locally with the image
built from the branch).

### Web application firewall at the edge

A service's `waf` is coraza-caddy's `coraza_waf` handler in the same
route, after the allowlist and the rate limit, fed by two meta values
(`flotila_waf` "mode paranoia", `flotila_waf_exclude`), so like the other
access rules it works without the control plane. The OWASP Core Rule Set
is compiled into the edge image (`load_owasp_crs`, the `@owasp_crs/`
files), so the edge needs no rule files on disk and the rule set's version
is the image's. Coraza keeps one compiled WAF per distinct configuration
in a process-wide pool, so the template gives every service with the same
settings byte-identical directives and they share it; the domain therefore
does not go into the directives but into the transaction ID
(`tx_id_req_header`, a request header the site sets and removes before the
proxy), because the rule lines of Coraza's log carry no host. Request
bodies over the limit are processed partially instead of rejected
(uploads must keep working) and response bodies are not inspected (CRS
response rules are rare wins next to buffered streams).

Matches are not stored and not counted in Prometheus: the edge already
logs every matched rule, and Caddy's metrics cannot tell a WAF 403 from
an app's. `GET /api/edge/waf` reads the end of each edge node's log (the
same way the certificate check reads ACME errors) and groups the lines by
transaction. Detect mode shows what block mode would stop (the CRS
blocking evaluation rule 949110 still matches), which is the point of
starting there.

### Response headers at the edge

A service's `headers` is one deferred Caddy `header` block at the top of
the site's route, so it also covers the edge's own answers (maintenance,
403, 429) and replaces what the app sent instead of adding a second value.
The meta is one value per set header (`flotila_hdr_<n>`, the operation,
name and value) and one for all removed names: a CSP alone can fill most of a
512-byte value, and 20 headers plus the other rules stay under Consul's 64
keys. The security preset is expanded by the control plane into `?name`
entries (set only when the app sent none), so the template has no
defaults of its own and Set/Remove overriding it is decided in Go
(`Headers.Ops`). Header values go into a quoted Caddyfile token; Caddy
expands `{placeholders}` (`{env.*}` would leak the edge's DNS
credentials) and the token ends at `"`, so values are restricted to
printable ASCII without `"`, `\`, `{`, `}` rather than escaped, and names
to letters, digits and dashes. The template's block is unit-tested by
rendering it with Go's text/template and consul-template's function names.
It needs nothing new in the edge image.

### CORS at the edge

A service's `cors` is answered by Caddy's built-in directives only, so the
edge image does not change: a `header_regexp Origin` matcher gates the
echo of `{http.request.header.Origin}` (a bare placeholder would echo
whatever the client sent), a `not` of the same matcher removes the app's
own `Access-Control-*` headers, and a matcher of `OPTIONS` +
`Access-Control-Request-Method` answers every preflight with `respond 204`
before maintenance, the allowlist, the WAF and auth (browsers send no
credentials with a preflight, so basic auth or sign-in would fail it).
The regular expression is built in Go (`CORS.OriginPatterns`): origins are
validated to a scheme, a lowercase host and a port, `regexp.QuoteMeta`
escapes the dots, and the one wildcard form `*.` becomes the single label
`[a-z0-9-]+\.`; the template only joins the alternatives, so nothing a
user typed is regexp or Caddyfile syntax. The pattern sits in backticks
and can contain neither a backtick, a brace nor a space. The alternatives
are split over at most two meta values (`flotila_cors_origins_<n>`, 500
bytes each) and CORS takes at most seven keys, which with every other rule
at its limit keeps a service under Consul's 64 (`TestEdgeMetaBudget`).
`*` answers a literal `*` rather than echoing, and is refused with
credentials as browsers would reject it anyway. Because the edge owns the
headers, `headers` may not set or remove `Access-Control-*` or `Vary`
while `cors` is on. Everything sits inside the service's `route`, so path
routing gives each prefix its own policy.

### Redirects and rewrites at the edge

A service's `redirects` and `rewrites` (`app/redirects.go`) use only
Caddy's built-in `path_regexp`, `redir` and `rewrite`, so the edge image
does not change. The shape is the static site's (`from`, `to`, `code`, not
the issue's `status`) so the two read alike; the service field stays
`redirects` because it sits at another level (`source.static.redirects`
is served by the site's own Caddy in the container) and both can be used
together. Go builds the regular expression (`RulePattern`: `(?i)^` +
`regexp.QuoteMeta` of the path, `(.*)$` for a trailing `*`), so the
template never turns user text into syntax; `from` and `to` are limited to
URL characters without spaces, quotes, backslashes, backticks, `%` or `>`
(the meta separator), and the only brace is `{path}`, which the template
replaces with the matcher's own capture `{re.<name>.1}`: nothing can expand
an environment variable or another placeholder. Matcher names carry the
route index and the rule number (`rd<i>_<n>`), so two services of one
domain never share a capture. Case-insensitive matching follows the path
matcher that path routing uses. The rules run inside the service's
`route` after the access rules (an allowlisted or signed-in service does
not reveal its targets) and before `strip_prefix`, so `from` and `to` are
the paths the visitor sees and a path service's rules must start with its
prefix. Redirects answer (first match wins, as `redir` ends the route);
rewrites chain in order like nginx's `rewrite` without a flag: first-match
for rewrites would need a variable per rule and buys little. Rules are
packed as space-separated tokens into at most six meta values of 500
bytes (`flotila_redir_<n>`, `flotila_rw_<n>`), which keeps a service with
every edge rule at its limit at exactly Consul's 64 keys
(`TestEdgeMetaBudget`, counting Nomad's `external-source`); 100 short
rules fit, long ones are refused by length.

### Request body limit and proxy timeouts

A service's `limits` (`app/limits.go`) use Caddy's built-in `request_body
max_size` and the `reverse_proxy` HTTP transport's `dial_timeout`,
`read_timeout` and `write_timeout`, so the edge image does not change. All
of it is one meta value, `flotila_limits`
(`<max_body> <dial> <read> <write> <regexp>`, `-` for an unset part), re-printed by Go from the
parsed size and durations, so no input text reaches the Caddyfile; the
template takes it only when it has exactly five space-separated fields.
`request_body` alone wraps the body in `http.MaxBytesReader`, which fails
only when the proxy reads past the limit: the proxy then answers 413 (the
error keeps its status through `reverse_proxy`) but counts the attempt as
a failure of the instance, which with `fail_duration 30s` sidelines it for
30 seconds, so one oversized upload could take a one-instance service down.
The edge therefore answers a `Content-Length` above the limit with
`respond 413` before anything reads the body, through `header_regexp` on a
regular expression of "every decimal above N" that Go builds
(`LargerThan`: more digits, or a higher digit after a common prefix, with
`\d` instead of `{n}` so the pattern has no braces); only chunked bodies
over the limit still reach `MaxBytesReader`. The check sits after the rate
limit and before the WAF, which reads the body. A `read_timeout` that fires
before the response starts counts as a failure in the same way (a 504 and
30 seconds without that instance); the docs say to size it for the slowest
response rather than to change the passive health settings that keep dead
nodes out. The timeouts go to the service's proxy and its canary's, never
to the control plane's (sign-in, waking pages), which keep 1s. The meta
budget (`TestEdgeMetaBudget`) now counts only rules that can be combined: a
path rules out `sign_in` and `sleep_after`, which freed the key.

### Own TLS certificates

Uploaded certificates (`server/certs.go`, `app/certs.go`) are served with
Caddy's built-in `tls <file> <file>` (chain and key in one PEM file, which
`tls.X509KeyPair` reads twice), so the edge image does not change. The
files come from the edge job's own variable at the caddy group's path,
`nomad/jobs/flotila-edge/caddy`: workload identity lets a task read only
`nomad/jobs/<job>[/<group>[/<task>]]`, so this is the narrowest place the
edge can read without an extra ACL policy, and neither the probe group nor
any other job sees the keys (Nomad encrypts variables at rest; flotila adds
no crypto of its own). A template's destination is fixed, and
`writeToFile` is denied by default, so the job has a fixed set of
templates (an HCL `dynamic` block over `range(16)`, `store.EdgeCertSlots`),
each rendering slot `cert_<n>` into `secrets/certs/<n>.pem`; a certificate
takes a free slot. Replacing a certificate can leave the Caddyfile
unchanged, so the slot templates reload Caddy with `--force`; when the
Caddyfile and a slot change together, whichever reload comes first may
fail (fail_on_error off) and the other one succeeds. The facts
(`meta_<n>`) and the name → slot map (`sites`) live in the same variable
and every change is one check-and-set write of all of it, so the map can
never point at a slot another write freed; the template reads only
`sites`. The control plane decides which certificate serves a name (the
one that expires last) and the template only falls back from a name to
`*.<parent>`, the same rule as `app.CertFor` that the Edge page and the
alerts use. The one variable caps everything at 56 KiB (Nomad's limit is
64 KiB), plenty for 16 typical chains. Ownership is checked at upload
(domain verification's claims, no other project's sites); a wildcard is
not re-checked when another project later serves a name below it, which
gets the wildcard's certificate unless it has its own: refusing that app
would couple every app save to certificates. Trust is the uploader's
business (company CAs): the Edge page and the health check judge an
uploaded certificate by the served fingerprint and expiry, not by system
roots, and `cert_expiring` is a threshold-less alert because uploads do
not renew.

### Client certificates per service

A service's `client_auth` (`app/clientauth.go`, `server/clientauth.go`)
becomes Caddy's `client_auth` in the site's one `tls` block (merged with an
uploaded certificate's files or the zone's DNS-01 provider: Caddy takes one
`tls` per site), with the CAs inline as `trust_pool inline { trust_der … }`
rather than files: CA certificates are public, so no secret file slots are
needed, and the Caddyfile itself changes with them. The base64 DER comes
from the caddy task's own variable `nomad/jobs/flotila-edge/caddy/caddy`
(`ca_<hash>` + `refs_<hash>`, one CAS write per change), separate from the
uploaded certificates' group variable so neither eats the other's 64 KiB;
the service meta carries only `flotila_mtls = "<mode> <hash>"` (Consul meta
values are 512 bytes). Sets are content-addressed (sorted fingerprints), so
services sharing a CA share one entry. putApp adds the app's sets before
the record and the job, and after the record is stored keeps the new and
the previous record's sets (dropping older ones): the running instances
name the previous set until the new job replaces them, and the template
looks at one instance's meta, so dropping it at once would answer 503 for
the whole rotation. A set nobody's meta names is never used, so a leftover
one is harmless; a delete drops all of the app's. Our
`require` is Caddy's `require_and_verify` (Caddy's own `require` accepts
any certificate). A TLS handshake knows the SNI, not the path, so the
setting is the site's: putApp refuses services of a domain that disagree
(within an app in Validate, across a project's apps in `checkRoutes`, only
for domains whose setting the save changes, so an unrelated save is not
blocked), and the template, should they still differ (a race), takes the
first route's and answers 503 on the others, as it does when the CAs are
missing; it never proxies without them. Headers: inside the route block
(ordered, unlike a site's directives, where Caddy sorts matched
`request_header`s before unmatched ones) the client's `X-Client-Cert-*`
are deleted (by contains-wildcards that also catch the underscore
spellings CGI-style servers fold into the same name), then set from `{http.request.tls.client.*}` under a
`vars_regexp` matcher on the fingerprint, because a placeholder without a
client certificate is left in the value literally. Turning it on is
refused while the edge job predates it: an old template ignores the meta
and would serve the service openly. Caddy turns on strict SNI/Host
matching for the whole server once any policy has client auth, which closes
connection reuse across domains.

### Path routing: several services on one domain

A service's `path` is Consul service meta (`flotila_path`, `flotila_strip`),
not a new tag: the domain tags stay what they were, and the edge template
first walks the catalog to gather every service of a domain into a
consul-template scratch map keyed `<900 - len(path)><path>`, so the map's
sorted values put the longest prefix first and the service without a path
last; `MapSetX` keeps the first claimant of a domain + path, like TCP
ports. Each domain is then one site with one `handle` per service (a named
`path <p> <p>/*` matcher, so `/apidocs` is not `/api`'s), which Caddy runs
exclusively and also sorts by path length. Everything a service had in its
site's route stays inside its handle; matcher names carry the route's index
because several routes now share one site. Error pages are site-level
(`handle_errors`), so each route sets the variable `flotila_route` first and
the error routes match on it to show the page of the service that failed.
`strip_prefix` is a `uri strip_prefix` right before the proxy, after the
rules, so `rate_limit.paths` and the rest see the full path. Features keyed
by host (sign-in cookie and callback, sleep and wake, the Prometheus metrics
that SLOs and RPS autoscaling read, redirects) are refused on a service
with a path rather than half-working; traffic analytics can filter the
access log by path, so it does. Conflicts are checked in putApp over the
other apps' records (`routeConflict`), with what the app already had kept,
as domain verification keeps names in use. The whole template is
unit-tested by rendering it with text/template and stand-ins for
consul-template's functions over a fake catalog (`render/edgetmpl_test.go`).

### Static sites

`source.static` (builder `static`) is a generated Dockerfile, not a new
build path: the build job writes it (base64 in the script) next to the
context and runs the same BuildKit dockerfile frontend. Heredocs keep the
build command and the Caddyfile inside that one file, so nothing else is
added to the context and the user's repository is not touched. The image
is `caddy:<version>-alpine` with the files in `/srv`: hashed asset names
get `immutable`, the rest `no-cache`, `try_files` gives the SPA fallback
or `404.html`, redirects are `redir` lines (validated so they cannot add
Caddyfile syntax). It listens on `$PORT` like Railpack images, so a static
site is an ordinary service to the rest of flotila (domains, previews,
sleeping, edge rules).

### Postgres insights

The statistics come from `pg_stat_statements`, which postgres can only
load at start: `Database.Insights` (a pointer, so "omitted" keeps the
stored value and only new databases default to on) renders
`shared_preload_libraries` as server options, the image's CMD with `-c`
options for one member, `FLOTILA_PG_ARGS` for the HA start script. The
extension itself is created on the first read. Everything is read with
one `psql` exec in the primary's task returning one JSON document
(`server/insights.go`): no exporter, no connection from the control plane
to the database, no password handling. Cancel and terminate go through
the same exec and only touch `client backend` processes, so replication
and postgres's own workers cannot be stopped from the UI.

### Redis insights

Redis insights use the same routes and the same exec, with `redis-cli`
authenticating through `REDISCLI_AUTH` with the stored password (the task's
`REDIS_PASSWORD` can be stale after a rotation). One exec prints `INFO`,
`CLIENT LIST` and `SLOWLOG GET` between separators; the slow log uses
`redis-cli --json` (7+), because the nested arrays are ambiguous in raw
output, and is null on older images rather than guessed. The biggest-keys
scan is a separate request so the tab stays fast: a Lua script measures
up to 500 keys per `EVAL` (`SCAN` + `MEMORY USAGE … SAMPLES 0`) and the
server loops over the cursor until 2 s or 20,000 keys, keeping the top 50.
A batch blocks redis briefly; one script for the whole keyspace would
block it for as long as the scan takes. The answer says when it stopped
early (`sampled`), since a bigger key may be beyond the budget.
`maxmemory` and the policy are command-line options, not `CONFIG SET`:
the job spec stays the truth, and a restart is cheap with the AOF.

The key browser (`server/rediskeys.go`) uses the same exec and the same
batching: a page is `SCAN … MATCH` steps in one `EVAL` per batch, looped
by the server until enough keys match or 2 s pass, with redis's own
cursor handed to the client (no server-side state, any replica serves
the next page). Redis keys are binary but the exec API carries argv as
JSON strings, so keys and patterns go to the scripts hex-encoded (`ARGV`,
decoded in Lua) and come back hex-encoded inside cjson's output; nothing
of a key is ever on a shell line, and `key_hex` addresses a key whose
name is not UTF-8. Previews are capped in the script (50 items, 1 KiB per
string) so a huge value never crosses the exec. Writes are a fixed set
(EXPIRE, PERSIST, UNLINK) for the project's admin, not the SQL console's
write mode, so the audit record names the key and the action.

- **Valkey is redis with another image, not a copy.** `kind: valkey`
  shares every redis code path through `app.RedisLike(kind)`: the render,
  backups (RDB), restore, drills, dumps, insights, key browser, console,
  rotation and the `redis` settings. The only differences come from one
  place: the image in `app.Kinds` and the binaries `app.RedisCLI` /
  `app.RedisServer`. The image links `redis-cli`, but flotila calls
  `valkey-cli` by its name, and the server must be `valkey-server`
  because the entrypoint drops root only for that name. Scripts written
  with `redis-cli` are rewritten for the kind (`render.redisBins`,
  `server.redisCLIArgs`, the first argument or an `sh -c` script only,
  never a Lua script or a key). Links keep `REDIS_URL` and `redis://` so
  apps and client libraries do not notice; it stays its own kind (not a
  redis version) so a restore or clone never mixes the two, and a
  `db.system` of `redis` in traces matches a valkey link.

### Postgres maintenance

Maintenance reuses the insights' exec: bloat is an estimate from
`pg_stats` widths (the ioguix approach, simplified: 8-byte alignment,
heap pages only, current size and live tuples instead of the stale
`relpages`/`reltuples`) because `pgstattuple` reads every page and needs
an extension the images do not all carry; a relation without statistics
shows no estimate rather than a wrong one. VACUUM and REINDEX
CONCURRENTLY cannot run in a transaction, so each statement is its own
`psql -c`, after a `SET statement_timeout` that bounds the run in postgres
itself (a dropped exec stream does not stop a docker exec process). Runs
are background goroutines on the replica that took the request, not
batch jobs: exec needs no network path to the database (CI containers
cannot reach its address), and a job would need the password. The
claim is a check-and-set on `flotila/db-maintenance/<db>` (one run per
database); the runner renews a 3-minute lease every minute, and the loop
records a run whose lease ran out as interrupted, since nobody is left to
record it. The schedule is a cron in the record's terms
(`LastScheduled`, reset when the schedule text changes so a new schedule
never catches up on the past). The transaction ID age is measured by the
same loop every 10 minutes into the record, so the alert loop (every 20 s)
and the health check read a variable instead of exec'ing into every
database.
### MySQL and MariaDB insights

The same routes and exec as Postgres, with the `mysql`/`mariadb` client as
root (the stored password, like the SQL console). The engines disagree on
JSON functions (`JSON_ARRAYAGG` ordering, MariaDB's `group_concat_max_len`
truncation), so the batch is plain `-N -B` output, tab-separated with the
client's own escaping, one result set after each marker row. Redundant
indexes are computed in Go from `information_schema.STATISTICS` rather
than `sys.schema_redundant_indexes`: the same answer on MySQL and MariaDB,
whether or not the sys schema is installed. performance_schema is the one
cost: on by default in MySQL (kept), off in MariaDB (it takes memory), so
the existing `Database.Insights` pointer means "MySQL unless false, MariaDB
only if true", rendered as a server option after the image's entrypoint
and in the HA members' start script; without it the tab still shows
what `information_schema` knows.

### MongoDB insights

The same routes and exec, with `mongosh` in the database's task. One
script builds the whole answer and prints it once as EJSON after a marker
line, so mongosh's own notices never get parsed; numbers MongoDB keeps as
Long are turned into plain numbers in the script, which keeps the Go side
to one typed `json.Unmarshal`. mongosh connects without credentials and
authenticates inside the script from `process.env`, set by `env` in the
exec, so the password is not on mongosh's command line (the stored one,
not the task's environment). The profiler is a server option
(`--profile=1 --slowms=N` on mongod's command line) rather than
`setProfilingLevel` per database: it covers databases created later and
survives restarts with nothing to reconcile, and without `profile` the
job renders byte for byte as before. `$currentOp` is filtered to client
operations (those with a `client`), minus mongosh's own connection and
drivers' awaitable `hello` monitoring, and kill looks the opid up in that
same filter before `killOp`, so an admin cannot stop MongoDB's internal
operations.

### Schema browser

The schema browser (`server/dbschema.go`) is a fixed catalog query, not
the console: it runs as the superuser (Postgres in a read-only session
with a statement timeout), so it sees every table whatever the console
role may read, and one exec answers each request (Postgres: one
`json_build_object`; MySQL/MariaDB: one batch with marker rows, as the
insights). Names and the search text come from the request, so they are
checked (no control characters or backslashes, 128 bytes) and only ever
reach the SQL as quoted literals compared with catalog columns, never as
identifiers; psql's `:'var'` would be nicer but is not substituted in
`-c`. Thousands of tables stay cheap: the list is ordered and paged
(200, at most 1000) before any size is computed, the counts per schema
are one grouped count, and the search is a substring (`strpos`/`LOCATE`)
rather than `LIKE`, so `_` and `%` need no escaping. Partitions are left
out of the list and summed into their partitioned table, and inherited
foreign keys (`conparentid`) out of a table's detail, so a table with a
thousand partitions is one row. Row counts are the planner's estimates:
counting would read every table.

### SQL console

The console runs the statement with the database's own client in the
primary's task through exec, like insights: no connection from the
control plane, no driver per engine. Read-only is enforced by the
database, not by parsing SQL (a parser would have to know every engine's
dialect and functions with side effects): postgres runs it as the role
`flotila_console` in a `default_transaction_read_only` session with a
`statement_timeout`, mysql/mariadb as a user with `SELECT, SHOW VIEW`
whose password is replaced on every query (nothing to store), and only
redis, which has no roles in the image, uses an allowlist of read
commands. Results come as CSV (psql) or TSV (mysql) and are parsed into
columns and rows of strings, capped at 1000 rows and 4 MiB of output. A
write runs as the superuser and needs the project's admin; the audit
record carries the query text, so read access to data is visible too.

EXPLAIN goes through the same route (`explain` in the body) and the
same roles, so it needs no new permission model. The engines' JSON
plans are normalized into one tree on the server (Postgres' `Plans`,
MySQL/MariaDB's nested `query_block`/`table`/`nested_loop`/... keys
walked by name, unknown containers looked into) so the UI, CLI and MCP
render one shape; the raw JSON rides along. A node's `self` is its
inclusive time (analyze) or cost minus its children's, which is what
"most expensive" means for both engines' cumulative numbers. ANALYZE
executes, so it always runs between BEGIN and ROLLBACK (psql with one
`-c` per command, so the statement is alone in its request; mysql with
`START TRANSACTION; ...; ROLLBACK`). Here the console does parse a
little SQL, but only as a guard in front of the database's own: a
scanner that knows quotes, comments and dollar quotes rejects more than
one statement (and MySQL's executable `/*! */` comments), and a guess
whether the statement writes answers a deployer's analyze of an
`UPDATE` with a clear 403 instead of the read-only transaction's error;
what keeps it from writing is still the read-only role. MySQL's
`EXPLAIN ANALYZE` only prints a text tree, so MySQL gets plans only.
### S3 storage browser

Unlike the SQL console, the browser talks to the service over the
network: Garage's image has no shell or S3 client to exec, and the S3
API is plain HTTP. The control plane signs requests with the service's
own key (from its variable, the same as the apps' links) and dials the
primary's host port, the address `flotila proxy` already uses, so no new
port or credential exists. `internal/s3client` is the small part of S3 it
needs (list, get, put, delete) on the stdlib SigV4 signer; uploads and
downloads stream through without buffering (unsigned payload), so the
5 GiB limit costs no memory. Deleting a folder is a list-and-delete loop
capped per request, so one click cannot hold a replica for long.

### Database major version upgrades

An upgrade is a copy into a new database, never an in-place change:
`pg_upgrade` needs both versions' binaries next to each other on one
volume (no official image has that) and leaves no way back once the new
server has written, and MySQL/MariaDB in-place upgrades cannot be undone
either. A logical copy works across every version pair, leaves the old
database untouched (rollback is pointing the apps back) and reuses what
already exists: the normal database PUT for the new one (quotas,
volumes, roles, backups), the dump and restore commands of backups, the
forced backup and its wait from rollouts, and the switch from
point-in-time recovery. The copy job runs the *target* image, because a
newer `pg_dump`/`mysqldump` reads an older server but not the other way
round. Its proof is exact row counts per table on both sides, computed in
the job (one statement with `query_to_xml` on postgres, a loop on MySQL),
so the control plane only parses lines: cheap, version-independent, and
it catches the usual failure, writes during the copy. The state machine
(`backing_up`, `starting`, `copying`, `ready`, `switched`, `failed`) lives
on the new database's record and is advanced by the build reconcile
loop on any replica; each step is idempotent and a lost job is started
again. A database PUT refuses a postgres major change and any downgrade,
pointing at the upgrade instead: the old behaviour (a new image tag on
the old volume) left postgres unable to start.

### Temporary database credentials
Real users in the database rather than a proxy that checks identities:
any client works (psql, a GUI, a script), the database's own permission
system does the enforcement, and its sessions show who is connected.
The record (who, role, expiry; never the password) is written before the
user is created, so a crash between the two leaves something the expiry
loop cleans up rather than an unknown user. The loop is the source of
truth for expiry (one lease, every 30 s); Postgres's `VALID UNTIL` is a
second line in case the loop is late, and both engines get a connection
limit. Dropping ends sessions first (MySQL keeps a dropped user's
sessions open), and only names matching `tmp_…_<hex>` are ever dropped.
Readwrite means rows, not schema (no owner role): changing the schema
goes through the app's migrations. The access policy's `credentials`
ties the credential to an elevation, capped at its end, so "who may look
at production data" can require an approval.

### Database dumps

A dump is a batch job in `flotila-system`, not a stream through the
control plane: pg_dump of a large database takes longer than any request
should, and a replica may die midway. The job reuses the backup job's dump
task (one place that knows each kind's dump command) with its template
pointed at the dump job's own variable, or `restic dump` for a backup, and
a small task gzips SQL, touches a ready file and sleeps for an hour so the
file stays in the allocation directory. The control plane streams it from
there through the Nomad filesystem API, so no storage of its own is
needed and the file is gone when the job ends.

Downloads use a random 15-minute token in the dump's record instead of the
session: a browser download or `curl` cannot send the bearer token from
the UI's memory. The token is single-dump and short; creating a link is a
deployer write in the audit log, the download an audit event of its own.
The live dump's password variable is deleted as soon as the dump is ready
or failed.

- **Masked dumps** run the source's masking rules inside the dump job, on
  a throwaway database in the same allocation (the drill's pattern: the
  database's image as a prestart sidecar without a volume, the mask task
  in its network namespace), not through a clone made with the copy
  machinery (`restore` with `mask` and the preview-data loop): a clone
  would be a real database record with a volume, a link target, quota and
  a lifecycle the dump would have to clean up after a failure, while the
  allocation disappears on its own. Masking the dump file itself (sed over
  SQL) was rejected: pg_dump's custom format is binary, and the rules are
  SQL that must see the schema. The unmasked file never sits under the
  download name: the mask task moves it to `/alloc/tmp` first and deletes
  it after the load (a trap deletes it on failure too); the hold task,
  which marks the dump ready, is poststop and refuses without the mask
  task's marker file, so a failed masking can never become a ready dump.
  The default follows the rules (a database with rules dumps masked) and
  an unmasked dump of such a database needs the project's admin: the
  rules say which columns are personal, a deployer's laptop is the least
  protected place, and the role check is the existing `roleIn` (no new
  policy knob; an admin who needs one more person to take raw dumps grants
  admin through just-in-time access).

### Backup retention and the second repository

Retention is restic's own forget policy (`--keep-daily/weekly/monthly`),
applied by each backup job after its backup. The second repository is
one per cluster in `flotila/backup-copy` (the control plane's
variables); jobs read only their own variables, so its keys are copied as
`COPY_*` into the backup job's variable (rewritten when the settings
change), into a listing job of its own (`flotila-snapshots-<id>--copy`)
and into a restore's variable with `FLOTILA_REPO_COPY`. The copy is a
second `restic backup` of the same dump, not `restic copy`: restic copy
opens both repositories in one process with one set of S3 credentials,
which fails for two providers; two backups of one dump cost one more
upload and keep the repositories independent (either can be restored
from, neither needs the other). PITR's WAL stream and drills stay on
the first repository.

- **Repository checks and key rotation** (`server/backuprepos.go`). A
  check is a periodic job per repository rather than a step of the backup
  jobs: `restic check` needs the repository to itself for a while and
  reads data, so it runs once a week with a share of the packs
  (`--read-data-subset`, a different share each run), and its runs are
  recorded like drills (child jobs are garbage collected). A key rotation
  is a state machine in a record, not one request: restic keys are
  independent passwords for one master key, so the new key is added
  first, the new password is stored, tasks that read the old one are
  drained, and only then is the old key removed by its ID; until the last
  step both open the repository, so a crash or a running backup at any
  point leaves something that works, and every step is idempotent (the
  add is skipped when the new password already opens the repository, the
  removal when the key is gone). A failure while adding ends the rotation
  with nothing stored; its password is kept and a retry reuses it, so no
  key is left that nobody knows. The primary's password lives only in
  `nomad/jobs`, which every restic job templates (change mode restart),
  so storing it there is the re-render; the copy's keys are copied into
  job variables, so those jobs are synced again. The new password is
  returned once: flotila cannot update `bootstrap.sh`'s
  `/etc/flotila/backup.env`, which disaster recovery reads.
- **The primary repository in the API** (`server/backuprepo.go`). Its
  settings stay in `nomad/jobs` of `flotila-system`, where every restic job
  (and the Raft snapshot job) already templates them, rather than in a
  flotila record copied into each job: a save is then the re-render, and
  install.sh-era clusters need no migration. A PUT changes only the items
  it owns with check-and-set (`store.PatchVarItems`), so other items of
  that variable survive. The test opens the *stored* settings rather than
  candidate ones: one job reads one place, and a failing test leaves a
  visible failed state (health check, System page) instead of a half-saved
  form; the record is reconciled from the job by whichever replica reads
  it next (GET, or the backup-repos loop). Only `s3:` and `rest:` are
  accepted for new addresses: a local path would hold each node's own
  backups, and other backends need credentials the form does not carry.
  Backups stay on by default without a repository (the jobs fail loudly)
  rather than being turned off silently: the save warns, admins get a
  banner, the health check fails at once instead of after 48 h, and
  bootstrap.sh ends with a boxed NO BACKUPS. Its precedence (this run's
  flags, then the cluster's settings, then `backup.env`) keeps a
  repository set or a key rotated in the UI from being overwritten by a
  later run.


### Scheduled scaling

A service's `schedule` is evaluated as "the entry whose time passed
last", not as events to fire: the state is a function of the clock, so
a missed minute, a replica change or an upgrade at 20:00 cannot leave a
service at the wrong count, and the next check catches up. The entry in
force is stored in the app record (`scheduled`) and the render reads it,
which is what makes every other deploy keep the scheduled count without
asking Nomad (unlike the autoscaler's live counts, which change outside
flotila). With autoscale the entry replaces the bounds, since a fixed
count would fight the autoscaler. Sleeping is applied after the schedule
in the render, so it wins in both directions. Cron matching runs on the
zone's wall clock as if it were UTC: `cronexpr` misplaces times in zones
with daylight saving.

### Deploy approvals

A protected environment holds a deployer's write instead of applying it.
The gate (`server/approvals.go`) wraps the existing handlers inside
`need()`, so it sees the authenticated identity and the route's project
and stores the request itself (method, path, path values, body) as one
Nomad variable under `flotila/approvals/`. Approving replays that
request through the same handler, as the approver raised to deployer in
that project and marked as approved, so validation, quotas, scan
policy, rollouts and audit are the code path of a direct request; there
is no second, "approved change" format to keep in sync with the API.
A PUT is replayed as it was, so it could overwrite what changed in
between: the approval keeps a fingerprint (a hash of the target's spec
as `flotila.yaml` has it, never returned) and approving a stale one
needs `force`. A hash, not Nomad's modify index, because background
writes (releases, schedules, sleep) touch the record without changing
what the request is about. The decision is a check-and-set on the variable before
the replay, so two approvers cannot both apply it. The body may carry
env values: it is never returned and is cleared when decided. A rollout
resolves its targets with a dry run to find the environment; one that
reaches two protected environments is refused rather than split.
Admins pass through (the gate is for changes by people who cannot
deploy there on their own), and uploads are refused (the archive is not
kept). A git push builds as usual, but the build reconciler holds the
deploy as an approval of the build (the ID is a hash of app and build,
so every replica writes the same record; a newer build supersedes it)
and marks the build as acted on, so it is held once. Expiry (7 days) is applied lazily when the list is read, so there
is no loop; the notify loop picks requests and decisions up as events.
- Required approvals (`protected[].required`, 1-3; old records 0 = 1)
  keep one record per change: the approvals are a list of `{user, at}` on
  it, each added with the same check-and-set as the decision, and a
  conflicting approver re-reads and counts again (up to five times), so
  two at once neither lose a vote nor both replay. Votes are per user
  name, never per team, so a team cannot be the second person. The count
  is read from the project at each approval (not frozen at request time)
  so an admin who raises it covers what already waits; the final count is
  stored on the record for its history. The last approver replays the
  request as themselves, exactly like a single approval, so nothing about
  the replay (roles, audit, freezes) changed; staleness and `force` are
  checked only then, because an earlier approval applies nothing. Partial
  approvals are events derived from the votes' times (`approval_partial`,
  keyed by approval and user), not a separate log.

### Two-person rule for admin actions

The rule (`server/adminapproval.go`) is a check inside `need()` before
the handler, keyed by ServeMux pattern like `reauthRoutes`
(`adminApprovalRoutes`), not a wrapper on each route: the dangerous
routes are many and spread over files, and a table next to the step-up
one is easy to review and is tested against `server.go`. A classifier
per route decides what the request is (a `PUT /api/users/{name}` is
covered only when it makes or touches an admin), so ordinary user edits
do not wait. Approving replays the stored request through the whole mux
as the approver (the identity in `hookIDKey`, the approval in the
context so the check lets it pass), not through one handler as deploy
approvals do: the route's role, scopes and project checks run again for
the person who actually approved, and the handler's own checks answer
for them. Unlike deploy approvals, the body can carry passwords, so it
is sealed to the cluster's key (`internal/seal`, the approval ID bound
in the payload) instead of stored as text; the key sits in another
variable the control plane alone reads, which keeps the secret out of
anything that lists approvals. The setting is read from the leader on
each covered request (they are rare), so turning it on applies at once
on every replica. Lockout is avoided by rules rather than an escape
hatch in the API: on needs two enabled admins, fewer later suspends it,
and the root token (already break glass) is never held but reported as
`admin_approval_bypassed`. The admin accounts and the setting itself are
always covered, or one admin could make a second account to approve
with.

### Just-in-time access

Elevations are requests in one variable, `flotila/access` (an item per
request), read by `identityFor` on every request like the teams: an
approved request in force adds its role to the user's project roles. So
nothing has to be written or cleaned up when an elevation ends (the time
check does it), revocation takes effect on the next request, and session
or token records stay untouched. A token's project list and role cap an
elevation the same way they cap bindings. The roles without elevations are
kept (`identity.bound`), and approving uses those: an admin by elevation
cannot approve another elevation, so two people cannot raise each other
in a chain. Nobody approves their own request. Break glass is the one
exception, allowed per project, and is reported as `access_break_glass`
(a default notification event). Requests are written with check-and-set
on the whole variable; finished ones older than 30 days are dropped on
each write, which bounds the variable's size. Requests are made only for
projects the user can see (404 otherwise), so the endpoint does not reveal
other projects.

### Terminal recording

Terminal sessions are recorded in the exec handler itself, so every way
in (the UI terminal, `flotila exec`, interactive runs) is covered by one
code path and no client can opt out. Recordings go to the central logs
because those already store large, append-only, time-ordered text with a
retention, on their own disk; Nomad Variables are kept small (Raft) and
would need chunking and a cleanup loop. The recorder writes one log entry
a second (a batch of asciicast events, `seq` for the order) under its own
namespace, which the log search excludes, so only the admin-only
recordings API reads them. The session's metadata is an event in the
event log, which is the index (who, where, how long, the ID) and also
the record when nothing could be recorded. Retention is a setting checked
on list and playback, because VictoriaLogs deletes only by its own,
global retention; the docs say to keep the two in step. Requiring
recording is a project setting checked before the websocket upgrade (a
health check of the logs, so a 412 is an answer the CLI can print) and
enforced during the session: when a write fails, a required session ends.

### Copying files (flotila cp)

Files move as a tar stream through Nomad exec **without a terminal**: the
websocket terminal is a TTY, which rewrites line endings and control bytes,
so a dedicated HTTP endpoint (GET streams `tar -cf -` stdout, PUT pipes the
body into `tar -xf -`) carries the bytes unchanged and lets plain HTTP
tools use it. tar runs inside the container because the files live in its
mount namespace and the control plane has no access to the node's disk; a
quick `sh` probe first turns a missing tar (distroless) into a clear 422
and a missing path into a 404 before the 200 is sent, and errors after the
stream began go into an HTTP trailer. The server re-encodes an upload entry
by entry (`internal/tarsafe`): absolute names, `..`, entries through a
symlink of the same archive and devices are refused, so an archive cannot
write outside the target directory by itself (a deployer can still exec a
shell, so this guards against bad archives, not against the user). The
CLI applies the same rules when extracting what a container sends. The
role and the recording rule mirror exec: a copy is a short recording (one
line: who, path, direction, bytes, never the content) and a `file_copy`
event, and a project requiring recording refuses copies while the logs
are down.

### Deploy freezes
Freeze windows are part of the project record (recurring: cron + duration
in a time zone, matched on the wall clock like scheduled scaling; or a
from/until range), evaluated when a request arrives: no loop, no state to
keep in sync. The check sits in the approvals gate, so it covers exactly
the writes that approvals cover (app, database, env group, rollout,
release, build deploy, upload) and nothing that is not a deploy (scaling,
sleep, backups). A deployer in a protected environment gets the approval
path rather than a refusal (the change is reviewed anyway; approving
during the window needs an admin). Admins override per request with an
explicit `override_freeze=true`, never implicitly, so a freeze also
protects admins from a habitual deploy; the override is added to the
audit record `need()` writes (a note in the request context), not a
second record. Background deploys are checked where they start: a
rollout batch waits (rollouts the platform starts after an allowed
change, with a reason, do not), and the build reconciler simply skips a
frozen app, so the pushed build deploys on its first pass after the
window.
### Policies

- **Checked at save time, in putApp and putDB**, where every path ends
  (UI, API, apply, Terraform, templates, environment copy, approvals'
  replay), so the 422 explains itself before anything is rendered. Not an
  admission step in Nomad: flotila's own jobs and things outside flotila
  are not its business, and a Nomad Sentinel policy needs Enterprise.
- **A small fixed rule set**, not a policy language (Rego, CEL): the
  rules people ask for are a handful of fields; each has a clear message
  and a UI control. Something richer can come later behind the same
  check.
- **Global plus per project**: the global list in `flotila/policies`
  (global admins), the project's in its record (project admins), so a
  deployer with a project role cannot lift the rule that limits them.
- **Saves, not what runs**: adding a policy never stops a running app.
  The violations endpoint lists what breaks the policies now, so an
  admin sees the work before the next deploy hits it. Apps are checked
  as deployed (`Defaults()` on a copy), so an omitted size counts with
  its default.
- **Built images are not checked against `registries`/tags**: they come
  from flotila's own registry and the tag is the commit.
### Image signatures

- **cosign's format, our code** (`internal/cosign`): a key pair signs a
  "simple signing" payload naming the manifest digest, stored under the
  tag `sha256-<hex>.sig` as an OCI manifest with the signature in a layer
  annotation. Reading and writing that is a few hundred lines on the
  distribution API (`registry/oci.go`), while sigstore's Go libraries pull
  in a large tree. Signatures made here verify with `cosign verify --key`
  and the reverse (checked by hand against cosign 2.4).
- **Keyless on the standard library too** (`internal/sigstore`): a TUF
  client (canonical JSON, threshold signatures, root rotation, then
  timestamp → snapshot → targets → `trusted_root.json`), the Fulcio chain
  checked at the Rekor entry's integrated time with the code-signing
  EKU, the issuer from Fulcio's extensions, Rekor v1's signed entry
  timestamp, and the entry's body bound to the signature, certificate
  and digest (hashedrekord, rekord, dsse). That covers cosign 2's
  signatures (certificate and bundle as layer annotations) and cosign 3's
  bundles (found through the OCI referrers API or the `sha256-<hex>` tag
  fallback). An identity is an issuer plus an anchored regexp over the
  certificate's identity, so `.*` has to be written on purpose.
- **What keyless does not check yet**: SCTs in the certificate, RFC 3161
  timestamps and Rekor v2 entries (no inclusion promise). An entry that
  needs one of those is refused, never accepted unchecked.
- **The trust root**: an embedded root and trusted root ship in the
  binary; the control plane refreshes them through TUF at most daily and
  keeps the result in `flotila/sigstore`, starting from whichever root is
  newer, so a cluster without internet keeps working on the stored or
  embedded one (`FLOTILA_SIGSTORE_TUF`: a mirror URL, or `off`).
- **The check is in the control plane** (putApp, a build's deploy), where
  the 422 can explain itself, and it runs only when the image changes:
  like the scan policy, an app the policy finds running keeps running.
- **Pinning**: a verified image runs as `image@digest` (`App.ImageRef`,
  the check stored in `App.Signature`), otherwise a tag pushed over after
  the check would run unverified; the record keeps the tag, so the UI,
  watches and scans stay as they were.
- **Signing builds in the control plane**, not in the build job: the
  project's private key stays in `flotila/signing-keys/<project>` (only
  the control plane reads `flotila/*`), never in a job's variable, and
  no cosign binary is downloaded into builds. The control plane needs
  push access to the build registry, which it has: the managed
  registry's login is a stored registry credential.
### Placement

- **Nomad's node pools, not a meta key.** bootstrap.sh, the join command
  and autoscaling groups already put nodes in pools (introduction tokens
  are bound to one), so a service names a pool rather than a flotila
  meta value that would need its own tooling. A job of one required pool
  is a job *of* that pool; a mix (pools per service, a preferred pool, a
  service without one) runs in `all` with `${node.pool}` constraints,
  `default` for services without a placement so nothing moves on its
  own; preferred is an affinity inside "that pool or default".
- **Volumes decide**: a new volume goes to the roomiest node of its pool
  (the default pool when none; before, any node, which could strand a
  default-pool job), and the pool of anything with data cannot change.
- **Refusing unserved pools**: a required pool needs a node or an
  autoscaling group (which scales up from the blocked evaluations, read
  per pool from the job's `flotila.pools` meta when the job runs in
  `all`); otherwise the deploy would wait without saying why.

### Env history
The history is written where the env is written (`store.Put`, only when
the env variable actually changes), so every path that changes env
(PUT, PATCH, apply, rollouts, approvals, templates, environment copy)
records a version without each handler knowing about it; the handler only
tells who (`App.EnvBy`, not stored in the spec). Versions keep the values
so a restore is exact; they live in one variable per app under
`flotila/env-history/`, which only the control plane reads, not under
`nomad/jobs/<id>/…` where the app's own tasks (a task group named
"history", say) could read them. One variable, last 30 versions and at
most 48 KiB, appended with check-and-set. Restoring is a PATCH field
(`env_restore`) rather than its own route, so approvals, freezes, audit
and rollbacks need nothing new; a failure to record history never fails
the change itself.
### Stale secrets
When each env key last changed is a map kept next to the versions (item
`keys` of the same history variable, and of each env group's variable),
written by the same `recordEnv`/`PutEnvGroup` that see every change, so
no handler knows about it and trimming versions does not lose ages. An
old history without the map is read once: the newest version that added
or changed a key, else the env variable's (or group's) Nomad
`CreateTime`, flagged `estimated`. Stale keys are alert observations
like budgets, target `<owner>/<KEY>@<n>` with n the age in whole
periods: each new period fires once; the key's earlier periods are passed
to `evalAlerts` as "unknown" prefixes so they stay firing instead of
sending a "resolved" when the next period starts, and all resolve when
the key changes. Only names and times are read; values never leave the
store.
### .env import
The file is parsed on the server (`internal/dotenv`, one parser for the
UI, the CLI and the import), and the import is a PATCH field
(`env_import`) like `env_restore`: the handler turns the file into an env
patch of only the keys that differ, so it is one env change with one
history version, and approvals, freezes and audit need nothing new. The
preview never returns values and its error messages never quote a line (a
malformed line may be part of a secret, a base64 blob with `=`). Telling
"changed" from "unchanged" is an oracle for guessing a stored value, so
comparing with a target needs the deployer role there (who can exec into
the app anyway); without a target any viewer may parse. Merge by default:
an import adds and changes, and removing keys the file lacks is an explicit
`remove_missing`. A file with errors is refused whole rather than imported
in part.
### Per-service env
A service's own `env` is stored with the app's env in `store.Put`, but not
in `nomad/jobs/<id>`: the app's env template renders every item of that
variable into every task, so another item there would reach every
service (and an item whose name is not a valid env name makes Nomad kill
the running tasks when the template re-renders, before the new job is
out). It lives in `flotila/service-env/<id>`, one JSON item per service,
which only the control plane reads, and an app with service env is
always "derived": each service gets its own resolved copy
(`ResolvedEnv.Services`, the app's merged env with the service's over it,
resolved on its own so a `${{db.URL}}` there is a link of that service
only) in its link variable's `_env` item, and the job's `flotila.envref`
digest covers it. The record never holds the values (stripped like file
contents), a PUT keeps a service's env by name when the service comes
without `env` (as it keeps the app's), and the env history records the
app's and the services' keys as one flat map, a service's as
`<service>:<KEY>` (not a valid env name, so no clash), so restore, key
ages and stale secrets work unchanged. Other apps' `${{app.KEY}}` read
only the app's env: a reference names an app, not a service.
### Keyless CI deploys
A CI job's OIDC ID token is exchanged for a flotila token instead of
being accepted on every request: the API keeps one kind of bearer token
per request path, verification (discovery, JWKS, signature) happens once
per job, and a rule's role and lifetime are applied in one place. The
flotila token is stateless (an HMAC over project, rule, role, subject and
expiry with the session key), so any replica accepts it without a
write; it is checked against its rule on each request, so deleting the
rule revokes it. Only issuers named by a rule are fetched (the token's
`iss` is read unverified only to pick rules), which keeps the exchange
from being a way to make flotila fetch arbitrary URLs. A rule must pin an
identifying claim (repository, owner, project path or `sub`) to
something narrower than `*`: GitHub's issuer is shared by every
repository on GitHub. The verifier is a few hundred lines of standard
library (RS/ES algorithms) rather than a JOSE dependency.
### Deploy hooks
A hook is a token in a URL rather than an API token with a narrow
scope: tools that can only call a URL (registry webhooks, cron services)
work, and a leaked URL can do one thing to one app. The call does not get
a code path of its own: it builds the request a deployer would send
(`PATCH` with the image or `restarted`, or `POST …/build`) and runs it
through `need()` and `gate()` with an identity `hook:<app>/<name>`
injected in the request's context (never from a header), so approvals,
freezes, policies, signatures, the read-only guard and the audit log
cannot be skipped. Hooks are stored by the SHA-256 of the token (one
variable each, `flotila/deploy-hooks/<hash>`), so a call costs one read
and the store never holds a usable token; the token has 160 random bits,
so a fast hash is enough. A redeploy is `App.Restarted`, a timestamp in
the job's meta: a new job version rolled out like any change (the
Kubernetes `restartedAt` idea), kept by writes that omit it so an apply
or a full PUT does not restart the app again. The answer carries only
what happened, not the app's record: the token is not a sign-in.
Registry webhooks (`server/registryhooks.go`) reuse the same URL rather
than a second endpoint per registry: the payload's shape (Docker Hub's
`push_data`, Harbor's `event_data`, Quay's `updated_tags`, a generic
`image`, GitHub's `X-GitHub-Event` header) picks the parser, and what it
yields is only a repository and tags, which then go through the plain
`?tag=` path. The pushed repository must equal the app's image's (after
normalizing Docker Hub's short names), so a hook can never move an app to
another repository, the same rule as `?tag=`. Pings, other events and
tags the hook's `tags` globs refuse answer 200 `ignored`: a registry
retries non-2xx answers and would hammer a hook that is doing what it was
told. A hook's optional secret makes the URL alone not enough: GitHub
signs with HMAC-SHA256 (`X-Hub-Signature-256`), Harbor can only send a
fixed `Authorization` header, so both are accepted; Docker Hub and Quay
cannot sign at all, so a secret is per hook rather than per app. The
secret is a second item of the hook's variable, never in the JSON the API
returns (`signed` says one exists).

### Compare and promote
Environments are compared by name, app with app and database with
database, rather than by a stored link between them: environment copies,
`flotila apply` and hand-made apps all line up the same way. Records are
flattened like the deploy diff, with env values (and a backup's DSN)
replaced by a short SHA-256 on both sides, so the answer says whether two
values are equal without the server ever returning one; links compare by
database name because their IDs carry the environment. Git apps' images
always differ by name (each app builds into its own repository), so the
commit recorded for each image decides whether they run the same code. A
promotion is not a new code path but one `PATCH` per app through
`gate()`, called in-process as the caller: approvals hold it, freezes
refuse it, policies and signatures check it, and the deploy and env
histories record it like any change. A git app's image normally belongs
to its builds (a `PUT` keeps the stored one); `?promote_from=<app>` lets
it take an image of that app's repository from the same project, checked
in `putApp` so an approval replays it unchanged, and the target's own next
build replaces it, as after a rollback. Missing env keys come over empty
unless the values are asked for: a staging secret should not land in
production by default.
Cloning one app (`POST /api/apps/{id}/clone`, `server/appclone.go`) is the
same idea for a new app: the source's spec is turned into a `PUT` body by a
pure function (`cloneSpec`) and sent in-process through `gated("app.put")`,
so the target's project scope, quotas, policies, domain claims and
approvals are those of any new app. Domains are never carried over (a name
belongs to one app); a service left without them drops the settings
`Validate` refuses without a domain (`Service.DropDomainSettings`) instead
of failing, and the answer lists them. Env values and secret config files
come along only for the source project's admin, the role that may read
them anyway (exports, templates with values); a deployer, who may create
apps in both places, gets the keys empty, so a clone never lets a deployer
move a secret from one project to another. Links are re-pointed by database
name, the same matching compare uses, and dropped (listed) when the target
has no such database; databases themselves are not created, so a clone
never makes something the caller did not ask for.
An environment copy (and so an ephemeral environment or a preview) does
the same per service (`copyServices`): without a domain the settings go,
listed per app as `dropped`, so one app with `cors` no longer fails its
copy. A preview's service gets its own domain and keeps them, except
`path` (its domain is its own) and `redirect_from` (those names stay
staging's and would collide in the domain claims).
### Status badges
A badge is a token in a URL, stored by its hash like a deploy hook, so
it can sit in a public README without a sign-in and be revoked alone.
It is per project, not per app, so one card lists every public image a
project exposes. The image carries only the label its creator wrote and
the value: no app, check or page name, so a badge in a public repository
does not map the cluster. A revoked token, an unknown one and a badge of
a deleted target all answer the same grey "badge: unknown" with 404, so
the endpoint cannot be used to test tokens. The SVG is rendered by hand
(text widths approximated per character class, every string escaped),
not with a library or a font file; it is cached 30 s per replica and
60 s by clients (`max-age=60`), so a popular README costs at most a few
Nomad reads a minute. App state comes from the job, its latest
deployment and the allocation summary, read stale from any server.

### Custom app metrics
An app's own metrics are scraped by the Prometheus flotila already runs
(the autoscaler job), not by a Prometheus per project or an agent per
app: one more scrape job, its targets rendered from the Consul catalog by
a template like the edge's, so Prometheus still needs no Consul access of
its own. A service with `metrics` registers a second Consul service
(tag `flotila.metrics`, not the edge's `flotila`) whose meta carries the
app, project, environment, service, path and interval; Prometheus takes
them as target labels with `honor_labels` off, so an app's own
`flotila_app` label is renamed (`exported_flotila_app`), never trusted.
That label is the whole scoping: callers pick a metric name, a function
from a fixed list (rate, avg, sum, max, min, histogram_quantile), a
window, a service and exact label matchers, all checked against narrow
patterns, and the control plane writes the PromQL with
`flotila_app="<the app in the URL>"` in the selector. No free PromQL is
accepted, not even from admins: a parser that proved a user's expression
only touches one app's series would be far more code than this form,
and charts and alert rules need nothing more. The same query builder
serves alert rules of kind `metric`, which, unlike the other kinds, may
fire below a threshold (`below`) and take any number, because the unit
is the app's. Per-target `sample_limit` and `label_limit` keep one app
from filling the shared Prometheus. Saved charts are one variable per
app, replaced whole on save (a list edited by a few people, rarely).

### Control plane metrics
The control plane exports its own metrics without a Prometheus client
library: `internal/metrics` writes counters, gauges and fixed-bucket
histograms in the text format, which is all a scrape needs, and avoids
a dependency tree for a few dozen series. HTTP requests are labelled by
the ServeMux pattern the request matched (`r.Pattern`, set on the same
request the middleware holds), never by the path, so names in URLs
cannot grow the series; unmatched requests share `none`. Websockets and
streams stay out of the latency histogram (they would only measure how
long people watch). The loops get one wrapper (`loopRun`) around each
tick and the leases one hook in the store's `takeLease`, instead of
metrics code in thirty loops. Their "errors" are the warnings and errors
they log: the loops log and carry on rather than return errors, so a
writer under the log package parses each line's level and message
prefix and counts it for the loop of that prefix while that loop is
running; a counting slog handler would have to wrap slog's default
handler, which deadlocks once it becomes the default. The Nomad API
calls are not counted: the client's exec needs its transport to be a
plain `*http.Transport`, so it cannot be wrapped. Every number is per
replica and in memory; Prometheus sums the replicas, and the Cluster
page's card says it shows the replica that answered rather than
aggregating through Nomad. The scrape token is a bearer secret
(`FLOTILA_METRICS_TOKEN` or generated into `flotila/metrics-token`),
copied into a variable of the autoscaler's Prometheus task, the only
path its workload identity can read, which takes one more line in the
control plane's ACL policy.

### Config files per service
A service's `files` live outside the app record, like env: one variable
per service (`flotila/files/<app>/<service>`, control plane only), so the
record (kept twice, as spec and previous) and the deploy records stay
small; the record keeps each file's path, mode, `secret` and content
hash. A secret file's content is never returned, exported or recorded
(hashes only), and a PUT without it keeps it, as env values. Before a
deploy the control plane resolves references with the env resolver and
writes each file into the service's link variable
(`nomad/jobs/<app>/<service>`, item `_file_<hash of the path>`, beside
the link passwords;
the leading `_` keeps it from clashing with a database ID). A template
per file reads that item and the docker driver binds the rendered file
read-only at its path (`volumes`, a path in the task's `secrets/`). The
user's text is only ever data of the template, never its text, so no
escaping is needed and `{{` in an nginx.conf stays. A `${{db.URL}}`
cannot be resolved by the control plane (the address is the node's), so
the text is split there into JSON segments and the template puts the
database's address and password between them, with the link template's
expressions. Plain files use `change_mode = noop`: a change is a new job
version (meta `flotila.files`, a digest like `flotila.envref`) and rolls
out one instance at a time, whereas `restart` would restart every
running instance at once when the variable changes; a file with a
database reference restarts (with splay) when the address moves, like
`links.env`. Limits follow the variable size (64 KiB): 32 KiB per file,
48 KiB per service, 56 KiB after resolving.

### Health check types
A service's `health` is a Nomad service check in Consul, like the plain
`health_path` check, so the edge's "only passing instances" and the
deploy's `health_check = "checks"` work unchanged for every type. An
app with only `health_path` renders byte for byte the job it did before
(a render test compares the JSON): `health` with its defaults is the same
check, and nothing is added without it. `health_path` stays the short
form: Normalize folds it into an empty `health.path` and then mirrors the
path in force back into it, so old clients, exports and the policy and
diff code that read `health_path` keep seeing the truth; refusing both
would have broken every client that sends back what GET returned (GET
always carries `health_path`). A command check is a Nomad script check
in the app task (exec, no shell added). For a worker it needs a service
registration: a Consul service under the service's usual name, without a
port and without the edge's tag (the edge template selects by tag, and
`depends_on` still accepts only services with a port), which also switches
the group's deploy health from task states to checks. `failures` maps to
`check_restart` (limit, grace) rather than Consul's
`failures_before_critical`: a check that turns critical takes the
instance out of rotation at once, as before, and `failures` adds what
Docker's `retries` plus a restart policy would do. The compose import
keeps a test that fetches localhost on the service's port as an HTTP
check (cheaper, no curl in the image needed) and turns any other into a
command check.

### flotila init and upload-only apps
`flotila init` is a client-side helper: detection reads a handful of
files (no code runs, nothing leaves the machine but the API calls), and
everything it creates goes through the ordinary API, so roles, quotas,
policies and approvals apply. It writes `flotila.yaml` so the setup is
reviewable and repeatable, but creates the resources directly rather than
applying the file: an apply would make the file the whole truth for the
project, which is wrong for a project that already holds other apps.
Without a git remote the app gets `source.upload` instead of an invented
repository: a git source with no repo, built only by `deploy -dir`.
Refusing builds from a ref (409) and previews keeps every other path
honest about there being nothing to clone.

### Shell completion and flotila open
Each command keeps its own `flag.FlagSet` built inside the command's
function, so completion cannot ask the commands for their flags without
running them (and several act before they parse). Instead a static table
(`cmd/flotila/completion.go`) lists commands, subcommands, flags and the
kind of each value, and a unit test parses the package's source
(`go/ast`: `flag.NewFlagSet`/`newAppFlags` names and `fs.Bool`,
`fs.String`… calls) and fails when the table and the definitions differ
or a dispatched command has no entry. That keeps the commands untouched.
The shell scripts are thin: they hand the words to `flotila __complete`,
so all three shells share one Go implementation, and `:files`/`:dirs`
hand path completion back to the shell. Names (apps, databases,
projects, environments) come from the list endpoints with the stored
login, a 5 s timeout and a one-minute cache per server and token in the
user's cache directory; any failure completes nothing, since an error
printed there would land in the command line. `__complete` never does
the OIDC exchange `newClient` may do. `flotila open` builds the hash
route the UI uses (`#/apps/<id>/<tab>`, `web/src/lib/router.svelte.js`)
from the configured server without an API call; only `-site` reads the
app for its first non-wildcard domain.

### Live usage (flotila top)
`GET /api/usage` is one aggregate request so `flotila top` can refresh
every two seconds without a request per app: it reads the records, one
Nomad job list (status), one allocation list with task states (instances
and restarts) and two Prometheus queries summed `by (alloc_id)`. Usage is
added up in Go over the allocations that run now rather than `by (job,
task_group)` in PromQL, because an instant query still returns a stopped
allocation's last sample for five minutes and a redeploy would count
twice. Restarts are those of the current (running or pending) instances,
like `kubectl get pods`; the crash_loop alert keeps the windowed count.
Reserved is per desired instance (the schedule's or autoscaler's count,
none while asleep), unlike quotas, which count an autoscaled service at
its max. The CLI redraws with plain ANSI (home + clear, cursor hidden and
shown again on Ctrl-C) and cuts lines to the width; no TUI library.

### Global search
`GET /api/search` exists so the command palette, `flotila open TERM` and
MCP find anything without every client loading every list. It walks the
same records the list endpoints read (stale reads) and filters each with
the same `identity.sees` the lists use, so a result never shows what the
caller's lists would not; users and teams only when the global role is
admin (what `GET /api/users`/`teams` require), so a token limited to
projects never finds them. It reads only the records' specs: no Nomad job,
allocation, env or file reads (`store.GetSpec`), and an ID
`<project>--<env>--<name>` of a project the caller cannot see is skipped
before its record is read. Records are read eight at a time. Ranking is
deliberately simple and explainable (exact, prefix, word start, anywhere;
then a fixed type order, shorter titles first) and returned as `match`,
so the CLI can pick "the only exact match" without guessing scores. A cap
per type (8) keeps a common name such as a service `web` from filling the
answer. Results carry the UI's hash route, so clients do not rebuild it.
Recent items stay in the browser (localStorage), not on the server: no
new record to keep per user. The palette's quick "Redeploy" is the deploy
hooks' redeploy (`PATCH {"restarted": …}`), so approvals, freezes and
policies apply as for any change.

### Sidebar: sections and parts not set up
The sidebar and the command palette's "Go to" list come from one table
(`web/src/lib/nav.js`), so a page cannot be in one and missing from the
other. Pages of optional parts that are not set up are left out of the
sidebar only, never made unreachable: hiding is about a fresh cluster
looking usable, not about access, which stays the role checks of the
routes (the Admin section is still shown by role alone). Whether a part is
set up is a fact the server already knows (a Nomad service registered, a
cloud account or autoscaling group, a protected environment or access
policy), returned as `features` booleans on `GET /api/system` rather than
the UI calling each feature's list, which would cost five requests and
leak nothing more. Facts are cached 15 s per replica and narrowed per
caller: project facts count only projects the caller sees, autoscaling
only for admins. A fact that cannot be read counts as set up (fail open):
showing an empty page beats hiding one because Nomad was slow. Collapsed
sections are a per-browser preference in localStorage, like recent palette
items, not a server record.

### The app page: a summary first, charts in their own tab
The Overview used to open on charts and end with services, domains and
databases about 6,000 px down. It now opens with a summary built only
from what the page loads anyway (the app record, the fleet summary's
running counts) plus the deploy list the Deploys tab reads, so no new
route: the newest record (`current`) is the last deploy. The summary sits
above the banners (approvals, canaries, failed deploys) because those can
fill a phone's first screen on their own. The charts moved unchanged to a
`metrics` tab, so they load only when asked for: an app page without a
tab, or with one it no longer has, still opens the Overview, which keeps
every old link working.
Pages that only list records (rollouts, image watches, on-call schedules,
incidents) count as "not set up" while the caller would see none of them
(#608): a fresh cluster's sidebar then shows what can be used rather than
four empty lists. The on-call facts come from variable paths alone (IDs
are `<project>--<name>`); a rollout's or a watch's projects are inside its
record, so the cache keeps each record's projects with its modify index
and reads only records that changed: listing them every 15 s stays one
prefix list per kind. A record nobody may see by project (a rollout
target without a project, a watch without one) counts only for callers
who see every project, as in `seesRollout`/`seesWatch`.

### OpenAPI description
`GET /api/openapi.json` is generated from the route table itself rather
than kept as a hand-written file next to it: `server.go` is embedded
(`//go:embed server.go`) and its `mux.HandleFunc` lines are parsed with
the same pattern `TestRouteScopes` uses, giving method, path, the role
`need()` asks for, the approval gate, the handler's name (operationId and
summary) and a trailing comment (description); the scope comes from
`routeScopes`. A route cannot be added without appearing in it, and no
annotation layer over the 500 registrations is needed. Schemas are made
by reflection over JSON tags (`json:"-"` skipped, embedded structs
flattened, custom marshalers left open) only for the main records (App,
Database, Project, the lists, system): the rest of the bodies are built
from maps in the handlers and would need a type per route, so their
shape stays in api.md. It describes the API only, no data, but is served
to signed-in viewers like every other `/api` route (no new open route to
rate-limit). Built once per process (`sync.OnceValues`), about 270 KB.
A unit test also requires a line in `docs/reference/api.md` for every
route, so the hand-written reference cannot fall behind either.

### App and database notes
A note is its own variable (`flotila/notes/<id>`), not a field of the app
or database record: editing a runbook must not count as a change of the
spec (no deploy, no approval in a protected environment, no deploy-diff
entry, no `app.put` gate), and the record stays small for the lists.
Apps and databases share one ID space (both are Nomad job IDs), so one
prefix serves both. The text is an item of its own beside a small JSON
`meta`; 32 KiB of text plus history would not fit the 64 KiB variable,
so each previous version lives in a slot variable
`flotila/note-versions/<id>/<version % 10>` and the note keeps only the
versions' metadata. A save writes the old version's slot first and then
the note check-and-set: when the write loses, the slot already holds what
the winner writes there too, so no retry can leave a slot that disagrees
with the note's history; a slot that holds a newer version answers 404
for the old one. The editor sends the version it started from and gets
409 instead of a silent overwrite. Rendering stays in the browser's own
Markdown renderer (no HTML), like postmortems. Search reads notes only
for apps and databases the caller already sees (one read per note, after
the IDs are listed) and caps a note match at "word" so names rank first.
Export/apply carry `notes` beside the spec but plan them as their own
`notes` changes after the apps and databases, written through the same
handler; left out keeps the note, like the project's admin fields.

### Memory oversubscription
A service's `memory_max_mb` is Nomad's `memory_max`: `memory_mb` stays
the reservation, so everything that counts capacity (placement, quotas,
cost estimates, the Cluster page's reserved bars, right-sizing's savings)
keeps counting `memory_mb` and nothing new has to agree on what a burst
costs. Nomad silently ignores `memory_max` while its scheduler
configuration has oversubscription off, which would leave a user believing
a limit exists that does not; so putApp reads the scheduler configuration
(operator read, already in the control plane's policy) and refuses a new
or raised value with the one command that turns it on. Turning it on is a
cluster-wide operator decision, so flotila does not do it itself. A value
the record already has is kept when the setting is off later: refusing
every unrelated save (an env change) of such an app would be worse than
Nomad falling back to the reservation. The setting is cached 30 s per
replica, but a refusal always reads it again, so turning it on takes
effect at once. Things that judge memory against "the limit" use
`memory_max_mb` when set: the `memory_high` alert scales Nomad's
usage/allocated ratio (allocated is the reservation) by
`memory_mb/memory_max_mb`, the OOM explanation names the limit, and the
policies get a separate `max_memory_max_mb` rather than reusing
`max_memory_mb` (which keeps capping the reservation, as before, also for
databases). Right-sizing a bursting service sizes the reservation from the
95th percentile and the limit from the peak: that split is the point of
bursting. Compose maps a reservation below the limit the same way, with a
warning that the cluster needs oversubscription on.

### Automatic sizes
A service's `auto_size` bounds let a loop change `memory_mb` and `cpu` with
an ordinary PATCH, so validation, quotas, policies, the deploy history and
undo work as for a person. Not an annotation the renderer reads: the record
always says what runs. Running out of memory is read from Nomad's task
events, not from Prometheus, so the urgent half works without the metrics
component; only instances of the running job version count, since one of the
old size may be killed while the new one starts. The change is recorded
before the PATCH: a replica that dies in between leaves either a record whose
size is not the service's (ignored) or all an undo needs. Lowering is slow
on purpose (three days of metrics, at most half, two weeks of rest after a
failure). A service with volumes restarts to change size, so it only grows,
when it is down anyway. Files keep a size within the bounds; otherwise
GitOps with self-heal and the loop would undo each other.

### GPUs and ephemeral disk per service
A service's `gpu` is a Nomad device request on the app task, never on its
sidecars: `<vendor>/gpu` (plain `gpu` without a vendor, so any vendor's
plugin fits) with the model as a case-insensitive `regexp` constraint on
`${device.model}` instead of the exact `<vendor>/gpu/<name>` form, because
fingerprinted names are long ("NVIDIA A100-SXM4-40GB") and users think in
"A100". Nomad would accept a request no node can ever satisfy and leave
the deployment blocked, so putApp checks it like `memory_max_mb`: one node
list with `resources=true` (no per-node reads), cached 30 s, re-read before
a refusal, a request the record already has kept (its node may be
drained). It checks one device group per node with enough healthy
instances, as Nomad's allocator does, but not free devices: busy GPUs are
a capacity question Nomad answers by queueing, which explain then names.
Quotas count GPUs like CPU (instances × count, autoscaled at max) and costs
price them per hour (730 a month) since GPU servers are rented that way.
`disk_mb` is only the group's `ephemeral_disk` size; it is not counted in
quotas or costs (Nomad's 300 MB default was never counted either).

### Graceful shutdown per service
A service's `shutdown` maps to three Nomad fields at two levels: `signal`
and `timeout` to the app task's `kill_signal`/`kill_timeout`, never to
sidecars (a log shipper or proxy should keep stopping fast, and has its
own defaults), and `delay` to the **group's** `shutdown_delay`, not the
task's: flotila registers its Consul services on the group, and only the
group delay runs after their deregistration, which is what takes the
instance out of the edge's upstreams before the app sees the signal.
Durations are kept as the user wrote them (like `start_timeout`) and only
the signal is canonicalized (`quit` → `SIGQUIT`), so a diff or export
shows what was typed. The bounds are flotila's (timeout 1s-30m, delay
0-5m) and the signal is an allow list of the ones apps drain on, not
everything Docker accepts: SIGKILL/SIGSTOP would defeat the point. Nomad
clients silently cap `kill_timeout` at their `max_kill_timeout` (30 s by
default) and the control plane cannot read client configuration, so
bootstrap.sh raises it to 30m on new nodes and the docs say what to add
elsewhere, rather than putApp refusing a timeout it cannot verify.
Compose `stop_grace_period`/`stop_signal` and Render's
`maxShutdownDelaySeconds` map onto it (clamped with a warning).

### Container options per service
A service's (or sidecar's) `container` block carries the Docker options
images commonly expect (user, working_dir, init, hostname, shm_size,
tmpfs, ulimits, extra_hosts) and nothing that reaches the host:
privileged mode, capabilities, devices, sysctls and security options stay
refused by design, and `render/hostaccess_test.go` keeps checking every
rendered job. Tmpfs is the one new mount kind, and the audit allows a
`mount` config only when every entry is `type = "tmpfs"` without a
source: it is memory inside the container's own mount namespace, counted
against the task's memory limit like `/dev/shm`. The user may not be root
(uid 0 or `root`): an image that runs as root still does so without the
setting, but a spec cannot lift an image that drops root back to it.
Ulimits are an allow list (nofile, nproc, memlock, core) with bounds,
stored as `soft:hard`; extra hosts take IP addresses only (no name to
resolve on the node) and never loopback, link-local, multicast or cloud
metadata addresses, the same addresses the outbound guard refuses. The
options apply to the service's own tasks, not to cron, release or run
jobs, which keep the image's defaults like they keep its entrypoint.

Hardening (#676) only ever takes away: `read_only` (readonly_rootfs),
`cap_drop` (an allow list of Docker's default capabilities, or ALL) and
`no_new_privileges` (`security_opt = ["no-new-privileges"]`). The audit
allows `security_opt` only with exactly that one value and never
`cap_add`; `cap_drop` and `readonly_rootfs` are not host keys at all. A
read-only root gets an automatic 64 MB tmpfs at `/tmp` (many runtimes
write temp files there), skipped when the container has its own tmpfs
there or a volume or config file sits at or under `/tmp`, so it never
hides one. `no_new_privileges` is the one secure default: a `*bool`
where nil means off, so stored records and their rendered jobs stay as
they are (no migration, no redeploy on upgrade), and putApp (and plans,
so apply does not flip-flop) fills a value the request left out: true
for a service the stored app does not have, the stored value for one it
has. A Normalize rule could not tell a new service from an old record,
and setting it at create time only would let every later PUT that omits
the field (an apply of a file without it, a form without the block)
turn it off again. Terraform leaves an unset value null in the state, so
the server's default is not drift. Sidecars get it only when set: they
are often third-party agents with their own needs.

### Postgres extensions per database
A database's `pg_extensions` is a second field next to `extensions`
rather than more names in it: `extensions` picks the image (and is
created by the poststart setup task, so changing it changes the job and
restarts postgres), while contrib extensions need no image or restart, so
they are created through exec like the users per link. Names come only
from an allow list (the official image's contrib plus the image's own
extension), so the SQL is `CREATE EXTENSION IF NOT EXISTS "<constant>"`
and nothing a user typed reaches psql; extensions that need a preload or
another image are left out on purpose. A save creates them when the
primary runs; otherwise the maintenance loop, which already visits every
postgres database under its lease, retries while a wanted name is missing
from the record's `ext_applied` (kept in the same
`flotila/db-maintenance/<db>` variable, so no extra read per tick and the
record is cleaned up with the others). Removal never drops: an extension
can carry columns and indexes, and losing them by unticking a box is
the wrong default, so the list only says what must exist, and dropping
one left installed is an explicit admin action without CASCADE.
### Database configuration parameters
A database's `params` go onto the server's command line (postgres `-c`,
mysqld `--name=value`, mongod options and `--setParameter`, redis
`--name 'value'`) rather than into a config file: it is where flotila
already puts insights and `maxmemory`, the replica start scripts pass
the same arguments on, and a job change is exactly the restart a server
setting needs. Names come from an allow list per kind with a type each
(ints with ranges, sizes and durations in the engine's units, enums,
booleans, redis event letters), so every value matches a small regexp
and can sit in a shell command line; free-form engine settings
(`fsync`, `sql_mode`, `save`) are left out on purpose. Settings flotila
already owns (preloads, `performance_schema`, `maxmemory`, replication
and archiving, ports, data directories, passwords) are a separate
"managed" list that is refused with the field to use, instead of being
merged: two sources for one setting would make the rendered order decide.
Values are stored canonical (names as the list spells them, units and
booleans as the engine prints them), so plans, Terraform and the
database page compare like with like; JSON numbers and booleans are
accepted for `flotila.yaml`. Caches that must fit in the container are
checked against `memory_mb`, and `max_connections` replaces the fixed
100 in the pooler's limit. Current values are read through exec with
the clients insights use, not stored: the server is the truth, and a
value set but not yet applied (a pending restart) shows as a difference.
### Sidecar and init tasks
A service's `sidecars` are Nomad tasks with lifecycle hooks in the
service's own task group, not separate groups: only tasks of one group
share an allocation's network namespace and `/alloc`, which is the whole
point of a sidecar or an init task. The main task stays `app` (logs,
exec, metrics, right-sizing and alerts all select it by that name), so a
sidecar's name may not be `app` or `depends-on`, and every place that picks
a task takes an explicit `?task=` instead of guessing. Each sidecar pulls
its own image with that image's registry credentials, copied to its own
task path `nomad/jobs/<job>/<group>/<task>` like the app task's (a task
can only read its own task path, so it cannot share the app task's copy);
the app's env and link passwords already live at the job and group paths,
which every task of the group may read, so `inherit_env` is just the same
templates and needs no new secret copies. A sidecar's own `env` is plain
spec, not a secret store: secrets come through `inherit_env`. Quotas and
costs count an instance the way Nomad sizes the allocation (sidecars add
to the app task, init and post_stop tasks only when larger than it), so
the numbers match what the scheduler reserves; right-sizing stays per app
task because its metrics are per task and a sidecar has no knobs there.
Init tasks run alongside the `depends_on` waiter (Nomad starts all
prestart tasks together); chaining them would need a shell in every image.

### Terraform data sources
The provider's data sources (`flotila_project`, `flotila_environment`,
`flotila_app`, `flotila_apps`, `flotila_addon`) read the same endpoints
as the UI and add none: the API has no filter by environment, so
`flotila_apps` and `flotila_environment` list what the token sees and
filter in the provider, which keeps one code path for project scoping. A
database's `url` and `host`/`port` come only from the credentials endpoint
(deployer, and the `addons` scope for a scoped token)
rather than a new read-only field: a viewer token gets the rest with a
warning instead of an error, so one configuration plans for every role,
and `credentials = false` keeps a password out of the state entirely.

### Optimistic concurrency and idempotency keys
- **ETag = hash of what is stored, not the modify index.** A background
  loop that rewrites a record unchanged moves the variable's index but not
  the ETag, so clients do not get 412s for writes that changed nothing. An
  app's ETag covers its spec and the modify indexes of its env and service
  env variables (they are written only on a change), never env values:
  viewers see ETags and a hash of a short value could be brute-forced.
- **Check, then check-and-set.** The If-Match check reads the record from
  the leader and remembers the variable's modify index (`Expect` on the
  record, never serialized); the store re-checks it before writing files
  and env and writes the spec with `CheckedUpdate` on it, so two writers
  with the same ETag cannot both win. Only the request's own first write is
  checked (`Expect` is cleared after it). DELETE checks at the start
  only (it removes, it does not overwrite). In-process calls (apply,
  promote, bulk) never check: apply checks the plan's ETag (its ID plus
  the ETags of the records it changes) as a whole instead, kept apart from
  the plan ID so gitops' drift runs do not move with unrelated writes.
- **Idempotency records are sealed.** The record's name hashes the
  credential and the key, and the kept response is AES-GCM sealed with a
  key derived from them; the Idempotency-Key is never stored, so the
  record of a token's creation does not give the token away. A claim is a
  CAS create of a pending record; a pending record older than 2 minutes
  (a replica died mid-request) is reclaimed. 5xx, 409 and 429 answers are
  not kept (a retry should run), nor responses over 256 KiB. Expired
  records are purged hourly-ish by a loop under a lease; an expired one
  is also simply replaced on its next use.

### First-run setup

- **Done is read, never stored** (`server/setup.go`): each step's state
  comes from the cluster on every `GET /api/setup` (an admin account, the
  primary backup repository, a notification channel, a registry builds
  push to, the apps domain, an app the caller sees), so the CLI,
  bootstrap.sh, another
  admin or another page completes a step without the setup knowing.
  `flotila/setup` keeps only skips and the checklist's dismissal, written
  check-and-set with a re-read on conflict; a done step wins over a skip.
- **The login hint is one boolean** (`GET /api/login/hint`, no sign-in,
  rate limited like other open routes): whether any account exists. That
  much already shows (the install token is the only way in), and nothing
  else (names, counts, the setup state) leaves without a sign-in; an
  error answers false, the usual password form.
- **The first admin has its own route** (`POST /api/setup/admin`) instead
  of the UI calling `PUT /api/users/{name}`: it only creates (a
  check-and-set create, 409 for a taken name), so a stale Setup page or a
  second admin racing it can never reset an existing account's password.
  The UI then signs in with the new password, dropping the install token
  from the tab, so the second factor is enrolled on the real account.
- **The first app comes right after the admin account** (#605): a new
  user wants to see something run before configuring backups and alerts,
  so the steps are in two groups, `start` (admin, `first_app`) and
  `production` (backups, notifications, registry, apps domain). The first
  app is done when an app exists, not a project: the step creates the
  project on the way. It replaced the `project` step; PATCH still takes
  `project` and a skip stored under it counts, so older clients and
  records keep working. The registry is installed in place (the app form
  and the step) through the same `PUT /api/registry` and
  `PUT /api/components/registry` as the Components page, with
  `registry.<apps domain>` as the default domain, which the apps domain's
  wildcard record already points at the edge.
- **The checklist ends** when every step is done or skipped, or on
  **Hide**: platform health findings are shown next to it but do not keep
  it open, since a real cluster always has some warning.

### Shared storage (preview)

App volumes on host volumes tie an app to one node. Shared volumes are
JuiceFS file systems: data in S3, metadata in Postgres, attached through
CSI. `internal/sharedfs` is the mechanism, `server/sharedstorage.go` the
control plane's part, `flotila storage-node` the daemon on each node (#995).

- **Metadata outside Nomad**: two Postgres servers under Patroni with the
  cluster's Consul as its store. In a Nomad job, storage would need Nomad
  to start and Nomad's jobs would need storage.
- **One holder per volume, fenced in the database.** Nomad may start an
  instance elsewhere while the old node, cut off, still writes. So each
  volume has a record with its holder and each attachment its own database
  role. Taking a volume over marks it `fencing` (check-and-set), closes the
  old role and ends its sessions, and only then makes a role for the new
  node: the old mount cannot commit metadata any more, whatever it does.
- **Several holders are an exception the app states** (`concurrent_volumes`,
  `sharedfs/many.go`). Then the record has a row per node, and a grant leaves
  neighbours alone that Nomad calls up; one that is lost is still cut off first.
  Whether several may hold a volume is read from the app at each grant and not
  stored, so a restore or move, during which the answer is no, waits until all
  let go. The second node waits until the first has formatted the volume. Locks
  of a lost neighbour are removed by JuiceFS with its session.
- **A volume is taken only when Nomad says the holder is down**, or gone,
  read from the leader; an error takes nothing. An admin can detach one by
  hand (`POST .../detach`).
- **Two loops.** Grants run every second on *every* replica without a lease:
  an app waits for them, a lease would add its expiry to each failover, and
  the record's check-and-set makes two replicas at once harmless. The
  plugin job, node sign-ins and the servers learnt from Patroni are synced
  every 30 s under a lease.
- **Nodes have little to steal**: a node signs in with its own role, which
  can only call security-definer functions about its own mounts; its
  password is in `flotila/cluster/storage/nodes/<id>`. The variable is
  written as not ready before the database knows the role, and as ready
  after, so an interrupted sync repeats with the same password.
- **The mounts belong to a daemon outside Nomad**; the CSI plugin job only
  passes calls to its socket. Updating or losing the plugin's container
  does not touch a mount, and the job needs no privileges.
- **Database servers are set up from a document.** flotila keeps one per
  server in `flotila/cluster/storage/servers/<name>` (strings only) and
  `deploy/storage-server.sh`, as an agent on the machine, applies it: it
  checks every value against a pattern before it reaches a configuration
  file. A server joins with a JWT for its name only, then reads with a token
  that sees these documents and nothing else. What flotila may not read, the
  cluster's Consul key, comes from `bootstrap/join-storage`, written by
  bootstrap.sh. Names are never used twice, and each setup has an ID in the
  Patroni scope and the backup path, so an old server or an earlier setup's
  data cannot mix with a new one.
- **A machine in a cloud account is the same server.** flotila creates it with
  the join command as user data, repeated until its document is there, since the
  document needs the private address the provider gives it. It asks for nothing
  the account can answer: the network is the one with the cluster's servers in
  its range. The machines carry the label `flotila-storage`, a name no
  autoscaling group may have, so the autoscaler never lists or deletes them.
  flotila deletes one only when its database never reported.
- **Mounts reach Postgres through the daemon, which speaks its protocol**
  (`sharedfs/proxy.go`). JuiceFS hands a lost connection to the app as an I/O
  error and repeats a transaction only for "bad connection". The proxy
  answers that when the primary goes away, but not once a COMMIT was sent:
  whether that one happened is unknown. systemd holds the listening socket,
  so a restart of the daemon (each release) makes connections wait.
- **A restored metadata database is a new setup.** Restoring in place would
  let the old members, log and mounts mix with it. Under a new name Patroni
  starts from nothing, the old data only moves aside, and the backups of before
  stay untouched. Nodes still have mounts from after the backup, so the restored
  database lets nobody in until the control plane has dropped all their roles;
  block numbers jump ahead, because numbers given out after the backup are
  already in the bucket and in caches.
- **App volumes keep their names.** A volume on shared storage is a CSI volume
  with the name its host volume would have, so a job differs only in the
  volume's type. In JuiceFS and the bucket it has a random short name:
  a deleted volume's name is free at once while its files are still being
  removed. CSI volumes belong to a namespace, so a second registration in
  `flotila-system` serves backups, restores and moves.
- **Apps see a subdirectory** of the file system (`data`): JuiceFS puts its
  own files (`.trash`, `.stats`) into the root, and an app that lists or
  changes the owner of its volume would trip over them.
- **Backups read beside the app**: a read-only role per volume, outside the
  holder record, which cannot change metadata.
- **The files are copied by rclone, not by JuiceFS.** A block never changes
  once written and is written before the metadata that names it, so a copy
  made after a point in time holds every block that point needs. What leaves the
  bucket moves aside in the copy for 35 days, longer than the metadata's
  oldest backup: an older restore finds its blocks, and a bucket somebody
  emptied does not empty the copy an hour later. Copying stops during a
  restore, and after one that failed, or it would take a half-filled bucket for
  the truth.
- **The backup may live in the cluster's backup repository.** The record
  keeps copies of its address and keys rather than a reference, so storage does
  not depend on that variable at run time; the sync loop refreshes them. When
  the repository can no longer be used, the last good copy stays and the page
  warns.
- **Moving is an action, never a side effect of a save.** An app's PUT that
  changes `storage` is refused, so a file applied from Git cannot stop a
  service for a copy. The copy runs with the service held, compares each
  file, and the record switches only after it; the source is deleted last.
- **Files are deleted an hour after the volume**, prefix by prefix, so a
  mount that is still ending does not write into a half-emptied one.
- **The bucket and its keys are fixed while volumes exist**: JuiceFS keeps
  them in each volume's metadata. Rotating them is not solved yet.

### Network isolation between projects

Opt-in (`flotila/network-isolation`, mode `off`/`audit`/`enforce`,
default off): a container of one project cannot open a connection to a
task port of another project. `internal/netiso` computes the rules,
`server/netiso.go` publishes them, the node agent (`flotila-agent`,
bootstrap.sh) applies them with iptables.

- **Why iptables on the nodes, not Consul Connect or Docker networks.**
  Every app task is a Docker container on the default bridge with dynamic
  host ports on the node's private address, and links reach databases at
  their Consul address (node address + dynamic port). Connect would put
  an Envoy sidecar into every group, change every address the links and
  the edge use and need mTLS everywhere: a different platform, not an
  option. A Docker network per project works on one node only (no
  overlay without Swarm). Filtering in Docker's `DOCKER-USER` chain needs
  nothing in the jobs, works with dynamic ports and any number of nodes,
  and the agent already runs as root on every node.
- **Classified by container, enforced where the packet starts.** Across
  nodes the receiver sees only the sender node's address (Docker
  masquerades container traffic), so it cannot tell two projects on that
  node apart. So the check runs on the sending node, where the source is
  still the container's own bridge address: the hook is `-i
  docker0|br-+|nomad -j FLOTILA-ISO` (traffic that starts in a local
  container) in two chains. `DOCKER-USER` sees connections to other nodes
  and, with `bridge-nf-call-iptables` on (the agent loads `br_netfilter`),
  to neighbours on the same bridge. `INPUT` sees connections to a published
  port of the container's own node: Docker's DNAT skips packets from its
  bridge and leaves them to docker-proxy. That hook must stay before the
  host firewall's chain, which accepts containers. `FLOTILA-ISO` sends a packet to a project's chain when its
  destination is a protected endpoint: a local container of that project
  (after Docker's DNAT, all its ports, also container to container on the
  bridge) or `<node address>:<dynamic port>` of one of its allocations on
  any node. The project's chain returns for the project's own containers
  and drops (audit: counts and returns) the rest. Platform containers
  return at the top. Traffic arriving from another node (`-i eth0`) is not
  checked again: its node already did. Host-network tasks (the edge, the
  log and trace collectors) and host processes (Consul checks) never pass
  `FORWARD`, so they are not affected; the edge and the control plane are
  platform anyway.
- **Groups**: `p:<project>` for jobs with `flotila.project` meta (apps,
  databases, cron, release, runs) and `flotila-build-<app>` (a build runs
  the project's Dockerfile, so it is the project's, not the platform's);
  `legacy` for apps and databases from before projects; `platform` for
  `flotila-system` and `flotila`/`flotila-*` jobs of `default` plus the
  admin's `trusted_jobs` (`namespace/job`, `*` suffix); everything else
  (other namespaces, hand-made containers) is unknown: allowed to reach
  platform ports and the outside, never a project's ports. Environments of
  one project stay connected (previews, copies, old cross-environment
  links); old cross-project links are the one legitimate flow it breaks,
  and the report lists them first.
- **The control plane computes, the agent only substitutes.** The rules
  are Go (tested), one document for the whole cluster in
  `flotila/cluster/netiso/rules` (gzip + base64, written only when its
  hash changes, a loop every 5 s under a lease). Placeholders `@{group}`
  stand for "each local container of the group"; the agent classifies its
  containers by Docker's labels (`com.hashicorp.nomad.alloc_id`, and
  `namespace`/`job_name` from the client's `extra_labels`) against the
  document's `alloc`/`job` tables, with the same fallbacks as the control
  plane for jobs the document does not know yet (a new app's
  `<project>--` prefix, `flotila-system`), expands the lines and loads
  them with one `iptables-restore --noflush` (atomic). It refuses a
  document with any line outside a fixed grammar (the same regexp in Go
  and in the script, checked by a test), so the variable cannot become a
  way to run arbitrary iptables as root.
- **Timing.** The agent re-reads the document with a blocking query (it
  reacts at once) and lists Docker's containers every 2 s. A brand-new
  container is unknown for up to that long: its first SYNs toward its own
  project's ports on other nodes are dropped and TCP resends them, so a
  connect is slower, not refused. A brand-new allocation's ports are
  open to everyone until the next document (5 s + the agent): new
  endpoints fail open, so links are never cut by a race.
- **Off is clean, a reboot is repaired.** Mode off writes a document
  saying so and every agent removes its hooks and chains. Rules live in
  the kernel only; after a reboot or a Docker restart the agent sees its
  hook missing and loads them again (until then: open). Nomad, Consul, SSH,
  the edge's ports and the host firewall's chains are not touched; only connections a container starts are filtered, and
  established ones are never cut (restart an app to drop old
  connections).
- **Audit first.** `audit` loads the same rules with `RETURN` instead of
  `DROP`, and the agents report the packets that hit each project's last
  rule: the report shows what enforce would block, per project, before
  anything breaks. `GET /api/cluster/network-isolation` also computes the
  dry-run from the catalog without any agent: groups, endpoints, nodes,
  cross-project links, unknown jobs with running allocations, nodes
  without an agent.
- **Limits**, stated in the docs: nodes without the agent (clusters
  without TLS) do not enforce, and traffic from them is not checked by the
  receivers; containers outside Docker's bridges (Nomad `bridge` mode,
  host network) are not classified; IPv4 only; a container escape on a
  shared node defeats any network rule, so full isolation is this plus
  node pools per project reserved by a `node_pools` policy.

### Previews and PATCH
Pull request events arrive on the app's existing webhook (same HMAC
secret); `previews.from` must be the app's environment. Opening copies the
environment with two overrides: git refs of the request's repository and
preview domains (one label under `previews.domain`, so one wildcard
certificate covers all). Closing runs the same teardown as
`DELETE …/environments/{env}?purge_data=true`; a stale read can still show
the just-deleted apps as links, so database deletes are retried briefly.
Creation and teardown run the normal handlers as a deployer identity named
`webhook:<app>`, so they are validated and audit-logged like a user's.

Preview data (`previews.data`) is filled after the copy, not during it:
the webhook answers at once, and the copy's database has to be healthy
before anything can be restored into it. Opening leaves one record per
database (`flotila/preview-data/<db>`), and a loop advances it under a
lease like rollouts: wait for health, then the ordinary restore job with
the source's newest backup, or the seed as an ordinary one-off run of the
preview's app (so the seed sees exactly what the app sees). Reusing both
means no new job kinds and the same logs in the same places. The backup
must be recent (`max_age`) so a preview never silently starts from a
months-old copy; a missing repository fails at once instead of retrying.
The record goes when its database does (the preview closed).

Branch previews (`previews.branches`) reuse the same open/rebuild/close
helpers (`openPreview`, `rebuildPreview`, `closePreview`); only the
trigger differs: a push to a matching branch, a push with a zero `after`
for the deletion. The environment is `br-<slug>`, because a branch name
does not fit the environment alphabet: lowercase, dashes, cut to 27
characters, and `br-<slug>-<hash>` when two branches slug alike. Since the
name is lossy, the branch each environment previews is kept apart in
`flotila/branch-previews/<project>` (check-and-set), and pushes and
deletions look the branch up there instead of recomputing the name; a
record whose environment is gone is ignored and dropped by
`removeEnvironment`. Pushes to the preview's own apps are not built by the
ordinary push loop (that skips every preview environment) but by the
branch preview path, so per-app webhooks (which only the source app has)
and connections behave alike and watch paths apply to both. The limit is
separate from the pull requests' `max` so a busy branch pattern cannot
starve request previews.

`PATCH /api/apps/{id}` turns the stored app (with its env and backup source)
into JSON, applies the merge patch, and runs the PUT handler: one code path
for validation and deploy.

### Logs and metrics

No extra component: the control plane proxies Nomad's client APIs. Logs are
`AllocFS.Logs` for stdout and stderr, streamed as chunked plain text (the edge
proxies with `flush_interval -1`); metrics are a point-in-time read of
`/v1/client/allocation/<id>/stats` per running instance. A request can only
name an allocation of the app or database in its path. Clients must set
`telemetry { publish_allocation_metrics = true }`.

Central logs keep what the live view loses (an instance or node that is
gone, search across apps). The store is VictoriaLogs: one binary with its
own disk format, retention by time and by disk use, full-text search,
field filters and a tail API, in a few hundred MB of memory; Loki needs
object storage and several components for the same, Elasticsearch or
OpenSearch a JVM and gigabytes. Vector, a system job, reads the containers'
output from the Docker API rather than Nomad's log files: the Docker API
carries the labels Nomad puts on containers (`extra_labels`: job, group,
task) and reads every container on the node without a host path per data
dir. The store keeps its data on a sticky ephemeral disk, like the metrics
history: losing it with a node is acceptable for logs that are a
convenience, and nothing in the control plane depends on it. The control
plane never takes LogsQL from a caller: it builds the query from the
filters, adds the project list of a limited user and keeps the platform's
namespace to admins, so scoping cannot be escaped with a query.
Saved log searches follow the same rule: they store the filters, not
LogsQL (the issue asked for a query; the filters are what a query may
safely be), and every run of a saved search goes through `logFilter` with
the runner's identity. Sharing a search therefore shares no access: a
shared search a viewer can no longer run is listed with the reason
instead. Shared searches live per project (one variable, written
check-and-set) so a project's deletion takes them along, and only that
project's deployers save them; a user's own live under
`flotila/log-searches/user/<name>`. Because filters and `log_match`
rules use the same fields, a search becomes an alert rule without a
translation that could count different lines.

Secret values in an app's output are masked when flotila shows it, not
when it is collected (#723). Masking at the collector would need the
values on every node in Vector's config and would also rewrite what log
drains and the app's own files hold, which is the app's data; masking at
read time keeps the values in the variables the control plane already
reads and changes nothing but what people see. The matcher is built per
app on the server from the variables its tasks read (env, service env,
link variables with database passwords and the resolved env of groups,
references and external secrets), so it can never be sent to a browser,
and is one Aho-Corasick automaton over every value and its URL-encoded and
base64 forms: a line costs one pass whatever the number of secrets and no
allocation when it holds none (benchmarked at about 4 ms per 10 000
lines). It is rebuilt when the modify index of one of those variables, the
record or the project changes, checked at most every 10 s. Which values
are secret reuses the stale-secret key patterns (one definition of "a
secret key" per project) plus build secrets and URLs with a password;
short values, booleans, numbers and the app's domains are left alone,
because masking them would garble ordinary lines. Streams are masked line
by line, holding back an unfinished line for a moment, so a value split
across two reads is still found. A text search in central logs could
otherwise tell a viewer, line count by line count, whether a guess is a
prefix of a secret; lines whose match was only inside a masked value are
dropped from the results, and a log exclusion preview counts on masked
lines for the same reason. A hit is also a finding (`secret_in_logs`, a
record per app with key names only, deduplicated per day by check-and-set
across replicas) because the real fix is in the app.

Tracing follows the same shape with VictoriaTraces as the store (the
VictoriaLogs engine: spans are rows queried with LogsQL, so the scoping
code and its rules carry over) and the OpenTelemetry Collector as a
system job, because apps speak OTLP and a node-local endpoint needs no
address that changes when the store moves. The collector listens on the
Docker bridge address of its node, reachable from the containers there but
not from the network (an OTLP endpoint has no authentication). Apps learn
it from the env, not from settings: while the collector job exists, each
deploy adds `OTEL_EXPORTER_OTLP_ENDPOINT` (with Nomad's
`${attr.driver.docker.bridge_ip}`, so it is right on whichever node the
instance lands), the service name and resource attributes naming the
project, environment, app and service; as task env they lose to the app's
own env. Those attributes are how a limited user's view is scoped, and
they are only as true as the app that sends them: an app can label spans
with another project, so traces, like logs, are treated as written by the
apps (an app can add spans to another project's list, never read one).
Logs link to traces through a `trace_id` the log collector takes from JSON
lines, so neither store depends on the other. Tracing is opt-in (unlike
logs): it costs a collector per node and does nothing until apps are
instrumented.

Continuous profiling is one Pyroscope (single binary) without a collector:
the SDKs and agents push to it directly, and Pyroscope's push API has no
node-local relay as small as the trace collector. So the address apps get
is resolved at deploy time from Pyroscope's Nomad service, and its port is
static (4040) so restarts and job updates keep it; only a move to another
node needs a redeploy (its sticky disk keeps it in place otherwise). The
service is a Nomad service, never in the Consul catalog, so the edge cannot
route to it. The UI reads profiles only under an app
(`/api/apps/{id}/profiles…`), so need() checks the project like any app
route, and the control plane writes the whole label selector itself:
`service_name` is `<app id>--<service>` (IDs and service names have single
dashes only, so the name maps back to one service), set as
`PYROSCOPE_APPLICATION_NAME` on deploy and checked against a strict regexp
before it is quoted; the request contributes only the profile type
(Pyroscope's five-part format), windows and a node cap. Answers are capped
in size and time. Pyroscope itself has no authentication, which leaves the
same gap as logs and traces: workloads in the cluster can reach it, so
profiles are treated as written (and readable) by the apps. The flame
graph is drawn on a canvas (16k nodes stay fast); its accessible form is
the live region of the focused frame and the functions table.

Log drains are sinks of the same collector, not a forwarder of their own:
Vector already has the lines with their project, app and level, speaks
Loki, Datadog, HTTP and syslog, and batches and retries. The control plane
renders every project's drains into one JSON config file kept in the
collector job's own variable, so credentials reach only the collector's
tasks, and a change is a template re-render that restarts Vector (it keeps
its read positions). Each drain filters on the shaped line (namespace
`default` and its project first, so a drain can never carry the platform's
or another project's lines) and has its own memory buffer that drops the
newest lines when full: a slow destination must not back-pressure the
shared pipeline into the central store. The status comes back through the
store rather than a port per node: the collectors send Vector's own
counters and errors for drain components as lines of their own job, and
the control plane reads the growth of each node's counter over 15
minutes. The test send goes from the control plane, which checks the URL
and credentials but not the nodes' route out; that trade is stated in the
UI and docs.

Log exclusion filters run in the same collector and the same rendered file
as drains, so a dropped line costs nothing anywhere: a chain of one Vector
`filter` (or `sample`) transform per rule between the shaping step and a
pass-through `logs_kept`, which the store's sink and every drain read. One
transform per rule, rather than one remap for all, is what makes a
per-rule dropped-line counter free: Vector already counts each
component's discarded events, and they travel back as lines like a
drain's counters. A rule's ID is a hash of what it matches (not its note),
so its counter survives reordering and starts over when it changes. The
job file defines a pass-through `logs_kept` while the variable is empty,
and the control plane renders the chain only for a collector whose job
file reads `logs_kept` (an older one keeps the drains-only config), so an
upgrade never breaks a running collector. Patterns are validated in Go
but run in Rust's regex, so validation refuses the constructs the two
read differently, and every pattern (a `contains` too, quoted) is written
as a VRL regex literal with `'` spelled `\x27`, the one character that
could end the literal. The rules live in the project record because they
are project settings like freezes or policies (exported, applied,
Terraform); the endpoint replaces the whole list so the UI cannot race
itself rule by rule.

The metrics history reuses the Prometheus the app autoscaling job already
runs rather than adding a metrics stack: it scrapes the Nomad agents and the
edge anyway, so keeping a few more series (node CPU/memory/disk, allocation
CPU and restarts, edge latency histogram, status codes, bytes) and a longer
retention (15 days, size-capped, on a sticky ephemeral disk) costs little.
History is a convenience, not a record: losing it with its node is
acceptable, and the control plane stays stateless. The API never takes
PromQL: the server builds every query from the app, database or cluster in
the path and a fixed range, so project scoping holds and a viewer cannot
read other projects' series. Restarts come from a per-allocation counter
that appears with the first restart, so a step counts
`counter - counter offset step`, or the whole counter for a new series.
`FLOTILA_PROMETHEUS` points at a Prometheus of one's own that scrapes the
same targets.

Right-sizing reads the same history with instant queries over 5-minute
subqueries (the busiest instance of each task group at each step, then
the window's 95th percentile or maximum), so a service with many
instances is sized by its worst one, the instance a too-small reservation
would hurt. CPU is sized from the 95th percentile and memory from the
peak: a CPU spike only slows an instance (Nomad's CPU is a share), a
memory peak over the reservation kills it. A suggestion appears only past
a threshold (70% of the reservation and a minimum step) because each
apply is a redeploy, and nothing applies on its own: the history may miss
a monthly peak the owner knows about. Apply is a plain `PATCH` of the
service, so approvals, freezes, quotas and the audit log hold as for any
change.

Service level objectives (a web service's `slo`) are measured from the
same edge counters as `error_rate` and `latency_high`: the 5xx share of
`caddy_http_requests_total` and the share of
`caddy_http_request_duration_seconds_bucket` at the objective's bound, so
a latency objective names one of the histogram's buckets instead of
interpolating a percentile that the buckets cannot give exactly. Nothing
is stored: budget and burn are queried when asked (one query per window
for every service at once), and the alerts are two more metric kinds of
the alert loop. They follow the multi-window burn rate recipe (fast: 1 h
and 5 min at 14.4, slow: 6 h and 30 min at 6, the lower burn of the pair
compared with the threshold), so a short spike does not page, a steady
slow burn still does, and an alert resolves minutes after the burn
stops. The burn rate of a window is the same for a 7 or 28 day SLO; only
the budget left depends on the window, which is capped by the
Prometheus retention.

Cost estimates price what already exists instead of keeping a ledger:
nothing is stored but the prices (`flotila/pricing`, one variable for the
cluster), and the estimate is computed on request from the running
instances (Nomad job summaries, so autoscaling, schedules and sleeping
count as they are now), the reservations and the metrics. Quotas count
an autoscaled service at its maximum because they guard what a save may
grow to; the estimate counts what runs because it answers "what does
this cost now". Prices can come from one server's monthly price split
half and half between its CPU and memory, which makes a full node cost
exactly its price and spares admins from inventing unit prices. Volumes
are priced at their measured size (volume usage, hourly); the assumed
size per volume is only for one not measured yet. Savings reuse
the right-sizing computation, priced the same way.

DORA metrics are computed from the event log rather than from a store of
their own: deploys, failures, rollbacks (the audit of `POST …/rollback`)
and alerts are there already, with the project, and the log is the one
history every replica can read. Only lead time needs something the log
does not have, the commit's time. The build prints it, the reconciler
keeps it per build (`flotila/dora/<app>`, the last 30) when it deploys
the build, and the app job's meta names the build and image a job
version runs; when the notify loop sees that version's deployment
succeed, it writes the lead time into the `deploy_succeeded` event. Only
a build's first successful deployment counts (the record remembers its
deployment ID), so rolling back to an old build or redeploying it for an
env change does not report a lead time of weeks. Time to restore pairs
the firing and resolved notifications of the alerts that mean users are
affected, which makes it as good as the alert rules are; a separate
incident record would be more exact but would need people to keep it.
Budgets compare a monthly amount with the estimate's monthly forecast
(the cost of what runs now, as a month) rather than with spending so far:
flotila keeps no ledger, and a forecast warns the moment a change makes
the month too expensive instead of near its end. A budget is a field of
the project (kept when omitted, like the other admin-only project
fields), and its thresholds become observations of the alert kind
`budget`, one per scope and threshold, so the existing pending/firing
state, rules, channels, silences and history apply and an alert resolves
by itself when the forecast drops. The thresholds live in the budget, not
in an alert rule, because they are percentages of that project's amount.
Forecasts cost a job summary per app and a metrics query, so the alert
loop computes them at most every 5 minutes per replica.
Monthly cost reports are the one place costs are kept, because a past
month cannot be priced from what runs now and Prometheus keeps 15 days
by default. Rather than a ledger of changes, a loop under a lease samples each
project's estimate once an hour and adds it to running sums in one
variable per project and month (`flotila/cost-reports/<p>/<YYYY-MM>`,
short JSON keys so a few hundred apps fit in 64 KiB); a report is the
average of the samples applied to the share of the month they cover.
Sums instead of hourly points keep the variable small and make a missed
hour (no replica up) shrink the sample count rather than bias the
average; each sample is priced at the prices of its hour, so a price
change mid-month is weighted by time. Generating the running month on
request merges a fresh sample in memory and never stores it, so asking
often cannot skew the average. The month is finalized on the 1st by the
same loop, which is also when the report goes to the digest's channels
(email gets a multipart/mixed with the CSV attached); records outlive
their project and age out after 24 months.
The service map is derived on request, never stored: routes, links and
references come from the app and database records (references through
the same resolver that deploys use, so the map shows what a deploy would
wire), and traced calls from one LogsQL aggregation over the window's
client spans. Peers are matched in a fixed order from the most to the
least certain attribute (an app's OpenTelemetry service name, a domain,
an ID in a Consul address, a single linked database of the span's
db.system) and fall back to an external host, so the map never invents
an edge between two flotila nodes on a guess. The layout is computed in
the browser (columns by call depth), which keeps the API a plain graph
that other tools can draw.

### Upgrades and data versions

The stored data has a schema version (`flotila/schema`); each build knows
the version it reads and writes, and the ordered, idempotent migrations up
to it. On start a replica migrates when the data is older: one replica takes
a lease on the schema record (check-and-set), copies every `flotila/*`
variable to `flotila/backup/<time>-v<from>/` (the last 5 are kept), runs the
migrations, recording each step, and releases the lease. Other replicas wait
(the control-plane job has a 15 minute healthy deadline); a migration cut
short is taken over when the lease runs out.

A replica writes only when the data is at its own version and nobody is
migrating. Otherwise it serves reads and answers writes with 503 +
`Retry-After`, and its background loops (rollouts, watches, notifications,
build deploys) pause. So during a rolling update the old replicas stop
changing data as soon as the new one migrated it, and an older build
started by mistake (or by `auto_revert`) cannot write records it does not
understand. Going back to an older build: run it, then restore the backup
of its version (`POST /api/system/restore`); records created after the
backup stay. Replicas from before schema versions (before 2026-12-10) know
none of this: they keep writing during the update, which is safe for
migrations 1–2 (they only add fields old code ignores and compatibility code
still reads old records).

Platform jobs rendered from records (database and app backups, restore
drills, WAL streams; `server/rerender.go`) are re-rendered once per
control-plane version rather than by a schema migration: a migration
changes stored data, while these jobs only need the release's renderer,
and a new release with the same schema still has to reach them. Each job
is registered with `flotila.spec`, a hash of its rendered spec (the key
itself left out), so the loop compares hashes instead of diffing Nomad's
canonicalized job (defaults filled in, which never matches the render)
and an unchanged job gets no new version. The loop only re-registers jobs
that exist, through the same sync functions a save uses (variables
included), and skips a periodic job with a run in progress so a long
backup is never mixed up with a new spec in flight; it retries those (and
failures) every 30 minutes and records the version done in
`flotila/rerender`. Pinning a snapshot does the same for that one backup
job without the skip (only the periodic parent changes), because the pin
is only safe once the forget keeps it. Cron jobs and the database and app
jobs are left out: they are the user's workload and change at their next
save or deploy.

### Production Nomad settings
- `server { failover_heartbeat_ttl = "30s" }`: default 5m delays rescheduling
  of everything on a dead *leader* node by 5 minutes.
- 3 (or 5) servers; with quorum lost, apps and routing keep running, admin
  reads work (stale), writes return 503.
- Verified by `test/ha` (see its README for numbers).

### Databases (one-click templates)
- `PUT /api/addons/{name}` with `kind` postgres | mysql | mariadb | mongodb | libsql | redis | valkey |
  clickhouse | s3 | meilisearch | nats | rabbitmq | qdrant | redpanda
  (mariadb: like mysql with its own image, `MARIADB_*` env and the
  `mariadb-dump` / `mariadb` clients; a separate kind because dumps do not
  move freely between the two; mongodb: `app` is a root user in `admin`,
  `?authSource=admin` in the URL, standalone without a replica set; libsql:
  sqld with JWT auth, an Ed25519 key pair minted on create whose public key
  goes to sqld and whose full-access token is the "password", the private
  key discarded; links get `LIBSQL_URL` (http, no secret) and
  `LIBSQL_AUTH_TOKEN`; its dump and restore are shell scripts over the Hrana
  HTTP API in a curl image, `internal/render/libsql_*.sh`, because sqld's
  `/dump` truncates silently at quoted table names). Record in
  `flotila/dbs/<name>`; a generated password in `nomad/jobs/<name>`, readable
  only by the database job (workload identity).
- **Services on the same model**: `clickhouse` (HTTP interface; the
  database inside is the name with `_` for `-`, because the image's
  entrypoint does not quote it), `s3` (Garage, one node), `meilisearch`,
  `nats` (JetStream). They reuse the record, volume, secret variable, link
  template and quotas instead of a second resource type, so links, env
  references (`${{db.URL}}`), IaC and Terraform need nothing new. Kinds
  without a sensible dump (meilisearch, nats) set `NoBackup` (backup is
  refused, so restore, clone and drills are too). ClickHouse and s3 back
  up into a directory under `/alloc/data` instead of one dump file
  (`render.dumpDir`), so restic deduplicates per table or object and a
  restore fetches it with `restic restore <snap>:/alloc/data/<kind>`.
  ClickHouse: `render/clickhouse_dump.sh` over HTTP in the curl image,
  `SHOW CREATE` plus `SELECT … FORMAT Native` per table, views after
  tables; not `BACKUP … TO`, which writes on the server's own disk or needs
  an S3 target and server config. s3: `rclone sync` of the bucket to files
  (keys derived from the password like the link does). The ClickHouse
  drill drops `CLICKHOUSE_DB` from the throwaway server: with it the
  entrypoint runs a temporary server on 127.0.0.1, where the drill would
  load the backup; the restore script creates the database instead. The
  s3 drill runs the setup task next to its throwaway Garage, reading the
  drill's own copy of the secrets. For s3 the generated secret is 88 hex digits:
  the first 24 make the access key ID (`GK…`, Garage's format) and the rest
  the 64-digit secret key. A link variable carries one value, so the key ID
  is derived rather than stored. Garage's RPC secret and admin token sit
  next to it in the job's variable. A poststart task
  (`render/garage_setup.sh`, curl against Garage's admin API in its network
  namespace) assigns the layout once, imports the key and creates the
  bucket on every start. Links set companion variables next to the URL
  where the URL carries no secret (`app.DBLink.Companions`: libsql's token,
  Meilisearch's master key, the S3 keys, bucket and region).
- **RabbitMQ** (`rabbitmq`, the `-management` images only: insights,
  backups and the management URL all go through the management plugin).
  The job publishes a second port, `management`, and registers it as its
  own Consul service `<id>--management`, because a Consul service has one
  port: the link template ranges over it for `RABBITMQ_MANAGEMENT_URL`
  (a companion whose part is a whole service, not an expression), and the
  backup and restore jobs read their `DBHOST`/`DBPORT` from it. The docker
  hostname is fixed (`rabbitmq`): RabbitMQ keeps its data under the node
  name `rabbit@<hostname>`, and a random container hostname would start
  an empty broker on every restart. The memory alarm is set against
  `memory_mb` through a conf.d file
  (`total_memory_available_override_value`), since the broker would
  otherwise read the node's memory. Backups are the **vhost's definitions**
  (`/api/definitions/<vhost>`, curl image), not the whole broker's: the
  full export carries the `app` user's password hash and the source's
  vhost name, so a clone would overwrite the target's password and land
  in the wrong vhost; the vhost export imports into any service's vhost.
  Messages are not backed up (a queue's contents are in flight, and an
  export of them would need a consumer). Insights run `wget` (busybox,
  curl as a fallback) against `127.0.0.1:15672` through exec with the
  task's own `RABBITMQ_DEFAULT_*` env, like the other kinds' insights.
- **Qdrant** (`qdrant`): REST on the `db` port, gRPC as a second port
  `grpc` and Consul service `<id>--grpc` (the RabbitMQ pattern); the
  generated password is the API key (`QDRANT__SERVICE__API_KEY`, the link
  companion `QDRANT_API_KEY`). Backups are **collection snapshots**, not a
  full storage snapshot: Qdrant restores a full snapshot only at startup
  (`--storage-snapshot`, the service stopped and its storage replaced),
  while a collection snapshot uploads into a running service
  (`/collections/<name>/snapshots/upload?priority=snapshot`), into another
  service for a clone, and into a drill's throwaway Qdrant over the same
  API. `render/qdrant_backup.sh` (curl image) snapshots each collection,
  downloads it and deletes it on the server so snapshots do not pile up in
  the container, and saves `/aliases`; the files are named by position
  with the names in a list, so collection names never become paths.
  Insights cannot exec (the image has no curl or wget), so the control
  plane reads the REST API at the allocation's address, like the s3
  browser and `flotila proxy`; sizes come from `/telemetry` segments and
  are optional because that shape varies between versions.
- **Redpanda** (`redpanda`): Kafka clients do not stay on the address
  they bootstrap from; they reconnect to what the broker advertises. So
  the Kafka API listens three times, all with SASL/SCRAM: `internal` on
  the `db` port advertises `${NOMAD_HOST_IP_db}:${NOMAD_HOST_PORT_db}`
  (exactly what Consul publishes, so a link's `KAFKA_BROKERS` and the
  advertised address agree), `proxy` on its own published port advertises
  `127.0.0.1:9092`, the local end of `flotila proxy` (hence the fixed
  local port: a tunnel cannot rewrite Kafka's metadata), and `local` on
  `127.0.0.1:9094` serves `rpk` through exec, whatever the node's address
  is. Security is set in `.bootstrap.yaml` (applied when the cluster is
  first created): `enable_sasl`, `admin_api_require_auth`, `superusers:
  [app]`; the user comes from `RP_BOOTSTRAP_USER`, rendered from the
  database's variable into the task env (the password is never in the
  job spec). Our own `redpanda.yaml` (copied over the image's, which
  starts the HTTP Proxy and Schema Registry without authentication and
  binds the Admin API to 0.0.0.0) puts the Admin API and RPC on loopback.
  `developer_mode` stays on to skip the start-up hardware checks
  (2 GB per core, XFS) a shared node fails. rpk turns `developer_mode`
  into `--mode dev-container`, which bundles `--unsafe-bypass-fsync`:
  the start command passes `--unsafe-bypass-fsync=false` (rpk keeps a
  flag given on the command line), and the mode's cluster properties in
  `redpanda.yaml` are ignored because `.bootstrap.yaml` exists (which
  also sets `write_caching_default: "false"`). The data volume is created owned by
  uid 101 (`app.VolumeUID`): the image does not start as root. No backups
  at first (`NoBackup`).
- Data on a Nomad **dynamic host volume** `<name>-data` (plugin `mkdir`),
  created once by the control plane; Nomad picks the node. Single writer: no
  canary, the old alloc stops before the new one starts.
- Registered in Consul (tag `flotila-db`, TCP check); the edge ignores it.
- **Linking**: app `"addons": [{"addon": "maindb", "env": "DATABASE_URL"}]`.
  The passwords go to `nomad/jobs/<app>/web`, which only the app's task group
  can read; a template builds the URL from the database's current Consul
  address, so instances restart (30 s splay) if the database moves.
- Backups: `flotila-backup-<db>` dumps over the network (pg_dump / mysqldump / mariadb-dump / mongodump /
  `redis-cli --rdb`) with the matching image, restic to S3.
- Delete keeps the volume unless `?purge_data=true`; a linked database cannot
  be deleted.
- **Restore**: `flotila-restore-<db>` (system namespace, one job version per
  restore): a prestart task `restic dump`s the file from the snapshot, then
  the database's own image loads it over the network: `pg_restore --clean
  --if-exists --single-transaction` (a failed restore changes nothing) or
  `mysql < dump.sql` (drops and re-creates each table) or `mongorestore --drop`
  (replaces each collection, mapped into the target database). Apps keep running.
  Any snapshot of the same kind can be restored, so prod → staging clones
  are the same operation. One restore per database at a time; never retried.
  Listing snapshots runs a one-shot `restic snapshots --json` job.
  Redis: the restore job loads the RDB into a throwaway redis and the live
  database replicates from it once (`REPLICAOF`, then back to master). A full
  sync swaps the dataset only after the whole RDB arrived, so nothing is
  stopped and a failed restore leaves the data untouched.
- **Extensions** (postgres `extensions`: one of `vector`, `postgis`,
  `timescaledb`): the image becomes the extension's upstream image,
  `pgvector/pgvector:pg<major>`, `postgis/postgis:<major>-3.6` or
  `timescale/timescaledb:latest-pg<major>` (the major comes from `version`
  and must be one the image is published for). No upstream image carries
  two of them and the combined ones (timescaledb-ha) use another user and
  data directory, so one extension per database; combinations are refused
  rather than built. TimescaleDB is preloaded (`shared_preload_libraries`,
  telemetry off), and its restores and upgrade copies wrap `pg_restore` in
  `timescaledb_pre_restore()` / `timescaledb_post_restore()`; upgrade row
  counts skip the `_timescaledb*` internal schemas. The image is Debian, and
  a poststart task (same image, `psql` to localhost in Postgres's network
  namespace, `network_mode = container:…`) runs
  `CREATE EXTENSION IF NOT EXISTS` on every start, idempotent and without an
  init script that would only run on an empty volume. Switching from the
  Alpine image changes libc and with it text collation, so the same task
  compares `datcollversion` with the actual version (Postgres 15+) and, when
  they differ, runs `REINDEX DATABASE` once and records the new version
  (written to `pg_database` directly: `REFRESH COLLATION VERSION` refuses
  musl's empty version). Extensions cannot be removed: tables may use them.
- **Postgres replicas** (`replicas` 1-2, `render/ha.go`): every member is
  a task group with its own volume (another node when there is one) and the
  same start script (`render/pg_ha_start.sh`); the member named by
  `PRIMARY` in the database's variable runs as the primary, every other one
  copies it with `pg_basebackup` and streams with a slot. The role is in the
  variable, not in the job: a promote writes it, the members' templates
  re-render and their change script (`render/pg_ha_role.sh`) promotes the
  named member (after the old primary's stream ends and the replay caught
  up) or makes the old primary restart and copy the data again. No job
  update, so no deployment that could auto-revert in the middle and no
  restart of a healthy replica. Routing follows Consul checks, not tags:
  every member registers `<id>` with a script check that passes on the
  primary named in its `role.env` (so a returning old primary does not
  attract connections) and `<id>--ro` that passes on a streaming replica;
  both checks are `on_update = ignore`, so a replica is not an unhealthy
  deployment. Links, backups and the WAL stream follow those services.
  A replica records `<primary> <resync token>` (a marker file in
  the data directory); any mismatch copies the data again, which keeps
  the rules few (promote, resync, a returning old primary) at the price of
  a full copy where `pg_rewind` could have been faster. Automatic
  failover (`failover`, `server/dbfailover.go`) is opt-in and borrows
  both halves of Patroni's design from Nomad instead of adding a DCS: the
  quorum is the Nomad servers' (a node is down only when the Raft majority
  says so), and the fence is the client's `disconnect.stop_on_client_after`
  (40 s), shorter than the heartbeat grace plus the shortest failover wait (70 s), so a partitioned
  primary has stopped before another member is promoted. The fence also
  fires on every node at once when the servers lose their quorum; the tasks
  exit with 0, no node goes down, and Nomad considers the job done, so the
  failover loop evaluates it again once it can. The control plane
  only reads the node status and writes `PRIMARY`, the same as a manual
  promote, under a lease. The candidate is the replica with the highest
  received LSN. A drained node counts as gone at once (its primary cannot
  move and stops), but then the old primary has all the data and returns, so
  only a replica that followed it in the last health measurement is promoted.
  A Nomad agent that dies while Docker keeps Postgres running
  is not fenced; its Consul check (a TTL kept by Nomad) fails and links
  move, which covers new connections only. Members on a single node are allowed (with a warning), so
  the integration test and small clusters work.
- **One address for a database with replicas** (`app/stableaddr.go`,
  `server/stableaddr.go`, #972). A link's URL used to be the primary's node
  and dynamic port, so a new primary restarted every app, twice: once when
  the old one was gone and the template rendered nothing, once with the new
  address. Now it is the Consul DNS name of the same service and a port all
  members share (`Database.MemberPort`; each on its own node), a constant in
  the template. Considered and left out: a TCP proxy per node (it could hold
  connections during a failover, but is a process in every query's path and
  bypasses the isolation rules), DNAT by the node agent (cannot hold
  connections either, root code), several hosts in the URL (few drivers),
  a virtual IP (needs the cloud's API). Two objections to DNS were
  measured: connections to a dead node hang for 15 minutes (the containers
  get `tcp_retries2` 6 and short keepalives: 27 s, less than a failover
  takes), and clients get errors while there is no primary (PgBouncer in
  front holds a part of the queries). DNS for containers is systemd-resolved with a
  second listener on the Docker bridge, not Consul itself: it needs port 53
  and would have to forward every other name. A node says it can with meta
  `flotila_dns`; apps with such a link are constrained to it, and a database
  gets its port only when all nodes have it. An existing one gets it with a
  change that restarts it anyway, which also redeploys its apps. Because
  apps are no longer restarted by a failover, open connections to an old
  primary that nothing fenced (its Nomad agent died, Docker runs on) would
  survive: the failover dials it and restarts the apps if it answers.
  Databases with one server (and redis, valkey: `app.StableKinds`) use the
  same address, because every change of their settings gave them a new port
  and restarted the apps too. MongoDB's drivers know the members, and the
  kinds with several ports keep the changing address. Two saves at once can
  pick the same port, so `takeMemberPort` looks again after storing it; the
  last `replicatedPorts` blocks are kept for databases with replicas.
- **MySQL and MariaDB replicas** (`render/my_ha_*.sh`) reuse the whole
  model (members, `PRIMARY`, the two Consul services, the marker file,
  promote and resync) and change only what the engine needs. The copy is
  a logical dump of the primary's databases loaded into a freshly
  initialized server, not a physical copy: MySQL's clone plugin has no
  MariaDB counterpart that works over the network, and `mariadb-backup`
  needs the primary's files. One path for both engines, at the price of a
  slower copy of large databases. The image's entrypoint does the setup
  (users, the app's database) on every member, so the dump skips the
  `mysql` schema. Replication uses GTID auto-positioning, which lets a
  replica follow a moved primary without a copy, but a replica of an old
  primary still copies after a promote (as with Postgres): whether its
  GTIDs are a subset of the new primary's is not checked. The server is
  not PID 1: the start script runs the entrypoint in the background,
  forwards Nomad's stop signal and calls the role script once the server
  answers over TCP (the entrypoint's setup server does not listen there),
  because the replica must be configured with SQL after it starts. The
  users the image does not make are copied one by one (`SHOW CREATE USER`,
  `SHOW GRANTS`) just before the dump: without them a promoted copy
  refuses apps with a user of their own, and an `ALTER USER` from the
  primary stops the replication. Automatic failover is the loop of
  Postgres; the candidate is the replica with the most received
  transactions, counted from its GTID sets (`gtidCount`): replicas of one
  primary hold prefixes of one history, so comparing counts is enough.
- **MongoDB replica sets** (`render/mongo_ha_*.sh`, `server/mongoha.go`)
  keep the members, the services and the primary's name in the variable,
  but the engine decides who is the primary: its election is majority-based
  and keeps acknowledged writes, which an outside promote cannot promise.
  So there are always three members, no `failover`, and flotila follows: a
  loop under a lease asks each member for its `hello` (a raw message over
  `/dev/tcp`, since mongosh costs a second of CPU) and records a new
  primary. The same loop puts the set together, one member per
  reconfiguration as MongoDB requires; it starts a set only when all three
  say there is none, so a member with a new disk joins instead of starting
  a set of its own. The members' addresses are in the set's configuration
  and drivers use them, hence fixed host ports and not Nomad's dynamic ones,
  which change with every allocation. The members' shared key is the
  password's hash: a second secret would need a place and a rotation.
- **Postgres connection pooler** (`pooler`, `render/pooler.go`): PgBouncer
  as the task group `pool` of the database's job, not a sidecar of a
  member: it has no volume, so it can run on any node and survives the
  loss of the primary's. Its upstream is the first passing instance of the
  `<id>` service (the primary), rendered into its configuration by a
  template whose change sends SIGHUP, so a promote moves new server
  connections without restarting the pooler or its clients. It logs in
  upstream with the database's own password (plaintext in its userlist, a
  secret file) rather than `auth_query`, which would need a function in
  every database. A pooled link is a separate service (`<id>--pool`), not
  a change of every link, because migrations and tools need sessions.
- **Without replicas**: losing the node with the volume means the database
  is down until the node returns or you restore.
- **flotila.yaml is written by `yamlx.FromJSON`**, not by a JSON to YAML
  conversion through a YAML 1.1 library: that one refused a DEL in a
  string (an import failed with "control characters are not allowed") and
  folded a NEL into a space. `FromJSON` builds yaml.v3 nodes itself, so
  numbers keep their text, YAML 1.1 booleans (`on`, `y`) and `<<` are
  quoted, and a multi-line string becomes a literal block only when the
  block reads back as the same string (yaml.v3 loses a leading line
  break). The importers, export and saved templates all write through it;
  its fuzz target checks that every string survives the round trip.
- **Parsers are fuzzed** (Go's native fuzzing, `func FuzzX` next to the
  code): each target caps its input (64 KiB) and checks invariants beyond
  "no panic" where they are cheap (round trips, safe tar names, a limited
  user's log filter keeping to their projects). The seeds run as unit
  tests in CI; fuzzing itself is run by hand (CONTRIBUTING.md), and a
  crasher becomes a seed in `testdata/fuzz/FuzzX/`.

## Milestones
- **v0 (MVP)**: apps from image, domains + auto TLS, env, HA edge, cluster
  snapshots, app DB backups, minimal UI, logs via Nomad API.
- **v1**: build from git (BuildKit/Railpack batch job → registry with S3 backend),
  webhooks, one-click DB templates (done), database restore (done), users and roles (done).
- **v2**: preview deploys, metrics, Postgres replicas with manual failover (done), multi-cluster.
