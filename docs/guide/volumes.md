# Volume usage

Service volumes and database data live in Nomad **dynamic host volumes**:
directories on one node's disk, created with the `mkdir` plugin. They have
no fixed size, so they grow until the node's disk is full. flotila
measures them every hour and shows how big each one is and how fast it
grows, alerts on size or growth, prices them at their real size and warns
when a node's disk will not hold its volumes' growth.

## Disk usage

Every hour one control plane replica (under a lease) runs a short batch
job `flotila-volume-usage-<time>` in the `flotila-system` namespace: one
task group per node that has volumes, with each volume's host path
bind-mounted read-only, running `du -sk` per volume and `df` on the disk
that holds them. The control plane reads the job's output, removes the
job and keeps:

- per volume: the last size, the node, when it was measured, and one point
  a day for the last 30 days (`flotila/volumes/usage/<app or database>`);
- per node: the disk's size and free space, the volumes on it, their total
  size and growth per day (`flotila/volumes/state`).

**Growth per day** is taken over the last days of the history (up to a
week): (size now − size then) / days. It appears once a volume has points
on two different days.

The measuring job needs what [volume backups](/guide/concepts#volume-backups)
need: the Docker driver's `volumes.enabled` on the client nodes
(`deploy/bootstrap.sh` sets it). It uses the restic image (alpine, with `du`
and `df`), so nothing is run inside the apps' own containers, and stopped
or sleeping services' volumes are measured too.

## Where it shows

- **App page**: a *Volume sizes* card under the services: each volume
  with its node, size, growth per day and a 30-day sparkline.
- **Database page**: the same for the data volume (and each replica's).
- **Project → Quota and usage**: the measured size next to the volume
  count, per environment, against the project's `volume_gb`
  [quota](/guide/concepts#volume-size) when it has one, and the project's
  largest volumes.
- **Cluster → Volumes** (admin): each node's disk (used, free), the
  volumes on it with their growth and **days until full** at that growth,
  the largest volumes, and **Measure now** (measures within a minute
  instead of waiting for the hour).
- **Cost estimates**: a measured volume is priced at its size
  (`volume_gb_month` × GB); one not measured yet at `volume_size_gb`
  ([costs](/guide/costs#prices)).

Volumes left behind by a deleted app or database (deleted without
`purge_data`) are measured as well and count on their node; their records
go when the volume is deleted.

## The volume_high alert

`volume_high` is an [alert](/guide/notifications#alerts) with a threshold
in GB. The built-in rule fires when a volume holds **50 GB or more**. A rule
with `"growth": true` looks at the growth instead: the threshold is GB a
day.

```sh
# shop's volumes: alert at 200 GB, and when one grows by 5 GB a day or more
curl -X PUT $FLOTILA/api/alerts/rules/shop-volumes -H "Authorization: Bearer $TOKEN" \
  -d '{"kind":"volume_high","threshold":200,"project":"shop"}'
curl -X PUT $FLOTILA/api/alerts/rules/shop-volume-growth -H "Authorization: Bearer $TOKEN" \
  -d '{"kind":"volume_high","threshold":5,"growth":true,"project":"shop"}'
```

A project's total is limited by its quota's `volume_gb` (new volumes are
refused at the limit, and the `quota_exceeded` alert fires): see
[Volume size](/guide/concepts#volume-size). It uses the last measurement,
and a volume not measured yet counts 0.

Rules are scoped like other app and database alerts (project, environment,
app or database name). The values change once an hour, so `for_seconds`
is usually 0.

## Restore drills of volume backups

A backup that does not restore is not a backup. With
[volume backups](/guide/concepts#volume-backups), add a drill schedule
(cron, UTC):

```json
"backup": {"kind": "volumes", "schedule": "0 3 * * *", "keep_daily": 14,
           "drill": {"schedule": "0 5 * * 0"}}
```

On that schedule a job in `flotila-system` (`flotila-voldrill-<app>`) runs
one task per service with volumes. Each fetches the service's latest
snapshot, restores it into the job's own scratch directory (no host volume:
the app and its volumes are not touched) and compares the restored files
with the snapshot's statistics (`restic stats --mode restore-size`). The
drill passes when the restore succeeds and the number of files and the
total size are both within 50% of the snapshot's. The task reads only the
backup repository's credentials, none of the app's.

Each run is recorded (the last 20) and sends `drill_succeeded` or
`drill_failed` to the [notification channels](/guide/notifications), like
a database's [restore drills](/guide/database-backups#restore-drills).
The app's **Backups** tab shows the runs, with the snapshot and the counts
per service, and has **Run drill now** (`POST /api/apps/{id}/drills`). The
**Restore drills** [health check](/guide/cluster#health-checks) fails
while an app's or a database's last drill failed.

The scratch directory holds the whole snapshot while the drill runs, so
the node needs that much free disk. A check command of your own against
the restored files is not supported yet.

## Health check

The **Volume disk space** [health check](/guide/cluster#health-checks)
compares each node's free disk with its volumes' growth:

| Warns | Fails |
| --- | --- |
| a disk holding volumes over 85% full, full within 14 days at the volumes' growth, the measuring job failed on a node, or the last measurement older than 3 hours | over 95% full, or full within 3 days |

## API

```sh
curl $FLOTILA/api/apps/shop--production--files/volumes -H "Authorization: Bearer $TOKEN"
```

```json
{
  "volumes": [
    {"name": "shop--production--files.data-data", "owner": "shop--production--files", "kind": "app",
     "service": "web", "volume": "data", "node": "node-2", "bytes": 5368709120, "growth_per_day": 104857600,
     "measured": "2026-12-20T10:00:12Z", "history": [{"day": "2026-12-19", "bytes": 5263851520}, {"day": "2026-12-20", "bytes": 5368709120}]}
  ],
  "last_run": "2026-12-20T10:00:40Z",
  "every_seconds": 3600
}
```

`bytes` and `growth_per_day` are `null` until known. See the
[API reference](/reference/api) for every endpoint.
