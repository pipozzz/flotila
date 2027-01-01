# Install

::: tip New to flotila?
The [tutorial](/guide/getting-started) walks from a bare server to an
HTTPS app with Postgres and git builds in about 15 minutes. This page is
the reference for every install option.
:::

::: info Going to production?
[Running in production](/guide/production) covers sizing, which layout
survives what, and a pre-launch checklist.
:::

## One server

The simplest flotila: one fresh Debian 12/13 or Ubuntu 22.04/24.04/26.04 server
(amd64 or arm64, a KVM VPS is fine) with a public IPv4 address and nothing
else:

```sh
curl -fsSL https://flotila.dev/bootstrap.sh | sudo sh
```

It asks for four things, and Enter skips each of them: the domain of the
admin UI (an `A` record pointing at the server), a domain for apps, an
e-mail address for notices about certificates, and an S3 bucket for
backups. With any flag it asks nothing, so the same works in a script:

```sh
curl -fsSL https://flotila.dev/bootstrap.sh \
  | sudo sh -s -- --domain admin.example.com --email ops@example.com
```

That is all. When the server has no private address, bootstrap.sh runs it
as a single node: Nomad, Consul and the apps' ports live on a dummy
interface (`flotila0`, `10.250.0.1`) that only the server itself reaches,
so nothing new faces the internet besides the edge's 80 and 443
(`--single-node` asks for this mode explicitly). A private address on the
same interface as the public one (DigitalOcean's anchor IP, Linode's
private IP) does not count: the firewall trusts a private interface as a
whole. At the end it prints a short summary:

```
flotila is installed (Nomad 2.1.1, Consul 2.1.1) on one server.

  Open      https://admin.example.com
  Sign in   make your admin account with this link (works once, for 24 hours;
            whoever opens it first is the admin):
            https://admin.example.com/invite/Zk3…
  CLI       flotila login https://admin.example.com

Health (flotila doctor):
  WARN  Raft quorum: 1 server(s): losing one stops all changes (expected with one server)
  WARN  Edge nodes: one edge node: it is a single point of failure for every domain (expected with one server)
  FAIL  Backups: no backup repository is configured: no database or volume is backed up
        -> set the backup repository on the System page (PUT /api/backups/repository) or with bootstrap.sh --backup-repo
  13 ok, 2 warning(s), 1 failure(s); ...

Still to set up:
+----------------------------------------------------------------------+
|                          !!  NO BACKUPS  !!                          |
|  ...                                                                 |
+----------------------------------------------------------------------+
  - Alerts: a notification channel (Notifications page: email, Slack, ...), ...
```

The sign-in link makes the first admin account and then stops working; so
it does after 24 hours, or once anyone has an account. Running bootstrap.sh
again prints a new one until then. The install token (`sudo cat
/etc/flotila/flotila-token`) always signs in as well.

