# Canary and blue-green deploys

By default a service rolls out a new version one instance at a time:
each new instance takes over once its health check passes. Two other
strategies hold the new version next to the old one until you decide:

| Strategy | New instances | Traffic until promoted |
|---|---|---|
| `rolling` (default) | one at a time, promoted on its own | its share, like any instance |
| `canary` | one, next to all the old ones | `weight` % of the service's requests (default 10) |
| `blue_green` | as many as the service runs | `weight` % (default 0: none) |

In both, the new version is also reachable on purpose: every request with
the header `X-Flotila-Canary: 1` or the cookie `flotila_canary=1` goes to
it. That is how you try a blue-green version before anyone else sees it.

Set it per service in the app form (*Deploy* → *New versions*), or in the API and
`flotila.yaml`:

```yaml
services:
  - name: web
    port: 8080
    count: 4
    deploy:
      strategy: canary
      weight: 10                 # % of the traffic to the new version
      auto_promote_seconds: 900  # optional: promote after 15 healthy, quiet minutes
```

## Promote or abort

When a deploy changes the instances (new image, command, env,
resources), the app's page shows the version that waits: its new
instances' health per service, their share of the traffic and
**Promote** / **Abort**. The share can be changed there (or with
`flotila canary weight 50`) without a new version: try 5 %, then 50 %,
then promote.

- **Promote**: the new instances become the version; the old ones stop.
- **Abort**: the new instances stop and the previous version keeps
  running (Nomad's auto-revert puts the previous job version back). The
  app's settings go back to those of the version that runs again, so the next
  deploy does not bring the aborted version back. The env is the
  exception: it stays as it is now.

A deploy that changes nothing the instances run (count, domains, access
rules, the weight in the spec) does not start new instances and needs no
promotion.

From the command line:

```sh
flotila canary -a shop/production/web            # what waits
flotila canary -a shop/production/web promote
flotila canary -a shop/production/web abort
```

`flotila deploy -wait` returns once the new instances are healthy and wait
for promotion. A [rollout](/guide/rollouts) waits for the promotion (up to
its step timeout of 30 minutes), so with `auto_promote_seconds` batch
changes still go through on their own.

## Automatic promotion

With `auto_promote_seconds`, the control plane promotes the new version
once its instances have all been healthy that long and no
[alert](/guide/notifications#alerts) of the app fires. An alert that fires meanwhile
(`error_rate`, `latency_high`, `crash_loop`, `service_down`, … for the
app) aborts the deployment instead; one that was firing before the
deployment started does not, so a fix can go out during an incident. Each action is written to the
[event log](/guide/events) as an `audit` event by `auto-promote`. The
promotion waits for every canary or blue-green service of the app: one
without `auto_promote_seconds` holds the whole deployment for a hand.
Services with a rolling deploy go along.

The alerts measure the service as a whole, old and new instances
together: with a small canary weight a failing new version moves the
error rate less. Give the canary enough traffic (or a long enough wait)
for the alert's threshold to catch it. `error_rate` and `latency_high`
fire after five minutes over their threshold by default, so an
`auto_promote_seconds` under 600 promotes before they can react.

## How it works

The new instances are Nomad canaries of the service's task group
(`canary = 1` or the instance count, no auto promote). They register in
Consul with an extra tag, `flotila.canary`, and the
[edge](/guide/edge) splits the requests: with `n` old and `m` new
instances and a weight of `w` %, each old instance weighs `(100-w)·m` and
each new one `w·n` in Caddy's weighted round robin (both divided by their
greatest common divisor, so the versions interleave). A changed weight is
written to the edge's variable (`CANARY_WEIGHTS`) instead of the job, so
it takes effect in a few seconds without a new version. It is dropped
when the deployment ends, and when the app is deployed again or deleted
(a new version starts at the weight in its spec).

Promote and abort are Nomad's: promote the deployment, or fail it and let
auto-revert run. While a version waits, the new instances need room on
the nodes next to the old ones (blue-green: as much again).

Services with volumes cannot use canary or blue-green: their one instance
owns its data. On shared storage they can, when
[several instances](/guide/shared-storage#several-instances) are allowed.

## API

```
GET  /api/apps/{id}/canary            the version waiting, per service
POST /api/apps/{id}/canary/promote
POST /api/apps/{id}/canary/abort
PUT  /api/apps/{id}/canary/weight     {"service": "web", "weight": 25}
```

See the [API reference](/reference/api).
