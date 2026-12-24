# Config files

<div v-pre>

Many images read a config file rather than env variables: nginx's
`nginx.conf`, a Prometheus config, an `app.yaml`. A service's `files` put
such files into its containers, so a config change needs no new image.

UI: the app's form, each service → *Config files*: a path, the text, an
optional mode and *Secret*. The app page lists the files of each service.

```
PUT /api/apps/shop--production--web
{"image": "nginx:1.27", "services": [{"name": "web", "port": 8080, "files": [
  {"path": "/etc/nginx/conf.d/default.conf",
   "content": "server {\n  listen 8080;\n  location /api/ { proxy_pass http://${{api.HOSTPORT}}; }\n}\n"},
  {"path": "/run/config/stripe.json", "content": "{\"key\": \"${{secret:vault:shop/stripe#key}}\"}",
   "mode": "0600", "secret": true}
]}], …}
```

- `path`: absolute, in the container; letters, digits and `. _ @ + = -`.
  Not under `/alloc`, `/local`, `/secrets` (Nomad's task directories),
  `/proc`, `/sys` or `/dev`, not inside one of the service's volumes (nor a
  directory holding one), and not inside another file's path.
- `content`: text (UTF-8). At most **32 KiB** per file, **20** files and
  **48 KiB** together per service: the contents of a service's files share
  one Nomad variable, which holds 64 KiB.
- `mode`: octal permissions, default `0644`. Files are owned by root; an
  image running as another user needs them readable by others (the
  default) unless it reads them as root first.
- The file is mounted **read-only**. Every instance of the service gets it;
  cron jobs, the release command and one-off runs do not.

## References

The content may use the same references as env values
([Env groups and references](/guide/env)), resolved before each deploy:

| In the file | Becomes |
|---|---|
| `${{api.URL}}`, `${{api.KEY}}` | the app `api`'s value (its `URL`, `DOMAIN` or env); the app's own env through its own name: `${{web.SMTP_HOST}}` |
| `${{db.URL}}`, `${{db.HOST}}`, … | a database of the environment: `URL` (or the kind's variable, e.g. `DATABASE_URL`), `HOST`, `PORT`, `HOSTPORT`, `USER`, `PASSWORD`, `DATABASE` |
| `${{api.HOSTPORT}}`, `${{api.worker.HOST}}`, … | the address of a service of `api` inside the cluster: `HOST`, `PORT`, `HOSTPORT`, `INTERNAL_URL` ([service addresses](/guide/env#references)) |
| `${{secret:vault:path#key}}` | a value of the project's [external secret store](/guide/env#external-secrets) |

Anything else stays as written: `{{ }}`, `$host`, `${VAR}` in a file are not
templates to flotila or Nomad. A reference that does not resolve fails
the save with 422, like an env value. References need an app in a project.

A database's or a service's address is known only on the node it runs
on, so a file that references one is completed there; when it moves (a
restart on another node) the file is rendered again and the instance
restarts, like an env link. That is how a proxy in front of another app
(nginx's `upstream`, Caddy's `reverse_proxy`) reaches it without the edge.

## Secret files

A file with `"secret": true` is kept like env values: `GET` returns its
path, mode and `content_sha256` but never the content; a `PUT` with the
file and no `content` keeps the stored one. Exports (`flotila.yaml`) leave
the content out too (apply keeps it), the [deploy history](/guide/concepts#deploy-history)
shows a change as a changed hash, and a template saved from the app leaves
secret files out.

A file that is not secret is returned with its content, exported with it
and compared by it in `flotila plan`; deploy records keep only its hash.

## Changes

A change to a file (or to a value it references) is a new version of the
job, rolled out like an env change: one instance at a time, the old ones
keep their file until they are replaced. When a referenced app, env group,
external secret or database password changes, the apps whose files use it
are redeployed with the new values, as for env.

## As code and Terraform

In `flotila.yaml` a service has the same `files` list. In Terraform,
`flotila_app` services have `files` blocks (`path`, `content`, `mode`,
`secret`); write a reference as `$${{api.URL}}` in HCL, where `${` starts
an interpolation, and pass a secret file's content as a sensitive value.

A [docker-compose import](/guide/as-code#from-docker-compose) turns the
compose file's `configs` and `secrets` into these files (secrets with
`secret: true`); `flotila import compose` reads their `file:` sources next
to the compose file, the UI uploads them.

</div>
