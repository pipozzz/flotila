# Placement: node pools and spread

Each service of an app, and each database, can say where it runs: in a
Nomad **node pool**, required or only preferred, and how its instances
spread over the nodes. Without a placement everything runs in the
`default` pool, spread over its nodes, as before.

Nodes join a pool when they are installed (`bootstrap.sh --join …
--client --node-pool gpu`, or **Cluster → Add node** with a pool) or when
an [autoscaling group](/guide/autoscaling) creates them for its pool. The
Cluster page shows the pools and their nodes.

```yaml
services:
  - name: web
    port: 3000
    placement:
      spread: zone          # over the values of the node meta key "zone"
  - name: transcoder
    command: [bin/transcode]
    placement:
      pool: gpu             # only nodes of the gpu pool
  - name: batch
    command: [bin/batch]
    placement:
      pool: spot
      prefer: true          # spot nodes when they have room, else default
```

- `pool`: the node pool. Required unless `prefer`: saving refuses a pool
  with no node and no autoscaling group (the instances would wait
  forever).
- `prefer`: run in the pool when it has room and fall back to the
  `default` pool otherwise.
- `spread`: empty spreads instances over nodes (the default), `none` does
  not, and any other value is a node meta key to spread over: `zone`
  needs nodes with `meta { zone = "fsn1" }` in their Nomad client
  config, or set on the Cluster page (**Meta** on a node) or with
  `flotila nodes meta NODE zone=fsn1` without touching the config
  ([node meta](/guide/cluster#node-meta)).

In a cluster of x86 and ARM machines an app also stays on the nodes its
image was built for
([one architecture in a mixed cluster](/guide/builds#one-architecture-in-a-mixed-cluster)).

A [global service](/guide/concepts#global-services) runs one instance on
every node of its pool; it takes `pool` alone (no `prefer` or `spread`).

An app whose services all require the same pool runs as a job of that
pool, and its cron jobs, release command and one-off runs go there too.
Any other mix runs in Nomad's `all` pool with a constraint per service,
and a service without a placement stays in `default`.

## Who may use a pool

Any deployer may name any pool, unless a [policy](/guide/policies#node-pools)
lists the pools a project may use (`node_pools`). Saving refuses a service
or database outside them; for one-off jobs the pool is the one all the
app's services require, else `default`. To give projects nodes of their
own, put a global policy like `node_pools: [default, "{project}"]` in
place and name each project's pool after it.

## Databases

A database's `placement` (`pool` and `prefer`; no spread, replicas each
have their own node anyway) decides where its data volume is created:
the roomiest node of the pool. The data stays on that node, so the pool
does not change with a save: [move the database](#move-a-database)
(postgres, mysql, mariadb, mongodb), or restore a backup of another kind
into a new one. Services with volumes keep their pool for the same reason.
Cluster autoscaling never removes a node that holds a volume
([why](/guide/autoscaling#how-it-decides)).

```json
PUT /api/addons/shop--production--db
{"kind": "postgres", "placement": {"pool": "db"}}
```

### A pool for databases

Machines that run only databases keep apps from taking their CPU and
memory. Add them with **Cluster → Add node → More capacity** in a pool of
their own, for example `db` (two or more for
[replicas](/guide/database-replicas), three for MongoDB). Only client
nodes can be in a pool: the Nomad servers stay in `default`.

Then choose the pool under **Cluster → Node pools → New databases go to**
(`PUT /api/cluster/database-pool {"pool": "db"}`, admin). New databases
that name no pool go there, also from templates, `flotila apply` and
environment copies; `"placement": {"pool": "default"}` still puts one in
the default pool. Existing databases stay where their data is until you
[move them](#move-a-database). A [`node_pools` policy](/guide/policies#node-pools) must allow
the pool to the projects that create databases.

### A pool for builds

A build takes up to a whole CPU and 2 GiB of memory for a few minutes. On nodes
of their own, builds take nothing from running apps:

1. Add a node with **Cluster → Add node → More capacity** in a pool of its
   own, for example `builds`, or make an
   [autoscaling group](/guide/autoscaling) with that `node_pool` and `min` 0.
   The group then adds a server when a build waits and removes it
   once it is idle.
2. Choose the pool under **Cluster → Node pools → Builds run in**
   (`PUT /api/cluster/builds {"pool": "builds"}`, admin). It counts from the
   next build on.

A project can use another pool: **Settings → General → Build nodes**, or
`builds: {pool: team-builds}` in `flotila.yaml` (an admin of the project). A
[`node_pools` policy](/guide/policies#node-pools) that refuses pools must allow
it. The cluster's own pool is the cluster admin's choice, so no policy has to
list it.

Without a ready node in the pool a build stays `queued` and says so; it starts by itself
when a node joins. The nodes must have the architecture the app's own nodes
have, or the app lists its [platforms](/guide/builds#multi-platform-builds).
The build cache is in the registry, so a new node builds as
fast as an old one.

For the number of builds at once, see
[Builds at once](/guide/builds#builds-at-once).

### Move a database

**⋯ → Move…** on the database's page (the project's admins) takes a
postgres, mysql, mariadb or mongodb database to another node pool or node
while it keeps working:

```sh
flotila addon move shop/production/main -pool db       # all its servers
flotila addon move shop/production/main -node db-2     # a database with one server
flotila addon move shop/production/main -node db-2 -member 1   # one of several
```

(`POST /api/addons/{id}/move` with `{"pool"}`, `{"node"}` or
`{"member", "node"}`.) What happens:

1. A **backup**, when the database has backups.
2. A database with one server gets a **temporary replica** (MongoDB two),
   which copies the data and takes over.
3. Each server is made anew at its new place: it stops, its volume is
   removed there and created on the new node, and it **copies the data**
   from the others. The primary comes last, after another server has taken
   over from it.
4. The temporary replica goes, and the database has its new placement.

Apps follow the primary as after a [promote](/guide/database-replicas#promote):
they lose their connections, for up to half a minute, when another server
takes over. With replicas that is once at most; with one server it is three
or four times (it restarts with its replica, two switches, and a restart
when the replica goes). A committed write is not lost. Expect minutes for a small database
and as long as two copies take for a large one.

Before anything changes, flotila checks that the new nodes are ready, hold
no other server of the database, and have the memory, CPU and (once the
volumes were measured) disk for it; the temporary replica needs room on
some node of the old or new pool too.

While it moves, other changes of the database (settings, restore, updates,
promote) answer 409. A move that fails before the first volume went is
undone. Later it **stops halfway** (also when a new node goes down and its
server cannot start for 15 minutes): the database runs on the servers it
has, and its page offers **Continue** and **Move elsewhere…**, also back
(`flotila addon move DB -continue`). `db_moved` and `db_move_failed` tell
how it ended.

The other kinds have no replicas to copy with: create a new one in the
pool and restore a backup into it.

### Databases come first

A database can only run on the node its data is on; an app can run
anywhere. When a database needs to start and its node is full (after a
restart, say, when apps took its memory), Nomad stops as many app
instances there as it needs and places them on other nodes. If no other
node has room for them, they wait instead of the database.

Apps with a volume, backups and flotila's own services never make room,
and apps never take each other's. A **new** database on a full node pushes
apps away too: the save's *Capacity* warning says when it does not fit.

In our test a database that needed 1.8 GB on a full machine was running 16
seconds later; one app instance moved, the others and a platform service
stayed.

This is Nomad's preemption for service jobs. The installer turns it on
once; **Cluster** shows it as *databases first*. To turn it off:

```sh
nomad operator scheduler set-config -preempt-service-scheduler=false
```

## API

```
GET /api/pools   node pools: {"name","nodes","ready","autoscaling_groups"} (every role)
```

`placement` is a field of each service in the app body and of the
database body; it is part of `flotila.yaml` and of the Terraform
resources (`flotila_app` services and `flotila_addon`).
