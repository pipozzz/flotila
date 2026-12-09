# flotila

Lightweight, HA-by-design PaaS on HashiCorp Nomad. See [DESIGN.md](DESIGN.md).

- **No database.** State lives in Nomad Variables (Raft-replicated).
- **Stateless control plane** (one Go binary, API + UI), run 2+ replicas.
- **HA edge**: Caddy `system` job, routes rendered by Nomad from Consul
  service tags (healthy instances only), so routing and TLS keep working while
  the control plane is down. Requires Nomad + Consul.
- **TLS**: certs shared in Consul KV; HTTP-01 or DNS-01 with any number of DNS
  providers (Cloudflare, Route 53, DigitalOcean, Hetzner built in), per zone,
  plus wildcards.
- **Zero-downtime deploys**: canary + auto-promote + auto-revert; env/secret
  changes roll out as new job versions.
- **Build from git**: BuildKit (rootless, no privileged containers) as a
  Nomad batch job, pushes to the registry; push webhooks (GitHub/GitLab);
  a reconciler on every replica deploys successful builds.
- **Databases**: Postgres, MySQL, Redis in one click, on a Nomad host volume,
  with backups and restore (also into another database: clone prod → staging);
  linking injects `DATABASE_URL` into the app.
- **Users & roles**: admin / deployer / viewer, password sessions and
  per-user API tokens for CI, audit log; still no database.
- **Backups**: periodic restic jobs (Postgres dumps, host volumes) and Nomad
  Raft snapshots to S3.

## Install

A fresh Debian 12/13 or Ubuntu 22.04/24.04 server (amd64 or arm64, 2 GB
RAM or more) with a private address (private network, WireGuard or
Tailscale). First node:

```sh
curl -fsSL https://raw.githubusercontent.com/pipozzz/flotila/main/deploy/bootstrap.sh \
  | sudo sh -s -- --domain admin.example.com --email ops@example.com
```

It installs Docker, Nomad and Consul (HashiCorp apt repo), configures them
for one node that grows to three servers (gossip encryption, Nomad ACLs,
strict client introduction), installs flotila from the latest release
(`ghcr.io/pipozzz/flotila`, `flotila-caddy`) and makes the node an edge.
Then it prints how to sign in and the command for the next node:

```sh
curl -fsSL https://raw.githubusercontent.com/pipozzz/flotila/v0.1.0/deploy/bootstrap.sh | sudo sh -s -- \
  --join 10.0.0.2 --keys '<nomad key>:<consul key>' --intro-token '<jwt, 24 h>'
```

Nodes 2 and 3 become servers, later ones clients (`--server`, `--client`);
every node is an edge unless `--no-edge`. A new join command:
`... | sudo sh -s -- --join-command` on the first node. Other flags:
`--version`, `--private-ip`, `--cpu-total-compute`; `--help`. Re-running is
safe and changes only what differs. Secrets and tokens: `/etc/flotila`
(root only).

- Nomad and Consul listen on the private address only (Consul's HTTP API on
  loopback); without one the script stops (`--private-ip`, `--allow-public`).
  Task ports are published on the private interface, so only the edge's 80
  and 443 face the internet. Point the domains at the edge nodes.
- Not done for you: a firewall, Consul ACLs and Nomad mTLS (keep the private
  network trusted), backups (`RESTIC_*`, below).
- Two servers have no fault tolerance (losing either stops changes): add the
  third soon.

On an existing Nomad + Consul cluster (ACL management token in
`NOMAD_TOKEN`; clients with the settings at the end of this file):

```sh
FLOTILA_IMAGE=ghcr.io/pipozzz/flotila:<version> EDGE_IMAGE=ghcr.io/pipozzz/flotila-caddy:<version> \
FLOTILA_TOKEN=$(openssl rand -hex 24) FLOTILA_DOMAIN=admin.example.com ACME_EMAIL=ops@example.com \
  deploy/install.sh
```

Or build the images yourself (`docker build .`, `docker build deploy/caddy`).
Releases (tag `v*`, `.github/workflows/release.yml`) publish both images for
amd64 and arm64 and the `flotila` CLI for Linux and macOS.

