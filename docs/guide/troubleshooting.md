# Troubleshooting

When something goes wrong, start with the place that looks at everything
at once: **Diagnose** for one app, the [platform health
checks](/guide/cluster#health-checks) (`flotila doctor`) for the cluster.

## Diagnose an app

An app that misbehaves can have its cause in many places: its instances,
the last deploy, a health check, memory, the edge, a database, an env
reference, a full disk, a freeze. **Diagnose** runs one checklist over all
of them and says, in plain words, what is wrong and what to do.

Open it from the app page: the **Diagnose** tab (`#/apps/<id>/diagnose`),
*Diagnose* in the header's **⋯** menu, the *Diagnose* link of the banner a
degraded or failing app shows, or *Diagnose* in the command palette while
the app is open. From a terminal:

```sh
flotila doctor -a shop/production/web      # the checklist; exit code 1 on any failure
flotila doctor -a shop/production/web -q   # only what is not ok
flotila doctor -a shop/production/web -json
```

Without `-a` (and with a [linked directory](/guide/cli#link-a-directory))
`flotila doctor` still checks the platform; `-a .` diagnoses the linked
app. AI agents call the [MCP tool](/guide/mcp) `diagnose_app`.

Each check answers **ok**, **warn**, **fail** or **unknown** (its source
could not be read in time), with a one-line finding, why it matters, what
to do and a link to the page where you do it. The page shows each status
as an icon *and* a word, failures first; **Copy as Markdown** puts the
whole checklist on the clipboard for a support ticket or an issue.

Where one change is likely to help, the check has a button that makes it:

- *Raise the memory* or *the CPU* by half, when a service ran out of it or is
  close to its limit;
- *Set the port*, when a health check fails and the image exposes exactly one
  other port than the service has;
- *Undo the last change*, when the last deploy failed.

It is an ordinary change of the app (you need the deployer role; approvals,
freezes, quotas and policies apply), and the message after it offers
**Undo**.

| Check | What it looks at |
|---|---|
| State | paused, asleep ([`sleep_after`](/guide/sleeping)), in maintenance, a volume restore or fill in progress |
| Instances | running against desired instances per service; restarts and failed instances in the last 15 minutes (three or more: a crash loop) |
| Last deploy | the [deploy progress](/guide/ui#deploy-progress): failed, running or waiting, with [why it failed](/guide/concepts#why-a-deploy-failed) and the last log lines |
| Health checks | running instances of the current version failing their [health check](/guide/concepts), restarts by a failing check |
| Memory | OOM kills in the last hour, the busiest instance against its memory (or `memory_max_mb`) |
| CPU | throttling and use above the CPU reservation |
| Domains at the edge | per domain: DNS points at the edge's public addresses, the certificate is valid, the route has running instances |
| Errors and latency | 5xx share and p95 latency at the edge over 5 minutes against the `error_rate` and `latency_high` [alert rules](/guide/notifications) in the app's scope, and the services' [SLOs](/guide/slo) |
| Linked databases | each exists and has a healthy instance; connections against `db_connections`; its firing alerts |
| Env references and secrets | the app's env, service env and config files resolve (env groups, <code v-pre>${{…}}</code> references, [external secrets](/guide/env)), build secrets exist |
| Volumes | each volume's size and how full its node's disk is ([volume usage](/guide/volumes)) |
| Alerts | alerts firing or pending for the app |
| Image vulnerabilities | the [scanning](/guide/scanning) policy blocks the image, or the last scan found critical or high vulnerabilities |
| Freezes and approvals | a [freeze](/guide/freezes) in force, changes waiting for [approval](/guide/approvals) |
| Error logs | error lines of the app in [central logs](/guide/logs) in the last 15 minutes, with the newest five |

Checks that do not apply are left out (no domains: no edge or traffic
check; no volumes, databases or image). The checks run in parallel, each
with its own time limit, so a slow source (Prometheus, the edge, central
logs) makes only its own check **unknown**. Log lines (the error log check
and the deploy's last lines) need the `logs` [token scope](/guide/sign-in);
a token with only `read` gets the rest.

Nothing is stored: each run reads the current state
(`GET /api/apps/{id}/diagnose`, [API](/reference/api)).

In the demo (`?mock`), analytics/production/plausible is the degraded app:
a deploy that crashed on a missing secret, a crash loop, memory near its
limit, a firing alert, a domain whose DNS points elsewhere and a CPU check
that timed out.
