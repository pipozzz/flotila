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

## Terminal

App and database pages have a **Terminal** card: a shell (bash, else sh) in a
running instance, through `nomad alloc exec` over a websocket, with a real TTY
(resize, `top`, `vi`). Deployers can open one in apps of their projects; a
database shell is admin-only. Each session is written to the audit log with
its user, instance and duration. Images without a shell (distroless, scratch)
cannot be entered.