## Layout

```
cmd/flotila/          control plane binary
internal/app          App model + validation
internal/store        Nomad Variables persistence
internal/render       App -> Nomad job (service + backup)
internal/server       HTTP API + embedded UI
deploy/jobs           edge (Caddy), control plane, registry, snapshot jobs
deploy/acl            workload-identity policy for the control plane
deploy/caddy          Caddy image with shared cert storage (multi-edge TLS)
deploy/install.sh     one-time install on an existing cluster
deploy/bootstrap.sh   bare server -> Docker, Nomad, Consul, flotila
test/ha               3-node HA test cluster (docker-in-docker) + results
```

## Edge, TLS & DNS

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
Without any DNS settings Caddy uses HTTP-01. Details in [DESIGN.md](DESIGN.md).

## UI

Embedded in the binary, no CDN. The UI is Svelte + Tailwind in `web/`, built
to `internal/server/ui/dist` by the Dockerfile (`cd web && npm ci && npm run
build` for a local binary; `npm run dev` proxies to `FLOTILA_URL`). A binary
built without it serves the previous single-file UI, which for this release
also stays at `/legacy/`. It covers an overview of the fleet, a map of each
environment, rollouts, a command palette, light and dark themes, and
projects with their environments, apps and databases per environment, create/edit
(image or git repo), instances with health, builds with live logs, one-click
rollback to any successful build, webhook URL + secret. A rollback sticks: the
reconciler only auto-deploys builds newer than the last one it handled.

Every app and database page shows **metrics** (CPU and memory in total with a
graph, and per instance against its limit, refreshed every 5 s) and **logs**
(one instance or all of them, tailing live). flotila stores no history: the
graph covers the time the page has been open, logs are what Nomad keeps on the
node (rotated files). For long-term retention ship both to your own stack.

Metrics need `telemetry { publish_allocation_metrics = true }` in the Nomad
client config (since Nomad 1.10.2 clients do not collect per-allocation usage
without it); otherwise the numbers stay at 0.

## Terminal

App and database pages have a **Terminal** card: a shell (bash, else sh) in a
running instance, through `nomad alloc exec` over a websocket, with a real TTY
(resize, `top`, `vi`). Deployers can open one in apps of their projects; a
database shell is admin-only. Each session is written to the audit log with
its user, instance and duration. Images without a shell (distroless, scratch)
cannot be entered.

## Projects, environments, services

```
project (shop) ─┬─ environment production ─┬─ app web ─┬─ service web     (port 8080, 3×, shop.example.com)
                │                           │           ├─ service worker  (bundle exec sidekiq, 2×)
                │                           │           └─ service cron    (bin/scheduler, 1×)
                │                           └─ database pg
                └─ environment staging ─── (copies, own databases and domains)
```

- **Project**: created by an admin with its environments
  (`PUT /api/projects/shop {"environments":["production","staging"]}`).
  Users can be limited to projects.
- **Environment**: its own apps, databases, env variables and domains. An app
  links only to databases of its own environment, so staging cannot write to
  production. *Copy environment* creates a new one from an existing one: the
  same databases (new and empty) and apps (image, env variables, services,
  links remapped), without domains and backups.
- **App**: one image (prebuilt or built from git), one set of env variables
  and database links, deployed as one Nomad job.
- **Service**: one process of the app (a task group): its own command, port
  (none for a worker), instances, domains, resources and volumes. All services
  roll out together, each with its own canary.

An app's address is `<project>--<environment>--<name>`, e.g.
`/api/apps/shop--production--web`. Apps and databases from before projects
keep their old address and appear in `default/production` (or in the project
their label named); their jobs, routes and volumes stay as they were.

## Pull request previews

A project can turn pull requests (GitHub) and merge requests (GitLab) into
temporary environments:

```
PUT /api/projects/shop {"environments":["production","staging"],
                        "previews":{"from":"staging","domain":"preview.example.com","max":5}}
```

