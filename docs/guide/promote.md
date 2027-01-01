# Compare, promote and clone

Staging and production drift apart without anyone noticing: a variable
added in one, more memory in the other, a release tested in staging that
never made it further. flotila compares two environments of a project side
by side, promotes apps from one to the other, and clones a single app
into another environment or project. A release pipeline promotes by itself:
from staging to production after a soak time.

## Compare

Apps and databases are matched by name. For each app the comparison shows
the image of both sides (for [git apps](/guide/builds) also the commit it
was built from and the branch), and every setting that differs: services,
instances, CPU and memory, domains, links (by database name), volumes,
cron entries, env groups, labels and env keys. What only one side has is
listed as `only_from` or `only_to`; a service or cron entry only one side
has is one line.

Env values never leave the server. The comparison hashes them on both
sides and says only whether a key's values are equal: `env.STRIPE_KEY:
values differ`. A backup's source (a DSN) is treated the same way.

```sh
flotila env diff -p shop staging production      # or: flotila env diff shop staging production
flotila env diff staging production -json        # the project from FLOTILA_APP
```

```
shop: staging → production

APP   STATUS             STAGING                       PRODUCTION
api   same               reg/shop--staging--api:b12 (4f2c9e1)   reg/shop--production--api:b9 (4f2c9e1)
cron  only in production -                             ghcr.io/acme/shop:1.14.2
web   different          ghcr.io/acme/shop:1.15.0      ghcr.io/acme/shop:1.14.2

web:
  ~ env.STRIPE_KEY: values differ
  - env.FEATURE_CHECKOUT_V2: only in from
  ~ services[web].count: 1 → 3
```

Git apps built from the same commit count as running the same image, even
though each app's builds have their own image names.

Databases are compared the same way: kind, version, CPU and memory,
replicas, pooler, backups, extensions, insights, masking rules.

What every environment has its own of is not a difference: automatic names
under the [apps domain](/guide/domains#the-apps-domain) and ports at the
edge.

In the UI: the environment's **⋯** menu → **Compare and promote**, or the project page → **Compare and promote**, pick the two
environments; a row with differences opens to show them.

## Promote

A promotion takes an app's image from one environment to the app of the
same name in another, optionally with some of its settings:

- **image** (on by default): the source's image. A git app in the target
  takes the image the source's build made; its own next build (a push to
  its branch) replaces it again, like a [rollback](/guide/builds).
- **resources**: each service both sides have gets the source's `cpu`,
  `memory_mb` and `memory_max_mb`.
- **env**: the env keys the source has and the target lacks. `keys` adds
  them with empty values (to be filled in), `values` copies the source's
  values. Keys the target already has are never touched.

Each app is changed by a normal `PATCH` as the caller, so everything that
applies to a change applies to a promotion: in a
[protected environment](/guide/approvals) a deployer's promotion waits as
an approval, a [deploy freeze](/guide/freezes) refuses it (admins override
with `?override_freeze=true`, or `FLOTILA_OVERRIDE_FREEZE=true` for the
CLI), [policies](/guide/policies) and
[image signatures](/guide/signatures) are checked, the deploy is recorded
in the [deploy history](/guide/concepts#deploy-history) and the env change
in the [env history](/guide/env#history).

```sh
flotila promote -p shop staging production web -dry-run   # what would change
flotila promote -p shop staging production web            # one app
flotila promote -p shop staging production                # every app both have
flotila promote -p shop staging production web -resources -env keys
```

```
POST /api/projects/shop/promote
{"from":"staging","to":"production","apps":["web"],"resources":true,"env":"keys"}
```

Each app gets a result: `promoted`, `pending approval` (with the
approval's ID), `unchanged` (nothing to bring over), `skipped` (no app of
that name in the target: [copy the environment](/guide/concepts#ephemeral-environments)
or create it), `failed` (with the reason, e.g. a freeze), or `planned` in a
dry run.

In the UI: **Promote** on an app's row, or **Promote all that differ**. The
dialog shows what each app would get before anything changes.

AI agents have the same as [MCP tools](/guide/mcp): `compare_environments`
and `promote`.

## Release pipelines

A project's `pipeline` promotes by itself: an ordered list of
environments, say `staging` → `production`, where each stage but the last
has a **soak** time. Once an app's deploy in a stage is healthy and has
stayed healthy for the soak time, and the stage's conditions hold, a loop
promotes the app's image to the app of the same name in the next stage.

```json
PUT /api/projects/shop
{"environments":["production","staging"],
 "pipeline":{"stages":[
   {"environment":"staging","soak":"2h","max_burn_rate":2},
   {"environment":"production"}]}}
