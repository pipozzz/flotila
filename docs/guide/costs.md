# Cost estimates

flotila can turn what a project reserves and uses into a **monthly cost
estimate**, per environment and per app or database, using prices an admin
sets for the whole cluster. It is meant for planning and showback (which
project uses how much of the cluster), not for billing: the servers cost
what they cost whether they are full or not.

## Prices

An admin sets the prices in a project's settings (**Cost estimate** →
**Set prices**), or with `PUT /api/pricing`. Every project's estimate uses
the same prices:

```json
{
  "currency": "EUR",
  "cpu_ghz_month": 1.6,
  "memory_gb_month": 1.0,
  "volume_gb_month": 0.05,
  "volume_size_gb": 10
}
```

- `cpu_ghz_month`: per vCPU-GHz (1000 MHz of Nomad CPU) for a month.
- `memory_gb_month`: per GB (1024 MB) of memory for a month.
- `volume_gb_month`: per GB of volume for a month. Volumes are directories
  on a node's disk without a fixed size: each counts at its size
  [measured every hour](/guide/volumes), and one not measured yet as
  `volume_size_gb` (default 10).
- `gpu_hour` (optional): per GPU and hour. A reserved
  [GPU](/guide/concepts#gpus-and-ephemeral-disk) counts 730 hours a month
  (each instance's `gpu.count`); the estimate shows GPUs apart from CPU,
  memory and volumes.
- Instead of the CPU and memory prices, `node` derives them from one
  server type: half of its monthly price goes to its CPU, half to its
  memory, so a full server costs exactly its price:

  ```json
  {"currency": "EUR", "node": {"name": "4 vCPU / 16 GB", "monthly": 32, "cpu_ghz": 10, "memory_gb": 16}}
  ```

  `cpu_ghz` is the CPU Nomad sees on it (vCPUs × GHz, e.g. 4 × 2.5 = 10).

`DELETE /api/pricing` removes the prices; the estimates then show only
what is reserved.

## The estimate

The project settings show, under **Quota and usage**:

- **Reserved, per month**: the running instances of every app service
  (an autoscaled, scheduled or sleeping service as it is right now) and
  every database with its replicas and pooler, at their CPU and memory
  reservations (`memory_mb`; a service's
  [`memory_max_mb`](/guide/concepts#memory-above-the-reservation) is not
  reserved and costs nothing here), plus their volumes and GPUs. Split
  into CPU, memory, volumes and GPUs.
- **Used, per month**: the same at the CPU and memory the instances use
  now (from the metrics Prometheus, see
  [metrics history](/guide/ui#metrics-history)); volumes as reserved. The
  gap between the two is what the project holds but does not use.
- **Right-sizing would change**: what applying every
  [right-sizing](/guide/rightsizing) suggestion of the last 7 days would
  save per month (or add, for services that are too small).
- Per environment, and per app or database, most expensive first.

Quotas (what a save may reserve) count an autoscaled service at its
maximum; the estimate counts what runs now, so the two can differ.

## Budgets

A project can have a **monthly budget**, for the whole project and/or per
environment, in the prices' currency. Set it under **Cost estimate** →
**Set a budget** (an admin of the project), in `flotila.yaml`, with
Terraform (`budget` of `flotila_project`) or in the project's PUT:

```json
{
  "budget": {
    "monthly": 500,
    "environments": { "production": 350 },
    "basis": "reserved",
    "thresholds": [80, 100]
  }
}
```

- The **forecast** is the estimate's monthly figure: what the running
  instances and databases reserve now (`basis: reserved`, the default),
  or what they use (`running`, needs the metrics), as a month. It is not
  what was spent so far (the [monthly reports](#monthly-reports) show
  that), so a change shows in the forecast as soon as it runs.
- Each **threshold** (percent of a budget, 80 and 100 by default, at most
  5) that a forecast reaches is an alert of kind `budget`
  ([alerts](/guide/notifications#alerts)): one per project or environment
  and threshold, sent after 15 minutes and resolved when the forecast
  falls below. Rules, channels, silences and history work as for every
  alert; a rule's own threshold does not apply to this kind. The
  forecasts are computed every 5 minutes.
- The card shows each budget as a meter with its forecast and percent.
- Omitted in a project's PUT, the budget is kept; `{}` removes it.
  Without prices there is no forecast and no alert.

## Monthly reports

The estimate is a number of this moment; for chargeback, finance needs
what a month cost. flotila samples every project's estimate once an hour
(one replica, under a lease) and keeps the month's sums, so a report is
the average of the month's samples:

- per app and database: average instances, reserved CPU, memory and
  volumes, the **reserved** cost and the **used** cost (from the samples
  that had the metrics);
- per environment and for the project, with the **budget** on its basis,
  the actual cost against it, and the forecast at the month's first
  sample;
- the prices in force (the latest; each hour is priced at the prices of
  that hour, and a change during the month is noted).

The cost covers the part of the month the samples cover: a project
created on the 16th (or a cluster that started sampling then) pays for
half a month, and the report says so in its notes. A month without
prices set has no samples and no report. On the 1st (UTC) the previous
month's report becomes **final**; the running month's is **partial**,
up to its latest sample.

Reports are for the project's admins: the Monthly cost reports card under
the estimate picks a month, shows the totals per environment and app, and
downloads the CSV; **This month now** generates the running month with a
sample taken now (not stored). Each project keeps 24 months, one Nomad
variable per month (`flotila/cost-reports/<project>/<YYYY-MM>`, up to
about 300 apps and databases per project); they stay after the project is
deleted until they age out.

The CSV has a row per app and database, then one per environment and one
for the project:

```
month,status,from,to,project,environment,kind,id,instances,cpu_mhz,memory_mb,volumes,reserved_cpu,reserved_memory,reserved_volumes,reserved_total,used_total,budget,currency
2026-11,final,2026-11-01T00:00:00Z,2026-12-01T00:00:00Z,shop,prod,app,shop--prod--web,2,1000,1024,0,10.00,5.00,0.00,15.00,7.50,,EUR
2026-11,final,2026-11-01T00:00:00Z,2026-12-01T00:00:00Z,shop,prod,environment,,,,,,10.00,5.00,0.00,15.00,7.50,10.00,EUR
2026-11,final,2026-11-01T00:00:00Z,2026-12-01T00:00:00Z,shop,,project,,,,,,12.50,7.50,0.50,20.50,7.50,20.00,EUR
```

**Delivery.** With `cost_report: true` in the project's
[digest](/guide/notifications#digests), the final report goes to the
digest's channels on the 1st: email with an HTML summary and the CSV
attached, chat channels the totals. The digest itself shows last month's
total in a line.

## API

```
GET    /api/pricing                     the prices ({"pricing": null} when none)
PUT    /api/pricing                     set them (admin)
DELETE /api/pricing                     remove them (admin)
GET    /api/projects/{project}/costs    the estimate (?environment= for one)
GET    /api/costs/reports               months with a report per project (its admins; ?project=)
GET    /api/projects/{project}/cost-reports/{YYYY-MM}   one month (?format=json|csv)
POST   /api/projects/{project}/cost-reports             the running month now (?format=json|csv)
```

See the [API reference](/reference/api) for the fields.