Point the push webhook of a git app in `staging` (its URL and secret are on
the app page) at pull request events too. Then:

- **opened**: `pr-<n>` is created as a copy of `staging`: its databases (new
  and empty) and apps (image, env variables, services). Apps from the
  request's repository build its branch; the others deploy their staging
  version. Services with a port get `pr-<n>-<app>.<domain>` (`-<service>`
  for services other than `web`). Point a wildcard DNS record
  `*.preview.example.com` at the edge; with a wildcard certificate (DNS-01)
  every preview gets TLS immediately.
- **new commits**: those apps rebuild at the pushed commit and redeploy.
- **closed or merged**: the environment is deleted with its data.

Requests from forks are ignored: a preview gets staging's env variables, so
only branches of the repository itself are deployed. At most `max` previews
(default 5) run at once; further requests are ignored until one closes.

## Terraform

[terraform-provider-flotila](terraform-provider-flotila/) manages
projects, databases, apps and image watches (`flotila_project`,
`flotila_database`, `flotila_app`, `flotila_watch`), with import and
waiting for healthy deployments. `flotila.yaml` (below) covers the same
ground without Terraform; use one of the two per project.

## Image watches

A watch looks for newer tags of the images of labelled apps and either
notifies or rolls them out:

```
PUT /api/watches/ghost
{"selector": {"labels": {"template": "ghost"}, "project": "sites"},
 "policy": "minor", "action": "rollout", "every_minutes": 360,
 "rollout": {"first_batch": 1, "batch_size": 3, "wait_seconds": 300, "backup": true}}
```

- `policy`: `patch` (5.120.0 → 5.120.3), `minor` (→ 5.121.0) or `major`
  (→ 6.0.1). Only tags of the same shape count: same `v` prefix, number of
  parts and suffix, so `5.120.0-alpine` never becomes `6.0` or
  `5.121.0-rc1-alpine`, and the floating `5-alpine` becomes `6-alpine` with
  `major`. Apps on `latest`, a digest or a git build are skipped.
- `action`: `notify` sends `update_available` to the notification channels
  that subscribe to it (once per app and tag); `rollout` starts a rollout
  (one per target tag) with the given settings, as the watch's creator.
- A rollout a watch started that failed or was aborted is not retried for
  that tag; `POST /api/watches/{name}/check?retry=true` tries again.
  `?dry_run=true` shows what a check would do now.
- Tags come from the registry's API: Docker Hub, GHCR and other public
  registries (anonymous token), and flotila's own registry. A floating tag
  rebuilt in place (new `5-alpine` with the same name) is not detected.

## Templates

A template deploys an app with its database in one step, already labelled
for rollouts. Built in: **Ghost** (MySQL), **WordPress** (MySQL), **n8n**
(PostgreSQL), **Umami** (PostgreSQL), **Uptime Kuma**; each database gets a
daily backup.

```
POST /api/templates/ghost/deploy
{"project": "sites", "environment": "production", "name": "news",
 "params": {"domain": "news.example.com"}, "dry_run": true}
```

creates the database `news-db` and the app `news` (label `template=ghost`),
so `{"selector": {"labels": {"template": "ghost"}}, "patch": {"image":
"ghost:5.120-alpine"}}` later upgrades every Ghost site in batches. A
template only creates: if an app or database of that name exists in the
environment, 409. After the deploy the instance is an ordinary app (edit
it, export it with the project).

A template is a fragment of a `flotila.yaml` environment with `${param}`
placeholders (`${name}` is the instance name). Admins add their own with
`PUT /api/templates/{name}` (YAML body); built-in names are reserved.

```yaml
name: whoami
title: Whoami
description: Test service
params:
  - {name: domain, required: true}
  - {name: version, default: v1.11}
  - {name: token, secret: true}          # generated when empty, never shown
apps:
  "${name}":
    image: "traefik/whoami:${version}"
    env: {TOKEN: "${token}"}
    services: [{name: web, port: 80, domains: ["${domain}"]}]
```

