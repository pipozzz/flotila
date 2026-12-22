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

## Saved searches

**Save current filters** on the Logs page keeps the filters (scope,
project, environment, app, service, level, text, trace and time range)
under a name; **Saved searches** lists them and opens one in a click.
A search is your own, or **shared with its project**: everyone who sees
the project lists it, and the project's deployers save and remove shared
searches (a shared search is about the project's apps and databases, not
the platform's jobs). Saving the same name again replaces the search.

A saved search holds filters, never LogsQL, and runs through the same
checks as a search typed by hand: a project-limited user who opens a
shared search still gets lines of their projects only, and a search
whose project is no longer theirs is listed with the reason and does not
run. Searches are kept in Nomad Variables: `flotila/log-searches/<project>`
for shared ones and `flotila/log-searches/user/<name>` for a user's own
(50 each), removed with the project or the user.

An admin turns a saved search into a [`log_match` alert
rule](/guide/notifications#log-rules) with **Alert**: the rule counts the same
lines (text, level, scope, service) within a window, by default the
search's time range up to a day. Searches of one trace or of the
platform's jobs do not become rules.

From the CLI:

```sh
flotila logs search -p shop -level error -q timeout -range 6h
flotila logs search -p shop -e production -level error -save "Shop errors" -shared
flotila logs search -list                       # saved searches you can run
flotila logs search -saved "Shop errors"        # run one
flotila logs search -saved "Shop errors" -range 24h -json   # flags change it for this run
```

## Exclusion filters

Health checks, load balancer probes and chatty debug output can be most
of a project's lines. **Exclusion filters** (the card on the Logs page
once a project is picked; admins of the project edit them) drop such
lines in the collector on each node, before they reach central logs and
any [log drain](/guide/log-drains), so they cost neither disk nor a
drain's bill. A project has up to 20 rules; a rule matches a line when
all of its fields do:

| Field | Meaning |
|---|---|
| `environment`, `app`, `service` | narrow it to an environment, an app, a service (task group); empty: any |
| `stream` | `stdout` or `stderr`; empty: both |
| `contains` | a piece of text the line has (case-sensitive), or |
| `regex` | a regular expression searched in the line (RE2 syntax, at most 500 characters; `(?i)` ignores case) |
| `sample` | keep one in this many matching lines (2-100000) instead of dropping them all |
| `note` | why the rule is there |

Only the lines of the project's apps and databases are filtered, never the
platform's own jobs. **Try** runs a rule over the newest 1000 lines of its
scope from the last hour and says how many it would drop, with examples.
Each rule shows how many lines it dropped in the last hour, counted by
the collectors (a sampled rule: the lines it did not keep); the counters
start again when the collectors restart, which every change of the
rules or drains does, so they are approximate.

The rules are kept in the project (`logs.exclude`, also through `PUT
/api/projects/{project}`, where an omitted `logs` keeps them and `{}`
removes them) and every change is in the audit log. The collector runs a
Vector `filter` transform per rule (a `sample` one for sampled rules)
between its parsing and its sinks. Regular expressions are checked so
they mean the same in Vector (Rust's regex): `\Q…\E`, `\<`, `\>`, octal
escapes and a `{` that does not start a repetition are refused; `\d` and
`\w` match Unicode digits and letters in Vector.

A collector installed by an older release ignores the rules until it is
reinstalled on the Components page; the card says so.

```sh
curl -X PUT -H "Authorization: Bearer $TOKEN" https://flotila.example.com/api/projects/shop/log-exclusions \
  -d '{"exclude": [{"app": "web", "contains": "GET /healthz"},
                   {"regex": "(?i)^debug", "sample": 100, "note": "keep 1% of debug lines"}]}'
```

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
GET /api/logs/searches                                  saved searches (own + shared)
POST /api/logs/searches {"name": "Shop errors", "shared": true, "project": "shop", "level": "error"}
DELETE /api/logs/searches/<id>
POST /api/logs/searches/<id>/alert {"name": "shop-errors", "threshold": 5}   (admin)
GET /api/projects/<project>/log-exclusions              exclusion filters with dropped lines
PUT /api/projects/<project>/log-exclusions {"exclude": [...]}   (admin of the project)
POST /api/projects/<project>/log-exclusions/preview {"app": "web", "contains": "GET /healthz"}
```

`scope=platform` (the platform's jobs) and `scope=all` are for admins; the
default is apps and databases. See the [API reference](/reference/api).
