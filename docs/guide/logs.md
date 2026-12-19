# Central logs

The output of every app, database and platform job goes into one store, so
it can be searched after its instances are gone, across instances and apps.
**Logs** in the sidebar (and *central logs* on each app's Logs tab) searches
by project, environment, app or database, service, level, text and time
(15 minutes to 7 days), newest first with older pages, or follows new lines
live. Admins also see the platform's own jobs (control plane, edge, builds,
backups). A project-limited user only ever gets lines of their projects:
the control plane builds every query itself.

To also send a project's app logs to Loki, Datadog, Better Stack, syslog
or an HTTP endpoint, add a [log drain](/guide/log-drains).

The app and database pages keep their live view of the running instances
(Nomad's own log files on the node); central logs are what remains.

## How it works

| Part | Job (namespace `flotila-system`) | What it does |
|---|---|---|
| Collector | `flotila-log-collector`, system job: [Vector](https://vector.dev) on every node | reads the output of the containers Nomad runs from the Docker API (socket mounted read-only) and sends it to the store |
| Store | `flotila-logs`, one instance: [VictoriaLogs](https://docs.victoriametrics.com/victorialogs/) | keeps the lines with their fields, searches, tails; Nomad service `flotila-logs` |

Each line gets `namespace`, `job`, `group` (service), `task`, `alloc`
(first 8 characters), `node`, `stream` (stdout, stderr), `project`,
`environment` and `app` (from the job ID), and `level`: the `level`,
`lvl` or `severity` field of a JSON line, else the first of error, warn,
info, debug (and their usual spellings: fatal, panic, warning, …) in its
first 120 characters, mapped to `error`, `warn`, `info`, `debug`;
empty when there is none. Level filters mean "this level and worse".
JSON lines with a trace ID (`trace_id`, `traceId`, `traceID`,
`otelTraceID` or `trace.id`) also get `trace_id`, linking them to their
trace on the Traces page ([Tracing](/guide/tracing)); `trace=<id>` finds
the lines of one trace.

The collector needs the Nomad clients to label containers with their job,
group and task (bootstrap.sh sets it; on your own cluster add it to the
docker plugin, see [Nomad client settings](/guide/install#nomad-client-settings),
and restart the clients). Containers started without the labels are
skipped. Lines wait in memory while the store is away (restarts, moves);
beyond 20,000 the newest are dropped.

## Sizing

Sized for a small cluster: the store reserves 512 MB of memory and keeps
**7 days**, dropping the oldest days beyond **8 GB** of disk; each
collector reserves 128 MB. Change them when installing:

```sh
LOGS_RETENTION=14d LOGS_MAX_DISK_MB=20000 deploy/install.sh
```

or `nomad job run -var retention=14d -var max_disk_mb=20000
deploy/jobs/logs.nomad.hcl`. VictoriaLogs compresses well (often 10x or
more for app logs), so 8 GB holds a lot; a chatty app is the usual way to
fill it, and the oldest days go first. The history is on a sticky ephemeral
disk: it survives job updates and restarts and moves with the store, but
is lost with its node.

`CENTRAL_LOGS=false deploy/install.sh` leaves both jobs out; the Logs page
then says so. To use a VictoriaLogs of your own, set
`FLOTILA_LOGS=host:port` on the control plane and point the collector at it.

## API

```
GET /api/logs?project=shop&environment=production&app=web&service=web&level=error&q=timeout&range=1h&limit=200
GET /api/logs?…&before=<time of the last line>          the page before it
GET /api/logs/tail?…                                    new lines as NDJSON, a few seconds behind
GET /api/logs/status                                    {"available": true}
```

`scope=platform` (the platform's jobs) and `scope=all` are for admins; the
default is apps and databases. See the [API reference](/reference/api).