Apps that do not read a connection URL get its parts from a link:
`databases: [{db: news-db, env_parts: {host: DB_HOST, port: DB_PORT,
user: DB_USER, password: DB_PASSWORD, database: DB_NAME}}]` (also
`hostport`), next to the URL in `env` (default `DATABASE_URL`).

## Projects as code (flotila.yaml)

A project can live in a file in git: export it, change it, plan, apply.
The same binary is the client:

```
export FLOTILA_URL=https://admin.example.com FLOTILA_TOKEN=<api token>
flotila export sites -o flotila.yaml
flotila plan            # what would change (-f file, default flotila.yaml)
flotila apply           # asks for "yes"; -yes in CI; -prune also deletes
```

```yaml
project: sites
description: Customer blogs
environments:
  production:
    databases:
      blog: {kind: postgres, backup: {schedule: "0 3 * * *"}}
    apps:
      blog:
        image: ghost:5.120
        labels: {template: ghost}
        env:
          url: https://blog.example.com
          mail__options__auth__pass: ${MAIL_PASSWORD}   # from the CLI's environment
          database__client: null                        # null: keep the current value
        databases: [{db: blog}]
        services:
          - {name: web, port: 2368, domains: [blog.example.com], volumes: [{name: content, path: /var/lib/ghost/content}]}
```

- The file is the whole truth for what it names: a field left out is empty.
  Secrets are the exception: export writes every env value and backup
  source as `null`, which keeps the value on the server, so an exported file
  applies unchanged and holds no secrets. `${NAME}` takes a value from the
  CLI's environment (CI secrets); a missing variable is an error.
- Apps and databases the file does not name are listed as notes; with
  `-prune` they are deleted (databases keep their data on disk).
  Environments are only added, never deleted; preview environments are
  ignored.
- Apply runs the plan it showed: if the state changed in between, it stops
  (409) and asks to plan again. It goes through the normal API (validation,
  roles, audit log) and stops at the first failure. Project changes and
  deleting databases need the admin role.
- The file is read as YAML 1.2, so env names like `Y` or `ON` stay strings.

### From docker-compose

```
flotila import compose -f docker-compose.yml -project shop -env production -o flotila.yaml
flotila plan            # then apply
```

Offline, best effort; every dropped or changed thing is a warning (stderr;
`POST /api/import/compose?project=P&environment=E` and *Import from
docker-compose* in the UI return them too).

- `postgres`/`postgis`, `mysql`/`mariadb`, `redis`/`valkey` services become
  databases (the official image's tag is kept, other images take flotila's
  default; MariaDB runs as MySQL). Their data is not migrated.
- App env values that point at a database become links: a URL with
  `@db:` or `//db` → `env`; `db` (in a `*HOST*` variable) and `db:5432` →
  `env_parts` host / hostport (a host alone also gets the port next to it,
  `DB_HOST` → `DB_PORT`: database ports are dynamic); values equal to the
  database's `POSTGRES_*` / `MYSQL_*` user, password or database (also
  `MYSQL_ROOT_PASSWORD`, `*_FILE`) → user / password / database. Those
  values leave `env`: no credentials are copied.
- Other services become apps: image, command (a string is split into words;
  one with `&&`, `|` … runs in `sh -c`), env (map or list), the first HTTP
  port, `deploy.replicas` → count, limits → cpu (1 CPU = 1000 MHz) /
  memory_mb (MiB), volumes (bind mounts become empty volumes), the healthcheck's
  `http://localhost…/path`, Traefik `Host()` / caddy / `VIRTUAL_HOST` →
  domains. `build:` with a git URL becomes `source`; a local one leaves
  `image: ""` and plan fails until you set it. Services with the same image
  and env become one app (web + worker); `restart: "no"` gets count 0.
- Apps have no private network between them: `http://api:3000` becomes
  `https://<api's domain>` when api has one, otherwise a warning.
- `${VAR:-default}` takes the default; `${VAR}` stays and `flotila plan`
  fills it from its environment (the UI does not: replace it there).
  `env_file`, `.env` and local build contexts are not read.

## Labels and rollouts

