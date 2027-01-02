# Tutorial: from a bare server to your first app

In about fifteen minutes you will turn a fresh Linux server into a
flotila cluster and put a real app on it: built from a git repository,
backed by Postgres, served over HTTPS on your own domain, and rebuilt on
every `git push`.

```
 git push ──► webhook ──► BuildKit build ──► image in the build registry
                                                  │
 https://hello.example.com ◄── edge (Caddy, TLS) ◄─┴─ app "web" ──► Postgres "db"
```

You will do it twice in spirit: once by clicking through the UI, and once
with the `flotila` command line. Pick the path you like; both end at the
same place, and you can switch at any step because they talk to the same
API.

| Step | What happens | Time |
|---|---|---|
| [1. Before you start](#_1-before-you-start) | a server, a domain, a repository | 3 min |
| [2. Bootstrap the server](#_2-bootstrap-the-server) | Docker, Nomad, Consul and flotila in one command | 5 min |
| [3. Sign in](#_3-sign-in-and-make-yourself-an-admin) | your own admin account instead of the install token, the setup checklist | 2 min |
| [4a. Deploy from the UI](#_4a-deploy-from-the-ui) or [4b. from the CLI](#_4b-deploy-from-the-command-line) | a project, a database, an app | 5 min |
| [5. Push a change](#_5-push-a-change) | a new build and a rolling deploy | 2 min |

## 1. Before you start

**A server.** A fresh Debian 12/13 or Ubuntu 22.04/24.04/26.04 machine, amd64
or arm64, that you can SSH into as root (or with sudo), with a **public
IPv4 address**. That is all the network it needs: a server without a
private address becomes a single node, with Nomad and Consul on an
interface only the server itself reaches. flotila needs at least 4 GB of
memory and 20 GB of disk, but this tutorial also builds images on the
same machine (a build reserves 2 GB while it runs) next to Postgres:
take **4 vCPUs, 8 GB and 40 GB of disk** to have room to spare. Any cloud
or VPS provider works.

**Ports 80 and 443 open** to the internet. If your cloud has its own
firewall in front of the server, allow them there (and SSH); flotila
configures the host's own firewall itself.

**Two DNS names** pointing at the server's public address (A records):

| Name | For |
|---|---|
| `admin.example.com` | flotila's UI and API |
| `hello.example.com` | the app |

A single wildcard record (`*.example.com`) covers both and every app you
add later. The build registry, where builds push their images, needs no
name: it stays on the server's private address. Create the records first: the edge asks Let's Encrypt for
certificates as soon as it starts, and Let's Encrypt checks DNS.

**An S3 bucket for backups** (recommended). Database backups and the hourly
snapshots of flotila's own state go to a [restic](https://restic.net)
repository: any S3-compatible bucket (Cloudflare R2, Backblaze B2, AWS S3,
Wasabi, MinIO), ideally at another provider than the server, with an
access key. You can skip it for a first try and set it later on the
**System** page.

**An app in a git repository.** Bring your own (it must listen on the port
in `$PORT`, see [Builds](/guide/builds#without-a-dockerfile-railpack)), or
push this one to a new **public** GitHub repository called `hello`. It is
a tiny Node server that asks Postgres for its version:

::: code-group

```json [package.json]
{
  "name": "hello",
  "private": true,
  "scripts": { "start": "node server.js" },
  "dependencies": { "pg": "^8.13.1" }
}
```

```js [server.js]
const http = require('node:http')
const { Pool } = require('pg')

// flotila puts the linked database's URL here and the service's port in PORT.
const db = new Pool({ connectionString: process.env.DATABASE_URL })
db.on('error', (e) => console.error('postgres:', e.message))

http.createServer(async (req, res) => {
  try {
    const { rows } = await db.query('SELECT version()')
    res.end(`Hello from flotila!\n${rows[0].version}\n`)
  } catch (e) {
    res.statusCode = 500
    res.end(`No database yet: ${e.message}\n`)
  }
}).listen(process.env.PORT || 3000)
```

```sh [.env.example]
DATABASE_URL=postgres://localhost:5432/hello
```

:::

Run `npm install` once to create `package-lock.json` and commit it with
the rest. There is no Dockerfile on purpose: flotila builds the image with
[Railpack](https://railpack.com), which recognizes a Node app and runs
`npm start`. (The `.env.example` is only a hint for `flotila init`, which
reads it to offer a Postgres database.)

## 2. Bootstrap the server

SSH into the server. If you have a bucket, put its secret key in a file
first (so it stays out of your shell history and the process list), then
run one command (or run it without flags, `curl -fsSL
https://flotila.dev/bootstrap.sh | sudo sh`, and it asks for the same
things):

```sh
printf '%s\n' '<S3 secret key>' | sudo tee /root/s3.secret >/dev/null
curl -fsSL https://flotila.dev/bootstrap.sh | sudo sh -s -- \
  --domain admin.example.com --email you@example.com \
  --backup-repo s3:https://<s3 endpoint>/<bucket>/flotila \
  --backup-access-key <S3 key ID> --backup-secret-key-file /root/s3.secret
```

Without backups for now:

```sh
curl -fsSL https://flotila.dev/bootstrap.sh \
  | sudo sh -s -- --domain admin.example.com --email you@example.com
```

Add `--apps-domain apps.example.com` (and a DNS record
`*.apps.example.com` → the server) if you want every app to get a URL of
its own without DNS work: see [the apps domain](/guide/domains#the-apps-domain).
`--domain` is where the UI will live, `--email` the contact Let's Encrypt
uses for certificate notices, `--backup-repo` the restic repository (it is
created, with a new generated password, when there is none at that
address; `--backup-region` sets the S3 region if your provider needs one).

First the script checks the server, **before it installs anything**:
memory, CPU, disk, ports 80 and 443, the DNS of `--domain`, outbound HTTPS
to what it downloads, and the clock. Then it installs Docker, Nomad and
Consul (pinned versions), creates the cluster's certificate authorities,
turns on ACLs, mTLS and a host firewall, installs flotila's latest release
and makes the server an edge node. It talks as it goes:

```
==> no private address on this host: single-node mode (--single-node)
==> single node: Nomad and Consul on 10.250.0.1 (flotila0, reachable from this host only), public address 203.0.113.10
==> preflight: checking this server before installing
  ok    network: no private address, single node (Nomad and Consul on 10.250.0.1, a dummy interface)
  ok    memory: 7940 MB (4268 MB for apps and databases; Nomad, Consul and Docker 888 MB, platform jobs 2784 MB)
  ok    CPU: 9600 MHz (7250 MHz for apps)
  ok    disk: 38211 MB free (23139 MB for apps and databases)
  ok    ports 80 and 443 are free
  ok    DNS: admin.example.com -> 203.0.113.10
  ok    outbound HTTPS: download.docker.com apt.releases.hashicorp.com github.com ghcr.io registry-1.docker.io
  ok    clock: synchronized (0 s off)
==> installing Docker
==> installing Nomad and Consul
==> Docker pulls build images from 10.250.0.1:5000 (private network, plain HTTP)
==> downloading flotila v0.24.0
==> creating the cluster CAs and agent certificates (10 years)
==> firewall: open tcp 22 80 443 10000:10999; cluster from flotila0
==> (re)starting consul
==> (re)starting nomad
==> bootstrapping Nomad ACL
==> installing flotila (ghcr.io/pipozzz/flotila:0.24.0)
==> waiting for flotila (pulls images)
==> waiting for the build registry (10.250.0.1:5000)
```

The last step waits while the images download, typically a minute or two.
Then it ends with a summary of where to go and what is left (your
versions, numbers and addresses will differ):

```
flotila is installed (Nomad 2.1.1, Consul 2.1.1) on one server.

  Open      https://admin.example.com
            (the certificate comes from Let's Encrypt within a minute of DNS pointing here)
  Sign in   make your admin account with this link (works once, for 24 hours;
            whoever opens it first is the admin):
            https://admin.example.com/invite/Zk3…
  CLI       flotila login https://admin.example.com

Health (flotila doctor):
  WARN  Raft quorum: 1 server(s): losing one stops all changes (expected with one server)
  WARN  Edge nodes: one edge node: it is a single point of failure for every domain (expected with one server)
  14 ok, 2 warning(s), 0 failure(s); some settle in a few minutes (certificates, metrics): flotila doctor, or the Health card on the Cluster page

Still to set up:
  - Alerts: a notification channel (Notifications page: email, Slack, ...), or nobody hears of a failure
  (backups: to s3:https://<s3 endpoint>/<bucket>/flotila (Raft snapshots hourly))
  A new backup repository password was generated: copy /etc/flotila/backup.env off this cluster (a restore needs it).

Nomad management token: /etc/flotila/nomad-management.token
  export NOMAD_TOKEN=$(sudo cat /etc/flotila/nomad-management.token)
...
One server: Nomad and Consul listen on 10.250.0.1 (flotila0), only this host reaches them.
To add nodes later: give it a private network (provider's or WireGuard), run this again
with --private-ip <its address there>, then --join-command.
```

The two warnings are what one server means: no spare for Nomad's Raft and
for the edge (see [Make it production-ready](#make-it-production-ready)).
Git builds need nothing more: the build registry runs on the server's
private address (`10.250.0.1:5000`), where builds push and Docker pulls
(more: [The build registry](/guide/builds#the-build-registry);
`--no-registry` would have left it out).

::: warning Copy backup.env now
With a generated password, `/etc/flotila/backup.env` holds the only copy
of the key to every backup. Copy it to a password manager or another
machine before you go on: a [restore](/guide/disaster-recovery) needs it.
:::

Without `--backup-repo` the summary shows a boxed **NO BACKUPS** warning
and the backups health check fails instead. Nothing is lost by waiting:
set the repository later on the **System** page (**Set up the backup
repository**: the address, *Generate one for a new repository*, the S3
key and secret, **Save and test**), or run the bootstrap command again
with `--backup-repo`. Running the script again is always safe; it only
changes what differs.

## 3. Sign in and make yourself an admin

Open the link from the summary. The first request can take a few seconds
while the edge gets its certificate.

1. Pick a username and a password (at least 10 characters) and **Create
   account**. You are signed in with it, and everything you do is recorded
   under your name in the audit log. The link works once, for 24 hours;
   running bootstrap.sh again prints a new one.
2. You land on the **Setup** page. In its first step, add a second factor: an authenticator app (scan the
   QR code, keep the recovery codes) or a passkey. An admin account
   without one is the most common way a platform gets taken over.

Without the link, the sign-in page of a new cluster takes the **install
token** (`sudo cat /etc/flotila/flotila-token` on the server), and the
Setup page makes the account. Keep that token in a safe place: it is the
cluster's master key. Once your admin account works, consider limiting it to
emergencies (**Users** → **Hardening** → *Break-glass only*): see
[Hardening](/guide/hardening#the-root-token).

### First-run setup

The Setup page (Admin → **Setup** in the sidebar, or search for it with
⌘K) lists seven steps in two groups; each one can be done now, done later
elsewhere, or skipped with **Skip for now** (and **Undo skip**).

**Get started**: your admin account, then **Deploy your first app** right
away. The step creates a project for it (a name and its environments; with
projects already there, you pick the project and environment), shows
whether the cluster has an [apps domain](/guide/domains#the-apps-domain)
(the app then gets an address under it at once) or lets you set one in
place, and sends you to **Pick a template** or **Deploy an image**.

**Make it production-ready**: backups, alerts, builds from git and app
addresses, best done before real users arrive. The Build registry step
installs the registry in place when the cluster has none (**Install the
build registry**: a domain, under the apps domain by default, then the job,
then a wait until it runs).

| Step | Done when | Here or elsewhere |
|---|---|---|
| Admin account | an admin account exists | Users |
| Deploy your first app | an app the admin sees exists | a template, an environment's **New app**, `flotila init` |
| Backup repository | the primary repository is set | System, `bootstrap.sh --backup-repo` |
| Notification channel | a channel exists (Slack, Discord, Teams, Mattermost, Google Chat or a webhook here; every kind on Notifications) | Notifications |
| Build registry | builds have a registry to push to (bootstrap.sh installs one unless `--no-registry`) | here, the app form, Components |
| Apps domain | the cluster has an [apps domain](/guide/domains#the-apps-domain): web apps without a domain get `<name>-<env>-<project>.<apps domain>`; the step shows the DNS record to create and checks it | Edge, `bootstrap.sh --apps-domain` |
| Official templates | the cluster has the [official template registry](/guide/templates#the-official-registry): new clusters have it from the start, older ones add it here; removing it skips the step | here, Templates |

Whether a step is done is read from the cluster each time, so work done
on another page, with the CLI or by another admin counts. Until every
step is done or skipped, the **Overview** shows a **Setup checklist**
(titled **Make it production-ready** once the first app is there) next
to what the [health checks](/guide/cluster#health-checks) find; **Hide**
takes it away for good (the Setup page stays in search). An empty
Overview offers **Deploy your first app**, a template and the CLI instead
of empty counters.

Now choose your path: [the UI](#_4a-deploy-from-the-ui) or
[the command line](#_4b-deploy-from-the-command-line).

## 4a. Deploy from the UI

### A project

On **Overview**, click **New project**. Name it `hello`; it comes with
two environments, `production` and `staging` (keep them, or remove
`staging` with its ×). **Create project** opens the `production`
environment, which says it is empty.

### A database

Click the **Database or service** card of the empty environment (later:
*New add-on* in the **⋯** menu at the top of the environment).

- **Engine**: Postgres (the default), **Name**: `db`. Leave the version
  (`17-alpine`) and memory as they are.
- **Backups**: leave **Back up** on (a dump every night at 03:00 UTC, 14
  days kept). Without a backup repository the form warns you that the
  backups will fail until one is set on the **System** page.

**Create database**. The environment now shows `db` starting; within a
minute it runs. Its page has a **Show credentials** button, a SQL
**Console** tab and, once a backup ran, its snapshots on **Backups**.
Do not wait for 03:00: **Back up now** on the Overview's Backups card
takes one at once. A backup you never restored is a hope, not a backup:
switch on **Restore drill** in the database's settings, and **Run drill
now** under **Backups** restores the newest snapshot into a throwaway
copy, runs a check against it and records the result.

### The app

Back in the environment, click **New app**.

1. **Name**: `web`. The hint under it shows its address,
   `hello--production--web`.
2. **Deploy from**: **Git repository**. **Repository**:
   `https://github.com/<you>/hello`, **Branch or tag**: `main`,
   **Builder**: Auto (it finds no Dockerfile and uses Railpack).
3. **Services**: there is one web service named `web` on port 8080 with 2
   instances. Keep the port: the app reads `$PORT`, which flotila sets to
   it. In **Domains** type `hello.example.com` and press Enter. With an
   [apps domain](/guide/domains#the-apps-domain) the field already holds
   `web-production-hello.apps.example.com`, which works without a DNS
   record of its own; keep it, replace it, or add yours next to it.
4. **Add-ons**: switch on **Link db**. The variable name
   next to it is `DATABASE_URL`, which is what `server.js` reads.

The bar at the bottom says *Saving starts a build, then deploys it*.
Click **Create and deploy**.

### Watch it build and go live

flotila opens the app's **Builds** tab: the first build is running (its
spinner turns), and clicking it shows the log as it is written. You will see Railpack detect Node (`flotila: builder railpack`),
install dependencies and push the image. A first build takes a minute or
two; later ones reuse the
[build cache](/guide/builds#build-cache) and are much faster.

When the build succeeds it gets the **live** badge and flotila rolls the
image out: the two instances start, pass their health check (an HTTP GET
on `/`) and join the edge. Open
[https://hello.example.com](https://hello.example.com):

```
Hello from flotila!
PostgreSQL 17.x on x86_64-pc-linux-musl, compiled by gcc ...
```

That is your app, on its own certificate, talking to its own database.
The **Logs** tab streams the instances' output (also what a crashed one
wrote last) and **Shell** opens a
terminal inside one.

::: info Something went wrong?
If a deploy fails, the app's page says why in one line above the tabs
(no room on the node, image pull, crash, health check) with a hint and
the last log lines. See [Troubleshooting](#troubleshooting) below.
:::

Continue with [5. Push a change](#_5-push-a-change).

## 4b. Deploy from the command line

### Install the CLI

On your own machine (Linux or macOS, amd64 or arm64):

```sh
curl -fsSL https://flotila.dev/cli.sh | sh
```

It downloads the `flotila` binary of the latest release from GitHub,
checks it against the release's `SHA256SUMS` and puts it in
`/usr/local/bin` (with sudo when needed; `FLOTILA_BIN_DIR=~/.local/bin`
picks another directory, `FLOTILA_VERSION=v0.23.0` another release). Or
download it from the [releases](https://github.com/pipozzz/flotila/releases)
yourself.

### Sign in

```sh
flotila login https://admin.example.com
```

```
Your code: BCDF-GHJK
Approve the login in the browser that just opened (check that it shows BCDF-GHJK), or open:
  https://admin.example.com/#/cli-auth?code=BCDF-GHJK
Waiting for approval (Ctrl-C to stop)…
Signed in to https://admin.example.com as alice (admin).
```

In the browser (signed in as your user, step 3) check that the code
matches and click **Approve**: the CLI gets its own API token, `cli@<your
computer>`, for 90 days ([browser login](/guide/cli#browser-login); on a
server without a browser add `-no-browser` and open the link elsewhere).

### Set up the app

In your checkout of the repository:

```sh
cd hello
flotila init -p hello -n web -domain hello.example.com
```

`init` looks at the directory: `package.json` makes it a Node app on port
3000, and `DATABASE_URL` in `.env.example` means it wants Postgres. It
asks two questions (Enter takes the default in brackets):

```
Detected: node (port 3000; a postgres database: DATABASE_URL in .env.example)
Environment [production]:
Create a postgres database and link it? (y/n) [y]:
Wrote flotila.yaml
Added .flotila/ to .gitignore
Created project hello with environment production
Created postgres database hello--production--db (linked as DATABASE_URL)
Created app hello--production--web from https://github.com/<you>/hello (main); build 20261222-101500-a1b2c3 started
A private repository needs a token or a GitHub/GitLab connection (app settings); later pushes build when its webhook points at the app.
URL: https://hello.example.com (point its DNS at the edge)
Linked this directory to hello/production/web (/home/you/hello/.flotila/link): commands here need no -a.
```

Without `-domain`, and when the cluster has an [apps
domain](/guide/domains#the-apps-domain), `init` offers
`web-production-hello.apps.example.com` and the URL works at once.
It also linked the directory to the app (`.flotila/link`, ignored by git):
commands run here need no `-a hello/production/web`
([link](/guide/cli#link-a-directory)).

It wrote `flotila.yaml`, the project as code: commit it, and
`flotila plan` / `flotila apply` keep the cluster in line with it from
now on ([Projects as code](/guide/as-code)). The database `init` creates
has no backups yet: turn them on in the database's settings in the UI
(**Back up**) or add `backup:` to it in `flotila.yaml`
([Databases](/guide/databases)).

### Watch it go live

```sh
flotila apps -p hello
```

```
APP                   STATE           INSTANCES  IMAGE  DOMAINS
hello/production/web  awaiting build  0/2               hello.example.com
```

A minute or two later the build has finished and the app runs:

```
APP                   STATE    INSTANCES  IMAGE                                                          DOMAINS
hello/production/web  running  2/2        10.250.0.1:5000/hello--production--web:20261222-101500-a1b2c3  hello.example.com
```

```sh
flotila status -a hello/production/web     # instances, health, node
flotila logs -a hello/production/web -f    # follow the output (Ctrl-C to stop)
curl https://hello.example.com
```

```
Hello from flotila!
PostgreSQL 17.x on x86_64-pc-linux-musl, compiled by gcc ...
```

Ask the database something from your terminal, read-only:

```sh
flotila addon query hello/production/db "select now()"
```

And `flotila open hello/production/web` opens the app's page in the UI.
Prefer to stay in the terminal? [`flotila ui`](/guide/cli#terminal-ui)
shows the app and its database live, with logs, a shell, deploy and
rollback by key.

## 5. Push a change

Every app built from git has a webhook: a push to its branch builds that
commit and deploys it.

1. On the app's **Overview**, the source card shows the **Webhook** URL
   (`https://admin.example.com/hooks/hello--production--web`) and a
   **Secret**.
2. On GitHub: the repository's **Settings** → **Webhooks** → **Add
   webhook**. Paste the URL, content type `application/json`, the secret,
   and *Just the push event*.

(With a [GitHub App connection](/guide/github) instead, flotila adds the
webhook itself, shows commit statuses, and works with private
repositories. [GitLab, Gitea and Forgejo](/guide/gitlab) have the same.)

Now change the greeting in `server.js`, commit and push:

```sh
git commit -am "Say hello differently" && git push
```

A new build appears on the **Builds** tab within seconds. When it is
live, the edge has already moved traffic to the new instances: flotila
starts them next to the old ones and stops the old ones only once the new
ones pass their health check, so the site never goes down. Reload
`https://hello.example.com` to see the new text.

From the CLI, the same without a push (it builds the head of the branch)
and waiting for the result:

```sh
flotila deploy -a hello/production/web -wait
```

```
Build 20261222-102340-d4e5f6 started
Build 20261222-102340-d4e5f6: waiting.......: succeeded
Rollout: waiting....: version 2 is live
```

Changed your mind? `flotila rollback -a hello/production/web` deploys the
previous build again, and so does **Deploy** next to an older build on
the Builds tab. The **Deploys** tab lists every deploy with what changed.

## Make it production-ready

You now have a working platform on one server. Before real users depend
on it (the full list, with sizing and what each layout survives, is in
[Running in production](/guide/production)):

- **Three servers.** One server is a fine start, but when it is down
  everything is. To grow, give it a private network (the provider's, or
  WireGuard), run bootstrap again with `--private-ip <its address there>`,
  then `--join-command` prints the command for the next machines
  ([Growing past one server](/guide/install#growing-past-one-server)).
  The next two join as Nomad and Consul servers, so the cluster survives
  losing any one of them, and every node is an edge too. Point your DNS at
  all of them, or let [edge DNS](/guide/edge#edge-dns) keep a name on the
  healthy ones. Later nodes join as clients
  ([Cluster](/guide/cluster#add-a-node)).
- **Backups you have tested.** With the backup repository set, turn on a
  [restore drill](/guide/database-backups#restore-drills) for each important
  database, and read [Disaster recovery](/guide/disaster-recovery): keep
  `/etc/flotila/backup.env` (the repository's password) outside the
  cluster.
- **The registry on S3**, so images survive the loss of a node
  (**Components** → **Build registry** → **Storage and login**).
- **Alerts.** Add a channel (Slack, email, PagerDuty, ...) under
  **Notifications**: flotila tells you when a node, a service or a backup
  fails ([Notifications](/guide/notifications)).
- **Two-factor sign-in** for every admin, and users with the smallest
  role they need ([Users and sign-in](/guide/sign-in)).
- **A health check of the platform**: `flotila doctor` (or the Health
  card on the **Cluster** page) checks Raft, nodes, disks, clocks, the
  edge, certificates, backups and more. On one server it warns that Raft
  and the edge have no spare: the cure is the first point of this list.

## Troubleshooting

### The preflight failed

bootstrap checks the server before it installs anything, and stops with
`preflight: N check(s) failed, nothing installed`. Each `FAIL` line comes
with a `fix:` line under it; the usual ones:

| Check | Fix |
|---|---|
| `memory: ... nothing left for apps` | a server with 4 GB or more, or leave out central logs and the autoscaler: `sudo env CENTRAL_LOGS=false APP_AUTOSCALING=false sh -s -- ...` ([sizes](/guide/install#what-it-needs)) |
| `disk: ... MB free, the platform needs ...` | a larger disk, or a smaller logs store: `sudo env LOGS_MAX_DISK_MB=2000 sh -s -- ...` |
| `ports 80/443 are in use` | another web server runs: `systemctl disable --now nginx apache2 caddy` |
| `outbound HTTPS fails to: ...` | the server must reach Docker's and HashiCorp's package repositories, GitHub, ghcr.io and Docker Hub on port 443 |
| `clock: ... s off` | `timedatectl set-ntp true` (or install chrony), then check `date -u` |

`--preflight` runs only the checks (to try a server before you commit to
it); `--skip-preflight` turns failures into warnings when you know better.
`DNS: admin.example.com does not resolve yet` is only a warning: the
certificate is issued as soon as the record points at the server.

### Several private addresses

`several private addresses, pick one with --private-ip (or
--single-node)` (a private network and a VPN, for example): add
`--private-ip` with the address other nodes will reach this one on, or
`--single-node` to keep everything on this server.

### The UI does not load, or shows a certificate warning

- Check that `admin.example.com` resolves to the server's public address
  (`dig +short admin.example.com`) and that ports 80 and 443 are open in
  the cloud's firewall. Let's Encrypt must reach the server on port 80.
- If bootstrap ended with `warning: flotila is not healthy yet`, look at
  the control plane on the server:
  `export NOMAD_TOKEN=$(sudo cat /etc/flotila/nomad-management.token)`,
  then `nomad job status flotila`.
- Experimenting and reinstalling often? Add `--acme-staging` so you do not
  hit Let's Encrypt's rate limits (browsers will not trust those
  certificates; `--acme-production` switches back).
- Once you can sign in, the **Edge** page lists every domain's
  certificate and the errors Caddy reported for it.

### Saving the app: "builds are off: no build registry"

The cluster has no build registry: bootstrap.sh ran with `--no-registry`,
on a public `--private-ip`, or by an older release. An admin installs it
from the app form itself: **Install the build registry** above the
repository fields asks for its domain (`registry.<apps domain>` when the
cluster has an apps domain, which its DNS record covers), installs the job
and waits until it runs. The same button is in Setup's Build registry
step; the **Components** page (**Build registry** → **Storage and login**,
then **Install**) has every setting, or run the bootstrap command again
with `--registry`.

### The build does not start, or the deploy says "No room"

A build reserves 1 CPU and 2 GB of memory; with the platform, the
database and the app's instances a small server can be full. The
**Cluster** page shows each node's free memory. Use a larger server, add
a node, or lower the app's instances or memory in its settings.

### The build fails

Open it on the **Builds** tab: the log ends with the error. Usual causes:
a private repository (add a read-only token in the app's settings, or use
a [GitHub connection](/guide/github)), a lock file that does not match
`package.json`, or a stack Railpack does not recognize (add a `Dockerfile`
or a `railpack.json`).

### The deploy fails on the health check

The app must listen on `0.0.0.0` (not `127.0.0.1`) on the port in `$PORT`
and answer `GET /` with a 2xx status within the start timeout. Our
example answers 500 while it cannot reach the database, so a broken link
shows up here too. Change the path or type of the check under the
service's **Health check**
([Health checks](/guide/concepts#health-checks)), and see
[Why a deploy failed](/guide/concepts#why-a-deploy-failed) for every
cause flotila explains.

### Pushes do not build

On GitHub, the webhook's **Recent Deliveries** show what flotila
answered. The content type must be `application/json` and the secret must
match; only pushes to the app's branch build.

### No backups

A red **No backups** banner in the UI, a failing `Backups` health check
or backup jobs that fail with `no backup repository is configured`: the
cluster has no backup repository yet. Set it on the **System** page
(**Backup repository**; **Save and test** checks it at once), or run the
command from [step 2](#_2-bootstrap-the-server) again with
`--backup-repo`: it adds it and keeps everything else
([The backup repository](/guide/database-backups#the-backup-repository)).

## What next

- [A 15-minute tour](/guide/tour): deploy flotila's demo app and watch a
  canary, a rollback, traces, autoscaling, alerts and an SLO at work.
- [Projects, environments, services](/guide/concepts): the model behind
  everything above, workers and cron jobs, volumes and quotas.
- [Databases](/guide/databases): replicas, point-in-time recovery, query
  insights, restore and clone.
- [Pull request previews](/guide/previews): a copy of the app for every
  pull request, with its own URL and data.
- [Edge, TLS & DNS](/guide/edge): wildcard certificates, redirects, rate
  limits, a WAF, sign-in in front of an app.
- [Env groups and references](/guide/env): shared settings and secrets.
- [Canary and blue-green](/guide/canary) and
  [deploy verification](/guide/verification): safer rollouts.
- [Central logs](/guide/logs), [metrics history](/guide/ui) and
  [uptime checks](/guide/uptime): see what runs.
- [Command line](/guide/cli) and [Projects as code](/guide/as-code):
  everything in this tutorial, scripted.
- [Templates](/guide/templates): Ghost, n8n, Plausible, Umami and more in
  one click.
