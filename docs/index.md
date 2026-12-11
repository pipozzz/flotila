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
      text: Install
      link: /guide/install
    - theme: alt
      text: Concepts
      link: /guide/concepts
    - theme: alt
      text: GitHub
      link: https://github.com/pipozzz/flotila
features:
  - title: No database
    details: State lives in Nomad Variables (Raft-replicated). The control plane is stateless; run two or more replicas.
  - title: HA edge and TLS
    details: Caddy on every edge node, routes rendered from the Consul catalog (healthy instances only). Certificates shared in Consul; HTTP-01 or DNS-01, wildcards.
  - title: Apps from images or git
    details: Zero-downtime deploys with canaries and auto-revert. Builds with rootless BuildKit, push webhooks, one-click rollback.
  - title: Databases
    details: Postgres, MySQL and Redis in one click, linked into apps without the password in the job spec. restic backups, restore and prod → staging clones.
  - title: Projects as code
    details: Export, plan and apply a flotila.yaml, a Terraform provider, and import from docker-compose.
  - title: Fleet operations
    details: Labels and batched rollouts with pre-change backups, image watches, templates (Ghost, WordPress, n8n …), pull request previews.
  - title: Users and sign-in
    details: Roles and project limits, API tokens, audit log, two-factor sign-in and single sign-on (OpenID Connect, GitHub).
  - title: From a bare server
    details: One command turns a fresh Debian or Ubuntu server into a Nomad + Consul + flotila node, and prints the command for the next one.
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
      <figcaption><b>A database.</b> Postgres, MySQL or Redis with backups, credentials on request and linked apps.</figcaption>
    </figure>
    <figure>
      <a class="shot-light" href="/screenshots/templates-light.webp" target="_blank"><img src="/screenshots/templates-light.webp" width="1440" height="900" alt="Templates" loading="lazy"></a>
      <a class="shot-dark" href="/screenshots/templates-dark.webp" target="_blank"><img src="/screenshots/templates-dark.webp" width="1440" height="900" alt="Templates" loading="lazy"></a>
      <figcaption><b>Templates.</b> Ghost, WordPress, n8n and more, each an app with its database in one step, plus your own in YAML.</figcaption>
    </figure>
  </div>
</section>
