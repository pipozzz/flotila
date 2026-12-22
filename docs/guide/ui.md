# UI, metrics and terminal

Embedded in the binary, no CDN. The UI is Svelte + Tailwind in `web/`, built
to `internal/server/ui/dist` by the Dockerfile (`cd web && npm ci && npm run
build` for a local binary; `npm run dev` proxies to `FLOTILA_URL`). A binary
built without it serves the previous single-file UI, which for this release
also stays at `/legacy/`. It covers an overview of the fleet, a map of each
environment, rollouts, a command palette, light and dark themes, and
projects with their environments, apps and databases per environment, create/edit
(image or git repo), instances with health, builds with live logs, one-click
rollback to any successful build, webhook URL + secret. A rollback sticks: the
reconciler only auto-deploys builds newer than the last one it handled.

Every app and database page shows **live metrics** (CPU and memory per
instance against its limit, refreshed every 3 s), a **history** of the
metrics over a time range, and **logs** (one instance or all of them,
tailing live; what Nomad keeps on the node, rotated files); older lines and
search across instances and apps are in the [central logs](/guide/logs).

Metrics need `telemetry { publish_allocation_metrics = true }` in the Nomad
client config (since Nomad 1.10.2 clients do not collect per-allocation usage
without it); otherwise the numbers stay at 0.

The **Account** page has your API tokens, the CLI's `flotila login`
command, the [MCP](/guide/mcp) connection for AI agents and a download of
the API's [OpenAPI description](/reference/api#openapi)
(`/api/openapi.json`, every route with its role and token scope, for
client generators and API tools).

## Concurrent edits

Two people (or a person and a script) editing the same app, database or
project do not silently overwrite each other. The edit forms remember the
version (ETag) they were filled from and save with `If-Match`; when
somebody else saved in the meantime, nothing is saved and a dialog says
so:

- **Reload** shows the current version; the edits in the form are dropped.
- **Overwrite** (app and database forms) saves the form as it is over the
  other change.
- **Save my change** (project settings, which save one setting at a time)
  applies just that setting on top of the current project.
- **Keep editing** closes the dialog and keeps the form.