Apps carry labels: `"labels":{"template":"ghost","tier":"customer"}`. A
**rollout** applies one change to every app with given labels, in batches,
for example upgrading ten Ghost sites:

```
POST /api/rollouts
{"selector": {"labels": {"template": "ghost"}, "project": "sites"},
 "patch": {"image": "ghost:5.120", "env": {"NODE_ENV": "production"}},
 "first_batch": 1, "batch_size": 3, "wait_seconds": 300, "backup": true,
 "dry_run": true}
```

- `patch` is the same merge patch as `PATCH /api/apps/{id}` (services by
  name, env by key). `dry_run` lists the apps and their batch, and checks
  the patch against each app, without changing anything. A rollout changes
  existing services only: a service name the app lacks is an error.
- Apps outside production go first; the first batch (`first_batch` apps,
  default 1) is the canary, then `batch_size` at a time.
- With `backup`, the app's linked databases (and its own backup, if any)
  are backed up before it changes, and a database without a backup schedule
  stops the rollout before anything changes. Ghost and most CMSs migrate the
  database on start, so keep this on for upgrades.
- After a change flotila waits for the app's Nomad deployment to be
  healthy; after a batch it waits `wait_seconds` (default 60).
- The first failure stops the rollout. Nomad has already put the failed
  app's instances back; flotila also puts back the values the patch
  changed, so the app's config matches what runs. Nomad declares a
  deployment failed at its progress deadline (10 min).
- `POST /api/rollouts/{id}/pause|resume|abort`. An app is in at most one
  unfinished rollout. Rollouts run inside the control plane (any replica
  continues one; state in `flotila/rollouts/<id>`, kept 30 days).
- A rollout changes apps as its creator (same project limits) and is
  audit-logged as `rollout:<id> (<user>)`. Env values in a rollout's patch are
  never returned by the API.

## Volumes

A service can have persistent directories: `"volumes":[{"name":"uploads","path":"/app/uploads"}]`
(add `"uid":1000` if the image runs as that user). Each is a Nomad dynamic host
volume created next to the service's others on one node, so such a service runs as **one
instance**: a deploy stops the old instance before starting the new one, and
losing that node takes the app down until the node returns. Keep state in a
database where you can. A new volume is empty and hides whatever the image had
at that path. Deleting the app keeps the data (re-creating it finds it again)
unless you pass `?purge_data=true`.

## Notifications

Admins add channels under Notifications (or `PUT /api/notifications/{name}`):
Slack or Discord webhook, Telegram bot (`token` + `chat`), or a generic
webhook that receives the event as JSON. Each channel picks events
(`deploy_failed`, `build_failed`, `backup_failed` by default; also
`deploy_succeeded`, `build_succeeded`, `rollout_failed`, `rollout_succeeded`,
`update_available`) and optionally projects. The URL or
token is write-only. Every replica checks about every 20 s; a check-and-set
write on `flotila/notify-state` decides which replica sends, so each event is
sent once per channel (and is not retried after three failed attempts).

## API

Sign in with a user's password (session cookie, used by the UI) or send
`Authorization: Bearer <token>`: a user's API token (`flt_…`) or
`FLOTILA_TOKEN`, the install token (full access; use it to create the first
admin, then keep it as break-glass).

| Role | Can |
|---|---|
| viewer | read apps, databases, builds, metrics, logs. No stored secrets (but logs show whatever the app prints). |
| deployer | + create/update/delete apps, builds, rollback, create databases, see credentials, list backups |
| admin | + users, delete databases, restore |

### Sign-in: two-factor and single sign-on

**Two-factor (TOTP).** Any user with a password turns it on under Account:
scan the QR code with an authenticator app, confirm a code, keep the ten
recovery codes (each works once). Then a password sign-in also needs a
code; a code works once. Turning it on signs out the user's other sessions.
An admin can turn it off for a user who lost their phone. API tokens and
single sign-on do not ask for it.

