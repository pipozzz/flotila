# Hardening

What to change before a cluster runs production: the root token, who can
reach the admin UI, and what the private network has to be trusted with.
Every setting here has a way back that does not need the UI.
The [security model](/reference/security-model) says what these protect against.

## Checklist

1. Create your own admin user (Users page), sign in with it and turn on
   two-factor sign-in (a passkey or an authenticator app).
2. Restrict the root token to [break-glass use](#break-glass-only).
3. [Limit the admin UI](#admin-ui-access) to your addresses, or to the
   private network.
4. Set a [two-factor policy](/guide/sign-in#two-factor-policy), a
   [password policy](/guide/sign-in#passwords) and a
   [session policy](/guide/sign-in#session-policy); give automation
   [scoped](/guide/sign-in#token-scopes), [expiring](/guide/sign-in#token-expiry),
   [IP-limited](/guide/sign-in#token-ip-allowlists) tokens or
   [keyless CI deploys](/guide/ci), never the root token.
5. Add a notification channel: `root_token_used`, `auth_failures`,
   [suspicious activity](/guide/events#suspicious-activity) and failed
   backups go to it by default.
6. Run the cluster on a [private network you trust](#what-travels-in-plain-text),
   and keep a [backup repository](/guide/disaster-recovery) at another
   provider.
7. Allow [outbound requests](#outbound-requests) to private networks only
   for the kinds that need them (uptime checks of internal services).
8. Turn on [network isolation](/guide/network-isolation) between projects
   (audit first, then enforce), and give projects that must not share a
   kernel their own [node pools](/guide/placement).
9. Keep [bind mounts of host paths](#bind-mounts) off: re-run bootstrap.sh
   on nodes set up before it turned them off.
10. [Harden the apps' containers](#app-containers): a read-only root
    filesystem, dropped capabilities and no-new-privileges.
11. Send the `job_drift` alert to a channel someone reads: it reports
    [jobs changed outside flotila](#jobs-changed-outside-flotila).
12. With two or more admins, turn on the [two-person rule](#two-person-rule)
    for dangerous admin actions.
13. Know where the [lockdown](#lockdown) switch is before you need it.
14. Leave [public share links](#share-links) off unless your team needs to
    send log snapshots outside the cluster's users.

## The root token

`FLOTILA_TOKEN` (the install token, `/etc/flotila/flotila-token` on the
first node) is an admin that no user owns. It skips two-factor sign-in,
token scopes and rate limits, and never expires, so that it always gets you
in. That also makes it the most valuable thing to steal.

### No token, no start

The control plane refuses to start without `FLOTILA_TOKEN`: a server
without one used to treat every request as an admin until the first user
existed. `bootstrap.sh` and `install.sh` always set it. Only for local
development, `FLOTILA_DEV=true` starts without one (and then, until the
first user exists, anyone is an admin; the Hardening card on the Users
page says so in red).
A token with whitespace in it is refused (a newline from a file); one
shorter than 32 characters is logged as a warning.

### Break-glass only

Users page → **Hardening** → Root token → **Break-glass only** (or `PUT
/api/hardening {"root_token":"break_glass"}`). While at least one enabled
admin user exists:

- a request with the root token must give a reason in the header
  `X-Flotila-Break-Glass` (3-200 characters), else it gets
  `401 {"code":"break_glass_required"}`. The sign-in form asks for the
  reason; the CLI sends `FLOTILA_BREAK_GLASS`:
  ```sh
  FLOTILA_BREAK_GLASS="SSO is down, ticket 4711" flotila apps
  ```
  A browser terminal sends it as the websocket subprotocol
  `breakglass.<base64url>`.
- each use is a `root_token_used` event and notification (on by default
  for every channel) with the address, the first request and the reason:
  at most one a minute per address and reason on each replica, since a
  browser session makes many requests;
- every change made with it is in the audit log as usual, with
  `break glass: <reason>` next to `via root`.

Without an enabled admin user (all deleted or disabled) the root token
works fully again, so the cluster can always be recovered. The setting
needs an admin user to be saved for the same reason.

### Rotating it

On the first node:

```sh
curl -fsSL https://flotila.dev/bootstrap.sh | sudo sh -s -- --rotate-token
```

It generates a new token, writes it into flotila's job variable
(`nomad/jobs/flotila`, item `FLOTILA_TOKEN`, other items kept) and then
into `/etc/flotila/flotila-token`, and waits until the control plane
accepts it: the job's template restarts the replicas with the new value,
and the old token stops working with them. Update whatever used the old
one (a `flotila login` with it, a CI secret). Rotate after anyone who knew
it leaves, and after it was used in an emergency.

On a cluster installed without bootstrap.sh, do the same by hand:

```sh
nomad var get -out json nomad/jobs/flotila |
  NEW=$(head -c 32 /dev/urandom | base64 | tr -d '\n=+/') jq '.Items.FLOTILA_TOKEN = env.NEW' |
  nomad var put -in json nomad/jobs/flotila -
```

(Without `-force` the write is check-and-set on the variable's
`ModifyIndex`: a change in between fails instead of being lost.)

## Two-person rule

Dangerous admin actions can wait for a second admin: Users page →
**Two-person rule** (or `PUT /api/admin-approval {"enabled":true,
"actions":[…]}`). A covered request does not run: it is stored and
answered `202 {"admin_approval":{…},"status":"pending admin approval"}`;
another admin approves it (the Users page, the inbox, or `POST
/api/admin-approvals/{id}/approve`) and it runs then, through the API's own
routes, **as that admin**: their role and token scopes are checked again,
and the handler's own checks (a lockout of the admin allowlist, a name
in use) answer as if they had sent it. The approve call returns the
request's answer (a rotated backup key's new password, for one, goes to
the approver). Who asked never approves; they may withdraw it, and
another admin may reject it. A request expires after 24 hours.

What it may cover (`actions`):

| Action | Requests |
| --- | --- |
| `admins` (always, while it is on) | creating an admin, raising a user to admin, changing an admin's role, password, single sign-on links or disabling them, deleting an admin, an API token for another admin, resetting another admin's two-factor code or passkeys, inviting an admin, changing or turning off the rule itself |
| `users` | deleting a user account |
| `projects` | deleting a project or an environment |
| `purge` | deleting an app or a database past the trash (`?purge=true`, a project without a trash, or `purge_data`), purging an entry from the trash |
| `security_policies` | the [two-factor](/guide/sign-in#two-factor-policy), [session](/guide/sign-in#session-policy) and [password](/guide/sign-in#passwords) policies |
| `hardening` | this page's settings (root token mode, admin allowlist, outbound requests) |
| `backups` | changing the [backup repository](/guide/database-backups#the-backup-repository) and rotating its keys |

The admin accounts are always covered, so one admin cannot get around
the rule by making a second admin account, taking over another admin's
(a password, an SSO link, a token) or turning the rule off. A purge is
held only when the requester may purge (the project's admin); others get
the usual refusal.

**Not locking yourself out.** Turning it on needs two enabled admins
(422 otherwise). If fewer than two remain later (one deleted or disabled
with an approval), the rule is suspended rather than leaving the last
admin unable to act: requests run at once with `two-person rule
suspended` in the audit log, and the card says so. The **root token** is
break glass: it is never held, and each covered request it makes is an
`admin_approval_bypassed` event and notification (with the
[break-glass reason](#break-glass-only) when the token is restricted),
besides the audit log entry. A single admin who needs the rule off
without a second admin uses the root token:

```sh
FLOTILA_BREAK_GLASS="second admin away, ticket 4711" \
  curl -X PUT -H "Authorization: Bearer $FLOTILA_TOKEN" \
  -H "X-Flotila-Break-Glass: $FLOTILA_BREAK_GLASS" \
  -d '{"enabled":false}' https://flotila.example.com/api/admin-approval
```

The stored request's body is [sealed](/guide/env#sealed-values) to the
cluster's key in `flotila/admin-approvals/<id>` (never in plain text, it
may carry a password) and dropped once decided; the API never returns it.
Decided requests are listed for 30 days. `admin_approval_requested` and
`admin_approval_bypassed` go to every channel by default,
`admin_approval_decided` back to who asked (also in their inbox); admins
who may approve see waiting ones in the [inbox](/guide/ui#inbox).
Covered requests from a browser also need a recent
[confirmation](/guide/sign-in#step-up-re-authentication), and so does
approving one. It complements [deploy approvals](/guide/approvals), which
hold changes of protected environments.

## Lockdown

When you suspect a compromise (a leaked token, a stranger in the audit
log), one switch stops changes while you investigate: Users page →
**Hardening** → **Lockdown**, `flotila lockdown on -reason "…"`, or
`POST /api/hardening/lockdown {"reason":"…"}`. It needs an admin of the
whole cluster (not a token capped below admin or limited to projects) and
a recent [confirmation](/guide/sign-in#step-up-re-authentication) from a
browser; it never waits for the [two-person rule](#two-person-rule).

While it is on:

| What | During the lockdown |
| --- | --- |
| Reads | keep working for everyone signed in |
| Changes by non-admins (deployers, project admins, viewers) | refused: `423 {"code":"lockdown"}`; their own account stays theirs: a new password, second factor, passkeys, ending sessions, deleting their own tokens |
| API tokens and CI tokens of non-admins | refused: `401 {"code":"lockdown"}`, unless `allow_tokens` lists them (`<user>/<token id>`, `ci:<project>/<rule>`); a listed one works as before, except for sessions below |
| Terminals, file copies, proxy tunnels, temporary database credentials | admins only, and they say why (`X-Flotila-Reason`, the CLI's `-reason`, the root token's [break-glass reason](#break-glass-only)); `428 reason_required` without one. The reason is in the audit log and the session's recording |
| Deploy hooks and registry webhooks | answered `423` with the lockdown in the message |
| Scheduled deploys | wait and are tried again every minute (as during a [freeze](/guide/freezes)) |
| Release pipelines | moves held with `hold: lockdown` |
| GitOps | applies paused (status `paused`, a run in the history); plans and drift reports go on |
| Image watches, rollouts | no new rollouts; a rollout's next batch waits |
| Builds | pushes, preview builds and base image rebuilds start no build (the webhook answers `202 ignored`), so no repository code runs with the app's build secrets; a build that finished before the lockdown deploys once it is lifted; admins can still start one with Build now |
| Backups, alerts, uptime checks, failover and other safety loops | keep running |

The `scope` is `cluster` (the default) or one project's name: then only
requests about that project (its apps, databases and
`/api/projects/<project>/…`) and its background work are covered.

Two options when turning it on, for a credential you think leaked:

- **revoke_sessions**: ends every browser session but yours (everyone
  signs in again);
- **revoke_tokens**: deletes the API tokens that do not act as a cluster
  admin (non-admins' tokens and admins' tokens capped or limited to
  projects), except those on `allow_tokens` and the one you call with.

Turning it on is a `lockdown_enabled` event sent to **every** notification
channel as critical, whatever they subscribe to; lifting it
(`DELETE /api/hardening/lockdown`, `flotila lockdown off`) is
`lockdown_lifted`. Every user sees a red banner in the UI while it is on,
the `lockdown` [health check](/guide/cluster#health-checks) fails, and
`flotila lockdown status` prints it. The record is `flotila/lockdown`;
each replica reads it at most 5 seconds old.

```sh
flotila lockdown on -reason "INC-42: token leaked in a CI log" -revoke-tokens -allow ci:shop/deploy
flotila lockdown status
flotila lockdown off
```

## Admin UI access

The admin UI and API are served at flotila's domain (`--domain`) through
the edge, like any app. To keep the sign-in page off the open internet:

- **Only these addresses**: an office, a VPN's exit, a bastion host;
  up to 20 IPv4/IPv6 addresses or CIDR ranges.
- **Private networks only**: RFC 1918, IPv6 unique local and loopback
  addresses (Tailscale and other VPNs in the CGNAT range `100.64.0.0/10`
  are not: list that range under **Only these addresses** instead). Reach
  the UI through a VPN into the cluster's network (WireGuard) or an SSH
  tunnel to an edge node:
  ```sh
  ssh -L 8443:127.0.0.1:443 root@edge-node
  # then https://admin.example.com:8443 with admin.example.com -> 127.0.0.1 in /etc/hosts
  ```

Set it on the Users page (**Hardening**), with `PUT /api/hardening
{"admin_allow":[…]}`, or with bootstrap.sh on the first node:

```sh
curl -fsSL https://flotila.dev/bootstrap.sh | sudo sh -s -- --admin-allow 203.0.113.7,198.51.100.0/24
curl -fsSL https://flotila.dev/bootstrap.sh | sudo sh -s -- --admin-allow private
```

The edge answers `403` to everyone else. These paths stay open from
anywhere, since they are called by other systems and each carries its own
secret: `/hooks/*` (deploy hooks, registry, GitHub/GitLab/Gitea webhooks,
inbound alerts), `/ping/*` (heartbeats), `/badge/*`, `/status/*` (status
pages), `/oncall/ical/*`, `/ack/*`, `/api/scim/*`, `/api/sentry/*` and `/healthz`. Some
things go through the restricted UI and need the same access: CI deploys
(`flotila deploy` from a runner, `POST /api/auth/ci-token`), the CLI, the
sign-in step of [edge sign-in](/guide/edge) and of private status pages
that sign in through flotila, invite links, single sign-on callbacks. For
CI, allow the runners' addresses or use a self-hosted runner inside.

The client address is what the edge sees: with a CDN or load balancer in
front, set the edge's trusted proxies first (Edge page,
`TRUSTED_PROXIES`), or every request comes from the CDN.

### Not locking yourself out

- Saving a list that leaves out your own address asks first (the API
  answers `409 {"code":"admin_lockout"}` unless `"confirm": true`).
- The way back, on the first node, needs no UI:
  ```sh
  curl -fsSL https://flotila.dev/bootstrap.sh | sudo sh -s -- --admin-allow off
  ```
  or directly: remove the item `ADMIN_ALLOW` from the edge's variable
  (`nomad var get -out json nomad/jobs/flotila-edge | jq 'del(.Items.ADMIN_ALLOW)' |
  nomad var put -in json nomad/jobs/flotila-edge -`). The edge
  re-renders its routes within seconds.
- The control plane itself stays reachable on the private network (an
  SSH tunnel to its address, `nomad job status flotila`), whatever the
  edge allows.

The setting is the edge variable's item `ADMIN_ALLOW`, read by the edge
job's template. An edge job from before this release does not know it: the
Hardening card then says it is not enforced; update the edge (Components
page, or run bootstrap.sh again).

### Not on the edge at all

Install without `--domain` and the control plane has no public route:
reach it only through an SSH tunnel to its private address
(bootstrap.sh prints the command). Status pages, hooks and badges then
need their own domain or are not reachable from outside either.

## What travels in plain text

The edge terminates TLS. Behind it, on the cluster's private network,
most traffic is not encrypted by flotila:

| Traffic | Protection |
|---|---|
| Edge → apps and → the control plane | plain HTTP to the node's private address (sessions and tokens of UI users included) |
| Apps → databases (link URLs) | the database's own protocol without TLS |
| Apps → apps, apps → services (S3, NATS, …) | plain, on the private address |
| Logs, traces, metrics (collectors, Prometheus scrapes) | plain HTTP |
| Builds → the build registry | HTTPS, or plain HTTP with `FLOTILA_REGISTRY_INSECURE` |
| Consul HTTP API | plain HTTP on `127.0.0.1:8500` of each node (never on the network); Consul ACLs on clusters bootstrapped since TLS |
| Nomad API and RPC, Consul RPC | mutual TLS with the cluster's CAs; gossip encrypted |
| Backups | encrypted by restic before they leave the node, sent over HTTPS |
| Secrets at rest | Nomad Variables (encrypted in Raft), readable only by the job they belong to |

So whoever can listen on, or send to, the private network can read
database passwords in connection strings, session cookies between the edge
and the control plane, and anything the apps exchange, and can talk to the
control plane directly, past the admin allowlist. Mitigate it:

- **Use a network only your nodes are on.** A cloud provider's private
  network (VPC, vSwitch, VLAN) that belongs to your account, or a
  WireGuard mesh between the nodes, which also encrypts every packet on
  it. Never a network shared with other customers or with machines you do
  not run. On one server, `--single-node` keeps everything on a dummy
  interface that nothing outside the host reaches.
- **Keep bootstrap.sh's host firewall on**: only SSH, the edge's ports and
  the private interface get in; containers cannot reach the cloud
  metadata service.
- **Put nothing else on the cluster's nodes or network** that could be
  compromised and listen (CI runners, other tenants' workloads).
- **Encrypt inside the app where it matters**: TLS to a database you run
  outside flotila (`sslmode=require` and friends), TLS between your own
  services if they handle data that must stay encrypted even inside the
  network.
- **Keep the Consul API on loopback**: do not change `client_addr`;
  anything that can reach it on a node can read the catalog.

## Outbound requests

flotila's control plane connects to addresses that users give: webhooks,
notification channels, uptime checks, Git servers, registries, secret
stores, SSO providers and more. So that none of them can be used to reach
what only the cluster should (server-side request forgery), every such
connection goes through one guard. It checks the address the connection is
actually made to, after the name is resolved, so a name that points
somewhere harmless when it is saved and at an internal address later (DNS
rebinding) is refused at connect time, and each redirect is checked the
same way (at most 5, never from https back to http).

**Always refused**, for every feature:

- loopback (`127.0.0.0/8`, `::1`, `localhost`), unspecified and multicast
  addresses;
- link-local addresses (`169.254.0.0/16`, `fe80::/10`), which include the
  cloud metadata service `169.254.169.254`, and the metadata addresses
  outside it (`fd00:ec2::254`, `100.100.100.200`, `168.63.129.16`);
- Nomad's and Consul's ports (4646-4648, 8300-8302, 8500-8503, 8600) on
  private addresses, and the control plane's own `NOMAD_ADDR` /
  `CONSUL_HTTP_ADDR` when they are addresses.

**Private networks** (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`,
`100.64.0.0/10`, `fc00::/7`) depend on who sets the address:

| Allowed | Feature |
| --- | --- |
| always | notification channels (incl. SMTP, Gotify, Matrix, ntfy), audit log sinks, template registries, SSO providers and SAML metadata, CI trust issuers, GitLab/Gitea connections, image registries (the build registry is private), backup and registry storage, a project's secret stores (Vault, 1Password Connect, Infisical usually run on the private network) |
| only when allowed below | `webhooks`: a project's outgoing webhooks and status page subscribers' webhooks · `checks`: uptime checks (http, http-steps, tcp, the resolver of dns checks) · `contacts`: users' own contact methods · `gitops`: GitOps url sources and git hosts reached over SSH ([deploy keys](/guide/builds#git-over-ssh)) · `log_drains`: log drains |

An admin allows a kind under **Users → Hardening → Outbound requests to
private networks**, or through the API:

```sh
curl -X PUT -H "Authorization: Bearer $TOKEN" https://admin.example.com/api/hardening \
  -d '{"outbound_private": ["checks"]}'
```

Upgrading keeps the kinds that already had private targets allowed: the
upgrade's schema migration allows each kind whose saved webhooks, checks,
contacts, GitOps URLs or log drains named a private address (or a name
resolving to one) and records it as a `hardening_changed` event; review
them in Hardening. A fresh cluster starts with none allowed.

Saving a URL that names a refused address answers 422 at once; a name
that resolves to one fails when flotila connects (the check result, the
webhook delivery or the notification error says `refused address …`).

What the guard does not cover:

- requests flotila sends with **fixed hosts** (Hetzner, DigitalOcean,
  Cloudflare, Route 53, GitHub, Slack-style services, Sigstore) and to
  **internal addresses it reads from Nomad and Consul** (central logs,
  metrics, allocations for deploy verification and insights);
- what runs **on the nodes** instead of the control plane: uptime checks
  from `edge` locations (curl on the edge nodes), log drains (sent by the
  log collector) and database imports (a job). Their addresses are checked
  when saved, so an IP literal is refused, but a name resolved on the node
  is not;
- `HTTP_PROXY`/`HTTPS_PROXY` are not used for guarded requests (a proxy
  would hide the address); give the control plane direct outbound access.

## Bind mounts

Nomad's Docker driver can let a task bind-mount any path of its node
(`/etc`, `/var/lib/docker`), which is root on the node for whoever may
register jobs. bootstrap.sh turns that off (`plugin "docker"` →
`volumes.enabled = false`); tasks still bind files of their own
directory (config files, templates). flotila's own jobs reach what they
need through Nomad host volumes instead, which the control plane's ACL
policy names one by one:

| Job | Host volume | Access |
|---|---|---|
| Volume backups, restores | `flotila-vol-<volume ID>`: an alias of the service volume (plugin `flotila-alias`) | read-only; read-write for a restore while the service is stopped |
| Volume usage | `flotila-volumes-<node ID>`: an alias of the node's volumes directory | read-only |
| Log collector, CrowdSec agents | `flotila-docker`: the Docker socket, hard-linked into `/run/flotila-docker` | read-only mount (the socket still controls Docker) |

The `flotila-alias` plugin (in Nomad's `host_volume_plugin_dir`) makes a
dynamic host volume whose directory is another volume's or the volumes
directory itself; it creates and deletes nothing, and refuses any other
path. The aliases live in `flotila-system`, so the services keep their own
volumes' single-writer claims. The control plane makes them when it renders
a backup and removes those of deleted volumes with the hourly volume usage
run.

Nodes set up by an older bootstrap.sh keep bind mounts until it runs
there again: the jobs fall back to binding the paths on those nodes (the
control plane reads the node's plugin, the jobs the node meta
`flotila_docker_volume`), and the **Bind mounts of host paths** health
check lists them. When bootstrap.sh runs again on such a node, Nomad
starts the log collector's and the CrowdSec agent's `*-docker-volume`
group there, and the control plane stops the bind group's allocation on
that node within five minutes, once the new one runs. The volume backups
on the node are rendered again with its aliases.

The old app backup kind `volume` (any host path, set by a global admin
only) cannot work without bind mounts: run bootstrap.sh with
`--host-binds` on the node with the path (kept for later runs;
`--no-host-binds` turns them off again), or move the app to kind
`volumes`. Saving a new one is refused while no node allows bind mounts,
and the health check fails while one exists without such a node.

## App containers

What an app can do once someone breaks into it depends on its container.
A service's `container` block takes three hardening fields
([details](/guide/concepts#hardening)):

- `read_only: true`: the image's files cannot be changed (no planted
  binaries); volumes, config files, tmpfs mounts and `/tmp` stay writable.
- `cap_drop: ["ALL"]` (or single capabilities such as `NET_RAW`): no raw
  sockets, no changing file owners, no switching users. Capabilities
  cannot be added in flotila at all.
- `no_new_privileges: true`: setuid binaries cannot raise privileges.
  **On by default** for services created from this release on; apps saved
  before keep what they had (nothing), so set it on them by hand.

The service card shows *hardened* when all three are on with every
capability dropped. Turn `read_only` on in a test environment first: an
image that writes into its own directories needs a volume or a `tmpfs`
there.

Each app's [security checklist](/guide/security-checklist) shows which of
these a service has, with the image's user, and turns
`no_new_privileges` on in one click.

## Browser security headers

The control plane sends these on every response, with nothing to set up:

| Header | Value |
| --- | --- |
| `Content-Security-Policy` | the policy below |
| `X-Frame-Options` | `DENY` (with `frame-ancestors 'none'`: the admin UI cannot be framed, so its buttons cannot be clickjacked) |
| `X-Content-Type-Options` | `nosniff` |
| `Referrer-Policy` | `strict-origin-when-cross-origin` (pages with secret links, such as incident acknowledgements and calendar feeds, send `no-referrer`) |
| `Cross-Origin-Opener-Policy` | `same-origin` |
| `Permissions-Policy` | camera, microphone, geolocation, payment and USB off |
| `Strict-Transport-Security` | `max-age=31536000`, only when the request came over https (directly or through the edge), never over plain HTTP |

The UI's policy allows scripts from the control plane only, no inline
scripts and no `eval`:

```
default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline';
img-src 'self' data: blob: https:; font-src 'self' data:; connect-src 'self';
worker-src 'self' blob:; object-src 'none'; base-uri 'self';
form-action 'self' https://github.com; frame-ancestors 'none'
```

- `style-src 'unsafe-inline'`: style attributes in the UI and the styles
  the terminal (xterm.js) adds for its colours. Styles cannot run code.
- `img-src https:`: status page logos and avatars by URL.
- `connect-src 'self'` includes the websockets of the terminal and live
  logs on the same address.
- `form-action https://github.com`: creating a
  [GitHub App](/guide/github) posts its manifest to GitHub.

Routes with a policy of their own keep it: public status pages (no scripts
at all), their widget (`/embed`, which may be framed by the page's
`embed_origins` and so has no `X-Frame-Options`), feeds, badges and the
storage browser's downloads. The small pages flotila shows on app domains
(edge sign-in, paused and waking apps) allow an inline stylesheet and
nothing else. The previous hand-written UI at `/legacy/` allows inline
scripts, which it needs.

A reverse proxy or CDN in front of the control plane should pass these
headers through unchanged.

## Share links

Deployers can turn a log search, a trace, a deploy diff or an error group
into a [share link](/guide/ui#share-links): a frozen snapshot behind
`/s/<token>`, made on the server with the apps' secret values masked. By
default a link opens only for someone signed in to flotila who is a member
(viewer or more) of the link's project; anyone else is sent to sign in,
and a user of other projects gets the same "not found" page as a revoked
link.

**Users → Hardening → Allow public share links** (`public_shares` in
`PUT /api/hardening`, off by default) lets deployers make links that open
without a sign-in: for a vendor's support ticket or a chat with people who
have no account. While it is off a public link cannot be made (422
`public_shares_off`), and links made public while it was on need a
sign-in again from the moment it is turned off (each replica re-reads the
setting within 30 seconds). Every link expires within 7 days, its token
is kept only as a hash, and its maker or the project's admins revoke it at
once; `share_created` and `share_revoked` are in the
[event log](/guide/events). Revoking stays open during a
[lockdown](#lockdown), making new links does not (423) while a lockdown
covers the project or the project is archived, and a non-admin's API or
CI token a lockdown refuses opens no members-only link. A deploy diff's
snapshot leaves out the values of headers, config files, basic auth and
anything named like a secret, as the deploy history does. Links and
snapshots are not part of a control-plane state backup.

What a snapshot can still hold: log lines and span attributes are masked
only for values flotila knows are secret (the app's env values of secret
keys, link passwords); a token an app prints that flotila never saw stays
readable. Under an [admin allowlist](#admin-ui-access) the `/s/` links
are reachable only from the allowed addresses like the rest of the UI.

## Jobs changed outside flotila

Anyone with Nomad access (a management token, a token with `submit-job`
in a namespace) can change a job flotila runs: another image, an extra
task, a different command. flotila notices.

Each time flotila registers a job it renders from a record (an app's job,
its cron entries, a database's job, the backup, WAL and drill jobs,
CrowdSec's jobs), it reads the job back from Nomad and keeps a hash of
it, in `flotila/job-specs/`. Every minute one replica looks at the jobs
whose modify index moved and hashes them again. A job whose hash is none
of the last ten flotila registered has been changed outside flotila:

- the `job_drift` [alert](/guide/notifications#alerts) fires, scoped to
  the app's or database's project (platform jobs have no project), and
  is in the [event log](/guide/events);
- the **Jobs changed outside flotila** card on the Security page lists the
  job with its Nomad version, when it was submitted, the accessor ID of
  the Nomad token that submitted it (when Nomad recorded one) and Nomad's
  diff against the newest version flotila registered;
- the `job_drift` [health check](/guide/cluster#health-checks) (and `flotila
  doctor`) fails.

What Nomad changes by itself is not drift: instance counts (the
autoscaler, scaling), stopping a job, and an auto-revert to a version
flotila registered. A job registered less than 90 seconds ago is
looked at on the next run. A job flotila tracks for the first time (after
an upgrade to a release with this check) is taken as it is.

Two answers, both for admins:

- **Restore** registers flotila's version again through the same path a
  save takes (an app is deployed, a database's job registered, a backup
  job synced), replacing the change. The `job_drift_restored` event names
  who did it.
- **Accept** keeps the changed version: it counts as one flotila knows
  from now on (`job_drift_accepted`). It asks for a recent sign-in. The
  next save of the app or database registers flotila's rendering again
  and replaces it, so a change worth keeping belongs in the record.

The control plane needs no more Nomad rights for this than it has: it
reads the jobs in `default` and `flotila-system`; jobs in `flotila-ops`
(the snapshot job) are not looked at.

## Also worth doing

- Restrict SSH to keys, and to your addresses at the provider's firewall.
- Keep Nomad and Consul up to date ([upgrading](/guide/upgrading)) and
  flotila on a current release.
- Turn on [terminal recording](/guide/terminal-recording) requirements and
  [just-in-time access](/guide/access) for production projects.
- Stream the [event log](/guide/events) somewhere the cluster's admins
  cannot rewrite.
- Keep the [suspicious activity detectors](/guide/events#suspicious-activity)
  on, tune their thresholds to your cluster, and acknowledge findings on
  the Security page once you know what they were. A finding can be
  [answered](/guide/events#responding-to-a-finding) from there: end the
  user's sessions, disable the user, revoke the token or block the address
  for a while; automatic responses per detector (for example revoking a
  fresh token used from another network) are off until you turn them on.
