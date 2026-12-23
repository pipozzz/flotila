# Bulk actions

Select several apps and run one action on all of them: redeploy a whole
environment after a shared database moved, pause every app of a staging
environment for the weekend, scale workers down, or set one env key on
ten apps.

```
POST /api/apps/bulk
{"ids": ["shop--staging--web", "shop--staging--api"], "action": "scale", "counts": {"web": 2, "worker": 0}}
```

In the UI, switch an environment's page to the **List** view, tick the
apps (or every app with the header's box) and pick an action in the bar
under the list. From the CLI, `flotila apps bulk`; for AI agents, the MCP
tool `bulk_apps`.

## Actions

| action | what each app gets |
|---|---|
| `redeploy` | `PATCH` `restarted`: a new job version, rolled out instance by instance like a deploy; it picks up changed link variables, [env groups](/guide/env) and [config files](/guide/config-files) |
| `restart` | every running instance's tasks restart in place (Nomad's allocation restart): no new job version, the same image and env, all instances at once, so expect a short interruption; refused (409) for a paused app or one with no running instance |
| `pause` | [paused](/guide/pausing) (`suspend_cron` also suspends its cron entries); an app paused already is `skipped` |
| `resume` | resumed with the counts it had; an app that is not paused is `skipped` |
| `scale` | `PATCH` `services`: the `counts` per service name (0-100); services of other names keep theirs, and an app without any of the named services, or with these counts already, is `skipped` |
| `env_set` | `PATCH` `env` with the keys of `env` whose values differ |
| `env_unset` | `PATCH` `env` removing the `keys` the app has; an app with none of them is `skipped` |

`restart` and `redeploy` differ on purpose: a restart is quick and changes
nothing, for an app that is stuck or has to reread a file; a redeploy is
a deploy, safe for traffic and the way to pick up configuration. A single
app restarts with `POST /api/apps/{id}/restart` (*Restart in place* in the
**⋯** menu of the app's page).

## As you, one app at a time

The request takes at most 50 apps. Each one is handled by the route the
app page uses, in-process, as the signed-in user:

- **Roles per app.** You need the deployer role in each app's project; an
  app of a project you do not see fails with 403 like an unknown one.
- **Approvals and freezes.** The `PATCH` actions (redeploy, scale, env)
  pass the [approvals](/guide/approvals) gate: in a protected environment a
  deployer's change waits as an approval per app (`pending approval` with
  its ID), and a [deploy freeze](/guide/freezes) refuses it (423);
  `?override_freeze=true` lets an admin through, noted in the audit log.
  Pause, resume and restart are not held, as on the app's page.
- **Policies and quotas** are checked per app like any `PATCH` (a refused
  app fails with 422, the others go on).
- **Audit.** Each app's change is its own entry in the [event
  log](/guide/events), next to the bulk request.

The answer lists a result per app, in the order given:

```json
{"action": "scale",
 "results": [
   {"id": "shop--staging--web", "status": "done", "code": 200},
   {"id": "shop--production--web", "status": "pending approval", "code": 202, "approval": "3f9c…"},
   {"id": "shop--staging--cron", "status": "skipped", "code": 200, "error": "no service of these names"},
   {"id": "blog--prod--web", "status": "failed", "code": 403, "error": "not in your projects"}],
 "summary": {"done": 1, "pending approval": 1, "skipped": 1, "failed": 1}}
```

`code` is the status the single-app route answered. The request itself
answers 200 whenever its body is valid (422 for an unknown action, no
apps, more than 50, or counts or env names out of range).

## CLI

```sh
flotila apps bulk -action redeploy -env shop/staging            # every app of the environment
flotila apps bulk -action scale -count worker=0 shop/staging/web shop/staging/api
flotila apps bulk -action env-set -set LOG_LEVEL=debug -env shop/staging
flotila apps bulk -action env-unset -unset DEBUG shop/prod/web shop/prod/api
flotila apps bulk -action pause -suspend-cron -env shop/staging
```

It prints a line per app and a summary, and exits non-zero when an app
failed. `-json` prints the API's answer; `FLOTILA_OVERRIDE_FREEZE=true`
goes through a freeze (admins).
