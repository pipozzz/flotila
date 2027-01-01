# Cluster

**Cluster** in the UI (admins) shows the machines flotila runs on:

- **Nodes**: status, private and public address, roles (Nomad server,
  edge, node pool), reserved CPU and memory, running allocations, and the
  Nomad, Consul and Docker versions. A summary warns when nodes run
  different Nomad versions, and the Nomad card shows whether memory
  oversubscription is on (services'
  [`memory_max_mb`](/guide/concepts#memory-above-the-reservation) need it).
  A node's devices (GPUs a device plugin fingerprints) show as badges with
  their count and model, how many are in use and any unhealthy ones;
  services ask for them with
  [`gpu`](/guide/concepts#gpus-and-ephemeral-disk).
- **Servers**: the Raft members with their version, leader, and health;
  how many servers a majority needs and how many failures the cluster
  survives.
- **Health**: the platform checks below, problems first.
- **Node pools**: per pool its nodes and autoscaling groups, what the
  instances reserve and what is free, the node with the most room, a
  30-day trend and when the pool is full at that growth, and the apps and
  add-ons that use it ([below](#node-pools)).
- **Control plane**: the replica's own request rate, errors, busiest
  routes and background loops ([below](#control-plane-metrics)).

## Health checks

The **Health** card on the Cluster page (and `flotila doctor`, `GET
/api/health/checks`) looks at the parts that can be quietly misconfigured
and says what to do about each:

| Check | Warns | Fails |
| --- | --- | --- |
| Raft quorum | fewer than 3 servers, or no failure tolerance now | Raft unhealthy |
| Nomad and Consul versions | nodes or servers on different versions | |
| Nodes | a node down | Docker unhealthy on a node |
| Disk and memory | a disk at 85%, memory at 90% | a disk at 95% |
| Clocks | a node's clock 2 s off the control plane's | 30 s off |
| Edge nodes | one edge node only, or some unhealthy | no edge, or none healthy, while apps have domains |
| Country database | DB-IP's file is older than the ones that can be downloaded | services have [country rules](/guide/edge#country-rules) and the edge has no database |
| Certificates | an edge domain's expiring within 14 days, or from Let's Encrypt's staging CA (`--acme-staging`); an [uptime check's](/guide/uptime#tls-certificates) expiring within its `cert_expiry_days` or not verifying | an edge domain's expired, untrusted or missing; an uptime check's expired |
| Domain registrations | a [domain's registration](/guide/domains#registration-expiry) expires within the largest warning day (30 by default), or its registry could not be read for two days | one expired, expiring within the smallest warning day (1 by default) or on hold at its registry (TLDs without RDAP never fail) |
| Backups | a database without backups, or none succeeded in 48 h on a daily schedule | no [backup repository](/guide/database-backups#the-backup-repository) is configured, the last run failed, the last [check of a backup repository](/guide/database-backups#repository-checks-and-key-rotation) or the last test of the repository failed |
| Raft snapshots | the snapshot job is not installed (with a backup repository), stopped, or stores snapshots [unencrypted](/guide/disaster-recovery#the-snapshot-key) | |
| Restore drills | none run (once a database exists), or the last older than 45 days | the last drill failed |
| Pool capacity | a node pool's instances reserve 85% of its CPU or memory ([capacity](#capacity)) | 95% |
| Volume disk space | a disk with volumes 85% full or full within 14 days at the volumes' growth, measuring failed on a node, or no measurement in 3 hours | 95% full, or full within 3 days ([volume usage](/guide/volumes)) |
| Shared storage (once it is [set up](/guide/shared-storage)) | a database server missing or not in sync, a node where shared volumes do not mount, a volume that waits for a node still ready, the CA expiring | no primary database server answers, or signing in fails |
| Transaction ID wraparound | a postgres database past 50% of the way to wraparound ([maintenance](/guide/database-insights#maintenance)) | past 75% |
| Components | degraded, or older than this release | down |
| Platform jobs | the backup, drill and WAL jobs not yet [re-rendered](/guide/upgrading#platform-jobs) for this version (a cluster without apps or databases has none), or some could not be | |
| Jobs changed outside flotila | | a job flotila renders was [changed by someone with Nomad access](/guide/hardening#jobs-changed-outside-flotila) and neither restored nor accepted |
| Build registry | bound to one machine in a cluster of more ([how to free it](/guide/builds#surviving-a-machine-failure)) | `/v2/` not reachable or 5xx |
| Control plane token | expires within 14 days, a management token, ACLs off | expired |
| Two-factor sign-in | an admin with a password and no TOTP or passkey (the finding says whether the [two-factor policy](/guide/sign-in#two-factor-policy) limits them or they are in its grace period) | |
| Dormant accounts and unused tokens | without a [dormancy policy](/guide/sign-in#dormant-accounts-and-unused-tokens): an account or API token unused for 90 days; with one: not applied for 3 hours, or the only enabled admin is dormant | |
| Data schema | | the replica is read-only (schema mismatch, migration) |
| flotila release | never (information: the release running and whether the [update check](/guide/upgrading#what-s-new-and-the-update-check) found a newer one) | |

A fresh cluster warns only about what to act on: one server and one
edge node when it has one node, and the disk; a missing backup
repository fails.

Databases in previews and in environment copies with a TTL need no
backups and are skipped. The result is cached for 30 seconds; **Check
now** (`?refresh=true`) runs them again.

```sh
flotila doctor        # every check; exit 0 ok, 1 warning, 2 failure
flotila doctor -q     # only what is not ok
flotila doctor -json
```

Every hour one replica runs the checks and records them; a check that
turns to fail sends `health_check_failed` to the
[notification channels](/guide/notifications) that subscribe to it (at
most once a day per check).

## Capacity

Nomad places an instance only on a node with enough free CPU, memory and
disk in the service's [node pool](/guide/placement). A deploy that does
not fit would otherwise fail minutes later, and
[explain](/guide/concepts#why-a-deploy-failed) would tell you why after
the fact. flotila checks before:

- **Every save** of an app or database (the form, the API, `flotila
  apply` plans) places its instances on the free resources of the ready,
  eligible nodes of their pools: each instance (with its sidecars, GPUs
  and ephemeral disk) on the node with the most free memory that has room,
  the largest first. It follows the deploy's two steps: first the new
  instances Nomad starts beside the old ones (one for a rolling update or
  a [canary](/guide/canary), the whole set for blue-green) while the old
  ones still hold their room, then every instance with the app's own
  running instances given back, since the new version replaces them. A
  service or database server with volumes is replaced in place on the
  node that holds them. Sleeping, paused and scheduled-off services ask
  for nothing; a schedule entry's count counts. What does not fit comes
  back as a warning, and the save goes through:

  ```
  capacity: service web: 2 of 3 instances do not fit in pool default
  (each 500 MHz CPU, 1 GiB memory, 300 MiB disk): needs 2 GiB more
  memory; the largest free node (fsn1-2) has 3200 MHz CPU, 512 MiB
  memory, 120 GiB disk free
  ```

- **The app form** checks while you edit (`POST /api/apps/{id}/fit`,
  nothing saved) and says *May not fit the cluster* next to Save, with
  the details a click away.
- **A pool with an autoscaling group** that can still add a node
  ([autoscaling](/guide/autoscaling)) reports that it will grow instead of
  warning, as long as an instance is no bigger than the pool's biggest
  node (the cloud's server sizes are not known here). A group bound to
  its volumes' node cannot move to a new node and still warns.
- **A guardrail policy** with `capacity: true`
  ([policies](/guide/policies)) refuses a save that does not fit (422) in
  the environments it covers, when the save asks for more than before (a
  new service, more or bigger instances, another pool): a change that
  adds nothing, such as an env change while a node is down, only warns.
  With `mode: warn` it stays a warning.

The nodes and what their instances reserve are read once and cached for
30 seconds; a check that finds no room reads them again before it warns.
When Nomad cannot be read within 5 seconds the check is skipped: it never
blocks a save on its own. Jobs in Nomad namespaces the control plane may
not read (anything but `default`, `flotila-system` and `flotila-ops`) are
not seen: their reservations count as free. Spread, affinities and Nomad's own bin packing may place
instances differently, but an instance that fits nowhere here cannot be
placed there either.

### Node pools

The **Node pools** card on the Cluster page (`GET /api/cluster/capacity`)
shows each pool: CPU, memory and disk reserved of its ready, eligible
nodes, the node with the most free memory, its autoscaling groups, and a
30-day trend of the reserved memory from the
[metrics history](/guide/ui#metrics-history) (the Prometheus of app autoscaling).
"Memory full in ~N days" is a straight line through that trend reaching
100%; nothing is shown while the pool is not growing or has less than two
days of history.

Open *Used by* under a pool for its nodes and the apps and add-ons that
[name it](/guide/placement) or have instances there, with the number of
instances; *only here* marks the ones that may not run in another pool.
An app that only prefers a pool is listed in the default pool too while
some of its instances run there. A pool that is named but has no node is
in the list as well: what may run only there cannot start, and the card
says so.

The `capacity_low` [alert](/guide/notifications#alerts) fires when a
pool's instances reserve 85% or more of its CPU or memory for 15 minutes
(a rule changes the threshold), and the **Pool capacity** health check
warns at 85% and fails at 95%. Pools an autoscaling group can still grow
are left out of both.

### Fill or spread

**New instances** under the pools chooses where Nomad puts them (`PUT
/api/cluster/scheduler {"algorithm": "spread"}`, admin):

- **Fill one node, then the next** (`binpack`, Nomad's default) leaves
  whole nodes free. It suits [autoscaling](/guide/autoscaling), which can
  then remove them.
- **Spread over the nodes** (`spread`) prefers the emptier ones. It suits
  a fixed set of servers, where filling would load one of them and leave
  another idle.

It is one setting for the whole cluster. Running instances stay where they
are; each moves with its next deploy at the earliest, and anything with a
volume stays on the node that has it.

The flotila agent on the first node makes the change within a minute: the
control plane itself has no right to touch Nomad's scheduler. Without that
agent, or with one from before 0.94.0, the page shows the command to run
there instead.

### Rebalance

Nomad never moves an instance that runs, so a node that was alone for a
while stays full when others join. **Rebalance…** under the pools shows the
moves that would even out the nodes, with the load of each before and after.
**Move** carries them out one after the other and stops at the first failure
(`GET`, `POST` and `DELETE /api/cluster/rebalance`, admin). It needs *spread
over the nodes*: Nomad would otherwise fill the fullest node again.

| What | How it moves |
| --- | --- |
| A service with one instance | a redeploy: the new instance runs before the old one stops |
| A service with more instances | one instance at a time; the others serve meanwhile |
| Central logs, metrics, tracing, profiling, CrowdSec | the service pauses while Nomad copies its data to the other node |

Databases, services with volumes, canary and blue-green services, paused
apps and the build registry stay where they are. An app in a [deploy
freeze](/guide/freezes) stays too. While an instance moves, its old node
takes no new instances for a few seconds. Nomad picks the new node, so it can
differ from the one shown.

::: warning Clusters set up before 0.95.0
The certificate of Nomad on the server nodes lacked a name that other nodes
ask for when they copy data, so logs, metrics and other data on a node's disk
were lost when their service left the node (also with a drain or
[maintenance](#scheduled-maintenance)). Upgrading flotila on every node
(*Upgrades → flotila*) fixes it; until then those services stay where they
are and the health checks name the nodes.
:::

## Control plane metrics

Each control-plane replica serves its own metrics at `GET /metrics` in
the Prometheus text format:

| Metric | Labels | What |
| --- | --- | --- |
| `flotila_http_requests_total` | `pattern`, `code` | API and UI requests by route pattern (`GET /api/apps/{name}`, never the raw path) and status code |
| `flotila_http_request_duration_seconds` | `pattern` | latency histogram, 5 ms to 30 s (streams and websockets left out) |
| `flotila_http_requests_in_flight` | | requests being served |
| `flotila_loop_runs_total`, `flotila_loop_errors_total` | `loop` | ticks of each background loop, and the warnings and errors it logged while running |
| `flotila_loop_last_duration_seconds`, `flotila_loop_last_run_timestamp_seconds` | `loop` | how long the last tick took, and when it ended |
| `flotila_lease_held` | `lease` | 1 while this replica holds a loop's lease |
| `flotila_events_total` | `type` | events this replica recorded (deploys, builds, rollouts, alerts, audit) |
| `flotila_webhook_deliveries_total` | `result` | outgoing webhooks: `ok`, `failed` (retried), `gave_up` |
| `flotila_log_messages_total` | `level` | warnings and errors logged |
| `flotila_api_rate_limited_total` | `class` | API requests refused with 429 by the [rate limits](/guide/sign-in#rate-limits) (`read`, `write`, `exec`, `auth`) |
| `flotila_autoscale_queue_depth` | `flotila_app`, `flotila_service`, `database`, `queue` | messages waiting in a queue a service [autoscales on](/guide/app-autoscaling#custom-metrics-and-queues), only on the replica holding the lease (dropped after 90 s without a read) |
| `flotila_schema_version`, `flotila_schema_stored_version`, `flotila_read_only` | | the schema this build knows, the stored one, read-only mode |
| `flotila_build_info` | `version`, `go_version` | always 1 |
| `flotila_goroutines`, `flotila_heap_bytes`, `flotila_process_start_time_seconds` | | the process |

The numbers are the replica's since it started; sum over the replicas in
Prometheus (`sum by (pattern) (rate(flotila_http_requests_total[5m]))`).

**Scrape token.** `/metrics` needs `Authorization: Bearer <token>`. Set
`FLOTILA_METRICS_TOKEN` (an item of the variable `nomad/jobs/flotila`,
which the control-plane job reads), or let flotila generate
one: it is stored in the Nomad variable `flotila/metrics-token` (`nomad
var get flotila/metrics-token` shows it, to scrape from a Prometheus of
your own).

**The autoscaler's Prometheus** (component *Autoscaler and metrics*)
scrapes every healthy replica of the Consul service `flotila` with that
token as its job `flotila`. The control plane copies the token into
`nomad/jobs/flotila-autoscaler/autoscaler/prometheus` (namespace
`flotila-system`), the only place that Prometheus can read it from; it
needs the line for `nomad/jobs/flotila-autoscaler/*` in
`deploy/acl/flotila-cp.hcl`. On a cluster installed before it, apply the
policy again (`nomad acl policy apply -namespace default -job flotila
flotila-cp deploy/acl/flotila-cp.hcl`) and reinstall the component on the
Components page so its job file has the new scrape job.

The **Control plane** card on the Cluster page shows the numbers of the
replica that answered (`GET /api/cluster/control-plane`): requests and
5xx answers per second over the last minute, the busiest routes with
their average latency, the background loops with their last run, errors
and whether this replica holds their lease, and when Prometheus last
scraped it. Other replicas have their own numbers: use Prometheus for the
whole picture.

## Maintenance: drain

The actions of a node are in its **⋯** menu on the Cluster page.

**Drain** moves a node's app instances (Nomad allocations) to other nodes
and keeps new ones off it, for example before a reboot or a kernel update.
Each app is moved respecting its update settings. Platform services that
run on every node (Nomad system jobs), such as the edge, keep running on
the node. What has not moved by the deadline (10 minutes by default) is
stopped. **Cancel drain** makes the node eligible again.

**Take no new instances** only keeps new app instances off a node; running ones stay.
**Resume** takes new ones again.

An add-on's data lives on its node's disk, so a drained node's databases
stop until the drain ends. One with replicas and
[automatic failover](/guide/database-replicas#automatic-failover) moves to a
replica on another node instead.
The Drain dialog lists the add-ons that would stop; [move a
database](/guide/placement#move-a-database) from there first when it should
keep running.

A Nomad server that is drained still votes in Raft: restart servers one
at a time and wait until the cluster is healthy again before the next.

## Scheduled maintenance

**Schedule maintenance** on a node plans a window: a start (now or later), a
duration (up to 7 days), a reason and the drain's deadline. When the window
starts, flotila drains the node as above (it becomes ineligible); when it
ends, or on **End now**, the drain is lifted and the node is eligible
again. The Cluster page lists the active and upcoming windows (and past
ones on request); **Cancel** drops a window that has not started.

- `node_down` alerts are muted for a node in an active window, so a reboot
  does not page anyone. Past the window's end the alert is back.
- [Notifications](/guide/notifications) and the [event log](/guide/events)
  get `node_maintenance` when a window starts, ends or cannot start.
- If no other ready, eligible node in the node's pool could take its
  work (a single-node cluster, say), the window is refused unless
  **force** is set; the same check runs again at the start.
- A [rolling upgrade](#upgrades) working on the node goes first: the
  window waits (shown on the page) until that node's step is done. A
  window that never got to start by its end fails.
- Windows overlapping an open one of the same node are refused.
- **Announce it to every user** shows an
  [announcement](/guide/ui#announcements) on every page from now until the
  window ends (or is cancelled).

A loop on the control plane (every 30 s) starts and ends windows. Each is a
record in `flotila/node-maintenance/<id>`; a status change is written
check-and-set before the Nomad call, so one replica carries it out and
another retries it if that replica stops. From the CLI:
`flotila nodes maintenance` ([CLI](/guide/cli#node-maintenance)); in the
API: `POST /api/cluster/nodes/{id}/maintenance`.

## Node meta

**Labels** on a node edits its labels: Nomad node meta such as
`zone=fsn1-dc14` or `rack=r12`. Services [spread](/guide/placement) over a
meta key (`placement.spread: zone`), and job constraints read it as
`${meta.KEY}`. The node row shows its labels (not the edge and public IP
keys, which it shows already, nor Nomad's own `connect.*`).

The dialog lists every key with where it comes from: **config** (the
`meta` block of the Nomad agent's configuration file) or **API** (set
through Nomad's node meta API, here, with `nomad node meta apply` or
`flotila nodes meta`). An API value can override a config one (the
config's value is shown next to it); removing a config key hides it
through the API, and **Restore** sets it again. Changes made here are
dynamic node meta: Nomad keeps them in the client's state across restarts,
and they never touch the configuration file.

- New keys are letters, digits and `_` (up to 64), the keys
  `placement.spread` accepts; values up to 512 characters.
- Keys starting with `flotila_` (`flotila_edge` decides where the edge
  runs, `flotila_public_ip` what [edge DNS](/guide/edge#edge-dns)
  publishes) and `connect.` (Nomad's Consul Connect settings) are
  reserved: changing one needs a confirmation (`"confirm": true`, the
  CLI's `-yes`), otherwise 409.
- The node must be up: its own agent applies the change. The node list
  shows it within about 10 seconds (Nomad batches meta updates).
- Every change is in the audit log and the [event log](/guide/events) as
  `node_meta_changed` (`name`: the node, `detail`: what changed).

From the CLI: `flotila nodes meta NODE key=value key-`
([CLI](/guide/cli#node-meta)); in the API: `GET` and `PATCH
/api/cluster/nodes/{id}/meta`. The control plane's ACL policy already has
`node { policy = "write" }`, which the node meta API needs.

## Add a node

**Add node** asks what the new machine is for. Both kinds run apps.

| | Survive a failure | More capacity |
|---|---|---|
| Joins as | a server | a client |
| Keeps a copy of the cluster's state | yes | no |
| How many | 3 in total (5 survive two failures) | any number |
| The machine | your own | flotila makes it, or your own |

Until the cluster has three servers, the Cluster page says what losing one
would stop, and the dialog starts with **Survive a failure**. Get a fresh
Debian or Ubuntu machine on the cluster's private network. Run the
command it shows on the first machine
(`curl -fsSL https://flotila.dev/bootstrap.sh | sudo sh -s -- --join-command`);
it prints the command for the new machine, which joins as a server while
there are fewer than three (add `--server` for a fourth and fifth) and
says so. The dialog cannot print that command itself: it gives access to
the cluster's keys, which stay on the servers.

The first machine ran both replicas of flotila's control plane. A few
minutes after another machine joins, flotila moves one of them there, so
the UI and deploys keep working when either machine fails.

For **More capacity**, choose the node pool and whether the machine runs
the edge (public ports 80 and 443, [edge DNS](/guide/edge#edge-dns)). Then
either let flotila make the machine or bring your own.

### In a cloud account

**Create it for me** makes a server at Hetzner or DigitalOcean. Choose the
location and the size; the button shows the price. flotila needs a
[cloud account](/guide/autoscaling#cloud-accounts) (an API token) of the
project or team the cluster runs in, because the server goes into the same
private network. The image and the SSH keys come from the account.

The server installs itself and joins within a few minutes; until then the
list shows it as *joining*. When it has not joined after 20 minutes, the list
says so: the reason is in `/var/log/flotila-join.log` on the server. Remove it
there and add another.

flotila remembers which server it made: [removing the node](#remove-a-node)
deletes the server too, so you stop paying for it.

From the CLI:

```sh
flotila nodes add -cloud hetzner                # sizes and prices
flotila nodes add -cloud hetzner -type cpx22    # make one
```

### Your own machine

**My own machine** prints a command. Run it as root on a fresh Debian or
Ubuntu machine on the cluster's private network: bootstrap.sh installs Docker,
Nomad and Consul and joins it over verified TLS. `flotila nodes add` prints the
same command.

This command is valid for 24 hours (the dialog shows until when) and can
join several machines. It carries secrets that let a machine join the
cluster: share it only with whoever sets up the machine. Both are made for
this command: a join token flotila signs (bootstrap.sh logs it in as a
Nomad token that lives 10 minutes and reads only the client join bundle)
and an introduction token for the chosen pool. On a cluster whose first
node last ran bootstrap.sh before v0.28.0 the join token never expires and
the dialog says so: run bootstrap.sh there again (see
[Cluster autoscaling](/guide/autoscaling#security)).

It needs the join settings that bootstrap.sh v0.3.0 or newer stores on
clusters with TLS (`flotila/cluster/join`) and a private address on the
first node ([Growing past one server](/guide/install#growing-past-one-server)).

[Cluster autoscaling](/guide/autoscaling) adds and removes client nodes
on its own.

## Upgrades

**Upgrades** rolls Nomad and Consul, or flotila itself, through the
cluster one node at a time:

- **Nomad and Consul**: each node installs the package versions and
  restarts Consul, then Nomad. Running apps keep running: Nomad picks up
  its tasks again after the restart. Servers go first, the Raft leader
  last, then the clients. The next node starts once this one is ready and,
  after a server, Raft is healthy again. Nomad and Consul cannot go back
  to an older version.
- **flotila**: the first node (where bootstrap.sh made the cluster) runs
  bootstrap.sh of the release with `--version`, as in
  [Upgrading](/guide/upgrading): the release's ACL policies, edge,
  autoscaler and snapshot jobs and the control plane. Then every other
  node runs bootstrap.sh of the release again, for changes on the machine
  itself, such as firewall ports. The control plane restarts on the new
  release partway through.

The page shows the latest releases and the progress per node. A failure
stops the upgrade on that node, with the reason (for example, apt could
not find the version). **Retry** tries that node again and goes on.
**Cancel** stops after the node being upgraded now. Nodes that are not
ready when the upgrade starts are left out. **Announce it to every user**
in the start dialog shows an [announcement](/guide/ui#announcements) while
the upgrade runs.

### The node agent

The control plane has no root on the machines, and no SSH. bootstrap.sh
v0.4.0 and newer install a small agent on every node of a TLS cluster:
`flotila-agent`, a systemd service. It reads the operation flotila asks of
its node from the Nomad variable `flotila/cluster/ops/<node id>` and
reports in `flotila/cluster/agents/<node id>`, with an ACL token that
can read operations and write reports, nothing else.

It does only two things: install Nomad and Consul packages of a given
`x.y.z` version from HashiCorp's apt repository, or run bootstrap.sh of a
flotila release from GitHub. It never runs anything the operation
contains. Its log: `journalctl -u flotila-agent`; the last bootstrap.sh
run: `/var/lib/flotila-agent/bootstrap.log`.

Nodes without the agent show "no agent", and an upgrade does not start
until every ready node has one. To install it on a node made by an older
bootstrap.sh: run bootstrap.sh of the new release on the first node, then
run a new join command (from **Add node**, or `--join-command` for
servers) on each other node again. Running it on a node that already
joined only updates that node.

## Network isolation

The **Network isolation** card turns on firewall rules between projects
(off, audit, enforce), with a dry run per project and the state of each
node's agent. See [Network isolation](/guide/network-isolation).

## When a node dies

Nomad calls a node down 40-50 seconds after its last heartbeat and starts
its instances elsewhere; traffic leaves them earlier, when their Consul
checks fail. The wait covers the case that the lost machine was the server
through which another node sent its heartbeats: that node needs up to 25
seconds to notice and use another server. `bootstrap.sh` sets both sides:
`heartbeat_grace = "30s"` on the servers and `net.ipv4.tcp_retries2 = 5`
in `/etc/sysctl.d/90-flotila.conf` on every node.

## Remove a node

Drain the node, shut the machine down, and once it shows as down,
**Remove** it. A node that is still running would register again. Nomad
servers leave Raft through their own agent (`nomad server force-leave`),
not here.

A node whose server [flotila made](#in-a-cloud-account), also one of an
[autoscaling group](autoscaling.md), need not be shut down:
once it is drained, **Remove and delete its server…** in its menu deletes the
server in the cloud account and forgets the node. When volumes of add-ons or
apps are on it, flotila refuses until you move them or confirm that the data
may go. From the CLI: `flotila nodes drain NODE`, then `flotila nodes remove
NODE` (`-force` with the data). An autoscaling group deletes servers only
while it is on; by hand this works also when it is off. A group that is on
makes another server if it needs one.