**Single sign-on.** Admins add providers under Users (or
`PUT /api/sso/providers/{name}`): any OpenID Connect issuer (Google,
Microsoft, GitLab, Keycloak, Authentik, …) or GitHub. Register
`https://<admin host>/api/sso/<name>/callback` at the provider
(`FLOTILA_PUBLIC_URL` overrides the host the request came in on).

```
PUT /api/sso/providers/google
{"kind":"oidc","title":"Google","issuer":"https://accounts.google.com",
 "client_id":"…","client_secret":"…","domains":["firma.sk"],"auto_create":"viewer"}

PUT /api/sso/providers/github
{"kind":"github","client_id":"…","client_secret":"…","orgs":["acme"]}
```

- Who gets in: `domains` (verified email), `orgs` (GitHub) and `groups`
  (the OIDC `groups` claim) limit it; then a user must be linked, or
  `auto_create` (a role) creates an account on first sign-in (it needs a
  limit, else anyone with a Google account would get in).
- Linking: `PUT /api/users/eva {"sso":{"google":"eva@firma.sk","github":"eva"}}`.
  The first sign-in pins the provider's stable id, so a recycled email or
  a renamed GitHub login cannot take the account over.
- SSO users need no password; roles, projects and tokens work as for anyone.
  `client_secret` is write-only. Sign-ins are in the audit log as `sso:<name>`.

**Projects.** A viewer or deployer can be limited to projects: `PUT /api/users/{name} {"projects":["shop"]}`. A limited user sees and changes only apps and databases of those projects and cannot link or clone databases of others. Admins are always global; only they create projects and environments.

```
POST   /api/login                {"username","password","code"} → HttpOnly session cookie (12 h);
                                 code: 2FA code or recovery code, needed when the user has 2FA
                                 (401 {"totp_required":true} without it)
POST   /api/logout
GET    /api/me                   name, role
PUT    /api/me/password          {"current","new"}; signs out other sessions
GET|POST /api/me/tokens          own API tokens ({"name"}); the token is shown once
DELETE /api/me/tokens/{id}
GET    /api/me/totp              {"enabled","recovery_left"}
POST   /api/me/totp              start 2FA setup → {"secret","url"} (otpauth:// for a QR code)
POST   /api/me/totp/confirm      {"code"} turns it on → {"recovery_codes"} (shown once)
POST   /api/me/totp/recovery     {"code"} new recovery codes
DELETE /api/me/totp              {"code"} turns it off
DELETE /api/users/{name}/totp    turn off a user's 2FA, e.g. a lost phone (admin)
GET    /api/sso                  sign-in buttons (no auth)
GET|PUT|DELETE /api/sso/providers[/{name}]               (admin), see "Sign-in"
GET    /api/users                                         (admin)
PUT    /api/users/{name}         {"role","password"}; no password = tokens only (CI)
DELETE /api/users/{name}         also revokes their tokens
GET|POST|DELETE /api/users/{name}/tokens[/{id}]           (admin)
```

```
GET    /api/system               build version, data schema (known/stored), read-only reason,
                                 migration history, backups (admin)
POST   /api/system/restore       {"backup"}: restore a pre-migration backup (admin)
GET    /api/projects             with environments and app/database counts
PUT    /api/projects/{project}   {"description","environments":[…]} (admin); only empty
                                 environments can be removed
DELETE /api/projects/{project}   only when empty (admin)
POST   /api/projects/{project}/environments  {"name":"staging","from":"production"} copy (admin)
DELETE /api/projects/{project}/environments/{env}  delete it with its apps and databases
                                 (admin); ?purge_data=true also their volumes
```

`{id}` below is `<project>--<environment>--<name>` (older apps: their name).

