# Cluster

**Cluster** in the UI (admins) shows the machines flotila runs on:

- **Nodes**: status, private and public address, roles (Nomad server,
  edge, node pool), reserved CPU and memory, running allocations, and the
  Nomad, Consul and Docker versions. A summary warns when nodes run
  different Nomad versions.
- **Servers**: the Raft members with their version, leader, and health;
  how many servers a majority needs and how many failures the cluster
  survives.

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

## Remove a node

Drain the node, shut the machine down, and once it shows as down,
**Remove** it. A node that is still running would register again. Nomad
servers leave Raft through their own agent (`nomad server force-leave`),
not here.
