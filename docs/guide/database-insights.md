# Insights, console and maintenance

When an app gets slow, the answer is usually in the database. The
**Insights** tab of a postgres, MySQL, MariaDB, Redis, Valkey or MongoDB
database shows what it spends its time on, which tables and indexes are
large or unused, and who is connected; the **Console** runs a query or
explains its plan; the **Schema** tab browses tables; postgres gets
vacuum and bloat numbers with a button to fix them. Everything runs
through exec in the database's own container, so nothing is exposed on
the network:

```sh
flotila addon query shop/production/main "SELECT id, email FROM users LIMIT 5"
flotila addon query shop/production/main -explain analyze - < slow.sql
flotila addon schema shop/production/main orders            # columns, indexes, foreign keys
```

| Section | For |
| --- | --- |
| [Query insights](#query-insights) | postgres: slowest and most frequent queries, largest tables, unused indexes, connections |
| [Index advice](#index-advice) | postgres: indexes the heaviest queries could use |
| [MySQL and MariaDB insights](#mysql-and-mariadb-insights) | statement digests, tables, unused and redundant indexes, processes |
| [Redis insights](#redis-insights) | memory, hit rate, clients, slow log, the [key browser](#key-browser) and the [memory limit](#memory-limit) |
| [MongoDB insights](#mongodb-insights) | server status, collections and indexes, operations, slow queries |
| [SQL console](#sql-console) | one statement, read-only by default, its [plan](#explain) and [saved queries](#saved-queries) |
| [Schema browser](#schema-browser) | schemas, tables, columns, indexes and foreign keys |
| [Maintenance](#maintenance) | postgres dead rows, bloat, VACUUM/ANALYZE/REINDEX and the wraparound alert |

Connections, long transactions and replication lag raise alerts through
[database health](/guide/notifications#database-health).

## Query insights

A Postgres database's **Insights** tab shows what it spends its time on (choose
the **Database** when apps have [their own](/guide/database-users#a-database-per-app)
inside the add-on):

- **Queries**: the slowest (mean time), the most frequent (calls) and the
  ones that take the most time in total, from
  [`pg_stat_statements`](https://www.postgresql.org/docs/current/pgstatstatements.html).
  Texts are normalized: literal values appear as `$1`, `$2`. **Reset
  statistics** starts over (after an index or a query change).
- **Largest tables** with their data and index size, and **unused indexes**
  (never scanned, not a primary key or unique): they cost space and slow
  down writes.
- **Connections** of the apps with their state and current query. An admin
  can cancel a query (the connection stays) or terminate a connection
  (its transaction is rolled back).

New databases have the statistics on (`"insights": true`): postgres starts
with `shared_preload_libraries=pg_stat_statements` and
`track_io_timing=on`, which costs a little CPU per query. Databases from
before get them by turning on **Query insights** in their settings; that
restarts postgres. Tables, indexes and connections work either way.

The data is read with `psql` in the primary's task (the platform's
superuser), so nothing extra listens or runs next to the database. Seeing
the tab needs the deployer role in the project.

Connections in use, the oldest open transaction and the replicas' lag are
also measured every minute for alerts (`db_connections`,
`db_long_transaction`, `db_replication_lag`) and shown in the **Health**
card on the database's overview: see
[Database health](/guide/notifications#database-health).

## Index advice

Under the query insights, the **Index advice** card suggests indexes
that the heaviest queries are missing. flotila takes the 15 statements of
`pg_stat_statements` with the most total time, asks postgres for their
plans (`EXPLAIN`, never `ANALYZE`: nothing runs; as the console's
read-only role in a read-only transaction; `SELECT` and `WITH` only) and
looks for sequential scans with a filter:

- Columns compared with a value by `=` (or `= ANY`) come first, then one
  column compared by `<`, `>`, `<=` or `>=`; at most three columns.
- Tables under 1,000 rows and scans expected to return more than a fifth
  of the table are left out: reading the table is as fast there.
- A suggestion an existing btree index already starts with is dropped
  (partial and expression indexes do not count).

Each suggestion shows the table, the columns, the
`CREATE INDEX CONCURRENTLY IF NOT EXISTS …` statement to copy, why (the
scan seen, the table's sequential scans since postgres's table statistics
were last reset)
and the queries it would help, the ones taking the most time first.
Below them, the tables that sequential scans read the most rows from.

The project's admin can press **Create index** on a suggestion: flotila
checks the table and columns in the catalog again and runs its own
`CREATE INDEX CONCURRENTLY IF NOT EXISTS` statement for them as the
superuser, like a write from the [SQL console](#sql-console): the
project's terminal policy (a reason, an approval) applies and the
statement goes into the audit log. Nothing the browser sends becomes
SQL. The button waits up to 30 seconds; a larger table keeps building in
the database after that (its session shows under the connections), so
**Check again** later. A build that failed leaves an invalid index
behind: drop it with `DROP INDEX CONCURRENTLY` before trying again.
Partitioned tables are refused: create their indexes from your
migrations.

It is a heuristic: check the plan with [Explain](#explain) after creating
an index, and **Reset statistics** (the query statistics) to see the
queries' new times. `CREATE INDEX
CONCURRENTLY` does not block writes but cannot run inside a transaction,
so keep it in your migrations too (`flotila addon connect` runs it by hand),
or the next environment built from them lacks the index.

Normalized statements have parameters (`$1`) instead of values; postgres 16
and newer plan them with `GENERIC_PLAN`, older versions skip them. The
statistics need **Query insights** on. The API is
`GET /api/addons/{id}/insights/indexes/advice` (deployer) and
`POST /api/addons/{id}/insights/indexes/advice/create` (admin).

## MySQL and MariaDB insights

A MySQL or MariaDB database's **Insights** tab shows:

- **Statements**: the slowest (mean time), the most frequent (calls) and
  the ones that take the most time in total, from performance_schema's
  statement digests (`events_statements_summary_by_digest`), with the rows
  sent and the rows examined: far more rows examined than sent usually
  means a missing index. Texts are normalized: literal values appear as
  `?`. **Reset statistics** empties the digests (`TRUNCATE`).
- **Largest tables** with their engine, estimated rows, data and index
  size (`information_schema.TABLES`).
- **Unused indexes**: not used since the server started, according to
  performance_schema's index statistics (like the sys schema's
  `schema_unused_indexes`); primary keys and unique indexes are left out.
  Right after a restart every index looks unused: judge after a normal
  day of traffic.
- **Redundant indexes**: an index whose columns lead another index of the
  same table (or the same columns twice), with the `ALTER TABLE … DROP
  INDEX` to copy. A unique index is kept when the longer one is not
  unique, since it enforces a constraint. Worked out from
  `information_schema.STATISTICS`, so MySQL and MariaDB answer alike
  without the sys schema.
- **Connections** from the process list with their command, time and
  statement. An admin can kill the statement (`KILL QUERY`) or the
  connection (`KILL CONNECTION`); both are in the audit log.

Statement statistics and unused indexes need performance_schema. MySQL
has it on by default; `"insights": false` turns it off
(`--performance-schema=OFF`). MariaDB has it off by default because it
takes memory (plan about 100 MB more); turning on **Query insights**
(`"insights": true`) starts MariaDB with `--performance-schema=ON`.
Changing it restarts the database. Without it the tab still shows the
tables, redundant indexes and connections.

The data is read with the `mysql` or `mariadb` client as root in the
primary's task, like the Postgres insights; seeing the tab needs the
deployer role in the project.

## Redis insights

A Redis (or [Valkey](/guide/database-engines#valkey-or-redis)) database's **Insights** tab shows how it is doing:

- **Memory**: used memory against `maxmemory` (with the eviction policy),
  the peak, the resident size and the fragmentation ratio, and how many
  keys were evicted.
- **Traffic**: the hit rate (hits against misses of key lookups),
  operations per second, clients (blocked and rejected ones too) and
  expired keys.
- **Persistence**: whether the append-only file is written without
  errors, the last snapshot and the changes since.
- **Key space** per database number (keys, keys with a TTL, the average
  TTL), and a **Scan** for the biggest keys of one database: `SCAN` with
  `MEMORY USAGE … SAMPLES 0` for each key, in batches of 500 in a Lua
  script, so redis is busy for a moment per batch rather than once for
  the whole scan. The scan stops after 2 seconds or 20,000 keys and says
  so: on a big database the list is a sample, and a bigger key may exist.
- **Slow log**: the commands that took longer than
  `slowlog-log-slower-than` (10 ms by default), newest first (Redis 7 and
  newer).
- **Clients** with their address, name, last command and idle time. An
  admin can kill one (`CLIENT KILL ID`); apps usually reconnect.

**Reset statistics** runs `CONFIG RESETSTAT` and `SLOWLOG RESET`. The tab
reads with `redis-cli` (Valkey: `valkey-cli`) in the database's task, with the stored password
(the current one after a [rotation](/guide/database-users#password-rotation)), and needs the
deployer role in the project.

### Key browser

The **Keys** card on the same tab browses one database number by a
pattern (`user:*`, `session:??`, `[ab]*`: redis's glob syntax). Each page
is a `SCAN … MATCH` in a Lua script that also reads every key's type, TTL
and `MEMORY USAGE` (sampled for big collections), run in steps until
about 100 keys match, the scan is through, or 2 seconds passed; **Load
more** continues from the returned cursor. A sparse pattern on a big
database can return a short or empty page before the end: the cursor
tells whether more of the key space is left.

Opening a key shows a preview: a string's first 1 KiB, or the first 50
items of a list, set, hash (field and value), sorted set (member and
score) or stream (entry ID and fields), each cut at 1 KiB, with the full
size or item count. Other types (from modules) show only the type, TTL
and memory.

Key names and values are binary-safe in redis. Text that is not UTF-8 is
shown with escapes (`img\xff\xd8`) and marked **binary**; the API also
returns each key's exact bytes as `key_hex`, which the other key routes
accept, so such a key can still be opened, changed or deleted.

The project's admin can set a key's TTL (in seconds), **Persist** it
(remove the TTL) or **Delete** it (`UNLINK`); each change is in the audit
log with the key and the database number. Browsing and previews need the
deployer role, like the rest of the tab, and show values: grant it with
that in mind.

### Memory limit

A redis may hold data up to 60 % of its memory (`memory_mb`), or 50 % with a
policy that evicts keys, so that a full one refuses writes or evicts instead
of being killed. The rest is for redis itself and for the copies a background
save makes of what changes meanwhile; under very heavy writes of large values
give it more memory or a lower limit. (One made before v0.118.0 gets
this limit when its settings are saved the next time.) Set another limit and what it does when the
data reaches it right under the memory in the add-on's form (*change* next to
the size on its page), with `flotila addon scale DB -max-memory 200mb -policy
allkeys-lru`, or in the API:

```json
{"kind": "redis", "memory_mb": 256, "redis": {"maxmemory": "200mb", "maxmemory_policy": "allkeys-lru"}}
```

`maxmemory` is in redis's notation (bytes, or a number with `k`, `kb`,
`m`, `mb`, `g`, `gb`; `k` is 1000 and `kb` 1024) and at most `memory_mb`.
`maxmemory_policy` is one of `noeviction` (redis's default: writes
fail when full), `allkeys-lru`, `allkeys-lfu`, `allkeys-random`,
`volatile-lru`, `volatile-lfu`, `volatile-random` or `volatile-ttl`; for
a cache, an `allkeys-` policy. Both go onto `redis-server`'s command line,
so a change restarts redis (it reloads its data from the append-only
file).

## MongoDB insights

A MongoDB database's **Insights** tab shows:

- **Server**: from `serverStatus`, the connections (current, active,
  free, created since the start), the operations since the start
  (insert, query, update, delete, getmore, command) and the resident and
  virtual memory.
- **WiredTiger cache**: how much of the cache is used and dirty, and the
  bytes read into it and written from it since the start. A fast-growing
  "read in" means the working set does not fit in the cache: more
  `memory_mb` helps.
- **Slow operations** from the profiler: the slowest operations recorded
  in each database's `system.profile` (the 30 slowest over all
  databases), with the documents examined against returned and the plan.
  `COLLSCAN` and far more documents examined than returned usually mean a
  missing index. **Clear profiler** empties `system.profile`.
- **Collections** of every database but `admin`, `config` and `local`
  (up to 200), with their documents, data size (uncompressed), size on
  disk and index size (`$collStats`). Click a collection for its indexes
  with their size and how often each was used since the server started
  (`$indexStats`); an index never used is marked (judge after a normal
  day of traffic).
- **Current operations**: the client operations in progress
  (`$currentOp`, without MongoDB's own and drivers' monitoring), with
  their client, app name, namespace, command and running time. An admin
  can kill one (`killOp`); the client gets an error and its connection
  stays open. Kills are in the audit log.

The profiler is off by default. Turn it on with a slow operation
threshold in the database's settings, or in the API:

```json
{"kind": "mongodb", "profile": {"slowms": 100}}
```

`slowms` is 1 to 60000 milliseconds. flotila starts `mongod` with
`--profile=1 --slowms=<n>`, which applies to every database of the
server; each database keeps the latest profiled operations in a 1 MB
capped `system.profile` collection. Profiling costs a write per slow
operation, so keep the threshold above what normal operations take.
Changing it restarts the database; without `profile` the database runs
exactly as before.

The data is read with `mongosh` in the database's task as the platform's
root user (the password from the environment, not the command line);
seeing the tab needs the deployer role in the project.

## SQL console

A Postgres, MySQL, MariaDB, Redis or Valkey database's **Console** tab runs a
statement (Redis: a command) in the primary and shows the result as a
table, without a local client or a tunnel (for those,
[`flotila proxy`](/guide/cli)). Results stop at 1000 rows and a query at
30 seconds; **Copy CSV** copies the table.

Queries are **read-only** by default, and not by guessing from the text:

- Postgres runs them as the role `flotila_console`, which can read every
  table (`pg_read_all_data` from Postgres 14, `SELECT` on the `public`
  schema before) in a read-only transaction.
- MySQL and MariaDB run them as the user `flotila_console@localhost`
  with `SELECT` and `SHOW VIEW` only, its password new on each query.
- Redis allows only commands that read (`GET`, `HGETALL`, `SCAN`, `TTL`,
  `INFO` and the like).

An admin of the project can tick **Allow writes**: the query then runs
as the database's superuser (Redis: any command). Every query, read or
write, is in the audit log with its text.

The console sends SQL to the server only: the clients' own commands are
refused in both modes (422), so it never opens a shell in the database's
container (that is the [terminal](/guide/terminal-recording)'s, for the
project's admins and recorded where required). Postgres: a statement
that starts with a backslash (`\d`, `\!`); MySQL and MariaDB: `\!`,
`\P`, `\T` and lines starting with `system`, `pager` or `tee` (the
client also runs with `--binary-mode`, which turns its commands off). The tab needs the deployer
role in the project.

```sh
curl -X POST https://admin.example.com/api/addons/shop--production--main/query \
  -H "Authorization: Bearer $FLOTILA_TOKEN" \
  -d '{"sql":"SELECT id, email FROM users ORDER BY id DESC LIMIT 5"}'
```

From the command line: `flotila addon query shop/production/main "SELECT …"`
([CLI](/guide/cli#sql-console-and-explain)).

### Explain

**Explain** in the console shows how the database would run the
statement, without running it: Postgres `EXPLAIN (FORMAT JSON)`, MySQL
and MariaDB `EXPLAIN FORMAT=JSON`. **Explain analyze** (Postgres and
MariaDB; MySQL's `EXPLAIN ANALYZE` prints only text) runs it and
measures each step: Postgres `EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)`,
MariaDB `ANALYZE FORMAT=JSON`.

The plan is a tree, the same for every engine: each node's type (Seq
Scan, Hash Join, Index range scan…), table and index, the planner's
estimated rows and cost, and after analyze the actual rows per loop,
the loops and the time. **Share** is a node's own part of the whole (its
time without its children's, or its cost without analyze); the most
expensive nodes (up to three with at least 20%) are highlighted. A
node's row opens the engine's other fields (filters, sort keys, buffers),
and **Raw JSON** shows the engine's own output.

Hints point at what usually helps:

- a sequential (full table) scan that reads 10,000 rows or more to
  filter them: an index on the filtered columns;
- estimated rows 10× off the actual ones (analyze): stale statistics
  (`ANALYZE` the table) or correlated conditions;
- a filesort or a temporary table (MySQL, MariaDB), a sort that spilled
  to disk (Postgres).

Analyze **executes the statement**, always in a transaction that is
rolled back. It runs as the console's read-only role, so a statement
that writes (`INSERT`, `UPDATE`, `DELETE`, a data-changing `WITH`,
`SELECT … FOR UPDATE`) is refused unless **Allow writes** is ticked
(the project's admin); then it runs as the superuser and is rolled back
too. Rolling back undoes table changes, not everything: sequences
advance, and MariaDB tables that are not transactional (MyISAM) keep
the changes. Explain takes exactly one statement, without `EXPLAIN`;
it is in the audit log with its text like every query.

```sh
flotila addon query shop/production/main -explain analyze \
  "SELECT * FROM orders WHERE status = 'open' ORDER BY created_at DESC LIMIT 50"
```

```sh
curl -X POST https://admin.example.com/api/addons/shop--production--main/query \
  -H "Authorization: Bearer $FLOTILA_TOKEN" \
  -d '{"sql":"SELECT * FROM orders WHERE status = '"'"'open'"'"'","explain":"plan"}'
```

AI agents get the same through the [MCP tool](/guide/mcp) `addon_explain`
(read-only).

### Saved queries

The console's **Saved queries** sidebar keeps the diagnostic queries that
would otherwise be typed again and again. Each has a name, a description,
the statement (Redis: the command), whether it writes, and parameters.

- **Mine** are the user's own, for this database or for every database of
  its kind they can open.
- **Shared** ones are kept with the project for everyone who sees it, for
  this database or every database of the kind in the project; saving and
  deleting them needs the deployer role in the project.
- **Built-in** ones come with flotila, read-only, per kind:

| Kind | Built-in queries |
| --- | --- |
| Postgres | largest tables, blocking locks, slow queries (`pg_stat_statements`, with [query insights](#query-insights) on), long-running statements, replication status, index usage |
| MySQL | largest tables, index usage, blocking locks (InnoDB lock waits), replication position (GTID); slow queries are on the [Insights](#mysql-and-mariadb-insights) tab |
| MariaDB | largest tables, slow queries, index usage (these two need `performance_schema`: [insights](#mysql-and-mariadb-insights) on), replication position (GTID) |
| Redis, Valkey | memory, replication status, key space, clients, stats, memory and TTL of a key |

For MySQL and MariaDB the read-only console user may also read the
`performance_schema` tables these use (index use, MySQL's lock waits and
MariaDB's statement digests, which hold no literals), never the ones with
statement texts (MySQL's digests keep a sample statement with its
literals, so its read-only user does not read them). A saved query runs
with the servers' default quoting (Postgres `standard_conforming_strings`
on; MySQL and MariaDB without `NO_BACKSLASH_ESCAPES` and `ANSI_QUOTES`),
so parameters are found and bound the way the server reads the text.
Explain takes the text: **Edit as new** copies it into the editor.

A query runs through the console like a typed one: as the read-only role
unless it is saved as one that writes, which only the project's admins
can save and run (with the [session gate](/guide/terminal-recording) of
console writes). The audit log has the text that ran with the query's
name. Results download as CSV with **Download CSV**.

**Parameters** are `:name` in the text (not inside strings, quoted names
or comments; `::int` casts and keys like `user:42` are left alone), each
declared with a type: `int`, `float`, `bool` or `string`, and an optional
default. A value is never pasted in as text: it must parse as its type
and goes in as a literal of the database's language (numbers printed
again, negative ones in parentheses; booleans `TRUE`/`FALSE`; strings
quoted with their quotes and backslashes escaped, Postgres `E'…'`, MySQL
and MariaDB `'…'`, Redis a quoted word), so it cannot become part of the
statement. A parameter stands for a value, not for a table or column name.

```sh
curl -X POST https://admin.example.com/api/addons/shop--production--main/query \
  -H "Authorization: Bearer $FLOTILA_TOKEN" \
  -d '{"saved":"Largest tables","params":{"limit":5}}'
```

From the command line: `flotila addon query shop/production/main -saved
"Largest tables" -p limit=5` (`-list` lists them). Saved queries live in
`flotila/sql-queries/<project>` (shared) and
`flotila/sql-queries/user/<name>` (own), at most 50 in each.

## Schema browser

A Postgres, MySQL or MariaDB database's **Schema** tab lists its tables
and views with the planner's row estimate and their size (with indexes
and TOAST), and shows one table's columns (type, nullability, default,
primary key, identity or auto-increment, comments), indexes (columns,
method, unique, a partial index's condition, size), foreign keys to
other tables and from them (**Referenced by**, a click away), check
constraints and a view's definition.

Postgres shows every schema but its own (`pg_catalog`,
`information_schema`, TOAST); partitions are folded into their
partitioned table, whose rows and size are the partitions' sum. MySQL and
MariaDB show the database itself. The list comes a page of 200 at a time
(**Load more**) and the search box filters by a part of the name, so a
database with thousands of tables stays quick.

Everything is read from the catalogs (`pg_catalog`,
`information_schema`) in the primary through the same exec as the
[insights](#query-insights), with a time limit (Postgres: in a read-only
transaction): nothing in the database changes, and no table's rows are
read.
Row counts are estimates (`reltuples`, `TABLE_ROWS`): a table Postgres has
never analyzed shows `—`. The tab needs the deployer role in the project.

From the command line ([`flotila addon schema`](/guide/cli#database-schema)):

```sh
flotila addon schema shop/production/main                  # tables and views
flotila addon schema shop/production/main -q order         # names containing "order"
flotila addon schema shop/production/main billing.invoices # one table
```

Or through the API:

```sh
curl -H "Authorization: Bearer $FLOTILA_TOKEN" \
  "https://admin.example.com/api/addons/shop--production--main/schema/table?schema=public&name=orders"
```

## Maintenance

Below the query insights, a Postgres database's **Insights** tab shows
whether autovacuum keeps up:

- **Transaction ID age**: how old the oldest unfrozen transaction ID of
  the postgres server is, against the 2^31 at which postgres stops
  accepting writes (wraparound). Autovacuum freezes old rows long before
  (at `autovacuum_freeze_max_age`, 200 million by default); an age that
  keeps growing means something holds it back: autovacuum turned off for a
  table, a transaction left open for days, or a vacuum that never finishes.
- **Tables**, by dead rows: live and dead rows, when they were last
  vacuumed and analyzed (manually or by autovacuum), the rows changed since
  the last analyze, each table's transaction ID age, and whether autovacuum
  is turned off for it.
- **Bloat**, of tables and btree indexes. It is an **estimate**: the size
  the live rows would take at the relation's fill factor, computed from the
  columns' average widths in the planner's statistics (in the style of the
  [pgsql-bloat-estimation](https://github.com/ioguix/pgsql-bloat-estimation)
  queries; no extension is needed), against the size on disk. A table
  never analyzed, an expression index or a non-btree index has none (`—`).
  VACUUM makes the space reusable by new rows; only `VACUUM FULL` or a
  rewrite returns it to the disk, and REINDEX does for an index.
- **Runs**: the last 20 maintenance runs with who started them, how long
  they took and the error of a failed one.

A project's admin can start, from the same tab or the API:

| Action | Runs | Locks |
| --- | --- | --- |
| Vacuum (a table, or the whole database) | `VACUUM (ANALYZE)` | none that blocks reads or writes |
| Analyze (a table, or the whole database) | `ANALYZE` | none that blocks reads or writes |
| Reindex (an index) | `REINDEX INDEX CONCURRENTLY` | none that blocks reads or writes; needs room for a copy of the index |

```sh
curl -X POST https://admin.example.com/api/addons/shop--production--main/maintenance \
  -H "Authorization: Bearer $FLOTILA_TOKEN" \
  -d '{"action":"vacuum","table":"orders"}'      # "schema" defaults to public
curl -X POST https://admin.example.com/api/addons/shop--production--main/maintenance \
  -H "Authorization: Bearer $FLOTILA_TOKEN" \
  -d '{"action":"reindex","index":"orders_created_at_idx"}'
```

A run goes on in the background (the request answers 202 at once) for up
to 2 hours (`statement_timeout`); the tab shows its progress from
`pg_stat_progress_vacuum` and `pg_stat_progress_create_index`. One run at
a time per database: another one is refused with 409 until it ends. The
statement is in the audit log. A `REINDEX CONCURRENTLY` that fails can
leave an invalid index named `…_ccnew`; the indexes list marks it
**invalid**, drop it (in the [SQL console](#sql-console) as an admin) or
reindex again.

### Scheduled maintenance

Autovacuum is usually enough. For tables it cannot keep up with (bulk
deletes, a large table whose autovacuum is throttled), a database can run
a `VACUUM (ANALYZE)` of the whole database on a schedule:

```json
{"kind": "postgres", "maintenance": {"schedule": "0 3 * * 0"}}
```

The schedule is a cron expression in UTC, at most once an hour. It runs
like the manual runs, recorded in the same list as `scheduled`; a failed
one sends `db_maintenance_failed` to [notifications](/guide/notifications)
(on by default). A run still going at the next scheduled time makes that
one wait. A schedule set or changed starts from that moment: its first run
is the next time it names. In `flotila.yaml` and Terraform
(`flotila_addon.maintenance`) as well.

### Wraparound alert

The control plane measures each Postgres database's transaction ID age
every 10 minutes (through exec, like the rest). The `db_wraparound`
[alert](/guide/notifications#alerts) fires at 50% of the way to
wraparound by default (a rule can change the threshold or the scope), and
the [health check](/guide/cluster#health-checks) *Transaction ID
wraparound* warns at 50% and fails at 75%. Vacuum the tables with the
largest XID age; when it does not go down, look for long-running
transactions in the [connections](#query-insights) and for abandoned
replication slots.

Everything runs as the platform's superuser through `psql` in the
primary's task: nothing extra listens or runs next to the database.
Records are kept in `flotila/db-maintenance/<db>`.
