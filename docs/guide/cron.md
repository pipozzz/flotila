# Cron jobs

An app can run commands on a schedule: cleanups, reports, syncs. A cron job
runs the app's image with the app's environment variables and database links,
so it sees exactly what the app sees.

```
PUT /api/apps/shop--production--web
{"image": "ghcr.io/acme/shop:2.4", "services": [...],
 "cron": [
   {"name": "cleanup",  "schedule": "*/15 * * * *", "command": ["bin/rails", "sessions:cleanup"]},
   {"name": "invoices", "schedule": "0 6 * * 1", "time_zone": "Europe/Bratislava",
    "command": ["bin/rails", "invoices:send"], "cpu": 500, "memory_mb": 512}
 ]}
```

In the UI: *Cron jobs* in the app's settings, and the *Cron* tab of the app
with the next run, recent runs, their output, **History** (30 days) and
**Run now**.

- `schedule`: five fields (minute hour day month weekday), in `time_zone`
  (an IANA name; default UTC). Empty only with `after`: the entry then runs
  only after other entries ([chains](#chains-run-an-entry-after-another)).
- `entrypoint` (optional) replaces the image's ENTRYPOINT for this entry;
  without it the entry takes the first service's
  [entrypoint](/guide/concepts#entrypoint-and-command), or the image's.
- `command` replaces the image's CMD (the entrypoint stays). A shell line:
  `["sh", "-c", "bin/export && bin/upload"]`. Commands (of cron jobs and
  services) are passed as written: `${VAR}` is expanded by the shell inside
  the container, not by Nomad.
- `cpu` / `memory_mb`: default 200 MHz and 256 MB.
- `suspended: true` keeps the entry but starts no runs, not even *Run now*.
- `max_duration` (a duration from `10s` to `168h`, e.g. `"30m"`) and
  `grace` (`1m` to `168h`) turn on the `cron_slow` and `cron_missed`
  [alerts](#alerts) for the entry.
- One run at a time: if a run is still going when the next one is due, the
  next one is skipped. A failed run is **not retried**; the next one starts
  on schedule. Failed runs send `cron_failed` to the
  [notification channels](/guide/notifications) that subscribe to it.
- A new image (deploy, build, rollback, rollout) applies from the next run.
- Copying an environment (and pull request previews) copies the cron entries
  **suspended**, so a copy never sends mails or charges cards on its own.
- `PATCH` merges cron entries by name like services:
  `{"cron": {"invoices": {"suspended": true}}}`, `{"cron": {"cleanup": null}}`.

```
GET  /api/apps/{id}/cron                  entries with next run and recent runs
GET  /api/apps/{id}/cron/{name}/runs      the entry's history: 30 days of runs
POST /api/apps/{id}/cron/{name}/run       start a run now (deployer)
GET  /api/apps/{id}/logs?run=<run id>&alloc=<alloc>   output of a run
```

## Chains: run an entry after another

A nightly import, then an aggregation, then a report: instead of guessing
offsets between three schedules, give the later entries `after`.

```json
"cron": [
  {"name": "import",    "schedule": "0 2 * * *", "command": ["bin/import"]},
  {"name": "aggregate", "command": ["bin/aggregate"], "after": [{"entry": "import"}]},
  {"name": "report",    "command": ["bin/report"],
   "after": [{"entry": "aggregate", "on": "success"}, {"entry": "import", "on": "failure"}]}
]
```

- `after` lists entries **of the same app**; `on` is `success` (default),
  `failure` (failed or lost) or `always`. Each run of an upstream entry that
  ended that way starts the entry **once**. With several upstream entries
  each one starts it on its own (any of them, not all).
- An entry with `after` and no `schedule` runs only after its upstream
  entries (and on **Run now**); with a schedule it also runs on schedule.
  `grace` needs a schedule.
- Refused when saving: an entry after itself, an unknown entry, a cycle,
  more than 10 entries joined in one chain, or a path of more than 5
  entries.
- The [run history](#run-history) loop starts them: once it has recorded
  an upstream run as finished (within about 30 seconds), it marks that run
  in the downstream entry's history and then starts the entry. The mark is
  written check-and-set before the start, so an upstream run starts the
  entry at most once whichever replica looks. An upstream run that ended
  before the `after` was saved, or more than 6 hours ago (the control plane
  was down), starts nothing.
- At most once: an upstream run whose start failed (Nomad unreachable)
  is not retried; its mark says `start failed: …`.
- Adding a schedule to an entry that runs only after others, or removing
  one, replaces its Nomad job (runs in progress stop).
- A paused or [archived](/guide/pausing#archiving-a-project) app, a
  [lockdown](/guide/hardening#lockdown), a suspended downstream entry or an
  app without an image start nothing (a paused app's scheduled entries run
  unless the pause suspended cron; its chains never do): the mark keeps the reason and a
  `cron_chain_skipped` event says it. Copies and previews suspend their cron
  entries, so their chains do not run either.
- A run started by a chain carries `after: {"entry", "run"}` (the upstream
  run) in the runs endpoints; the *Cron* tab indents entries under the ones
  they run after and links each such run to its upstream run.
  `flotila cron -a APP` prints the chain in the schedule column.
- Under the hood an entry without a schedule is a parameterized Nomad job
  that the control plane dispatches with the upstream run in its meta; an
  entry with one is force-run like **Run now**.

## Run history

Nomad keeps finished runs for a few hours (its job garbage collection).
flotila records every run before that: a loop on one control-plane replica
(under a lease, every 30 s) copies each run it sees into
`flotila/cron-runs/<app>/<entry>`: start, end, status (`running`,
`succeeded`, `failed`, `lost`), exit code, the error, and the last lines of
its output (up to 10 lines of stdout and of stderr). A run is written when it
starts and once more when it ends.

Nomad stops reading a container's output the moment it exits, so a command
that prints and ends at once can lose its last lines. flotila keeps commands
that run through a shell (a shell line, `["sh", "-c", "…"]`) alive for one
more second, and nothing is lost; for a program started directly, wrap it
the same way when its last words matter.

```
GET /api/apps/shop--production--web/cron/cleanup/runs?limit=50&status=failed
{"name": "cleanup", "since": "2026-12-01T09:00:00Z", "max_duration": "1m", "grace": "5m",
 "stats": {"runs": 150, "succeeded": 141, "failed": 9, "avg_seconds": 41.2, "max_seconds": 94, "slow": 3},
 "runs": [{"id": "shop--production--web--cron-cleanup/periodic-1766400000",
           "started": "…", "finished": "…", "status": "failed", "exit_code": 1,
           "alloc": "7c1e9a42-…", "error": "exit code 1",
           "log": "I, Starting cleanup\nE, ActiveRecord::ConnectionTimeoutError: …"}]}
```

- Runs stay **30 days**, at most 150 per entry; the output's last lines are
  kept on the newest 20 runs, at most 1 KiB each (a Nomad variable holds
  64 KiB). `limit` is 1-150 (default 50); `status` filters, `stats` counts
  every kept run.
- `since` is when the history started (when the loop first saw the entry).
- Logs of runs Nomad still has are read in full through the logs endpoint;
  older runs show the recorded lines.
- Removing an entry (or the app) removes its history. A run recorded as
  running that Nomad collected before its end was seen becomes `lost`.
- The endpoint needs a viewer of the project and, for scoped API tokens, the
  `logs` scope (it carries output).
- `flotila cron -a APP runs NAME [-n 20] [-status failed] [-log] [-json]`
  prints it; see [CLI](/guide/cli#cron-jobs).

## Alerts

Two [alert kinds](/guide/notifications#alerts) read the history:

| Kind | Fires when | Set with |
|---|---|---|
| `cron_slow` | the entry's newest run takes, or took, longer than `max_duration` (a running one fires while it runs) | `max_duration` |
| `cron_missed` | no run started within `grace` after the first scheduled time following the newest run (or following when the entry was saved, resumed or got a new image, or when the history started) | `grace` |

```json
{"name": "invoices", "schedule": "0 6 * * 1", "command": ["bin/rails", "invoices:send"],
 "max_duration": "15m", "grace": "30m"}
```

- Both resolve with the next good run. Without `max_duration` or `grace` the
  entry raises neither.
- `cron_missed` skips suspended entries, paused apps and apps without an
  image yet. A run that overlaps the previous one is skipped by Nomad (one at
  a time), so a slow run can also cause a missed one.
- Built-in rules `cron_slow` and `cron_missed` send at once; like other
  kinds they can be scoped, silenced or overridden on the Alerts page.
- Failed runs still send `cron_failed` (an event, not an alert).
