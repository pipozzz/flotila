# Pull request previews

A project can turn pull requests (GitHub) and merge requests (GitLab) into
temporary environments:

```
PUT /api/projects/shop {"environments":["production","staging"],
                        "previews":{"from":"staging","max":5,"sleep_after":"30m"}}
```

On a cluster with an [apps domain](/guide/domains#the-apps-domain) that is
all: each web service that has a domain in `staging` gets its own name,
such as `web-pr-42-shop.apps.example.com`, with TLS and no DNS to set up.
Without one, or for names of your own, add `"domain":
"preview.example.com"`.

Apps from a [GitHub connection](/guide/github) get pull request events
without any setup, and the pull request gets a comment with the preview's
URLs. Otherwise point the push webhook of a git app in `staging` (its URL
and secret are on the app page) at pull request events too. Then:

- **opened**: `pr-<n>` is created as a copy of `staging`: its databases (new,
  empty unless [`data`](#data-in-preview-databases) says otherwise) and apps (image, env variables, services). Apps from the
  request's repository build its branch; the others deploy their staging
  version. With a `domain`, services with a port get `pr-<n>-<app>.<domain>` (`-<service>`
  for services other than `web`). Point a wildcard DNS record
  `*.preview.example.com` at the edge; with a wildcard certificate (DNS-01)
  every preview gets TLS immediately. With its own domain a service keeps
  its edge settings (`cors`, `rate_limit`, `slo`, …) but not `path` or
  `redirect_from` (those names are staging's); a service left without a
  domain drops what needs one, listed per app as `dropped` in the answer.
- **new commits**: those apps rebuild at the pushed commit and redeploy.
- **closed or merged**: the environment is deleted with its data.

With `"sleep_after": "30m"` in `previews`, the previews' web services
[sleep](/guide/sleeping) after 30 minutes without requests and wake on the
next one (unless a service sets its own `sleep_after`).

Requests from forks are ignored: a preview gets staging's env variables, so
only branches of the repository itself are deployed. At most `max` previews
(default 5) run at once; further requests are ignored until one closes.

## Branch previews

Pushed branches can get previews too, without a pull request:

```json
"previews": {"from": "staging", "domain": "preview.example.com",
  "branches": ["feature/*", "release/**", "!feature/wip-*"], "max_branches": 5}
```

A push to a branch matching one of the `branches` patterns (`*` stays
within one `/` segment, `**` spans any number of them, `!` excludes) that
reaches the webhook of an app in `from` (or its
[GitHub](/guide/github) or [GitLab/Gitea](/guide/gitlab) connection)
creates `br-<slug>`: a copy of `staging` exactly like a pull request's,
with the same [data](#data-in-preview-databases), sleep and domains
(`br-<slug>-<app>.<domain>`). The slug is the branch in lowercase with
everything but letters and digits turned into single dashes, cut to 27
characters (`feature/Login` is `br-feature-login`); when that name is
taken (`feature-login` and `feature/login` slug alike) the second branch
gets `br-<slug>-<hash>`.

- **new pushes**: the preview's apps from the repository rebuild at the
  pushed commit; apps with [`source.watch_paths`](/guide/builds) skip pushes
  that change none of their files, like any push. The creating push
  is checked against the source app's watch paths as well.
- **branch deleted** (a push whose `after` is all zeros, GitHub's
  `deleted`): the environment is deleted with its data, like a closed
  request. A branch preview of a branch that no longer matches the
  patterns is still updated and removed.
- A branch an app of `from` follows never gets a preview, and tags
  never do.

At most `max_branches` branch previews (default 5, 1-50) run at once,
counted apart from the pull request previews' `max`; further branches are
ignored until one goes. Commit statuses and GitHub deployments (transient,
inactive once the branch is deleted) are reported as for pull request
previews; there is no comment, as there is no request to comment on. The
project's list (`GET /api/projects`) shows each branch preview's branch in
`branch_previews`, the project page next to the environment.

Environments starting with `br-` are kept for branch previews: new ones
cannot be added by hand (422), and they are treated as previews
everywhere (`flotila.yaml` export leaves them out, apply never removes
them).

## Data in preview databases

A preview's databases start empty. `previews.data` gives a database of the
source environment, by name, something to start with:

```json
"previews": {"from": "staging", "domain": "preview.example.com",
  "data": [
    {"addon": "main", "mode": "backup", "max_age": "2d"},
    {"addon": "events", "mode": "seed", "app": "api", "command": ["npm", "run", "seed"]}
  ]}
```

- `backup`: the newest backup of staging's database is restored into the
  preview's copy (the normal [restore](/guide/databases) job). It must be at
  most `max_age` old (`36h`, `7d`; default 7d, at most 90d): an older one,
  or none, leaves the database empty and the step failed. Not for kinds
  without backups (meilisearch, nats).
- `seed`: the command runs as a [one-off run](/guide/cli) of the
  preview's copy of `app`, so with its image, env and links. A git app's
  first build of the branch is waited for.
- `empty` (or no entry): as before.

Apps with [volume backups](/guide/databases) (`backup.kind: volumes`)
can bring their files along: an entry with `app` and mode `volumes`.

```json
{"app": "cms", "mode": "volumes", "max_age": "2d", "skip_services": ["cache"]}
```

The preview's copy of the app is created with its services that have
volumes held without instances (the app's `filling`); each service's
newest snapshot (at most `max_age` old) is restored into the copy's
volumes with the normal volume restore job, one service after the other,
and the service starts once its restore ends. A service without a recent
enough backup, in `skip_services`, or whose restore fails starts with
empty volumes. The app's page shows how it went (`GET
/api/apps/{id}/preview-data`: filled and skipped services, the
snapshots' size); the project settings show each service's latest
backup size before you turn it on.

The control plane starts the step once the preview's database is healthy
(it waits up to 20 minutes) and follows it; the whole fill has 2 hours. The
database's page in a preview shows how it went (`GET
/api/addons/{id}/preview-data`: `status` waiting, restoring, masking, seeding, done or
failed, with the reason, the snapshot or the run). Meanwhile the preview's
apps may already be running against the empty database: a release command
that migrates it is fine, since a postgres restore drops and re-creates
the objects in the backup.

A backup holds staging's real data. A preview gets staging's secrets
anyway, but if staging holds personal data, give staging's database
[masking rules](/guide/database-users#data-masking): the preview's copy runs
them after the restore (status `masking`), or prefer a seed.

The UI sets this per database in the project's settings, under Pull
request previews.
