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
  reservations, plus their volumes. Split into CPU, memory and volumes.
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
  what was spent so far: flotila keeps no ledger, so a change shows in
  the forecast as soon as it runs.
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

## API

```
GET    /api/pricing                     the prices ({"pricing": null} when none)
PUT    /api/pricing                     set them (admin)
DELETE /api/pricing                     remove them (admin)
GET    /api/projects/{project}/costs    the estimate (?environment= for one)
```

See the [API reference](/reference/api) for the fields.
