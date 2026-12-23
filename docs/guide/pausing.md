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
