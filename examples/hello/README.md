# flotila hello

flotila's demo app: a guestbook that shows the platform at work. Deploy
it on your cluster and use it to try deploys, canaries, rollbacks, logs,
traces, metrics, autoscaling, alerts, SLOs, cron jobs and backups.
[The 15-minute tour](https://flotila.dev/guide/tour) walks through each one.

![The demo's page: the version in its colour, the answers by version, the guestbook, the queue and the chaos buttons](https://flotila.dev/screenshots/hello.png)

## What it is

One Go binary with four roles:

| Command | Runs as | What it does |
|---|---|---|
| `web` (default) | service `web`, port 8080 | The page: who answered (instance, version, node, build) in a colour per version, the guestbook, the queue and the chaos buttons. `/api/info`, `/api/messages`, `/healthz`, `/metrics`. |
| `worker` | service `worker`, metrics on 9090 | Takes jobs from the Redis list `hello:jobs` and answers each message. |
| `migrate` | the release command | Creates or updates the tables, once per new image, before it starts. |
| `cleanup` | cron, hourly | Removes messages older than `KEEP_FOR` (7 days). |

It reads what flotila gives it:

- `DATABASE_URL` and `REDIS_URL` from the linked postgres and redis
  databases;
- `APP_VERSION`: the version it shows (default: the build's), and so its
  colour. Change it and save to deploy a new version;
- `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_SERVICE_NAME` and
  `OTEL_RESOURCE_ATTRIBUTES` while flotila's tracing runs: spans go over
  OTLP/HTTP (JSON), and a message's trace runs from the request through
  the queue to the worker;
- `NOMAD_ALLOC_ID`, `NOMAD_NODE_NAME` and the job's meta
  (`NOMAD_META_flotila_build`).

Logs are JSON lines on stdout with `trace_id` and `span_id`. Other
settings: `PORT`, `METRICS_PORT`, `QUEUE`, `WORK_TIME` (per job, default
300ms), `KEEP_FOR`, `COLOR` (a CSS colour instead of the version's).

The "Slow down" and "Fail half" buttons set a Redis key with a TTL, so for
a few minutes every instance answers in 2-3.5 s or fails half its
requests with a 500: enough for the `latency_high` and `error_rate`
alerts, the SLO's burn alerts and a canary's automatic abort. "Back to
normal" ends it at once.

## Deploy it

**From the UI**: Overview → *Try the demo app* on a new cluster, or
*Templates* → *flotila hello (demo)* into any environment. The template
builds this directory from flotila's repository, so the cluster needs the
build registry ([bootstrap.sh](https://flotila.dev/guide/install)
installs it).

**As code** with [`flotila.yaml`](flotila.yaml) in this directory:

```sh
curl -fsSLO https://raw.githubusercontent.com/pipozzz/flotila/main/examples/hello/flotila.yaml
export HELLO_DOMAIN=hello.example.com     # or hello.<your apps domain>
flotila plan -f flotila.yaml
flotila apply -f flotila.yaml
```

**As an image**: each flotila release from v0.31.0 on publishes
`ghcr.io/pipozzz/flotila-hello:<version>` (amd64 and arm64), for a cluster
without the build registry: set `image:` instead of `source:` in
`flotila.yaml`.

**From your own copy**: change `source.repo` (and add a GitHub connection
for builds on push), or upload a checkout into the app with
`flotila deploy -dir .` from this directory.

## Develop

```sh
go test ./...
docker run -d --name pg -e POSTGRES_PASSWORD=pw -p 5432:5432 postgres:17-alpine
docker run -d --name redis -p 6379:6379 redis:7-alpine
export DATABASE_URL='postgres://postgres:pw@localhost:5432/postgres?sslmode=disable' REDIS_URL=redis://localhost:6379
go run . migrate && (go run . worker &) && go run . web    # http://localhost:8080
```

It depends on [pgx](https://github.com/jackc/pgx) only: the Redis client,
the Prometheus metrics and the OTLP exporter are small and in this
directory, so you can read what goes over the wire. A real app would use
the Redis, Prometheus and OpenTelemetry client libraries.
