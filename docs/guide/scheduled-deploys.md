# Scheduled deploys

A scheduled deploy applies a change to an app at a time you pick: a new
image at 2 a.m., an env variable switched on when a campaign starts, more
memory before a launch, or a plain redeploy. The change is anything a
[PATCH of the app](/reference/api) takes (image, env, services,
resources, labels...), up to 30 days ahead.

## How it runs

The control plane looks for due changes every 30 seconds (one replica,
under a lease) and sends each one through the same path as a PATCH from
the UI or the CLI, **as the person who scheduled it**:

- with their name in the [audit log](/guide/events) (`via scheduled
  deploy <id>`) and in the deploy history;
- with the lower of their role in the project when they scheduled it and
  when it runs: a user who was removed, disabled or lost the deployer
  role in the project in the meantime cannot deploy any more, and the
  change fails;
- through [approvals](/guide/approvals): in a protected environment a
  deployer's change waits for an approval like any other (the scheduled
  deploy is done, with the approval's ID);
- through [freezes](/guide/freezes): a change that is due during a
  freeze window waits (status `pending`, `waiting` says why) and is
  tried again every minute until the window ends; after a week it gives
  up and fails. A scheduled deploy never overrides a freeze;
- through [policies](/guide/policies), [image
  signatures](/guide/signatures) and quotas: a change they refuse fails
  with their message.

What it changes is checked when it runs, against the app as it is then:
a change scheduled before someone else edited the app merges into their
edit (env keys one by one, services by name), just as a PATCH would.

## In the UI

App page → **Scheduled deploys** card → **Schedule**: pick the time (in
your browser's time zone), and either a new image tag, env variables to
set or remove, or a redeploy. The card lists pending changes with a
countdown, and finished ones (done, failed, cancelled) for 30 days with
how they ended. **Cancel** stops a pending one.

The list never shows env values: a change is summed up as
`image acme/web:1.5; env FEATURE_X`.

## CLI

```sh
flotila deploy -image ghcr.io/acme/web:1.5.0 -at 2026-12-24T02:00:00Z -note "after the sale"
flotila deploy -at 2h                  # a redeploy two hours from now
flotila deploy -scheduled              # the app's scheduled deploys
flotila deploy -cancel 3fa9c1e2        # cancel a pending one
```

## API

```sh
curl -X POST "$FLOTILA_URL/api/apps/shop--production--web/scheduled" \
  -H "Authorization: Bearer $TOKEN" \
  -d '{"at":"2026-12-24T02:00:00Z","patch":{"image":"acme/web:1.5","env":{"FEATURE_X":"on"}},"note":"launch"}'
```

`{"at", "redeploy": true}` schedules a redeploy instead. A deployer of
the project schedules and cancels; an app takes at most 20 pending
changes. See the [API reference](/reference/api).

## Events

`deploy_scheduled` (created), `scheduled_deploy_done` (applied, or held
for an approval) and `scheduled_deploy_failed` (refused, or its creator
cannot deploy any more) are in the [event log](/guide/events) and can be
sent to [notification channels](/guide/notifications).

Scheduled deploys are kept in `flotila/scheduled-deploys/<app>/<id>`
(the patch, which may hold env values, only readable by the control
plane) and removed with the app.
