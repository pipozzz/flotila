# Custom app metrics

Many apps expose their own metrics in the Prometheus format (a `/metrics`
endpoint): requests by route, jobs in a queue, cache hits, pool use. Give
a service a `metrics` block and the cluster's Prometheus scrapes it; the
app's **Metrics** tab charts what it exposes, and [alert rules](#alert-rules)
of kind `metric` watch a value.

```yaml
services:
  - name: web
    port: 8080
    metrics: {}              # http://<instance>:8080/metrics every 30 s
  - name: worker
    command: [bin/worker]
    metrics:
      port: 9394             # a worker has no port of its own: say where
      path: /metrics         # default /metrics
      interval: 15s          # 10s-5m, default 30s
```

- **port**: the container port of the metrics; empty = the service's
  `port`. A worker (no `port`) must give one. A port other than the
  service's own gets a port mapping of its own; it is not published at the
  edge.
- **path**: an absolute path, default `/metrics`.
- **interval**: time between scrapes, whole seconds from 10s to 5m.

In the UI it is **Prometheus metrics** in the service's section of the app
form. Terraform: the `metrics` block of a service in `flotila_app`.

## What it needs

The scraping is done by the Prometheus of the **Autoscaler and metrics**
component (job `flotila-autoscaler`, see [Components](/guide/components)
and [app autoscaling](/guide/app-autoscaling)). The scrape job for apps
came with this feature: on a cluster where the component was installed
before, **install it again** from the Components page (the plan preview
shows the new `apps` scrape job and the `local/apps.yml` template), or
re-run `install.sh`. Until then the services are registered for scraping
but nothing reads them.

## How it works

Each service with `metrics` registers a second Consul service,
`<app id>-<service>-metrics`, on the metrics port, tagged
`flotila.metrics` (not the edge's `flotila` tag: the edge never routes to
it) with the scrape settings and the app in its meta. The Prometheus job
renders its targets from the Consul catalog (like the edge's) and sets
these labels on every series it scrapes:

| Label | Value |
|---|---|
| `flotila_app` | the app's ID (`shop--production--web`) |
| `flotila_project`, `flotila_environment` | the app's project and environment |
| `flotila_service` | the service |

`honor_labels` stays off: if the app itself exposes a label of one of these
names, Prometheus keeps the target's value and renames the app's to
`exported_flotila_app`, so an app cannot pass its series off as another
app's. A target may have at most 5000 series per scrape and 30 labels per
series; a scrape over the limit fails (shown as not scraped) instead of
filling Prometheus. History is kept like the other metrics (15 days, 1 GB
by default; the job's `retention` and `retention_size`).

## Charts

The **Custom metrics** section of the app's Metrics tab shows the saved
charts over 1h to 15d and the scrape targets (instances that are not
scraped are listed: check the port and path). **Add chart** builds one:

- **Metric**: one of the names the app's series had in the last day.
- **Function**:
  - `rate`: per second over the window, summed over the series (for
    counters, `_total`);
  - `avg`, `sum`, `max`, `min`: of gauges, over the window
    (`avg_over_time`, then averaged / added up; `max_over_time` /
    `min_over_time`, then the highest / lowest);
  - `histogram_quantile`: a quantile (p50, p90, p95, p99) of a histogram
    (`<name>_bucket`).
- **Window**: of `rate` and the `*_over_time` functions; empty = the
  chart's step (at least a minute).
- **Service**: only one service's instances.
- **Labels**: series with these exact label values (`queue=mail`).
- **A line per**: a label whose values each get a line (`code`, `queue`,
  or `flotila_service`).
- **Title** and **unit** (number, per second, seconds, bytes, bytes per
  second, percent, count).

**Preview** draws it without saving. Saved charts belong to the app (at
most 20, stored in `flotila/metric-charts/<app>`; deployers save them,
viewers see them) and go when the app is deleted.

flotila writes the PromQL itself from these fields, always with
`flotila_app="<the app>"` in the selector: nobody sends PromQL, so a
chart only ever reads its own app's series, and project scoping holds as
for the [metrics history](/guide/ui#metrics-history). For example `rate`
of `http_requests_total` by `code` over 5 minutes is

```
sum by (code) (rate(http_requests_total{flotila_app="shop--production--web"}[300s]))
```

## Alert rules

An alert rule of kind `metric` watches one value of an app's metrics: the
same fields as a chart, a threshold in the metric's own unit (any number,
also 0 or negative) and the direction: at or above the threshold
(default), or below it (`"below": true`, e.g. a cache hit ratio that
drops). It needs its project, environment and app; the window defaults to
5 minutes, and `for_seconds` (5 minutes by default) how long the value
must stay over before it is sent. With `by`, each value of the label is
an alert of its own (`queue=mail` and `queue=pdf`).

```sh
curl -X PUT $FLOTILA/api/alerts/rules/shop-queue -H "Authorization: Bearer $TOKEN" \
  -d '{"kind":"metric","threshold":500,"for_seconds":600,
       "project":"shop","environment":"production","app":"web",
       "metric":{"metric":"queue_depth","func":"max","service":"worker","by":"queue"},
       "channels":["shop-team"]}'
```

The rule runs one instant query per check (about every 20 s); while
Prometheus cannot be reached its state stays as it was. The notification
says what was measured, e.g. *max of queue_depth {service=worker} by
queue (queue=mail) of shop/production/web is 812, at or above the
threshold 500 (over 5m0s)*. In the UI: **Alerts → Add rule → App
metric**. See [Alerts](/guide/notifications#alerts).

## API

```
GET /api/apps/{id}/metrics/custom/names          metric names and scrape targets
GET /api/apps/{id}/metrics/custom/labels?metric=  a metric's labels and values
GET /api/apps/{id}/metrics/custom/query?range=1h&metric=…&func=…   one chart
GET /api/apps/{id}/metrics/custom?range=1h       saved charts with data
PUT /api/apps/{id}/metrics/custom/charts         replace the saved charts
```

See the [API reference](/reference/api).
