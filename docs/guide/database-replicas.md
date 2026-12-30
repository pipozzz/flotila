# Replicas, recovery and upgrades

A database's volume lives on one node. This page is about surviving that
node and changing the engine safely: replicas on other nodes that can take
over (by hand or automatically), a connection pooler in front, restoring
postgres to any second of its retention, and moving to a new minor or
major version with a backup first and a way back.

```
PUT /api/addons/shop--production--main
{"kind": "postgres", "memory_mb": 1024, "replicas": 1,
 "failover": {"after_seconds": 60}, "pooler": {"mode": "transaction"},
 "updates": {"minor": "notify"},
 "backup": {"schedule": "0 3 * * *", "pitr": true}}
```

| Section | For |
| --- | --- |
| [Postgres replicas](#postgres-replicas) | streaming replicas on other nodes, [promote](#promote) and [automatic failover](#automatic-failover) (MySQL and MariaDB too) |
| [MySQL and MariaDB replicas](#mysql-and-mariadb-replicas) | the same with GTID replication |
| [MongoDB replica sets](#mongodb-replica-sets) | three servers that elect a primary by themselves |
| [Connection pooler](#connection-pooler) | PgBouncer in front of postgres for many short connections |
| [Point-in-time recovery](#point-in-time-recovery) | a postgres database restored to any moment, not just the nightly dump |
| [Major version upgrades](#major-version-upgrades) | `16` → `17`: a new database filled by a copy, checked, then switched |
| [Minor version updates](#minor-version-updates) | newer tags of the same major, noticed or applied in a window |

In the UI: **High availability** in the add-on's form, or *make it highly
available* on its page. *Highly available* is one replica with automatic
failover; for MongoDB, three servers.

Replication lag is measured and alerted on by
[database health](/guide/notifications#database-health).

## Postgres replicas

A database's volume lives on one node: if that node is gone, the data is
too until you restore a backup. With `replicas`, a postgres database also
runs one or two streaming replicas, each on its own volume on another node,
and one of them can take over:

```
PUT /api/addons/shop--production--main
{"kind": "postgres", "memory_mb": 1024, "replicas": 1,
 "backup": {"schedule": "0 3 * * *"}}
```

- **Members.** The primary and the replicas are members `0`, `1`, `2` (task
  groups `db`, `db-1`, `db-2`, volumes `<id>-data`, `<id>-data-1`, ...).
  Each takes the database's CPU and memory, and counts against the
  project's quota. A new replica's volume goes to the node with the most
  room that has no other member; on a single node they share it, and the
  response's `warning` says so (no protection against losing the node).
- **Replication.** A replica copies the database from the primary
  (`pg_basebackup`), then streams the WAL with a replication slot on the
  primary (`max_slot_wal_keep_size` 2 GB: a replica that falls further
  behind loses its slot and stops streaming; **Resync** copies it again).
  Replication is asynchronous: a commit does not wait for the replicas.
- **Links follow the primary.** A link's URL has [one
  address](#stable-address) that always leads to the member that is the
  primary now. A link with
  `"replica": true` reads from a streaming replica instead (service
  `<id>--ro`), for reports and heavy reads; it is read-only. Link the same
  database twice for both:

  ```json
  "addons": [{"addon": "shop--production--main"},
                {"addon": "shop--production--main", "env": "DATABASE_REPLICA_URL", "replica": true}]
  ```
- **Backups** (dumps, base backups for point-in-time recovery) are taken
  from a streaming replica, so they do not load the primary; from the
  primary while none streams. The WAL stream stays on the primary.
- **Status.** The database page lists the members with their role, node
  and lag (`GET /api/addons/{id}/members`).

### Stable address

Apps keep one address, whichever member is the primary (Postgres, MySQL and
MariaDB), also of a database without replicas (those and Redis and Valkey)
when it restarts with other settings or moves to another server:

```
postgres://app:…@shop--production--main.service.consul:11010/main
```

When the primary changes, by hand or after a machine failed, the name leads
to the new one: **apps are not restarted**, they reconnect. There is
nothing to set up.

- **What an app must do**: open a new connection when one breaks. Connection
  pools and most database drivers do. Queries fail while there is no
  primary, so retry the ones that matter; the [connection
  pooler](#connection-pooler) hides part of it.
- **A machine that dies without a word** is noticed after about 30 seconds
  instead of the 15 minutes Linux waits: flotila sets shorter TCP timeouts
  in the containers of these apps. A client that only waits for an answer
  needs TCP keepalives on (most drivers have them).
- **Readers** (`"replica": true`) are led to a replica, and to the primary
  while no replica follows it.
- **Java** caches a host name for 30 seconds by default
  (`networkaddress.cache.ttl`), so it follows that much later.
- **Which databases have it**: every node must resolve the names (below), and
  with replicas each member needs a node of its own. A database from before this version
  gets its address with the next change that restarts it anyway (memory,
  parameters, …); its apps are then redeployed once. In every other case
  the address is that of the server's node, and apps restart when it
  changes. The health check *Database addresses* says how many have it.
- **How it works**: the name is a Consul service (`<id>`, `<id>--ro`,
  `<id>--pool`) asked over DNS. All members listen on the same port, from
  11000-11999, which the firewall keeps closed to the internet.
  `bootstrap.sh` lets systemd-resolved listen on the Docker bridge and send
  `.consul` names to the node's Consul; other names go where they went
  before. A node without systemd-resolved, or with DNS servers set globally
  in it, is left alone; apps that use a stable address do not run there.
  Containers that can ask Consul can also look up the addresses of other
  services they know the name of; passwords and [network
  isolation](/guide/network-isolation) protect those as before.

### Promote

**Promote** on the database page (`POST /api/addons/{id}/promote
{"member": 1}`, admin) makes another member the primary:

1. The member waits until the old primary has stopped streaming to it (it
   shuts down and sends its last WAL, at most a minute), and until it has
   applied what it received, then promotes itself. Apps reconnect to it
   within seconds; a planned switch loses no committed write.
2. The old primary restarts as a replica of the new one: it drops its data
   and copies it again.

When the primary's node is down, promote a replica the same way. Writes
the old primary committed after the replica's last received WAL (its lag)
are lost. When the node comes back, Nomad replaces the old primary's
allocation and it starts as a replica; for the few seconds before its
Nomad client learns the new role, a client that still holds a connection
to it can write there, and those writes are lost too.

The role is not part of the job: the database's variable names the
primary, and the members' templates react to it, so a promote does not
redeploy anything. Without `failover`, flotila does not promote on its
own.

### Automatic failover

With `failover`, a replica is promoted without anyone pressing a button
when the primary's node is gone:

```
PUT /api/addons/shop--production--main
{"kind": "postgres", "memory_mb": 1024, "replicas": 1,
 "failover": {"after_seconds": 60}}
```

- **Who decides.** Nomad's servers mark a node down when it stops sending
  heartbeats. That takes their Raft quorum, so a node cut off from the
  majority cannot make the others fail over, and neither can a single
  control-plane replica: a replica of the control plane that holds a lease
  checks the databases every 10 s.
- **When.** After the primary's node has been down for `after_seconds`
  (30-3600, default 60). A crashed Postgres or a restarted allocation is
  not a failover: Nomad restarts it on the same node.
- **A drained node.** [Maintenance](/guide/cluster#scheduled-maintenance)
  or a drain stops the primary for as long as it lasts, so a replica on
  another node is promoted at once, without waiting `after_seconds`: the
  database is away for seconds. Only a replica that kept up when it was last
  measured (each minute) qualifies; otherwise the primary stays the primary
  and returns with its node.
- **Which replica.** Of the replicas running on live nodes, the one that
  received the most (WAL; MySQL and MariaDB: transactions). It promotes itself as after a manual promote.
- **Fencing.** Every member's allocation has
  `disconnect { stop_on_client_after = "40s" }`: a Nomad client that has
  lost the servers for 40 s stops the old primary itself, so it takes no
  more writes before the failover. Its Consul check also stops passing,
  so the address no longer leads to it.
- **When Nomad loses its quorum** (two of three servers down, or the
  servers cut off from each other) for longer than those 40 s, every member
  stops, also on healthy nodes: none of them can know whether another one
  takes over. A database without `failover` keeps running. Once the servers
  have a leader again, the control plane starts the members within seconds
  on their nodes, with their data and roles.
- **Lost writes.** Commits the replica had not received when the primary
  went away (its lag) are lost, as with a manual promote of a dead
  primary.
- **The old primary** comes back as a replica when its node returns and
  copies the data from the new primary.
- **Record.** The database keeps its latest automatic failovers
  (`failovers`: time, from, to, reason), the database page shows them, and
  the `db_failover` [notification](/guide/notifications) and event say
  what happened.

One case fencing does not cover: if only the Nomad agent of the primary's
node dies while Docker keeps Postgres running, nothing stops Postgres.
New connections go to the new primary, and flotila restarts the apps that
use the database (and its pooler), because the old one still answers. Any
other client that keeps an open connection to it can still write there;
those writes are lost when the old primary rejoins.

To remove replicas, set a lower `replicas`; the member that is the primary
must stay (promote member 0 first). Their volumes are kept until the
database is deleted with `purge_data`.

## MySQL and MariaDB replicas

`replicas` works for `mysql` (8.0.26 or newer) and `mariadb` (10.5 or
newer) too, on the same model as Postgres: members `0`-`2` as task groups
on their own volumes, the primary named in the database's variable, links
that [keep one address](#stable-address), `"replica": true` links to the read-only service
`<id>--ro`, backups from a replica, the members on the database page, and
**Promote** and **Resync** there and in the API.

```
PUT /api/addons/shop--production--shop
{"kind": "mysql", "memory_mb": 1024, "replicas": 1,
 "backup": {"schedule": "0 3 * * *"}}
```

What differs:

- **Replication.** Every member writes a binary log with GTIDs and has its
  own server ID; a replica replicates from the primary with GTID
  auto-positioning (MySQL `SOURCE_AUTO_POSITION`, MariaDB
  `MASTER_USE_GTID=slave_pos`), MySQL over TLS. The login is
  `flotila_repl` (replication only), which each member creates for
  itself. Replication is
  asynchronous. The members page shows each replica's lag in seconds
  (`Seconds_Behind_Source`).
- **The copy is a dump.** A new replica, a former primary and a resync
  start the server empty, then load a dump of the primary's databases (all
  but `mysql`, `sys` and the schemas MySQL computes) with the GTID position
  it was taken at, and replicate from there. The dump goes to the
  member's own volume first. Users and grants come from the image's
  setup, the same on every member (the app's user and `root`, one
  password per database, and `flotila_repl`). Every other user (an app's
  own user, users made by hand) is copied with its password and rights;
  MariaDB roles are not.
- **Read-only.** A replica runs with `read_only` (MySQL also
  `super_read_only`): the app's user cannot write there. On MariaDB,
  `root` still can (it has `READ ONLY ADMIN`); do not.
- **Promote.** The member stops reading from the old primary once that one
  has shut down (at most a minute), applies what it received (at most two
  minutes), stops replicating and turns writable. The old primary restarts
  and copies the data from the new one, and so does every other replica:
  a replica's data is only reused with the primary it was copied from.
- **Binary logs** are kept for 7 days: a replica that was down longer
  stops replicating (the primary no longer has what it needs); **Resync**
  copies it again.
- **[Automatic failover](#automatic-failover)** (`failover`) works the
  same. The replica with the most received transactions is promoted; one
  that stopped applying them (an error in the replication) is not: resync
  it.
- **No pooler**: `pooler` is Postgres only.

## MongoDB replica sets

A `mongodb` add-on (5.0 or newer) with `"replicas": 2` runs as a MongoDB
replica set: three servers, each on its own volume on another node.

```
PUT /api/addons/shop--production--docs
{"kind": "mongodb", "memory_mb": 1024, "replicas": 2,
 "backup": {"schedule": "0 3 * * *"}}
```

It works like the others where it can: the
members are on the database page with **Promote** and **Resync**, and the
data of a new member is copied by itself. What differs:

- **Always three servers.** Electing a primary takes a majority. With two
  servers the loss of either would leave none, so `replicas` is 2 or 0.
- **MongoDB elects the primary**, not flotila: about ten seconds after the
  primary's machine is lost, at once when it is
  [drained](/guide/cluster#scheduled-maintenance). There is no `failover`
  setting. A new primary is recorded in `failovers` and sent as
  `db_failover`. In our test a drain stopped writes for under a second. A
  machine that vanished stopped them for 27 seconds: MongoDB elected a new
  primary after 11, and the driver took the rest to give up on the dead
  connection.
- **Writes** wait for a majority of the servers by default
  (`w: "majority"`), so a write the app got an answer to survives the loss
  of one machine. With two machines lost the last server only answers
  reads (`readPreference`), until one of them is back.
- **Links.** The URL names all three servers and drivers find the primary
  themselves, so a new primary does not restart the app. (A server that
  leaves for maintenance, or a link's *parts* such as the host alone, do.)
  A link with `"replica": true` adds
  `readPreference=secondaryPreferred`. Transactions and change streams work.
- **Fixed ports.** The members listen on three ports of 11000-11999 (host
  ports on the private network), since their addresses are part of the
  set's configuration.
- **Promote** hands the primary's role over: the old one steps down once
  the member has its last writes. Nothing is copied.
- **From your machine** (`flotila proxy`) add `directConnection=true` to
  the URL, as the Connect dialog does: the tunnel leads to one server.
- **Changing the version or memory by hand** restarts all three at once
  (about half a minute without writes). A
  [minor update](#minor-version-updates) goes one server at a time.
- **Health alerts** (`db_replication_lag` and the others) are for the SQL
  engines; the lag of each member is on the database page.

A single server becomes a replica set with one restart and keeps its data.
Back at `"replicas": 0` (promote member 0 first, if another one is the
primary) it stays a set of one: apps that use transactions keep working.

## Connection pooler

Postgres runs a process per connection and allows 100 of them. Apps that
open many short connections (PHP, serverless handlers, many instances with
their own pools) run out of them. `pooler` puts PgBouncer in front of the
primary:

```
PUT /api/addons/shop--production--main
{"kind": "postgres", "memory_mb": 1024,
 "pooler": {"mode": "transaction", "pool_size": 20, "max_clients": 1000}}
```

- **Settings.** `mode`: `transaction` (default; a server connection per
  transaction) or `session` (per client connection). `pool_size`: server
  connections per database and user, 1-80 (default 20). `max_clients`:
  client connections the pooler accepts, 10-10000 (default 1000).
- **Links.** A link with `"pooled": true` gets the pooler's address
  (Consul service `<id>--pool`) with the same user, password and database:

  ```json
  "addons": [{"addon": "shop--production--main", "pooled": true}]
  ```

  A pooled link goes to the primary; a link with `replica` cannot also be
  pooled. Links without `pooled` keep connecting to Postgres directly,
  which migrations and tools that need a session should do.
- **Transaction mode** gives a server connection to a client only for one
  transaction. Session state does not carry over between transactions:
  `SET` (use `SET LOCAL`), `LISTEN`, advisory locks held across
  transactions and temporary tables. Prepared statements work (PgBouncer
  tracks them). Use `session` mode for apps that need the rest.
- **Placement.** The pooler is the task group `pool` of the database's job,
  with no volume, so it runs on any node. It takes 100 MHz and 64 MB,
  counted against the project's quota.
- **Replicas.** The pooler follows the primary: after a promote it opens new
  server connections to the new primary. With a [stable
  address](#stable-address) a query that already waits for a server connection
  when the primary goes away is held until the new primary answers, for up
  to 2 minutes. A query that was running fails, and so do new ones once
  PgBouncer has failed to reach the old primary (`server login has been
  failing`): apps still need to retry.
- **Removing the pooler** is refused (409) while apps link through it.

The app user can read the pooler's statistics: connect to the database
`pgbouncer` through it and run `SHOW POOLS` or `SHOW STATS`.

## Point-in-time recovery

A nightly dump loses up to a day of writes. With `backup.pitr` on, a
postgres database also streams its write-ahead log (WAL) to the backup
repository, and every scheduled backup adds a base backup next to the dump.
Any moment between the oldest base backup and about a minute ago can then
be restored:

```
PUT /api/addons/shop--production--main
{"kind": "postgres", "backup": {"schedule": "0 3 * * *", "keep_daily": 7, "pitr": true}}
```

(UI: the database form, Backups → Retention and recovery → Point-in-time recovery.) Turning it on
restarts the database once: flotila allows replication for the stream in
`pg_hba.conf`. The window opens with the first base backup: the next
scheduled backup, or **Back up now** (`POST /api/addons/{id}/backups`).

A restore never touches the running database. It creates a **new database**
in the same environment, as the old one was at that moment:

```
GET  /api/addons/shop--production--main/pitr
{"from": "2026-12-06T03:00:12Z", "to": "2026-12-13T09:40:02Z", "base_backups": 7, "wal_at": "…"}

POST /api/addons/shop--production--main/pitr
{"name": "main-before-migration", "target_time": "2026-12-13T09:41:00Z"}
```

Leave out `target_time` for the latest state in the archive (after losing
the volume, say). The new database shows its progress on its page
(`GET /api/addons/{id}/origin`: status `restoring`, `ready` or `failed`, and
the restore's log). Once it runs, inspect it, copy rows out of it, or point
the apps at it:

```
POST /api/addons/shop--production--main-before-migration/switch
{"from": "shop--production--main"}
```

That moves every app of the environment from `main` to the new database:
their links, [references](/guide/env) to `main` in their env and in
the environment's own env groups (project-wide groups serve other
environments too: the response lists them as `skipped_groups`, change them
by hand), and redeploys them. Switching back is the same call the other way
round. Writes that reach the old database until the apps restart are not in
the new one. The old database stays until you delete it. The UI has the
same as **Point apps here** on the new database's page.

How it works:

- A job in `flotila-system` per database (`flotila-wal-<id>`) receives the
  WAL with `pg_receivewal` through a replication slot (`flotila_wal`) and
  uploads it to the restic repository every minute. The slot keeps WAL the
  stream has not received yet, at most 1 GB (`max_slot_wal_keep_size`), so a
  long outage of the stream cannot fill the database's disk; past that, the
  WAL of the gap is lost and restores across it fail until the next base
  backup. The stream also commits an empty transaction every 30 seconds, so
  every moment in the window has a commit after it to stop at.
- The base backup (`pg_basebackup`, plain tar) is its own snapshot, tagged
  `<id>.base`; the WAL is tagged `<id>.wal`. Both keep `keep_daily` days.
- The restore job (`flotila-pitr-<id>`, in the volume's namespace) gets a
  copy of the repository credentials while it runs, puts the latest base
  backup before the target and the WAL on the new volume, and leaves
  recovery settings for Postgres. Postgres replays the WAL up to the target
  on its first start and promotes; flotila then removes the recovery
  settings, gives the database its own password and renames the database
  inside Postgres to the new name. The new database gets the old one's
  backup settings.
- Only postgres, 13 or newer, and the new database runs the same image
  (version and extensions) as the old one.

## Major version upgrades

Postgres cannot start a data directory of an older major version, and
MySQL and MariaDB only support some in-place upgrades and no way back. So
flotila refuses a major version change in a database's PUT (postgres: any
change of the major; mysql and mariadb: going back) and upgrades by
copying into a **new database** instead. The old one is only read and stays
until you delete it: a failed upgrade, or a check you do not like, leaves
everything as it was, and switching back is one call.

```
POST /api/addons/shop--production--main/upgrade
{"name": "main-18", "version": "18-alpine", "switch": false}
```

(UI: the database's Overview → Upgrade to a new major version; CLI:
`flotila addon upgrade shop/production/main 18-alpine [-switch]`.) For
postgres, mysql and mariadb; the version must be a newer major (Postgres
17 → 18; MySQL 8.0 → 8.4 or 9.x; MariaDB 10.11 → 11.4: their major.minor
series). Admins only.

1. **Backup**: when the database has a backup schedule, its backup runs
   first and the upgrade waits for it (a failed backup stops it).
2. **New database**: same settings (resources, backups, extensions,
   replicas, pooler, insights) with the new version, created through the
   normal database PUT (quotas apply).
3. **Copy**: a job with the new version's image (its client tools read the
   older server) dumps the old database (`pg_dump -Fc`, `mysqldump` or
   `mariadb-dump --single-transaction`), loads the dump into the new one
   (`pg_restore --single-transaction`, the client), then counts the rows
   of every table on both sides. A table missing on one side or with
   other counts fails the upgrade; the table list is on the new database's
   page (and in `GET /api/addons/{id}/upgrade`).
4. **Switch**: with `"switch": true` the environment's apps move over as
   soon as the check passed; otherwise use **Point apps here** on the new
   database (`POST /api/addons/{new}/switch {"from": "<old id>"}`), the same
   switch as after a [point-in-time restore](#point-in-time-recovery):
   links, <code v-pre>${{db.KEY}}</code> references and the environment's env groups.

Writes to the old database after the copy started are not in the new one
(and a changed table fails the check): stop them first, e.g. with
[maintenance mode](/guide/edge#maintenance-and-error-pages) on the apps, for a clean cut-over.
Users, grants and settings made by hand inside the old server are not
copied (the dump is the application database: its tables, views,
functions and data). The upgrade's progress emits `db_upgrade` and
`db_upgrade_failed` events. A step that takes over two hours fails.

## Minor version updates

Inside a major version, a newer tag of the same image is a bug or
security fix that runs the same data directory: postgres 16.4 → 16.6,
MySQL 8.4.3 → 8.4.5, Redis 7.2.4 → 7.4.1. A database's `updates` has
flotila look for them in the registry and tell you, or apply them in a
maintenance window:

```json
"updates": {
  "minor": "apply",
  "window": {"cron": "0 3 * * 0", "duration": "2h", "time_zone": "Europe/Bratislava"}
}
```

- `minor`: `off` (the default), `notify` or `apply`.
- `window` (needed for `apply`): when updates may start: `cron` (five
  fields, in `time_zone`, default UTC) opens it for `duration` (15m to
  24h).

Add-ons made in the UI, with `flotila init` or `flotila addon create` start
with `notify`; `off` is the default elsewhere.

(UI: the database's Settings → Minor version updates; the **Minor version
updates** card on its Overview shows the newest tag, the window and the
updates, with **Check now** and **Update now**.)

**What counts as the same major.** The tag's leading numbers: the first for
postgres, Redis and Valkey (16.x, 7.x); the first two for the others
(MySQL and MariaDB 8.4.x, MongoDB 8.0.x, ClickHouse 26.8.x, RabbitMQ
4.1.x). Only tags of the same form count: `16.4-alpine` moves to
`16.6-alpine`, never to `16.6` (Debian), `17.0-alpine` or `16.7rc1`. A
floating tag such as `17-alpine` or `8.4` already follows its series (the
newest image is pulled when the database restarts), so there is nothing to
update: pin a full version (`17.2-alpine`) to have it updated here. A
postgres database with an [extension](/guide/database-engines#extensions-pgvector-postgis-timescaledb)
runs the extension's image, which follows the major on its own: `updates`
is refused there. A new major goes through a
[major version upgrade](#major-version-upgrades).

**Checks.** Every 6 hours (and right after the version changed) a loop on
one control-plane replica lists the image's tags (Docker Hub or the image's
registry, with the [registry credentials](/guide/registries) stored for its
host) and records the newest tag of the series. With `notify` or `apply` a
new one sends `db_update_available` once per tag (to the channels that
subscribe to it; it is a default event).

**Updates.** With `apply`, an update starts when the window opens and
there is a newer tag (not in the last 10 minutes of the window, and not
again for a tag whose update failed: that one waits for a newer tag or a
manual start). `POST /api/addons/{id}/update` starts one now (deployers; the
project's admins in a [protected environment](/guide/approvals)), to the
newest tag or to `{"version": "<tag>"}` of the series. An update:

1. waits for the database to be healthy;
2. **backs it up**: with a backup schedule, the backup job runs and the
   update waits for it (a failed backup ends the update, nothing changed);
3. **replicas first**: a database with [replicas](#postgres-replicas)
   moves its replicas to the new tag and waits for their deployment to be
   healthy (they replicate from the old primary, which minor versions
   allow);
4. **then the primary** (or the only member), the same way: a restart of
   the database server, so a short break for its clients;
5. records the result. A deployment that fails (Nomad reverts it) puts the
   old tag back in the database's record, so the next save does not try
   the failed one again.

The database's `version` changes to the new tag (a `flotila.yaml` or
Terraform that sets `version` should follow it, or leave it out). While an
update moves the members, a save that changes the version is refused (409).
Updates are recorded in `flotila/db-updates/<db>` (the last 20,
`GET /api/addons/{id}/update`) and emit `db_updated` and `db_update_failed`.
