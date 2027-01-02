# Templates

A template deploys an app with its database in one step, already labelled
for rollouts. Built in: **Ghost** (MySQL), **WordPress** (MySQL), **n8n**
(PostgreSQL), **Plausible Analytics** (PostgreSQL and ClickHouse), **Umami**
(PostgreSQL), **Uptime Kuma**, **Metabase**, **Gitea**, **listmonk**,
**Outline** (PostgreSQL and Redis), **Directus**, **Grafana**,
**Vaultwarden**, **Nextcloud** (PostgreSQL and Redis), **Mattermost**,
**Forgejo** (the ones from Gitea on with PostgreSQL), **PocketBase**
(SQLite on a volume), **Paperless-ngx**, **Baserow** and **Docmost**
(PostgreSQL and Redis), **NocoDB** (PostgreSQL), **Immich** (PostgreSQL
with pgvector and Redis) and **Actual Budget** (files on a volume); each
database that can be backed up gets a daily backup.

The search above the templates looks in their names, descriptions, images and
databases: `analytics clickhouse` finds Plausible.

One more is flotila's own: **flotila hello (demo)** (`hello`) builds the demo
app from flotila's repository (`examples/hello`, so it needs the build
registry) with PostgreSQL and Redis, a worker scaled on its queue, a
release command, a cron job, metrics, traces, an SLO and canary deploys.
[The 15-minute tour](/guide/tour) uses it.

| Template | Image (default tag) | What it needs after the deploy |
|---|---|---|
| `metabase` | `metabase/metabase:v0.66.2` | The setup wizard at the domain creates the admin. About 1.5 GB of memory; the first start takes minutes. |
| `gitea` | `gitea/gitea:28.5.0` | Register: the first account is the admin. Repositories on a volume; clone over HTTPS (SSH is off). |
| `listmonk` | `listmonk/listmonk:v6.2.0` | The release command installs (`--install --idempotent`) and upgrades the schema; the first visitor creates the admin; set the Root URL and SMTP in Settings. |
| `outline` | `outlinewiki/outline:1.13.0` | A sign-in provider in the env (OpenID Connect, Google, Slack, Microsoft, or SMTP for email links): Outline has no passwords. Attachments on a volume (`FILE_STORAGE=local`); migrations run on start. |
| `directus` | `directus/directus:12.7.0` | `/admin` creates the first admin. Uploads on a volume; the image installs and migrates the database on start. |
| `grafana` | `grafana/grafana:13.4.0` | Sign in as `admin` / `admin` right away: Grafana asks for a new password at once. Dashboards and users in PostgreSQL, plugins on a volume. |
| `vaultwarden` | `vaultwarden/server:1.38.0` | Create your account; the `signups` param (default `true`) sets `SIGNUPS_ALLOWED`, set it to `false` in the env once everyone has an account. `/admin` stays off until you set `ADMIN_TOKEN`. Attachments and the session key on a volume. |
| `nextcloud` | `nextcloud:35.0.4-apache` | The first visitor creates the admin (the database is configured). The first start copies Nextcloud onto its volume (`/var/www/html`, files included) and takes minutes; Redis holds the cache and file locks. `upload_limit` sets PHP's limit. |
| `mattermost` | `mattermost/mattermost-team-edition:12.2.1` | The first account becomes the system admin. Files and plugins on the `data` volume, `config.json` on the `config` volume; SMTP in the System Console. |
| `pocketbase` | `ghcr.io/muchobien/pocketbase:0.43.3` | The installer link in the app's logs (with the domain as its host), or `pocketbase superuser upsert EMAIL PASSWORD --dir=/pb_data` in the terminal, creates the first superuser. PocketBase publishes no image: this one is the widely used community build. SQLite on a volume: one instance. |
| `forgejo` | `codeberg.org/forgejo/forgejo:17.0.4` | Register: the first account is the admin. Repositories on a volume; clone over HTTPS (SSH is off). |
| `paperless` | `ghcr.io/paperless-ngx/paperless-ngx:3.6.3` | The first visitor creates the superuser. Documents on the `media` volume, the search index and classifier on `data`; Redis is the task queue. Upload in the web UI or the apps (no consume folder). `ocr_language` (default `eng`) and `time_zone` (default `UTC`) are params. About 2 GB of memory: OCR runs in the same container. |
| `nocodb` | `nocodb/nocodb:2026.12.0` | Sign up: the first account is the super admin. Bases in PostgreSQL (`DATABASE_URL`), attachments on a volume; mail needs `NC_SMTP_*`. |
| `baserow` | `baserow/baserow:3.0.2` | Sign up: the first account is the instance admin. The all-in-one image without its embedded PostgreSQL and Redis (`DATABASE_URL`, `REDIS_URL` set); uploads on a volume; about 2 GB of memory and a few minutes for the first start. |
| `docmost` | `docmost/docmost:0.98.2` | The first visitor creates the workspace and its owner. Attachments on a volume (`STORAGE_DRIVER=local`); mail needs `MAIL_DRIVER=smtp` and `SMTP_*`. |
| `immich` | `ghcr.io/immich-app/immich-server:v4.0.1` | The first visitor creates the admin; then sign in from the phone app with the domain. The database uses the pgvector image (`extensions: [vector]`, `DB_VECTOR_EXTENSION=pgvector`; Immich creates the extension). Machine learning is optional (see below). The library on a volume. |
| `actual-budget` | `actualbudget/actual-server:26.12.0` | Whoever opens it first sets the server password. Budgets are files on a volume: one instance. |

