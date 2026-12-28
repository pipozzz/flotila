---
layout: home
hero:
  name: flotila
  text: A PaaS on your own servers
  tagline: Git push or an image, a domain, a database. From one server to a highly available cluster on HashiCorp Nomad, and your apps keep serving even when flotila itself is down.
  image:
    src: /logo.svg
    alt: flotila
  actions:
    - theme: brand
      text: Get started in 15 minutes
      link: /guide/getting-started
    - theme: alt
      text: All features
      link: /features
    - theme: alt
      text: How it works
      link: '#how-it-works'
    - theme: alt
      text: Production
      link: /guide/production
    - theme: alt
      text: GitHub
      link: https://github.com/pipozzz/flotila
features:
  - title: Deploy from git, an image or a folder
    details: Dockerfile or Railpack builds with BuildKit, static sites, uploads with flotila deploy -dir. GitHub, GitLab and Gitea connections with pull request previews, cron jobs and a release command.
    link: /guide/builds
    linkText: Builds
  - title: Deploys you can undo
    details: Rolling, canary and blue-green deploys, health checks and verification that roll back on failure, deploy history with diffs, approvals and freezes, and an explanation of why a deploy failed.
    link: /guide/canary
    linkText: Canary and blue-green
  - title: Add-ons in one click
    details: Postgres with pgvector, PostGIS or TimescaleDB, MySQL, MariaDB, MongoDB, Redis, Valkey, ClickHouse, libSQL, plus S3, NATS, RabbitMQ, Qdrant, Meilisearch and Redpanda. Linking one hands the app its URL, like DATABASE_URL.
    link: /guide/databases
    linkText: Add-ons
  - title: Backups you can restore
    details: restic backups of databases and volumes to S3-compatible storage with retention and a second repository, point-in-time recovery for Postgres, scheduled restore drills, and disaster recovery of the whole cluster.
    link: /guide/disaster-recovery
    linkText: Disaster recovery
  - title: Templates for the rest
    details: Ghost, WordPress, n8n, Nextcloud, Grafana and many more (23 built in, over 170 in the official registry), with databases linked and secrets generated. Save your own app as one, too.
    link: /guide/templates
    linkText: Templates
  - title: Edge, domains and TLS
    details: Caddy on every edge node with Let's Encrypt certificates and wildcards, edge DNS, a WAF, rate limits, sign-in in front of apps, TCP and UDP ports, and idle apps that sleep until the next request.
    link: /guide/edge
    linkText: The edge
  - title: See it, get paged
    details: Central logs, tracing, metrics history, uptime checks and public status pages, SLOs, and alerts to Slack, email, PagerDuty and more, with on-call schedules and escalation.
    link: /guide/notifications
    linkText: Alerts and on-call
  - title: Built for a team
    details: Projects and environments, roles per project, single sign-on (OpenID Connect, GitHub, SAML) with SCIM, passkeys and two-factor sign-in, an audit log and recorded terminal sessions.
    link: /guide/sign-in
    linkText: Users and sign-in
  - title: Everything as code
    details: Export, plan and apply a flotila.yaml or follow it from a repository with GitOps, a Terraform provider, keyless deploys from CI, and imports from docker-compose, Heroku, Render and Kubernetes.
    link: /guide/as-code
    linkText: Projects as code
  - title: At home in the terminal
    details: flotila ui shows your apps live, with logs, a shell, deploy and rollback one key away. The CLI creates and edits every record, prints JSON for scripts and calls any route of the API.
    link: /guide/cli
    linkText: Command line
  - title: AI agents welcome
    details: An MCP endpoint lets Claude and other agents read, diagnose and deploy with a token limited to the projects and scopes you choose, under the same roles, approvals and audit log as people.
    link: /guide/mcp
    linkText: MCP
  - title: Run it yourself, calmly
    details: One command turns a bare Debian or Ubuntu server into a node. Rolling upgrades node by node, health checks with flotila doctor, autoscaling, quotas and cost estimates.
    link: /guide/cluster
    linkText: The cluster
---

## How it works

