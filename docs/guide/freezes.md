# Deploy freezes

A freeze window stops deploys to some environments for a while: every
weekend, during a launch, over the holidays. While a window lasts:

- a **deployer's** change there is refused with `423 Locked` and the
  window's reason and end; in a [protected environment](/guide/approvals)
  it waits for an approval instead, and only an admin of the project
  approves during the freeze;
- [rollouts](/guide/rollouts) started by people and
  [image watches](/guide/rollouts#image-watches) wait before their next
  batch ("waiting: … is frozen until …") and go on when it ends;
- a [scheduled deploy](/guide/scheduled-deploys) that comes due waits
  and is tried again every minute until the window ends;
- a **git push** still builds; the build is deployed when the window
  ends (or waits for an approval in a protected environment);
- **admins of the project** override it explicitly, per request, and
  the audit log records each override.

What is not a deploy goes on: scaling (by hand, by
[schedule](/guide/scheduled-scaling) or the
[autoscaler](/guide/app-autoscaling)), [sleeping](/guide/sleeping)
apps, backups, cron jobs, restarts, failover. Redeploys the platform
starts after a change that passed the freeze (an env group an admin
changed with the override) go on too.

## Windows

Project settings → **Deploy freezes** → Add window. A window is either

- **recurring**: a five-field cron expression for when it starts, how
  long it lasts (up to 744h) and a time zone (IANA name, default UTC);
- **once**: a start and an end.

It applies to the environments you check, or to all of them. Only an
admin of the project adds or removes windows.

```yaml
# flotila.yaml
project: shop
freezes:
  - environments: [production]
    cron: "0 16 * * 5"         # Fridays 16:00 …
    duration: 64h              # … until Monday 08:00
    time_zone: Europe/Bratislava
    reason: weekend
  - from: 2026-12-23T00:00:00Z # every environment
    until: 2027-01-02T00:00:00Z
    reason: holidays
environments:
  production: …
```

```sh
curl -X PUT $FLOTILA/api/projects/shop -H "Authorization: Bearer $TOKEN" \
  -d '{"environments":["production","staging"],
       "freezes":[{"environments":["production"],"cron":"0 16 * * 5","duration":"64h",
                   "time_zone":"Europe/Bratislava","reason":"weekend"}]}'
```

Omitted `freezes` keeps what the project has; `[]` removes them. Terraform:
the `freezes` attribute of `flotila_project`. `GET /api/projects` shows
the window in force per environment (`frozen`) and the next one
(`next_freeze`); the project page, and the pages of its apps and
databases, show them too.

## Overriding

When a fix cannot wait, an admin of the project deploys anyway:

- **UI**: the freeze banner on the app's (or database's) page (one line;
  click it for the details) has an **Override** switch; while it is on,
  your changes in this tab carry the override.
- **CLI**: `FLOTILA_OVERRIDE_FREEZE=true flotila deploy …` (any write
  command, `flotila apply` too; a plan says which of its environments are
  frozen).
- **API**: add `?override_freeze=true` to the request.

The override is ignored for anyone who is not an admin of the project.
Each overridden request is in the [event log](/guide/events) as an
`audit` event with "freeze override: …" in its detail. A rollout an
admin starts with the override does not wait for the window.
