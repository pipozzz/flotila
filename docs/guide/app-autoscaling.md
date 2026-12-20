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
- Not for services with volumes (one instance, one writer).

Terraform: the `autoscale` block of a service in `flotila_app`.
`flotila.yaml`: the same `autoscale` object under the service.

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
running instances and its last scaling events, newest first, e.g.
`1 → 4: capped count from 7 to 4 to stay within limits` or
`4 → 1` after the load went away. No events and a count that does not move
under load: check the `flotila-autoscaler` job's logs
(`nomad alloc logs -namespace flotila-system -job flotila-autoscaler autoscaler`).
