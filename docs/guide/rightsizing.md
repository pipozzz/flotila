# Right-sizing

Each service reserves CPU (MHz) and memory (MB) for every instance, and
Nomad places instances by those reservations. Too much and the cluster
fills up with room nobody uses; too little and the service is killed
for memory or throttled. Right-sizing compares each service's reservation
with what its busiest instance used over the last 7 or 14 days and
suggests new values.

In the UI: the project page lists the services with a suggestion
(**Right-sizing**, "Show more" for the rest), the app's Metrics tab lists
its own services. **Apply** sets the suggested CPU and memory on the
service (a `PATCH` of the app, deployed like any change; in a
[protected environment](/guide/approvals) a deployer's apply waits for
approval).

## How it decides

The usage comes from the [metrics history](/guide/ui#metrics-history)
(the Prometheus of the `flotila-autoscaler` job, or your own with
`FLOTILA_PROMETHEUS`): per service, the busiest instance at each
5-minute step over the window.

| | Busy level | Suggested |
|---|---|---|
| CPU | 95th percentile | busy level + 30%, rounded up to 10 MHz |
| Memory | peak (running out kills the instance) | peak + 25%, rounded up to 16 MB |

- **Too small** (under-provisioned): memory peaked above 90% of the
  reservation, or instances were killed for memory (OOM kills: at least
  1.5× the reservation), or CPU was throttled more than 1% of the time, or
  CPU's 95th percentile is above what it reserves (Nomad's CPU is a share,
  not a cap: the service lives on what other tasks leave free on the
  node). The suggestion is at least 1.25× the reservation.
- **Too big** (over-provisioned): the suggestion is below 70% of the
  reservation and saves at least 50 MHz or 64 MB per instance. Smaller
  savings are not worth a redeploy.
- **Fits**: neither.
- **Not enough data**: less than 24 hours of metrics in the window (a new
  service, or one that was scaled to 0).

The saving is the reservation minus the suggestion, times the instance
count, summed over the services with a suggestion (negative: the
suggestions need more). The project's list shows it next to the
[quota](/guide/concepts#quotas-and-usage). An autoscaled service is sized
per instance like any other; [app autoscaling](/guide/app-autoscaling)
keeps choosing the count.

Suggestions are a starting point, not a rule: a service with a monthly
batch job, or one that has not seen its peak traffic in the window,
needs more than its last two weeks show. Use the 14-day window for
services with weekly cycles.

## API

```
GET /api/apps/{id}/rightsizing?range=7d          one app's services (viewer)
GET /api/projects/{project}/rightsizing?range=14d every app of the project (viewer)
```

Both answer `{"range","services":[…],"savings":{"cpu","memory_mb"}}`; the
project's adds `quota` (when set) and `errors` (apps whose queries
failed). A service:

```json
{
  "app": "shop--production--web", "service": "web", "count": 2,
  "cpu":    {"reserved": 1000, "busy": 41.5, "peak": 210, "suggested": 60, "verdict": "over",
             "reason": "busy at 42 MHz (95th percentile) of 1000 reserved"},
  "memory": {"reserved": 1024, "busy": 98, "peak": 121, "suggested": 160, "verdict": "over",
             "reason": "peaked at 121 MB of 1024 reserved"},
  "oom_kills": 0, "throttled": 0, "hours": 168, "verdict": "over"
}
```

`verdict` is `under` when either resource is too small, else `over` when
either is too big, else `ok`, or `unknown`. Without the metrics history
the API answers 503.

To apply from a script:

```sh
curl -X PATCH -H "Authorization: Bearer $TOKEN" https://flotila.example.com/api/apps/shop--production--web \
  -d '{"services":{"web":{"cpu":60,"memory_mb":160}}}'
```

The metrics need `telemetry { publish_allocation_metrics = true }` in the
Nomad client config (see [UI and metrics](/guide/ui)); the OOM kills and
throttling come from the same allocation metrics.
