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

- **opened**: `pr-<n>` is created as a copy of `staging`: its databases (new
  and empty) and apps (image, env variables, services). Apps from the
  request's repository build its branch; the others deploy their staging
  version. Services with a port get `pr-<n>-<app>.<domain>` (`-<service>`
  for services other than `web`). Point a wildcard DNS record
  `*.preview.example.com` at the edge; with a wildcard certificate (DNS-01)
  every preview gets TLS immediately.
- **new commits**: those apps rebuild at the pushed commit and redeploy.
- **closed or merged**: the environment is deleted with its data.

With `"sleep_after": "30m"` in `previews`, the previews' web services
[sleep](/guide/sleeping) after 30 minutes without requests and wake on the
next one (unless a service sets its own `sleep_after`).

Requests from forks are ignored: a preview gets staging's env variables, so
only branches of the repository itself are deployed. At most `max` previews
(default 5) run at once; further requests are ignored until one closes.
