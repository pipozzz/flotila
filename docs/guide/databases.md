# Databases

A database is one instance of postgres, mysql, mariadb, mongodb, libsql,
redis, valkey or clickhouse on a persistent volume, in one environment. The same
model runs [services](#services-s3-storage-search-and-messaging): S3 object
storage, Meilisearch, NATS, RabbitMQ, Qdrant and Redpanda. flotila generates the password, and apps
that link to it get the connection URL (`DATABASE_URL`, `REDIS_URL`) and,
optionally, its parts:

```
PUT /api/dbs/shop--production--main
{"kind": "postgres", "version": "17-alpine", "memory_mb": 1024,
 "backup": {"schedule": "0 3 * * *", "keep_daily": 14}}

PUT /api/apps/shop--production--web
{"image": "...", "databases": [{"db": "shop--production--main"}], ...}
```

Backups, restore and cloning another database's backup live on the database
page (API: `/api/dbs/{id}/backups`, `/restore`). Postgres can also be
restored to any second of its retention: see
[point-in-time recovery](#point-in-time-recovery), and run
[replicas](#postgres-replicas) on other nodes (also MySQL and MariaDB:
[their replicas](#mysql-and-mariadb-replicas)). A major version change
(`16` → `17`) needs a dump and restore; minor ones are a new image tag.
Data from a database outside flotila comes in by URL: see
[importing an external database](#importing-an-external-database).

| `kind` | default `version` | image | link env |
| --- | --- | --- | --- |
| `postgres` | `17-alpine` | `postgres` ([pgvector, PostGIS or TimescaleDB](#extensions-pgvector-postgis-timescaledb) optional) | `DATABASE_URL` (`postgres://`) |
| `mysql` | `8.4` | `mysql` | `DATABASE_URL` (`mysql://`) |
| `mariadb` | `11.4` (LTS) | `mariadb` | `DATABASE_URL` (`mysql://`) |
| `mongodb` | `8.2` | `mongo` | `MONGODB_URL` (`mongodb://…?authSource=admin`) |
| `libsql` | `v0.24.33` | `ghcr.io/tursodatabase/libsql-server` | `LIBSQL_URL` (`http://`) + `LIBSQL_AUTH_TOKEN` |
| `redis` | `7.4-alpine` | `redis` | `REDIS_URL` |
| `valkey` | `9.2-alpine` | `valkey/valkey` | `REDIS_URL` (`redis://`) |
| `clickhouse` | `26.8-alpine` | `clickhouse/clickhouse-server` | `CLICKHOUSE_URL` (`http://`) |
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

The same check applies to an [upgrade](#major-version-upgrades) or a
[point-in-time restore](#point-in-time-recovery) into a new database. A database created with such a
name before the check keeps working; rename it by cloning its backup into
a database with another name.

## Valkey or Redis

[Valkey](https://valkey.io) is the open-source fork of Redis 7.2 and
speaks the same protocol, so `kind: valkey` is redis with another image
(`valkey/valkey`, run as `valkey-server`, read with `valkey-cli`). A
linked app gets the same `redis://default:<password>@host:port/0` URL in
`REDIS_URL` (another name with the link's `env`), so apps and Redis
client libraries work unchanged. Everything on this page about Redis
applies to Valkey too: the password, the append-only file, backups
(an RDB file), restore, clone and drills, [insights](#redis-insights) and
the key browser, the console's read commands,
[password rotation](#password-rotation) and the
[memory limit](#memory-limit) (the setting is still called `redis`):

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
- One instance, no replica set: transactions and change streams, which need
  a replica set, are not available.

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

## Services: S3 storage, search and messaging

These run like a database (one instance on a volume, generated secrets, a
link per app) and are listed with the databases. Like databases they are
private to the cluster: the edge does not route them, so browsers cannot
reach them; an app in front can.

### S3 storage

[Garage](https://garagehq.deuxfleurs.fr/) on one node: one bucket named
like the service (at least 3 characters) and one access key with read,
write and owner rights. A setup task next to Garage lays out the node,
imports the key and creates the bucket on every start (idempotent). A link
sets five variables; their prefix follows the link's variable
(`S3_ENDPOINT` or `S3_URL` → `S3_…`, `AWS_ENDPOINT_URL` → `AWS_…`):

| variable | value |
| --- | --- |
| `S3_ENDPOINT` | `http://<address>` |
| `S3_ACCESS_KEY_ID` | `GK…` |
| `S3_SECRET_ACCESS_KEY` | the secret key |
| `S3_BUCKET` | the bucket |
| `S3_REGION` | `garage` |

With `"env": "AWS_ENDPOINT_URL"` the AWS SDKs and CLI pick the endpoint and
keys up by themselves. Use path-style requests (`forcePathStyle: true` in
the JavaScript SDK, `s3.addressing_style = path` in boto3): bucket names as
host names need DNS that a cluster address does not have.

```js
import { S3Client } from "@aws-sdk/client-s3";
const s3 = new S3Client({ forcePathStyle: true }); // endpoint, region and keys from AWS_*
```

Backups copy the bucket's objects with `rclone` into the backup job and
store them with restic, so each object is stored once until it changes.
A restore makes the bucket match the backup: objects added since are
deleted (`rclone sync`). Object metadata other than the content type
(guessed from the name again) is not kept. The backup job copies the whole
bucket to its own disk first, so it needs that much room on the node.
A drill's check is a prefix in the bucket (empty: all of it); the result
is the count and size of the objects under it.

#### Browsing the objects

The service's **Browser** tab lists its buckets and the objects one
folder (`/`-separated prefix) at a time, with each object's size and
age. From there a deployer can download an object, upload files into
the current folder (up to 5 GiB each), delete an object or a whole folder
(up to 10,000 objects per click), and add up the size of everything under
the current folder (**Size**, counted up to 100,000 objects). The control
plane does this with the service's own key at the instance's address, the
one [`flotila proxy`](/guide/cli) reaches; uploads and deletes are in the
audit log with the bucket and key.

### Meilisearch

[Meilisearch](https://www.meilisearch.com/) in production mode:
`MEILI_URL` (`http://<address>`) and `MEILI_MASTER_KEY` (for a link with
`"env": "SEARCH_URL"`: `SEARCH_MASTER_KEY`). The app can create API keys
with less access through the master key. A search index is rebuilt from
the app's data, so it has no backups.

### NATS

[NATS](https://nats.io/) with JetStream, streams and key-value buckets
stored on the volume: `NATS_URL` is `nats://app:<password>@<address>`.
Streams are not backed up.

### RabbitMQ

[RabbitMQ](https://www.rabbitmq.com/) with the management plugin (the
`-management` image tags; another tag is refused), one user `app` with a
generated password and one vhost named like the service:

```
PUT /api/dbs/shop--production--jobs
{"kind": "rabbitmq", "backup": {"schedule": "0 3 * * *"}}
```

A link sets `RABBITMQ_URL` (`amqp://app:<password>@<address>/jobs`) and
`RABBITMQ_MANAGEMENT_URL` (`http://app:<password>@<address>`, the
management API); a link with `"env": "AMQP_URL"` sets `AMQP_MANAGEMENT_URL`.
The credentials (`GET /api/dbs/{id}/credentials`) carry `vhost` and
`management_url` too. The broker's memory alarm counts against the
service's `memory_mb` (`total_memory_available_override_value`), not the
node's memory, so publishers are blocked before the task runs out of
memory. The data (durable queues, their messages) stays on the volume.

To open the management UI from your machine:
`flotila proxy shop/production/jobs -management`, then
`http://127.0.0.1:15672` with the user `app` and the password from the
credentials. Without `-management` the tunnel goes to AMQP on 5672.

**Backups** hold the **definitions of the vhost**: queues, exchanges,
bindings and policies, exported from the management API
(`GET /api/definitions/<vhost>`) into `definitions.json`, which restic
stores. Messages are not backed up; neither are users and vhosts you add
by hand (the `app` user and the vhost are the service's own). A restore
imports the file into the service's vhost (`POST /api/definitions/<vhost>`):
what it defines is created or updated, what was declared since stays. A
clone from another RabbitMQ service lands in this service's vhost. A
drill's check is a management API path (default `queues`); its result is
the names in the answer.

**Insights** (the Insights tab, deployers) show the broker (version,
messages ready and unacknowledged, connections, channels, consumers,
queues, exchanges, publish/deliver/ack rates), memory against the high
watermark and free disk against its limit with the alarms, and the
vhost's queues (up to 500, the ones with the most messages first) with
messages ready and unacked, consumers, rates and memory. A queue with
ready messages and no consumer is marked. The data comes from the
management API on `127.0.0.1` inside the broker's container (through exec,
with the credentials from the container's environment).

### Qdrant

[Qdrant](https://qdrant.tech/), the vector database, with one generated
API key (`QDRANT__SERVICE__API_KEY`) and anonymous telemetry off:

```
PUT /api/dbs/shop--production--vectors
{"kind": "qdrant", "backup": {"schedule": "0 3 * * *"}}
```

A link sets `QDRANT_URL` (`http://<address>`, the REST API on 6333) and
`QDRANT_API_KEY` (for a link with `"env": "VECTORS_URL"`:
`VECTORS_API_KEY`); Qdrant's clients take both:

```python
from qdrant_client import QdrantClient
client = QdrantClient(url=os.environ["QDRANT_URL"], api_key=os.environ["QDRANT_API_KEY"])
```

The gRPC API (6334) is its own Consul service `<id>--grpc`; the
credentials (`GET /api/dbs/{id}/credentials`) carry `api_key`, `url` and
`grpc_url`. From your machine, `flotila proxy shop/production/vectors`
opens the REST API (and Qdrant's web UI at `/dashboard`) on
`127.0.0.1:6333`; `-grpc` opens the gRPC API on 6334. The default
`memory_mb` is 1024: Qdrant keeps vectors and their index in memory unless
a collection puts them `on_disk`.

**Backups** take a **snapshot of each collection** through Qdrant's API
(`POST /collections/<name>/snapshots`), download it into the backup job
and delete it on the server again; the aliases are saved next to them.
restic stores the directory. A restore uploads each snapshot
(`POST /collections/<name>/snapshots/upload?priority=snapshot`): the
collection is created, or its points replaced by the backup's, and the
aliases are created again; collections that are not in the backup stay.
A clone from another Qdrant service creates the same collections. A drill
starts a throwaway Qdrant in its allocation, uploads the snapshots there
and runs its check, a REST API path (default `collections`); its result is
the names and point counts in the answer. Full storage snapshots
(`POST /snapshots`) are not used: Qdrant restores those only at startup
with `--storage-snapshot`, while collection snapshots load into a running
service. A backup needs room for one collection's snapshot at a time on
the node of the service (Qdrant writes it to `/qdrant/snapshots` in the
container) and for all of them in the backup job.

**Insights** (the Insights tab, deployers) show the version and the
collections (up to 200 by name; the most points first) with their status
(green, yellow while optimizing, grey, red), the optimizer's state, points,
indexed vectors, segments, each (named) vector's size, distance and
`on_disk`, aliases, and the size on disk and in RAM summed from the
segments in Qdrant's telemetry (`GET /telemetry?details_level=4`). The
Qdrant image has no curl or wget, so the control plane reads the REST API
itself at the instance's address (the one `flotila proxy` reaches) with
the service's API key.

### Redpanda

[Redpanda](https://www.redpanda.com/), a Kafka-compatible event streaming
broker, as one broker on its volume. Every Kafka client signs in with
SASL/SCRAM (`SCRAM-SHA-256`) as the user `app` with the generated
password; anonymous clients are refused:

```
PUT /api/dbs/shop--production--events
{"kind": "redpanda", "memory_mb": 2048}
```

A link sets `KAFKA_BROKERS` (`host:port` of the broker, the address
Consul publishes, which is also the address the broker advertises to its
clients), `KAFKA_USERNAME`, `KAFKA_PASSWORD` and `KAFKA_SASL_MECHANISM`
(for a link with `"env": "EVENTS_BROKERS"`: `EVENTS_USERNAME`, …). With
[franz-go](https://github.com/twmb/franz-go), for example:

```go
mech := scram.Auth{User: os.Getenv("KAFKA_USERNAME"), Pass: os.Getenv("KAFKA_PASSWORD")}.AsSha256Mechanism()
cl, err := kgo.NewClient(kgo.SeedBrokers(strings.Split(os.Getenv("KAFKA_BROKERS"), ",")...), kgo.SASL(mech))
```

or in Node.js with KafkaJS:
`new Kafka({ brokers: [process.env.KAFKA_BROKERS], sasl: { mechanism: 'scram-sha-256', username: process.env.KAFKA_USERNAME, password: process.env.KAFKA_PASSWORD } })`.

The credentials (`GET /api/dbs/{id}/credentials`) carry `user`,
`password`, `sasl_mechanism` and `brokers`. From your machine,
`flotila proxy shop/production/events` opens the broker on
`127.0.0.1:9092`; connect with the same credentials. The tunnel goes to a
listener of its own that advertises `127.0.0.1:9092` (a Kafka client
connects to the address the broker advertises, not the one it started
from), so the local port is always 9092: `-p` with another port is
refused, and so is a busy 9092.

What flotila sets up:

- Topics are created on first use (`auto_create_topics_enabled`, Kafka's
  default); producers are refused when less than 1 GiB of the volume's
  disk is free.
- The broker runs on one core (`--smp 1`) and takes 80 % of `memory_mb`
  for itself (at least 512 MB; the default is 1024). Data is written with
  fsync like in production (`--unsafe-bypass-fsync=false`, no write
  caching); only the start-up hardware checks (memory per core, XFS) are
  skipped, which a shared node would fail.
- The Admin API listens only inside the container (`127.0.0.1:9644`) and
  asks for the same credentials; the internal RPC listens on `127.0.0.1`.
  The HTTP Proxy (Pandaproxy) and the Schema Registry are off.
- The password reaches the broker once, through the task's environment
  (`RP_BOOTSTRAP_USER`), when the cluster first starts.

In the **terminal** (`flotila exec shop/production/events`), `rpk` needs
the credentials from the environment:

```sh
export RPK_USER=app RPK_PASS="${RP_BOOTSTRAP_USER#*:}" RPK_SASL_MECHANISM=SCRAM-SHA-256 RPK_BROKERS=127.0.0.1:9094
rpk topic create orders -p 6
```

Redpanda has **no backups** in flotila yet (`backup` is refused).

**Insights** (the Insights tab, deployers) show the version, the disk of
the volume and the data directory's size, the topics (up to 500, the most
messages first; internal ones left out) with partitions, messages (the
offsets between each partition's start and end), retention and cleanup
policy, and the consumer groups (up to 500, the most lag first) with
their state, members and lag per topic. They are read by `rpk` through
exec in the broker's container against its own loopback listener, with
the credentials from the container's environment, so the password is on
no command line.

## The backup repository

Every backup (databases, app volumes, point-in-time recovery's WAL) and the
hourly snapshot of flotila's own state go to **one restic repository** per
cluster. Until there is one, nothing is backed up: a database saved with
backups (they are on by default) answers with a warning, its form shows
it, admins see a **No backups** banner, and the `backups` health check
fails.

`bootstrap.sh --backup-repo …` sets it at install ([Install](/guide/install));
an admin sets or changes it on the **System** page, or through the API:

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
(`GET /api/dbs/{id}/backups?repo=copy`, `POST /api/dbs/{id}/restore
{"snapshot": "…", "repo": "copy"}`). Point-in-time recovery and restore
drills use the first repository.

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
(`--retry-lock 30m`) while a backup's forget holds the repository's lock.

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

## Pinned backups

Retention deletes old snapshots; a **pinned** snapshot stays until someone
unpins it, whatever the retention says: a backup taken before a risky
migration, or one an audit asked to keep. On the database's **Backups** tab
(or an app's, for [volume backups](/guide/concepts#volume-backups)) each
snapshot has a **Pin** button that asks for a note; **Pinned backup** runs
a backup now and pins its snapshots when it ends. Pinned snapshots show the
note, who pinned them and when; admins of the project unpin them.

```sh
flotila db backup shop/production/main -pin -note "before the v2.4 migration"
flotila db pin shop/production/main 4f2a91c0 -note "kept for the audit"
flotila db unpin shop/production/main 4f2a91c0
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

## Restoring single tables

A restore from the **Backups** tab replaces the whole database. To get back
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
flotila db restore shop/production/main latest -list
flotila db restore shop/production/main 4f2a91c0 -table orders,order_items
flotila db restore shop/production/main 4f2a91c0 -table public.users -original -replace
flotila db restore shop/staging/scratch latest -from shop/production/main -table users -original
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

## Extensions: pgvector, PostGIS, TimescaleDB

A postgres database can run with one of three extensions (UI: the
database form; API, `flotila.yaml` and Terraform: `extensions`):

| Extension | `extensions` | Image | Postgres |
| --- | --- | --- | --- |
| [pgvector](https://github.com/pgvector/pgvector): embeddings and similarity search | `["vector"]` | `pgvector/pgvector:pg17` (Debian) | 13-18 |
| [PostGIS](https://postgis.net): geographic objects and queries | `["postgis"]` | `postgis/postgis:17-3.6` (Debian) | 13-18 |
| [TimescaleDB](https://docs.timescale.com): hypertables, compression, continuous aggregates | `["timescaledb"]` | `timescale/timescaledb:latest-pg17` (Alpine) | 15-18 |

```
PUT /api/dbs/shop--production--main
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
  `pg_stat_statements` when [query insights](#query-insights) are on),
  and its telemetry is off.
- It cannot be turned off or changed (tables may use it); a `PUT` without
  `extensions` keeps it.
- Backups, restore, clones, [replicas](#postgres-replicas),
  [point-in-time recovery](#point-in-time-recovery) and
  [major version upgrades](#major-version-upgrades) work with every
  extension (the target major must be in the extension's range). A
  restore into a TimescaleDB database runs `timescaledb_pre_restore()`
  and `timescaledb_post_restore()` around it, as TimescaleDB requires,
  and the upgrade's row counts leave TimescaleDB's own schemas out (a
  hypertable's count covers its chunks).
- To restore a backup into another database, turn the same extension on
  there first.

## Extensions in the database

Besides the image's extension, a postgres database lists the extensions
created in it (UI: the database form; API, `flotila.yaml` and Terraform:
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
    databases:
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
  `DELETE /api/dbs/{id}/extensions/{name}`): `DROP EXTENSION` without
  `CASCADE`, refused with what depends on it while a column, index or
  function uses it, and recorded in the audit log.
- The Extensions card on the database page lists the extensions on the
  list and the installed ones with their versions (and the image's
  newer version when there is one), from `GET /api/dbs/{id}/extensions`.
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
database form; API, `flotila.yaml` and Terraform: `params`):

```yaml
# flotila.yaml
environments:
  production:
    databases:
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
  `GET /api/dbs/{id}/params` (read through exec: `pg_settings`,
  `SHOW GLOBAL VARIABLES`, `getParameter` and `serverStatus`,
  `CONFIG GET`). `GET /api/db-params/{kind}` lists a kind's allow list.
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

## Postgres replicas

A database's volume lives on one node: if that node is gone, the data is
too until you restore a backup. With `replicas`, a postgres database also
runs one or two streaming replicas, each on its own volume on another node,
and one of them can take over:

```
PUT /api/dbs/shop--production--main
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
- **Links follow the primary.** A link's URL is the address of the member
  that is the primary now (Consul service `<id>`), as before. A link with
  `"replica": true` reads from a streaming replica instead (service
  `<id>--ro`), for reports and heavy reads; it is read-only. Link the same
  database twice for both:

  ```json
  "databases": [{"db": "shop--production--main"},
                {"db": "shop--production--main", "env": "DATABASE_REPLICA_URL", "replica": true}]
  ```
- **Backups** (dumps, base backups for point-in-time recovery) are taken
  from a streaming replica, so they do not load the primary; from the
  primary while none streams. The WAL stream stays on the primary.
- **Status.** The database page lists the members with their role, node
  and lag (`GET /api/dbs/{id}/members`).

### Promote

**Promote** on the database page (`POST /api/dbs/{id}/promote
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
PUT /api/dbs/shop--production--main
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
- **Which replica.** Of the replicas running on live nodes, the one that
  received the most WAL. It promotes itself as after a manual promote.
- **Fencing.** Every member's allocation has
  `disconnect { stop_on_client_after = "20s" }`: a Nomad client that has
  lost the servers for 20 s stops the old primary itself, so it takes no
  more writes before the failover. Its Consul check also stops passing,
  so links move off it.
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
Its Consul check stops passing and apps' links move to the new primary,
but a client that keeps an open connection to the old one can still write
there; those writes are lost when the old primary rejoins.

To remove replicas, set a lower `replicas`; the member that is the primary
must stay (promote member 0 first). Their volumes are kept until the
database is deleted with `purge_data`.

## MySQL and MariaDB replicas

`replicas` works for `mysql` (8.0.26 or newer) and `mariadb` (10.5 or
newer) too, on the same model as Postgres: members `0`-`2` as task groups
on their own volumes, the primary named in the database's variable, links
that follow the primary, `"replica": true` links to the read-only service
`<id>--ro`, backups from a replica, the members on the database page, and
**Promote** and **Resync** there and in the API.

```
PUT /api/dbs/shop--production--shop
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
  password per database, and `flotila_repl`); users you create yourself replicate once a
  replica runs, but a replica copied later does not get them.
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
- **No automatic failover** and no pooler: `failover` and `pooler` are
  Postgres only.

## Connection pooler

Postgres runs a process per connection and allows 100 of them. Apps that
open many short connections (PHP, serverless handlers, many instances with
their own pools) run out of them. `pooler` puts PgBouncer in front of the
primary:

```
PUT /api/dbs/shop--production--main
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
  "databases": [{"db": "shop--production--main", "pooled": true}]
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
- **Replicas.** The pooler follows the primary: after a promote it reloads
  its configuration and opens new server connections to the new primary.
- **Removing the pooler** is refused (409) while apps link through it.

The app user can read the pooler's statistics: connect to the database
`pgbouncer` through it and run `SHOW POOLS` or `SHOW STATS`.

## Query insights

A Postgres database's **Insights** tab shows what it spends its time on:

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
curl -X POST https://admin.example.com/api/dbs/shop--production--main/maintenance \
  -H "Authorization: Bearer $FLOTILA_TOKEN" \
  -d '{"action":"vacuum","table":"orders"}'      # "schema" defaults to public
curl -X POST https://admin.example.com/api/dbs/shop--production--main/maintenance \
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
(`flotila_database.maintenance`) as well.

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

A Redis (or [Valkey](#valkey-or-redis)) database's **Insights** tab shows how it is doing:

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
(the current one after a [rotation](#password-rotation)), and needs the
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

Without a limit redis grows until the container's memory (`memory_mb`)
is used up and is killed. Set redis's own limit and what it does when the
data reaches it in the database's settings, or in the API:

```json
{"kind": "redis", "memory_mb": 256, "redis": {"maxmemory": "200mb", "maxmemory_policy": "allkeys-lru"}}
```

`maxmemory` is in redis's notation (bytes, or a number with `k`, `kb`,
`m`, `mb`, `g`, `gb`; `k` is 1000 and `kb` 1024) and at most `memory_mb`;
leave room for redis itself and for the copy-on-write of a background
save. `maxmemory_policy` is one of `noeviction` (redis's default: writes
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
write, is in the audit log with its text. The tab needs the deployer
role in the project.

```sh
curl -X POST https://admin.example.com/api/dbs/shop--production--main/query \
  -H "Authorization: Bearer $FLOTILA_TOKEN" \
  -d '{"sql":"SELECT id, email FROM users ORDER BY id DESC LIMIT 5"}'
```

From the command line: `flotila db query shop/production/main "SELECT …"`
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
flotila db query shop/production/main -explain analyze \
  "SELECT * FROM orders WHERE status = 'open' ORDER BY created_at DESC LIMIT 50"
```

```sh
curl -X POST https://admin.example.com/api/dbs/shop--production--main/query \
  -H "Authorization: Bearer $FLOTILA_TOKEN" \
  -d '{"sql":"SELECT * FROM orders WHERE status = '"'"'open'"'"'","explain":"plan"}'
```

AI agents get the same through the [MCP tool](/guide/mcp) `db_explain`
(read-only).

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

From the command line ([`flotila db schema`](/guide/cli#database-schema)):

```sh
flotila db schema shop/production/main                  # tables and views
flotila db schema shop/production/main -q order         # names containing "order"
flotila db schema shop/production/main billing.invoices # one table
```

Or through the API:

```sh
curl -H "Authorization: Bearer $FLOTILA_TOKEN" \
  "https://admin.example.com/api/dbs/shop--production--main/schema/table?schema=public&name=orders"
```

## Temporary credentials

Instead of handing out the app's password, a Postgres, MySQL or MariaDB
database gives a person their own user for a while: **Temporary
credentials** on the database page (deployer), `flotila db connect`, or
the API.

- The user is `tmp_<you>_<random>`, **readonly** by default (`SELECT` on
  the `public` schema, Postgres sessions read-only too; MySQL `SELECT`,
  `SHOW VIEW`). Admins of the project may ask for **readwrite** (rows,
  not the schema).
- It lasts 15 minutes to a day (default an hour) and takes at most 5
  connections. Postgres also gets `VALID UNTIL`, so the password stops
  working on time on its own.
- The password is shown once and not stored. A loop drops expired users
  and ends their open sessions; **Revoke** does it at once. A database
  keeps at most 50.
- Creating, revoking and expiry are `db_credential` events with who and
  the optional reason; the requests are in the audit log.
- With the project's [access policy](/guide/access) set to
  `credentials`, only someone with an elevation in force gets one, and it
  ends with the elevation.

```sh
flotila db connect shop/production/main        # psql (or mysql) through a tunnel; revoked on exit
flotila db connect shop/production/main -rw -ttl 30 -m "fix order 1234"
flotila db connect shop/production/main -print # the URL, for a GUI; Ctrl-C revokes it
```

```sh
curl -X POST https://admin.example.com/api/dbs/shop--production--main/temp-credentials \
  -H "Authorization: Bearer $FLOTILA_TOKEN" -d '{"ttl_minutes":60,"reason":"checking yesterday's orders"}'
# → {"credential":{"user":"tmp_ana_3f9c2a","role":"readonly","expires":…},"password":"…","connection":{…}}
```

The users are made in the primary; replicas get them through
replication.

## Point-in-time recovery

A nightly dump loses up to a day of writes. With `backup.pitr` on, a
postgres database also streams its write-ahead log (WAL) to the backup
repository, and every scheduled backup adds a base backup next to the dump.
Any moment between the oldest base backup and about a minute ago can then
be restored:

```
PUT /api/dbs/shop--production--main
{"kind": "postgres", "backup": {"schedule": "0 3 * * *", "keep_daily": 7, "pitr": true}}
```

(UI: the database form, Backups → Point-in-time recovery.) Turning it on
restarts the database once: flotila allows replication for the stream in
`pg_hba.conf`. The window opens with the first base backup: the next
scheduled backup, or **Back up now** (`POST /api/dbs/{id}/backups`).

A restore never touches the running database. It creates a **new database**
in the same environment, as the old one was at that moment:

```
GET  /api/dbs/shop--production--main/pitr
{"from": "2026-12-06T03:00:12Z", "to": "2026-12-13T09:40:02Z", "base_backups": 7, "wal_at": "…"}

POST /api/dbs/shop--production--main/pitr
{"name": "main-before-migration", "target_time": "2026-12-13T09:41:00Z"}
```

Leave out `target_time` for the latest state in the archive (after losing
the volume, say). The new database shows its progress on its page
(`GET /api/dbs/{id}/origin`: status `restoring`, `ready` or `failed`, and
the restore's log). Once it runs, inspect it, copy rows out of it, or point
the apps at it:

```
POST /api/dbs/shop--production--main-before-migration/switch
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
POST /api/dbs/shop--production--main/upgrade
{"name": "main-18", "version": "18-alpine", "switch": false}
```

(UI: the database's Overview → Upgrade to a new major version; CLI:
`flotila db upgrade shop/production/main 18-alpine [-switch]`.) For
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
   page (and in `GET /api/dbs/{id}/upgrade`).
4. **Switch**: with `"switch": true` the environment's apps move over as
   soon as the check passed; otherwise use **Point apps here** on the new
   database (`POST /api/dbs/{new}/switch {"from": "<old id>"}`), the same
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
postgres database with an [extension](#extensions-pgvector-postgis-timescaledb)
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
manual start). `POST /api/dbs/{id}/update` starts one now (deployers; the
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
`GET /api/dbs/{id}/update`) and emit `db_updated` and `db_update_failed`.

## Restore drills

A backup that has never been restored is a hope. A restore drill restores
the latest backup on a schedule of its own, runs a check against the
restored data and reports the result:

```
PUT /api/dbs/shop--production--main
{"kind": "postgres", "backup": {"schedule": "0 3 * * *",
  "drill": {"schedule": "0 5 * * 0", "check": "SELECT 1/count(*) FROM orders"}}}
```

(UI: the database form, Backups → Restore drill.) Every kind with backups
takes one. Without `check` the drill counts the tables (collections in
MongoDB, keys in Redis, objects in S3 storage), so its result shows what
came back. A check of your own runs against the restored database: SQL for
Postgres, MySQL, MariaDB, libSQL and ClickHouse, a `mongosh` expression for
MongoDB, a command for Redis, a prefix for S3 storage, a management API path
for RabbitMQ (`queues`, `exchanges`). If it
errors, the drill fails: `SELECT 1/count(*) FROM orders` fails when the
backup has no orders (division by zero).

Results are on the database's Backups tab and in
[notifications](/guide/notifications) (`drill_failed` by default,
`drill_succeeded` too if a channel picks it):

```
GET  /api/dbs/shop--production--main/drills
{"schedule": "0 5 * * 0", "check": "SELECT 1/count(*) FROM orders", "running": false,
 "runs": [{"status": "succeeded", "snapshot": "4f0c2a1e", "taken": "…", "check": "1",
           "started": "…", "finished": "…"}, …]}

POST /api/dbs/shop--production--main/drills      (start one now)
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
PUT /api/dbs/shop--staging--main
{"kind": "postgres", "refresh": {"from": "shop--production--main",
  "schedule": "0 4 * * 1", "mask": true, "stop_apps": true}}
```

(UI: the database form, Refresh from another database; the runs are on the
Backups tab.) The source is a database of the same project and kind, with
a backup schedule; any kind with backups takes one. `schedule` is a cron
expression in UTC, at most once an hour; without one the database is
refreshed only on demand:

```
POST /api/dbs/shop--staging--main/refresh          (202; the project's admins)
GET  /api/dbs/shop--staging--main/refresh
{"refresh": {…}, "next": "…", "running": null,
 "runs": [{"id": "…", "source": "shop--production--main", "by": "schedule",
           "status": "succeeded", "snapshot": "4f0c2a1e", "snapshot_time": "…",
           "masked": 3, "paused": ["shop--staging--web"], "started": "…", "finished": "…"}, …]}
```

or `flotila db refresh shop/staging/main` ([CLI](/guide/cli#refreshing-a-database)).

- **What it does**: the latest snapshot of the source is restored into the
  database with the same job as a restore from the Backups tab: the
  database's current data is replaced. It waits for the database to be
  healthy and for a restore already in progress.
- **`mask`** (postgres, MySQL, MariaDB): the source's [masking
  rules](#data-masking) run on the copy right after the restore, also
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
POST /api/dbs/shop--production--main/import          (202; the project's admins)
{"url": "postgres://app:secret@old-db.example.com:5432/shop?sslmode=require"}
GET  /api/dbs/shop--production--main/import
{"running": null,
 "runs": [{"id": "…", "source": "postgres://app:***@old-db.example.com:5432/shop?sslmode=require",
           "by": "ann", "status": "succeeded", "backup": "flotila-backup-shop--production--main",
           "tables": [{"name": "public.orders", "source": 18234, "target": 18234}, …],
           "started": "…", "finished": "…"}, …]}
DELETE /api/dbs/shop--production--main/import        (stop the running one)
```

(UI: the database's Backups tab, Import from an external database; CLI:
`flotila db import` ([CLI](/guide/cli#importing-a-database)).)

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
flotila db dump shop/production/main                     # the live database, file name from the server
flotila db dump shop/production/main -backup latest -o main.dump
flotila db dump shop/production/main -backup 5f3a9c1e -o - | pg_restore -d local
```

A database with [masking rules](#data-masking) dumps masked; see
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

A database with [masking rules](#data-masking) dumps **masked** by
default: the dump job loads the dump (live or from a backup) into a
throwaway copy of the database inside the same allocation (the database's
image without a volume, reachable only from that allocation), runs the
rules there in one transaction and dumps the copy. The downloadable file
is only ever the masked one: the unmasked file is moved out of the
download path before anything else and deleted once it is loaded, and a
dump whose masking fails is `failed` with the error, without a file. The
dump is listed and named as masked (`<db>-masked-<time>.<ext>`).

```sh
flotila db dump shop/production/main               # masked (the database has rules)
flotila db dump shop/production/main -unmasked     # the real data: admins of the project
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

## Password rotation

A database's password can change without downtime planning: flotila sets
a new one in the running database, stores it and restarts the linked apps
with it. Turn it on per database, then rotate from the database page or
let a schedule do it:

```
PUT /api/dbs/shop--production--main
{"kind": "postgres", "rotate": {"every": "30d"}}

POST /api/dbs/shop--production--main/rotate      (rotate now)
GET  /api/dbs/shop--production--main/rotation
{"enabled": true, "every": "30d", "status": "idle", "last": "…", "next": "…",
 "runs": [{"time": "…", "by": "schedule", "ok": true}, …]}
```

(UI: the database form, Password rotation; the database page's Password
rotation card with Rotate now.) `rotate: {}` allows rotating on demand
only; `every` is days (`30d`) or a duration (`720h`), from 1 to 365 days.
The first scheduled rotation is one interval after the schedule is set.

Postgres, MySQL (8 or newer), MariaDB, Redis and Valkey rotate; databases with
replicas do not yet. A rotation:

1. sets the new password in the running database (as its superuser,
   through exec, the way [insights](#query-insights) run): Postgres
   `ALTER USER`; MySQL `ALTER USER … RETAIN CURRENT PASSWORD` and Redis
   `ACL SETUSER … >new`, which keep the old password valid; MariaDB
   `ALTER USER`;
2. stores it in the database's variable, the backup, WAL stream and drill
   jobs, and the link variable of every app, cron job and release command
   linked to it; apps restart with it a few seconds apart, and apps whose
   env references the database (<code v-pre>${{db.URL}}</code>) are redeployed by a rollout;
3. MySQL and Redis: drops the old password 5 minutes later. Postgres and
   MariaDB have one password per user: connections already open stay, and
   an app that opens a new one with the old password before its restart is
   refused until it restarts.

Turning rotation on restarts the database once: its password template
stops restarting it when the variable changes (the running server gets the
new password from the rotation itself, and the template only matters when
it starts). Rotating waits for that job (409 until then). A connection
pooler reloads its user list without a restart.

Runs are kept per database (`flotila/db-rotations/<id>`, the last 10) and
reported to [notifications](/guide/notifications): `db_rotation_failed` by
default, `db_rotated` too if a channel picks it. A rotation that fails
before the database took the new password changes nothing; once it has,
flotila keeps storing it until that works. Anything outside flotila that
holds a copy of the password (a BI tool, a laptop) needs the new one from
the database page (Show credentials).

Rotating also gives every [user of a link](#users-per-app) a new password
(MySQL keeps the old one through the same grace period); a failure there
is shown on the rotation and leaves the shared password rotated.
[Users made by hand](#users-made-by-hand) get one only with
`rotate_with_db`.

## Users per app

By default every app linked to a database signs in as its one shared user
(`app`), with full rights. A link can instead get a user of the app's own
with only the rights it needs (Postgres, MySQL, MariaDB):

```
PUT /api/apps/shop--production--web
{"databases": [{"db": "shop--production--main", "role": "owner"}], …}

PUT /api/apps/shop--production--report
{"databases": [{"db": "shop--production--main", "role": "readonly"}], …}

GET /api/dbs/shop--production--main/users
{"db": "…", "supported": true, "shared_user": "app",
 "users": [{"app": "shop--production--report", "user": "u_report_3f2a9c", "role": "readonly"}, …]}
```

| `role` | Postgres | MySQL / MariaDB |
| --- | --- | --- |
| `owner` | creates tables (`CREATE` on schema `public`) and owns them: tables the shared user made are handed to it, so migrations can alter them | `ALL PRIVILEGES` on the database |
| `readwrite` | `SELECT, INSERT, UPDATE, DELETE` on the tables, sequences usable | the same, plus temporary tables, locks and routines |
| `readonly` | `SELECT` | `SELECT, SHOW VIEW` |

In the UI: app → Edit → Databases → a linked database → **User**; the
database page lists the users per app. In `flotila.yaml` and Terraform
it is the link's `role`.

- The user is named after the app (`u_<name>_<hash>`), with a password of
  its own that only the control plane and the app's link variable hold;
  the app's URL and `env_parts` carry them. Other apps keep the shared
  user.
- One app per database can be `owner` (it owns the tables). Postgres:
  tables created later by the owner or the shared user get the
  `readwrite`/`readonly` grants automatically (default privileges);
  saving any linked app grants them on what exists again.
- Saving the app creates or updates the user through exec as the
  database's superuser, so the database must run (a save waits up to 3
  minutes for one that is starting). Replicas get the users through
  replication; a `replica` link can have a role too.
- A link with a role cannot be `pooled` (PgBouncer signs in as the shared
  user).
- Removing the role or the link, or deleting the app, drops its user.
  Postgres hands what an owner owned back to the shared user first.
- [Password rotation](#password-rotation) renews these passwords too.

### Users made by hand

A tool or a person that is not an app of the cluster (a BI tool, a
migration runner, an analyst) can get a named user of its own, with the
same roles. The project's admin makes it; the password is in the answer
once and never again:

```
POST /api/dbs/shop--production--main/users
{"user": "metabase", "role": "readonly", "schema": "reporting", "rotate_with_db": false}
→ {"user": {"user": "metabase", "role": "readonly", "schema": "reporting", "manual": true,
            "by": "ana", "created": "…"},
   "password": "…", "connection": {"user": "metabase", "url": "postgres://metabase:…@10.0.1.12:5432/main", …}}

POST   /api/dbs/shop--production--main/users/metabase/rotate   → a new password (once)
DELETE /api/dbs/shop--production--main/users/metabase          drop it, end its sessions
```

They are listed with the users per app in `GET …/users` (`"manual": true`,
`app` empty), on the database page's **Database users** card (create,
rotate, delete for admins), with `flotila db users DB` and managed with
`flotila db users create|rotate|delete DB NAME`, and in Terraform as
`flotila_database_user`.

- Names: a lowercase letter, then lowercase letters, digits or `_` (at most
  31). Refused: the shared user `app`, `root`, `postgres` and other
  built-in names, `flotila_*`, `tmp_*` (temporary credentials), `pg_*`,
  `mysql_*` and the link users' pattern `u_<name>_<6 hex>`.
- The rights are a link role's (the table above), granted with the same
  statements: Postgres default privileges cover tables made later. One
  `owner` per database, links and hand-made users together.
- `schema` (Postgres only) limits the user to one schema instead of
  `public`; the schema is made when missing, owned by the shared user (so
  its new tables get the grants). Not with `owner`. A MySQL/MariaDB user
  gets the database.
- The password is stored next to the link users' in
  `flotila/db-users/<db>` with a record of who made it; every sync of the
  database's users (saving a linked app with a role, creating another
  user) makes the user again if it is missing and grants its rights again.
- Rotating sets a new password at once (no grace period: the old one
  stops working; sessions already open stay). With `rotate_with_db` the
  database's [password rotation](#password-rotation) renews it too; since
  nobody else holds it, get the new one by rotating the user.
- Deleting ends the user's sessions and drops it; Postgres hands what it
  owned to the shared user. Creating, rotating and deleting are
  `db_user` events and in the audit log.

## Data masking

A copy of production data (a preview's `backup` data, an
[environment copy](/guide/concepts) with `data`, a clone) should not
carry personal data into less protected places. A database's `masking`
lists rules; every copy *made from* that database runs them after its
restore, in the copy, before it is marked done:

```json
"masking": [
  {"table": "users", "column": "email", "rule": "email"},
  {"table": "users", "column": "full_name", "rule": "name"},
  {"table": "users", "column": "phone", "rule": "phone"},
  {"table": "users", "column": "password_hash", "rule": "fixed:x"},
  {"table": "billing.cards", "column": "last4", "rule": "null"},
  {"table": "audit_log", "rule": "truncate"}
]
```

| Rule | What the column gets |
| --- | --- |
| `null` | NULL |
| `fixed:<value>` | the value (non-null rows) |
| `email` | `user+<10 hex>@example.com` |
| `hash` | the MD5 of the value |
| `name` | `Person <6 HEX>` |
| `phone` | `+1555` and 7 digits |
| `truncate` | the table is emptied (no column; postgres `TRUNCATE … CASCADE`, mysql/mariadb `DELETE`) |

- Postgres, MySQL and MariaDB; at most 200 rules, one per column. The
  table is `name` or `schema.name`.
- The values are derived from the original (MD5), so the same email masks
  to the same address in every table: joins on it and uniqueness mostly
  survive. NULLs stay NULL.
- All rules run in one transaction as the database's superuser (mysql and
  mariadb with foreign key checks off); a failing rule (an unknown column
  after a migration) rolls the whole masking back and the fill is
  `failed`, with the error, so an unmasked copy is never reported done.
- The rules belong to the source database and apply to copies of it, not
  to the database itself. A preview's copy shows the status `masking` and
  then how many rules ran.
- **Check** (`POST /api/dbs/{id}/masking/check`, the button in the form)
  counts the rows each rule would touch in the database itself, without
  changing anything, and warns about tables or columns that do not exist.
- A clone with masking: restoring another database's backup (the Backups
  tab, *Mask the data after the restore*, or `{"snapshot", "from",
  "mask": true}`) runs the source's rules after the restore. The page then
  shows it like a preview's fill.

While the restore runs, the copy's apps may already read the restored,
not yet masked rows (for minutes on a large database). Apps that send
email or call out on startup should wait for the fill, or the copy's
data should come from a seed instead.

Dumps (`flotila db dump`) of a database with rules are masked by default;
see [Masked dumps](#masked-dumps).
