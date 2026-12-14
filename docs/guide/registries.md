# Private registries

Apps pull public images anonymously. For a private image, an admin adds the
registry's credentials once (UI: *System* → *Registries*):

```
PUT /api/registries/ghcr.io
{"username": "acme-bot", "password": "<read-only token>"}
```

Every app (and cron job) whose image is on that host then pulls with them,
and [image watches](/guide/rollouts#image-watches) list its tags with them.

- The host is written as in the image name: `ghcr.io/acme/web:2` → `ghcr.io`,
  `registry.example.com:5000/web` → `registry.example.com:5000`. Docker Hub
  is `docker.io` (stored as `registry-1.docker.io`).
- Adding, changing or removing credentials needs **no redeploy**: they are
  read when the image is pulled, at the next start of an instance.
- `GET /api/registries` lists hosts, usernames and how many apps use each,
  never the password. A `PUT` without `password` keeps the stored one.
- Use a **read-only pull token** (GitHub: a token with `read:packages`;
  GitLab: a deploy token with `read_registry`; Docker Hub: a read-only
  access token). The credentials reach the app's tasks through Nomad's
  workload identity and are visible in their environment
  (`FLOTILA_REGISTRY_USERNAME`, `FLOTILA_REGISTRY_PASSWORD`).
- The registry for [git builds](/guide/concepts) (`FLOTILA_REGISTRY`) is a
  registry like any other: if it needs a login to pull, add it here too.

```
GET    /api/registries              hosts with username and app count (admin)
PUT    /api/registries/{host}       {"username", "password"} (admin)
DELETE /api/registries/{host}       (admin)
```

The [build registry](/guide/builds#the-build-registry) flotila manages adds
its own entry (user `flotila`) when its settings are saved; changing its
domain moves the entry.
