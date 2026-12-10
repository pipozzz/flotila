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
with the next run, recent runs, their output and **Run now**.

- `schedule`: five fields (minute hour day month weekday), in `time_zone`
  (an IANA name; default UTC).
- `command` replaces the image's CMD (the entrypoint stays). A shell line:
  `["sh", "-c", "bin/export && bin/upload"]`. Commands (of cron jobs and
  services) are passed as written: `${VAR}` is expanded by the shell inside
  the container, not by Nomad.
- `cpu` / `memory_mb`: default 200 MHz and 256 MB.
- `suspended: true` keeps the entry but starts no runs, not even *Run now*.
- One run at a time: if a run is still going when the next one is due, the
  next one is skipped. A failed run is **not retried**; the next one starts
  on schedule. Failed runs send `cron_failed` to the
  [notification channels](/guide/notifications) that subscribe to it.
- A new image (deploy, build, rollback, rollout) applies from the next run.
- Copying an environment (and pull request previews) copies the cron entries
  **suspended**, so a copy never sends mails or charges cards on its own.
- `PATCH` merges cron entries by name like services:
  `{"cron": {"invoices": {"suspended": true}}}`, `{"cron": {"cleanup": null}}`.
- Nomad keeps finished runs for a few hours (its job garbage collection), so
  the run list is recent history; ship logs elsewhere for long-term records.

```
GET  /api/apps/{id}/cron                  entries with next run and recent runs
POST /api/apps/{id}/cron/{name}/run       start a run now (deployer)
GET  /api/apps/{id}/logs?run=<run id>&alloc=<alloc>   output of a run
```