The same check is open to API clients (`ETag` on GET, `If-Match` on
PUT/PATCH/DELETE, 412 on a conflict), and creating POSTs such as builds,
backups, dumps, restores, runs, imports and tokens take an
`Idempotency-Key` so a retried request runs once: see
[optimistic concurrency and idempotency keys](/reference/api#optimistic-concurrency-and-idempotency-keys).
`flotila env set` and `flotila apply` use `If-Match` too.

## Search and command palette

**Ctrl+K** (**⌘K** on a Mac), **/** or the search box at the top of the
sidebar opens the command palette. What you type is searched on the
server (`GET /api/search`, debounced) across projects, environments,
apps, services, domains (a domain opens its app), databases, status
pages and uptime checks, the text of app and database [notes](#notes)
(shown with the words around the match), plus users and teams for admins. Results are
exactly what the list pages would show you: a user limited to projects
or bound to some sees only theirs, a token limited to projects only those.
Matches rank exact, then prefix, then the start of a word (after `-`,
`.`, `/`, a space), then anywhere, case-insensitive; a query with `/`
also matches `project/environment/name`. At most 8 results per type are
listed.

The palette also matches its pages (overview, rollouts, logs, uptime,
users, …), creating apps and databases per environment, the theme and
sign-out. For the best app results it offers quick actions: the logs,
a shell and **Redeploy** (deployers; every instance replaced like a
deploy of the same settings, after a confirmation, through
`PATCH {"restarted": …}`), and for a postgres, mysql, mariadb or redis
database its SQL console. Arrow keys move, Enter opens, Esc closes.
Opened results are kept as **recent items** in the browser's local
storage (8, shown when the box is empty; "Clear recent items" forgets
them).

The same search is `flotila open TERM` in the [CLI](/guide/cli#open-in-the-browser) and
the `search` tool of the [MCP endpoint](/guide/mcp).

## Notes

Every app and database has a **Notes** card on its overview: Markdown
for a runbook, its owners and useful links, up to 32 KiB. It is shown
with the same safe renderer as postmortems: headings, lists, bold,
italic, `code`, code blocks and `http(s)` links; HTML in the text is
shown as text, never run. Viewers of the project read it, deployers
edit it (**Edit**, with a preview) and the card shows who changed it
last and when.

Each save keeps the version before it: the last 10 are listed under
**History**, each can be viewed and restored (a restore is a new
version). Two people editing at once do not overwrite each other: the
editor saves against the version it started from and is told to reload
when someone else saved first (409).

Notes are found by the [search](#search-and-command-palette) (a match
in a note ranks below a match in a name), go with their app or
database when it is deleted, and are carried by
[projects as code](/guide/as-code) as `notes`.

API: `GET /api/apps/{id}/notes` and `PUT` with `{"text","version"}`,
`GET /api/apps/{id}/notes/versions/{n}`; the same under `/api/dbs/{id}`
([API](/reference/api)).

## Metrics history

Charts over the last hour, 6 hours, day, 7 or 15 days (about 240 points
each, refreshed every minute, hover for the values):

| Where | Charts |
|---|---|
| App page | per service: CPU (of what it reserves), memory, running instances, restarts; for services with domains, from the edge: requests per second, server errors (5xx) per second, latency (95th percentile), traffic in and out |
| Database page | CPU, memory, restarts |
| Cluster page (admins) | per node: CPU, memory and disk use; the edge in total: requests and 5xx per second, traffic in and out |

The history comes from the Prometheus that the
[app autoscaling](/guide/app-autoscaling) job (`flotila-autoscaler`, on by
default) runs: without it the charts say so and the live metrics still
work. It keeps 15 days (job variable `retention`), at most 1 GB on disk
(`retention_size`), on a sticky ephemeral disk: the history survives job
updates and restarts and moves with the allocation, but is lost with its
node. Memory and disk grow with the number of domains at the edge (the
latency histograms are the bulk, about 100 series per domain and status
code): a cluster with 50 domains stays under 10k series, around 150 MB of
memory and 500 MB of disk for 15 days. The job reserves 384 MB for
Prometheus.

The same history sizes each service's CPU and memory reservation: see
[Right-sizing](/guide/rightsizing).

To use a Prometheus of your own instead, set `FLOTILA_PROMETHEUS=host:port`
on the control plane; it must scrape what the job's Prometheus scrapes
(`deploy/jobs/autoscaler.nomad.hcl`: the Nomad agents' `/v1/metrics` and the
edge's metrics listener). The node charts need `publish_node_metrics = true`
and `prometheus_metrics = true` in the Nomad telemetry (bootstrap.sh sets
both). Per-node network traffic is not shown: Nomad does not report it; the
edge charts show the HTTP traffic. Database disk use is not measured yet.

### Deploy markers

The time charts of an app (Metrics, the custom metrics charts, Traffic and
the SLO burn rate) and of a database draw a thin dashed vertical line
wherever something changed it inside the chart's window, so a jump in
latency or memory can be put next to its cause. Hover near a line for what
it was, who did it, the job version, the image and the commit. **Markers**
next to the range picker turns them off and on; the browser remembers the
choice for every chart.

| Marker | Colour | What |
|---|---|---|
| Deploy | accent | a new job version: an image, a build or a settings change |
| Rollback | warning | a deploy of an image deployed before the previous one |
| Failed | red | a deploy that failed (or failed its verification) |
| Restart | grey | a redeploy that only restarts, or an in-place restart |
| Scale, Pause, Resume, Sleep, Wake | grey | counts or autoscaling bounds changed, the app paused or resumed, a service slept or woke |
| Change, Restore, Update, Failover, Refresh | accent / warning | databases: a saved change, a restore, a minor version update, a failover, a refresh |

Nothing new is stored: an app's markers come from its
[deploy history](/guide/concepts) (the last 30 deploys, classified by what
changed against the deploy before) and, for older or other changes, from the
[event log](/guide/events) (10,000 events). The markers of a window come
from `GET /api/apps/{id}/markers?from=&to=` (and `/api/dbs/{id}/markers`).

## Terminal

App and database pages have a **Terminal** card: a shell (bash, else sh) in a
running instance, through `nomad alloc exec` over a websocket, with a real TTY
(resize, `top`, `vi`). Deployers can open one in apps of their projects; a
database shell is admin-only. Each session is written to the audit log with
its user, instance and duration. Images without a shell (distroless, scratch)
cannot be entered.
