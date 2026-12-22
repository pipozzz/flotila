# Service map

A project's page shows a **service map** per environment: the edge, the
apps, the databases and the external hosts the apps call, and what
connects them. It is built from what flotila already knows; nothing has
to be declared.

| Edge | From |
| --- | --- |
| **route** | the edge to an app's service with domains (or a [TCP port](/guide/edge#tcp-services)) |
| **database link** | an app's [database links](/guide/databases), with the env name, `pooled`, `replica` or its [own user](/guide/database-users#users-per-app) |
| **env reference** | <code v-pre>${{name.KEY}}</code> in an app's env or its [env groups](/guide/env), to another app or a database |
| **traced call** | the apps' client spans when [tracing](/guide/tracing) runs: calls per minute over the window and the share with errors (red from 5%) |

Apps stand to the right of the apps that call them, databases and
external hosts after them. Each node shows its status (running, some
instances missing, stopped, sleeping) and each app its services with
running and wanted instances. Click an app or a database to open it;
hover an edge for its details.

## Traced calls

With tracing on, flotila counts the **client spans** (span kind client)
of each app over the window (15 minutes to 24 hours) and names the peer:

1. `peer.service` equal to an app of the environment (its OpenTelemetry
   service name: the app's name, or `<app>-<service>`);
2. `server.address` (or `net.peer.name`) equal to an app's domain;
3. an app's or database's ID in the address (the Consul service names);
4. `db.system` (postgresql, mysql, redis, …) when the app links exactly
   one database of that kind;
5. otherwise the host itself, as an external node (`localhost` is left
   out).

Calls the instrumentation does not report as client spans (or without an
address) do not show; links and references still do.

## API

```sh
curl -H "Authorization: Bearer $TOKEN" \
  "https://flotila.example.com/api/projects/shop/map?environment=production&range=1h"
```

```json
{
  "project": "shop", "environment": "production", "range": "1h",
  "traces": "on",
  "nodes": [
    { "id": "edge", "kind": "edge", "name": "Edge" },
    { "id": "shop--production--web", "kind": "app", "name": "web", "status": "running",
      "services": [{ "name": "web", "count": 2, "running": 2, "domains": ["shop.example.com"] }] },
    { "id": "shop--production--main", "kind": "database", "name": "main", "detail": "postgres 17" },
    { "id": "ext:api.stripe.com", "kind": "external", "name": "api.stripe.com" }
  ],
  "edges": [
    { "from": "edge", "to": "shop--production--web", "kind": "route", "service": "web", "labels": ["shop.example.com"] },
    { "from": "shop--production--web", "to": "shop--production--main", "kind": "link", "labels": ["DATABASE_URL as owner"] },
    { "from": "shop--production--web", "to": "ext:api.stripe.com", "kind": "trace", "per_minute": 3.1, "error_pct": 6.5 }
  ]
}
```

Without `environment` the map covers every environment. `traces` is
`off` without tracing, or `error` with `traces_error` when the trace
store could not be read.
