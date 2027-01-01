# Projects, environments, services

```
project (shop) ─┬─ environment production ─┬─ app web ─┬─ service web     (port 8080, 3×, shop.example.com)
                │                           │           ├─ service worker  (bundle exec sidekiq, 2×)
                │                           │           └─ service cron    (bin/scheduler, 1×)
                │                           └─ database pg
                └─ environment staging ─── (copies, own databases and domains)
```

- **Project**: created by an admin with its environments
  (`PUT /api/projects/shop {"environments":["production","staging"]}`).
  Users can be limited to projects.
- **Environment**: its own apps, databases, env variables and domains. An app
  links only to databases of its own environment, so staging cannot write to
  production. *Copy environment* creates a new one from an existing one: the
  same databases (new and empty) and apps (image, env variables, services,
  links remapped), without backups. Domains stay with the source: a web
  service that has one gets its own name under the cluster's
  [apps domain](/guide/domains#the-apps-domain), or none when the cluster
  has no apps domain. A service left without a domain also loses the settings that need one (`path`, `redirect_from`,
  `basic_auth`, `allow_ips` of a web service, `maintenance`,
  `error_pages`, `slo`, `sign_in`, `cors`, `rate_limit`, `waf`,
  `headers`, `limits`, `sleep_after`, requests-per-second autoscaling); the answer
  lists them per app as `dropped` (`"service web: cors"`) and the UI shows
  them after the copy: add a domain, then those settings again. With a TTL it is
  [ephemeral](#ephemeral-environments): removed when the TTL runs out.
- **App**: one image (prebuilt or built from git), one set of env variables
  and database links, deployed as one Nomad job.
- **Service**: one process of the app (a task group): its own command, port
  (none for a worker), instances, domains, resources and volumes. All services
  roll out together, each with its own canary.
- **Start timeout**: a new instance has 3 minutes (`start_timeout`, 1m-30m)
  to pass its health check, image pull included; otherwise the deploy
  fails and rolls back. An app's first deploy gets at least 10 minutes:
  nothing is cached on the node yet, and a new database registering
  restarts the instance once to render its links. Raise it for large
  images or slow starts (JVM apps, migrations on start).
- **Health check**: an HTTP GET on `health_path` (default `/`) for a
  service with a port, a TCP connect for a TCP service, none for a worker;
  `health` sets another type ([below](#health-checks)).
- **Start order**: a service can wait for other services of the app,
  services of other apps of the environment and its linked databases
  before it starts (`depends_on`, [below](#start-order)).
- **Cron job**: a command of the app on a schedule, with the app's image,
  env and links ([Cron jobs](/guide/cron)).
- **Release command**: a command of the app that runs once for every new
  image before it is deployed, e.g. database migrations
  ([below](#release-command)).

An app's address is `<project>--<environment>--<name>`, e.g.
`/api/apps/shop--production--web`. Apps and databases from before projects
keep their old address and appear in `default/production` (or in the project
their label named); their jobs, routes and volumes stay as they were.

## Ephemeral environments

For a demo, a QA round or an AI agent's experiment, copy an environment
with a lifetime: when it runs out, flotila removes the environment with its
apps, databases and their volumes.

```sh
flotila env create shop qa-42 -from staging -ttl 8h        # -data previews: see below
flotila env extend shop qa-42 -ttl 1d                     # now expires a day from now
flotila env keep shop qa-42                               # no expiry any more
flotila env delete shop qa-42 -purge                      # remove it now
```

```
POST  /api/projects/shop/environments     {"name":"qa-42","from":"staging","ttl":"8h"}
PATCH /api/projects/shop/environments/qa-42   {"ttl":"1d"}   ("": keep it)
```

In the UI: project page → Environments → **Copy** (*Remove after*), and
**Extend** or **Expire** on an environment's row, which shows the time
left. The project list (`GET /api/projects`) has `ephemeral`: per
environment `from`, `created_by`, `created`, `expires`, `status`.

- The TTL is 10 minutes to 30 days (`8h`, `3d`), counted from when it is
  set; extending sets a new one from now. Any existing environment can be
  given one the same way.
- `data` fills the copied databases the way
  [preview data](/guide/previews) does: `"previews"` uses the project's
  `previews.data` (latest backup restored, or a seed command; apps'
  volumes too with mode `volumes`), or give a list in the same form.
  Without it the databases and volumes start empty.
- A control-plane loop removes expired environments (as the worker
  `ttl`, recorded in the event log). The environment previews are copied
  from, or a project's last environment, is not removed; the attempt
  fails and is retried every 5 minutes after the cause is fixed.
- Notifications: `env_expiring` an hour before (once per expiry) and
  `env_expired` when it was removed or the removal failed.

To see how two environments differ and move a tested image from one to
the other, see [Compare and promote](/guide/promote).

## Size presets

CPU in MHz and memory in MB are hard to pick, so the app and database
forms offer named sizes instead. The defaults double from one to the next:

| Size | CPU      | Memory  | Limit   |
|------|----------|---------|---------|
| XS   | 100 MHz  | 128 MB  | 256 MB  |
| S    | 200 MHz  | 256 MB  | 512 MB  |
| M    | 500 MHz  | 512 MB  | 1024 MB |
| L    | 1000 MHz | 1024 MB | 2048 MB |
| XL   | 2000 MHz | 2048 MB | 4096 MB |

S is a service's default size. The limit is a service's
[memory above the reservation](#memory-above-the-reservation); a preset
leaves it out while Nomad's memory oversubscription is off, and databases
take only the CPU and memory.

A preset is only a way to pick numbers: an app or a database stores its
CPU and memory, never a preset's name, so changing a preset later changes
nothing that runs. The forms show which preset the numbers match, or
*Custom* when they match none.

- **The list**: Cluster page → *Size presets* (admin), or `PUT
  /api/size-presets`. *Back to the defaults* removes the list.
- **Per project**: in the project's settings (*Cost & usage* → *Size
  presets*) a cluster admin can offer only some sizes and add sizes of its
  own (one with the cluster's name replaces it).
- **Cost and room**: each size shows what one instance costs a month at
  the cluster's [prices](/guide/costs), and in a project with a CPU or
  memory [quota](#quotas-and-usage) how many more instances of it fit.
- **Right-sizing** names the nearest size that holds its suggestion, and
  its Apply dialog offers that size instead of the exact numbers; see
  [Right-sizing](/guide/rightsizing).
- **Policies**: a guardrail policy's `sizes` lists the presets every
  service and database must match; see [Policies](/guide/policies).
- **CLI**: `flotila apps scale APP -size m [-s web]` sets a size (one
  PATCH, deployed like any change), `flotila apps scale APP -list` shows
  the sizes with their cost and room.
- **Imports**: `flotila import compose -size-presets` (the default sizes)
  or the import page's *Round CPU and memory up to the nearest size
  preset* (the project's sizes) rounds the CPU and memory a compose file
  sets up to the nearest size; without it the numbers stay as they are.

## Memory above the reservation

A service's `memory_mb` is what each instance reserves: Nomad places it on
a node with that much free, and [quotas](#quotas-and-usage),
[cost estimates](/guide/costs) and the Cluster page count it. Without more,
it is also the limit: an instance that uses more is killed (out of memory).

`memory_max_mb` lets an instance use more than it reserves, up to that
limit, when its node has memory to spare (Nomad's *memory
oversubscription*, `memory_max` on the task). A service that idles at
200 MB and spikes to 1 GB a few times a day can reserve 256 MB and burst to
1 GB instead of reserving 1 GB all the time:

```json
{"services":[{"name":"worker","count":2,"cpu":200,"memory_mb":256,"memory_max_mb":1024}]}
```

- It must be at least `memory_mb` and at most 65536 (64 GiB).
- Nomad honours it only while its scheduler configuration has memory
  oversubscription on, which is off by default. While it is off, a save
  that sets or raises `memory_max_mb` is refused with 422 naming the
  command an operator runs once:
  `nomad operator scheduler set-config -memory-oversubscription=true`.
  A value the app already had is kept on later saves (Nomad then limits
  the service to its reservation again). The Cluster page shows the
  setting next to the Nomad version, and the service form warns when it is
  off.
- Above its reservation an instance lives on memory its node has to spare:
  when the node runs short, it is among the first killed. Reserve what the
  service usually uses, and set the limit from its peaks;
  [right-sizing](/guide/rightsizing) suggests both.
- The `memory_high` [alert](/guide/notifications) compares a bursting
  service's use with its limit (`memory_max_mb`), not with the
  reservation; [why a deploy failed](#why-a-deploy-failed) names the limit
  when an instance was killed for memory.
- [Policies](/guide/policies) cap it with `max_memory_max_mb`.
- A [docker-compose import](/guide/as-code) maps
  `deploy.resources.reservations.memory` with a larger
  `limits.memory` (or `mem_reservation` with `mem_limit`) to `memory_mb`
  and `memory_max_mb`.

In the UI: the service's **Burst above the reserved memory** switch under
Memory. Terraform: `services.memory_max_mb` of `flotila_app`.

## GPUs and ephemeral disk

A service's `gpu` asks Nomad for GPUs for each instance, and `disk_mb`
sizes its ephemeral disk:

```json
{"services":[{"name":"infer","port":8000,"count":1,"cpu":2000,"memory_mb":16384,
  "gpu":{"count":1,"vendor":"nvidia","model":"A100"},"disk_mb":20480}]}
```

- `gpu.count` is 1-8 per instance, taken from one group of identical
  devices on a node. `vendor` (optional, e.g. `nvidia`) narrows it to that
  vendor's GPUs: the job's app task gets a `device "nvidia/gpu"` block
  (`device "gpu"` without a vendor, any vendor's). `model` (optional) keeps
  GPUs whose model name contains the text, case ignored, as a device
  constraint on `${device.model}`: `A100` matches `NVIDIA A100-SXM4-40GB`.
  Sidecars get none.
- Nodes advertise GPUs through a Nomad **device plugin** (for NVIDIA:
  `nomad-device-nvidia` with the NVIDIA container toolkit, which the Docker
  driver then uses for the container). The [Cluster page](/guide/cluster)
  shows each node's devices: count, model, how many are healthy and in use.
- A save that sets or changes a `gpu` that no ready node can satisfy
  (enough healthy devices of that vendor and model on one node) is refused
  with 422, listing the GPUs the ready nodes have and the hint to install
  the device plugin. The node list is cached for 30 seconds and read again
  before a refusal, so a GPU node that joined a moment ago counts. A
  request the app already had is kept on later saves even while its node
  is away (Nomad then waits to place the instances).
- [Why a deploy failed](#why-a-deploy-failed) names the devices a service
  asks for when Nomad cannot place it for missing or busy devices.
- [Quotas](#quotas-and-usage) count GPUs with `gpus` (each instance's
  `gpu.count`, like CPU), and [cost estimates](/guide/costs) price them per
  GPU-hour (`gpu_hour` in the prices, 730 hours a month).
- `disk_mb` (10-1048576) is the task group's `ephemeral_disk`: the
  allocation directory with the task's `local/` and `alloc/` folders and
  its logs, lost when the instance moves to another node. Without it Nomad
  reserves 300 MB. Nomad places the instance on a node with that much
  free disk; when none has, why a deploy failed says the disk is
  exhausted. Use [volumes](#volumes) for data that must stay.

In the UI: the service's **GPUs** and **Ephemeral disk** switches under
Memory. Terraform: `services.gpu` and `services.disk_mb` of `flotila_app`,
`quota.gpus` of `flotila_project`.

## Global services

A service's `mode` is `replicated` (the default: `count` instances,
spread over nodes) or `global`: one instance on every eligible node, for
log shippers, node exporters, per-node caches or proxies.

```json
{"services":[{"name":"shipper","mode":"global","command":["run","/etc/alloy"],
  "cpu":100,"memory_mb":128,"placement":{"pool":"edge"}}]}
```

- A global app's job is a Nomad **system job** under the app's ID (a job
  is either a service or a system job), so every service of an app has the
  same mode: a save that mixes them is refused with 422. Put a per-node
  agent in an app of its own next to the web app; they can still
  [reference each other](/guide/env).
- Eligible nodes are the ready nodes of the service's
  [node pool](/guide/placement) (`placement.pool`, the default pool without
  one) and of the image's architectures. A node that joins gets an
  instance; a drained or removed one loses it.
- Refused with `mode: global` (422, naming the field): `count` above 1,
  `autoscale`, `schedule`, `sleep_after` (the count is the number of
  nodes), `deploy.strategy` canary or blue-green and `verify` (a global
  service rolls node by node, one at a time, without canaries or an
  automatic rollback), `volumes` (one host volume per node is not
  supported), `placement.prefer` and `placement.spread`.
- Allowed as for any service: env, links, config files, sidecars, health
  checks, metrics, depends_on, `domains`, `tcp_port`/`udp_port` and
  extra ports. With a domain or an edge port the edge balances over every
  node's instance.
- Switching an app between replicated and global replaces its job: the
  old instances stop before the new ones start.
- [Pausing](/guide/pausing) a global app keeps its job registered with a
  constraint no node meets, so its instances stop on every node; a resume
  removes it.
- Status, logs, the terminal, live usage and the app list count one
  instance per eligible node (the app page shows "every node · running /
  nodes"); [quotas](#quotas-and-usage) count CPU, memory and GPUs once per
  node of the pool, so a project quota also bounds a global service on a
  growing cluster.
- **No host access.** A global service is not a node agent: it runs in
  its own network namespace like any other service, with no host network,
  host paths, privileged mode or added capabilities. An agent that must
  read the host (its logs, `/proc`, the Docker socket) is a platform job
  installed by the cluster's operator, not an app.
- A [docker-compose import](/guide/as-code) maps `deploy.mode: global`
  to `mode: global` (a service with volumes stays replicated, with a
  warning).

In the UI: the service's **Run on every node** switch under Instances,
and the "every node" chip on the app page. Terraform: `services.mode` of
`flotila_app`.

## Quotas and usage

An admin can limit what a project's apps and databases reserve in Nomad
(project page → **Quota and usage**, or the API):

```sh
curl -X PUT https://admin.example.com/api/projects/shop -H "Authorization: Bearer $TOKEN" \
  -d '{"environments":["production","staging"],"quota":{"cpu":8000,"memory_mb":16384,"apps":20,"addons":5,"volumes":10,"volume_gb":200}}'
```

| Limit | Counts |
|---|---|
| `cpu` (MHz), `memory_mb` | every instance of every service (an autoscaled service at its `max`) plus every database; cron jobs, release commands and one-off runs are short and not counted; a service's [`memory_max_mb`](#memory-above-the-reservation) is not reserved and not counted |
| `apps`, `addons` | apps and databases in all environments, previews included |
| `volumes` | service volumes and one per database, counted |
| `gpus` | the [GPUs](#gpus-and-ephemeral-disk) every instance of every service asks for, counted like `cpu` |
| `volume_gb` | the sum of the project's volume sizes (apps' and databases'), as [measured every hour](/guide/volumes); see below |

0 or a missing limit means none. A save of an app or database (create,
update, scale, PATCH, templates, `flotila.yaml`, environment copies,
previews, point-in-time restores) that grows a resource past its limit is
refused with 422 and says which. A change that does not grow anything still
passes when a lower limit was set later: nothing that runs is stopped.

Below it, **Live usage** lists each service and database with what it
uses now against what it reserves, instances and restarts (the same rows
as [`flotila top`](/guide/cli#live-usage-top)).

### Volume size

flotila's volumes have no fixed size, so `volume_gb` is checked against
the **last measurement**: the sizes the hourly measuring job recorded
(GB are 1024³ bytes). A volume not measured yet (a new one, or one whose
node the job could not reach) counts **0**, so the size can run past the
limit for up to an hour, and a volume created right after another may
still pass.

When the measured sum reaches `volume_gb`:

- a save that adds a volume (a new database, a database replica, a service
  volume, a clone, a restore into a new database, a preview or environment
  copy with volumes) is refused with 422 and the usage, e.g.
  `over the project's quota: volume size 201.5 GB of 200 GB measured (new
  volumes are refused until it is under)`;
- existing services keep running and their volumes keep growing: there is
  no limit on the filesystem;
- the `quota_exceeded` [alert](/guide/notifications#alerts) fires (in
  percent of the quota, 100 by default; a rule at 90 warns before):

```sh
curl -X PUT $FLOTILA/api/alerts/rules/shop-quota -H "Authorization: Bearer $TOKEN" \
  -d '{"kind":"quota_exceeded","threshold":90,"project":"shop"}'
```

The project page shows the measured size against the limit, per
environment, and marks it from 90%.

A `PUT` of the project without `quota` keeps it (so `flotila.yaml` and
Terraform do not remove it); `"quota": {}` removes it.

`GET /api/projects/{project}/usage` (and the project page) shows what is
reserved against the limits, per environment, and what runs now (CPU and
memory from the metrics of the [autoscaler component](/guide/components),
when it is installed), and what the volumes hold, [measured every
hour](/guide/volumes).

## Deploy history

Every deploy that changes an app's job is recorded: when, the image, and
for git builds the build and its commit. The app's **Deploys** tab lists
the last 30 with what each changed against the one before, setting by
setting (`image`, `services[web].cpu`, `services[web].domains`,
`env.API_KEY`…). Env values are never shown: only that a key was added,
removed or changed (flotila keeps a hash of each value, not the value).

For apps built from a repository with a [GitHub App](/guide/github) or
[GitLab/Gitea](/guide/gitlab) connection, a deploy also lists the
**commits** since the previous one, with a link to the comparison on the
forge. **Compare with current** shows what going back to an older deploy
would change, and rolling back to an older build shows the same before
you confirm, including the commits it takes out. Changes waiting for an
[approval](/guide/approvals) show the same diff.

Changes that do not touch the job (labels, say) are not deploys and are
not listed. Builds made before flotila recorded commits, or from an
uploaded directory, have no commit list.

### Release notes

Each deploy in the **Deploys** tab has **Release notes**: Markdown that
flotila writes from the commits since the deploy before, grouped by their
[conventional commit](https://www.conventionalcommits.org/) type
(`feat:` under Features, `fix:` under Fixes, the rest under Other) with
their authors, and the settings the deploy changed in plain words: a new
image, a service added, `memory_mb` of service `web` changed, env keys
added or removed. Only setting paths and env key names appear, never
values.

A deployer can replace the generated text with their own (**Edit**,
Markdown, at most 8 KiB) for the people who read about the release;
saving an empty text goes back to the generated notes. The text is kept
with the deploy record and goes away with it (the last 30 deploys are
kept). The API is `GET`/`PUT /api/apps/{id}/deploys/{seq}/notes`.

## Undo the last change

After you save an app (the form, an env variable, a scale, a new image, a
pause), the UI shows **Undo** for a few seconds, and the app page's **⋯**
menu offers **Undo last change** for as long as the app is still what its
last deploy deployed. `flotila undo [-a APP]` and the MCP tool `undo_app`
do the same.

Undo puts back the settings the last deploy replaced: it reads the two
newest entries of the [deploy history](#deploy-history) and sends the
difference as an ordinary change, as you, so
[approvals](/guide/approvals), [freezes](/guide/freezes),
[policies](/guide/policies) and quotas apply as they do to any save. It
never overwrites someone else's change: if the app changed after the
change you are undoing, nothing happens and you are pointed to the
deploy history (412 in the API).

- **Env values** come back from the current env or the
  [env history](/guide/env); they stay on the server (the API and the UI
  show key names only). If an earlier value is no longer kept, undo says
  which key and does nothing.
- **Config files** come back when a file with the earlier content still
  exists in the app; otherwise undo names the file.
- A **pause** is undone by resuming, a resume by pausing again.
- A **new build** of a git app is rolled back from the deploy history
  (it redeploys the earlier build); undo leaves it alone.
- Undoing twice toggles: the undo is itself the newest deploy.

## What the image says

When you type an image into the app form and leave the field, flotila reads
the image's config from its registry (with the cluster's
[registry credentials](/guide/registries), picking your nodes'
architecture from a multi-platform image) and shows what it found:

> From the image: port 2368 · volume /var/lib/ghost/content · runs as user node  **Apply**

A new app's short form fills these in by itself. In the full form
**Apply** does. Either way only what is still at its default changes: the web service's
port (from the lowest `EXPOSE`d TCP port), a volume for each `VOLUME` the
service does not have yet (with [Fill from the image when empty](#filling-a-volume-from-the-image)
on and the image's numeric user as the owner), and the health check path
when the image's `HEALTHCHECK` calls `curl` or `wget` on localhost. Nothing
you typed is changed. An image that sets no `USER` runs as root: the note
says so, and [container options](#container-options) can run it as
another user.

The same facts come from the CLI and the API, and env variables are only
named, never shown:

```sh
flotila image inspect ghost:5
flotila image inspect registry.internal:5000/shop--prod--web:20261224-1 -p shop -json
```

`GET /api/images/inspect?image=&project=` ([API](/reference/api)) needs the
deployer role; images of the build registry only for a deployer of the
project the repository belongs to. Tags are remembered for 5 minutes,
digests for a day. If the registry cannot be read (a private one without
credentials in flotila, say) the form says so and saving still works.

## Entrypoint and command

A service runs its image's `ENTRYPOINT` with the image's `CMD` as its
arguments. `command` replaces the `CMD` only; `entrypoint` replaces the
`ENTRYPOINT`, and then Docker drops the image's `CMD` too, so `command` is
all of its arguments:

```yaml
services:
  - name: web
    port: 8025
    entrypoint: [sh, -c]                 # the image's entrypoint is the program itself
    command: ["mkdir -p /data/mail && exec mailpit --database /data/mail/mailpit.db"]
```

- Set `entrypoint` when the image's entrypoint is the program (Mailpit,
  Kestra), so a `command` of `sh -c …` would only become its arguments.
- At most 32 items; omit it to keep the image's (an empty list is
  refused). Not on a static site, which runs Caddy.
- The release command, one-off runs and cron entries without their own
  `entrypoint` take the first service's. An interactive run's command runs
  through exec, without an entrypoint.
- Sidecars have their own ([Sidecars](/guide/sidecars)).
- Like `command`, `${VAR}` reaches the container as written: a shell in
  the container expands it, Nomad does not.

In the UI: **Entrypoint** under the service's Command in the app form;
flotila.yaml, the deploy diff and Terraform (`services.entrypoint`) carry
it, and the [compose import](/guide/as-code#from-docker-compose) maps
`entrypoint`.

## Health checks

Each instance's health check decides whether the edge routes to it (Consul
returns only instances whose check passes) and when a deploy counts it as
healthy. Without one of its own, a service with a port gets an HTTP GET on
`health_path`, a TCP service a TCP connect, and a worker none (it is
healthy once it has run for a while). A service's `health` sets another:

```yaml
services:
  - name: web
    port: 8080
    health:
      path: /ready                       # http (the default type): any 2xx passes
      headers: { X-Health-Token: internal }
      host: shop.example.com
      interval: 15s                      # 2s-5m, default 10s
      timeout: 5s                        # 1s-1m, below the interval, default 3s
      failures: 3                        # restart after 3 failed checks in a row
      grace: 1m                          # ... not counting the first minute after a start
  - name: rpc
    port: 9000
    health: { type: grpc, grpc_service: acme.Orders }
  - name: mqtt
    port: 1883
    health: { type: tcp }
  - name: worker
    command: [bin/worker]
    health:
      type: command                      # in the container, healthy on exit 0
      command: [/bin/sh, -c, "test -f /tmp/alive"]
```

| Type | What passes |
|------|-------------|
| `http` (default) | a 2xx answer to a GET on `path` on the service's port; `X-Forwarded-Proto: https` is sent (as the edge does) unless `headers` set it, `host` sets the Host header |
| `tcp` | a TCP connection to the service's port |
| `grpc` | `SERVING` from the [gRPC health protocol](https://grpc.io/docs/guides/health-checking/) on the service's port, for `grpc_service` or the whole server |
| `command` | the command run in the container (no shell unless it starts one) exits 0 within the timeout; the only type a worker can have |

- `failures` restarts an instance after that many failed checks in a row
  (1-20), ignoring failures in the `grace` after each start (default
  30s). Without it a failing instance only leaves the edge's rotation, as
  with `health_path`, and Nomad's deploy still waits for it to pass.
- `health_path` stays as the short form of an HTTP check. With `health`
  set, `health.path` wins; an empty `health.path` takes `health_path`, and
  `health_path` then shows the path in force (empty for the other types).
  An app with only `health_path` renders the same Nomad job as before.
- A worker with a command check is registered in Consul without a port
  (and without the edge's tag), so its deploys wait for the check too.
- Health checks are not [deploy verification](/guide/verification): they
  run all the time on every instance; verification runs once after a
  deploy and rolls back.
- A failing one shows up in [Why a deploy failed](#why-a-deploy-failed)
  as *Health check* with its type.

In the UI: **Custom health check** under *Health and metrics* on each service in the app form; the
service card shows the check. flotila.yaml and Terraform
(`services.health`) carry it, and the
[compose import](/guide/as-code#from-docker-compose) maps `healthcheck`.

## Graceful shutdown

When an instance stops (a deploy replaces it, it is scaled down, its node
is drained), Nomad first takes it out of Consul, so the edge stops
sending it new requests, then signals the app and kills it if it has not
exited in time. A service's `shutdown` tunes each step:

```json
{"services":[{"name":"web","port":8080,"count":2,
  "shutdown":{"delay":"5s","signal":"SIGQUIT","timeout":"1m"}}]}
```

| Field | Nomad | Default | Range |
|-------|-------|---------|-------|
| `delay` | the group's `shutdown_delay`: the wait between leaving the edge's rotation and the signal | none | 0-5m |
| `signal` | the app task's `kill_signal` | `SIGTERM` | `SIGTERM`, `SIGINT`, `SIGQUIT`, `SIGHUP`, `SIGUSR1`, `SIGUSR2`, `SIGWINCH` |
| `timeout` | the app task's `kill_timeout`: how long the app may take to exit after the signal before it is killed | 5s | 1s-30m |

- Use `delay` when requests that the edge routed a moment before still
  arrive, or a web server stops accepting at once on the signal: a few
  seconds let the edge see the change and in-flight requests finish.
- Use `timeout` for workers that finish their current job before they
  exit (Sidekiq, Celery, queue consumers) and servers that drain
  long requests. A deploy, a drain and a scale-down take that much
  longer per instance.
- `signal` is for images that stop on something other than SIGTERM:
  nginx and php-fpm finish their requests on SIGQUIT, Apache's httpd on
  SIGWINCH. A signal is written with or without `SIG` and in any case;
  it is stored as `SIGQUIT`.
- Only the app task gets the signal and timeout:
  [sidecars](/guide/sidecars) keep Nomad's defaults.
- A Nomad client cuts any `timeout` to its `max_kill_timeout` (30s by
  default). Nodes set up by `bootstrap.sh` allow 30m; on other clients
  add `max_kill_timeout = "30m"` to the `client` block.

The change shows in the [deploy diff](#deploy-history) and
is exported with the app. In the UI: **Graceful shutdown** under *Deploy* on each service
in the app form; the service card shows the settings. Terraform:
`services.shutdown` of `flotila_app`. The
[compose import](/guide/as-code#from-docker-compose) maps
`stop_grace_period` (the timeout) and `stop_signal`, the
[Render import](/guide/import) `maxShutdownDelaySeconds`.

## Container options

Some images expect more of Docker than an image and a command: a user to
run as, a larger `/dev/shm` (headless browsers, Postgres-like tools), an
init process, an in-memory directory, more open files (Elasticsearch-like
services) or a name in `/etc/hosts`. A service's `container` sets them on
the app task (a [sidecar](/guide/sidecars) takes the same block):

```json
{"services":[{"name":"worker","count":1,
  "container":{"user":"1000:1000","working_dir":"/srv/app","init":true,
    "hostname":"chrome","shm_size_mb":1024,
    "tmpfs":[{"path":"/tmp/cache","size_mb":256}],
    "ulimits":{"nofile":"65536:65536","memlock":"-1"},
    "extra_hosts":["ledger.internal:10.20.0.15"]}}]}
```

| Field | Docker | Bounds |
|-------|--------|--------|
| `user` | the user the process runs as | `uid[:gid]` or a `user[:group]` of the image; never root (uid 0): an image that runs as root does so without it |
| `working_dir` | replaces the image's `WORKDIR` | an absolute path |
| `init` | `docker run --init`: tini as PID 1 reaps zombies and forwards signals | |
| `hostname` | the container's hostname (default: its ID) | lowercase letters, digits, dashes and dots, at most 63 |
| `shm_size_mb` | the size of `/dev/shm` (Docker's default 64 MB) | 1-4096 |
| `tmpfs` | in-memory directories: `path` + `size_mb` (default 64) | at most 4; 1-4096 MB; not a system directory (`/proc`, `/sys`, `/dev`, `/etc`, `/usr` …), a volume's path or one holding a [config file](/guide/config-files) |
| `ulimits` | resource limits: `nofile`, `nproc`, `memlock`, `core` as `"soft:hard"` or one number for both | nofile/nproc 1-1048576; memlock/core bytes up to 64 GiB or `-1`/`unlimited` |
| `extra_hosts` | `/etc/hosts` entries `name:ip` (`name=ip` is read too) | at most 20; IP addresses only, never loopback, link-local, multicast or cloud metadata addresses |

- What `/dev/shm` and the tmpfs directories hold is memory: it counts
  against the task's memory limit (`memory_mb`, or `memory_max_mb`), so
  raise that with them. Neither is counted in quotas or costs on its own.
- Ulimits are stored as `soft:hard` (`"4096"` reads back as
  `"4096:4096"`, `unlimited` as `-1`).
- Only the service's own tasks get them: [cron jobs](/guide/cron), the
  [release command](#release-command) and [one-off runs](#one-off-runs)
  run with the image's defaults.
- Privileged mode, added capabilities, devices, sysctls, other security
  options and host mounts stay unavailable, whatever the spec says: tmpfs
  mounts are memory inside the container and never reach the host
  ([hardening](/guide/hardening)).

### Hardening

Three more fields take away what a process does not need, so a hole in
the app gets an attacker less:

```json
{"services":[{"name":"web","port":8080,
  "container":{"read_only":true,"cap_drop":["ALL"],"no_new_privileges":true,
    "tmpfs":[{"path":"/run","size_mb":8}]}}]}
```

| Field | Docker | Notes |
|-------|--------|-------|
| `read_only` | `readonly_rootfs`: the image's files cannot be changed | volumes, [config files](/guide/config-files), `tmpfs` mounts and Nomad's `/alloc`, `/local`, `/secrets` stay writable; `/tmp` gets a 64 MB tmpfs unless the container has a `tmpfs` at `/tmp` or a volume or config file is at or under it |
| `cap_drop` | `cap_drop`: Linux capabilities taken from the process | `ALL`, or names of Docker's default set: `AUDIT_WRITE`, `CHOWN`, `DAC_OVERRIDE`, `FOWNER`, `FSETID`, `KILL`, `MKNOD`, `NET_BIND_SERVICE`, `NET_RAW`, `SETFCAP`, `SETGID`, `SETPCAP`, `SETUID`, `SYS_CHROOT` (case and a `CAP_` prefix are ignored; `ALL` alone is kept). Adding capabilities is not possible |
| `no_new_privileges` | `security_opt = ["no-new-privileges"]`: setuid binaries (`sudo`, `su`) and file capabilities cannot raise privileges | **on by default for services created from this release on** (see below) |

- **The default of `no_new_privileges`.** A service the app does not have
  yet gets `true` when the request leaves it out; a request that leaves it
  out for a service the app already has keeps the stored value. Apps saved
  before the option existed have none stored and keep running without it,
  so an upgrade redeploys nothing; set it to `true` on them by hand. Set
  `false` to turn it off for a new service (an image that needs `sudo` or
  `su` at run time). Sidecars get it only when set. Starting as root and
  dropping to a user (`gosu`, `su-exec`, Apache, nginx) keeps working.
- **Test after turning `read_only` on**: an image that writes into its own
  directories (caches, PID files under `/run` or `/var/run`, uploads)
  fails until those paths are a volume or a `tmpfs`. Logs to stdout are
  not affected.
- **`cap_drop: ["ALL"]`** suits an app that runs as a user (or does not
  need root's powers): one that starts as root and changes file owners,
  binds a port below 1024 or switches users needs `CHOWN`, `SETUID`,
  `SETGID` or `NET_BIND_SERVICE` kept, so drop single capabilities instead.
- The service card shows **hardened** (all three, every capability
  dropped) or **read-only**. In the form: *Hardening* inside **Container
  options**.

The change shows in the [deploy diff](#deploy-history) and is exported
with the app. In the UI: **Container options** under *Runtime* on each
service in the app form, and on each sidecar task; the service card shows
a chip. Terraform: `services.container` (and `services.sidecars.container`)
of `flotila_app`. The [compose import](/guide/as-code#from-docker-compose)
maps `user`, `working_dir`, `init`, `hostname`, `shm_size`, `tmpfs` (and
volumes of type tmpfs), `ulimits`, `extra_hosts`, `read_only`, `cap_drop`
and `security_opt: [no-new-privileges:true]` (or `:false`); what flotila
refuses (root, `host-gateway`, a loopback address, another ulimit or
capability, other security options, `cap_add`) is dropped with a warning.

## Why a deploy failed

When a deploy fails or does not get healthy, the app's page says why in
one line, with a hint, above its tabs (and each deploy on the **Deploys**
tab has the same for its version). flotila reads Nomad's deployment,
placement and task events and picks the most specific cause:

| Kind | What it means | Hint |
|------|---------------|------|
| No room (`placement`) | no node can take an instance: memory, CPU or disk exhausted, a constraint or node pool, the volume's node, missing or busy [GPUs](#gpus-and-ephemeral-disk) (the devices asked for are named) | the resources asked for, the placement to check, the GPU device plugin |
| Node (`node_down`) | the service's volume lives on a node that is down, drained or gone, so it cannot start on another one | the node to bring back; the service then starts by itself |
| Settings (`config`) | Nomad refuses the task before it starts | the service's command, entrypoint and container options |
| Image (`image_pull`) | the image cannot be pulled | registry credentials, the name and tag, or the node's network |
| Out of memory (`oom`) | an instance was killed for using more memory than reserved (or than its `memory_max_mb`) | raise the memory (with `memory_max_mb`: the limit) |
| Crash (`crash`) | the app exited with an error code, restarted | the last log lines (stderr first) |
| Stopped (`stopped`) | an instance failed or was lost with its node, with nothing more specific known | the last log lines, or the node |
| Health check (`health_check`) | it runs but its [check](#health-checks) does not pass; `check` names its type (http, tcp, grpc, command) | for the type: the path and port, listening on 0.0.0.0, the gRPC health service, or the command's exit code |
| Depends on (`depends_on`) | a service gave up waiting for its [start order](#start-order) | the service, app or database it waited for (the explanation names what it waits for and the other apps; its log names the one that did not come up) |
| Deadline (`deadline`) | the deployment failed on its progress deadline | a longer `start_timeout` |
| Verification (`verify`) | the deployment was healthy, but its [verification](/guide/verification) requests failed | what the new version answers on the verification path |
| Alert after deploy (`verify_alert`) | the deployment was healthy, but an alert about the app fired in its [alert window](/guide/verification#roll-back-when-alerts-fire) | the alert, on the Notifications page and the app's Diagnose tab |

You need not wait for the deadline: an instance that has been running for 45
seconds without passing its health check is explained while the deploy still
runs. When the image listens on exactly one other port than the service has, a
button next to the line sets it.

The same line appears when instances are lost **after** a good deploy (a
crash, a node that went down), with the time Nomad tries again
(`after_deploy`, `next_try`); the app then shows as Down, not Deploying.

`deploy_failed` notifications carry the same line and hint, and
`flotila deploy -wait` prints them with the last log lines. From the
API: `GET /api/apps/{id}/explain` (the latest deployment) or
`?version=N` for a job version.

## Release command

An app's `release` runs once for every new image before that image is
deployed: a one-off job with the new image, the app's env and its database
links (the resources of its first service, at least 200 MHz and 256 MB).

```yaml
apps:
  web:
    image: ghcr.io/acme/web:1.5.0
    release: [bin/rails, db:migrate]
```

- It succeeds: the image is deployed (all services, as usual).
- It fails: nothing is deployed, the running version stays, and
  `release_failed` is sent to [notifications](/guide/notifications). The
  app's **Release** tab shows the output; after fixing the cause (env, a
  database), **Retry** runs it again, or deploy another image.
- It waits for new databases: when the app and a linked database are
  created together (a template, `flotila apply`), the release starts once
  the database is up, so it never runs with an empty link.
- It runs only for a new image: changing env, instances or domains deploys
  at once. A rollback to an earlier build is a new image too, so make
  migrations safe to run again (most frameworks skip applied ones).
- The old version keeps serving while it runs, so migrations should keep
  the old code working (add columns first, remove them a release later).
- [Rollouts](/guide/rollouts) wait for it (target state `releasing`) and
  fail the target when it fails. A copied environment and every
  [preview](/guide/previews) run it for their first image.

## Start order

A worker that must wait for the web service's migrations, or any service
that crashes when its database is not up yet, lists what it waits for in
`depends_on`:

```yaml
apps:
  web:
    image: ghcr.io/acme/shop:1.5.0
    addons: [{ addon: pg }, { addon: cache }]
    services:
      - name: web
        port: 8080
        depends_on: [{ addon: pg }]
      - name: worker
        command: [bin/worker]
        depends_on:
          - service: web                            # healthy (the default)
          - addon: cache
            condition: started
          - app: auth                               # another app's service
            service: web
```

- An entry names a **service** of the same app, which needs a port (a
  worker registers nothing to wait for), or a linked **database** by its
  name in the environment (`pg`, not `shop--production--pg`); a pooled or
  replica link waits for the pooler or the replicas.
- Or it names an **app** of the same environment: `app: auth` waits for
  the app's first service with a port, `app: auth` + `service: web` for
  that one (it needs a port too). `service: auth.web` is short for the
  same. The waiter watches that app's Consul service, as for a service of
  the same app.
- `condition`: `healthy` (default) waits until an instance passes its
  health check; `started` until one is registered, checks or not.
- Each instance of the service gets a small prestart task (`depends-on`,
  busybox) that watches the dependencies' Consul services and logs
  `flotila: waiting for service web …` every 30 seconds. After the
  service's start timeout it gives up and fails, so Nomad restarts the
  instance, and the deploy explanation says *Depends on*. The healthy
  deadline of a service with `depends_on` is twice its start timeout:
  one for the wait, one for its own start.
- The order holds on every start (a restart, a new node), not only on the
  first deploy. A rolling deploy where the dependency is already running
  does not wait.
- Saving refuses unknown names, a service waiting for itself and cycles
  (`web` waits for `admin`, `admin` for `web`), also across apps as far
  as the saved apps show (`front` waits for `api`, `api` for `front`:
  the second save is refused). An app that waits for an app saved later
  in the same `flotila apply` is saved after it. An app switched to a
  [restored](/guide/database-replicas#point-in-time-recovery) or
  [upgraded](/guide/database-replicas#major-version-upgrades) database
  waits for the new one.
- An app that waits for another app keeps waiting only while that app
  exists: once it is deleted, its deploys stop waiting for it. A clone into
  another environment drops waits for apps that environment lacks, and a
  saved template leaves them out.
- Without `depends_on`, a deploy still waits for a linked database that is
  starting at that moment (its job registered, no healthy instance yet),
  such as one created together with the app from a template: every
  service waits for it as if it had `depends_on: [{addon: …}]`, so the
  app does not start without the link's variables. Later deploys, once
  the database runs, do not wait.
- In the same way, a service whose env or config files reference another
  app's [address](/guide/env#references) (<code v-pre>${{api.HOSTPORT}}</code>)
  waits for that service while the other app is starting (registered, no
  healthy instance yet): an nginx in front of an API does not start while
  its upstream does not resolve. When that app already waits for this one
  (two apps created together that reference each other), the wait is left
  out, so neither waits forever.

In the UI: the service's **Start after** (under *Deploy*) in the app form; flotila.yaml,
Terraform (`services.depends_on`) and the [compose import](/guide/as-code#from-docker-compose) carry it too.

## One-off runs

A command run once by hand, like `bin/rails console` or a data fix, gets
the same setup as the release command: its own container with the app's
current image, env and database links. The app's **Runs** tab starts one
and shows its output; from a terminal, `flotila run` (see
[Command line](/guide/cli#one-off-commands)).

- **Non-interactive**: the command is the container's command (the
  entrypoint of the app's first service stays, or the image's); its output and exit code are kept for an
  hour after it ends.
- **Interactive**: the container sleeps and the command runs in it with a
  terminal (as the shell does); the run is removed when the terminal
  closes. The image needs `sleep`. Meant for consoles and other
  long sessions: Nomad's exec stream can drop the output of a command
  that exits at once, so run one-shot commands non-interactively.
- A run is stopped after its timeout (default an hour, at most 24 hours),
  Nomad never restarts it, and an app has at most 5 active runs. Starting
  one needs the deployer role; it is in the audit log with its user.

## Volumes

A service can have persistent directories: `"volumes":[{"name":"uploads","path":"/app/uploads"}]`
(add `"uid":1000` if the image runs as that user). Each is a Nomad dynamic host
volume created next to the service's others on one node, so such a service runs as **one
instance**: a deploy stops the old instance before starting the new one, and
losing that node takes the app down until the node returns. Keep state in a
database where you can. A new volume is empty and hides whatever the image had
at that path, unless it is [filled from the image](#filling-a-volume-from-the-image).
Deleting the app keeps the data (re-creating it finds it again)
unless you pass `?purge_data=true`.

### Filling a volume from the image

Docker copies an image's files into an empty named volume the first time
it is mounted; images that ship defaults where their data lives (plugins,
themes, config) rely on it. A volume's `seed: true` does the same:

```yaml
volumes:
  - {name: plugins, path: /app/plugins, seed: true}
```

- Before the app starts, a prestart task `flotila-seed` in the app's image copies
  what the image has at the volume's path into the volume (`cp -a`, as
  root, so the image's owners and modes stay), only while the volume is
  empty. A volume with data is never touched; one you empty is filled
  again at the next start.
- The image needs `sh` and `cp`; without them the task fails and the
  deploy explains it (*Why a deploy failed* names the task `flotila-seed`). Images
  without a shell (distroless) cannot use it.
- An image without that directory leaves the volume empty.
- The [compose import](/guide/as-code#from-docker-compose) sets it for
  named volumes (not for bind mounts or `nocopy` ones), as Docker would.

In the UI: **Fill from the image when empty** under each volume in the app
form; flotila.yaml and Terraform (`services.volumes.seed`) carry it.

### Read-only volumes

`"read_only":true` on a volume keeps the service from writing to it: a write
fails with "read-only file system". Useful with [`from`](#shared-volumes), when
one service writes the files and another only serves them. Compose's `:ro` on a named volume and
Kubernetes' `readOnly` are imported as this.

### Volumes on shared storage

A volume is on one node's disk, and its service runs only there. Where the
cluster has [shared storage](/guide/shared-storage), a new service's volumes
go there instead (`"storage":"shared"`), and the service starts on another node
when its own is lost. `"storage":"node"` keeps them on a node. With
`"concurrent_volumes":true` on the service it can run
[several instances](/guide/shared-storage#several-instances) on the same files.

### Shared volumes

Two services of one app can share a volume: the web service writes
uploads, a worker processes them. The second service names the owner in
`from` and mounts the owner's volume of the same name, at a path of its own:

```yaml
services:
  - name: web
    port: 8080
    volumes: [{name: uploads, path: /app/uploads, uid: 1000}]
  - name: worker
    command: [./worker]
    volumes: [{name: uploads, path: /srv/uploads, from: web}]
```

Both services' groups claim the one Nomad host volume (in the
`single-node-multi-writer` access mode, so Nomad lets both mount it), so
they run on the volume's node; each still runs one instance, and both
must be in the same node pool. The volume stays the owner's: its `uid`
applies (the sharing service sets none), backups (`backup.kind: volumes`)
and restores are the owner's (a restore stops the services sharing it
too, and an [environment copy](#ephemeral-environments) with data mode
`volumes` holds them until the owner's volume is filled), and
[volume usage](/guide/volumes), quotas and costs count it once. The owner
must have the volume itself: no chains (a service cannot share a volume
it shares from another one), and volumes are never shared between apps.

Why `from` on the volume and not a list of shared volumes on the app: a
service's mounts stay in one place in its definition, and the owner keeps
everything a volume has, so nothing else in the app (backups, restores,
copies) needs to know about the sharing. In the UI: the volume row's
**Shared from** in the app form; the app page shows the volume as
*shared from web*. Volumes made before this release are given the
multi-writer mode the first time a service shares them (the owner's
instance is replaced once by that deploy).

### Volume backups

`"backup":{"kind":"volumes","schedule":"0 3 * * *","keep_daily":14}` backs
up every volume of every service with restic into the cluster's backup
repository (the same one databases use), one snapshot per service, tagged
with the service. The backup runs on the volumes' node while the service
keeps running, so files are as they were when restic read them: an app
that writes a file in several steps (or an embedded database such as
SQLite in the middle of a write) may need a quiet moment; real databases
belong in [flotila's databases](/guide/databases), which dump consistently.
In the UI: **What to back up → Service volumes** in the app form; the
app's **Backups** tab lists the snapshots and has **Back up now**
(`POST /api/apps/{id}/backups`); a snapshot can be
[pinned](/guide/database-backups#pinned-backups) so retention keeps it. A [rollout](/guide/rollouts) with
pre-change backups runs it before changing the app. A `drill` schedule
test-restores the latest snapshots regularly: see
[restore drills of volume backups](/guide/volumes#restore-drills-of-volume-backups).

A restore (admin) picks a snapshot, which names its service:

1. the service is stopped (the app shows `restoring` and every deploy
   keeps that service at zero instances meanwhile);
2. a restore job on the volumes' node replaces each volume with the
   snapshot's copy: files that are not in the snapshot are deleted, a
   volume added after the snapshot is left alone;
3. once it ends, successful or not, the service starts again (within
   about 10 seconds; the restore's log is on the Backups tab).

```sh
curl -X POST -H "Authorization: Bearer $T" $URL/api/apps/$app/restore \
  -d '{"snapshot":"8e0dadbf","service":"web"}'
```

The older kinds back up data outside flotila: `postgres` (`source`: a
database URL, dumped with pg_dump) and `volume` (`source`: a host path on
the node the backup runs on). A `volume` backup bind-mounts that path of
the node into its backup and restore jobs, so only a global admin sets or
changes one (others get 403; an app that keeps its stored one saves as
before). Its path is absolute and clean (no `.` or `..` segments).
