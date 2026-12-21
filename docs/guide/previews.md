# Pull request previews

A project can turn pull requests (GitHub) and merge requests (GitLab) into
temporary environments:

```
PUT /api/projects/shop {"environments":["production","staging"],
                        "previews":{"from":"staging","domain":"preview.example.com","max":5,
                        "sleep_after":"30m"}}
```

Apps from a [GitHub connection](/guide/github) get pull request events
without any setup, and the pull request gets a comment with the preview's
URLs. Otherwise point the push webhook of a git app in `staging` (its URL
and secret are on the app page) at pull request events too. Then:

- **opened**: `pr-<n>` is created as a copy of `staging`: its databases (new,
  empty unless [`data`](#data-in-preview-databases) says otherwise) and apps (image, env variables, services). Apps from the
  request's repository build its branch; the others deploy their staging
  version. Services with a port get `pr-<n>-<app>.<domain>` (`-<service>`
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

## Data in preview databases

A preview's databases start empty. `previews.data` gives a database of the
source environment, by name, something to start with:

```json
"previews": {"from": "staging", "domain": "preview.example.com",
  "data": [
    {"db": "main", "mode": "backup", "max_age": "2d"},
    {"db": "events", "mode": "seed", "app": "api", "command": ["npm", "run", "seed"]}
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
/api/dbs/{id}/preview-data`: `status` waiting, restoring, masking, seeding, done or
failed, with the reason, the snapshot or the run). Meanwhile the preview's
apps may already be running against the empty database: a release command
that migrates it is fine, since a postgres restore drops and re-creates
the objects in the backup.

A backup holds staging's real data. A preview gets staging's secrets
anyway, but if staging holds personal data, give staging's database
[masking rules](/guide/databases#data-masking): the preview's copy runs
them after the restore (status `masking`), or prefer a seed.

The UI sets this per database in the project's settings, under Pull
request previews.
