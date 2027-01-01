# Backups and restore

A database with a `backup` schedule is dumped by a periodic job into the
cluster's encrypted [restic](https://restic.net) repository; the
**Backups** tab of the database lists the snapshots, restores one into the
running database, or clones another database's backup into this one. This
page is everything around that: where the backups go, how long they stay,
keeping one for good, restoring single tables, dumps you can download,
drills that prove a backup restores, and filling a database from another
one or from outside flotila.

```json
"backup": {"schedule": "0 3 * * *", "keep_daily": 14, "keep_weekly": 8, "keep_monthly": 12, "copy": true,
           "drill": {"schedule": "0 5 * * 0"}}
```

```sh
flotila addon backup shop/production/main -pin -note "before the v2.4 migration"
flotila addon restore shop/production/main latest -list           # the tables in the newest backup
flotila addon dump shop/production/main -backup latest -o main.dump
```

The same through the API: `GET /api/addons/{id}/backups` lists the snapshots
(`?from=<db>` another database's, to clone it here), `POST
/api/addons/{id}/backups` runs the backup now, and `POST /api/addons/{id}/restore`
with `{"snapshot": "<id>"}` (+ `"from": "<db>"` for a clone) loads it into
the running database. Meilisearch, NATS and Redpanda have no backups; see
[the kinds](/guide/databases#kinds).

| Section | For |
| --- | --- |
| [The backup repository](#the-backup-repository) | the one restic repository every backup goes to (set it first) |
| [Backup retention and a second repository](#backup-retention-and-a-second-repository) | daily, weekly and monthly retention; a copy at another provider |
| [Pinned backups](#pinned-backups) | keeping a snapshot whatever the retention says |
| [Databases inside an add-on](#databases-inside-an-add-on) | one snapshot holds every app's database |
| [Restoring single tables](#restoring-single-tables) | getting back a few tables instead of the whole database |
| [Dumps](#dumps) | a downloadable dump, live or from a backup, masked by default |
| [Restore drills](#restore-drills) | restoring the latest backup into a throwaway database on a schedule |
| [Refresh from another database](#refresh-from-another-database) | staging filled from production's backup, on a schedule |
| [Importing an external database](#importing-an-external-database) | moving data in from a database outside flotila |
| [Repository checks and key rotation](#repository-checks-and-key-rotation) | `restic check` on a schedule; changing the repository's password |

Point-in-time recovery of postgres (any second of the retention) is on
[Replicas, recovery and upgrades](/guide/database-replicas#point-in-time-recovery);
backups of an app's own volumes are in
[Concepts](/guide/concepts#volume-backups).

## The backup repository

Every backup (databases, app volumes, point-in-time recovery's WAL) and the
hourly snapshot of flotila's own state go to **one restic repository** per
cluster. Until there is one, nothing is backed up: a database saved with
backups (they are on by default) answers with a warning, its form shows
it, admins see a **No backups** banner, and the `backups` health check
fails.

`bootstrap.sh --backup-repo …` sets it at install ([Install](/guide/install));
an admin sets or changes it on the **System** page, with
[`flotila backups set`](/guide/cli#the-backup-repository), or through the
API:

```sh
curl -X PUT https://admin.example.com/api/backups/repository -H "Authorization: Bearer $TOKEN" -d '{
  "repository": "s3:https://s3.eu-central-003.backblazeb2.com/acme-flotila",
  "generate_password": true, "access_key_id": "…", "secret_access_key": "…", "init": true}'
```

- `repository`: `s3:https://host/bucket/path` (AWS S3, Backblaze B2,
  Cloudflare R2, MinIO) or `rest:https://host/path` (restic's REST
  server). A local path is refused: the backup jobs run on any node. Put
  it at another provider than the servers.
- `password` or `generate_password`: the repository's encryption password.
  A generated one is in the response **once**: store it outside the
  cluster, no backup can be restored without it.
- `access_key_id`, `secret_access_key`, `region`: the S3 credentials.
  `access_key_id` and `region` are set as sent (omitted: removed, and
  without an access key the secret key goes too).
- The password and the secret key are **write-only**: `GET
  /api/backups/repository` says only whether they are set, and a PUT that
  omits them keeps them. A password in a REST URL is shown as `***` (and
  sending the masked URL back keeps the stored one).
