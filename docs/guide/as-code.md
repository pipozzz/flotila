# Projects as code

A project can live in a file in git: export it, change it, plan, apply
(or let flotila apply each push: [GitOps](/guide/gitops)).
One app, database or env group at a time: **Show as code** in its form
prints it as `flotila.yaml`, CLI, curl and Terraform
([Show as code](/guide/ui#show-as-code)).
The same binary is the client (sign in with `flotila login`, see
[Command line](/guide/cli), or set the environment):

```
export FLOTILA_URL=https://admin.example.com FLOTILA_TOKEN=<api token>
flotila export sites -o flotila.yaml
flotila plan            # what would change (-f file, default flotila.yaml)
flotila apply           # asks for "yes"; -yes in CI; -prune also deletes
```

```yaml
project: sites
description: Customer blogs
env_groups:                                     # every environment
  mail:
    env: {SMTP_HOST: smtp.example.com, SMTP_PASSWORD: null}
environments:
  production:
    env_groups:                                 # this environment's own
      stripe: {description: Live keys, env: {STRIPE_KEY: ${STRIPE_KEY}}}
    addons:
      blog: {kind: postgres, backup: {schedule: "0 3 * * *"}}
    apps:
      blog:
        image: ghost:5.120
        labels: {template: ghost}
        env:
          url: https://blog.example.com
          mail__options__auth__pass: ${MAIL_PASSWORD}   # from the CLI's environment
          database__client: null                        # null: keep the current value
        addons: [{addon: blog}]
        env_groups: [mail, stripe]
        services:
          - {name: web, port: 2368, domains: [blog.example.com], volumes: [{name: content, path: /var/lib/ghost/content}]}
```

- The file is the whole truth for what it names: a field left out is empty.
  Secrets are the exception: export writes every env value (of apps and
  [env groups](/guide/env)) and backup source as `null`, which keeps the value on the server, so an exported file
  applies unchanged and holds no secrets. `${NAME}` takes a value from the
  CLI's environment (CI secrets); a missing variable is an error. The *Plan
  from file* page asks for each of them; GitOps does not read them. A
  [sealed value](/guide/env#sealed-values) (`flotila seal KEY=VALUE`) can be
  committed: only the server opens it.
- A field an app, one of its services or cron entries, or an add-on does
  not have (a typo) is ignored and listed as a note of the plan.
- Apps, databases and env groups the file does not name are listed as
  notes; with `-prune` they are deleted (databases keep their data on
  disk). Groups are written before the apps (an app's `env_groups` must
  exist) and deleted after them (a group in use cannot be deleted).
  Environments are only added, never deleted; preview environments are
  ignored.
- Apply runs the plan it showed: if the state changed in between, it stops
  (409) and asks to plan again. It also sends the plan's `etag` as
  `If-Match`, so an app, database or project the plan changes that was
  saved by somebody else since the plan (even in fields the file does not
  set) stops it too (412); see
  [optimistic concurrency](/reference/api#optimistic-concurrency-and-idempotency-keys). It goes through the normal API (validation,
  roles, audit log) and stops at the first failure. Project changes and
  deleting databases need the admin role.
- Apps are saved after the apps of their environment that their env or
  config files [reference](/guide/env#references) (<code v-pre>${{api.URL}}</code>,
  <code v-pre>${{api.HOSTPORT}}</code>), after the apps their services wait for
  ([`depends_on`](/guide/concepts#start-order) `app`) and after the app a
  `source.from_app` follows, so a
  file (or a [template](/guide/templates)) can create apps that talk to
  each other in one apply. Two apps that reference each other cannot be
  created together: the first save fails on the reference to the missing
  one.
- `protected` lists the project's [protected environments](/guide/approvals)
  (left out: kept). A deployer's changes there are not applied: each
  waits for an approval, `flotila apply` lists them as `waits`, and
  the rest of the file is applied.
- `freezes` lists the project's [deploy freeze windows](/guide/freezes)
  (left out: kept). During one, a deployer's changes in its environments
  fail the apply with 423.
- `policies` lists the project's [guardrail policies](/guide/policies)
  (left out: kept; an admin of the project changes them). The plan shows
  what each change breaks; apply stops at a change a deny policy refuses.
- `budget` is the project's [monthly cost budget](/guide/costs#budgets)
  (left out: kept; `{}` removes it; an admin of the project changes it).
- `terminal` is the project's [terminal policy](/guide/terminal-recording)
  (`require_recording`; left out: kept; `{}` removes it; admins only).
- `trash_days`: how long deleted apps and databases stay in the
  [trash](/guide/trash) (0-90, default 7, 0: off; left out: kept; admins only).
- `logs` holds the project's [log exclusion filters](/guide/logs#exclusion-filters)
  (`exclude`: a list of rules; left out: kept; `{}` removes them; admins only).
- `idle_days`: the window of the [idle app report](/guide/costs#idle-apps)
  (0-90, default 14, 0: no `app_idle` events or digest section; left out:
  kept; admins only).
- `builds`: `pool`, the [node pool of the project's builds](/guide/placement#a-pool-for-builds)
  (left out: kept; `{}` removes it; admins only).
- `signatures` ([image signatures](/guide/signatures)), `access`
  ([just-in-time access](/guide/access)), `digest`
  ([digest](/guide/notifications#digests)), `pipeline`
  ([release pipeline](/guide/promote#release-pipelines)), `costs`
  ([cost anomalies](/guide/costs#cost-anomalies)), `backups` and `secrets`
  ([stale secrets](/guide/env#stale-secrets)) take what the project's PUT
  takes (left out: kept; `{}` removes them; admins only).
- `quota` is the project's [quota](/guide/concepts#quotas-and-usage)
  (`cpu`, `memory_mb`, `apps`, `addons`, `volumes`, `volume_gb`; left
  out: kept; `{}` removes it; only a global admin changes it).
- `notes` on an app or a database is its [note](/guide/ui#notes)
  (Markdown, up to 32 KiB; left out or `null`: kept; `""` clears it).
  Export writes the notes there are. A changed note is a change of
  kind `notes` in the plan, written after the apps and databases.
- `dashboards` are the project's [dashboards](/guide/ui#dashboards) by
  ID (title, description, range, panels; left out: kept; deployers). A
  created or changed one is a change of kind `dashboard`, written after
  the apps; `-prune` removes the dashboards a listed set leaves out. A
  panel written without an `id` gets `p1`, `p2`, … by its place in the
  list.
- `checks` are the project's [uptime checks](/guide/uptime) by name
  (deployers) and `alerts` its own [alert
  rules](/guide/notifications#rules) by rule name (admins of the project),
  with the fields their API takes. Left out: kept; `-prune` removes what a
  listed set leaves out. Secret headers and bodies of a check are exported
  empty, which keeps the stored value. A rule's name is unique in the
  cluster; the built-in rules and rules for every project stay on the Alerts
  page.

  ```yaml
  checks:
    web: {target: https://shop.example.com, interval_seconds: 60}
  alerts:
    shop-slow: {kind: latency_high, threshold: 800, for_seconds: 300}
  ```
- `status_pages` are the project's [status pages](/guide/uptime) by name
  (deployers) and `webhooks` its [outgoing webhooks](/guide/events) (admins),
  listed and pruned like checks. A page's components name checks of the
  project, also ones the same file adds. Incidents, subscribers and a page's
  password stay out of the file, and so does a webhook's signing secret: a new
  webhook gets one, which *Rotate* shows.
- `schedule` of an environment
  [pauses and resumes it](/guide/pausing) (admins; left out: kept; `{}`
  removes it).

  ```yaml
  status_pages:
    shop:
      title: Shop status
      components: [{name: Website, check: web}]
  webhooks:
    audit: {url: https://hooks.example.com/flotila, events: [deploy_failed]}
  environments:
    staging:
      schedule: {pause: ["0 20 * * 1-5"], resume: ["0 7 * * 1-5"], time_zone: Europe/Bratislava}
  ```
- The file is read as YAML 1.2, so env names like `Y` or `ON` stay strings.

## From docker-compose

```
flotila import compose -f docker-compose.yml -project shop -env production -o flotila.yaml
flotila plan            # then apply
```

Offline, best effort; every dropped or changed thing is a warning (stderr;
`POST /api/import/compose?project=P&environment=E` and *Import from
docker-compose* in the UI return them too). Heroku and Render apps and
Kubernetes manifests have importers of their own:
[Importing from Heroku, Render and Kubernetes](/guide/import).

- `postgres`, `mysql`, `mariadb`, `mongo`, `redis`/`valkey` and
  `clickhouse/clickhouse-server` services become databases
  (`pgvector/pgvector`, `postgis/postgis` and `timescale/timescaledb`
  become postgres with that [extension](/guide/database-engines) at the
  major their tag names), and
  `minio/minio` or `dxflrs/garage`, `getmeili/meilisearch`, `nats`,
  `rabbitmq`, `qdrant/qdrant` and `redpandadata/redpanda` become [services](/guide/database-services)
  of the kinds `s3`, `meilisearch`, `nats`, `rabbitmq`, `qdrant` and `redpanda` (`valkey/valkey`
  becomes a [valkey](/guide/database-engines#valkey-or-redis) database; the official
  image's tag is kept, other images take flotila's default; RabbitMQ only
  keeps a `-management` tag; MinIO becomes Garage). Their
  data is not migrated. An `s3` service is the bucket's name, so a
  service called `s3` becomes `s3-bucket`.
- App env values that point at a database become links: a URL with
  `@db:` or `//db` → `env`; `db` (in a `*HOST*` variable) and `db:5432` →
  `env_parts` host / hostport (a host alone also gets the port next to it,
  `DB_HOST` → `DB_PORT`: database ports are dynamic); values equal to the
  database's `POSTGRES_*` / `MYSQL_*` / `CLICKHOUSE_*` user, password or
  database (also `MYSQL_ROOT_PASSWORD`, `*_FILE`), MinIO's root user and
  password (in `*ACCESS_KEY*` / `*SECRET*` variables) or Meilisearch's
  master key → user / password / database. An `http://` URL counts for
  ClickHouse, S3 and Meilisearch. A URL whose host is a placeholder
  (`postgresql://${USER}:${PW}@${DB_HOST}/${DB}`) links the file's only
  database of its scheme's kind, and the kind's own variable left to the
  host (`REDIS_URL: ${REDIS_URL}` or empty) links the database the app
  depends on. Those values leave `env`: no credentials
  are copied. Variables the link sets anyway (`S3_BUCKET`,
  `MEILI_MASTER_KEY` next to `MEILI_HOST` or `MEILI_URL`) leave `env` too.
- Other services become apps: image, command (a string is split into words;
  one with `&&`, `|` … runs in `sh -c`), `entrypoint` (the service's
  [entrypoint](/guide/concepts#entrypoint-and-command); an empty one with a
  command makes the command's first word the entrypoint), env (map or list), the first HTTP
  port (its other ports become [extra ports](/guide/edge#extra-ports)
  `port-<n>`, which other services' `host:port` values then reference;
  debugger ports 9229, 5005 and 2345 are dropped), `deploy.replicas` → count, limits → cpu (1 CPU = 1000 MHz) /
  memory_mb (MiB; a smaller `reservations.memory` or `mem_reservation`
  becomes memory_mb and the limit
  [memory_max_mb](/guide/concepts#memory-above-the-reservation), with a
  warning that it needs Nomad's memory oversubscription), volumes (named ones are
  [filled from the image](/guide/concepts#filling-a-volume-from-the-image) like Docker does, unless `nocopy`; bind mounts, also from a
  placeholder such as `${UPLOAD_LOCATION}`, become empty volumes, and the
  host's own files (`/etc/localtime`, `/proc`, the Docker socket) are
  dropped; a
  volume several services of one app mount becomes one volume owned by the
  first of them, the web service first, and [shared](/guide/concepts#shared-volumes)
  by the others, with a warning; services that became different apps each
  get their own empty volume, also with a warning), the
  healthcheck ([health check](/guide/concepts#health-checks): a test that
  fetches `http://localhost…/path` on the service's port is `health_path`,
  any other a `command` check; interval, timeout, retries → `failures`,
  start_period → `grace`), `stop_grace_period` / `stop_signal` →
  [shutdown](/guide/concepts#graceful-shutdown) timeout and signal, `user`,
  `working_dir`, `init`, `hostname`, `shm_size`, `tmpfs` (also volumes of
  type tmpfs), `ulimits`, `extra_hosts`, `read_only`, `cap_drop` and
  `security_opt: [no-new-privileges:true]` →
  [container options](/guide/concepts#container-options) (root,
  `host-gateway`, `cap_add`, other security options and what else flotila
  refuses dropped with a warning),
  Traefik `Host()` / caddy / `VIRTUAL_HOST` →
  domains. `build:` with a git URL becomes `source`; a local one leaves
  `image: ""` and plan fails until you set it. Services with the same image
  and env become one app (web + worker).
- `depends_on` becomes the service's [start order](/guide/concepts#start-order):
  a database, a service of the same app with a port, or a service with a
  port that became another app (`app` + `service`). The list form and
  `condition: service_started` wait until it has started,
  `service_healthy` until it is healthy.
- One-shot services: a service others wait for with
  `condition: service_completed_successfully` (a migration, a setup step)
  becomes an [init task](/guide/sidecars) of each waiting service, with its
  command, entrypoint, resources and container options; in the waiting
  app's image it runs the app's image (no `image`) and gets the app's env
  and database links plus its own other keys. A step with a key the app
  sets to another value gets only its own env (a warning says so). Steps
  that wait for each other become init tasks of the same service that run
  at the same time. A `restart: "no"` service nobody waits for becomes the
  app's [release command](/guide/concepts#release-command) when it shares the app's image,
  env and links and looks like a migration (its name or command); else it
  is a service with count 0 and a warning says why.
- A URL of another service (`http://api:3000/v1`, `api:3000`, `api`)
  becomes its [service address](/guide/env#references)
  (<code v-pre>http://${{api.web.HOSTPORT}}/v1</code>), resolved on the node, so the
  traffic stays inside the cluster; a service without a port gets a
  warning.
- `${VAR:-default}` takes the default; `${VAR}` stays and `flotila plan`
  fills it from its environment (the UI does not: replace it there).
  Local build contexts are not read.
- Top-level `configs` and `secrets` used by a service become its
  [config files](/guide/config-files) at their `target` (default
  `/<name>` for a config, `/run/secrets/<name>` for a secret; a relative
  target goes under those), `mode` kept (`0440` and `"0440"` both octal),
  `secret: true` for secrets. `content:` is taken as it is,
  `environment: VAR` becomes the placeholder `${VAR}`, `external: true`
  and `uid`/`gid` are warnings. A secret's content lands in the
  flotila.yaml: keep the file private (the API hides it once applied).
- `file:` sources and `env_file` are files next to the compose file.
  `flotila import compose` reads them, only inside the compose file's
  directory (no `..`, absolute paths or symlinks out; regular files up to
  64 KiB, config files up to 32 KiB of text). An `env_file` is read like a
  [.env import](/guide/env) and merged under `environment`, which wins
  (a later file wins over an earlier one; `required: false` files may be
  missing); its values stay text: `${…}` in them, and in file contents,
  is written `$${…}`. `POST /api/import/compose` cannot read your disk: it
  lists the referenced files in `files` and warns; send them inline as
  JSON `{"compose": "…", "files": {"path": "content"}}` (the UI's
  *Files the compose file references* card uploads them).

### What converts

The import is tested against a corpus of 40 real-world compose files
(Immich, Supabase, Mastodon, Penpot, Zammad, Authentik, Paperless-ngx,
Plausible, Langfuse, n8n and more, listed with their sources in
[internal/compose/testdata/corpus](https://github.com/pipozzz/flotila/tree/main/internal/compose/testdata/corpus))
and a few documented `docker run` commands: every one converts, the
result validates like a PUT, and the output is kept as golden files. What
that shows:

| Converts on its own | Needs your hand afterwards |
| --- | --- |
| Database services (also pgvector, PostGIS, TimescaleDB) and their links: URLs, host/port, user, password and database variables | Data: databases and volumes start empty |
| Image services as apps, services sharing an image and env as one app | `build:` with a local context: set a pushed image |
| The first HTTP port, other TCP ports as extra ports; published UDP ports with `udp_port: auto` (a UDP-only service gets it as its own port) | Port ranges; UDP clients use the edge port the save picks, not the compose number |
| Named volumes (filled from the image), bind mounts as empty volumes | Config files bind-mounted from the host: add them as [config files](/guide/config-files) |
| `depends_on`, healthchecks, resources, container options; a service without `ports`/`expose` gets the port other services' URLs use (`http://backend:8000`), with a TCP check | Services without ports that nothing points at by URL: give them a port if others reach them |
| URLs of other services as service addresses; Immich's VectorChord postgres as postgres with pgvector (`DB_VECTOR_EXTENSION=pgvector` on its apps); Supabase's postgres stays an app with its image and volume | Other projects' database images: flotila runs its own, without what that image adds; a database kept as an app has no flotila backups (use `backup.kind: volumes`) |
| `${VAR}` placeholders for flotila plan | Database init scripts and `command` flags; host networking, devices, the Docker socket |
| A distributed MinIO (`minio1`..`minioN`, one image and command) as one s3 service | Roles a database's init script makes (Supabase's `authenticator`, a custom `DB_USER`): the link uses flotila's user; give the link a `role` or add a [database user](/guide/databases) |

## From a docker run command

Many images document themselves as one `docker run` line. Paste it and get
the same app a compose file with that service would give: the command
becomes a one-service compose document and goes through the compose
import above, so every rule there applies.

```sh
flotila import docker-run -project tools 'docker run -d --name kuma -p 3001:3001 -v uptime-kuma:/app/data louislam/uptime-kuma:1'
flotila import docker-run -project tools -o flotila.yaml -- docker run -p 8080:80 nginx:1.27
pbpaste | flotila import docker-run -project tools -    # the command on stdin
```

- Quotes, `\` line continuations and `#` comments are read like a shell
  does; `sudo`, `docker container run`, `podman run` and `nerdctl run` are
  accepted, and only the first command is read (what follows `;`, `&&` or
  `|` is ignored with a warning).
- Mapped: `-p`, `-e` (a bare `-e NAME` becomes a `${NAME}` placeholder),
  `--env-file` (read from the working directory; in the UI, uploaded after
  the conversion), `-v` and `--mount` (volumes, binds and tmpfs),
  `--name` (the app's name, else the image's), `--restart`,
  `--entrypoint`, `-u`, `-w`, `-m`/`--memory`, `--memory-reservation`,
  `--cpus`, `--health-*`, `--no-healthcheck`, `--read-only`,
  `--cap-drop`, `--security-opt no-new-privileges`, `--tmpfs`,
  `--shm-size`, `--ulimit`, `--add-host`, `--init`, `-h`, `-l` (domain
  labels of Traefik and Caddy), `--expose`, `--stop-signal`,
  `--stop-timeout`, and the image's command after it.
- Dropped with a warning: options that reach into the host or the daemon
  (`--privileged`, `--cap-add`, `--device`, `--network`, `--pid`,
  `--ipc`, `--gpus`, `--sysctl`, the Docker socket…) and anything flotila
  has no equivalent for. Run-only options (`-d`, `-it`, `--rm`, `--pull`)
  are dropped silently.

In the UI it is the *docker run* tab of *Import*; the API is
`POST /api/import/docker-run` ([API](/reference/api)).

## Terraform

[terraform-provider-flotila](https://github.com/pipozzz/flotila/tree/main/terraform-provider-flotila) manages
projects, databases, apps, env groups and image watches (`flotila_project`,
`flotila_addon`, `flotila_app`, `flotila_env_group`, `flotila_watch`), and
[cluster autoscaling groups](/guide/autoscaling) (`flotila_cloud_account`, `flotila_autoscaling_group`), with import and
waiting for healthy deployments. `flotila.yaml` ([projects as code](/guide/as-code)) covers the same
ground without Terraform; use one of the two per project.

The provider is not in the Terraform Registry yet: build it (Go needed) and
point Terraform or OpenTofu at the binary. The reference of every resource is
in [its docs](https://github.com/pipozzz/flotila/tree/main/terraform-provider-flotila/docs).

```sh
go install github.com/pipozzz/flotila/terraform-provider-flotila@main
cat >> ~/.terraformrc <<EOF
provider_installation {
  dev_overrides { "pipozzz/flotila" = "$(go env GOPATH)/bin" }
  direct {}
}
EOF
```

With the override there is no `terraform init` for this provider; run
`terraform plan` right away.

```hcl
terraform {
  required_providers {
    flotila = { source = "pipozzz/flotila" }
  }
}

provider "flotila" {}   # FLOTILA_URL and FLOTILA_TOKEN (an API token)
```

### Pulumi

Pulumi uses the same provider: `pulumi package add` makes an SDK of it in
the language of your project (TypeScript, Python, Go, C#, Java) from the
binary installed above:

```sh
export FLOTILA_URL=https://flotila.example.com FLOTILA_TOKEN=flt_…
pulumi package add terraform-provider "$(go env GOPATH)/bin/terraform-provider-flotila"
pulumi up
```

A program in YAML; the resources and their settings are Terraform's, in
camel case:

```yaml
name: shop
runtime: yaml
packages:
  flotila:
    source: terraform-provider
    parameters: [/home/me/go/bin/terraform-provider-flotila]
resources:
  shop:
    type: flotila:Project
    properties: { name: shop, environments: [production] }
  cache:
    type: flotila:Addon
    properties: { project: "${shop.name}", environment: production, name: cache, kind: redis }
  api:
    type: flotila:App
    properties:
      project: ${shop.name}
      environment: production
      name: api
      image: traefik/whoami:v1.12.0
      addons: [{ addon: "${cache.id}" }]
      services: [{ name: web, port: 80, domains: [auto] }]
```

`pulumi destroy` deletes what it made. Apps and databases of a project that
stays go to its [trash](/guide/trash); a destroyed project takes everything
with it.

### Data sources

Data sources read what already exists (made in the UI, by `flotila.yaml`
or by another Terraform state) without managing it:

| Data source | Arguments | Gives |
|---|---|---|
| `flotila_project` | `name` | `environments`, `protected_environments`, apps and databases per environment |
| `flotila_environment` | `project`, `name` | names of its `apps` and `addons`, `protected`, `frozen`, `expires` (ephemeral environments) |
| `flotila_app` | `id`, or `project` + `environment` + `name` | `image`, `git_repo`, `domains`, `services`, `status`, `version`, `env_keys` (names only, never values), `labels` |
| `flotila_apps` | `project`, optional `environment` | `ids` and `apps` (id, name, environment, image, domains, status, count, running) |
| `flotila_addon` | `id`, or `project` + `environment` + `name` | `kind`, `version`, `status`, `linked_apps`; `host`, `port` and the sensitive `url` |

```hcl
data "flotila_app" "api" {
  project     = "shop"
  environment = "production"
  name        = "api"
}

data "flotila_addon" "db" {
  id = "shop--production--db"
}

output "api_domain" { value = data.flotila_app.api.domains[0] }
output "db_url" {
  value     = data.flotila_addon.db.url
  sensitive = true
}
```

`flotila_addon` reads `host`, `port` and `url` through
`GET /api/addons/{id}/credentials`, so only a token that may read the
database's credentials gets them: deployer in the project, and the `addons`
scope for a token limited to [scopes](/guide/sign-in#token-scopes).
With any other token they are null and the read warns; `credentials = false`
skips them (and keeps the password out of the Terraform state). The address
is cluster-internal and empty while the database does not run.
