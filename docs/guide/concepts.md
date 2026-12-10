# Projects, environments, services

```
project (shop) ─┬─ environment production ─┬─ app web ─┬─ service web     (port 8080, 3×, shop.example.com)
                │                           │           ├─ service worker  (bundle exec sidekiq, 2×)
                │                           │           └─ service cron    (bin/scheduler, 1×)
                │                           └─ database pg
                └─ environment staging ─── (copies, own databases and domains)
```

- **Project**: created by an admin with its environments
  (`PUT /api/projects/shop {"environments":["production","staging"]}`).
  Users can be limited to projects.
- **Environment**: its own apps, databases, env variables and domains. An app
  links only to databases of its own environment, so staging cannot write to
  production. *Copy environment* creates a new one from an existing one: the
  same databases (new and empty) and apps (image, env variables, services,
  links remapped), without domains and backups.
- **App**: one image (prebuilt or built from git), one set of env variables
  and database links, deployed as one Nomad job.
- **Service**: one process of the app (a task group): its own command, port
  (none for a worker), instances, domains, resources and volumes. All services
  roll out together, each with its own canary.
- **Cron job**: a command of the app on a schedule, with the app's image,
  env and links ([Cron jobs](/guide/cron)).

An app's address is `<project>--<environment>--<name>`, e.g.
`/api/apps/shop--production--web`. Apps and databases from before projects
keep their old address and appear in `default/production` (or in the project
their label named); their jobs, routes and volumes stay as they were.

## Volumes

A service can have persistent directories: `"volumes":[{"name":"uploads","path":"/app/uploads"}]`
(add `"uid":1000` if the image runs as that user). Each is a Nomad dynamic host
volume created next to the service's others on one node, so such a service runs as **one
instance**: a deploy stops the old instance before starting the new one, and
losing that node takes the app down until the node returns. Keep state in a
database where you can. A new volume is empty and hides whatever the image had
at that path. Deleting the app keeps the data (re-creating it finds it again)
unless you pass `?purge_data=true`.
