# Shared storage

::: warning Preview
This part is being built ([#995](https://github.com/pipozzz/flotila/issues/995)).
The control plane's side is there, over the API only. flotila does not
install the database servers and the node daemons yet, and **apps cannot
use shared volumes yet**: their [volumes](/guide/volumes) stay on a node.
:::

A shared volume is not tied to a node: when its node is lost, the app starts
on another one with its data. The files are in an S3 bucket, encrypted, and
their metadata is in a Postgres pair that runs beside the cluster, not in
Nomad. Databases do not use it; they have
[replicas](/guide/databases).

## What it needs

- Two servers with Postgres 17 under Patroni, with a synchronous standby,
  in the private network of the nodes. Postgres answers on port 5432 and
  Patroni's API on 8008, both with certificates of one CA.
- An empty database `shared` on them and a superuser: flotila makes a role
  per mount and ends the sessions of a node that is lost.
- An S3 bucket, over https (http only to a private IP address).

## Set it up

```sh
flotila api PUT /api/shared-storage -d @shared.json
flotila api /api/shared-storage
```

```json
{
  "servers": ["10.0.0.31", "10.0.0.32"],
  "user": "postgres", "password": "…", "ca": "-----BEGIN CERTIFICATE-----…",
  "endpoint": "https://s3.example.com", "bucket": "volumes",
  "access_key": "…", "secret_key": "…"
}
```

flotila signs in and writes a test object before it saves anything. The
password and the keys are never returned; leave them out to keep them. The
bucket and its keys cannot change while there are volumes.

## When a node is lost

One node holds a volume at a time. The volume moves only once Nomad reports
the holder down: flotila first ends the old node's access to the metadata,
then lets the new one in. A node that was only cut off gets I/O errors when
it comes back, so two instances never write at once.

If Nomad still calls a node ready but it does not let go of a volume, take
it by hand. The instance there gets I/O errors at once and does not recover
by itself: restart the app afterwards.

```sh
flotila api POST /api/shared-storage/volumes/NAME/detach
```

The **Shared storage** [health check](/guide/cluster#health-checks) reports
a server out of sync, nodes where volumes do not mount and volumes that
wait.
