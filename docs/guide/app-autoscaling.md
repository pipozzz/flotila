# App autoscaling

A service can let the **Nomad Autoscaler** set its number of instances
between a minimum and a maximum, by load: average CPU or memory per
instance, or requests per second per instance at the edge. To add *nodes*
when the cluster runs out of room, see [Cluster autoscaling](/guide/autoscaling);
the two work together (more instances, then more nodes for them).

In the UI: app → Edit → a service → **Autoscale**. The app page shows the
range, the targets and the autoscaler's last decision with its reason.

## A service with autoscale

```json
"services": [{
  "name": "web", "port": 8080, "domains": ["shop.example.com"],
  "cpu": 500, "memory_mb": 512,
  "autoscale": {
    "min": 2, "max": 10,
    "cpu_percent": 70,
    "requests_per_second": 50,
    "cooldown_seconds": 120
  }
}]
```

- `min`, `max`: 1 to 100. `count` is then only the first deploy's number
  of instances.
- Targets, per instance; set at least one:
  - `cpu_percent`, `memory_percent`: average use as % of what an instance
    reserves (`cpu`, `memory_mb`);
  - `requests_per_second`: requests to the service's domains through the
    edge, divided by its running instances. Needs a domain.
- The autoscaler checks every 30 seconds. For each target it computes
  `instances × current / target` (70% CPU target at 140% with 3 instances:
  6), takes the largest of them, keeps it within min–max, and then waits
  `cooldown_seconds` (default 120) before the next change.
- A deploy (new image, env, settings) keeps the number of instances the
  autoscaler set, moved into a new min–max if that changed. A `count` in a
  PATCH does not change an autoscaled service.
- Not for services with volumes (one instance, one writer), unless they are on
  shared storage and [several instances](/guide/shared-storage#several-instances) are allowed.

Terraform: the `autoscale` block of a service in `flotila_app`.
`flotila.yaml`: the same `autoscale` object under the service.

## Custom metrics and queues

A fourth kind of target, `metric`, scales on a number of your own: one of
the app's [custom metrics](/guide/app-metrics), or the messages waiting
in a queue of a linked database. One per service, next to the others (the
busiest target still wins).

```json
"services": [{
  "name": "worker", "command": ["bin/worker"],
  "autoscale": {
    "min": 1, "max": 20,
    "metric": {
      "queue": {"addon": "cache", "name": "queue:default"},
      "target": 100
    }
  }
}]
```

```json
"autoscale": {
  "min": 2, "max": 10,
  "metric": {
    "query": {"metric": "http_requests_in_flight", "func": "avg", "service": "web"},
    "target": 20
  }
}
```

- `target`: the value per instance the autoscaler keeps the metric near
  (above 0).
- `query`: one of the app's own metrics, in the same form as a
  [chart or alert rule](/guide/app-metrics): `metric`, `func` (`avg`,
  `max`, `min`, `sum`, `rate`, `histogram_quantile` with `quantile`),
  `window_seconds` (60-86400, default 120), `service` (only that
  service's instances), `labels` (exact values). No `by`: a target reads
  one number. Some service of the app (or the one named) needs `metrics`.
  The control plane writes the PromQL with the app's `flotila_app`, so a
  policy reads only its own app's series.
- `queue`: `addon` is the name of a database the app links (redis,
  valkey or rabbitmq) and `name` the queue:
  - redis/valkey: a key in database 0; its length if it is a list
    (Sidekiq `queue:default`, BullMQ `bull:<queue>:wait`, Celery's queue
    name, RQ `rq:queue:<name>`), the size of a sorted set, set or stream; a
    missing key is 0;
  - rabbitmq: a queue in the vhost named like the database (the one its
    link's URL uses); its `messages` (ready and unacknowledged).
- **Per instance**: a total (any `queue`, and the `rate` and `sum`
  functions) is divided by the service's running instances: 380 messages
  with a target of 100 and 2 instances ask for 4. `avg`, `max`, `min` and
  quantiles are compared as they are, as already per instance.
- Copies of the app into another environment (clones, environment copies,
  previews) drop a queue target whose database is not linked there.

The control plane reads the queues: every 20 s the replica holding the
lease runs one command per database in its running task (redis-cli, or
the RabbitMQ management API on 127.0.0.1, like the database's insights)
and exports `flotila_autoscale_queue_depth{flotila_app, flotila_service,
database, queue}` on its [`/metrics`](/guide/cluster#control-plane-metrics),
which the autoscaler's Prometheus scrapes every 30 s (job `flotila`, set
up when the metrics token is stored for the autoscaler). So a queue target
moves within about a minute of the queue, and while the control plane is
down (or the database stopped, or the queue does not exist) it has no data
and the autoscaler leaves the count where it is. NATS JetStream pending
counts are not read yet: export them as an app metric instead.

In the UI: app → Edit → a service → **Autoscale** → **Custom metric
target** (app metric or queue depth). The app page shows the target with
the value the check sees now (per instance, and the total for a queue)
and whether it is above or below the target.

## What runs

`deploy/install.sh` (and bootstrap.sh) runs the job `flotila-autoscaler` in
the `flotila-system` namespace (`APP_AUTOSCALING=false` leaves it out):

- **Nomad Autoscaler** reads the `scaling` block flotila renders into each
  autoscaled service's task group and scales it through the Nomad API, with
  the job's workload identity (policy `deploy/acl/flotila-autoscaler.hcl`:
  read and scale jobs in `default`). CPU and memory come from Nomad
  (`nomad-apm`).
- **Prometheus** for requests per second. It scrapes two things: Caddy on
  every edge node (requests, latency, status codes and bytes per host, on
  the node's private address) and the Nomad agents (per allocation memory,
  CPU and restarts, which also counts a service's running instances; per
  node CPU, memory and disk). Targets come from the Consul catalog. The same
  Prometheus keeps the [metrics history](/guide/ui#metrics-history) the UI
  charts (15 days by default) and feeds the memory and disk alerts. It
  also scrapes the apps' own metrics endpoints
  ([custom app metrics](/guide/app-metrics)).

Nomad agents need Prometheus metrics on (bootstrap.sh sets it; on your own
cluster):

```hcl
telemetry {
  publish_allocation_metrics = true
  prometheus_metrics         = true
}
```

With TLS on the Nomad API, install.sh stores the CA (`NOMAD_CACERT`) in the
variable `nomad/jobs/flotila-autoscaler` and Prometheus scrapes over HTTPS.
Upgrading a cluster: re-run bootstrap.sh on each node (telemetry), and
install.sh (the edge's metrics listener and the autoscaler job).

## Status

`GET /api/apps/{id}/scaling` lists each scaled service's desired and
running instances, its `metric` target with the current `value` per
instance (`total` before the division, `error` such as "no data yet", the
PromQL as `query`) and its last scaling events, newest first, e.g.
`1 → 4: capped count from 7 to 4 to stay within limits` or
`4 → 1` after the load went away. No events and a count that does not move
under load: check the `flotila-autoscaler` job's logs
(`nomad alloc logs -namespace flotila-system -job flotila-autoscaler autoscaler`).