```
GET    /api/apps
GET    /api/apps/{id}            env values and backup source are never returned
PUT    /api/apps/{id}            create/update + deploy; omitted "env"/"backup" keep
                                 their values (GET never returns them), {} / null clear.
                                 {"image":…,"services":[{"name":"web","port":8080,"count":2,
                                 "domains":[…]},{"name":"worker","command":["bin/jobs"],"count":1}]}
                                 (top-level port/count/domains/volumes = one "web" service)
GET    /api/projects/{p}/export  the project as flotila.yaml (?format=json)
POST   /api/plan                 body: the file (YAML or JSON); ?prune=true. Returns changes + plan_id
POST   /api/apply                same body; ?prune=true&plan=<plan_id> (deployer; 409 if the state changed)
POST   /api/import/compose       body: a docker-compose file; ?project=&environment= → {yaml, warnings} (changes nothing)
GET    /api/templates            built-in and custom; GET/PUT/DELETE /api/templates/{name} (PUT/DELETE: admin)
POST   /api/templates/{name}/deploy  {"project","environment","name","params","dry_run"} (deployer)
GET    /api/watches              GET/PUT/DELETE /api/watches/{name} (PUT/DELETE: deployer)
POST   /api/watches/{name}/check ?dry_run=true (viewer) | ?retry=true: check now
GET    /api/apps/{id}/deployment the job version and its latest deployment (also /api/dbs/{id}/deployment)
GET    /api/rollouts             newest first; GET /api/rollouts/{id}: targets with batch and status
POST   /api/rollouts             {"selector","patch","first_batch","batch_size","wait_seconds",
                                 "backup","dry_run"} (deployer), see "Labels and rollouts"
POST   /api/rollouts/{id}/pause|resume|abort
PATCH  /api/apps/{id}            change part of an app and deploy (JSON merge patch); "services"
                                 merges per name (null removes, new name adds), "env" per key:
                                 {"services":{"worker":{"count":4}}}
                                 {"image":"acme/web:1.5","env":{"FEATURE_X":"on","OLD":null}}
DELETE /api/apps/{id}
GET    /api/apps/{id}/status   allocations + health
POST   /api/apps/{id}/build    {"ref": "..."} optional, default source.ref
GET    /api/apps/{id}/metrics  per running instance: cpu_mhz, mem_bytes and their limits
GET    /api/apps/{id}/logs     ?alloc=<id>&tail=<bytes>&follow=true; text/plain, stdout+stderr
DELETE /api/apps/{id}?purge_data=true   also delete the app's volumes (else kept)
GET    /api/apps/{id}/exec?alloc=<id>   websocket: interactive shell (deployer; dbs: admin).
                                 Binary frames = terminal bytes, text = {"resize":{cols,rows}} up,
                                 {"exit":n} / {"error":"…"} down. Cookie (same origin only) or
                                 subprotocol "bearer.<token>" next to "flotila".
GET    /api/notifications        channels (secrets hidden) + event names (admin)
PUT    /api/notifications/{name} {"kind":"slack","url":"…","events":["deploy_failed"],"projects":["shop"]}
DELETE /api/notifications/{name}
POST   /api/notifications/{name}/test   send a test message now
GET    /api/apps/{id}/backups  snapshots of the app's own backup (each with its node)
POST   /api/apps/{id}/restore  {"snapshot": "<id>", "node": "<from the snapshot>"}: postgres dump back
                                 into the backup source; host path back onto that node (node: volume only)
GET    /api/apps/{id}/restore  last restore: status + logs
GET    /api/apps/{id}/builds   newest first: id, ref, image, status, deployed
GET    /api/apps/{id}/builds/{id}/logs
POST   /api/apps/{id}/builds/{id}/deploy   rollback / roll forward to a successful build
GET    /api/dbs
GET    /api/dbs/{id}           spec, node with the data, linked apps
PUT    /api/dbs/{id}           {"kind":"postgres","version":"17-alpine","backup":{"schedule":"0 3 * * *"}}
DELETE /api/dbs/{id}           ?purge_data=true also deletes the volume (else kept)
GET    /api/dbs/{id}/status    allocation + health
GET    /api/dbs/{id}/metrics   as for apps
GET    /api/dbs/{id}/logs      as for apps
GET    /api/dbs/{id}/credentials   user, password, cluster-internal address and URL
GET    /api/dbs/{id}/backups   restic snapshots, newest first (?from=<db> lists another
                                 database of the same kind, to clone it here)
POST   /api/dbs/{id}/restore   {"snapshot": "<id>"}: load the backup into the running db
                                 (redis: one-off replication from the backup, no downtime)
GET    /api/dbs/{id}/restore   last restore: status + logs
POST   /hooks/{id}               push webhook; X-Hub-Signature-256 (GitHub)
                                 or X-Gitlab-Token, secret from GET /api/apps/{id}
```

