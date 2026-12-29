# Sleeping idle apps

A web service can scale itself to zero when nobody uses it, and start
again on the next request: for pull request previews, demos, internal tools
and other apps that sit idle most of the day.

```
PUT /api/apps/shop--staging--admin
{"image": "...", "services": [{"name": "web", "port": 8080, "count": 1,
  "domains": ["admin.staging.example.com"], "sleep_after": "30m"}]}
```

- **When it sleeps.** Every minute the control plane asks the edge's
  request metrics (the autoscaler's Prometheus, so the
  [app autoscaling](/guide/app-autoscaling) component must run) how many
  requests the service's domains got in the last `sleep_after` (5m-168h).
  With none, and with the app deployed longer ago than that, the service
  scales to 0. Without the edge's metrics in Prometheus nothing sleeps.
- **The edge keeps the domains.** A sleeping service's domains stay at the
  edge (its variable's `SLEEPING` item) and are sent to the control plane.
  The first request wakes the service and gets a "Waking up" page (503,
  `Retry-After: 5`) that reloads itself every 5 seconds (an app that starts
  in a second is back within about 10; a sleeping service's health is
  checked every 2 s unless its `health.interval` says otherwise); once an instance
  passes its health check, the edge proxies to it again. The request that
  woke the service is not replayed: a POST from an API client gets the 503
  and has to retry.
- **By hand.** **Sleep now** and **Wake** on the app page (`POST
  /api/apps/{id}/sleep {"service": "web"}`, `POST /api/apps/{id}/wake`).
- **Deploys and autoscaling.** A deploy of a sleeping service (a new
  image, a changed setting, a rollout) keeps it asleep with no instance;
  the next request starts the new version. While it sleeps, its
  [autoscaling](/guide/app-autoscaling) policy is off; it wakes with its
  configured count. Removing `sleep_after` wakes it.
- **Events.** Every sleep and wake is an `app_sleep` / `app_wake`
  [event](/guide/events), which notification channels can also pick.
- **What does not wake it:** workers and TCP services cannot sleep (no
  domain for a request to arrive at); a cron job of the app runs as usual.

To stop a whole app on purpose until you start it again,
[pause it](/guide/pausing) instead: nothing wakes a paused app.

[Pull request previews](/guide/previews) can sleep by default: the
project's `previews.sleep_after` applies to every preview web service that
does not set its own.

The edge job must be the one of this release (it has the sites for
sleeping domains): after an upgrade, update the edge on the
[Components](/guide/components) page.
