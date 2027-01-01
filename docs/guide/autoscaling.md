# Cluster autoscaling

An autoscaling group adds servers to a Nomad node pool, between a minimum
and a maximum number of them. When the pool runs out of room, flotila
creates a Hetzner Cloud server or a DigitalOcean droplet that joins the
cluster on its own; when the pool sits idle, it drains one of the servers
it made and deletes it. Nodes you added yourself are not counted in the
range and never removed.

To scale an app's *instances* by load, see [App autoscaling](/guide/app-autoscaling).

In the UI: **Autoscaling** (admins). The group page shows the servers
the group made, the pool's other nodes folded below them, reserved CPU and memory against the
thresholds, what the last check decided, and the group's activity.

## Before you start

- The cluster was built by [bootstrap.sh](/guide/install) with TLS, and the
  first node ran bootstrap.sh v0.3.0 or newer (re-run it there once on an
  older cluster). That run stores what new nodes need in the Nomad variable
  `flotila/cluster/join`: a key flotila signs short-lived join tokens with
  (bootstrap.sh v0.28.0 and newer; see [Security](#security)), the pin of
  the servers' HTTPS key, and the bootstrap.sh URL of the cluster's
  release.
- The cluster's private network is a Hetzner network or a DigitalOcean
  VPC: new servers are attached to it and join over it.
- A **cloud account**: the API token of the Hetzner Cloud project
  (project → Security → API tokens, read & write) or of the DigitalOcean
  team (API → Tokens: full access, or custom scopes with create, read and
  delete for droplets and tags and read for VPCs, SSH keys, regions, sizes
  and images). Add it once under Autoscaling → Cloud accounts; flotila
  checks it with the provider, stores it in `flotila/clouds/<name>` and
  never returns it. Several groups can use one account, and replacing its
  token changes them all.

## Cloud accounts

```
PUT /api/clouds/production
{"provider": "hetzner", "token": "<hetzner token>"}

PUT /api/clouds/do-fra
{"provider": "digitalocean", "token": "<digitalocean token>"}
```

`provider` is `hetzner` (the default for a new account) or `digitalocean`
and cannot change later (make a new account). A PUT without `token` keeps
the stored one, and one without `provider` keeps the account's.

`GET /api/clouds/production/options` lists what the account offers. For
Hetzner: its locations, server types (cores, memory, disk, architecture,
monthly price per location), system images, private networks (with the
network zones of their subnets), firewalls and SSH keys. For DigitalOcean
(`"provider": "digitalocean"` in the answer): regions (and whether they
take new droplets), sizes (vCPUs, memory, disk, monthly price, the regions
they are offered in), distribution images, VPCs with their region, SSH keys
and existing tags. The group form picks from these. An account used by a
group cannot be deleted.

## A group

```
PUT /api/autoscaling/workers
{"enabled": true, "node_pool": "default", "cloud": "production",
 "hetzner": {"server_types": ["cpx32", "cpx42"], "location": "nbg1",
             "image": "ubuntu-24.04", "network": "4711", "ssh_keys": ["ops"]},
 "min": 0, "max": 3,
 "scale_up_cpu": 80, "scale_up_memory": 75,
 "scale_down_cpu": 25, "scale_down_memory": 25,
 "cooldown_seconds": 300, "drain_deadline_seconds": 600}
```

- `node_pool`: apps run in `default`. Other pools are for services and
  databases that ask for them ([placement](/guide/placement)); a group
  counts a pool as served even before its first node, so a service can
  require it and the group scales up from zero. Any project may use the
  pool unless a [`node_pools` policy](/guide/policies#node-pools) limits
  it.
- `min` / `max` count only the servers **the group made**, not the nodes
  you added to the pool yourself. With `min` 0 it makes one only when the
  pool runs out of room; three nodes of your own and `max` 3 give a pool of
  at most six. (Before v0.90.0 they counted every node of the pool; the
  upgrade lowered existing groups by the other nodes.)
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

### DigitalOcean droplets

A group in a DigitalOcean account describes its droplets under
`digitalocean` instead of `hetzner`:

```
PUT /api/autoscaling/batch
{"enabled": true, "node_pool": "batch", "cloud": "do-fra",
 "digitalocean": {"sizes": ["c-4", "s-4vcpu-8gb"], "region": "fra1",
                  "image": "ubuntu-24-04-x64",
                  "vpc": "5a4e1b2c-7d1f-4a3e-9c55-0e2a9f6b1c01",
                  "tags": ["nodes-fw"], "ssh_keys": ["512189"]},
 "min": 0, "max": 4}
```

- `sizes`: 1 to 5 size slugs, tried in order when one is out of capacity
  or not offered (DigitalOcean answers 422).
- `region`: a region slug; `vpc`: the UUID of the cluster's VPC, which
  must be in that region.
- `image`: a distribution slug (default `ubuntu-24-04-x64`) or a snapshot
  ID.
- `tags`: up to 10 more droplet tags, e.g. the tag a cloud firewall
  applies to (letters, digits, `:`, `-`, `_`; tags starting with
  `flotila` are refused, they are flotila's own).
- `ssh_keys`: up to 10 key IDs or MD5 fingerprints; without one
  DigitalOcean mails a root password.
- Every droplet gets the tags `flotila-autoscaling` and
  `flotila-group:<group>` and a name `<group>-<6 hex>`. The group lists
  droplets by its tag and counts only those with both tags and the name
  prefix; before deleting one, flotila reads it again and refuses one that
  lacks them, so droplets you made yourself in the same team are never
  touched, even with the group's tag.
- When `cloud` or `digitalocean` change, flotila checks them against the
  team: an unknown region or one that takes no new droplets, a size that
  is unknown, unavailable or not offered in the region, an image not
  offered there, a VPC in another region, an unknown SSH key. A
  DigitalOcean account takes only `digitalocean` groups and a Hetzner
  account only `hetzner` ones (422 otherwise). A group moves to the other
  provider only without servers it made (409 otherwise: set min and max to
  0 first and wait until they are removed).

Terraform: `flotila_cloud_account` (`provider_name = "digitalocean"` for a
DigitalOcean team) and `flotila_autoscaling_group` (the `digitalocean`
attribute instead of `server_types`/`location`/`network`; it sets min and
max and leaves `desired` to the autoscaler).

## How it decides

Every 30 seconds one control-plane replica checks each group:

1. **Converge on desired.** Fewer ready servers of the group than
   `desired` (or than `min`) adds one; more removes one. While a new
   server is still joining, nothing else happens.
2. **Load moves desired, at desired only.** CPU or memory *reserved* by
   allocations on all of the pool's ready nodes, yours too (not live usage) at the up
   threshold, or any evaluation blocked for lack of room in the pool
   (not of a job that runs once on every node), raises `desired` by one. Both under the down thresholds lowers it, if
   the load would still fit under the up thresholds on one node less.
3. **One change per cooldown**, except getting up to `min`.

Adding a node: flotila signs a join token and creates an introduction
token for the new server's name only, both valid for 30 minutes, then a
server whose user data runs
`bootstrap.sh --join … --client --node-pool <pool> --no-edge`. A server that
has not joined within 20 minutes is deleted.

Removing a node: the one with the fewest allocations among those the group
made is drained (system jobs stay, the deadline is `drain_deadline_seconds`).
When the drain is done, the server is deleted and the node purged from
Nomad.

To remove one yourself, also while the group is off (a group that is off
deletes nothing): [drain the node and remove it](cluster.md#remove-a-node) on
the Cluster page.

**Nodes with data stay.** A database or a service with a volume keeps its
data on its node's disk, so the group never removes a server that holds a
volume, not even when it is down: the group page shows it as *holds data,
kept*. To let the group shrink, move the data (clone the database into
another pool, then delete the old one).

**New data stays off these nodes.** New databases and volumes go only to
nodes the group did not make. When the pool has none that is ready, the
save is refused and says so: add a node of your own or pick
[another pool](/guide/placement#a-pool-for-databases). Tick *Allow
databases and volumes* in the group (`"allow_volumes": true`) when its
servers are all you have; nodes of your own are still preferred while one
has at least 20% of its CPU and memory free. Volumes that are already
there stay and keep working.

**Check now** (`POST /api/autoscaling/{name}/check`) runs a check at once;
`?dry_run=true` only reports what it would do.

## Deleting a group

A group with servers cannot be deleted: set `min` and `max` to 0, wait
until its servers are removed, then delete it. Servers that hold data stay
until their databases and volumes are deleted.

## Security

- Nothing long-lived goes into user data. A new server gets two
  credentials, both made for it alone and valid for 30 minutes (as long as
  it may take to join, plus 10 minutes):
  - a **join token**: a JWT flotila signs (ES256) with the ECDSA P-256 key in
    `flotila/cluster/join` (subject: the server's name). bootstrap.sh logs
    it in through the Nomad JWT auth method `flotila-join` and gets a
    Nomad token that lives at most 10 minutes and can read only the client
    join bundle (gossip keys, the client certificate, the Consul agent
    token);
  - an **introduction token** bound to the server's name and the group's
    pool.

  Both simply expire: Nomad cannot revoke a JWT, but a stolen one is
  useless after 30 minutes. The key never leaves the cluster: it is read
  only by the control plane (and a Nomad management token). Containers
  cannot reach the cloud metadata service where user data lives (the host
  firewall drops `169.254.169.254` for them).
- **Older clusters.** A first node that last ran bootstrap.sh before
  v0.28.0 stored a Nomad token that never expires instead of the key, and
  flotila puts that token into user data until you run bootstrap.sh
  (v0.28.0 or newer) on the first node again. That run sets up the auth
  method and the key, then revokes the old token (named "flotila cluster
  autoscaling"); it is safe to repeat. The **Add node** dialog warns while
  the old token is in use.
- Cloud tokens are write-only: no answer, event, log line or export
  carries them. The DigitalOcean client talks only to
  `https://api.digitalocean.com/v2`, follows no redirects and pages by
  number (never by a URL from an answer). Should a provider's error echo
  the user data back, flotila replaces the join secrets in it before it
  goes into the group's events.
- To rotate the key: remove the item `jwt_key` from `flotila/cluster/join`
  (or the whole variable) and re-run bootstrap.sh on the first node; join
  tokens signed with the old key stop working at once.
- The control plane's ACL policy has `node { policy = "write" }` for
  introduction tokens, drains and purges.