Git app: send `source` instead of `image`. The first PUT starts a build; the
app is deployed when it succeeds. Later pushes build the pushed commit.

```json
PUT /api/apps/api
{
  "source": {"repo": "https://github.com/acme/api", "ref": "main",
             "dockerfile": "Dockerfile", "context": ".", "token": "<optional, write-only>"},
  "port": 8080,
  "domains": ["api.example.com"]
}
```

```json
PUT /api/apps/web
{
  "image": "ghcr.io/acme/web:1.4.2",
  "port": 3000,
  "domains": ["web.example.com"],
  "count": 2,
  "env": {"DATABASE_URL": "postgres://..."},
  "backup": {"kind": "postgres", "schedule": "0 3 * * *", "source": "postgres://..."}
}
```

Link a database: the app gets the connection URL as env (password never in
the job spec). Default env: `DATABASE_URL` (postgres/mysql), `REDIS_URL`.

```json
PUT /api/apps/web
{"image": "ghcr.io/acme/web:1.4.2", "port": 3000,
 "databases": [{"db": "maindb"}, {"db": "cache", "env": "REDIS_URL"}]}
```

## Local dev

```sh
nomad agent -dev            # on Apple Silicon also set client.cpu_total_compute
go build -o bin/flotila ./cmd/flotila
NOMAD_ADDR=http://127.0.0.1:4646 FLOTILA_TOKEN=dev ./bin/flotila
nomad job run -var http_port=8081 -var https_port=8443 deploy/jobs/edge.nomad.hcl
```

Builds: set `FLOTILA_REGISTRY` (and `FLOTILA_REGISTRY_INSECURE=true` for a
plain-HTTP registry on a private network, plus `FLOTILA_BUILD_HOST_NETWORK=true`
when it is on localhost). `deploy/install.sh` passes both registry settings on.

Edge nodes need client meta `flotila_edge = "true"`. Volume backups need the
docker plugin option `volumes { enabled = true }`.

## Upgrading

Run the control-plane job with the new image (`nomad job run -var image=… deploy/jobs/flotila.nomad.hcl`,
or `deploy/install.sh` again). Replicas are replaced one at a time. The
first new replica migrates the stored data if its format changed, after
backing it up under `flotila/backup/`. Apps, databases and the edge are not
touched; the API keeps answering reads all along, and writes on replicas
that do not match the data answer 503 with `Retry-After` for the moments
in between.

`GET /api/system` shows the build version, the data schema it knows, the
stored one, the migration history and (admins) the backups. To go back to
an older release, deploy it (its replicas start read-only on newer data),
then restore the backup taken before the upgrade:

```sh
curl -X POST -H "Authorization: Bearer $FLOTILA_TOKEN" \
  https://admin.example.com/api/system/restore -d '{"backup":"20261210T084948-v2"}'
```

Only a release of the backup's schema version can restore it; changes made
after the upgrade are lost, records created after it are kept.

## Tests

```sh
go test ./...                  # unit tests
test/integration/run.sh        # the API against a real Nomad + Consul + Docker
test/ha/up.sh                  # three-node HA cluster for failure scenarios (manual)
```

`test/integration/run.sh` starts throwaway dev agents (Nomad on port 34646,
Consul on 18500, so a local cluster on the default ports is untouched), runs
`TestIntegration` and stops them (`KEEP=1` leaves them running). The test goes
through the API like a user: project, Redis, an app with two services linked to
it (healthy deployments), PATCH, export → plan → apply, roles and project
limits, templates, an image watch against a fake registry, a rollout, copying an
environment, and deleting everything. CI (`.github/workflows/ci.yml`) runs gofmt,
vet, the unit tests with `-race`, the integration test, the UI build and the
Docker image build on every push and pull request.
