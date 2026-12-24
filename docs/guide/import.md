# Importing from Heroku, Render and Kubernetes

An app on Heroku or Render describes itself in a few files: Heroku's
`Procfile` and `app.json`, Render's `render.yaml` Blueprint; on Kubernetes,
its manifests ([below](#kubernetes)). flotila converts them into a [`flotila.yaml`](/guide/as-code) for one project
environment, the way it converts a
[docker-compose file](/guide/as-code#from-docker-compose) or a
[docker run command](/guide/as-code#from-a-docker-run-command). The conversion
is offline and changes nothing: read the warnings, edit the file, then
`flotila plan` and `flotila apply` it.

```sh
flotila import heroku . -project shop -env production -o flotila.yaml
flotila import render render.yaml -project shop -o flotila.yaml
flotila import kubernetes -f k8s/ -o flotila.yaml
flotila plan            # then apply
```

In the UI, *Import* on an environment (or the command palette) has a tab
for each: paste or upload the files, convert, edit the result and continue
to the plan. The API is `POST /api/import/heroku`,
`POST /api/import/render` and `POST /api/import/kubernetes`
([API](/reference/api)).

Common to Heroku and Render:

- **Code** is built from git: the repository the files name, else
  `-repo` (the CLI's default is the directory's `origin` remote and
  branch), else the placeholder `${GIT_REPO}`. Pushes build once the
  repository is connected ([GitHub](/guide/github),
  [GitLab or Gitea](/guide/gitlab) or a [deploy hook](/guide/cli#deploy-hooks)).
- **Commands** with shell syntax (`$PORT`, `&&`, quotes) run in `sh -c`, as
  both platforms run them; plain ones are split into words.
- **Generated secrets** (`generator: secret`, `generateValue: true`) get
  random values in the converted file: keep it private. **Values the
  platform asks for at setup** (`required` without a value, `sync: false`)
  become `${NAME}` placeholders: `flotila plan` fills them from its
  environment; in the UI, replace them before planning.
- **Data is not migrated** by the import: databases start empty. Fill
  each from the old one by URL with an [import of an external
  database](/guide/database-backups#importing-an-external-database)
  (`flotila db import`).
- `${NAME}` in a value is written as `$${NAME}` so that it stays text.

## Heroku

`flotila import heroku [DIR]` reads `DIR/Procfile` and `DIR/app.json`
(either may be missing, not both). The project defaults to app.json's
`name`.

- **One app** named after app.json's `name`, built with
  [Railpack](/guide/builds#builders) (`builder: railpack`): it detects the
  language as buildpacks do. Official buildpacks (`heroku/ruby`) are noted;
  others are not run (put their steps in a Dockerfile or
  `source.build_args` `RAILPACK_BUILD_CMD`). `stack: container` builds the
  repository's Dockerfile; `heroku.yml` is not read.
- **Procfile**: `web` becomes the service `web` on port 5000 (flotila sets
  `PORT` for git builds, so `$PORT` works); `release` becomes the app's
  [release command](/guide/concepts); every other process type a worker
  service of the same name (`clock`, `sidekiq`). Without a Procfile the
  app gets one web service running Railpack's detected start command.
- **formation**: `quantity` becomes the service's count, `size` its CPU and
  memory (`standard-1x` 500 MHz / 512 MB, `standard-2x` 1000 MHz / 1 GB,
  `performance-m` 2 CPUs / 2.5 GB, `performance-l` 8 CPUs / 14 GB …).
- **env**: a string or `value` is copied; `generator: secret` gets a
  random value; `required` (the default) without a value is a placeholder;
  an optional one without a value is left out.
- **addons**: `heroku-postgresql` becomes the postgres database `db` linked
  as `DATABASE_URL`, `heroku-redis` (and `rediscloud`) a redis database
  linked as `REDIS_URL`, JawsDB and ClearDB MySQL/MariaDB; `as: NAME`
  links as `NAME_URL`; `options.version` is kept. Plans are not converted
  (the database takes flotila's defaults). `scheduler`: add its jobs as
  [cron entries](/guide/cron) (Heroku keeps them outside app.json). Other
  add-ons are warnings: set the env they provided by hand.
- `scripts.postdeploy` is a warning (run it once with `flotila run`);
  `environments` (review apps, CI) are a warning: previews are a project
  setting in flotila ([previews](/guide/previews)).

```yaml
# Procfile                       # app.json
web: bundle exec puma            # {"name": "shop", "repository": "https://github.com/acme/shop",
worker: bundle exec sidekiq      #  "formation": {"web": {"quantity": 2, "size": "standard-2x"}},
release: bin/rails db:migrate    #  "addons": ["heroku-postgresql"],
                                 #  "env": {"SECRET_KEY_BASE": {"generator": "secret"}}}
```

becomes

```yaml
project: shop
environments:
  production:
    apps:
      shop:
        source: {repo: https://github.com/acme/shop, builder: railpack}
        release: [bin/rails, db:migrate]
        databases: [{db: db, env: DATABASE_URL}]
        env: {SECRET_KEY_BASE: 3f1c…}
        services:
          - {name: web, port: 5000, count: 2, cpu: 1000, memory_mb: 1024, command: [bundle, exec, puma]}
          - {name: worker, command: [bundle, exec, sidekiq]}
    databases:
      db: {kind: postgres}
```

## Render

`flotila import render [FILE]` reads a Blueprint (default `render.yaml`).
A Blueprint with `projects:` converts the environment named like `-env`
(else the first one) of the first project, whose name is the default
project.

- **Services** each become an app named like the service:
  - `type: web` a service `web` with a port (`PORT` from envVars, else
    10000, Render's default), `domains`, `healthCheckPath` as
    `health_path`, `ipAllowList` as the edge's `allow_ips`;
  - `type: worker` a service `worker` without a port;
  - `type: pserv` a service with a port but no domain, reached by other
    apps at its [service address](/guide/env#references);
  - `type: keyvalue` (and the old `redis`) a valkey (redis) database,
    `maxmemoryPolicy` as `redis.maxmemory_policy`;
  - `type: cron` a [cron entry](/guide/cron) of the app built from the same
    code (runtime, repository, branch, root directory), else an app of its
    own whose service runs no instance (count 0).
- **runtime**: `docker` builds the Dockerfile (`dockerfilePath`,
  `dockerContext`, `rootDir`), `dockerCommand` is the command; `image`
  deploys `image.url`; `static` (and `type: static`) is a
  [static site](/guide/builds#static-sites): `buildCommand`,
  `staticPublishPath`, a `/* → /index.html` rewrite as `spa`, redirects;
  the native runtimes (`node`, `python`, `ruby`, `go`, `rust`, `elixir`)
  build with Railpack, `buildCommand` as the build argument
  `RAILPACK_BUILD_CMD`, `startCommand` as the command. `preDeployCommand`
  is the release command; `buildFilter` `paths` / `ignoredPaths` are
  [watch paths](/guide/builds).
- **plan** reserves the instance type's size (`starter` 0.5 CPU / 512 MB,
  `standard` 1 CPU / 2 GB, `pro` 2 CPUs / 4 GB …): right-size it later
  ([right-sizing](/guide/rightsizing)). `numInstances` is the count,
  `scaling` [autoscaling](/guide/app-autoscaling) (min, max, CPU/memory
  target), `maxShutdownDelaySeconds` the
  [shutdown](/guide/concepts#graceful-shutdown) timeout.
- **disk** is a [volume](/guide/volumes) at `mountPath` (no size: it grows
  with the node's disk); such a service runs one instance.
- **envVars**: `value` copied; `generateValue` random; `sync: false` a
  placeholder; `fromDatabase` and `fromService` of a Key Value become
  [links](/guide/databases): `connectionString` the link's `env`, `host`,
  `port`, `hostport`, `user`, `password`, `database` its `env_parts`;
  `fromService` with `envVarKey` a reference <code v-pre>${{app.KEY}}</code>
  ([env](/guide/env)); a service's `host`, `port` and `hostport` its
  [service address](/guide/env#references)
  (<code v-pre>${{app.web.HOST}}</code>), other properties its first domain;
  `fromGroup` takes the env group.
- **envVarGroups** become env groups of the environment.
- **databases** become postgres databases: `postgresMajorVersion` is the
  version, the plan's memory (`basic-1gb`, `pro-8gb`) is `memory_mb`,
  `readReplicas` [replicas](/guide/databases), `highAvailability` a replica
  with automatic failover. `databaseName` and `user` are not kept: links
  give apps the URL.
- `region`, `previews`, `autoDeploy` and the like are warnings or ignored.

## Kubernetes

`flotila import kubernetes -f FILE` reads Kubernetes manifests: YAML
documents separated by `---` (or JSON; `List` objects are unpacked), from
files, a directory's `.yaml`/`.yml`/`.json` files (`-f` repeats) or stdin
(`-f -`). Helm charts are not read: render them first.

```sh
helm template shop ./chart -f values.prod.yaml | flotila import kubernetes -f - -o flotila.yaml
```

The project defaults to the manifests' namespace (when they name one other
than `default`); several namespaces become one environment. The import goes
through the [docker-compose importer](/guide/as-code#from-docker-compose),
so its rules apply: well-known database images become databases, env values
pointing at them become links, workloads with the same image and env become
one app with several services.

- **Workloads**: a `Deployment`, `StatefulSet`, `ReplicaSet` or bare `Pod`
  becomes an app service named after the `Service` that selects it (the
  host name the others use), else after itself; `replicas` is the count. A
  `DaemonSet` becomes a [global service](/guide/concepts#global-services)
  (one instance per node; with volumes, one instance and a warning). A workload whose main
  container runs `postgres`, `mysql`, `mariadb`, `mongo`, `redis`,
  `valkey`, `clickhouse`, `rabbitmq` … becomes a flotila database of that
  kind: its other containers, init containers and data are not taken over.
- **The main container** is the one a Service routes to, else the one named
  like the workload, else the first. `command` becomes the
  [entrypoint](/guide/concepts#entrypoint-and-command), `args` the command.
  `resources.requests` are the reservation (CPU in MHz, memory in MB),
  `limits.memory` above the request `memory_max_mb`
  ([memory oversubscription](/guide/concepts)). `workingDir` and
  `securityContext.runAsUser`/`runAsGroup` (the container's, else the
  pod's) are [container options](/guide/concepts#container-options); the
  user also owns the service's volumes. `terminationGracePeriodSeconds` is
  the [shutdown](/guide/concepts#graceful-shutdown) timeout.
- **Other containers** become [sidecar tasks](/guide/sidecars) (no image
  when they run the app's image; their own env, ports and volume mounts
  dropped with a warning). **Init containers** become init tasks; one with
  `restartPolicy: Always` (a native sidecar) a sidecar task.
- **Probes**: the readiness probe (else the liveness probe) is the service's
  [health check](/guide/concepts): `httpGet` (path, `Host` and other
  headers), `tcpSocket`, `exec` as a command check, `grpc`; `periodSeconds`
  and `timeoutSeconds` its interval and timeout. A liveness probe's
  `failureThreshold` restarts an instance after that many failures, its
  `initialDelaySeconds` (or a startup probe's whole window) is the grace.
  The check runs on the service's port.
- **Services and Ingresses**: the port a Service's `targetPort` (or an
  Ingress backend) names is the service's port, other container ports
  [extra ports](/guide/edge#extra-ports). An Ingress rule's `host` is a
  domain; a path prefix other than `/` is the service's
  [path](/guide/edge) (`rewrite-target: /` strips it); regular expression
  paths are dropped. `tls` is not needed: the edge gets certificates
  itself. Other annotations are listed in a warning (the service's edge
  settings cover rate limits, IP allow lists, basic auth, headers, CORS and
  body limits). `LoadBalancer` and `NodePort` Services: a TCP port at the
  edge is `tcp_port: auto`.
- **ConfigMaps and Secrets**: `envFrom` and `valueFrom` fill the env
  (`$(VAR)` references to earlier variables are expanded); `fieldRef`
  values are dropped (flotila sets `NOMAD_*` variables). Mounted as a volume,
  each key (or `items`, or the one `subPath`) becomes a
  [config file](/guide/config-files) with its `defaultMode`; a Secret's file
  is a secret file. Secret values are decoded and **written into the
  converted file**: keep it private. Host names of Services
  (`postgres.shop.svc.cluster.local`, `postgres-0.postgres…`) in env values
  are recognized, so a URL to a database becomes a link.
- **Volumes**: a `persistentVolumeClaim` or a StatefulSet's
  `volumeClaimTemplates` is a [volume](/guide/volumes) (size and storage
  class are not kept; it starts empty, not seeded from the image); `emptyDir`
  with `medium: Memory` a tmpfs (`sizeLimit` its size); other `emptyDir`,
  `hostPath` and projected volumes are dropped with a warning.
- **CronJobs** become [cron entries](/guide/cron) of the app running the
  same image (`schedule` with `@hourly`-style macros and `CRON_TZ=`,
  `timeZone`, `suspend`; the entry runs with the app's env, so a CronJob's
  differing env is a warning), else of an app of its own whose service runs
  no instance (count 0). **Jobs** that look like migrations (`migrate`,
  `alembic`, `flyway` … in the name or command) become the
  [release command](/guide/concepts) of the app with the same image and
  env; other Jobs are one-off tasks to run with `flotila run`.
- Not converted, with a warning: `HorizontalPodAutoscaler` (set
  [autoscale](/guide/app-autoscaling)), `nodeSelector`/`affinity`/
  `tolerations` ([placement](/guide/placement)), `imagePullSecrets`
  (registry credentials in flotila), RBAC, `NetworkPolicy`
  ([network isolation](/guide/network-isolation)), lifecycle hooks,
  `privileged`, `capabilities.add` and host namespaces (flotila gives apps
  no host access).
- A container's `readOnlyRootFilesystem`, `capabilities.drop` and
  `allowPrivilegeEscalation` become its [hardening](/guide/concepts#hardening)
  options `read_only`, `cap_drop` and `no_new_privileges`.

```yaml
# Deployment shop (ghcr.io/acme/shop:1.4.2, port 3000, envFrom a ConfigMap,
# readinessProbe httpGet /up, requests 250m / 512Mi), Service shop → 3000,
# Ingress shop.example.com → shop, Deployment redis (redis:7.4) + Service redis
project: shop
environments:
  production:
    apps:
      shop:
        image: ghcr.io/acme/shop:1.4.2
        env: {RAILS_ENV: production}
        databases: [{db: redis}]          # REDIS_URL pointed at redis.shop.svc
        services:
          - {name: web, port: 3000, cpu: 250, memory_mb: 512,
             domains: [shop.example.com], health: {path: /up, interval: 5s, timeout: 2s}}
    databases:
      redis: {kind: redis, version: "7.4"}
```
