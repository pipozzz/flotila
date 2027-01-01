# Shared storage

::: warning Preview
Shared storage is new ([#995](https://github.com/pipozzz/flotila/issues/995)).
Keep [backups](/guide/concepts#volume-backups) of the volumes you put on it.
:::

A volume on shared storage is not tied to a node: when its node is lost, the
app starts on another one with its data. The files are in an S3 bucket, encrypted, and
their metadata is in a Postgres pair that runs beside the cluster, not in
Nomad. Databases do not use it; they have
[replicas](/guide/databases).

## What it needs

- **Two machines outside the cluster** for the metadata database, in the
  private network of the nodes. flotila creates them at Hetzner or
  DigitalOcean, or you bring your own with Debian 12 or 13 or Ubuntu 22.04 or
  later. They are not Nomad nodes: storage must not need the cluster that
  needs the storage. Two CPUs, 4 GB of memory and a fast disk are a good
  start. With one machine everything works, but losing it stops every shared
  volume.
- **An S3 bucket** for the files, over https (http only to a private IP
  address).
- **A second S3 bucket** for backups of the metadata and a copy of the files,
  over https, best at another provider. Without the metadata the files in the first bucket
  cannot be read. The cluster's
  [backup repository](/guide/database-backups#the-backup-repository) can be
  that bucket, with nothing to enter.

A cluster made by an older release needs this release's `bootstrap.sh` run
again on every node first ([Upgrading](/guide/upgrading)).

## Set it up

1. Open **Shared storage** in the sidebar (or on the Components page) and
   choose **Set up**. Enter the bucket for the files and choose where the
   [backup](#backups) goes: the cluster's backup repository or another bucket.
   flotila writes a test object to each before it saves anything.
2. **Add server**. Choose where the machine comes from:
   - **Create it for me**: flotila creates it in a
     [cloud account](/guide/autoscaling#cloud-accounts) and it installs itself. The first time it creates both servers.
     See [below](#servers-flotila-creates).
   - **My own machine**: enter its private address, copy the command and run it
     there as root. Then add the second one.

   The page shows when the server runs, in about three minutes.
3. The nodes need nothing: each installs JuiceFS and the daemon that mounts
   volumes by itself.

The command installs Postgres 17, Patroni, pgBackRest and Consul (as a client
of the cluster's), and a firewall that lets in SSH and the private network.
It works for a day and for that server only; **Command** makes a new one, and
running it again repairs an installation. The first server becomes the
primary, the next one follows it synchronously.

The keys are never shown again. The bucket for the files cannot change while
there are volumes.

### Change the bucket's keys

Make new keys at the provider, enter them in **Settings** and save: flotila tries
them on the bucket first. The volumes take them within a minute, without a
restart of the apps. Then delete the old keys at the provider.

### Servers flotila creates

It takes the account the cluster runs in. flotila finds the private network
that the cluster's servers are in, suggests the location most of them are in,
and offers sizes from 2 CPUs and 4 GB of memory, the cheapest first. All SSH
keys of the account get access to the server; without any, the provider mails you
a root password. At Hetzner the servers are in the placement group
`flotila-storage`, which keeps them on different physical machines.

The machine is named `flotila-storage-…` and runs the install command at its
first boot. If it has not started after 15 minutes, the page says what
to look at: `/var/log/flotila-storage.log` on the machine. When the machine
gets no private address, flotila deletes it again and says so.

**Remove** deletes the machine only when its database never started. Later the
machine keeps the data and costs money until you delete it at the provider.

Over the API:

```sh
flotila api PUT /api/shared-storage -d @shared.json
flotila api POST /api/shared-storage/servers -d '{"address":"10.0.0.31"}'
flotila api /api/shared-storage/clouds/hetzner        # locations and sizes
flotila api POST /api/shared-storage/servers -d '{"cloud":"hetzner","location":"nbg1","type":"cpx22"}'
flotila api /api/shared-storage
```

```json
{
  "managed": true,
  "endpoint": "https://s3.example.com", "bucket": "volumes",
  "access_key": "…", "secret_key": "…",
  "backup": {
    "endpoint": "https://s3.another.example", "bucket": "metadata-backups",
    "access_key": "…", "secret_key": "…"
  }
}
```

## Volumes of apps

Once shared storage is set up, a new service with
[volumes](/guide/concepts#volumes) gets them there. The app form's **Storage**
chooses, as does `storage` in flotila.yaml and Terraform:

```yaml
services:
  - name: web
    volumes: [{name: uploads, path: /app/uploads, storage: shared}]   # or node
```

- All of a service's volumes are of one kind. The service runs one instance
  unless you [allow several](#several-instances).
- Another service cannot mount it with
  [`from`](/guide/concepts#shared-volumes); that needs a volume on a node.
- `size_gb` limits how much a volume may hold (default: no limit); the app then
  gets "no space left on device". It can be changed any time and applies within
  a minute, a new volume's too. Volumes on a node have no limit.
- Files are cached on the node (up to 10 GB per volume). Reading them again
  is fast, but every small write that must be safe (`fsync`) goes to S3 and
  Postgres. Uploads, media and documents fit well; a database belongs on a
  node's disk, and so does an app that keeps SQLite in its volume, such as
  Uptime Kuma, Vaultwarden or PocketBase: `storage: node`.
- Backups and restores work as for other volumes. A backup runs beside the
  app and reads the volume without stopping it.

### Several instances

A service with volumes runs one instance. On shared storage you can allow
more: press **+** next to its instances on the app's page and confirm, tick
**Allow several instances** under its volumes in the app form, or:

```yaml
services:
  - name: web
    count: 2
    concurrent_volumes: true
    volumes: [{name: uploads, path: /app/uploads, storage: shared}]
```

The instances use the same files at once, on any nodes. Autoscaling, scheduled
counts, canary and blue-green deploys work as for a service without volumes,
and a deploy starts the new version before it stops the old one.

- **Only when the app can share its files**: uploads and media in the volume,
  the rest in a database. An SQLite database in the volume (Uptime Kuma,
  Vaultwarden, PocketBase) can be damaged, and some apps, Ghost among them,
  must run only once whatever the storage.
- A file one instance has closed is complete for the others when they open it;
  a new name shows up within a second. Two instances must not write the same
  file at the same time. File locks hold across nodes; those of an instance
  whose node is lost are free after about a minute.
- When a node is lost, its access ends and the other instances go on.
- For a restore or a move all instances stop.

### How fast it is

Measured on one small cluster with the bucket at the same provider, next to a
node's NVMe disk. Yours will differ, mostly with the distance to the bucket:

| | Shared storage | Node's disk |
|---|---|---|
| Writing a big file | 120 MB/s | 1400 MB/s |
| Reading it the first time | 100 MB/s | 1300 MB/s |
| Reading it again (cached on the node) | 500 MB/s | |
| Small writes with `fsync`, one after the other | 40 per second | 1500 per second |
| Making 200 files of 20 KB, one after the other | 9.5 s | 0.4 s |

### Move existing volumes

A save never moves data. The Shared storage page lists the services whose
volumes are still on a node's disk, each with **Move here…**. **Move volumes…**
on the app's page moves in both directions, or:

```sh
flotila apps move-volumes shop/production/blog -to shared -wait
```

The service stops while its files are copied and each copy is compared with
its original, then it starts on the new volumes and the old ones are deleted.
A failed copy changes nothing: the service starts again where it was.

When the node with the data is lost for good there is nothing to copy. A
project's admin can start the service on new, empty volumes (`-empty`) and
[restore a backup](/guide/concepts#volume-backups) into them.

### Deleted volumes

A volume goes when its app is deleted together with its data (from the
[trash](/guide/trash) when it is purged). Its files leave the bucket an hour
later, and the copy in the second bucket 35 days after that. The Shared storage page marks a volume that no app has any more, such
as one removed from a service, and only there it can be deleted.

## Change the primary

Before you restart the primary's machine yourself, hand its work over: **Make
primary** at the other server, or

```sh
flotila storage                     # which one is the primary, and what is wrong
flotila storage primary storage-2
```

The old primary stops cleanly and nothing committed is lost; writes wait for a few
seconds. As when a server is lost, only a write that is being committed at that very
moment can end in an I/O error.
It follows the new one afterwards. The button is there while the other server has
every change.

## Update the servers {#update-the-servers}

The page shows how many updates wait on each database server and whether its
machine needs a restart. **Update servers**, or `flotila storage update`, installs
them, those of Postgres, Patroni and pgBackRest included:

1. A standby updates and restarts its database, or its machine when that is needed.
2. When it has every change again, the next server is due. The primary is the
   last one: the updated server takes over from it first, and volumes wait for a
   few seconds.

Postgres stays at its major version. Whatever goes wrong stops the update and is
named on the page, so at most one server is affected and the other one keeps
working. While a server restarts there is no second copy; `storage_degraded` may
tell you so. Updating needs two servers.

flotila starts no update by itself. Security updates that the machine's own
`unattended-upgrades` installs stay as they are.

## When a database server is lost

The other one takes over in about 25 seconds. Apps wait on their volumes
meanwhile; only a write that was being committed at that very moment can end
in an I/O error. A server that comes back follows the new primary by itself.

To replace a server, **Remove** it and add another machine (or the same one).
The page asks again before it removes the only server that has all the data.
A removed server's database stays on its disk.

### Replace a lost server by itself

With **Replace a lost database server by itself** in the settings (`"replace":
true` in the API, off at first), flotila does it for you when a server it made
[in a cloud account](#servers-flotila-creates) is lost: once it has not answered
for 15 minutes and the other server is the primary, a new machine of the same
size is created and copies the data, and the lost one leaves the list. At most
one an hour, and your provider bills it. The lost machine is not deleted: the
page names it, so you can delete it when you no longer need its data. If the
provider has no machine of that size, the page says so and flotila tries again.

When both are lost, add new ones and [restore the metadata](#restore-the-metadata).

## Backups

**The cluster's backup repository** is the simplest place: when it is an S3
bucket on https, flotila takes its address and keys (`"backup":
{"repository": true}` in the API) and follows when an admin changes them. The
files go beside restic's, under `flotila-shared-storage`. Existing shared storage
without a backup gets it with one button, **Back up there**. Not possible
when the volumes are in that same bucket. The database servers then hold the
repository's keys: with **Another bucket** they get only that bucket's.

The primary backs the metadata up every day (a full backup once a week, four
of them kept) and sends each change within a minute, encrypted. **Back up
now** makes one at once.

The files are copied to the same second bucket every hour (**Copy the files
there too** in the settings, `backup.files` in the API, on for a new setup). Only
new files travel. They are encrypted with a key that is in the metadata, so the
copy is worth nothing without the metadata's backup, nor to anybody who gets
into that bucket. A file deleted from the volumes stays in the copy for 35 days,
longer than the oldest backup of the metadata. The second bucket therefore needs
somewhat more room than the first.

The health check reports a copy that failed or is more than three hours old,
and a bucket that holds far less than the volumes.

### Restore files

When files are missing in the bucket (somebody emptied it, or its provider lost
them), apps get I/O errors on them. **Restore files** copies what is missing back
from the second bucket. Files that are there stay, and apps may keep running:
what failed to read can be read again. Files written after the last copy, at
most an hour, are lost. When the bucket itself is gone, make it again under the
same name and with the same keys first.

- No copy is made during a restore, nor after one that failed, until a restore
  succeeds.
- Files deleted in the last 35 days come back to the bucket too. They are not
  seen in the volumes and only take room there.

### Restore the metadata

**Restore…** beside *Back up now* brings the metadata database back from its
backup: the latest state, at most a minute old, or an earlier moment of about
the last four weeks. Use it when

- both database servers are lost: add new ones first, then restore. Until then
  flotila refuses to use their empty database, so no app starts with empty
  volumes;
- the database is damaged;
- somebody deleted files: every shared volume goes back to the chosen moment, so
  what was written after it is gone.

It takes a few minutes, longer with a big database:

1. The servers put the database they have aside
   (`/var/lib/flotila-storage/pg17-…`; delete it when nobody needs it), and one
   of them restores the backup. The other copies from it.
2. All mounts end, as they belong to the old database. Files that the older
   metadata needs and the bucket no longer has come back from the second bucket.
3. Apps with shared volumes start again.

The page shows how it goes. When a server cannot restore, its message there says
why, for example that the backup does not reach back so far; start the restore
again with another moment. The restored database makes new backups of its own;
to go back to before the last restore, choose that moment.

Moving to another bucket while there are volumes is not possible yet.

## With your own Postgres

Without `managed`, give flotila a Postgres 17 pair under Patroni with a
synchronous standby: Postgres on port 5432 and Patroni's API on 8008, both
with certificates of one CA, an empty database `shared` and a superuser.

```json
{
  "servers": ["10.0.0.31", "10.0.0.32"],
  "user": "postgres", "password": "…", "ca": "-----BEGIN CERTIFICATE-----…",
  "endpoint": "https://s3.example.com", "bucket": "volumes",
  "access_key": "…", "secret_key": "…"
}
```

With a `backup` bucket as above flotila copies the files there; the metadata of
your own Postgres is yours to back up.

## When a node is lost

One node holds a volume at a time, unless its app allows
[several instances](#several-instances). The volume moves only once Nomad reports
the holder down: flotila first ends the old node's access to the metadata,
then lets the new one in. A node that was only cut off gets I/O errors when
it comes back, so two instances never write at once.

If Nomad still calls a node ready but it does not let go of a volume, take
it by hand with **Take from node**. The instance there gets I/O errors at once
and does not recover by itself: restart the app afterwards.

## Monitoring {#monitoring}

flotila looks at shared storage twice a minute and sends what is wrong to your
[notification channels](/guide/notifications):

| Alert | When |
| --- | --- |
| `storage_down` | apps cannot read or save files: no primary database, the bucket does not answer, a database server's disk is over 95 % full; for 1 minute |
| `storage_degraded` | it works, with less behind it: no standby database, a server that does not report or has under 15 % of its disk free, a node where volumes do not mount, a volume that waits for another node, a late backup or copy of the files; for 5 minutes |

Each problem is an alert of its own and is resolved when it is over. A channel
that was set to chosen events needs these two ticked.

The page lists the same problems and draws the response time of the database
and the bucket, how far the standby is behind, the size of the volumes, and the
CPU, memory and disk of the database servers. The charts need the
[autoscaler and metrics](/guide/app-autoscaling) component; the alerts do not.

## Remove it

**Remove** is refused while there are volumes, deleted ones included until
their files are gone from the bucket. The database stops on its servers and the
nodes' daemons end; the data stays on the servers and in the buckets. Setting
it up again starts with an empty database and puts the old one aside, in
`/var/lib/flotila-storage` of each server.
