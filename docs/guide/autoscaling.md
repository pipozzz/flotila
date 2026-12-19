# Cluster autoscaling

An autoscaling group keeps a Nomad node pool between a minimum and a
maximum number of nodes. When the pool runs out of room, flotila creates a
Hetzner Cloud server that joins the cluster on its own; when the pool sits
idle, it drains one of the servers it made and deletes it. Nodes you added
yourself are never removed.

To scale an app's *instances* by load, see [App autoscaling](/guide/app-autoscaling).

In the UI: **Autoscaling** (admins). The group page shows the pool's nodes
(which ones the group made), reserved CPU and memory against the
thresholds, what the last check decided, and the group's activity.

## Before you start

- The cluster was built by [bootstrap.sh](/guide/install) with TLS, and the
  first node ran bootstrap.sh v0.3.0 or newer (re-run it there once on an
  older cluster). That run stores what new nodes need in the Nomad variable
  `flotila/cluster/join`: a token that can read only the *client* join
  bundle (no server certificates), the pin of the servers' HTTPS key, and
  the bootstrap.sh URL of the cluster's release.
- The cluster's private network is a Hetzner network: new servers are
  attached to it and join over it.
- A **cloud account**: the API token of the Hetzner Cloud project
  (project → Security → API tokens, read & write). Add it once under
  Autoscaling → Cloud accounts; flotila checks it with Hetzner, stores it
  in `flotila/clouds/<name>` and never returns it. Several groups can use
  one account, and replacing its token changes them all.

## Cloud accounts

```
PUT /api/clouds/production
{"provider": "hetzner", "token": "<hetzner token>"}
```

`GET /api/clouds/production/options` lists what the project offers: its
locations, server types (cores, memory, disk, architecture, monthly price
per location), system images, private networks (with the network zones of
their subnets), firewalls and SSH keys. The group form picks from these.
An account used by a group cannot be deleted.

## A group

```
PUT /api/autoscaling/workers
{"enabled": true, "node_pool": "default", "cloud": "production",
 "hetzner": {"server_types": ["cpx32", "cpx42"], "location": "nbg1",
             "image": "ubuntu-24.04", "network": "4711", "ssh_keys": ["ops"]},
 "min": 3, "max": 6,
 "scale_up_cpu": 80, "scale_up_memory": 75,
 "scale_down_cpu": 25, "scale_down_memory": 25,
 "cooldown_seconds": 300, "drain_deadline_seconds": 600}
```

- `node_pool`: apps run in `default`. Other pools are for services and
  databases that ask for them ([placement](/guide/placement)); a group
  counts a pool as served even before its first node, so a service can
  require it and the group scales up from zero.
- `min` / `max` count **all** ready nodes of the pool, yours too. Set `min`
  to at least the nodes you run yourself: below it the group adds nodes,
  and at it the pool is "full" only by load.
- `desired` (optional in a PUT, kept otherwise) is where the group is now;
  load moves it by one, and you can set it by hand within min–max.
- `hetzner.server_types` are tried in order when one is sold out.
  `network` and `firewalls` are IDs, `ssh_keys` names or IDs; `image` a
  system image name or a snapshot ID.
- When `cloud` or `hetzner` change, flotila checks them against the
  project and answers 422 with what does not fit: an unknown location,
  type, image, network, firewall or SSH key, a server type not sold in
  the location, an image without a build for the types' architecture, or
  a network without a subnet in the location's network zone. Other
  changes (turning a group off, min and max) do not ask Hetzner.
- `bootstrap_args`: more [bootstrap.sh](/guide/install) flags for new
  nodes, e.g. `--cpu-total-compute 4000`.
- `enabled: false`: the group only reports what it sees and would do.

Terraform: `flotila_cloud_account` and `flotila_autoscaling_group` (it
sets min and max and leaves `desired` to the autoscaler).

## How it decides

Every 30 seconds one control-plane replica checks each group:

1. **Converge on desired.** Fewer ready nodes than `desired` (or than
   `min`) adds a server; more removes one the group made. While a new
   server is still joining, nothing else happens.
2. **Load moves desired, at desired only.** CPU or memory *reserved* by
   allocations on the pool's ready nodes (not live usage) at the up
   threshold, or any evaluation blocked for lack of room in the pool,
   raises `desired` by one. Both under the down thresholds lowers it, if
   the load would still fit under the up thresholds on one node less.
3. **One change per cooldown**, except getting up to `min`.

Adding a node: flotila creates an introduction token for the new server's
name only, then a server whose user data runs
`bootstrap.sh --join … --client --node-pool <pool> --no-edge`. A server that
has not joined within 20 minutes is deleted.

Removing a node: the one with the fewest allocations among those the group
made is drained (system jobs stay, the deadline is `drain_deadline_seconds`).
When the drain is done, the server is deleted and the node purged from
Nomad.

**Check now** (`POST /api/autoscaling/{name}/check`) runs a check at once;
`?dry_run=true` only reports what it would do.

## Deleting a group

A group with servers cannot be deleted: set `min` and `max` to 0, wait
until its servers are removed, then delete it.

## Security

- The token in `flotila/cluster/join` never expires, and new servers get
  it in their user data. It can read only the client join bundle (gossip
  keys, the client certificate, the Consul agent token); joining also needs
  an introduction token, which flotila creates per server, bound to its
  name, for 30 minutes. Containers cannot reach the cloud metadata service
  where user data lives (the host firewall drops `169.254.169.254` for
  them).
- To rotate it: delete the token in Nomad (`nomad acl token list`, name
  "flotila cluster autoscaling") and re-run bootstrap.sh on the first node.
- The control plane's ACL policy has `node { policy = "write" }` for
  introduction tokens, drains and purges.
