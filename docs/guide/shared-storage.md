# Shared storage

::: warning Preview
This part is being built ([#995](https://github.com/pipozzz/flotila/issues/995)).
flotila installs and runs it, but **apps cannot use shared volumes
yet**: their [volumes](/guide/volumes) stay on a node.
:::

A shared volume is not tied to a node: when its node is lost, the app starts
on another one with its data. The files are in an S3 bucket, encrypted, and
their metadata is in a Postgres pair that runs beside the cluster, not in
Nomad. Databases do not use it; they have
[replicas](/guide/databases).

## What it needs

- **Two machines outside the cluster** for the metadata database, with
  Debian 12 or 13 or Ubuntu 22.04 or later, in the private network of the
  nodes. They are not Nomad nodes: storage must not need the cluster that
  needs the storage. Two CPUs, 4 GB of memory and a fast disk are a good
  start. With one machine everything works, but losing it stops every shared
  volume.
- **An S3 bucket** for the files, over https (http only to a private IP
  address).
- **A second S3 bucket** for backups of the metadata, over https, best at
  another provider. Without the metadata the files in the first bucket
  cannot be read.

A cluster made by an older release needs this release's `bootstrap.sh` run
again on every node first ([Upgrading](/guide/upgrading)).

## Set it up

1. Open **Shared storage** in the sidebar (or on the Components page) and
   choose **Set up**. Enter both buckets with their keys. flotila writes a
   test object to each before it saves anything.
2. **Add server**: enter the private address of the first machine, copy the
   command and run it there as root. The page shows when the server runs, in
   about two minutes. Do the same with the second one.
3. The nodes need nothing: each installs JuiceFS and the daemon that mounts
   volumes by itself.

The command installs Postgres 17, Patroni, pgBackRest and Consul (as a client
of the cluster's), and a firewall that lets in SSH and the private network.
It works for a day and for that server only; **Command** makes a new one, and
running it again repairs an installation. The first server becomes the
primary, the next one follows it synchronously.

The keys are never shown again. The bucket for the files and its keys cannot
change while there are volumes.

Over the API:

```sh
flotila api PUT /api/shared-storage -d @shared.json
flotila api POST /api/shared-storage/servers -d '{"address":"10.0.0.31"}'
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

## When a database server is lost

The other one takes over in about 25 seconds. Apps wait on their volumes
meanwhile; only a write that was being committed at that very moment can end
in an I/O error. A server that comes back follows the new primary by itself.

To replace a server, **Remove** it and add another machine (or the same one).
The page asks again before it removes the only server that has all the data.
A removed server's database stays on its disk.

## Backups

The primary backs the metadata up every day (a full backup once a week, four
of them kept) and sends each change within a minute, encrypted. **Back up
now** makes one at once.

flotila does not copy the bucket with the files yet, and restoring the
metadata is not automated yet: turn on versioning or replication of the
bucket at its provider.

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

## When a node is lost

One node holds a volume at a time. The volume moves only once Nomad reports
the holder down: flotila first ends the old node's access to the metadata,
then lets the new one in. A node that was only cut off gets I/O errors when
it comes back, so two instances never write at once.

If Nomad still calls a node ready but it does not let go of a volume, take
it by hand with **Take from node**. The instance there gets I/O errors at once
and does not recover by itself: restart the app afterwards.

The **Shared storage** [health check](/guide/cluster#health-checks) reports
a server out of sync, nodes where volumes do not mount and volumes that
wait.

## Remove it

**Remove** is refused while there are volumes. The database stops on its servers and the
nodes' daemons end; the data stays on the servers and in the buckets. Setting
it up again starts with an empty database and puts the old one aside, in
`/var/lib/flotila-storage` of each server.
