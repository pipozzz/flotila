# Running in production

You can run real workloads on flotila. This page is about doing that
without surprises: how big the machines should be, which layout survives
what, what to check before launch day, how to watch flotila itself and how
to upgrade it.

## What you get, and what can go wrong

**What you get.** Apps keep serving when the control plane is down: the
edge routes from the Consul catalog and Nomad restarts and reschedules
instances on its own. With three servers the cluster survives losing any
one machine: in the [HA tests](https://github.com/pipozzz/flotila/blob/main/test/ha/README.md)
a new Raft leader took over in 3 seconds and the dead node's instances
ran elsewhere 35 seconds later, while the surviving edge kept answering.
All of flotila's own state is in Nomad, and an hourly snapshot of it plus
your database backups rebuild a lost cluster from nothing
([Disaster recovery](/guide/disaster-recovery)).

**What can go wrong**, and the section that deals with it:

| Risk | What happens | Fix |
|---|---|---|
| No backup repository | databases and volumes are not backed up, and losing the servers loses flotila's state | [checklist](#pre-launch-checklist): a repository and a restore drill |
| One server | when it is down, everything is down; Raft has no spare | [topologies](#topologies): three servers |
| A database's node dies | a database's data lives on one node's disk: it is down until the node returns or you restore it | replicas with automatic failover for the important ones |
| The build registry on a node's disk (bootstrap.sh's default) | images are lost with that node, and apps cannot be rescheduled to a node that never pulled them | [the registry freed from its machine](/guide/builds#surviving-a-machine-failure) |
| The cluster is full | Nomad places by reservations: a deploy, a build or a backup waits with "No room" | [sizing](#sizing) with headroom |
| Nobody is told | a node or a backup fails silently | [monitoring](#monitoring-flotila-itself): a channel, on-call, an outside check |

## Sizing

Nomad places work by what it **reserves**, not by what it uses: a service
with `memory_mb: 256` takes 256 MB of a node whether it uses 40 or 250.
So size the cluster by adding up reservations. These are the platform's,
from the job files in `deploy/jobs` and the jobs flotila renders:

| Part | Runs | CPU (MHz) | Memory | Disk |
|---|---|---|---|---|
| OS, Docker, Nomad, Consul (Nomad's `reserved`, set by bootstrap.sh) | every node | 500 on a server, 250 on a client | 640 MB + 1/32 of RAM on a server, 384 MB + 1/32 on a client | about 3 GB for packages and images |
| Control plane (`flotila`) | 2 replicas, spread over nodes | 2 × 200 | 2 × 128 MB | |
| Edge: Caddy + uptime probe (`flotila-edge`) | every edge node | 300 + 50 | 384 + 32 MB | |
| Log collector (`flotila-log-collector`) | every node | 100 | 128 MB | |
| Central logs (`flotila-logs`) | one node | 300 | 512 MB | 8.5 GB (`LOGS_MAX_DISK_MB` 8000 + 500), 7 days |
| Autoscaler + Prometheus (`flotila-autoscaler`) | one node | 200 + 100 | 384 + 64 MB | 1.5 GB, 15 days of metrics history |
| Raft snapshot (`flotila-snapshot`) | hourly at :15, while it runs | 300 | 320 MB (up to 512) | |
| Database or app backup | per schedule, while it runs | 200 | 256 MB (up to 512) | |
| Git build | per build, while it runs | 1000 | 2 GB; what the emptiest node has free, at least 256 MB, where that is less | |
| Build registry (`flotila-registry`, zot) | the first node, unless `--no-registry` | 300 | 384 MB | 2 GB without S3 (grows with your builds) |
| Image scan (Trivy) | while it runs | 500 | 384 MB (up to 1 GB) | |
| Tracing (opt-in): store + collector on every node | | 300 + 100 per node | 512 MB + 128 MB per node | 4.5 GB |
| Profiling (opt-in) | one node | 300 | 768 MB | 4.5 GB |

A default install reserves **2.1 GB** on its first node before any app
(control plane, edge, collector, central logs, autoscaler and the build
registry), **2.4 GB** with backups (a snapshot running). bootstrap.sh's
preflight prints the same sum for your server. Every further edge node
adds 544 MB (edge + collector), a node without the edge 128 MB. On small
servers `CENTRAL_LOGS=false APP_AUTOSCALING=false` leave out 1.1 GB and
`--no-registry` another 384 MB (then no git builds)
([What it needs](/guide/install#what-it-needs)).

### Headroom per app

Then add your apps. The defaults, so you can count before you tune:

| What | Default reservation | Extra while it changes |
|---|---|---|
| A service (web or worker) | 200 MHz, 256 MB per instance; 2 instances unless you set `count` (1 with volumes) | +1 instance during a deploy (it starts the new one first); blue-green doubles it; a service with volumes stops the old one first, no extra |
| Postgres, MariaDB | 500 MHz, 512 MB | a backup +256 MB; a restore drill runs a copy of it for a few minutes |
| MySQL | 500 MHz, 768 MB | the same |
| MongoDB, Qdrant | 500 MHz, 1 GB | the same |
| Redis, Valkey | 500 MHz, 256 MB | the same |
| ClickHouse | 500 MHz, 1.5 GB | the same |
| A git build | | 1000 MHz, 2 GB (less on a small node) for each build running at once |

An example: a shop with a web service (2 × 256 MB), a worker with `count: 1` (256 MB),
Postgres (512 MB) and Redis (256 MB) reserves 1.5 GB, and briefly 2 GB
more while it builds and 256 MB while it backs up.

**Plan for N+1.** With three nodes, everything must still fit on two:
otherwise losing a node is survived on paper only, and the instances it
ran wait for room. Three 8 GB servers leave about 18 GB for apps; two of
them about 11 GB. Keep apps under that, minus 3 GB for a build and a
backup running at the same time, and you can lose a node at peak.

The **Cluster** page shows each node's reserved and free memory, and
[right-sizing](/guide/rightsizing) compares reservations with 7 or 14
days of real use, so you can shrink what is oversized. Services that
need to burst can use [`memory_max_mb`](/guide/concepts#memory-above-the-reservation).

## Topologies

| Layout | Survives | Does not survive |
|---|---|---|
| **1 node** | an app instance or a control-plane replica crashing (both restart) | the node: everything stops until it is back or [rebuilt from backups](/guide/disaster-recovery) |
| **3 servers** (each a server, client and edge) | any one node; quorum lost (2 of 3 down): apps keep serving (databases with [automatic failover](/guide/database-replicas#automatic-failover) stop after 40 s until it is back), admin reads work, writes answer 503 until a second server is back | two nodes for changes; a database on a lost node without a replica |
| **3 servers + clients** | the same, plus any number of clients when the rest has room | as above |
| **Dedicated edge nodes** | the same; an app node failing never takes an edge with it, and a traffic spike at the edge never starves apps | |

### 1 node

The [tutorial](/guide/getting-started) and
[One server](/guide/install#one-server) set this up. Good for staging,
side projects and a first production app whose owner accepts downtime.
`flotila doctor` warns about Raft quorum and the single edge: that is
expected. Have the backup repository from day one: it is what turns
"the server died" from a disaster into an afternoon.

### 3 servers

The smallest layout that survives losing a machine. Give the first node a
private network, then join two more ([A cluster](/guide/install#a-cluster)):

```sh
# on the first node: a join command valid 24 h
curl -fsSL https://flotila.dev/bootstrap.sh | sudo sh -s -- --join-command
```

Nodes 2 and 3 join as Nomad and Consul servers, and every node is an
edge. Point the domains at all three, or let
[edge DNS](/guide/edge#edge-dns) keep the A records on the healthy ones.

What the HA tests measured (the
[results table](https://github.com/pipozzz/flotila/blob/main/test/ha/README.md)):

- **The Raft leader's node killed** (with an edge, a control-plane replica
  and two of three app instances on it): a new leader in 3 s, the node
  marked down and its instances rescheduled in 35 s, the surviving edge
  answered 83 of 84 requests.
- **Two of three nodes dead**: apps answered every request; the admin UI
  read from the remaining server (stale reads), writes answered 503 with
  `Retry-After`. Back to two: healthy in 5 s with no manual steps.
- **A rolling control-plane update**: 150 of 150 admin API requests
  answered.
- **Postgres automatic failover**: the primary's node killed, the replica
  promoted at about 75 s without a committed row lost.
- **MySQL and MariaDB automatic failover** (`after_seconds: 30`): the
  primary's machine crashed three times under writes from every node; a new
  primary took writes after about 95 s and no acknowledged write was lost.

Databases are the exception: each lives on one node's volume. For the
ones that matter, add [replicas](/guide/database-replicas#postgres-replicas) with
[automatic failover](/guide/database-replicas#automatic-failover); the rest come
back with their node or from their last backup. Central logs and the
metrics history also live on one node each: if it is lost, they start
again empty on another.

### 3 servers + clients

More capacity without more Raft members: further nodes join as clients
(**Cluster → Add node**, or a join command from `--join-command`). Keep
three servers; five only for a large cluster. Use node pools to keep
heavy work off the servers:

```sh
# on the first node: a join command for a client of the pool "apps"
curl -fsSL https://flotila.dev/bootstrap.sh | sudo sh -s -- --join-command --node-pool apps
```

and give the apps' services `placement: {pool: apps}`
([Placement](/guide/placement)). Databases take a pool the same way, once,
when they are created. [Cluster autoscaling](/guide/autoscaling) can add
and remove clients on Hetzner Cloud.

### Dedicated edge nodes

The edge runs on every node with `flotila_edge=true`; only those face the
internet on 80 and 443 (and 10000-10999 for TCP and UDP services). For
larger setups make a few small nodes the edge and nothing else:

- join app nodes with `--no-edge` (or untick the edge under
  **Cluster → Add node**), and run bootstrap.sh again with `--no-edge` on
  servers that should stop being edges;
- keep the edge nodes in the `default` pool (the edge job runs there) and
  move apps to their own pool as above, so the edge nodes stay lean;
- two edge nodes at least, behind edge DNS, a floating IP or your load
  balancer ([Behind a CDN or load balancer](/guide/edge#behind-a-cdn-or-load-balancer)).

## Pre-launch checklist

Work through it once, top to bottom, before real users arrive. Some
items are steps of the **Setup** page you met at the first sign-in (admin
account, backup repository, notification channel, build registry;
[First-run setup](/guide/getting-started#first-run-setup)): anything you
skipped there is due now.

- **Your own admin account with a second factor**, not the install token
  (Setup → Admin account, or **Users**).
- **A backup repository** at another provider than the servers
  (**System** page, or `bootstrap.sh --backup-repo`), and
  `/etc/flotila/backup.env` copied to a password manager
  ([The backup repository](/guide/database-backups#the-backup-repository)).
- **A restore drill** on every database that matters
  (`backup.drill` with a schedule, weekly for example; [Restore drills](/guide/database-backups#restore-drills)),
  and one [disaster recovery](/guide/disaster-recovery) rehearsal on spare
  machines. A backup you have never restored is a hope.
- **A third server** (or a deliberate decision to live with one).
- **A build registry that [survives a machine
  failure](/guide/builds#surviving-a-machine-failure)** (**Components →
  Build registry → Storage and login**), if you build from git:
  bootstrap.sh binds it to the first node and its disk.
- **An alert channel** under **Notifications** (Slack, email,
  PagerDuty, Opsgenie, ...) with [what to route](#what-to-route), and
  [on-call](/guide/notifications#on-call-and-escalation) with an
  escalation policy if someone must wake up.
- **Two-factor policy** on for admins and deployers (**Users →
  Two-factor policy**; [Two-factor policy](/guide/sign-in#two-factor-policy)).
- **The [Hardening](/guide/hardening#checklist) checklist** worked
  through: the root token break-glass only, the admin UI limited to your
  addresses ([below](#admin-exposure)), what may travel in plain text on
  the private network.
- **Session policy and rate limits** set (**Users → Session policy**,
  **Users → Rate limits**).
- **`flotila doctor` green**, or every warning understood:

```sh
flotila doctor -q     # only what is not ok; exit 0 ok, 1 warning, 2 failure
```

### Admin exposure

The admin UI and API are served by the edge on the `--domain` you
installed with, so they face the internet like your apps. Every request
needs a session or a token, but that page is the keys to every app. Cut
down what an attacker can do with it:

- **The install token** (`/etc/flotila/flotila-token`) is the root
  credential: it skips 2FA, scopes and rate limits and never expires. Use
  it once on the Setup page to create your admin account, keep it in a
  password manager, and switch it to
  [break-glass only](/guide/hardening#break-glass-only) (**Users →
  Hardening**): then every use needs a reason and sends
  `root_token_used`. [Rotate it](/guide/hardening#rotating-it) with
  `bootstrap.sh --rotate-token` after anyone who knew it leaves.
- **The admin UI** can answer only your addresses (an office, a VPN, a
  bastion) or the private network: **Users → Hardening**, or
  `bootstrap.sh --admin-allow 203.0.113.7,198.51.100.0/24` (`private`,
  `off`). Everyone else gets `403`; hooks, heartbeats, badges, status
  pages and `/healthz` stay open
  ([Admin UI access](/guide/hardening#admin-ui-access)).
- **People** sign in with passwords + 2FA or passkeys, or through
  [single sign-on](/guide/sign-in#two-factor-and-single-sign-on); give each
  the smallest role, per project where you can
  ([Roles in projects and teams](/guide/sign-in#roles-in-projects-and-teams)).
  Admin rights on demand: [just-in-time access](/guide/access).
- **Sessions** end after an idle timeout and a lifetime
  ([Session policy](/guide/sign-in#session-policy): for example 30 minutes
  idle, 8 hours at most).
- **API tokens** can expire and carry [scopes](/guide/sign-in#token-scopes) and
  an [IP allowlist](/guide/sign-in#token-ip-allowlists): CI gets
  `deploy` for its project from its runners' addresses, or no stored
  token at all with [keyless CI deploys](/guide/ci).
- **Rate limits** are on by default (1200 reads, 300 writes a minute per
  credential; [Rate limits](/guide/sign-in#rate-limits)); failed sign-ins
  are limited per address, and the fifth failure on an account within
  15 minutes sends `auth_failures`.
- **The edge** can block known attackers with
  [CrowdSec](/guide/edge#crowdsec).

[Hardening](/guide/hardening) goes deeper: the root token, the admin
allowlist without locking yourself out, and what travels in plain text
on the cluster's private network.
The [security model](/reference/security-model) says who is trusted with
what, what an attacker can do from each position, and the known limits,
with its own [hardening checklist](/reference/security-model#hardening-checklist).

## Monitoring flotila itself

flotila watches your apps. Three things watch flotila.

**1. Health checks.** The platform checks (Raft, versions, nodes, disks,
clocks, edge, certificates, backups, drills, volumes, transaction ID
wraparound, components, platform jobs, registry, token, admins' 2FA,
schema) run every hour, and a check that turns to fail sends
`health_check_failed`. That event is **not** subscribed by default: tick
it on your channel. On demand: `flotila doctor`, the **Health** card on
the **Cluster** page, or `GET /api/health/checks`
([Health checks](/guide/cluster#health-checks)).

**2. Metrics.** Each control-plane replica serves `GET /metrics` in the
Prometheus format: requests by route and status, latency, background
loops, leases, webhooks, rate limiting, the schema and read-only mode
([Control plane metrics](/guide/cluster#control-plane-metrics)). The
autoscaler's Prometheus already scrapes it. From your own Prometheus,
with the scrape token:

```sh
METRICS_TOKEN=$(nomad var get -item token flotila/metrics-token)   # or your own FLOTILA_METRICS_TOKEN in nomad/jobs/flotila
curl -H "Authorization: Bearer $METRICS_TOKEN" https://admin.example.com/metrics
```

With an [admin allowlist](/guide/hardening#admin-ui-access), `/metrics`
answers only the allowed addresses: scrape from one of them. Worth an
alert there: `flotila_read_only == 1`, a rise in
`flotila_http_requests_total{code=~"5.."}`, a loop whose
`flotila_loop_last_run_timestamp_seconds` stops moving.

**3. Something outside.** Alerts are sent by the control plane, so a dead
cluster cannot tell you it is dead. Point an outside monitor (another
provider's uptime service) at `https://admin.example.com/healthz`, which
answers `ok` without signing in, and at one app domain; or run
`flotila doctor -q` from a machine elsewhere (an allowed address, if the
admin UI is limited) with a read-only admin token:

```sh
flotila tokens create monitor -role admin -scope read -expires 90d -allow-ip 203.0.113.7
```

### What to route

| Send | Where |
|---|---|
| `node_down`, `service_down`, `crash_loop`, `disk_high`, `health_check_failed`, `backup_failed`, `db_replication_lag`, `db_wraparound` | the pager ([on-call](/guide/notifications#on-call-and-escalation)) |
| `drill_failed`, `backup_check_failed`, `cert_expiring`, `memory_high`, `volume_high`, `db_connections`, `deploy_failed`, `token_expiring` | a team channel |
| `auth_failures`, `auth_new_device`, `access_break_glass`, `root_token_used`, `suspicious_activity` | the admins |

The full list with default thresholds is under
[Alerts](/guide/notifications#alerts); a daily or weekly
[digest](/guide/notifications#digests) sums up the rest.

## Upgrade policy

flotila is at 0.x: a minor release (0.23 → 0.24) can need action, a patch
release (0.24.0 → 0.24.1) never does. [Stability](/reference/stability)
says what is kept compatible.

- **Read the release notes** and the **Breaking / action needed** section
  of every release in
  [CHANGELOG.md](https://github.com/pipozzz/flotila/blob/main/CHANGELOG.md)
  between yours and the target.
- **Staging first.** A one-node cluster on the same version as
  production is cheap; upgrade it a day earlier.
- **Upgrade from the UI** (**Cluster → Upgrades → flotila**, node by node)
  or with `bootstrap.sh --version X.Y.Z` on the first node
  ([Upgrading](/guide/upgrading)). Apps and databases are not restarted;
  the control plane migrates its data after a backup, and reads keep
  working throughout.
- **Nomad and Consul** separately (**Cluster → Upgrades → Nomad and
  Consul**), servers first, one at a time. They cannot go back.
- **Afterwards**: `flotila doctor` green, the **Platform jobs** card on
  **Components** done re-rendering
  ([Platform jobs](/guide/upgrading#platform-jobs)).
- **Going back** to an older release is possible: when the data format
  changed, restore the backup taken before the migration ([Going back](/guide/upgrading#going-back)).

Security fixes go into the latest minor release only, so do not fall far
behind.
