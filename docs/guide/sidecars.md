# Sidecar and init tasks

<div v-pre>

A service runs the app's image as one task per instance. Its `sidecars`
add more tasks to the same instance, each with its own image or the
app's: a log shipper reading the app's output, a job that syncs files the
app serves, or an **init task** that prepares something before the app
starts (a migration, fetching a file). All tasks of an instance share
the alloc directory `/alloc` (`/alloc/data` for files, `/alloc/logs` with
every task's output) and run on the same node.

::: warning Each task has its own network
The tasks of an instance do **not** share a network namespace: `localhost`
in a sidecar is the sidecar itself. A sidecar reaches the app at
`$NOMAD_ADDR_http` (the node's address and the app's published port, set in
every task of the instance); the app cannot reach a port a sidecar listens
on. Share files or sockets through `/alloc` instead (a Unix socket in
`/alloc/data` works across tasks), or run a collector the app talks to over
the network as its own service.
:::

UI: the app's form, each service → *Sidecar and init tasks*. The app page
lists them on each service and shows each instance's tasks with their
state; the *Logs* and *Shell* tabs pick the task next to the instance.

```
PUT /api/apps/shop--production--api
{"image": "ghcr.io/acme/api:2.14", "services": [{"name": "web", "port": 8080,
  "health_path": "/seed.txt",
  "sidecars": [
    {"name": "migrate", "lifecycle": "init", "command": ["bin/migrate", "up"]},
    {"name": "seed", "image": "busybox:1.37", "lifecycle": "init",
     "command": ["sh", "-c", "wget -qO /alloc/data/geo.mmdb https://example.com/geo.mmdb"]},
    {"name": "ship", "image": "timberio/vector:0.43.0-alpine",
     "env": {"VECTOR_LOG": "warn"}, "cpu": 100, "memory_mb": 128},
    {"name": "flush", "image": "ghcr.io/acme/api:2.14", "lifecycle": "post_stop",
     "command": ["bin/flush-queue"], "inherit_env": true}
  ]}], …}
```

- `name`: lowercase letters, digits and single dashes, at most 20
  characters, unique in the service. `app` (the main task) and
  `depends-on` (the [start order](/guide/concepts#start-order) waiter) are
  reserved.
- `image`: any image; it is pulled with the credentials of its own
  registry ([Private registries](/guide/registries)), which flotila copies
  to the task like it does for the app's image. **Empty: the app's
  image**, the one the app task runs (a git app's latest build, the
  verified digest when [signatures](/guide/signatures) pin it), pulled with
  the same credentials, so a deploy of a new image runs the task in it too:
  `migrate` above runs the new release's migrations before each instance
  of it starts.
- `command`: replaces the image's `CMD` (its entrypoint stays), like a
  service's command. `${VAR}` reaches the container as written.
- `entrypoint`: replaces the image's `ENTRYPOINT` (and drops its `CMD`), like
  a [service's](/guide/concepts#entrypoint-and-command).
- `lifecycle`:

  | | Runs | Nomad |
  |---|---|---|
  | `sidecar` (default) | starts before the app and keeps running next to it; restarted when it stops | `prestart` hook, `sidecar = true` |
  | `init` | before the app starts, to completion; it must exit 0, or the instance does not start (Nomad restarts it, then reschedules the instance) | `prestart` hook |
  | `post_stop` | after the app stopped (a deploy, a scale down) | `poststop` hook |

- `env`: the task's own variables. They are part of the app's spec: the API
  returns them, exports and the deploy history show them. Do not put
  secrets there.
- `inherit_env`: the task also gets the service's env: the app's env, its
  [env groups and references](/guide/env) and the database links
  (`DATABASE_URL`, …), from the same Nomad variables the app task reads, so
  secrets stay out of the job. A key set in both takes the inherited value.
  Without it a task gets only its own `env`. Unset, it is `true` for a task
  in the app's image (no `image`) and `false` for one with its own image;
  `"inherit_env": false` turns it off for the former. The service's volumes, config
  files, `PORT` and the tracing env stay the app task's: share files through
  `/alloc/data`.
- `cpu` (MHz, default 100) and `memory_mb` (default 128, also its limit):
  at least 10 MHz and 16 MB.
- `container`: the task's Docker options (user, working directory, init,
  `/dev/shm`, tmpfs, ulimits, extra hosts, hardening), like a service's
  [container options](/guide/concepts#container-options); a service's own
  `container` applies to the app task only, and a sidecar runs with
  `no_new_privileges` only when its own block sets it.

At most **5** tasks per service.

## Health and deploys

A deploy is healthy when the app task passes its health check and every
sidecar runs; init tasks must have finished. A failing init task or a
sidecar that keeps crashing fails the deploy like the app would, and the
[explanation](/guide/concepts#why-a-deploy-failed) names the task
(`"task": "seed"`, "init task seed of service web exited with code 1")
with its last log lines.

Init tasks run at the same time as the `depends_on` waiter and as each
other, not after it: an init task that needs a database waits for it
itself (or fails and is restarted until it answers).

::: tip Init task or release command?
An init task runs before **every** instance starts: each instance of a
deploy, a restart, a rescheduled instance, a scale-up. It must be safe to
run many times and at once. A one-off step per image, such as schema
migrations most tools lock themselves, fits the app's
[release command](/guide/concepts#release-command) better: it runs once for each new image
before the deploy.
:::

## Logs, shell and files

The task is a parameter of the instance:

```sh
flotila logs -a shop/production/api -task ship -f
flotila logs -a shop/production/api -task seed       # an init task's output stays readable
flotila exec -a shop/production/api -task ship       # a shell in a running sidecar
flotila cp -task ship shop/production/api:/etc/vector ./vector
```

The API takes `&task=<name>` on `…/logs`, `…/exec` and `…/files`
(404 when the instance's service has no such task), and
`GET /api/apps/{id}/status` lists each instance's tasks with their state.
The MCP tool `app_logs` takes `task` too.

## Quotas, costs and policies

An instance reserves what Nomad reserves for it: the app task plus its
sidecars; init and post_stop tasks run before or after the app and count
only when they need more than it. [Project quotas](/guide/concepts#quotas-and-usage) and
[cost estimates](/guide/costs) use that sum.
[Right-sizing](/guide/rightsizing) measures and suggests for the app task
only. [Guardrail policies](/guide/policies) check a sidecar's image like
the app's (registries, digest, no `latest`); a task in the app's image is
checked as the app's image.

## As code

`services[].sidecars` is part of `flotila.yaml` ([Projects as code](/guide/as-code)),
the deploy diff and the Terraform provider (`services.sidecars` of
`flotila_app`, `image` optional). The docker-compose import turns one-shot
services into init tasks or the release command
([compose import](/guide/as-code#from-docker-compose)).

</div>