<div class="how">
<svg viewBox="0 0 800 420" role="img" aria-labelledby="how-title how-desc" xmlns="http://www.w3.org/2000/svg">
<title id="how-title">How flotila works</title>
<desc id="how-desc">Visitors reach the edge (Caddy), which proxies to the apps running as Nomad jobs. You talk to the flotila control plane, which talks to the Nomad API; its state is in Nomad Variables. The control plane is not on the path of requests.</desc>
<defs>
<marker id="how-a-data" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse"><path d="M0 0L10 5L0 10z" class="head-data"/></marker>
<marker id="how-a-ctl" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse"><path d="M0 0L10 5L0 10z" class="head-ctl"/></marker>
</defs>
<rect x="20" y="16" width="220" height="56" rx="10" class="box"/>
<text x="130" y="40" class="t">Visitors</text>
<text x="130" y="59" class="s">https://shop.example.com</text>
<rect x="20" y="112" width="220" height="68" rx="10" class="box edge"/>
<text x="130" y="138" class="t">Edge: Caddy on edge nodes</text>
<text x="130" y="157" class="s">TLS, routes to healthy instances</text>
<text x="130" y="172" class="s">from the Consul catalog</text>
<rect x="20" y="222" width="460" height="182" rx="12" class="area"/>
<text x="36" y="246" class="t l">Apps and databases = plain Nomad jobs</text>
<rect x="36" y="262" width="130" height="50" rx="8" class="box app"/>
<text x="101" y="284" class="t">web ×3</text>
<text x="101" y="301" class="s">spread over nodes</text>
<rect x="180" y="262" width="130" height="50" rx="8" class="box app"/>
<text x="245" y="284" class="t">worker ×2</text>
<text x="245" y="301" class="s">no port</text>
<rect x="324" y="262" width="140" height="50" rx="8" class="box app"/>
<text x="394" y="284" class="t">postgres</text>
<text x="394" y="301" class="s">host volume</text>
<rect x="36" y="326" width="428" height="62" rx="8" class="box"/>
<text x="250" y="350" class="t">Builds, backups, cron jobs</text>
<text x="250" y="368" class="s">Nomad batch and periodic jobs: BuildKit, restic to S3</text>
<rect x="540" y="16" width="240" height="56" rx="10" class="box"/>
<text x="660" y="40" class="t">You</text>
<text x="660" y="59" class="s">UI, CLI, git push, Terraform</text>
<rect x="540" y="112" width="240" height="68" rx="10" class="box cp"/>
<text x="660" y="138" class="t">flotila control plane</text>
<text x="660" y="157" class="s">one Go binary, API + UI</text>
<text x="660" y="172" class="s">2+ stateless replicas</text>
<rect x="540" y="222" width="240" height="68" rx="10" class="box"/>
<text x="660" y="248" class="t">Nomad servers (Raft)</text>
<text x="660" y="267" class="s">Variables: all of flotila's state,</text>
<text x="660" y="282" class="s">no database of its own</text>
<rect x="540" y="336" width="240" height="56" rx="10" class="box"/>
<text x="660" y="360" class="t">Consul</text>
<text x="660" y="379" class="s">service catalog, certificates</text>
<line x1="130" y1="72" x2="130" y2="110" class="data" marker-end="url(#how-a-data)"/>
<line x1="101" y1="180" x2="101" y2="260" class="data" marker-end="url(#how-a-data)"/>
<line x1="660" y1="72" x2="660" y2="110" class="ctl" marker-end="url(#how-a-ctl)"/>
<line x1="660" y1="180" x2="660" y2="220" class="ctl" marker-end="url(#how-a-ctl)"/>
<text x="670" y="205" class="s l">Nomad API</text>
<line x1="540" y1="256" x2="482" y2="256" class="ctl" marker-end="url(#how-a-ctl)"/>
<text x="511" y="248" class="s">runs</text>
<line x1="482" y1="364" x2="538" y2="364" class="data" marker-end="url(#how-a-data)"/>
<text x="510" y="356" class="s">register</text>
</svg>
<p class="how-legend"><span class="k data"></span> keeps working when every control-plane replica is down <span class="k ctl"></span> changes: deploys, settings, new apps</p>
</div>

- **The edge is a Caddy `system` job** on the nodes you mark as edges. Its
  routes are rendered by Nomad from the Consul catalog, so a request never
  passes through flotila, and an instance that fails its health check
  leaves the routes in seconds. Certificates are shared through Consul, so
  any edge node can answer for any domain.
- **Every app and database is a plain Nomad job** you can read with
  `nomad job status`: one job per app, one task group per service. Builds,
  backups and cron jobs are Nomad batch and periodic jobs too.
- **The control plane is stateless.** It keeps everything in Nomad
  Variables, replicated by Nomad's Raft, and any replica answers any
  request. If all of them stop, apps, routing, TLS and backups keep
  working; only changes wait until one is back.

More in [Concepts](/guide/concepts) and the [design notes](/reference/design).

## Quick start

On a fresh Debian 12/13 or Ubuntu 22.04/24.04/26.04 server (4 GB of memory or
more) with DNS for `admin.example.com` pointing at it:

```sh
curl -fsSL https://flotila.dev/bootstrap.sh \
  | sudo sh -s -- --domain admin.example.com --email you@example.com
```

It checks the server first (memory, disk, ports, DNS, outbound access,
clock), installs Docker, Nomad and Consul with ACLs, mTLS and a firewall,
and ends with a summary. Then open **https://admin.example.com** and sign
in with the install token it names (`sudo cat /etc/flotila/flotila-token`):
the **Setup** page creates your own admin account with two-factor sign-in
and walks you through backups, alerts and a first project. On your own
machine:

