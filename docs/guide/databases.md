# Add-ons

An add-on is a database or a service next to your apps. A database is one instance of postgres, mysql, mariadb, mongodb, libsql,
redis, valkey or clickhouse on a persistent volume, in one environment. The same
model runs [services](/guide/database-services): S3 object
storage, Meilisearch, NATS, RabbitMQ, Qdrant and Redpanda. flotila generates the password, and apps
that link to it get the connection URL (`DATABASE_URL`, `REDIS_URL`) and,
optionally, its parts:

```
PUT /api/addons/shop--production--main
{"kind": "postgres", "version": "17-alpine", "memory_mb": 1024,
 "backup": {"schedule": "0 3 * * *", "keep_daily": 14}}

PUT /api/apps/shop--production--web
{"image": "...", "addons": [{"addon": "shop--production--main"}], ...}
```

The web app now starts with `DATABASE_URL=postgres://…@…/main` in its
environment, the database is dumped every night at 03:00, and the
database page shows its backups, metrics and a SQL console.

The UI, the API (`/api/addons`), `flotila.yaml` (`addons:`), the CLI
(`flotila addon`) and Terraform (`flotila_addon`) call both "add-ons";
the UI names each by its kind. Older names still read: `databases:`,
`{db: …}` and `{database: …}` in `flotila.yaml`, stored records and the
token scope `db`.

## What you get

```
 app ──DATABASE_URL──► database: primary on a volume on one node
                         ├─ replicas on other nodes  ◄── links with replica
                         ├─ PgBouncer pooler         ◄── links with pooled
                         └─ backup job ──► restic repository ──► second repository
```

- **Backups, restore and clones.** Backups, restore and cloning another
  database's backup live on the database page (API:
  `/api/addons/{id}/backups`, `/restore`), with retention, a second
  repository, pinned snapshots, single tables, dumps and scheduled
  restore drills: [Backups and restore](/guide/database-backups).
