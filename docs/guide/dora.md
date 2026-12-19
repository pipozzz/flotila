# Delivery metrics (DORA)

Each project's page shows the four
[DORA metrics](https://dora.dev/guides/dora-metrics-four-keys/) for the
last 7, 30 or 90 days, computed from flotila's own
[event log](/guide/events). Nothing has to be installed or connected:
deploys, builds, rollbacks and alerts are already recorded there.

| Metric | What flotila counts |
| --- | --- |
| Deployment frequency | `deploy_succeeded` events of the project's apps (not databases), per day |
| Lead time for changes | for a git build: from the commit's time to the build's first healthy deployment; the median |
| Change failure rate | (failed deploys + rollbacks by a person) / all deploy attempts |
| Time to restore | from a service alert firing until it resolves; the mean |

Each metric gets the rating from the DORA research (elite, high, medium,
low) and a trend against the window before. The card also lists the
metrics per environment and the deploys per week.

## Lead time

A git build prints the commit's time (`git log -1 --format=%ct`); when the
build is deployed, flotila keeps that time per build in
`flotila/dora/<app>` (the last 30 builds) and names the build and image in
the app job's meta (`flotila.build`, `flotila.image`). When the deployment
of that job version becomes healthy, the lead time is written into the
`deploy_succeeded` event as `lead_s`.

Only a build's **first** healthy deployment counts: a rollback to it, a
redeploy after an env change or a scale do not. Apps deployed from an
image (not built by flotila) count for deployment frequency and failure
rate but have no lead time. A build that waits for an
[approval](/guide/approvals) or a [freeze](/guide/freezes) counts that
wait: it is part of the time to production.

## Failures and restores

- A **failed deploy** is a `deploy_failed` event: the deployment did not
  become healthy, or [verification](/guide/verification) rolled it back.
- A **rollback** is a `POST /api/apps/{name}/rollback` that succeeded
  (the UI's Rollback, `flotila rollback`).
- **Time to restore** pairs the firing and resolved notifications of the
  alerts that mean users are affected: `service_down`, `crash_loop`,
  `error_rate`, `latency_high`, `check_down` and `slo_fast_burn`
  ([alerts](/guide/notifications)). Alerts still firing at the end of the
  window are not counted.

## Limits

- The event log keeps the newest 10,000 events; on a busy cluster the
  90-day window may start later than 90 days ago.
- Rollouts across many apps count one deploy per app.
- The numbers are computed on request and cached for a minute.

## API

```sh
curl -H "Authorization: Bearer $TOKEN" \
  "https://flotila.example.com/api/projects/shop/dora?days=30"
```

```json
{
  "project": "shop", "days": 30, "from": "…", "to": "…",
  "total": {
    "deploys": 42, "deploys_per_day": 1.4, "failures": 2, "rollbacks": 1,
    "change_failure_rate": 0.068,
    "lead_time_median_s": 5400, "lead_time_samples": 30,
    "time_to_restore_mean_s": 1500, "restores": 2,
    "ratings": { "deploy_frequency": "elite", "lead_time": "elite",
                 "change_failure_rate": "high", "time_to_restore": "elite" }
  },
  "previous": { "…": "the 30 days before" },
  "environments": { "production": { "…": "…" }, "staging": { "…": "…" } },
  "weeks": [{ "start": "…", "deploys": 9, "failures": 1,
              "lead_time_median_s": 4800, "time_to_restore_mean_s": 0 }]
}
```

A rating is absent when there is nothing to rate (no lead time samples, no
deploys, no resolved alerts).
