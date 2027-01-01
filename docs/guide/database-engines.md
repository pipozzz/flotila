# Engines and configuration

Every [database kind](/guide/databases#kinds) runs its upstream image with
the choices flotila makes for you: a generated password, a volume, a
health check and backups. This page is what differs per engine (Valkey
next to Redis, MariaDB next to MySQL, MongoDB, libSQL, ClickHouse), the
postgres extensions, and the engine settings you can change yourself:

```yaml
# flotila.yaml
environments:
  production:
    addons:
      main:
        kind: postgres
        version: 17-alpine
        extensions: [vector]                   # the pgvector image
        pg_extensions: [pg_trgm, citext]       # created in the database
        params: {max_connections: 200, work_mem: 16MB}
```

| Section | For |
| --- | --- |
| [Valkey or Redis](#valkey-or-redis), [MariaDB or MySQL](#mariadb-or-mysql) | choosing between two engines that speak the same protocol |
| [MongoDB](#mongodb), [libSQL](#libsql), [ClickHouse](#clickhouse) | what those engines get and how they are backed up |
| [Extensions: pgvector, PostGIS, TimescaleDB](#extensions-pgvector-postgis-timescaledb) | a postgres image with one of these extensions |
| [Extensions in the database](#extensions-in-the-database) | contrib extensions created in a postgres database |
| [Configuration parameters](#configuration-parameters) | engine settings (`params`) checked against an allow list |

Object storage, search and messaging (S3, Meilisearch, NATS, RabbitMQ,
Qdrant, Redpanda) have their own page:
[Services](/guide/database-services).

## Valkey or Redis

Both keep all data in memory, so the size of one is its **Memory** and, below
it, the **Data limit** ([`maxmemory`](database-insights.md#memory-limit)). The
volume holds only a copy for a restart; like every add-on's volume it has no
size to set and grows up to the free disk of its machine
([disk usage](volumes.md)).

[Valkey](https://valkey.io) is the open-source fork of Redis 7.2 and
speaks the same protocol, so `kind: valkey` is redis with another image
(`valkey/valkey`, run as `valkey-server`, read with `valkey-cli`). A
linked app gets the same `redis://default:<password>@host:port/0` URL in
`REDIS_URL` (another name with the link's `env`), so apps and Redis
client libraries work unchanged. Everything in these docs about Redis
applies to Valkey too: the password, the append-only file, backups
(an RDB file), restore, clone and drills, [insights](/guide/database-insights#redis-insights) and
the key browser, the console's read commands,
[password rotation](/guide/database-users#password-rotation) and the
[memory limit](/guide/database-insights#memory-limit) (the setting is still called `redis`):

```json
{"kind": "valkey", "memory_mb": 256, "redis": {"maxmemory": "200mb", "maxmemory_policy": "allkeys-lru"}}
```

A backup restores only into a database of its own kind (a Redis backup
into a Redis database). The compose import turns `valkey/valkey` images
into a valkey database.

## MariaDB or MySQL

Both speak the MySQL protocol and get a `mysql://` URL, so apps and drivers
do not tell them apart. They have diverged since MySQL 5.7, though: MySQL 8
dumps use collations (`utf8mb4_0900_ai_ci`) and features MariaDB lacks, and
MariaDB has its own (sequences, system-versioned tables). Pick what the app
documents; a database's kind cannot change later, and a backup restores (or
clones) only into a database of the same kind. Moving between them is a
dump and an import by hand. Backups use `mariadb-dump --single-transaction`.

## MongoDB

The app user `app` is created in the `admin` database (hence
`?authSource=admin` in the URL) and may use any database; the URL names the
database with the flotila database's name, which MongoDB creates on the
first write.

- Backups are `mongodump --archive` of that database. Restore and clone use
  `mongorestore --drop`: each collection in the backup replaces the one of
  the same name (others are left alone), and a clone maps the source
  database's collections into this one. A restore is not one transaction: a
  failure part way leaves the collections restored so far.
- The default is `8.2`: `mongo:8.0` refuses to start on Linux kernels 6.19
  to 7.0.13 ([SERVER-121912](https://jira.mongodb.org/browse/SERVER-121912)),
  which newer distributions ship.
- One server by default. Transactions and change streams need a replica
  set: `"replicas": 2` makes it one, on three nodes
  ([MongoDB replica sets](/guide/database-replicas#mongodb-replica-sets)).

## libSQL

[libSQL](https://github.com/tursodatabase/libsql) server (sqld): SQLite
behind an HTTP API, for apps using a libSQL client (`@libsql/client`,
`libsql` for Rust/Go/Python, Drizzle, Prisma's libSQL adapter). A link
gives the app two variables: `LIBSQL_URL` (`http://<address>`, nothing
secret in it) and `LIBSQL_AUTH_TOKEN`, a token with full access (for a link
with `"env": "DB_URL"` the token is `DB_AUTH_TOKEN`):

```js
import { createClient } from "@libsql/client";
const db = createClient({ url: process.env.LIBSQL_URL, authToken: process.env.LIBSQL_AUTH_TOKEN });
```

- flotila makes an Ed25519 key pair when it creates the database: sqld gets
  the public key and checks tokens with it; the token is stored like a
  password and the private key is not kept.
- Private to the cluster like every database (not routed by the edge): the
  URL is a cluster-internal address. Reach it from outside through an app.
- Backups are a dump made over the HTTP API in one read transaction (sqld's
  own `/dump` silently stops at a table whose name needs quotes). A restore
  drops every table and view and loads the dump in one transaction, so a
  failed restore changes nothing. Text containing a NUL character is cut at
  it, as with SQLite's `quote()`.
- sqld (`libsql-server`) gets few releases now that Turso works on its
  successor; flotila pins `v0.24.33`.

## ClickHouse

[ClickHouse](https://clickhouse.com/) for analytics, over its HTTP
interface: `CLICKHOUSE_URL` is `http://app:<password>@<address>/<database>`.
The database inside ClickHouse is the flotila name with dashes as
underscores (`events-db` → `events_db`; ClickHouse's entrypoint does not
quote names), and `app` may create more. The default memory is 1536 MB:
ClickHouse starts with less but runs out on larger queries.

<div v-pre>

Clients of ClickHouse's native TCP protocol (clickhouse-go, golang-migrate's
`clickhouse` driver, `clickhouse-client`) get `CLICKHOUSE_NATIVE_URL` next
to it: `clickhouse://app:<password>@<address>/<database>`, port 9000 inside
the container, registered as the Consul service `<id>--native`. A link
named otherwise derives it (`OLAP_URL` → `OLAP_NATIVE_URL`); `env_parts`
take `native_hostport` (and `native_url`), references
`${{olap.NATIVE_URL}}` and `${{olap.NATIVE_HOSTPORT}}`, and
`flotila proxy … -native` tunnels it to local port 9000. A ClickHouse
service created before this release gets the port on its next save (an
edit, a restart from the UI, or `PATCH` of any field).

</div>

Backups dump each table over HTTP: its `CREATE` statement and its rows in
ClickHouse's `Native` format, one file per table in the restic snapshot
(unchanged tables are stored once). Views and materialized views keep their
definition; a materialized view without a `TO` table keeps its rows too.
Dictionaries are skipped, and tables of other engines (Kafka, URL,
Distributed and so on) keep only their definition. ClickHouse has no
snapshot across tables, so rows written during the backup may be in one
table and missing from another.

A restore drops the tables of the backup (views first) and creates them
again with their rows; tables that are not in the backup stay. A clone from
another ClickHouse database gets its database name replaced in the
statements (`olap_db.events` → `copy_db.events`). The
[Plausible template](/guide/templates) uses ClickHouse.

## Extensions: pgvector, PostGIS, TimescaleDB

A postgres database can run with one of three extensions (UI: the
database form's Extensions group; API, `flotila.yaml` and Terraform: `extensions`):

| Extension | `extensions` | Image | Postgres |
| --- | --- | --- | --- |
| [pgvector](https://github.com/pgvector/pgvector): embeddings and similarity search | `["vector"]` | `pgvector/pgvector:pg17` (Debian) | 13-18 |
| [PostGIS](https://postgis.net): geographic objects and queries | `["postgis"]` | `postgis/postgis:17-3.6` (Debian) | 13-18 |
| [TimescaleDB](https://docs.timescale.com): hypertables, compression, continuous aggregates | `["timescaledb"]` | `timescale/timescaledb:latest-pg17` (Alpine) | 15-18 |

```
PUT /api/addons/shop--production--main
{"kind": "postgres", "version": "17-alpine", "extensions": ["vector"]}
```

The database then runs the extension's image of the same Postgres major
as `version` and creates the extension on every start, so it is there
for the linked apps:

```sql
-- pgvector
CREATE TABLE items (id bigserial PRIMARY KEY, embedding vector(1536));
CREATE INDEX ON items USING hnsw (embedding vector_cosine_ops);
SELECT id FROM items ORDER BY embedding <=> $1 LIMIT 10;
-- PostGIS
SELECT name FROM shops ORDER BY location <-> ST_MakePoint(17.11, 48.15)::geography LIMIT 5;
-- TimescaleDB
CREATE TABLE metrics (time timestamptz NOT NULL, device int, value double precision);
SELECT create_hypertable('metrics', 'time');
```

- **One extension per database.** Each runs its own image; there is no
  image with two of them yet, so a combination is refused.
- Turning one on for an existing database keeps the data: the database
  restarts on the new image. pgvector's and PostGIS's images are
  Debian-based while the default tags are Alpine, and the two sort text
  differently, so on that first start flotila rebuilds the database's
  indexes once (`REINDEX DATABASE`; tables are locked meanwhile, so a big
  database is briefly slow).
- TimescaleDB is loaded with `shared_preload_libraries` (next to
  `pg_stat_statements` when [query insights](/guide/database-insights#query-insights) are on),
  and its telemetry is off.
- It cannot be turned off or changed (tables may use it); a `PUT` without
  `extensions` keeps it.
- Backups, restore, clones, [replicas](/guide/database-replicas#postgres-replicas),
  [point-in-time recovery](/guide/database-replicas#point-in-time-recovery) and
  [major version upgrades](/guide/database-replicas#major-version-upgrades) work with every
  extension (the target major must be in the extension's range). A
  restore into a TimescaleDB database runs `timescaledb_pre_restore()`
  and `timescaledb_post_restore()` around it, as TimescaleDB requires,
  and the upgrade's row counts leave TimescaleDB's own schemas out (a
  hypertable's count covers its chunks).
- To restore a backup into another database, turn the same extension on
  there first.

## Extensions in the database

Besides the image's extension, a postgres database lists the extensions
created in it (UI: the database form's Extensions group; API, `flotila.yaml` and Terraform:
`pg_extensions`). Names come from an allow list of contrib extensions
every postgres image carries, plus the image's own extension (`vector`,
`postgis` or `timescaledb` when `extensions` has it):

`btree_gin`, `btree_gist`, `citext`, `fuzzystrmatch`, `hstore`,
`intarray`, `ltree`, `pg_stat_statements`, `pg_trgm`, `pgcrypto`,
`tablefunc`, `unaccent`, `uuid-ossp`

```yaml
# flotila.yaml
environments:
  production:
    addons:
      main: {kind: postgres, version: 17-alpine, pg_extensions: [pg_trgm, citext, uuid-ossp]}
```

- They are created with `CREATE EXTENSION IF NOT EXISTS` in the
  database, as its superuser, through exec in the primary; nothing
  restarts. A save of a running database creates them right away (the
  response says `"pg_extensions": "created"`); a database that is still
  starting gets them from the maintenance loop once it runs (`pending`;
  a failed try is retried every minute and shown on the database page).
- **Never dropped automatically.** Tables may use an extension, so one
  taken off the list stays installed and the database page shows it as
  *left installed*. The project's admin drops it there (or
  `DELETE /api/addons/{id}/extensions/{name}`): `DROP EXTENSION` without
  `CASCADE`, refused with what depends on it while a column, index or
  function uses it, and recorded in the audit log.
- The Extensions card on the database page lists the extensions on the
  list and the installed ones with their versions (and the image's
  newer version when there is one), from `GET /api/addons/{id}/extensions`.
- A `PUT` without `pg_extensions` keeps the list; `[]` empties it (and
  drops nothing). Clones, point-in-time restores, upgrades and
  environment copies take the list along; backups carry the extensions
  anyway (`pg_dump` records `CREATE EXTENSION`).
- Only names from the allow list are accepted, so a name is never more
  than a constant identifier in SQL. Extensions that need a preloaded
  library or another image (pg_cron, …) are not on it.

## Configuration parameters

Postgres, MySQL, MariaDB, MongoDB, Redis and Valkey databases take engine
settings from an allow list per kind (UI: Configuration parameters in the
database form's Configuration and insights group; API, `flotila.yaml` and Terraform: `params`):

```yaml
# flotila.yaml
environments:
  production:
    addons:
      main:
        kind: postgres
        memory_mb: 2048
        params: {max_connections: 200, shared_buffers: 512MB, work_mem: 16MB, statement_timeout: 30s}
      cache:
        kind: redis
        params: {maxclients: 2000, notify-keyspace-events: Ex}
```

- They go onto the server's command line after the options flotila sets
  itself: postgres `-c name=value`, MySQL and MariaDB `--name=value`,
  MongoDB `--name=value` for its options (`wiredTigerCacheSizeGB`,
  `maxConns`) and `--setParameter name=value` for server parameters,
  Redis and Valkey `--name value`. Replica members (and their start
  scripts) get the same ones. **Changing one restarts the database**
  (a few seconds without connections); the form says so and
  `flotila plan` adds a note to the change.
- Values are checked by type: integers and decimals with a range, sizes
  (postgres `kB`/`MB`/`GB`/`TB`, MySQL and MariaDB `K`/`M`/`G`, redis's
  notation), durations (postgres `ms`/`s`/`min`/`h`/`d`; a bare number is
  the parameter's own unit), booleans (`on`/`off`, `true`/`false`,
  `yes`/`no`, stored the way the engine writes them) and enums. Names
  match without case and with `-` or `_`; they are stored the way the
  allow list spells them. A cache that must fit in the container
  (`shared_buffers`, `innodb_buffer_pool_size`, `wiredTigerCacheSizeGB`)
  must stay below `memory_mb`; postgres's `max_connections` also bounds
  the pooler's `pool_size` (at most `max_connections` less 20).
- **Parameters flotila manages are refused** with the setting to use
  instead: `shared_preload_libraries`, `track_io_timing` and
  `pg_stat_statements.*` (insights and the extension), MySQL/MariaDB
  `performance_schema` (insights), redis `maxmemory` and
  `maxmemory-policy` (`redis`), MongoDB `slowms`/`profile`
  (`profile.slowms`), and replication, WAL archiving, ports, data
  directories and passwords.
- The database page's Configuration parameters card shows the ones set
  next to the value the running server reports, the managed ones flotila
  sets, and the rest of the allow list with current values, from
  `GET /api/addons/{id}/params` (read through exec: `pg_settings`,
  `SHOW GLOBAL VARIABLES`, `getParameter` and `serverStatus`,
  `CONFIG GET`). `GET /api/addon-params/{kind}` lists a kind's allow list.
- A `PUT` without `params` removes them (like `redis` and `profile`).
  Point-in-time restores, upgrades, environment copies and restore
  drills take them along.

Postgres's list: `max_connections`, `shared_buffers`,
`effective_cache_size`, `work_mem`, `maintenance_work_mem`,
`temp_buffers`, `wal_buffers`, `max_wal_size`, `min_wal_size`,
`checkpoint_timeout`, `checkpoint_completion_target`,
`statement_timeout`, `lock_timeout`,
`idle_in_transaction_session_timeout`, `idle_session_timeout` (14+),
`deadlock_timeout`, `log_min_duration_statement`, `log_statement`,
`log_connections`, `log_disconnections`, `log_lock_waits`,
`random_page_cost`, `seq_page_cost`, `effective_io_concurrency`,
`default_statistics_target`, `max_worker_processes`,
`max_parallel_workers`, `max_parallel_workers_per_gather`,
`max_parallel_maintenance_workers`, `max_locks_per_transaction`,
`max_prepared_transactions`, `autovacuum`, `autovacuum_max_workers`,
`autovacuum_naptime`, `autovacuum_vacuum_scale_factor`,
`autovacuum_analyze_scale_factor`, `autovacuum_vacuum_cost_limit`,
`jit`, `synchronous_commit`, `tcp_keepalives_idle`.

MySQL and MariaDB: `max_connections`, `innodb_buffer_pool_size`,
`innodb_log_buffer_size`, `innodb_flush_log_at_trx_commit`,
`innodb_io_capacity`, `innodb_lock_wait_timeout`, `lock_wait_timeout`,
`wait_timeout`, `interactive_timeout`, `max_allowed_packet`,
`tmp_table_size`, `max_heap_table_size`, `sort_buffer_size`,
`join_buffer_size`, `table_open_cache`, `thread_cache_size`,
`long_query_time`, `slow_query_log`, `transaction_isolation`,
`sync_binlog`, `group_concat_max_len`; MySQL also `max_execution_time`,
MariaDB `max_statement_time` and `innodb_log_file_size`.

MongoDB: `wiredTigerCacheSizeGB`, `maxConns`, `cursorTimeoutMillis`,
`transactionLifetimeLimitSeconds`,
`maxTransactionLockRequestTimeoutMillis`, `notablescan`,
`ttlMonitorSleepSecs`, `maxIndexBuildMemoryUsageMegabytes`, `logLevel`,
`diagnosticDataCollectionEnabled`.

Redis and Valkey: `maxclients`, `timeout`, `tcp-keepalive`,
`maxmemory-samples`, `appendfsync`, `lazyfree-lazy-eviction`,
`lazyfree-lazy-expire`, `lazyfree-lazy-server-del`,
`lazyfree-lazy-user-del`, `slowlog-log-slower-than`, `slowlog-max-len`,
`latency-monitor-threshold`, `hz`, `notify-keyspace-events`.
