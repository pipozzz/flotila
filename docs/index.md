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
