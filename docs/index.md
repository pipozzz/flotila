---
layout: home
hero:
  name: flotila
  text: A small PaaS on Nomad
  tagline: Git push or an image, a domain, a database. One Go binary, no database of its own, and apps keep serving when the control plane is down.
  image:
    src: /logo.svg
    alt: flotila
  actions:
    - theme: brand
      text: Get started
      link: /guide/getting-started
    - theme: alt
      text: Install
      link: /guide/install
    - theme: alt
      text: Concepts
      link: /guide/concepts
    - theme: alt
      text: Production
      link: /guide/production
    - theme: alt
      text: GitHub
      link: https://github.com/pipozzz/flotila
features:
  - title: No database of its own
    details: State lives in Nomad Variables (Raft-replicated). The control plane is stateless with two or more replicas, and apps, routing, TLS and backups keep working when it is down.
    link: /guide/concepts
    linkText: Read more
  - title: Apps from images, git or a folder
    details: Dockerfile or Railpack builds with BuildKit and a build cache, static sites, uploads with flotila deploy -dir. GitHub, GitLab and Gitea connections with pull request previews.
    link: /guide/builds
    linkText: Read more
  - title: Deploys you can trust
    details: Canary and blue-green deploys, verification that rolls back, approvals, freezes, policies, image scanning and signatures, deploy history with diffs and why a deploy failed.
    link: /guide/canary
    linkText: Read more
  - title: Databases and services
    details: Postgres (pgvector, PostGIS, TimescaleDB), MySQL, MariaDB, MongoDB, Redis, ClickHouse, libSQL, S3, Meilisearch, NATS, RabbitMQ, Qdrant and Redpanda. Replicas with failover, a pooler, query insights and a SQL console.
    link: /guide/databases
    linkText: Read more
  - title: Backups and copies of data
    details: restic backups of databases and volumes with retention and a second repository, point-in-time recovery, restore drills and dumps. Previews and environment copies get masked data.
    link: /guide/previews
    linkText: Read more
  - title: HA edge and TLS
    details: Caddy on every edge node with ACME certificates and wildcards, edge DNS, a WAF, rate limits, sign-in in front of apps, CrowdSec, TCP services and sleeping apps.
    link: /guide/edge
    linkText: Read more
  - title: See what runs
    details: Central logs, tracing, metrics history, traffic analytics, a service map, SLOs, uptime checks and public status pages with subscribers.
    link: /guide/logs
    linkText: Read more
  - title: Alerts and on-call
    details: Alert rules to Slack, Teams, email, PagerDuty and more, on-call schedules with escalation, daily or weekly digests, and platform health checks with flotila doctor.
    link: /guide/notifications
    linkText: Read more
  - title: Scaling and cost
    details: App autoscaling and scheduled scaling, cluster autoscaling on Hetzner Cloud, placement, quotas, right-sizing, cost estimates and budgets.
    link: /guide/costs
    linkText: Read more
  - title: Projects as code
    details: A flotila.yaml to export, plan and apply, GitOps from a repository, a Terraform provider, docker-compose import, a CLI, keyless CI deploys and an MCP endpoint for AI agents.
    link: /guide/as-code
    linkText: Read more
  - title: Users and access
    details: Roles per project and teams, single sign-on (OpenID Connect, GitHub, SAML) with SCIM, passkeys and two-factor sign-in, just-in-time access, an audit log and terminal recording.
    link: /guide/access
    linkText: Read more
  - title: From a bare server
    details: One command turns a fresh Debian or Ubuntu server into a Nomad + Consul + flotila node. Rolling upgrades node by node and disaster recovery from backups.
    link: /guide/getting-started
    linkText: The 15-minute tutorial
---

<section class="shots">
  <h2>A look inside</h2>
  <p>The UI on its demo data: every screen works the same against a real cluster.</p>
  <figure>
    <a class="shot-light" href="/screenshots/environment-light.webp" target="_blank"><img src="/screenshots/environment-light.webp" width="1440" height="900" alt="An environment"></a>
    <a class="shot-dark" href="/screenshots/environment-dark.webp" target="_blank"><img src="/screenshots/environment-dark.webp" width="1440" height="900" alt="An environment"></a>
    <figcaption><b>An environment.</b> Apps, their domains and instances, and the databases they are linked to, with live status.</figcaption>
  </figure>
  <div class="grid">
    <figure>
      <a class="shot-light" href="/screenshots/overview-light.webp" target="_blank"><img src="/screenshots/overview-light.webp" width="1440" height="900" alt="Overview" loading="lazy"></a>
      <a class="shot-dark" href="/screenshots/overview-dark.webp" target="_blank"><img src="/screenshots/overview-dark.webp" width="1440" height="900" alt="Overview" loading="lazy"></a>
      <figcaption><b>Overview.</b> Every project and environment, and what needs attention.</figcaption>
    </figure>
    <figure>
      <a class="shot-light" href="/screenshots/app-light.webp" target="_blank"><img src="/screenshots/app-light.webp" width="1440" height="900" alt="An app" loading="lazy"></a>
      <a class="shot-dark" href="/screenshots/app-dark.webp" target="_blank"><img src="/screenshots/app-dark.webp" width="1440" height="900" alt="An app" loading="lazy"></a>
      <figcaption><b>An app.</b> Live CPU and memory per instance, logs, a shell, builds and cron jobs.</figcaption>
    </figure>
    <figure>
      <a class="shot-light" href="/screenshots/database-light.webp" target="_blank"><img src="/screenshots/database-light.webp" width="1440" height="900" alt="A database" loading="lazy"></a>
      <a class="shot-dark" href="/screenshots/database-dark.webp" target="_blank"><img src="/screenshots/database-dark.webp" width="1440" height="900" alt="A database" loading="lazy"></a>
      <figcaption><b>A database.</b> Postgres, MySQL, Redis and more, with backups, credentials on request and linked apps.</figcaption>
    </figure>
    <figure>
      <a class="shot-light" href="/screenshots/templates-light.webp" target="_blank"><img src="/screenshots/templates-light.webp" width="1440" height="900" alt="Templates" loading="lazy"></a>
      <a class="shot-dark" href="/screenshots/templates-dark.webp" target="_blank"><img src="/screenshots/templates-dark.webp" width="1440" height="900" alt="Templates" loading="lazy"></a>
      <figcaption><b>Templates.</b> Ghost, WordPress, n8n and more, each an app with its database in one step, plus your own in YAML.</figcaption>
    </figure>
  </div>
</section>
