# Services: S3 storage, search and messaging

These run like a database (one instance on a volume, generated secrets, a
link per app) and are listed with the databases. Like databases they are
private to the cluster: the edge does not route them, so browsers cannot
reach them; an app in front can.

Use them for what an app needs next to its database: uploads in S3,
full-text search, a message queue or event stream, vector search. One
`PUT` creates the service and a link hands the app its address and keys:

```
PUT /api/addons/shop--production--files
{"kind": "s3", "memory_mb": 512, "backup": {"schedule": "0 4 * * *"}}

PUT /api/apps/shop--production--web
{"image": "...", "addons": [{"addon": "shop--production--main"}, {"addon": "shop--production--files"}], ...}
```

The app then gets `S3_ENDPOINT`, `S3_ACCESS_KEY_ID`,
`S3_SECRET_ACCESS_KEY`, `S3_BUCKET` and `S3_REGION`. The
[kinds table](/guide/databases#kinds) lists every service's default
version, image and variables.

| Service | `kind` | Backups |
| --- | --- | --- |
| [S3 storage](#s3-storage) (Garage), with a [storage browser](#browsing-the-objects) | `s3` | the bucket's objects (rclone) |
| [Meilisearch](#meilisearch) | `meilisearch` | none |
| [NATS](#nats) with JetStream | `nats` | none |
| [RabbitMQ](#rabbitmq) | `rabbitmq` | the vhost's definitions, not its messages |
| [Qdrant](#qdrant) | `qdrant` | a snapshot per collection |
| [Redpanda](#redpanda) (Kafka API) | `redpanda` | none |

## S3 storage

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

### Browsing the objects

The service's **Browser** tab lists its buckets and the objects one
folder (`/`-separated prefix) at a time, with each object's size and
age. From there a deployer can download an object, upload files into
the current folder (up to 5 GiB each), delete an object or a whole folder
(up to 10,000 objects per click), and add up the size of everything under
the current folder (**Size**, counted up to 100,000 objects). The control
plane does this with the service's own key at the instance's address, the
one [`flotila proxy`](/guide/cli) reaches; uploads and deletes are in the
audit log with the bucket and key.

## Meilisearch

[Meilisearch](https://www.meilisearch.com/) in production mode:
`MEILI_URL` (`http://<address>`) and `MEILI_MASTER_KEY` (for a link with
`"env": "SEARCH_URL"`: `SEARCH_MASTER_KEY`). The app can create API keys
with less access through the master key. A search index is rebuilt from
the app's data, so it has no backups.

## NATS

[NATS](https://nats.io/) with JetStream, streams and key-value buckets
stored on the volume: `NATS_URL` is `nats://app:<password>@<address>`.
Streams are not backed up.

## RabbitMQ

[RabbitMQ](https://www.rabbitmq.com/) with the management plugin (the
`-management` image tags; another tag is refused), one user `app` with a
generated password and one vhost named like the service:

```
PUT /api/addons/shop--production--jobs
{"kind": "rabbitmq", "backup": {"schedule": "0 3 * * *"}}
```

A link sets `RABBITMQ_URL` (`amqp://app:<password>@<address>/jobs`) and
`RABBITMQ_MANAGEMENT_URL` (`http://app:<password>@<address>`, the
management API); a link with `"env": "AMQP_URL"` sets `AMQP_MANAGEMENT_URL`.
The credentials (`GET /api/addons/{id}/credentials`) carry `vhost` and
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

## Qdrant

[Qdrant](https://qdrant.tech/), the vector database, with one generated
API key (`QDRANT__SERVICE__API_KEY`) and anonymous telemetry off:

```
PUT /api/addons/shop--production--vectors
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
credentials (`GET /api/addons/{id}/credentials`) carry `api_key`, `url` and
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

## Redpanda

[Redpanda](https://www.redpanda.com/), a Kafka-compatible event streaming
broker, as one broker on its volume. Every Kafka client signs in with
SASL/SCRAM (`SCRAM-SHA-256`) as the user `app` with the generated
password; anonymous clients are refused:

```
PUT /api/addons/shop--production--events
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

The credentials (`GET /api/addons/{id}/credentials`) carry `user`,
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
