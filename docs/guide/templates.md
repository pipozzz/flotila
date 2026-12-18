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

A template may carry a `version:` (quoted, e.g. `"1.2.0"`). Apps deployed
from it then also get the label `template-version`.

## Registries

A registry is a repository of templates that flotila fetches, so a new
template needs no new flotila release. Admins add one on the Templates page
(*Registries*) or with the API:

```
PUT /api/template-registries/official
{"url": "https://github.com/pipozzz/flotila-templates", "ref": "main",
 "public_key": "qhGru9XXLsTEfC0nfHoO2oM6Dyjyk4pvogNY3nQ5iTc=", "refresh_hours": 24}
```

That one is the official registry,
[pipozzz/flotila-templates](https://github.com/pipozzz/flotila-templates):
the built-in templates plus new ones and updates between flotila releases,
with an index signed by its CI. The Templates page offers it with
*Add the official registry*. The built-in templates stay in flotila as the
offline fallback.

- `url`: a GitHub repository (read at `ref`: a branch, tag or commit;
  default `main`), or any http(s) URL of a folder that serves
  `index.json`.
- `ref`: a tag or a commit pins the registry: refreshes then see nothing new
  until you change it.
- `public_key` (optional): an ed25519 key; `index.json.sig` must verify
  with it, or the refresh fails.
- `refresh_hours`: how often a background refresh runs (default 24; `0`
  only on demand, `POST /api/template-registries/{name}/refresh`).

flotila keeps a copy of every registry template in Nomad Variables: the
gallery and deploys never wait on the registry, and a failed refresh keeps
the last good copy (the registry shows the error). A template whose file
does not match the index is skipped and keeps its previous copy.

Registry templates are deployed as `registry:name`
(`POST /api/templates/official:ghost/deploy`). A bare name resolves to a
custom template, then a registry template, then a built-in one, so a
registry that ships `ghost` replaces the built-in Ghost (which comes back
when the registry is removed). The label stays `template=ghost` either way.

### Making a registry

```
templates/<name>/template.yaml    the template, with name: <name> and version:
templates/<name>/README.md        optional, for people browsing the repository
index.json                        generated
index.json.sig                    generated when signing
```

```sh
flotila templates keygen -o registry.key   # once; prints the public key
flotila templates index -dir . -key registry.key
```

`flotila templates index` checks every template like the server does
(params, placeholders, a valid sample expansion), requires a version and a
name equal to the directory, and writes `index.json` with each file's path,
version and sha256 (and `index.json.sig` with `-key`). Run it in CI on each
push, with the private key as a CI secret, and commit the result; bump a
template's `version` whenever it changes.