- Each save runs a **test**: a one-shot restic job that opens the
  repository with the stored settings (`restic cat config`); with `init`
  it creates one when the address is empty. Its result (`ok`,
  `initialized`, `failed` with restic's output) is on the System page and
  in `test`; `POST /api/backups/repository/test` runs it again.
- Changing the address starts a new repository: backups made so far stay in
  the old one. To change the password of the same repository, rotate its
  key ([below](#rotating-a-repository-s-key)); the `password` field only
  tells flotila the password the repository already has.
- `{"repository": ""}` removes it, refused while databases or apps have
  scheduled backups.

The settings live where the jobs read them: `nomad/jobs` in the
`flotila-system` namespace (the hourly Raft snapshot job, installed by
bootstrap.sh with a management token flotila does not hold, reads them too:
the System page says whether it runs).

## Backup retention and a second repository

A database's backups go to the cluster's restic repository ([above](#the-backup-repository)). `keep_daily` days of backups stay; `keep_weekly`
and `keep_monthly` keep the newest backup of that many weeks and months on
top, for a longer history at little cost:

```json
"backup": {"schedule": "0 3 * * *", "keep_daily": 14, "keep_weekly": 8, "keep_monthly": 12, "copy": true}
```

With `copy`, each backup is also stored in a **second repository**: one
per cluster, at another provider, so a lost bucket or account loses no
backups. An admin sets it on the **System** page (or `PUT
/api/backups/copy`): a restic repository URL, its password, and S3 keys
and region when they differ from the first repository's. The copy is a
second `restic backup` of the same dump right after the first one, with
the same retention; a failed copy fails the backup job
(`backup_failed`).

On the database's **Backups** tab, the repository picker lists the
snapshots in either repository, and a restore can come from either
(`GET /api/addons/{id}/backups?repo=copy`, `POST /api/addons/{id}/restore
{"snapshot": "…", "repo": "copy"}`). Point-in-time recovery and restore
drills use the first repository.

## Backup anomalies

A backup that succeeds but is suddenly 90% smaller usually means lost data
or the wrong database, and it ages out the good backups while nobody
notices. flotila records each run of a database's or app's backup job
(within a minute of its end, in `flotila/backup-stats/<id>`, the last 60
runs): its status, how long it took, and from restic's summary of the
snapshot its size (the bytes it holds), the data it added to the repository
and its file count. A volume backup adds up its services' snapshots; the
second repository's copy is not counted.

The `backup_anomaly` [alert](/guide/notifications#alerts) compares the
newest successful backup with the median of the 7 successful ones before
it:

| Finding | When | Threshold (default) |
| --- | --- | --- |
| shrink | the backup is that many percent smaller than the median | `shrink_percent` (50) |
| slow | it took that many times the median duration (a backup under a minute never counts) | `slow_factor` (3) |
| failing | the last backups failed, that many in a row | `failures` (3) |

Size and duration are judged only with at least 3 earlier successful runs:
not for a new database's first backups, and not across a restore, a
[refresh](#refresh-from-another-database) or an
[import](#importing-an-external-database), which change the data on
purpose (the runs before one are no baseline; failures still count). Each
finding is one alert, resolved by the next backup that is normal again.

Set the thresholds for a project's databases and apps under **Project
settings → General → Backup anomalies** (`backups.anomaly` of the project),
and per database in its form's **Retention and recovery** group
(`backup.anomaly`, each value wins over the project's; `off: true` turns
the alert off):

```json
"backup": {"schedule": "0 3 * * *", "keep_daily": 14, "anomaly": {"shrink_percent": 30, "failures": 1}}
```

The **Backups** tab charts each run's size and duration with the anomaly,
failed runs and the last restore marked, and a banner while an anomaly
fires; `GET /api/addons/{id}/backups/stats` (`/api/apps/{id}/...` for an app)
answers the runs, the thresholds in force and the findings. The `backups`
[health check](/guide/cluster#health-checks) warns about a firing anomaly.
A backup job registered before this feature prints no summary: its runs
are recorded without sizes until the job is registered again (each upgrade
re-renders the backup jobs, see [upgrading](/guide/upgrading)).

## Pinned backups

Retention deletes old snapshots; a **pinned** snapshot stays until someone
unpins it, whatever the retention says: a backup taken before a risky
migration, or one an audit asked to keep. On the database's **Backups** tab
(or an app's, for [volume backups](/guide/concepts#volume-backups)) each
snapshot has a **Pin** button that asks for a note; **Pinned backup** runs
a backup now and pins its snapshots when it ends. Pinned snapshots show the
note, who pinned them and when; admins of the project unpin them.

```sh
flotila addon backup shop/production/main -pin -note "before the v2.4 migration"
flotila addon pin shop/production/main 4f2a91c0 -note "kept for the audit"
flotila addon unpin shop/production/main 4f2a91c0
```

The snapshot gets the restic tag `flotila-pinned`, and every scheduled
`restic forget` runs with `--keep-tag flotila-pinned`, so retention keeps
it. restic rewrites a snapshot to change its tags: a pinned snapshot gets a
new ID and keeps the first one as `original`, which the pin is recorded
by. The note and who pinned it are kept in flotila's own variables
(`flotila/backup-pins/<id>`), not in restic.

With `copy`, the second repository's forget keeps pinned snapshots too. A
pinned backup pins its snapshot in both repositories; pinning an existing
snapshot pins it in the repository the picker shows (`"repo": "copy"` in
the API, `-copy` in the CLI), since the copy is a snapshot of its own.

A project limits how many pinned snapshots each database or app keeps per
repository: 10 unless an admin changes it in the project's settings
(**Pinned backups**, or `"backups": {"max_pinned": 25}` in `PUT
/api/projects/{project}`, at most 100). A pinned backup that is still
running counts too.

## Databases inside an add-on

A Postgres, MySQL or MariaDB add-on can hold [a database per
app](/guide/database-users#a-database-per-app). One snapshot has all of them,
on Postgres also those you made by hand with `CREATE DATABASE` (named with
lowercase letters, digits and `_`). A restore, a clone, a restore drill, a
refresh and a major upgrade load every one and make those that are missing;
a database made after the backup stays as it is. Afterwards the users of the
linked apps get their rights again.

[Single tables](#restoring-single-tables) are restored in, and
[imports](#importing-an-external-database) go into, the database you choose
(`-database blog`, `"database": "blog"`); without one it is the main one.
Masked copies ([masked dumps](#masked-dumps), clones and refreshes with
`mask`, previews of a database with masking rules) hold the main database
only, because the rules are written for its tables.

## Restoring single tables

A restore from the **Backups** tab puts the whole backup over the current
data. What the backup does not hold (a table or collection made later) stays;
Redis, Valkey, S3 and libSQL end up exactly as in the backup.

The same job first backs up what the database holds now: that snapshot is
listed as **pre-restore**, and restoring it undoes the restore. The newest
10 are kept. Untick **Back up the current data first** (`"skip_backup":
true`, `flotila addon restore … -all -skip-backup`) to leave it out, for
example when the current data cannot be dumped any more.

To get back
a table someone emptied, or to look at last week's rows next to today's,
restore only chosen tables: postgres, MySQL and MariaDB backups. In the
restore dialog, tick **Only these tables**: flotila reads the tables the
snapshot holds (a short job fetches the dump and lists it) and you pick
them. Admins of the project restore; the restore is in the audit log with
its tables.

Where they land:

- **Next to the live tables** (the default, `"target": "rename"`): each one
  as `<table>_restored_<time>` (postgres in the same schema), cut to fit 63
  characters. Nothing that exists is touched; copy back what you need with
  SQL. These copies hold the columns and rows: indexes, constraints,
  defaults (sequences), foreign keys and triggers are not restored.
- **Under their own names** (`"target": "original"`): the tables are
  created; the restore fails before it changes anything when one exists.
  Use it to bring back a dropped table, or into another database: pick a
  snapshot of another database of the same kind in the snapshot picker
  (`"from"`), for example a fresh database you created for it.
- **Replace their rows** (`"target": "original", "replace": true`): the
  existing tables keep their structure, indexes and grants; their rows are
  deleted and the backup's loaded, in one transaction. Before that the
  restore dumps the live tables and backs them up with the tag
  `pre-restore--<database>`: the snapshot list shows it as
  **pre-restore**, and restoring its tables (with replace again) undoes the
  restore. The newest 10 are kept; scheduled retention does not touch
  them. Foreign keys are not checked and triggers do not fire while the
  rows load (postgres `session_replication_role = replica`, MySQL
  `FOREIGN_KEY_CHECKS=0`); sequences keep their values.

```sh
flotila addon restore shop/production/main latest -list
flotila addon restore shop/production/main 4f2a91c0 -table orders,order_items
flotila addon restore shop/production/main 4f2a91c0 -table public.users -original -replace
flotila addon restore shop/staging/scratch latest -from shop/production/main -table users -original
```

How it works: postgres backups are custom-format dumps, so `pg_restore -l`
lists their entries; a list file with the chosen `TABLE` (and `TABLE DATA`)
entries makes `pg_restore -L` write only those as SQL, an awk script
renames the `CREATE TABLE` and `COPY` lines, and `psql
--single-transaction` loads it: a failure changes nothing. MySQL and
MariaDB backups are mysqldump text; awk keeps the chosen tables' blocks
(structure and data), renaming them, without `DROP TABLE` and without
foreign keys and check constraints (their names are unique per database).
New tables are checked against `information_schema` before anything
loads; replacing rows runs in one transaction. Table names are plain
identifiers (letters, digits, `_`) and must be in the snapshot's list. A
TimescaleDB hypertable's rows are in its chunks: restore the whole
database for those.

## Dumps

A dump is a copy of one database you download, in its own tool's format:

| Kind | File |
|------|------|
| postgres | `pg_dump -Fc` (custom format, `pg_restore` reads it) |
| mysql, mariadb | `mysqldump` SQL, gzipped |
| mongodb | `mongodump --archive` |
| redis | the RDB file |
| libsql | the SQLite file |

On the database's **Backups** tab, **Dump now** takes it from the running
database and **From latest backup** from its newest backup (nothing touches
the running database then). When the file is ready, **Download** gives a
link that works for 15 minutes without signing in, so `curl` or a browser
can fetch it. From the CLI:

```sh
flotila addon dump shop/production/main                     # the live database, file name from the server
flotila addon dump shop/production/main -backup latest -o main.dump
flotila addon dump shop/production/main -backup 5f3a9c1e -o - | pg_restore -d local
flotila addon dump shop/production/main -database blog      # a database inside the add-on
```

A dump holds one database: the main one, or the one chosen next to the
buttons (`-database`, `"database"` in the API).

A database with [masking rules](/guide/database-users#data-masking) dumps masked; see
[Masked dumps](#masked-dumps).

How it works:

- A batch job in `flotila-system` (`flotila-dump-<id>`) writes the file
  into its allocation and keeps it for an hour; then the job ends and the
  file goes with it. A live dump runs the same dump the backup job does,
  with the password in the dump job's own variable (deleted when the dump
  is ready); a dump from a backup runs `restic dump` on the database's
  repository.
- One dump per database at a time: a new one replaces the previous file.
  The last 10 are listed (`flotila/dumps/<id>`), with who started them.
- Starting, linking and downloading are deployer actions in the event
  log; the download itself is recorded with its size.
- ClickHouse and S3 have no single-file dump (their backups are
  directories): restore or clone those instead.

### Masked dumps

A database with [masking rules](/guide/database-users#data-masking) dumps **masked** by
default: the dump job loads the dump (live or from a backup) into a
throwaway copy of the database inside the same allocation (the database's
image without a volume, reachable only from that allocation), runs the
rules there in one transaction and dumps the copy. The downloadable file
is only ever the masked one: the unmasked file is moved out of the
download path before anything else and deleted once it is loaded, and a
dump whose masking fails is `failed` with the error, without a file. The
dump is listed and named as masked (`<db>-masked-<time>.<ext>`).

```sh
flotila addon dump shop/production/main               # masked (the database has rules)
flotila addon dump shop/production/main -unmasked     # the real data: admins of the project
```

- Only the project's admins may take an **unmasked** dump of a database
  with rules (`"masked": false`; the **Masked** box in the UI): a deployer
  gets 403. So rules on a database also decide what its deployers can
  take home. Unmasked and masked dumps are both in the event log.
- `"masked": true` on a database without rules is refused (422).
- A masked dump takes longer (a restore and a second dump) and needs the
  database's memory for the throwaway copy on the node it runs on. A dump
  from a backup starts the copy with a password of its own; a live one
  reads the database's password, as an unmasked live dump does.

## Restore drills

A backup that has never been restored is a hope. A restore drill restores
the latest backup on a schedule of its own, runs a check against the
restored data and reports the result:

```
PUT /api/addons/shop--production--main
{"kind": "postgres", "backup": {"schedule": "0 3 * * *",
  "drill": {"schedule": "0 5 * * 0", "check": "SELECT 1/count(*) FROM orders"}}}
```

(UI: the database form, Backups → Restore drill.) Every kind with backups
takes one. Without `check` the drill counts the tables (collections in
MongoDB, keys in Redis, objects in S3 storage), so its result shows what
came back; an add-on with [a database per app](/guide/database-users#a-database-per-app)
gets a count for each of them (`main: 0, blog: 42`). A check of your own runs
against the add-on's main database: SQL for Postgres, MySQL, MariaDB, libSQL
and ClickHouse, a `mongosh` expression for MongoDB, a command for Redis, a
prefix for S3 storage, a management API path for RabbitMQ (`queues`,
`exchanges`). If it errors, the drill fails: `SELECT 1/count(*) FROM orders`
fails when the backup has no orders (division by zero).

Results are on the database's Backups tab and in
[notifications](/guide/notifications) (`drill_failed` by default,
`drill_succeeded` too if a channel picks it):

```
GET  /api/addons/shop--production--main/drills
{"schedule": "0 5 * * 0", "check": "SELECT 1/count(*) FROM orders", "running": false,
 "runs": [{"status": "succeeded", "snapshot": "4f0c2a1e", "taken": "…", "check": "1",
           "started": "…", "finished": "…"}, …]}

POST /api/addons/shop--production--main/drills      (start one now)
```

How it works:

- A periodic job in `flotila-system` per database (`flotila-drill-<id>`)
  fetches the newest snapshot of the database's own backups, starts a
  throwaway database next to it (same image, version, extensions and
  password; its data in the allocation, no volume, no published port) and
  loads the backup with the script a real restore uses. The drill then runs
  the check over the throwaway database's loopback and everything goes
  away with the allocation. The running database is not touched; the drill
  needs as much memory as the database on some node.
- Redis needs no server to restore into: the drill starts a redis on the
  backup's RDB file and runs the check there.
- A failed drill is not retried. The last 20 runs of each database are kept
  (`flotila/drills/<id>`), with the snapshot, the check's output (first 500
  characters) or the end of the failing step's log.

## Refresh from another database

A staging database that is a copy of production's from last night: set
`refresh` on the staging database and it restores the latest backup of the
source on a schedule, or when you start it:

```
PUT /api/addons/shop--staging--main
{"kind": "postgres", "refresh": {"from": "shop--production--main",
  "schedule": "0 4 * * 1", "mask": true, "stop_apps": true}}
```

(UI: the database form, More settings → Updates and refresh; the runs are on the
Backups tab.) The source is a database of the same project and kind, with
a backup schedule; any kind with backups takes one. `schedule` is a cron
expression in UTC, at most once an hour; without one the database is
refreshed only on demand:

```
POST /api/addons/shop--staging--main/refresh          (202; the project's admins)
GET  /api/addons/shop--staging--main/refresh
{"refresh": {…}, "next": "…", "running": null,
 "runs": [{"id": "…", "source": "shop--production--main", "by": "schedule",
           "status": "succeeded", "snapshot": "4f0c2a1e", "snapshot_time": "…",
           "masked": 3, "paused": ["shop--staging--web"], "started": "…", "finished": "…"}, …]}
```

or `flotila addon refresh shop/staging/main` ([CLI](/guide/cli#refreshing-a-database)).

- **What it does**: the latest snapshot of the source is restored into the
  database with the same job as a restore from the Backups tab: the
  database's current data is replaced. It waits for the database to be
  healthy and for a restore already in progress.
- **`mask`** (postgres, MySQL, MariaDB): the source's [masking
  rules](/guide/database-users#data-masking) run on the copy right after the restore, also
  after a failed one (what it wrote is real data). The source needs rules.
- **`stop_apps`**: the apps linked to the database are
  [paused](/guide/pausing) for the refresh (their domains show the
  maintenance page) and resumed when it ends, failed or not. Apps that were
  paused already stay paused. Without it they keep running and see the
  data change under them.
- **Who and where**: setting or changing `refresh` needs the project's
  admin (it copies one environment's data into another); a deployer's save
  that keeps it as it is passes, and removing it is anyone's who may save.
  A database in a [protected environment](/guide/approvals) is never a
  target: the save is refused, and a refresh whose environment became
  protected fails.
- **Results**: each run is kept in `flotila/db-refresh/<id>` (the last
  20), and [notifications](/guide/notifications) get `db_refresh_failed`
  (by default) and `db_refreshed`. A run that is not done in 3 hours, or
  whose database is not healthy within 20 minutes, fails.

## Importing an external database

Moving to flotila from a managed database or another server: create the
database here, then fill it from the old one by URL:

```
POST /api/addons/shop--production--main/import          (202; the project's admins)
{"url": "postgres://app:secret@old-db.example.com:5432/shop?sslmode=require"}
GET  /api/addons/shop--production--main/import
{"running": null,
 "runs": [{"id": "…", "source": "postgres://app:***@old-db.example.com:5432/shop?sslmode=require",
           "by": "ann", "status": "succeeded", "backup": "flotila-backup-shop--production--main",
           "tables": [{"name": "public.orders", "source": 18234, "target": 18234}, …],
           "started": "…", "finished": "…"}, …]}
DELETE /api/addons/shop--production--main/import        (stop the running one)
```

(UI: the database's Backups tab, Import from an external database; CLI:
`flotila addon import` ([CLI](/guide/cli#importing-a-database)).)

- **How**: a one-shot job in the database's own image dumps the source
  with the kind's client tools and loads the dump the way a
  restore loads a backup:

  | kind | dump | load |
  |---|---|---|
  | postgres | `pg_dump -Fc --no-owner --no-acl` | `pg_restore --clean --if-exists` in one transaction |
  | MySQL, MariaDB | `mysqldump`/`mariadb-dump --single-transaction`, `DEFINER`s removed | `mysql`/`mariadb` |
  | MongoDB | `mongodump --db <database>` | `mongorestore --drop`, into this database's name |
  | Redis, Valkey | `redis-cli --rdb` (every database); a source that refuses `SYNC` (managed services) gets its URL's database copied key by key with `DUMP`/`RESTORE` | replication from a throwaway server, as a restore |

  The client tools are the database's version: `pg_dump` refuses a server
  newer than itself, and a Redis snapshot or `DUMP` payload of a newer
  server does not load into an older one.
- **The URL**: `postgres://` (or `postgresql://`), `mysql://` (or
  `mariadb://`), `mongodb://` (several hosts for a replica set) or
  `mongodb+srv://`, `redis://`/`rediss://` (TLS; `?skip_verify=true` skips
  the certificate check). A user and a database are required, except for
  redis (database 0 by default). Only a few query parameters are taken:
  postgres `sslmode`, `connect_timeout`, `target_session_attrs`,
  `application_name`; MySQL/MariaDB `ssl-mode` (`DISABLED`, `PREFERRED`,
  `REQUIRED`, `VERIFY_CA`, `VERIFY_IDENTITY`); MongoDB `authSource`,
  `tls`, `replicaSet` and the like. Escape a password with `%` encoding,
  or leave `@` and `/` in it as they are.
- **The password stays secret**: the URL is taken apart in the control
  plane and its password goes only into the import job's own variable
  (`nomad/jobs/flotila-import-<id>`, removed when the import ends), never
  onto a command line, into the run's record, a log line or an API answer.
  The run keeps the URL with `***` for the password, and what the job
  printed is shown with both passwords replaced.
- **Before**: a database with a backup schedule is backed up first
  (`skip_backup` leaves it out), so an import into a database with data
  can be undone with a restore. The import waits for the database to be
  healthy and for a restore in progress; it is refused while another
  import, a restore or a [refresh](#refresh-from-another-database) runs.
- **After**: SQL kinds count the rows of every table of the source right
  after the dump and in the database after the load; `tables` lists both
  and `mismatched` the tables that differ (the source changed during the
  dump), which the run reports but does not fail on. Tables the database
  had and the dump does not stay as they were. Each import is kept in
  `flotila/db-imports/<id>` (the last 10), and
  [notifications](/guide/notifications) get `db_import_failed` (by
  default) and `db_imported`. The apps linked to the database keep
  running: stop or [pause](/guide/pausing) them for a cut-over. An import
  not done in 4 hours, or whose database is not healthy within 20
  minutes, fails.

## Repository checks and key rotation

Backups that sit in a damaged repository fail only when you restore them.
flotila checks each backup repository (the cluster's one, `primary`, and the
second one, `copy`, when it is set) on a schedule: a periodic job
`flotila-repocheck-<repo>` in the `flotila-system` namespace runs `restic
check --read-data-subset=5%`, which verifies the repository's structure and
reads and decrypts 5% of the data, a different share each run. The default
is weekly, Sunday 04:00 UTC; an admin changes the schedule (cron, at most
hourly), the share (0 checks the structure only, 100 reads everything) or
turns the check off under **Backup repositories** on the **Components**
page, where **Check now** runs one and the last 20 runs are listed with
restic's output when one failed.

```sh
curl -X PUT .../api/backups/repositories/primary/check \
  -d '{"schedule": "0 4 * * 6", "read_data_percent": 10}'
```

A failed check raises the `backup_check_failed` [alert](/guide/notifications#alerts)
(resolved by the next check that succeeds) and fails the `backups`
[health check](/guide/cluster#health-checks). The runs are kept in
flotila's own variables (`flotila/backup-checks/<repo>`). A check waits
(`--retry-lock 30m`) while a backup's forget holds the repository's lock. Every job
that reads or writes the repository waits for the others in the same way
and first removes locks left by a run that was killed with its machine
(those not refreshed for 30 minutes).

### Rotating a repository's key

restic encrypts a repository with a master key that is itself stored
encrypted under each password (a *key*). **Rotate key** (or `POST
/api/backups/repositories/{repo}/rotate-key`) replaces the password flotila
uses, without re-encrypting any data:

1. a one-shot job adds a key for the new password next to the old one;
2. the new password is stored where the jobs read it: for `primary` in
   `nomad/jobs` of `flotila-system` (every backup, drill, restore, WAL and
   Raft snapshot job reads it through its template, and running tasks
   restart with it), for `copy` in the second repository's settings and in
   the variable of every backup job that copies, which is registered again;
3. it waits until tasks that started with the old password have finished
   or restarted (at most 6 hours);
4. a one-shot job removes the old password's key.

Until the last step both passwords open the repository, so a backup that
read the old one keeps working. Each step can run again after a crash of
the control plane: the record in `flotila/backup-keys/<repo>` names the
step, a replica holding the lease takes it again, the add is skipped when
the new password opens the repository already and the removal when the old
key is gone. A failure while adding stops the rotation with nothing else
changed; **Retry** (the same request) tries again with the same password. A
failure of a later step is retried every 2 minutes. Other keys of the
repository (one you added by hand) are left alone.

The new password is generated (or `{"password": "…"}` of 16 to 256
characters) and shown **once**, in the answer. Keep it with the cluster's
recovery secrets: `bootstrap.sh --restore latest` reads `RESTIC_PASSWORD`
from `/etc/flotila/backup.env` on the node it runs on, which flotila does
not change. Update that file on the nodes too: running `bootstrap.sh`
again with the old password would write it back into `nomad/jobs`, where
it no longer opens the repository.

On a cluster installed before this feature, apply the control plane's ACL
policy again (`nomad acl policy apply -namespace default -job flotila
flotila-cp deploy/acl/flotila-cp.hcl`): writing `nomad/jobs` and the check
and key jobs' variables needs its new lines; a rotation refuses to start
without them.