Secrets (encryption keys, `SECRET_KEY`s) are generated at deploy when left
empty. The ones that encrypt stored data (Metabase's `encryption_key`,
Gitea's, Forgejo's, Grafana's and Outline's `secret_key`) stay in the
app's env: keep them when you edit the app. Apps that keep their data on
a volume rather than in a database (Nextcloud's files, PocketBase's
SQLite, Vaultwarden's attachments, Paperless-ngx's documents, Immich's
photos, Actual Budget's budgets) are covered by [volume
backups](/guide/concepts#volume-backups) (`backup.kind: volumes`). Apps whose first
visitor becomes the admin should be opened right after the deploy. The `version` param picks another tag; a
template's notes, shown after the deploy, say where to sign in.

Each card in the gallery says how much memory the template reserves with its
default settings, add-ons included, so you can tell whether it fits before you
start. Sizes can be changed after the deploy.

Immich's machine learning (smart search, face recognition) runs in its own
image, `immich-machine-learning`, which the server calls over HTTP. It needs
about 3 GB of memory, so the template's `machine_learning` param (Yes/No,
default No) decides: Yes adds the app `<name>-ml` (port 3003, the models
cached on a volume) and sets `IMMICH_CONFIG_MACHINE_LEARNING_ENABLED=true`
and <code v-pre>IMMICH_CONFIG_MACHINE_LEARNING_URLS=${{&lt;name&gt;-ml.INTERNAL_URL}}</code>
in the server's env: a [service address](/guide/env#references) inside the
cluster. To turn it on later, deploy that image the same way and set the two
keys.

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
it, export it with the project). In the UI the form's **After the deploy**
card shows the template's notes with what you type filled in (a value not
given yet, or a secret one, stays a placeholder named after its field).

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
  - {name: app_key, secret: true, length: 32}  # hex characters (default 64)
apps:
  "${name}":
    image: "traefik/whoami:${version}"
    env: {TOKEN: "${token}", APP_KEY: "${app_key}"}
    services: [{name: web, port: 80, domains: ["${domain}"]}]
```

Apps that do not read a connection URL get its parts from a link:
`addons: [{addon: news-db, env_parts: {host: DB_HOST, port: DB_PORT,
user: DB_USER, password: DB_PASSWORD, database: DB_NAME}}]` (also
`hostport`), next to the URL in `env` (default `DATABASE_URL`).

A param may list `options` (a select in the UI; the value must be one of
them, the default the first unless `default` names another). An app or a
database with `when: "${param}"` is created only when the filled value is
true (`true`, `yes`, `on` or `1`), and an env value (an app's or a
service's) may be `{when, value, else}`: `value` when true, `else` (or no
key at all) when not:

```yaml
params:
  - {name: worker, options: ["false", "true"], default: "false"}
