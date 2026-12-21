# Cluster

**Cluster** in the UI (admins) shows the machines flotila runs on:

- **Nodes**: status, private and public address, roles (Nomad server,
  edge, node pool), reserved CPU and memory, running allocations, and the
  Nomad, Consul and Docker versions. A summary warns when nodes run
  different Nomad versions.
- **Servers**: the Raft members with their version, leader, and health;
  how many servers a majority needs and how many failures the cluster
  survives.
- **Health**: the platform checks below, problems first.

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
| Certificates | one expiring within 14 days | expired, untrusted or missing |
| Backups | a database without backups, or none succeeded in 48 h on a daily schedule | the last run failed |
| Restore drills | none run, or the last older than 45 days | the last drill failed |
| Volume disk space | a disk with volumes 85% full or full within 14 days at the volumes' growth, measuring failed on a node, or no measurement in 3 hours | 95% full, or full within 3 days ([volume usage](/guide/volumes)) |
| Transaction ID wraparound | a postgres database past 50% of the way to wraparound ([maintenance](/guide/databases#maintenance)) | past 75% |
| Components | degraded, or older than this release | down |
| Build registry | | `/v2/` not reachable or 5xx |
| Control plane token | expires within 14 days, a management token, ACLs off | expired |
| Two-factor sign-in | an admin with a password and no TOTP or passkey | |
| Data schema | | the replica is read-only (schema mismatch, migration) |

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

## Maintenance: drain

**Drain** moves a node's allocations to other nodes and keeps new ones
off it, for example before a reboot or a kernel update. Each app is moved
respecting its update settings. System jobs, such as the edge, keep
running on the node. What has not moved by the deadline (10 minutes by
default) is stopped. **Cancel drain** makes the node eligible again.

**Pause** only keeps new allocations off a node; running ones stay.

A Nomad server that is drained still votes in Raft: restart servers one
at a time and wait until the cluster is healthy again before the next.

## Add a node

**Add node** prints a command for a fresh Debian or Ubuntu machine on the
cluster's private network. Run it as root there: bootstrap.sh installs
Docker, Nomad and Consul and joins the machine as a client node over
verified TLS. Choose its node pool, and whether it runs the edge (public
ports 80 and 443, [edge DNS](/guide/edge#edge-dns)).

The command is valid for 24 hours and can join several machines. It
carries secrets that let a machine join the cluster: share it only with
whoever sets up the machine.

It needs the join settings that bootstrap.sh v0.3.0 or newer stores on
clusters with TLS (`flotila/cluster/join`). New Nomad **servers** join
with a command from the first node: `bootstrap.sh --join-command`.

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
ready when the upgrade starts are left out.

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

## Remove a node

Drain the node, shut the machine down, and once it shows as down,
**Remove** it. A node that is still running would register again. Nomad
servers leave Raft through their own agent (`nomad server force-leave`),
not here.