- **Recovery and high availability.** Postgres can also be restored to
  any second of its retention: see
  [point-in-time recovery](/guide/database-replicas#point-in-time-recovery),
  and run [replicas](/guide/database-replicas#postgres-replicas) on other
  nodes with [automatic failover](/guide/database-replicas#automatic-failover)
  (also [MySQL and MariaDB](/guide/database-replicas#mysql-and-mariadb-replicas)
  and [MongoDB](/guide/database-replicas#mongodb-replica-sets)).
- **Version changes.** A major version change (`16` → `17`) needs a dump
  and restore, which a [major version upgrade](/guide/database-replicas#major-version-upgrades)
  does into a new database; minor ones are a new image tag, found and
  applied in a window by [minor version updates](/guide/database-replicas#minor-version-updates).
- **Seeing inside.** Slow queries, unused indexes, connections, a SQL
  console with query plans and a schema browser:
  [Insights, console and maintenance](/guide/database-insights).
- **Access.** A user per app with its own rights, temporary logins for
  people, password rotation and masking of personal data in copies:
  [Users, credentials and masking](/guide/database-users).
- **Data from outside.** Data from a database outside flotila comes in by URL: see
  [importing an external database](/guide/database-backups#importing-an-external-database).

## Kinds

| `kind` | default `version` | image | link env |
| --- | --- | --- | --- |
| `postgres` | `17-alpine` | `postgres` ([pgvector, PostGIS or TimescaleDB](/guide/database-engines#extensions-pgvector-postgis-timescaledb) optional) | `DATABASE_URL` (`postgres://`) |
| `mysql` | `8.4` | `mysql` | `DATABASE_URL` (`mysql://`) |
| `mariadb` | `11.4` (LTS) | `mariadb` | `DATABASE_URL` (`mysql://`) |
| `mongodb` | `8.2` | `mongo` | `MONGODB_URL` (`mongodb://…?authSource=admin`) |
| `libsql` | `v0.24.33` | `ghcr.io/tursodatabase/libsql-server` | `LIBSQL_URL` (`http://`) + `LIBSQL_AUTH_TOKEN` |
| `redis` | `7.4-alpine` | `redis` | `REDIS_URL` |
| `valkey` | `9.2-alpine` | `valkey/valkey` | `REDIS_URL` (`redis://`) |
| `clickhouse` | `26.8-alpine` | `clickhouse/clickhouse-server` | `CLICKHOUSE_URL` (`http://`) + `CLICKHOUSE_NATIVE_URL` (`clickhouse://`) |
| `s3` | `v2.6.0` | `dxflrs/garage` | `S3_ENDPOINT` (`http://`) + keys, bucket, region |
| `meilisearch` | `v1.60` | `getmeili/meilisearch` | `MEILI_URL` (`http://`) + `MEILI_MASTER_KEY` |
| `nats` | `2.15-alpine` | `nats` | `NATS_URL` (`nats://`) |
| `rabbitmq` | `4.4-management-alpine` | `rabbitmq` | `RABBITMQ_URL` (`amqp://`) + `RABBITMQ_MANAGEMENT_URL` |
| `qdrant` | `v1.21.0` | `qdrant/qdrant` | `QDRANT_URL` (`http://`) + `QDRANT_API_KEY` |
| `redpanda` | `v26.2.8` | `redpandadata/redpanda` | `KAFKA_BROKERS` (`host:port`) + `KAFKA_USERNAME`, `KAFKA_PASSWORD`, `KAFKA_SASL_MECHANISM` |

Meilisearch, NATS and Redpanda have no backups in flotila (`backup` is refused), so
no restore, clone or drills either. ClickHouse and S3 storage are backed up
like the databases; RabbitMQ backs up its definitions, not its messages;
Qdrant backs up a snapshot of each collection.

### Names


A database's name (the last part of its ID) is lowercase letters, digits
and single dashes, at most 30 characters. It is also the name of the
database created inside the server (in ClickHouse with dashes as
underscores), so a new database cannot take a name its server keeps for
itself; the create answers 422:

| `kind` | reserved names |
| --- | --- |
| `postgres` | `postgres`, `template0`, `template1` |
| `mysql`, `mariadb` | `mysql`, `sys` (and `information_schema`, `performance_schema`) |
| `mongodb` | `admin`, `config`, `local` |
| `clickhouse` | `system`, `information-schema` |

The same check applies to an [upgrade](/guide/database-replicas#major-version-upgrades) or a
[point-in-time restore](/guide/database-replicas#point-in-time-recovery) into a new database. A database created with such a
name before the check keeps working; rename it by cloning its backup into
a database with another name.

## Create a database and link an app

Create a database from the environment's page in the UI, with `PUT
/api/addons/{id}` (the ID is `<project>--<environment>--<name>`), in
[`flotila.yaml`](/guide/as-code) or with Terraform. An app uses it through
a **link** in its `addons`; the link puts the connection into the app's
environment and the app is redeployed with it:

```json
"addons": [
  {"addon": "shop--production--main"},
  {"addon": "shop--production--main", "env": "REPORTS_DATABASE_URL", "replica": true},
  {"addon": "shop--production--cache", "env_parts": {"host": "REDIS_HOST", "password": "REDIS_PASSWORD"}}
]
```

| Link field | What it does |
| --- | --- |
| `addon` | the database's ID |
| `env` | the variable for the URL instead of the kind's default (`DATABASE_URL`, `REDIS_URL`, …); kinds with keys next to the URL name them after it |
| `env_parts` | also the connection's parts, for apps that do not read a URL: `host`, `port`, `hostport`, `user`, `password`, `database` → variable names |
| `replica` | the read-only endpoint of the [replicas](/guide/database-replicas#postgres-replicas) |
| `pooled` | through the [connection pooler](/guide/database-replicas#connection-pooler) |
| `role` | a [user of the app's own](/guide/database-users#users-per-app): `owner`, `readwrite` or `readonly` |

When a database restarts in place it keeps its address, and so do its apps:
they lose the connection for a moment and must reconnect. PostgreSQL,
MySQL, MariaDB, Redis and Valkey keep it too when they get other settings,
move to another server or change the primary ([stable
address](/guide/database-replicas#stable-address)). When the address of
another kind changes, its apps are restarted with the new one, spread over
30 seconds.

### Create and link in one go

The UI links a database from either side, without leaving the form:

- **App form → Add-ons → New add-on**: pick the engine (postgres by
  default), optionally a version, the database's name and the variable.
  On save the database is created first (with daily backups), then the
  app is saved with the link, like `flotila init` does it. If the
  database cannot be created, the app is not saved and the form says why.
  A database that was created stays when the app's save then fails: the
  form shows it as an ordinary link, so saving again does not create it
  twice.
- **Database form → Link to apps**: tick apps of the environment; each
  one gets the link once the database's record exists (it need not run
  yet).
- **Database page → Linked apps → Link an app**: the same picker for a
  database that exists (deployers).

The variable is the kind's default (`DATABASE_URL`, `REDIS_URL`, …); when
the app already uses it for another database, the database's name goes in
front of it (`CACHE_REDIS_URL`). There is no route of its own for this:
the UI reads each app (`GET /api/apps/{id}`) and sends one `PATCH
/api/apps/{id}` with its `addons` list plus the new link and the
app's ETag as `If-Match`, so roles, approvals in protected environments,
freezes, policies and the audit log apply per app as for any other change.
A script does the same:

```sh
etag=$(curl -s -H "Authorization: Bearer $T" "$F/api/apps/shop--production--web" | jq -r .etag)
curl -X PATCH -H "Authorization: Bearer $T" -H "If-Match: $etag" \
  "$F/api/apps/shop--production--web" \
  -d '{"addons": [{"addon":"shop--production--main"},{"addon":"shop--production--cache"}]}'
```

`addons` in a PATCH replaces the whole list, so send the links the app
has too.

The database page opens with a summary of how to connect, which apps
use it, its backups, size and version ([The database
page](/guide/ui#the-database-page)).

Databases are private to the cluster: the edge does not route them. To
reach one from your machine, use `flotila proxy` or
[`flotila addon connect`](/guide/database-users#temporary-credentials) (see
the [CLI](/guide/cli)).

## Connect from a client

**Database page → Connection → Connect…** (also in the page's "⋯" menu)
writes the connection for you, for postgres, MySQL, MariaDB, MongoDB,
Redis and Valkey: a tab per format, each with a copy button.

| Tab | What it gives |
| --- | --- |
| URL | `postgres://…`, `mysql://…`, `mongodb://…?authSource=admin`, `redis://…/0` |
| Client | the `psql`, `mysql`, `mariadb`, `mongosh`, `redis-cli` or `valkey-cli` command; the password goes in `PGPASSWORD`, `MYSQL_PWD` or `REDISCLI_AUTH` (out of the process list, but in your shell history unless it skips lines starting with a space), mongosh asks for it |
| JDBC | URL, user and password (postgres, MySQL, MariaDB) |
| Prisma | `DATABASE_URL` for `.env` and the `datasource` block (not for Redis/Valkey; MongoDB writes need a [replica set](/guide/database-replicas#mongodb-replica-sets)) |
| SQLAlchemy / Django | an engine URL and `DATABASES` (PyMongo, redis-py for the others) |
| Node | `pg`, `mysql2`, `mongodb` or `ioredis` |
| Go | pgx, go-sql-driver/mysql, the mongo driver or go-redis |
| Rails | `config/database.yml` (a Redis URL for Redis and Valkey; none for MongoDB) |

Two switches pick what goes into them:

- **Credentials.** *App's credentials* loads the app's user and password
  (`GET /api/addons/{id}/credentials`: deployers, recorded in the audit log,
  a step-up when the cluster asks for one). For postgres, MySQL and
  MariaDB, *Temporary user* creates your own user for 15 minutes to a day
  (`POST /api/addons/{id}/temp-credentials`, the same as [temporary
  credentials](/guide/database-users#temporary-credentials): readonly, or
  readwrite for the project's admins, and only under just-in-time access
  where the project's access policy asks for it), so a person can connect
  without the app's password. For those three kinds the dialog opens on
  the temporary user for everyone but the project's admins.
- **From my machine** fills in `127.0.0.1` and the kind's usual port,
  with the proxy command to run first. The command pins the port with
  `-p`, so it stops with an error rather than quietly taking another
  port when that one is busy (pick another with `-p` and change the
  strings to match). With the connection pooler ticked (the app's
  credentials only: the pooler knows the app's user alone) it adds
  `-pool` and port 6432. `flotila addon connect` does all of it in one go
  (postgres, MySQL, MariaDB). **Inside the cluster** uses the running
  instance's address. That address changes when the database moves to
  another node; an app should [link](#create-a-database-and-link-an-app)
  the database instead.

Passwords show as `••••••••` until **Reveal**; the copy button always
copies the real text. Nothing is kept in the browser: closing the dialog
forgets the credentials it loaded, and a temporary user's password is not
shown again after that (the user stays until it expires or is revoked
under **Temporary credentials**).

## Where to go next

| Page | Covers |
| --- | --- |
| [Engines and configuration](/guide/database-engines) | Valkey or Redis, MariaDB or MySQL, MongoDB, libSQL, ClickHouse; postgres extensions; configuration parameters |
| [Services](/guide/database-services) | S3 storage with its browser, Meilisearch, NATS, RabbitMQ, Qdrant, Redpanda |
| [Backups and restore](/guide/database-backups) | the backup repository, retention, pins, single tables, dumps, drills, refresh, imports, repository checks |
| [Replicas, recovery and upgrades](/guide/database-replicas) | replicas, promote and failover, the pooler, point-in-time recovery, major and minor versions |
| [Insights, console and maintenance](/guide/database-insights) | insights per engine, the SQL console and explain, the schema browser, postgres maintenance |
| [Users, credentials and masking](/guide/database-users) | users per app and by hand, temporary credentials, password rotation, data masking |

## Moved sections

This page used to hold everything about databases. The sections now live here:

- [Valkey or Redis](/guide/database-engines#valkey-or-redis)
- [MariaDB or MySQL](/guide/database-engines#mariadb-or-mysql)
- [MongoDB](/guide/database-engines#mongodb)
- [libSQL](/guide/database-engines#libsql)
- [ClickHouse](/guide/database-engines#clickhouse)
- [Services: S3 storage, search and messaging](/guide/database-services)
- [Extensions: pgvector, PostGIS, TimescaleDB](/guide/database-engines#extensions-pgvector-postgis-timescaledb)
- [Extensions in the database](/guide/database-engines#extensions-in-the-database)
- [Configuration parameters](/guide/database-engines#configuration-parameters)
- [The backup repository](/guide/database-backups#the-backup-repository)
- [Backup retention and a second repository](/guide/database-backups#backup-retention-and-a-second-repository)
- [Repository checks and key rotation](/guide/database-backups#repository-checks-and-key-rotation)
- [Pinned backups](/guide/database-backups#pinned-backups)
- [Restoring single tables](/guide/database-backups#restoring-single-tables)
- [Restore drills](/guide/database-backups#restore-drills)
- [Refresh from another database](/guide/database-backups#refresh-from-another-database)
- [Importing an external database](/guide/database-backups#importing-an-external-database)
- [Dumps](/guide/database-backups#dumps)
- [Postgres replicas](/guide/database-replicas#postgres-replicas)
- [Automatic failover](/guide/database-replicas#automatic-failover)
- [MySQL and MariaDB replicas](/guide/database-replicas#mysql-and-mariadb-replicas)
- [MongoDB replica sets](/guide/database-replicas#mongodb-replica-sets)
- [Connection pooler](/guide/database-replicas#connection-pooler)
- [Point-in-time recovery](/guide/database-replicas#point-in-time-recovery)
- [Major version upgrades](/guide/database-replicas#major-version-upgrades)
- [Minor version updates](/guide/database-replicas#minor-version-updates)
- [Query insights](/guide/database-insights#query-insights)
- [MySQL and MariaDB insights](/guide/database-insights#mysql-and-mariadb-insights)
- [Redis insights](/guide/database-insights#redis-insights)
- [MongoDB insights](/guide/database-insights#mongodb-insights)
- [SQL console](/guide/database-insights#sql-console)
- [Explain](/guide/database-insights#explain)
- [Saved queries](/guide/database-insights#saved-queries)
- [Schema browser](/guide/database-insights#schema-browser)
- [Maintenance](/guide/database-insights#maintenance)
- [Users per app](/guide/database-users#users-per-app)
- [Users made by hand](/guide/database-users#users-made-by-hand)
- [Temporary credentials](/guide/database-users#temporary-credentials)
- [Password rotation](/guide/database-users#password-rotation)
- [Data masking](/guide/database-users#data-masking)
