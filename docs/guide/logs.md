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

## Reading log lines

Both views, the Logs tab of an app or database and the Logs page, draw
lines the same way:

- **JSON lines** (pino, zap, logrus, slog, bunyan, Serilog's compact form
  and the like) and **logfmt** lines (`level=info msg="done" path=/x`) are
  parsed in the browser into a time, a level, the message and the other
  fields. The message comes first with a few fields after it; the `json` or
  `logfmt` button next to a line opens all its fields (nested objects as
  dotted keys) and copies the raw line. Plain text stays as it is, with a
  level guessed from words like `ERROR`, `[warn]` or klog's `E1225`, and
  indented lines, stack frames and `Caused by:` take the level of the line
  above, so a stack trace stays with its error.
- Errors are tinted, warnings yellow. On the Logs tab **All levels** /
  **Warnings and up** / … hides lines below a level (lines without a level
  show only with All levels); on the Logs page the **Level** filter of the
  search does the same in the store.
- **Wrap** breaks long lines; **Relative times** shows "3m ago" instead of
  the clock time (with milliseconds; the date when it is not today). Both
  are remembered in the browser.

Nothing is stored for this and nothing in a line is ever rendered as HTML:
values are printed as text, and [masked secrets](#masked-secrets) stay
masked.

### Context and links

Each line on the Logs page has two buttons:

- **Context** opens the lines around it: the same app and service (or the
  whole scope for a platform job's line), every level and text, 20 lines on each side by
  default (5 to 100), the line itself highlighted. **Newer lines** and
  **Older lines** read on from there; × goes back to the search.
- **Copy a link** copies an address like
  `#/logs?project=shop&environment=production&app=web&at=<time>` that opens
  the same context for anyone allowed to see it.

**Copy link** above the lines copies the filters and pins the time range
(`&before=<time>`), so the link shows the same lines later; the *until*
chip clears the pin.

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

## Masked secrets

Apps print their own secrets more often than one would think: a
`DATABASE_URL` in a startup banner, an API key in a debug line. Wherever
flotila shows an app's output to people, it replaces the values of the
app's secret env keys with `••••<KEY>`, so you see *which* secret leaked
but not the value:

```
boot: connecting to postgres://app:••••DATABASE_URL@shop-db:5432/app
stripe client ready (key ••••STRIPE_SECRET_KEY)
```

What is masked:

- **Which values**: the app's env, [per-service env](/guide/env#per-service-env),
  [env groups](/guide/env#env-groups), resolved <code v-pre>${{db.URL}}</code> references and
  [external secrets](/guide/env#external-secrets), and its linked databases'
  passwords. A value counts as a secret when its key matches the project's
  [stale secret](/guide/env#stale-secrets) patterns (by default `*_KEY`,
  `*_SECRET`, `*_TOKEN`, `*PASSWORD*`), when it is a
  [build secret](/guide/builds#build-arguments-and-secrets), or when it is a URL with a password (the
  whole URL and the password alone). Values shorter than 8 characters,
  `true`/`false` and the like, numbers and the app's own domains are left
  alone. Each value is also found URL-encoded and in base64.
- **Where**: the app's Logs tab and `flotila logs` (live and tail), central
  log search and live tail for the app's lines (its builds, cron entries
  and runs too), build output, one-off run and release output, cron run
  history, the log lines of [deploy failure explanations](/guide/concepts#why-a-deploy-failed)
  (and the `deploy_failed` notifications that carry them), and terminal
  recording playback. The live terminal itself is not changed. A text
  search in central logs does not return lines that matched only inside a
  masked value.
- **How**: the control plane builds one matcher per app from the variables
  its tasks read (never sent to the browser) and rebuilds it when the env,
  links or project settings change; a line without secrets passes
  unchanged.

The values are still in the stored logs and in what [log drains](/guide/log-drains)
ship: masking hides them from people reading the output through flotila, it
does not make printing secrets safe.

When an app prints a secret, flotila records a `secret_in_logs`
[event](/guide/events) (once per app, key and day) and the app's
[Security tab](/guide/security-checklist) fails *Output prints no secrets*
with the keys, where they were seen and when. Fix the app (and rotate the
value if the output reached anyone), then **Dismiss** the finding.

Admins of a project can turn masking off for debugging, with the switch on
the Logs page's *Exclusion filters* card or the API:

```sh
curl -X PUT -H "Authorization: Bearer $TOKEN" https://flotila.example.com/api/projects/shop/log-exclusions \
  -d '{"exclude": [], "mask_secrets": false}'
```

`logs.mask_secrets: false` is also kept in `flotila.yaml`; leaving it out
keeps the setting.

## Error tracking

Central logs have every error line, but nobody reads thousands of them.
flotila groups them like an error tracker does, without an SDK in the app:
each app's **Errors** tab lists the kinds of errors it printed, how often
(a sparkline of the last 7 days, with the deploys marked), when first and
last, and the deploy that ran when a kind first appeared.

How lines become groups:

- **Which lines**: every 30 seconds the control plane reads the new lines
  of apps (their services, not cron entries, runs or databases) at level
  `error`, lines on stderr without a level that name an error (`panic`,
  `fatal`, `exception`, `error`, `Traceback`, `TypeError: …`), and the
  lines a stack trace continues with.
- **Stack traces** of Go, Python, Node, Java, Ruby and PHP are joined into
  one error by their usual continuation lines (indented frames,
  `Caused by:`, `goroutine 1 [running]:`, `Stack trace:`, …) printed by the
  same instance within 2 seconds. A JSON line at level `error` is one
  error; its `stack` (or `stacktrace`, `exception`) field is its trace.
- **Grouping**: an error's exception type (`TypeError`,
  `java.lang.IllegalStateException`, a Go `panic`) and its top three frames,
  without line numbers, key its group within the service, so the same bug
  stays one group across messages, deploys and line moves. Without frames
  the type and the message count, without a type the first line; numbers,
  hex values, UUIDs, addresses, times and quoted values are taken out
  first, so `order 1234 failed` and `order 99 failed` are one group.
- **What is kept**: the title (the first occurrence's type and message), the
  top frame, first and last seen, a count per hour for 7 days and the latest
  occurrence's lines (masked like all output, see [masked
  secrets](#masked-secrets)), with links to the log search and its trace.
  At most 50 groups per app: a new one replaces the resolved group seen
  longest ago (else an open one, ignored ones last); groups not seen for 30
  days are dropped.

Each group is **open**, **resolved** or **ignored** (deployers set it on
the Errors tab or with `flotila errors resolve|ignore|reopen ID`). A group
never seen before is marked *new*; a resolved group that is printed again
opens as a *regression*. Both raise the `error_new` alert once
([alert rules](/guide/notifications#rules) scope and route it like the
others; it resolves when the group is resolved or ignored, or after a day),
and the [digest](/guide/notifications#digests) lists the groups
that became new in its period. An ignored group raises nothing. At most
three groups of one app raise the alert in one run, and the very first run
(after an upgrade or install) takes the errors it finds as the baseline
without alerting.

```sh
flotila errors                      # the linked app's open groups
flotila errors -a shop/prod/api -status all
flotila errors show 3f9c0a1b2c3d4e5f
flotila errors resolve 3f9c0a1b2c3d4e5f
```

The MCP tool `app_errors` lists them for an agent. Error tracking of the
logs needs central logs: without them the tab says why (groups from
[Sentry SDKs](#sentry-sdks) still arrive).
Reading the groups needs the `logs` [token scope](/guide/sign-in#token-scopes).

### Sentry SDKs

Apps that already use a [Sentry SDK](https://docs.sentry.io/platforms/)
can send their exceptions to flotila instead: they land in the same error
groups, marked `sdk`, with the top frames (`file:line in function`) and the
release of the latest event.

1. On the app's **Errors** tab, a project admin clicks **Make a DSN** in the
   *Sentry SDKs* card. The DSN looks like
   `https://<key>@flotila.example.com/api/sentry/1873204415` and is shown
   **once**: flotila keeps only a hash of the key. Copy it.
2. Give it to the SDK the usual way, for example `SENTRY_DSN` in the app's
   [env](/guide/env) (`flotila env set SENTRY_DSN=…`), then redeploy.

```python
import os
import sentry_sdk
sentry_sdk.init(dsn=os.environ["SENTRY_DSN"], release="shop@1.5.0",
                # flotila reads gzip, not brotli (which sentry-python picks
                # when the brotli package is installed)
                _experiments={"transport_compression_algo": "gzip"})
```

**Rotate** makes a new key (the DSN's path stays, the old key is refused at
once); **Revoke** turns it off. Both need the project's admin.

What flotila does with an event:

- SDKs post envelopes to `/api/sentry/api/<id>/envelope/` without signing
  in: the key in `X-Sentry-Auth` or `?sentry_key=`, plain, gzip or deflate
  (brotli is refused with 415),
  at most 5 MiB an envelope and 1 MiB an event (larger events are dropped).
  Requests are rate limited per key like other routes without sign-in
  (class `auth`, [rate limits](/guide/sign-in#rate-limits)); an SDK
  backs off on the 429.
- Only `event` items **with an exception** count; messages, transactions,
  sessions and attachments are accepted and dropped.
- **Grouping**: the SDK's `fingerprint` when it sends one (`{{ default }}`
  stands for the default), else the raised exception's type and its top
  three app frames (`in_app`), without line numbers, like the groups from
  the logs; frames without any marked in-app count as the app's.
- **What is kept**: only the exceptions (type, message, frames), release,
  environment and trace ID. User data, IP addresses, the request (URL
  query, cookies, headers such as `Authorization`), breadcrumbs, tags,
  extra data and frame variables are never read, so never stored. Email
  and IP addresses in messages are replaced, and the sample is masked like
  all output.
- A new group or a regression raises `error_new` like one from the logs.
  SDK events never push groups from the logs out of the 50 an app keeps:
  a new SDK group replaces only an older SDK group (else it is not kept).

SDK groups do not need central logs. Under an [admin
allowlist](/guide/hardening#admin-ui-access) the ingest path stays open
(the key is its secret), so browser SDKs can reach it.

Left out for now: the legacy `/store/` endpoint, breadcrumbs and tags in
the group, and adding `SENTRY_DSN` to the app's env automatically.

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
GET /api/logs?…&after=<time>&range=24h&limit=21         the lines from that time on (a line's newer context)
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