Add `--apps-domain apps.example.com` and create the DNS record
`*.apps.example.com` → the server's address, and every web app gets a
working URL such as `web-production-shop.apps.example.com` without any
DNS work of its own ([the apps domain](/guide/domains#the-apps-domain); also
on the Setup and Edge pages later).

The health lines are the [platform health checks](/guide/cluster) (`flotila
doctor`). Git builds work right away: the [build
registry](/guide/builds#the-build-registry) is installed on the server's
private address (`--no-registry` leaves it out). Backups: set the repository on the **System** page, or run the
same command again with `--backup-repo …` (see
[backups](#security-and-details) below); it keeps every other setting.

### From your computer

With the [CLI](/guide/cli) on your computer and SSH access to the servers,
one command builds the whole cluster:

```sh
flotila cluster create root@203.0.113.7 root@203.0.113.8 root@203.0.113.9 \
  -domain admin.example.com -email ops@example.com
```

It runs bootstrap.sh on the first server, joins the others and prints the
sign-in link at the end. Nothing is installed when a server does not answer
or the first one has no private address. After a failure, or to add servers
later, run it again with all of them: what is done stays as it is.

- The user is root or may use `sudo` without a password. Ports, keys and jump
  hosts come from your `~/.ssh/config`.
- Several servers need a private network between them. Give
  `root@203.0.113.7=10.0.0.2` when a server has more than one private
  address.
- bootstrap.sh flags for the first server go after `--`, for example
  `-- --no-registry`.

### Without a domain

A new cluster without `--domain` gets a temporary name made from the
server's public address, such as `flotila.203-0-113-7.sslip.io`, and the
apps domain `apps.203-0-113-7.sslip.io`, both with HTTPS and no DNS work.
[sslip.io](https://sslip.io) is a public DNS service run by others: whoever
runs it decides where the name points, so use it to try flotila out, not
for production. Your own domain later:

```sh
curl -fsSL https://flotila.dev/bootstrap.sh \
  | sudo sh -s -- --domain admin.example.com --apps-domain apps.example.com
```

Apps keep the addresses they have until you change their domains, and a
passkey works only under the name it was made for: make a new one after the
change. `--domain off` gives the admin UI no public name at all (only an
SSH tunnel reaches it). Behind NAT, with `--no-edge` and with `--restore`
there is no temporary name.

### What it needs

| | First (or only) node | Further nodes |
|---|---|---|
| Memory | **4 GB** (2 GB only with `CENTRAL_LOGS=false APP_AUTOSCALING=false`) | 2 GB |
| Disk | **20 GB** (40 GB leaves room for images and databases) | 10 GB |
| CPU | 2 cores | 1 core |
| Network | public IPv4, ports 80 and 443 free, outbound HTTPS | a private network to the servers |

Where the numbers come from: the Nomad client keeps part of the host for
the OS, Docker, Nomad and Consul (`reserved` in `/etc/nomad.d/nomad.hcl`:
640 MB + 1/32 of the memory on a server, 384 MB + 1/32 on a client; CPU
500/250 MHz), and the platform jobs reserve, on the first node: the control
plane 2 × 128 MB, the edge 416 MB, the autoscaler with its Prometheus
448 MB, central logs 512 MB + the collector 128 MB on every node, the
build registry 384 MB, and with backups the hourly snapshot 320 MB while
it runs. That is 2.1 GB (2.4 GB with backups) before any app; on a 4 GB
server about 0.9 GB stays for apps, databases, builds and backups: enough
to try flotila (the demo app fits), 8 GB is the better start for real use. Disk: the logs store keeps
8.5 GB (`LOGS_MAX_DISK_MB`, default 8000, + 500), the metrics history
1.5 GB and the build registry's images 2 GB (more as apps are built; or an
S3 bucket), plus about 3 GB of packages and images. Nodes installed by an older bootstrap.sh keep no
`reserved` block (an upgrade does not shrink what they can place); to add
one, set `RESERVED_CPU` and `RESERVED_MEM` in `/etc/flotila/node.env` and
run bootstrap.sh again.

Smaller servers: `CENTRAL_LOGS=false` and `APP_AUTOSCALING=false` leave
out the logs store and the autoscaler (1 GB less memory; no log search,
metrics history or app autoscaling until you install them on the
Components page), `LOGS_MAX_DISK_MB=2000` shrinks the logs store, and the
flag `--no-registry` leaves out the build registry (384 MB; images from
other registries only). Pass them
in the environment; they are kept for later runs:

```sh
curl -fsSL https://flotila.dev/bootstrap.sh | sudo env CENTRAL_LOGS=false \
  APP_AUTOSCALING=false sh -s -- --domain admin.example.com --email ops@example.com
```

### Preflight

On a fresh server bootstrap.sh checks, before it installs Docker, Nomad or
Consul, and stops with the fix when a check fails:

- memory and disk against what the platform jobs reserve (above);
- CPU speed (unknown: pass `--cpu-total-compute`);
- ports 80 and 443 free on an edge node (another web server: stop it, or
  `--no-edge`);
- outbound HTTPS to what it downloads from (Docker's and HashiCorp's apt
  repositories, GitHub, ghcr.io, Docker Hub);
- the clock (more than 2 minutes off fails: TLS would; not synchronized by
  NTP warns).

`--domain` not resolving to this server only warns (behind a CDN, a load
balancer or NAT it rightly points elsewhere); the certificate is issued as
soon as it does. `--preflight` runs the checks alone and exits (it installs
nothing but a few base packages when missing: curl, jq, iproute2, openssl,
iptables); `--skip-preflight` turns failures
into warnings.

### Growing past one server

A single node cannot take more nodes: they could not reach Nomad on its
dummy address. Give the server a private network first (the provider's
private network, or WireGuard), run bootstrap.sh again with
`--private-ip <its address there>` (Nomad and Consul move to it; so does
the build registry, so build git apps again), then `--join-command` prints the command
for the next node as below. Until then, cluster autoscaling and the Cluster
page's join command are not available.

## A cluster

A fresh Debian 12/13 or Ubuntu 22.04/24.04/26.04 server (amd64 or arm64, sizes
[above](#what-it-needs)) with a private address (private network, WireGuard
or Tailscale). First node:

```sh
curl -fsSL https://flotila.dev/bootstrap.sh \
  | sudo sh -s -- --domain admin.example.com --email ops@example.com
```

It installs Docker, Nomad and Consul (HashiCorp apt repo, pinned versions),
configures them for one node that grows to three servers (gossip encryption,
Nomad ACLs, strict client introduction, mTLS between all agents, a host
firewall), installs flotila from the latest release
(`ghcr.io/pipozzz/flotila`, `flotila-caddy`) and makes the node an edge.
Point the domain at this node alone for now and add the other nodes' `A`
records once they have joined: Let's Encrypt may check any address the
name has, and after five failed checks in an hour it issues nothing for a
while.

Then it prints how to sign in and the command for the next node:

```sh
curl -fsSL https://flotila.dev/v<version>/bootstrap.sh | sudo sh -s -- \
  --join 10.0.0.2 --join-token '<24 h>' --pin 'sha256//<server key hash>'
```

Nodes 2 and 3 become servers, later ones clients (`--server` and `--client`
choose), and each says which it became; [what the two are
for](/guide/cluster#add-a-node). Also,
every node is an edge unless `--no-edge`. A new join command:
`... | sudo sh -s -- --join-command` on the first node. Other flags:
`--version`, `--private-ip`, `--cpu-total-compute`, `--acme-staging`,
`--no-firewall`, `--no-registry`, `--registry-address`; `--help`. A client for another Nomad node pool needs a
join command made for it (introduction tokens are bound to a pool):
`--join-command --node-pool batch` prints one with `--client --node-pool batch`. New nodes can also come
from [cluster autoscaling](/guide/autoscaling). Re-running is
safe and changes only what differs. Secrets and tokens: `/etc/flotila`
(root only). Before production, read [Hardening](/guide/hardening):
`--rotate-token` replaces the root token, `--admin-allow CIDR,...|private|off`
limits who reaches the admin UI.

### Security and details

- Nomad and Consul listen on the private address only (Consul's HTTP API on
  loopback); without one the first node becomes a [single node](#one-server),
  a joining node stops (`--private-ip`, `--allow-public`).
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
- The [build registry](/guide/builds#the-build-registry) listens on the
  first node's private address, port 5000, in plain HTTP: the network is
  the cluster's own and the firewall keeps the port off the public
  interface. It wants a login for every request: builds push with one,
  nodes and apps pull with a read-only one. Every node's Docker lists the
  address in `insecure-registries` of `/etc/docker/daemon.json` (the join
  bundle carries it). Anyone on the private network who has a login can
  read or push, so keep that network to the cluster's machines (or use
  WireGuard). A public `--private-ip` gets no registry.
- Docker tasks cannot bind-mount host paths (the Docker plugin's
  `volumes.enabled = false`); flotila's own jobs use Nomad host volumes
  ([Bind mounts](/guide/hardening#bind-mounts)). `--host-binds` turns bind
  mounts on for the old app backup kind `volume` (a host path), kept for
  later runs; `--no-host-binds` turns them off again. Nodes set up by an
  older bootstrap.sh keep them until it runs there again.
- Nomad and Consul versions are pinned in bootstrap.sh and the packages are
  held: upgrade deliberately, one server at a time.
- Backups: give the first node a restic repository, at another provider
  than the servers. Every database and volume backup goes there, and an
  hourly Raft snapshot of all flotila state:
  ```sh
  printf '%s\n' "$S3_SECRET" | sudo tee /root/s3.secret >/dev/null
  curl -fsSL https://flotila.dev/bootstrap.sh | sudo sh -s -- \
    --domain admin.example.com --email ops@example.com \
    --backup-repo s3:https://s3.eu-central-003.backblazeb2.com/acme-flotila \
    --backup-access-key "$S3_KEY" --backup-secret-key-file /root/s3.secret
  ```
  `--backup-password-file FILE` gives an existing repository's password;
  without it a new one is generated. `--backup-region` sets the S3 region;
  `rest:https://…` addresses a restic REST server. The environment
  variables `RESTIC_REPOSITORY`, `RESTIC_PASSWORD`, `AWS_ACCESS_KEY_ID`,
  `AWS_SECRET_ACCESS_KEY` and `AWS_DEFAULT_REGION` work the same. The
  settings are kept in `/etc/flotila/backup.env`: **copy that file off the
  cluster**, a restore needs it. Without a repository bootstrap.sh ends with
  a boxed **NO BACKUPS** warning; set one later on the **System** page
  ([The backup repository](/guide/database-backups#the-backup-repository)). A
  repository set or changed there wins on later runs of bootstrap.sh without
  backup flags, which then only installs the snapshot job; a run with
  `--backup-repo` of the same address keeps the cluster's password (and S3
  settings not given), so a key rotated in flotila stays valid. To rebuild a lost cluster from the
  backups, see [Disaster recovery](/guide/disaster-recovery).
- The Raft snapshots are encrypted to a key pair the first run with a
  repository makes: the summary shows its private half once, in a box,
  and it is written root-only to `/etc/flotila/snapshot-key-<time>.txt`.
  **Keep it outside the cluster** (next to `backup.env`) and delete the
  file: a restore needs it (`--restore latest --snapshot-key FILE`).
  `--snapshot-recipient age1…` encrypts to your own age public key instead,
  `--snapshot-recipient new` replaces the pair (older snapshots keep
  needing the older key); later runs keep the key. See
  [The snapshot key](/guide/disaster-recovery#the-snapshot-key).
- `--acme-staging` uses Let's Encrypt's staging CA (tests, no rate limits;
  browsers do not trust it); `--acme-production` switches back.
- DNS for containers: where systemd-resolved runs, it also listens on the
  Docker bridge and sends `.consul` names to the node's Consul, so apps
  reach a database with replicas at [one
  address](/guide/database-replicas#stable-address). Other names resolve as
  before; the script takes the change back if they stop resolving.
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
- How many nodes and how large, and what each layout survives:
  [Running in production](/guide/production).

## Your first app

The [tutorial](/guide/getting-started) does this step by step (a
database, the UI and the CLI). In short: install the CLI
(`curl -fsSL https://flotila.dev/cli.sh | sh`), sign it in
(`flotila login https://admin.example.com`) and run `flotila init` in the
app's directory:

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
  meta {
    flotila_edge          = "true"   # only on edge nodes (Caddy on 80/443)
    flotila_docker_volume = "true"   # with the host volume flotila-docker below
  }
  # room for the OS, Docker, Nomad and Consul (bootstrap.sh: see What it needs)
  reserved {
    cpu    = 500
    memory = 768
  }
  # the Docker socket for the log collector and CrowdSec, hard-linked:
  # ln -f /run/docker.sock /run/flotila-docker/docker.sock (again after
  # Docker's socket is recreated; bootstrap.sh's flotila-docker-link.service)
  host_volume "flotila-docker" {
    path      = "/run/flotila-docker"
    read_only = true
  }
  # the flotila-alias plugin (copy it from bootstrap.sh) for volume
  # backups, restores and volume usage
  host_volume_plugin_dir = "/opt/nomad/data/host_volume_plugins"
}
plugin "docker" {
  config {
    # off: flotila's jobs use the host volumes above; on only for the old
    # app backup kind "volume", or while the client lacks them
    volumes { enabled = false }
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

Builds need a registry: `REGISTRY_ADDRESS=<private IP of a node>:5000`
makes install.sh ask flotila for its own (the job runs on that node; list
the address in every node's Docker `insecure-registries`, as bootstrap.sh
does), or `FLOTILA_REGISTRY` names yours (and
`FLOTILA_REGISTRY_INSECURE=true` for a plain-HTTP registry on a private
network); `deploy/install.sh` passes both on. Without either, set one up on
the Components page. If that registry needs a login
to pull, add it under [Private registries](/guide/registries).
