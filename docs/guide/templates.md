# Templates

A template deploys an app with its database in one step, already labelled
for rollouts. Built in: **Ghost** (MySQL), **WordPress** (MySQL), **n8n**
(PostgreSQL), **Plausible Analytics** (PostgreSQL and ClickHouse), **Umami**
(PostgreSQL), **Uptime Kuma**; each database that can be backed up gets a
daily backup.

```
POST /api/templates/ghost/deploy
{"project": "sites", "environment": "production", "name": "news",
 "params": {"domain": "news.example.com"}, "dry_run": true}
```

creates the database `news-db` and the app `news` (label `template=ghost`),
so `{"selector": {"labels": {"template": "ghost"}}, "patch": {"image":
"ghost:5.120-alpine"}}` later upgrades every Ghost site in batches. A
template only creates: if an app or database of that name exists in the
environment, 409. After the deploy the instance is an ordinary app (edit
it, export it with the project).

A template is a fragment of a `flotila.yaml` environment with `${param}`
placeholders (`${name}` is the instance name). Admins add their own with
`PUT /api/templates/{name}` (YAML body); built-in names are reserved.

```yaml
name: whoami
title: Whoami
description: Test service
params:
  - {name: domain, required: true}
  - {name: version, default: v1.11}
  - {name: token, secret: true}          # generated when empty, never shown
apps:
  "${name}":
    image: "traefik/whoami:${version}"
    env: {TOKEN: "${token}"}
    services: [{name: web, port: 80, domains: ["${domain}"]}]
```

Apps that do not read a connection URL get its parts from a link:
`databases: [{db: news-db, env_parts: {host: DB_HOST, port: DB_PORT,
user: DB_USER, password: DB_PASSWORD, database: DB_NAME}}]` (also
`hostport`), next to the URL in `env` (default `DATABASE_URL`).