```

- **soak**: a duration such as `30m`, `2h` or `1d` (1 minute to 30 days).
  It counts from the moment Nomad marked the deployment of the running
  version healthy, so any new deploy in the stage (a new image, a changed
  variable) starts the soak again. A failed deployment holds the image.
- **Conditions**, checked when the soak is over:
  - no firing [alert](/guide/notifications#alerts) of the app (not
    silenced); `allow_alerts: true` skips this;
  - the app's [deploy verification](/guide/verification) of that version
    passed, if it has one (a running one waits, a failed one holds);
  - `max_burn_rate`: the 1-hour [error budget burn rate](/guide/slo) of
    each objective of the app's SLOs stays at or under this (`0` or
    omitted: not checked; an app without SLOs passes). When the burn
    cannot be measured, the image waits.
- `apps`: only these apps (names) move; omitted, every app does.
  `paused: true` stops all promotions while the status stays visible.
- 2 to 6 stages, each an environment of the project once. Removing an
  environment takes it out of the pipeline.

The promotion is the same `POST /api/projects/{project}/promote` as above,
with the image only, sent as `pipeline:<project>` with the deployer role
in the project. So a [protected environment](/guide/approvals) holds it as
an approval (the next stage gets the image when the approvals are given; a
rejected one waits for the next image), a [deploy freeze](/guide/freezes)
makes it wait until the window ends, and [policies](/guide/policies) and
[image signatures](/guide/signatures) apply. A promotion that fails for
another reason is retried after 10 minutes. Each one is in the audit log
as `pipeline:<project>`.

The loop runs every 30 seconds under a lease, one replica at a time, and
keeps what it did per app and step in `flotila/pipelines/<project>`. Two
[events](/guide/events) come from it: `pipeline_promoted` (an image moved
on, directly or after its approval) and `pipeline_held` (an image that
finished its soak is held: a condition, a freeze, a failed or paused
deploy, a rejected approval or a failed promotion; once per reason).

Where each app stands: the **Release pipeline** card on the project page
(each app in each stage with its image, whether its deploy is healthy and
since when, and its move to the next stage: soaking with the time left,
held and why, waiting for an approval, in sync, the last promotion), and

```sh
flotila pipeline status -p shop
```

```
GET /api/projects/shop/pipeline
```

Changing the pipeline needs the admin role in the project. Terraform:
`flotila_project.pipeline`.

## Clone an app

A clone is a new app made from an existing one's spec, in another
environment, another project, or under another name in the same
environment: the services with their resources, health checks, start order
and edge settings, the cron jobs, config files, labels, release command,
env groups the target environment has, and the image or git source (a git
clone builds the source's branch on its own).

- **Domains** belong to one app, so the clone has none unless you give new
  ones per service. A service left without domains also loses what only a
  domain can carry (path routing, `sleep_after`, `redirect_from`, basic
  auth, `allow_ips` of a web service, maintenance and error pages, SLOs,
  sign-in, CORS, redirects and rewrites, rate limits, WAF, response
  headers, limits and timeouts, autoscaling on requests per second); the answer lists each one under `dropped`.
- **Env**: every key comes along. The values, and the contents of
  [secret config files](/guide/config-files), only when the caller is an
  admin of the source's project; a deployer gets the keys with empty values
  to fill in (and no secret files). An admin can still ask for keys only
  with `"env_values": false`.
- **Database links** follow databases by name: a link to `main` becomes a
  link to the target environment's `main` when there is one and is dropped
  when there is none (the answer lists both). Databases are not copied:
  create them first, or [copy the whole environment](/guide/concepts#ephemeral-environments).
- **Not copied**: backups (set one up for the clone), volume contents (the
  clone's volumes start empty), deploy and env history, the sleep and
  schedule state. A TCP service gets a free edge port of its own.
- `suspend_cron` makes the clone's cron jobs start suspended.

The clone is created by the normal `PUT` as the caller, so the caller
needs deployer in the target project too, and everything that applies to a
new app applies: validation, [domain claims](/guide/domains),
[quotas](/guide/concepts#quotas-and-usage), [policies](/guide/policies),
[image signatures](/guide/signatures), and in a
[protected environment](/guide/approvals) a deployer's clone waits as an
approval (`status: pending approval`); a [deploy freeze](/guide/freezes)
refuses it.

```sh
flotila apps clone shop/production/web shop/staging                 # same name, another environment
flotila apps clone shop/production/web lab/dev/web-test -domain web=web-test.example.com
flotila apps clone -a shop/production/web shop/staging -no-values -suspend-cron
```

```
POST /api/apps/shop--production--web/clone
{"environment":"staging","domains":{"web":["staging.shop.example.com"]},"suspend_cron":true}
```

In the UI: *Clone…* in the **⋯** menu of the app's page. AI agents have the `clone_app`
[MCP tool](/guide/mcp).
