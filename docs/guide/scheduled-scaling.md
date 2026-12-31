# Scheduled scaling

A service can change its instance count at set times: staging workers at
0 at night and on weekends, more web instances during business hours.
Each service's `schedule` lists entries with a cron expression (five
fields: minute, hour, day of month, month, day of week) and what to set:

```yaml
services:
  - name: worker
    count: 2
    schedule:
      - { cron: "0 20 * * 1-5", count: 0 }   # weekdays at 20:00: none
      - { cron: "0 7 * * 1-5", count: 2 }    # weekdays at 7:00: two
    schedule_time_zone: Europe/Bratislava    # default UTC
```

The entry whose time passed **last** is in force: on Saturday at noon it
is Friday's 20:00 entry, so the worker stays at 0 over the weekend. The
service's `count` applies only while no entry's time has passed in the
last year (a schedule with only yearly dates, say). In the UI: the app's
form → a service → Schedule; the app page shows the entry in force and the
next one.

## How it applies

A control-plane replica holding a lease checks every 30 seconds which
entry is in force for each scheduled service. When that changed, it
records the entry in the app (`scheduled` in `GET /api/apps/{id}`, with
`since`) and deploys. Because the entry is stored, a missed check (no
replica up at 20:00, an upgrade) is caught up on the next one, and every
other deploy (a new image, an env change, a rollout) renders the
scheduled count, not the service's `count`. Saving the app applies the
entry in force right away. `GET /api/apps/{id}` also has
`schedule_next`: the next entry per service and when it starts.

## With autoscale

A service with [autoscale](/guide/app-autoscaling) keeps its autoscaler;
an entry sets the bounds instead of a count (`min` and `max`), or
`count: 0` for no instance (the autoscaler is turned off until another
entry is in force):

```yaml
    autoscale: { min: 2, max: 10, cpu_percent: 70 }
    schedule:
      - { cron: "0 8 * * 1-5", min: 4, max: 10 }
      - { cron: "0 19 * * *", min: 1, max: 3 }
      - { cron: "0 1 * * 6", count: 0 }
```

The live count moves into the new bounds at once; the autoscaler goes on
from there.

## With sleeping

A service with [sleep_after](/guide/sleeping) can also have a schedule.
Sleeping wins: a sleeping service stays at 0 whatever the schedule sets,
an entry in force does not wake it, and when a request wakes it, it
starts with the scheduled count. A service the schedule set to 0 is not
"asleep": its domains get the edge's usual answer for a service with no
instance, not the waking page.

## Limits

Up to 20 entries per service; each cron expression once. Not for
services with volumes that run one instance (all but those that
[allow several](/guide/shared-storage#several-instances)). Project
[quotas](/guide/concepts#quotas-and-usage) count the largest count or `max` any
entry sets.
