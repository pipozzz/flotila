<p align="center">
  <a href="https://flotila.dev/"><img src="docs/public/logo.svg" width="96" height="96" alt=""></a>
</p>
<h1 align="center">flotila</h1>
<p align="center">A small PaaS on HashiCorp Nomad: git push or an image, a domain, a database.<br>
<a href="https://flotila.dev/"><b>Documentation</b></a> ·
<a href="https://flotila.dev/guide/getting-started">Tutorial</a> ·
<a href="https://flotila.dev/guide/install">Install</a> ·
<a href="https://github.com/pipozzz/flotila/releases">Releases</a></p>

Lightweight and HA by design:

- **No database.** State lives in Nomad Variables (Raft-replicated).
- **Stateless control plane** (one Go binary, API + UI), run 2+ replicas.
- **HA edge**: Caddy `system` job, routes rendered by Nomad from Consul
  service tags (healthy instances only), so routing and TLS keep working while
  the control plane is down. Requires Nomad + Consul.
- **TLS**: certs shared in Consul KV; HTTP-01 or DNS-01 with any number of DNS
  providers (Cloudflare, Route 53, DigitalOcean, Hetzner built in), per zone,
  plus wildcards.
- **Zero-downtime deploys**: canary + auto-promote + auto-revert; env/secret
  changes roll out as new job versions.
- **Build from git**: BuildKit (rootless, no privileged containers) as a
  Nomad batch job, pushes to the registry; push webhooks (GitHub/GitLab);
  a reconciler on every replica deploys successful builds.
- **Databases**: Postgres, MySQL, Redis in one click, on a Nomad host volume,
  with backups and restore (also into another database: clone prod → staging);
  linking injects `DATABASE_URL` into the app.
- **Users & roles**: admin / deployer / viewer, password sessions and
  per-user API tokens for CI, audit log; still no database.
- **Backups**: periodic restic jobs (Postgres dumps, host volumes) and Nomad
  Raft snapshots to S3.

## Install

New here? The [tutorial](https://flotila.dev/guide/getting-started) goes
from a bare server to an HTTPS app with Postgres and git builds in about
15 minutes.

A fresh Debian 12/13 or Ubuntu 22.04/24.04 server (amd64 or arm64, 4 GB
RAM and 20 GB disk or more). One server with only a public IPv4 is enough:
without a private address it runs as a single node (Nomad and Consul on a
dummy interface only the server reaches). For a cluster, give the servers a
private network (or WireGuard, Tailscale). A preflight checks memory, disk,
ports, DNS, outbound access and the clock before anything is installed, and
the run ends with a summary: URL, how to sign in, what is still to set up.
First node:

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
`--no-firewall`; `--help`. Re-running is
safe and changes only what differs. Secrets and tokens: `/etc/flotila`
(root only).

- Nomad and Consul listen on the private address only (Consul's HTTP API on
  loopback); without one the first node becomes a single node (above) and
  a joining node stops (`--private-ip`, `--allow-public`).
  Task ports are published on the private interface, so only the edge's 80
  and 443 face the internet. Point the domains at the edge nodes.
- The join command carries no keys: a 24 h ACL token that can read only the
  join bundle (gossip keys, agent certificates, an introduction token) and
  the pin of the servers' HTTPS key, so the bundle travels over verified TLS.
- Backups (databases, volumes and an hourly Raft snapshot, to restic):
  `--backup-repo s3:... --backup-access-key ... --backup-secret-key-file FILE`
  on the first node (kept in `/etc/flotila/backup.env`: copy it off the
  cluster), or later on the System page. Without one the run ends with a
  NO BACKUPS warning.
- Consul ACLs deny by default: anonymous requests may only read the catalog,
  the edge has a token for its certificates, job services register through
  Nomad workload identity.
- Two servers have no fault tolerance (losing either stops changes): add the
  third soon.

The `flotila` CLI (Linux, macOS):

```sh
curl -fsSL https://flotila.dev/cli.sh | sh
```

More: [install on an existing cluster](https://flotila.dev/guide/install#on-an-existing-cluster),
[concepts](https://flotila.dev/guide/concepts),
[API](https://flotila.dev/reference/api),
[design](DESIGN.md), [development and tests](https://flotila.dev/reference/development),
[stability](https://flotila.dev/reference/stability).
What changed in each release: [CHANGELOG.md](CHANGELOG.md). Reporting a
vulnerability: [SECURITY.md](SECURITY.md).
The documentation lives in [`docs/`](docs/) (VitePress: `cd docs && npm ci && npm run dev`).

## License

[Apache License 2.0](LICENSE).