apps:
  "${name}-worker":
    when: "${worker}"
    image: "example/worker:1"
  "${name}":
    image: "example/web:1"
    env:
      WORKER_URL: {when: "${worker}", value: "${{${name}-worker.INTERNAL_URL}}"}
      QUEUE: {when: "${worker}", value: "redis", else: "inline"}
```

A template may carry a `version:` (quoted, e.g. `"1.2.0"`). Apps deployed
from it then also get the label `template-version`.

## Update an app from its template

Templates pin image tags and get new versions. An app deployed from a
template remembers where it came from: the template's ref and version,
the instance name, the params you gave that differ from their defaults
(a default the template changes in a newer version is followed) and how
the template set each setting. Secret params are never recorded, and an
update never generates them again: settings holding one keep the app's
value.

Every 15 minutes flotila compares each such app with its template. When
the template has a newer `version:` (or, for a template without
versions, expands differently), the app page shows a *Template update*
banner, the Templates page counts the apps that can update on each card
("2 apps can update") and a `template_update_available` notification
goes out once per version.

*Review…* lists what the newer version changes in the app, setting by
setting: a new image tag, new env keys (values are never shown), changed
resources, new or dropped services, cron entries and volumes. A setting
you changed since the deploy is marked *you changed this* and kept unless
you tick it. A new setting that needs a secret param (*needs a secret*)
is not applied; set it by hand. Linked databases are not changed: when
the template moves a database's version, the dialog says so and the
database's [minor version updates](/guide/database-replicas#minor-version-updates) or a major upgrade
do it.

Applying sends the chosen changes as one `PATCH` as you: approvals of a
protected environment, deploy freezes, policies and quotas apply as for
any change. *Back up the linked databases first* runs it as a one-app
[rollout](/guide/rollouts) instead, which backs them up before the change
and puts the old settings back when the deploy fails (a rollout changes
existing services only). After an update the newer version is the app's
baseline: changes you left out count as yours from then on. An update
that waits for an approval, or runs as a rollout, becomes the baseline
once the app has its changes (the banner says it is pending meanwhile).
The recorded param values are shown only to deployers whose token has
the `env` scope, since params often end up in env.

```
GET  /api/apps/{id}/template-update
POST /api/apps/{id}/template-update  {"changes": ["image", "env.NEW_KEY"], "backup": false}
GET  /api/template-updates
```

From the command line:

```sh
flotila apps template-update shop/prod/blog             # what would change
flotila apps template-update shop/prod/blog -apply      # the changes you did not make yourself
flotila apps template-update shop/prod/blog -apply -change services[web].memory_mb
flotila apps template-update shop/prod/blog -apply -all -backup
```

Not compared: linked databases, config files and `basic_auth` (stored as
hashes), and a git app's image (its builds). Apps deployed before this
feature, or created while waiting for an approval, have no record and
are not offered updates.

## Save an app as a template

An app that is set up well (services, resources, env keys, databases,
volumes, health checks) can become a template to stamp it out again: in
the app's menu, *Save as template*, or

```
POST /api/apps/{id}/template
{"name": "shop", "env": {"LOG_LEVEL": "input", "SENTRY_DSN": "omit"},
 "include_values": false, "save": true}
```

The answer is the template's YAML, its inputs (`inputs`: each param with
where it comes from) and `notes` on what was left out. Without `save` it
is only a preview; with `save: true` (admin, like `PUT
/api/templates/{name}`) it is stored as a custom template (409 if one of
that name exists, unless `replace: true`). From the command line:
`flotila templates save project/env/app [-name N] [-o file]` (`-o`
writes the file instead of saving it).

What the template gets:

- The app as `${name}`: its image (or git source, without a token),
  services, resources, volumes, health checks, cron jobs, release command,
  labels (a new `template` label), volume backups.
- Its linked databases, renamed after the instance: `shop-db` of the app
  `shop` becomes `${name}-db`, with their kind, version, resources and
  backup settings. Data is not copied.
- Every domain (and `redirect_from`) as a required input.
- Every env value as an input. Keys that look secret (`PASSWORD`,
  `SECRET`, `TOKEN`, `KEY`, `DSN`, `SALT`, ...) become secret inputs,
  generated at deploy; the others plain inputs. `env` sets the choice per
  key: `input`, `secret` or `omit`.
- Env values stay on the server: an input has no default unless the
  request asks for `include_values: true`, which only a project admin may.
  Then a plain input's default is the app's current value; secret inputs
  never carry one. A saved template is readable by every user, so only
  include values that may be shared.
- Left out, with a note: env groups (they belong to the project),
  `basic_auth` (password hashes), a backup of kind `postgres`/`volume`
  (its source), maintenance mode.
- Edge ports (`tcp_port`, `udp_port`, those of extra ports) become
  [`auto`](/guide/edge#automatic-edge-ports), with a note: each deploy of
  the template takes a free port.

Deploying the template gives an equivalent app under the new name.

## Registries

A registry is a repository of templates that flotila fetches, so a new
template needs no new flotila release. New clusters have the
[official one](#the-official-registry). Admins add others on the Templates
page (*Registries*, above the gallery) or with the API:

```
PUT /api/template-registries/official
{"url": "https://github.com/pipozzz/flotila-templates", "ref": "main",
 "public_key": "qhGru9XXLsTEfC0nfHoO2oM6Dyjyk4pvogNY3nQ5iTc=", "refresh_hours": 24}
