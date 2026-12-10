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

Every app and database page shows **metrics** (CPU and memory in total with a
graph, and per instance against its limit, refreshed every 5 s) and **logs**
(one instance or all of them, tailing live). flotila stores no history: the
graph covers the time the page has been open, logs are what Nomad keeps on the
node (rotated files). For long-term retention ship both to your own stack.

Metrics need `telemetry { publish_allocation_metrics = true }` in the Nomad
client config (since Nomad 1.10.2 clients do not collect per-allocation usage
without it); otherwise the numbers stay at 0.

## Terminal

App and database pages have a **Terminal** card: a shell (bash, else sh) in a
running instance, through `nomad alloc exec` over a websocket, with a real TTY
(resize, `top`, `vi`). Deployers can open one in apps of their projects; a
database shell is admin-only. Each session is written to the audit log with
its user, instance and duration. Images without a shell (distroless, scratch)
cannot be entered.