```sh
curl -fsSL https://flotila.dev/cli.sh | sh
flotila login https://admin.example.com   # approve in the browser
flotila ui                                # your apps, live in the terminal
```

The [tutorial](/guide/getting-started) takes it from here to an HTTPS app
built from git with Postgres and backups, in about fifteen minutes. A
second and third server turn it into a cluster that keeps running when
one of them is lost: see [Install](/guide/install#a-cluster).

## How it compares

flotila is not the right tool for everyone. An honest map:

| | What it is | Choose it over flotila when | Choose flotila when |
|---|---|---|---|
| **Heroku** | A fully managed PaaS | you never want to run a server, and the add-on marketplace is worth the price | you want your own servers at server prices, with the data on them; `flotila import heroku` reads a Procfile and `app.json` |
| **Coolify** | A self-hosted PaaS on Docker with a very large one-click catalog and a big community | one or a few servers are enough and you want the most travelled path | the platform must survive losing a server: flotila's state is in Nomad's Raft, its control plane runs as several replicas, and Nomad moves apps off a failed node |
| **Dokku** | Heroku-style `git push` on one server, small and proven for a decade | one server is all you need and you want the fewest moving parts | you need several nodes with failover, a UI for a team, roles and SSO |
| **Kamal** | Deploys containers over SSH from your machine or CI, with no control plane | you want nothing running but your containers and a proxy, configured in the repository | you want managed databases with backups, previews, alerts and a UI, and apps rescheduled when a server dies |
| **Nomad alone** | HashiCorp's scheduler for any workload | you want full control of every job spec, or run what flotila does not model (system jobs, service mesh, other task drivers) | you want builds, domains, TLS, databases, backups and users without writing them yourself; flotila also [installs on an existing cluster](/guide/install#on-an-existing-cluster) next to your own jobs |

What it costs you: flotila needs Nomad and Consul (the bootstrap installs
and upgrades them, but they are two more systems to understand, under
HashiCorp's Business Source License), 4 GB of memory on the first server
(2 GB on the others), and three servers before losing one stops nothing. It is a young project
with a small community.

<section class="shots">
  <h2>A look inside</h2>
  <p>The UI on its demo data: every screen works the same against a real cluster.</p>
  <figure>
    <a class="shot-light" href="/screenshots/environment-light.webp" target="_blank"><img src="/screenshots/environment-light.webp" width="1440" height="900" alt="An environment"></a>
    <a class="shot-dark" href="/screenshots/environment-dark.webp" target="_blank"><img src="/screenshots/environment-dark.webp" width="1440" height="900" alt="An environment"></a>
    <figcaption><b>An environment.</b> Apps, their domains and instances, and the add-ons they are linked to, with live status.</figcaption>
  </figure>
  <div class="grid">
    <figure>
      <a class="shot-light" href="/screenshots/app-light.webp" target="_blank"><img src="/screenshots/app-light.webp" width="1440" height="900" alt="An app" loading="lazy"></a>
      <a class="shot-dark" href="/screenshots/app-dark.webp" target="_blank"><img src="/screenshots/app-dark.webp" width="1440" height="900" alt="An app" loading="lazy"></a>
      <figcaption><b>An app.</b> Live CPU and memory per instance, logs, a shell, builds and cron jobs.</figcaption>
    </figure>
    <figure>
      <a class="shot-light" href="/screenshots/database-light.webp" target="_blank"><img src="/screenshots/database-light.webp" width="1440" height="900" alt="A database" loading="lazy"></a>
      <a class="shot-dark" href="/screenshots/database-dark.webp" target="_blank"><img src="/screenshots/database-dark.webp" width="1440" height="900" alt="A database" loading="lazy"></a>
      <figcaption><b>A database.</b> Backups, credentials on request and the apps linked to it.</figcaption>
    </figure>
  </div>
  <figure class="term">
    <TerminalUi />
    <figcaption><b>The same in a terminal.</b> <code>flotila ui</code> shows apps and add-ons live; logs, a shell, deploy and rollback are one key away. <a href="/guide/cli#terminal-ui">Terminal UI</a></figcaption>
  </figure>
  <p class="shots-more"><a href="/features">All features, with a screenshot of each →</a></p>
</section>

## Maturity

flotila is at **0.x**. Its HTTP API, `flotila.yaml`, the Terraform
provider and the stored state are kept compatible wherever possible, and
every release lists what needs your attention first, under **Breaking /
action needed**. Read [Stability](/reference/stability) for what is
covered, the
[CHANGELOG](https://github.com/pipozzz/flotila/blob/main/CHANGELOG.md) for
what changed, and the
[security policy](https://github.com/pipozzz/flotila/blob/main/SECURITY.md)
to report a vulnerability. Apache License 2.0.
