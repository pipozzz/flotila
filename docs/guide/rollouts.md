# Rollouts and image watches

Apps carry labels: `"labels":{"template":"ghost","tier":"customer"}`. A
**rollout** applies one change to every app with given labels, in batches,
for example upgrading ten Ghost sites:

```
POST /api/rollouts
{"selector": {"labels": {"template": "ghost"}, "project": "sites"},
 "patch": {"image": "ghost:5.120", "env": {"NODE_ENV": "production"}},
 "first_batch": 1, "batch_size": 3, "wait_seconds": 300, "backup": true,
 "dry_run": true}
```

- `patch` is the same merge patch as `PATCH /api/apps/{id}` (services by
  name, env by key). `dry_run` lists the apps and their batch, and checks
  the patch against each app, without changing anything. A rollout changes
  existing services only: a service name the app lacks is an error.
- Apps outside production go first; the first batch (`first_batch` apps,
  default 1) is the canary, then `batch_size` at a time.
- With `backup`, the app's linked databases (and its own backup, if any)
  are backed up before it changes, and a database without a backup schedule
  stops the rollout before anything changes. Ghost and most CMSs migrate the
  database on start, so keep this on for upgrades.
- After a change flotila waits for the app's Nomad deployment to be
  healthy; after a batch it waits `wait_seconds` (default 60). A service
  with a [canary or blue-green](/guide/canary) strategy is healthy only
  once its new version is promoted (by hand or by `auto_promote_seconds`);
  a step that waits longer than 30 minutes fails the rollout.
- The first failure stops the rollout. Nomad has already put the failed
  app's instances back; flotila also puts back the values the patch
  changed, so the app's config matches what runs. Nomad declares a
  deployment failed at its progress deadline (10 min).
- During a [deploy freeze](/guide/freezes) a batch with an app in a
  frozen environment waits ("waiting: … is frozen until …") and starts
  when the window ends, unless an admin started the rollout with the
  override. Starting one that reaches a frozen environment is refused
  with 423 for deployers.
- `POST /api/rollouts/{id}/pause|resume|abort`. An app is in at most one
  unfinished rollout. Rollouts run inside the control plane (any replica
  continues one; state in `flotila/rollouts/<id>`, kept 30 days).
- A rollout changes apps as its creator (same project limits) and is
  audit-logged as `rollout:<id> (<user>)`. Env values in a rollout's patch are
  never returned by the API.

## Image watches

A watch looks for newer tags of the images of labelled apps and either
notifies or rolls them out (to deploy one app the moment its registry
gets a push, use a [registry webhook](/guide/ci#registry-webhooks)
instead):

```
PUT /api/watches/ghost
{"selector": {"labels": {"template": "ghost"}, "project": "sites"},
 "policy": "minor", "action": "rollout", "every_minutes": 360,
 "rollout": {"first_batch": 1, "batch_size": 3, "wait_seconds": 300, "backup": true}}
```

- `policy`: `patch` (5.120.0 → 5.120.3), `minor` (→ 5.121.0) or `major`
  (→ 6.0.1). Only tags of the same shape count: same `v` prefix, number of
  parts and suffix, so `5.120.0-alpine` never becomes `6.0` or
  `5.121.0-rc1-alpine`, and the floating `5-alpine` becomes `6-alpine` with
  `major`. Apps on `latest`, a digest or a git build are skipped. Private
  registries need [credentials](/guide/registries).
- `action`: `notify` sends `update_available` to the notification channels
  that subscribe to it (once per app and tag); `rollout` starts a rollout
  (one per target tag) with the given settings, as the watch's creator.
- A rollout a watch started that failed or was aborted is not retried for
  that tag; `POST /api/watches/{name}/check?retry=true` tries again.
  `?dry_run=true` shows what a check would do now.
- Tags come from the registry's API: Docker Hub, GHCR and other public
  registries (anonymous token), and flotila's own registry. A floating tag
  rebuilt in place (new `5-alpine` with the same name) is not detected.
