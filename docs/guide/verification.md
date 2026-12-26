# Deploy verification

A deploy is done when Nomad says the new instances are healthy: their
health check passes. Verification goes one step further. After that, the
control plane keeps requesting a path of your choice on every new
instance for a while, and if the answers turn bad, it puts the app's
previous config back on its own.

```yaml
services:
  - name: web
    port: 3000
    health_path: /healthz
    verify:
      path: /api/status        # requested on every new instance
      status: 200              # default: any 2xx or 3xx
      body: '"db":"ok"'        # the response must contain this
      for: 2m                  # the window, 10s-30m (default 1m)
      every: 10s               # between rounds, 2s-5m (default 10s)
      failures: 3              # failed rounds in a row that fail it (default 3)
      on_failure: rollback     # or notify
```

In the UI: the app's form → a service with a port → New versions →
**Verify after deploy**.

The check is for what the health check cannot see. A health check should
stay cheap and say "the process is up", because Nomad uses it to decide
which instances to keep and route to. A verification path can take a
moment, and can depend on the database, caches and other services. It
then tells whether this version, as configured, actually works.

## How it runs

1. Every deploy of an app with `verify` is recorded: what was deployed,
   and what the deploy before it deployed.
2. Once the Nomad deployment of exactly the new job version is
   successful, a control-plane replica holding the verification's lease
   requests `path` on every running instance of that version, directly
   (not through the edge). The request carries the service's first domain
   as `Host`, and `X-Forwarded-Proto: https`, like the edge sends, and
   redirects are not followed (a 3xx is the answer).
3. A round passes when every instance answers as expected within 5
   seconds. When `failures` rounds in a row fail, the deploy fails:
   - `rollback`: the app record the previous deploy deployed (image,
     env, services, links) is stored again and deployed. That deploy is
     not verified again.
   - `notify`: nothing changes; only the `deploy_failed` event goes out.
4. When the window ends with the last round passing, the deploy is
   verified (`deploy_verified` event).

What starts a verification is a change of the app's spec: a new image or
build, env, services, links. Scaling (by hand, autoscaling, schedules,
sleep) does not; a verification running at that moment follows the new
version. A deploy while a verification runs supersedes it. If the Nomad
deployment itself fails, Nomad's auto-revert handles it and the
verification is skipped.

The app page shows the latest verification: the rounds per service, the
last answer, and the result. [Rollouts](/guide/rollouts) wait for the
verification of each app that has one; a failed one fails the rollout
(the app is already back on its previous config).

::: tip
The first deploy of an app with `verify` has nothing to roll back to: a
failure there only notifies.
:::

## Roll back when alerts fire

A version can pass its health checks and its verification requests, and
still start answering 5xx or crash-looping a few minutes later. `alerts`
watches the app's [alerts](/guide/notifications#alerts) for a window
after the deployment is healthy:

```yaml
services:
  - name: web
    port: 3000
    verify:
      path: /api/status        # optional: without it, alerts only
      alerts:
        window: 10m            # 1m-2h (default 10m)
        kinds: [error_rate, crash_loop, slow-checkout]  # kinds or rule names
        action: rollback       # or notify
```

Without `kinds`, the window watches `error_rate`, `latency_high`,
`crash_loop` and `service_down`. A name can be any alert kind about an
app or its services (also `memory_high`, `slo_fast_burn`,
`cron_failed`…), or the name of an [alert rule](/guide/notifications#rules)
of such a kind (an `error_rate` rule with a lower threshold for this app,
say). Rules of kind `metric` and `log_match` are keyed by the rule, not
the app, and are not watched.

The verification loop looks at the alerts about the app (the app itself
or this service) at each step. One that:

- fires (not only pending, and not silenced),
- is of a watched kind or rule,
- started after the deployment turned healthy: an alert already pending
  or firing before is not the new version's doing, and one from the
  rollout itself (instances still starting) is Nomad's to judge,
- started no later than the end of the window,

fails the deploy. With `rollback` the app record the previous deploy
deployed is put back and deployed, the same way as a failed request
check, and a `deploy_rolled_back` event carries the alert as the reason.
With `notify`, only `deploy_failed` goes out.

The verification stays running until the window ends, so
[rollouts](/guide/rollouts) and [release pipelines](/guide/promote) wait
for it. `flotila deploy -wait` prints what it watches
(`Verify: watching alerts for 10m`), the app page's verification card
shows the window, and [explain](/guide/troubleshooting) and the Deploys
tab name the alert that fired. An alert needs its rule's `for` to fire:
a window shorter than that cannot catch it (`error_rate` waits 5 minutes
by default).

In the UI: the service form's **Verify after deploy** → **Watch alerts
after the deploy**. Terraform: `services.verify.alerts`.

## Events

| Event | When |
|---|---|
| `deploy_verified` | the window ended with the checks passing |
| `deploy_failed` | the checks failed (detail: the service, the last answer, and the version it rolled back to), or an alert fired with `action: notify` |
| `deploy_rolled_back` | an alert fired in the alert window and the app was rolled back (detail: the alert) |

They go to [notifications](/guide/notifications) (`deploy_failed` and
`deploy_rolled_back` are on by default) and the [event log and webhooks](/guide/events).

## API

```
GET /api/apps/{id}/verification     the latest verification (viewer)
```

```json
{
  "app": "shop--production--web", "project": "shop", "version": 42,
  "status": "rolled_back",
  "reason": "service web failed 3 rounds in a row: instance 3f2a91c0: status 500",
  "started": "2026-12-19T10:02:11Z", "since": "2026-12-19T10:02:40Z", "finished": "2026-12-19T10:03:10Z",
  "rolled_back_to": 43,
  "services": [{"name": "web", "rounds": 3, "failed": 3, "failed_total": 3, "instances": 2,
                "last": "instance 3f2a91c0: status 500", "last_ok": false, "at": "2026-12-19T10:03:10Z",
                "requests": true, "alerts": "10m", "alerts_until": "2026-12-19T10:12:40Z"}]
}
```

`alert` (when an alert failed it): the alert kind, `<kind>#<rule>` for a
named rule. A service's `alerts` is its alert window and `alerts_until`
its end; `requests` says it makes HTTP checks.

`status`: `waiting` (for the deployment), `verifying`, `passed`, `failed`
(notify only), `rolled_back`, `superseded`, `skipped`. 404 when the app has
no verifying service or was not deployed since it got one.
