<p align="center">
  <a href="https://flotila.dev/"><img src="docs/public/logo.svg" width="96" height="96" alt=""></a>
</p>
<h1 align="center">flotila</h1>
<p align="center">A PaaS on your own servers: git push or an image, a domain, a database.<br>
From one server to a highly available cluster on HashiCorp Nomad.<br>
<a href="https://flotila.dev/"><b>Documentation</b></a> ·
<a href="https://flotila.dev/demo/"><b>Live demo</b></a> ·
<a href="https://flotila.dev/guide/getting-started">Tutorial</a> ·
<a href="https://flotila.dev/guide/tour">15-minute tour</a> ·
<a href="https://flotila.dev/guide/production">Production guide</a> ·
<a href="https://github.com/pipozzz/flotila/releases">Releases</a></p>

flotila gives a team the Heroku experience on servers it owns: apps built
from a repository or an image, HTTPS on your domains, databases with
backups, previews, logs and alerts. Underneath, everything is a plain
Nomad job, and the platform is built so that **your apps keep serving
when flotila itself is down**.

## How it works

```
 visitors ──► edge: Caddy on edge nodes ──► apps and databases = Nomad jobs
              TLS, routes from the Consul       (spread over nodes, rescheduled
              catalog, healthy instances only    when a node fails)

 you (UI, CLI, git push, Terraform) ──► flotila control plane ──► Nomad API
                                        one Go binary, API + UI,     │
                                        2+ stateless replicas        ▼
                                                             Nomad Variables (Raft):
                                                             all of flotila's state
```

- **No database of its own.** State lives in Nomad Variables, replicated
  by Nomad's Raft; any control-plane replica serves any request.
- **Off the data path.** Requests go edge → app. If every control-plane
  replica stops, apps, routing, TLS and backups keep working; only
  changes wait.
- **Plain Nomad jobs.** Apps, the edge, builds, backups and cron jobs are
  Nomad jobs you can inspect with `nomad job status`.

## What you get

- **Deploys**: Dockerfile or Railpack builds with BuildKit, static sites,
  local folders (`flotila deploy -dir`), images from any registry; GitHub,
  GitLab and Gitea with pull request previews; rolling, canary and
  blue-green deploys that roll back on failure; approvals and freezes.
- **Add-ons** (databases and services): Postgres (with pgvector, PostGIS or
  TimescaleDB), MySQL, MariaDB, MongoDB, Redis, Valkey, ClickHouse,
  libSQL, S3 storage, NATS, RabbitMQ, Qdrant, Meilisearch and Redpanda;
  replicas with automatic failover (Postgres, MySQL, MariaDB), a connection pooler, query
  insights and a SQL console.
- **Backups**: restic to S3-compatible storage for databases, volumes and
  the cluster's own state, retention and a second repository, Postgres
  point-in-time recovery, restore drills, disaster recovery.
- **Edge**: Let's Encrypt certificates (wildcards too), edge DNS, a WAF,
  rate limits, sign-in in front of apps, TCP and UDP ports.
- **Observability**: central logs, tracing, metrics, uptime checks and
  status pages, SLOs, alerts to Slack, email, PagerDuty and more, on-call
  schedules.
- **Teams**: projects and environments, roles per project, SSO (OpenID
  Connect, GitHub, SAML) with SCIM, passkeys and 2FA, an audit log.
- **In the terminal**: `flotila ui` shows your apps live, with logs, a
  shell, deploy and rollback by key; the CLI creates and edits every
  record, prints JSON for scripts and calls any API route.
- **As code**: `flotila.yaml` export/plan/apply, GitOps, a Terraform
  provider, keyless deploys from CI, an MCP endpoint for AI agents, imports
  from docker-compose, Heroku, Render and Kubernetes.
- **Templates**: 23 built in and a demo app, more than 220 in the
  [official registry](https://pipozzz.github.io/flotila-templates/).

Every feature with a screenshot: [flotila.dev/features](https://flotila.dev/features).
The full tour: [flotila.dev](https://flotila.dev/).

## Quick start

A fresh Debian 12/13 or Ubuntu 22.04/24.04/26.04 server (amd64 or arm64, 4 GB
of memory and 20 GB of disk or more) with ports 80 and 443 open:

```sh
curl -fsSL https://flotila.dev/bootstrap.sh | sudo sh
```

It asks for a domain, an e-mail address and a bucket for backups; each can
be skipped, and without a domain the cluster gets a temporary name. In a
script, pass flags instead (`| sudo sh -s -- --domain admin.example.com
--email ops@example.com`) and it asks nothing. A preflight checks memory, disk, ports, DNS, outbound access and the
clock before anything is installed. Then it installs Docker, Nomad and
Consul (pinned versions, ACLs, mTLS between agents, a host firewall) and
flotila's latest release, and ends with a summary: what is left to set up
and a link that makes your admin account. The Setup page then offers
two-factor sign-in, a first app, the backup repository and a notification
channel.

The CLI, on your own machine (Linux, macOS):

```sh
curl -fsSL https://flotila.dev/cli.sh | sh
flotila login https://admin.example.com   # approve in the browser
flotila ui                                # your apps, live in the terminal
```

Next:

- [Tutorial](https://flotila.dev/guide/getting-started): from a bare
  server to an HTTPS app built from git with Postgres, in about 15 minutes.
- [A 15-minute tour](https://flotila.dev/guide/tour): deploy the demo app
  ([`examples/hello`](examples/hello)) and try a canary, a rollback,
  traces, autoscaling on a queue, alerts and an SLO.
- [Production guide](https://flotila.dev/guide/production): what to set
  up before real traffic.
- [Install](https://flotila.dev/guide/install): backups at bootstrap
  (`--backup-repo`), growing to a cluster (servers 2 and 3 join with the
  command the first one prints), or
  [an existing Nomad cluster](https://flotila.dev/guide/install#on-an-existing-cluster).

One server is a single point of failure; three servers survive losing
one. Re-running `bootstrap.sh` is safe and changes only what differs.

## Maturity

flotila is at **0.x**: interfaces can still change between minor
releases, and each release lists what needs your attention first.

- [Stability](https://flotila.dev/reference/stability): what is kept
  compatible and how breaking changes are announced.
- [CHANGELOG.md](CHANGELOG.md): what changed in each release.
- [SECURITY.md](SECURITY.md): how to report a vulnerability.

## More

[Concepts](https://flotila.dev/guide/concepts) ·
[API](https://flotila.dev/reference/api) ·
[design](DESIGN.md) ·
[development and tests](https://flotila.dev/reference/development).
The documentation lives in [`docs/`](docs/) (VitePress:
`cd docs && npm ci && npm run dev`).

## License

[Apache License 2.0](LICENSE).
