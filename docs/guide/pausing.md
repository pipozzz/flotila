# Pausing apps

Pause an app to stop all of its instances without deleting anything: a
staging environment over a holiday, a client site whose invoice is
overdue, an app you are investigating. Resume starts it again with the
instance counts it had.

```
POST /api/apps/shop--staging--web/pause   {"suspend_cron": true}
POST /api/apps/shop--staging--web/resume
```

Or *Pause…* in the **⋯** menu of the app's page (**Resume** is the
header's button while it is paused), `flotila apps pause|resume`,
or the MCP tools `pause_app` and `resume_app`. Pausing and resuming need
the deployer role in the app's project.
Several apps pause or resume at once with [bulk actions](/guide/bulk-actions).

- **What a pause does.** Every service is scaled to 0. The job stays (as
  a job with no instance), and so do its volumes, database links, backups,
  env and domains. The app's record says since when and by whom
  (`paused`), and how many instances each service ran (`paused_counts`;
  for an autoscaled service, the autoscaler's count at that moment).
- **The edge shows a maintenance page.** The domains of a paused app's web
  services stay at the edge (the same `SLEEPING` list as
  [sleeping services](/guide/sleeping)), and every request gets a "Down for
  maintenance" page (503, `Retry-After: 300`) with the service's
  [maintenance message](/guide/edge#maintenance-and-error-pages) when it has one. TCP services have no
  page: their port refuses connections.
- **Cron jobs.** They keep running unless the pause has `suspend_cron`:
  then every cron entry that was not suspended is suspended, and the
  resume starts exactly those again (entries you suspended yourself stay
  suspended).
- **Nothing else scales it.** While an app is paused, its
  [autoscaling](/guide/app-autoscaling) policy is off, it does not
  [sleep or wake](/guide/sleeping), and [scheduled scaling](/guide/scheduled-scaling)
  waits. Deploys still work (a new image, changed settings, a rollout):
  they are recorded and rendered with no instance, and the resume starts
  the new version.
- **Resuming.** The services get their counts back (an autoscaled one
  starts at its recorded count, moved into its min-max), a schedule entry
  in force is applied, and the domains keep a "Starting" page that reloads
  itself until the instances pass their health checks. A resume is checked
  against the project's [quota](/guide/concepts#quotas-and-usage) like a save
  and is refused (422) when the quota no longer has room.
- **Alerts, quotas and costs.** `service_down` and `crash_loop` do not
  watch a paused app, and neither do the edge's `error_rate` and
  `latency_high`. A paused app counts in the project's
  [quota](/guide/concepts#quotas-and-usage) and [cost estimates](/guide/costs)
  with its volumes only (no CPU, no memory).
- **Events.** Every pause and resume is an `app_paused` / `app_resumed`
  [event](/guide/events), which notification channels can also pick.

The app list and the project overview show paused apps with a **Paused**
badge; `GET /api/apps` has `paused` (since when) on each paused app, and
[live usage](/guide/cli#live-usage-top) shows its services as `paused`.

The edge uses the sites it has for sleeping domains: after an upgrade,
update the edge on the [Components](/guide/components) page.

## Environment schedules

A whole environment can pause and resume on a schedule: staging off at
night and over the weekend, a demo environment only during office hours.
A schedule has `pause` and `resume` cron entries (five fields) in a time
zone:

```
PUT /api/projects/shop/environments/staging/schedule
{"pause": ["0 20 * * 1-5"], "resume": ["0 7 * * 1-5"], "time_zone": "Europe/Bratislava",
 "exclude": ["docs"], "suspend_cron": true}
```

Or **Environment schedules** in the project's settings, or
`flotila env schedule` ([CLI](/guide/cli#variables)). Setting
a schedule needs the project's admin.

- **The entry in force.** The entry whose time passed last is in force. A
  loop on one control-plane replica looks every 30 seconds and applies a new
  entry once to every app of the environment, through the same pause and
  resume as the app's own buttons (`suspend_cron` like a pause's). A
  schedule saved while its pause entry is in force pauses the environment
  within half a minute.
- **Apps added later** get the entry in force on the next pass: an app
  created in a paused environment is paused too. Apps named in `exclude`
  are left alone.
- **Pauses by hand stay.** A scheduled pause is recorded as one
  (`"origin": "schedule"` in the app's `paused`); a scheduled resume ends
  only those, never a pause someone made by hand.
- **Overrides until the next entry.** Resuming one app by hand keeps it
  running until the schedule's next entry. To pause or resume the whole
  environment now, a deployer uses **Pause now** / **Resume now**
  (`POST .../schedule/override {"action": "resume"}`, `flotila env schedule
  shop staging -now resume`); the next entry takes over again.
- **Freezes and protected environments.** A schedule is not held by a
  [deploy freeze](/guide/freezes): pausing is not a deploy. A
  [protected environment](/guide/approvals) cannot have a schedule (422),
  and one that becomes protected later puts its schedule on hold.
- **Quotas.** A scheduled resume is checked against the project's quota
  like any resume; a refusal is shown on the schedule and retried.
- **Events.** Each entry applied, and each override, is an `env_paused` /
  `env_resumed` [event](/guide/events) (`name`: project/environment),
  besides the apps' own `app_paused` / `app_resumed`.

The project page shows each environment's state and its next change.
Removing a schedule leaves the apps it paused paused; resume them (or the
environment, with an override) first. Deleting the environment removes
its schedule.

## Archiving a project

Between running and deleted there is a third state for a whole project: a
client who paused the contract, a product that is done but whose data must
stay. Archiving parks everything in the project at once and makes it
read-only; unarchiving brings it back as it was.

```
POST /api/projects/shop/archive     {"reason": "contract paused", "keep_backups": false}
POST /api/projects/shop/unarchive
GET  /api/projects/shop/archive     # the archive in force, or what an archive would stop
```

Or **Archive project** in the project settings' *Danger zone* (the dialog
lists what will stop before you confirm), `flotila projects archive|unarchive|status`,
or the Terraform attribute `archived` of `flotila_project`. Both need the
admin role in the project and, in a browser session,
[a recent confirmation](/guide/sign-in#step-up-re-authentication).

- **Apps.** Every running app is [paused](#pausing-apps) with its cron
  entries suspended; the pause is recorded with origin `archive`. An app
  that was paused already keeps its pause, and its running cron entries
  are suspended too.
- **Databases.** A database with scheduled backups gets a final backup
  first; when that run ends, the database's job and its backup, WAL and
  drill jobs are taken off the cluster. A database without backups stops
  at once. The record, the password, the volumes and every backup stay. A
  final backup that fails is shown on the archive and the database stops
  anyway (the earlier backups are still there). With `keep_backups`, the
  databases with scheduled backups keep running so the schedule goes on
  (a stopped database cannot be backed up); the others stop.
- **Read-only.** While archived, every change to the project, its apps and
  its databases answers `423` with `"code": "archived"`, for admins too,
  except the unarchive and deletes by the project's admins. Reads, logs and
  backups' listings keep working.
- **What waits.** No new [preview environments](/guide/previews)
  (pull requests or branches), the [release pipeline](/guide/promote#release-pipelines),
  [GitOps](/guide/gitops) applies (plans go on), image watches, rollout
  batches and pushed builds wait, [environment schedules](#environment-schedules)
  skip the project, and a [scheduled deploy](/guide/scheduled-deploys) that
  comes due fails (it does not fire later, when the project is unarchived).
  Terminals, file copies, proxies and temporary database credentials are
  for the project's admins only while it is archived.
- **Left out.** Idle app reports, digests, budget alerts, stale secret
  reminders and uptime checks of the project; the backups health check and
  the database maintenance, health, rotation, refresh and minor update loops
  leave its stopped databases alone. The [cost estimates](/guide/costs)
  count only what still runs: volumes, and databases kept running.
- **When it refuses.** An archive is refused (`409`, listed under
  `blocked` in the preview) while a database of the project is in the
  middle of something an archive would cut off: a restore, an upgrade, a
  minor version update, a refresh, an import or a password rotation. Wait
  for it to finish. An unarchive is refused while the archive is still
  being carried out (`"phase": "archiving"`, usually seconds). Each
  control-plane replica reads the archive state at most 5 seconds old, so
  a write that starts within 5 seconds of the archive on another replica
  can still go through.
- **Unarchiving.** The stopped databases start first (their jobs and backup
  jobs as saved), then every app the archive paused resumes with the
  instance counts it had (an app's deploy waits for its databases), and the
  cron entries the archive suspended start again. A database the archive
  stopped but did not record (an archive cut off midway) is started too
  when its job is missing. Apps paused by hand or by
  a schedule stay paused. Problems (a quota that no longer has room, say)
  are listed in the answer's `errors`; the rest is unarchived.
- **Lists and events.** `GET /api/projects` has `archived` on an archived
  project (`?archived=true` lists only those, `false` the others); the
  Overview lists them apart under *Archived projects*, and their pages show
  an *Archived* banner. Archiving and unarchiving are the
  `project_archived` / `project_unarchived` [events](/guide/events)
  (the apps' own `app_paused` / `app_resumed` are not sent for them).

```sh
flotila projects -archived                 # archived projects only
flotila projects archive shop -reason "contract paused"   # shows what stops, asks
flotila projects status shop               # each database: final backup running, stopped
flotila projects unarchive shop
```
