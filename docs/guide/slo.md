# Service level objectives

A web service can have **service level objectives** (SLOs): how many of
its requests should succeed, and how fast they should be, over a rolling
window. flotila measures them at the [edge](/guide/edge) (every request
to the service's domains), shows how much of the **error budget** is
left, and alerts when the budget burns too fast, long before it is gone.

```yaml
services:
  - name: web
    domains: [shop.example.com]
    slo:
      window: 28d            # 7d (default) or 28d
      availability: 99.9     # % of requests not answered with 5xx
      latency:
        percentile: 95       # p95 ...
        ms: 250              # ... under 250 ms
```

Either objective may be left out, but not both. The service needs a
domain (requests that never pass the edge cannot be measured).

- **Availability**: the share of requests not answered with a 5xx status.
  `99.9` leaves an error budget of 0.1% of the requests.
- **Latency**: the share of requests faster than `ms`, as a percentile:
  p95 under 250 ms means 95% of requests are faster than 250 ms, so 5% may
  be slower. `ms` is one of the edge's histogram buckets: 5, 10, 25, 50,
  100, 250, 500, 1000, 2500, 5000 or 10000.
- **Window**: `7d` or `28d`. A 28 day window needs the metrics Prometheus
  (job `flotila-autoscaler`, see [Components](/guide/components)) to keep
  28 days of data; with less, the window counts what there is.

In the UI the objectives are in the service's *Health and metrics* group of the app form;
the app's **Metrics** tab shows a card per service with the budget left, the burn
rates and the burn over the window. The overview lists every service with
objectives, the worst budget first.

## Error budget and burn rate

The **burn rate** is how fast a period uses the budget: the share of bad
requests in it over the share the objective allows. A burn rate of 1 uses
exactly the budget over the whole window; 2 uses it in half the window.
**Budget left** is 1 minus the burn rate of the whole window (100%: none
used, 0%: used up, below 0: overspent). The card also says how long a whole
budget would last at the last hour's burn rate.

## Burn rate alerts

Two [alerts](/guide/notifications#alerts) watch every objective, each
over two windows: the long one says the burn is serious, the short one
that it is still going on (so an alert resolves soon after the problem
stops):

| Alert | Windows | Default threshold | Meaning |
|---|---|---|---|
| `slo_fast_burn` | 1 h and 5 min | 14.4 | 2% of a 30 day budget in an hour: page someone |
| `slo_slow_burn` | 6 h and 30 min | 6 | 5% of a 30 day budget in 6 hours: look at it today |

The value compared with the threshold is the lower burn rate of the two
windows. Like the other edge alerts they need requests: a window without
any does not fire. Alert rules can change the threshold, scope them to
projects or apps and send them to channels.

## API

`GET /api/apps/{id}/slo` returns each service's objectives with `good`
(the percent of good requests in the window), `budget_left`, `burn` (per
window: `5m`, `30m`, `1h`, `6h`), `exhausted`,
`fast_burn`, `slow_burn`, `budget_lasts` and the hourly burn history.
`GET /api/slos?project=` lists the services with objectives the caller
can see, worst budget first. See the [API reference](/reference/api).
