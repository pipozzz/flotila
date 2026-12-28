# Network isolation

Apps and databases run as Docker containers whose ports are published on
each node's private address. Without isolation, a container of one project
can open a connection to any task port in the cluster, including another
project's database: the database password is the only thing in the way.

Network isolation (off by default) stops that: **a container can reach a
project's ports only if it belongs to that project or to the platform.**
It is a cluster setting on the **Cluster** page, card **Network
isolation**.

## What stays reachable

| From | To a project's apps and databases |
| --- | --- |
| The project's own apps, databases, cron jobs, release commands, one-off runs, all its environments and previews | allowed |
| The edge (domains, TCP/UDP services, edge checks) | allowed |
| The control plane (`flotila proxy`, uptime checks, insights, the SQL console, Qdrant insights) | allowed |
| Platform jobs in `flotila-system`: backups, restores, dumps, imports, drills, refreshes, upgrades, WAL streaming, metrics (Prometheus), log and trace collectors | allowed |
| Jobs you list as **trusted jobs** (your own monitoring, say) | allowed |
| Another project's containers, including its builds | **blocked** |
| Other Nomad namespaces and containers started by hand | **blocked** |

Everything else is unchanged: containers still reach the internet, the
edge's public domains (so a project can call another project's public
URL), the control plane, the registry and the collectors. Nomad, Consul,
SSH and the edge's ports are never touched, and neither is traffic from
hosts that are not containers (health checks, the edge, Nomad itself).

Links between environments of one project keep working; links from an app
of one project to a database of another (possible only in clusters older
than the rule against it) are cut. The dry run lists them first.

## Modes

- **Off**: no rules on any node. The card still shows the dry run: what
  each project would protect, which links would be cut and which jobs
  would lose access.
- **Audit**: the rules are loaded, but nothing is blocked: each node counts
  the packets enforce *would* drop, per project. Run it for a few days and
  check the **Blocked** column before you enforce.
- **Enforce**: those packets are dropped.

```sh
curl -X PUT -H "Authorization: Bearer $TOKEN" \
  -d '{"mode":"audit"}' https://flotila.example.com/api/cluster/network-isolation
```

Each change is in the audit log and the event log
(`network_isolation_changed`).

## Trusted jobs

Jobs outside flotila's projects (other Nomad namespaces, your own jobs in
`default`) lose access to the projects' ports. The dry run lists those
that run now under **Unknown jobs**. To let one in, add it to the trusted
jobs as `namespace/job`, or `namespace/prefix*` for several:

```json
{"trusted_jobs": ["monitoring/prometheus", "ops/agent-*"]}
```

A trusted job reaches every project, like the platform. A project's own
job (`<project>--…`) cannot be trusted: projects never trust each other.

## Requirements

- The **node agent** on every node (`flotila-agent`, installed by
  `bootstrap.sh` on clusters with TLS), version 3 or newer: run
  `bootstrap.sh` of this release on each node, or a
  [rolling upgrade](/guide/cluster#upgrades). The first node's re-run also
  updates the agents' ACL policy (they need to read
  `flotila/cluster/netiso/rules`). The **Nodes** table says which nodes
  apply the rules and why not.
- Docker with its iptables firewall (the default: the `DOCKER-USER`
  chain). Docker's experimental nftables backend is not supported.
- IPv4 (Nomad, Consul and task ports are IPv4 in flotila clusters).

A node without the agent does not enforce: its containers' connections
are not checked, and other nodes do not check them again (see below).

## How it works

The control plane computes one document for the cluster every 5 seconds:
each job's group (a project, the platform, or apps from before projects)
and every project port (`<node address>:<port>`). The agent on each node
reads it, finds its own containers through Docker's labels, and loads
iptables rules into a `FLOTILA-ISO` chain for traffic that starts in a
local container. The chain is hooked into `DOCKER-USER` (other nodes, and
neighbours on the same bridge, for which the agent loads the kernel module
`br_netfilter`) and into `INPUT` (ports of the container's own node):

- connections to a project's port (on any node), or to a local container
  of the project, go to the project's chain;
- the project's chain lets its own containers through and drops (audit:
  counts) everything else;
- platform containers pass at the top; established connections are never
  cut.

The check runs where the connection starts, because only there are
containers told apart: across nodes Docker replaces a container's address
with its node's. Rules are loaded in one atomic step, and repaired by the
agent after a reboot, a Docker restart or a change by hand.

## Limits

- **New containers and ports.** A new container is classified within about
  2 seconds; until then its first connection attempts to its project's
  ports are dropped and TCP retries them (a slower connect,
  not an error). A new allocation's ports are open to everyone until the
  next document (a few seconds).
- **Existing connections** opened before enforce stay up; restart the apps
  to drop them.
- **Nodes without the agent** do not enforce. Keep every node on a
  current `bootstrap.sh`.
- **Not a sandbox.** A container escape on a node shared by two projects
  defeats any network rule. For full isolation, combine this with
  [node pools](/guide/placement) per project, reserved by a
  [`node_pools` policy](/guide/policies#node-pools) such as
  `node_pools: ["{project}"]`, so projects never share a kernel.
- Containers in Nomad `bridge` mode or the host network are not
  classified (flotila's apps use neither).

## What to test after turning it on

1. Audit for a while, check **Blocked** per project and **Unknown jobs**.
2. Enforce, then from a container of one project try another project's
   database (`flotila exec … -- nc -zv <address> <port>`): it times out.
3. Links, `flotila proxy`, backups, the SQL console and the edge keep
   working.

## API

- `GET /api/cluster/network-isolation`: settings, the dry run, nodes.
- `PUT /api/cluster/network-isolation`: `mode`, `trusted_jobs` (admin).

See the [API reference](/reference/api).
