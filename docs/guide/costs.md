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
  on a node's disk without a size, so each volume counts as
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

## API

```
GET    /api/pricing                     the prices ({"pricing": null} when none)
PUT    /api/pricing                     set them (admin)
DELETE /api/pricing                     remove them (admin)
GET    /api/projects/{project}/costs    the estimate (?environment= for one)
```

See the [API reference](/reference/api) for the fields.
