# Install

A fresh Debian 12/13 or Ubuntu 22.04/24.04 server (amd64 or arm64, 2 GB
RAM or more) with a private address (private network, WireGuard or
Tailscale). First node:

```sh
curl -fsSL https://raw.githubusercontent.com/pipozzz/flotila/main/deploy/bootstrap.sh \
  | sudo sh -s -- --domain admin.example.com --email ops@example.com
```

It installs Docker, Nomad and Consul (HashiCorp apt repo), configures them
for one node that grows to three servers (gossip encryption, Nomad ACLs,
strict client introduction), installs flotila from the latest release
(`ghcr.io/pipozzz/flotila`, `flotila-caddy`) and makes the node an edge.
Then it prints how to sign in and the command for the next node:

```sh
curl -fsSL https://raw.githubusercontent.com/pipozzz/flotila/v0.1.0/deploy/bootstrap.sh | sudo sh -s -- \
  --join 10.0.0.2 --keys '<nomad key>:<consul key>' --intro-token '<jwt, 24 h>'
```

Nodes 2 and 3 become servers, later ones clients (`--server`, `--client`);
every node is an edge unless `--no-edge`. A new join command:
`... | sudo sh -s -- --join-command` on the first node. Other flags:
`--version`, `--private-ip`, `--cpu-total-compute`; `--help`. Re-running is
safe and changes only what differs. Secrets and tokens: `/etc/flotila`
(root only).

- Nomad and Consul listen on the private address only (Consul's HTTP API on
  loopback); without one the script stops (`--private-ip`, `--allow-public`).
  Task ports are published on the private interface, so only the edge's 80
  and 443 face the internet. Point the domains at the edge nodes.
- Not done for you: a firewall, Consul ACLs and Nomad mTLS (keep the private
  network trusted), backups (`RESTIC_*`).
- Two servers have no fault tolerance (losing either stops changes): add the
  third soon.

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
  config { volumes { enabled = true } }   # volume backups
}
telemetry {
  publish_allocation_metrics = true       # CPU and memory graphs
}
```

Builds need a registry: `FLOTILA_REGISTRY` (and
`FLOTILA_REGISTRY_INSECURE=true` for a plain-HTTP registry on a private
network); `deploy/install.sh` passes both on.