```

- `url`: a GitHub repository (read at `ref`: a branch, tag or commit;
  default `main`), or any http(s) URL of a folder that serves
  `index.json`.
- `ref`: a tag or a commit pins the registry: refreshes then see nothing new
  until you change it.
- `public_key` (optional): an ed25519 key; `index.json.sig` must verify
  with it, or the refresh fails.
- `refresh_hours`: how often a background refresh runs (default 24; `0`
  only on demand, `POST /api/template-registries/{name}/refresh`). A failed
  one is tried again after an hour.

flotila keeps a copy of every registry template in Nomad Variables: the
gallery and deploys never wait on the registry, and a failed refresh keeps
the last good copy (the registry shows the error). A template whose file
does not match the index is skipped and keeps its previous copy. A refresh
you started runs to its end (at most a minute for the downloads) even when
you close the page.

Registry templates are deployed as `registry:name`
(`POST /api/templates/official:ghost/deploy`). A bare name resolves to a
custom template, then a registry template, then a built-in one, so a
registry that ships `ghost` replaces the built-in Ghost (which comes back
when the registry is removed). The label stays `template=ghost` either way.

### The official registry

[pipozzz/flotila-templates](https://github.com/pipozzz/flotila-templates) has
the built-in templates plus over 200 more, and updates between flotila
releases, with an index signed by its CI. A new cluster has it from the first
start. An upgrade never adds it to an existing one: use *Add the official
registry* on the Templates page or in
[Setup](/guide/getting-started#first-run-setup), or the request above.

Once a day the control plane downloads the index, the changed templates and
the projects' stars from GitHub (`raw.githubusercontent.com`) and checks the
index's signature; logos are fetched when the gallery shows them. These are
plain requests with nothing about the cluster in them. To stop them, remove
the registry on the Templates page or with
`DELETE /api/template-registries/official`: it stays removed after upgrades.
Without internet access the refresh fails and is tried again every hour, and
the built-in templates work as before.

Its website, [pipozzz.github.io/flotila-templates](https://pipozzz.github.io/flotila-templates/),
lists and searches every template with its params, databases and source.
*Open in my flotila* there opens your cluster at
`#/templates?deploy=official:<name>`: the Templates page with *Use…* for that
template, or a note when the cluster has no official registry yet.

### Logos and stars

A registry may also say something about the projects behind its templates, as
the official one does. The gallery then shows each project's logo and stars,
sorts by them, links the repository and website, and marks a project its
authors archived. Two optional files, read with each refresh:

```
site/stats.json           {"projects": {"ghost": {"repo": "https://github.com/TryGhost/Ghost",
                            "site": "https://ghost.org", "stars": 56116, "license": "MIT",
                            "release": "v6.85.2", "released": "2026-12-27",
                            "active": "2026-12-31", "archived": false, "logo": true}}}
site/logos/<name>.webp    a small square logo, at most 64 KiB, when "logo" is true
```

They are not covered by the index's signature, so flotila only shows them.
Logos come through the control plane, which reads them from the registry and
keeps them in memory: browsers ask no other host. A template without a logo,
or whose logo cannot be read, has its first letter instead.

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
