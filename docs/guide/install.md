# Install

A fresh Debian 12/13 or Ubuntu 22.04/24.04 server (amd64 or arm64, 2 GB
RAM or more) with a private address (private network, WireGuard or
Tailscale). First node:

```sh
curl -fsSL https://flotila.dev/bootstrap.sh \
  | sudo sh -s -- --domain admin.example.com --email ops@example.com
```

It installs Docker, Nomad and Consul (HashiCorp apt repo, pinned versions),
configures them for one node that grows to three servers (gossip encryption,
Nomad ACLs, strict client introduction, mTLS between all agents, a host
firewall), installs flotila from the latest release
(`ghcr.io/pipozzz/flotila`, `flotila-caddy`) and makes the node an edge.
Then it prints how to sign in and the command for the next node:

```sh
curl -fsSL https://flotila.dev/v<version>/bootstrap.sh | sudo sh -s -- \
  --join 10.0.0.2 --join-token '<24 h>' --pin 'sha256//<server key hash>'
```

Nodes 2 and 3 become servers, later ones clients (`--server`, `--client`);
every node is an edge unless `--no-edge`. A new join command:
`... | sudo sh -s -- --join-command` on the first node. Other flags:
`--version`, `--private-ip`, `--cpu-total-compute`, `--acme-staging`,
`--no-firewall`; `--help`. A client for another Nomad node pool needs a
join command made for it (introduction tokens are bound to a pool):
`--join-command --node-pool batch` prints one with `--client --node-pool batch`. New nodes can also come
from [cluster autoscaling](/guide/autoscaling). Re-running is
safe and changes only what differs. Secrets and tokens: `/etc/flotila`
(root only).

- Nomad and Consul listen on the private address only (Consul's HTTP API on
  loopback); without one the script stops (`--private-ip`, `--allow-public`).
  Task ports are published on the private interface, so only the edge's 80
  and 443 face the internet. Point the domains at the edge nodes, or let
  [edge DNS](/guide/edge#edge-dns) keep a name pointing at the healthy ones.
- Each edge node records its public IPv4 in node meta `flotila_public_ip`
  for edge DNS: the source address of the default route when it is public;
  behind NAT (or to pick another address) pass `--public-ip`.
- Security: Nomad RPC and its HTTP API (HTTPS) and Consul RPC use mTLS with
  the cluster's own CAs (in `/etc/flotila/tls` on the first node,
  certificates valid 10 years). The join command carries no keys: a 24 h ACL
  token that can read only the join bundle (gossip keys, agent certificates,
  an introduction token) and the pin of the servers' HTTPS key, so the
  bundle travels over verified TLS. Nodes joined with `--client` get a
  bundle without the server certificates. Every node holds the agent
  certificates of its role. Nomad CLI on a node:
  `export NOMAD_ADDR=https://127.0.0.1:4646 NOMAD_CACERT=/etc/nomad.d/tls/ca.pem`
  (login shells there set it).
- Firewall (iptables, `flotila-firewall.service`): SSH, 80/443 and 10000-10999 (TCP services) on edge nodes,
  the private interface and local containers; everything else is dropped,
  published container ports included. With a public `--private-ip`
  (`--allow-public`) pass the cluster's networks with `--trusted CIDR,...`.
  `--no-firewall` removes it. IPv4 only. Containers cannot reach the cloud
  metadata service (`169.254.169.254`).
- Nomad and Consul versions are pinned in bootstrap.sh and the packages are
  held: upgrade deliberately, one server at a time.
- Backups (hourly Raft snapshots of all flotila state to restic): on the
  first node,
  `sudo env RESTIC_REPOSITORY=s3:... RESTIC_PASSWORD=... AWS_ACCESS_KEY_ID=... AWS_SECRET_ACCESS_KEY=... sh -s -- ...`
  (kept in `/etc/flotila/backup.env` for later runs). To rebuild a lost
  cluster from them, see [Disaster recovery](/guide/disaster-recovery).
- `--acme-staging` uses Let's Encrypt's staging CA (tests, no rate limits;
  browsers do not trust it); `--acme-production` switches back.
- Clusters bootstrapped before TLS keep running without it (turning it on
  needs every node at once); their join command still has `--keys` and
  `--intro-token`.
- Consul ACLs (new clusters): `default_policy = "deny"`. Anonymous requests
  may read the catalog (Nomad templates, DNS); the agents share one token
  (own node, Nomad's services); job services, and tasks whose templates
  look up services (a `consul {}` block: the edge, apps with database links,
  database backups and restores), get tokens through Nomad workload identity
  (`nomad setup consul`, auth method `nomad-workloads`; tasks may read nodes
  and services, not KV);
  the edge's token (in `nomad/jobs/flotila-edge` as `CONSUL_HTTP_TOKEN`)
  can write only `flotila/caddytls/`. Management token:
  `/etc/flotila/consul-management.token` on the first node. They need
  flotila v0.2.0 or newer: with an older `--version` the cluster is built
  without them (a warning says so), and backups on a TLS cluster refuse to
  start.
- Two servers have no fault tolerance (losing either stops changes): add the
  third soon.

## Your first app

With the [CLI](/guide/cli) signed in (`flotila login https://admin.example.com`),
run `flotila init` in the app's directory:

```sh
cd ~/code/shop
flotila init -domain shop.example.com
```

It detects the stack and a database the code expects, asks for the
project, environment and name, writes `flotila.yaml` and creates the app
(see [Set up an app](/guide/cli#set-up-an-app)).

## On an existing cluster

On an existing Nomad + Consul cluster (ACL management token in
`NOMAD_TOKEN`; clients with the [settings below](#nomad-client-settings)):

```sh
FLOTILA_IMAGE=ghcr.io/pipozzz/flotila:<version> \
FLOTILA_TOKEN=$(openssl rand -hex 24) FLOTILA_DOMAIN=admin.example.com ACME_EMAIL=ops@example.com \
  deploy/install.sh
```

Run it from the release's checkout (`git checkout v<version>`): the edge
image defaults to `ghcr.io/pipozzz/flotila-caddy:<deploy/caddy/VERSION>`;
`EDGE_IMAGE` overrides it. Or build the images yourself (`docker build .`,
`docker build deploy/caddy`).

Releases (tag `v*`, `release.yml`) publish the flotila image for amd64 and
arm64 and the `flotila` CLI for Linux and macOS. The edge image (Caddy with
Consul certificate storage and DNS providers) changes rarely and has its own
version in `deploy/caddy/VERSION`; `edge.yml` publishes a new one when it
changes, so releases do not rebuild Caddy.

## Nomad client settings

bootstrap.sh sets these; on your own cluster add them to every client:

```hcl
client {
  meta { flotila_edge = "true" }   # only on edge nodes (Caddy on 80/443)
}
plugin "docker" {
  config {
    volumes { enabled = true }            # volume backups, the log collector
    # central logs: which job, group and task a container's output belongs to
    extra_labels = ["job_name", "task_group_name", "task_name", "namespace", "node_name"]
  }
}
telemetry {
  publish_allocation_metrics = true       # CPU and memory graphs
  publish_node_metrics       = true       # node charts, disk_high alerts
  prometheus_metrics         = true       # app autoscaling (requests/s), alerts
}
```

Builds need a registry: `FLOTILA_REGISTRY` (and
`FLOTILA_REGISTRY_INSECURE=true` for a plain-HTTP registry on a private
network); `deploy/install.sh` passes both on. If that registry needs a login
to pull, add it under [Private registries](/guide/registries).
