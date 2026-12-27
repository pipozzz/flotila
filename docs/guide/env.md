# Env groups and references

<div v-pre>

An app's variables are its own (`env`, write-only: the API returns only
their names). Two things save repeating them across apps:

- **Env groups**: a set of variables of a project that apps take by name,
  so one secret (a mail server, a payment key) is set once.
- **References**: a value that takes another app's or a database's value,
  `${{api.URL}}` or `${{db.DATABASE_URL}}`, resolved at deploy time.
- **External secrets**: a value taken from Vault, 1Password or Infisical,
  `${{secret:vault:myapp/db#password}}`, fetched at deploy time.

A service can also have [variables of its own](#per-service-env), over
the app's, for that service only.

## Change one variable

The app's **Settings** tab lists its variable names in the **Environment
variables** card. A deployer changes one variable there without the app
form:

- **Add variable**: a name and a value; **Add and deploy**.
- **Replace**: click a name, type the new value; **Replace and deploy**.
  The old value is never shown, only replaced.
- **Remove**: the **×** next to a name, after a confirmation.

Each change is one `PATCH /api/apps/{id}` (`{"env":{"KEY":"value"}}`,
`null` removes), so one deploy and one [history](#history) version;
approvals and freezes apply as to any deploy. The same works per service
under *Per service* (`{"services":{"worker":{"env":{…}}}}`). Several keys
at once: **Import .env** on the same card, or **Edit** for the full form
at its *Environment variables* section. The CLI's `flotila env set` and
`flotila env unset` do the same from a terminal.

When a group or a referenced app changes, the apps that take it are
redeployed (one rollout, one app at a time) with the new values.

## Env groups

UI: *project settings* → *Env groups*; an app picks its groups in its form
under *Environment variables*.

```
PUT /api/projects/shop/env-groups/mail
{"description": "Outgoing mail", "env": {"SMTP_HOST": "smtp.postmarkapp.com", "SMTP_PASSWORD": "…"}}

PUT /api/apps/shop--production--web
{"image": "…", "env_groups": ["mail", "stripe"], "env": {"SMTP_FROM": "shop@example.com"}, …}
```

- A group is for **every environment** of the project, or for **one**
  (`?environment=staging`). An app takes the group of its own environment
  when there is one, else the project's: give staging a `mail` group that
  points at a mail catcher, and production the real one, under the same
  name.
- Order: the groups in the order listed (a later group wins on the same
  variable), then the app's own `env`, which wins over all groups.
- Values are write-only, like an app's. `GET /api/projects/{p}/env-groups`
  lists each group's variable names and the apps taking it. A `PUT`
  without `env` keeps the values (change the description); `{}` clears
  them.
- Saving a group redeploys the apps whose variables changed as a
  [rollout](/guide/rollouts) (`"rollout"` in the answer; its reason is
  "env group mail changed"). Apps whose values did not change are left
  alone.
- A group cannot be deleted while apps take it (409). Copying an
  environment copies its own groups; tearing it down deletes them.
- Groups belong to one project: a group cannot reach apps of another.
- `PATCH` changes single variables: `{"env": {"SMTP_HOST": "…",
  "OLD": null}}` sets the first, removes the second and keeps the rest
  (it creates the group when there is none).

Besides the UI and the API, groups live in `flotila.yaml`
(`env_groups` of the project and of each environment, see
[projects as code](/guide/as-code)), in Terraform (`flotila_env_group`) and
in the [command line](/guide/cli):

```sh
flotila env -g shop/mail                           # names (project-wide group)
flotila env set -g shop/mail SMTP_HOST=smtp.example.com
flotila env unset -g shop/staging/mail SMTP_HOST   # staging's own group
```

## References

A value may contain `${{name.KEY}}`: `name` is an app or a database of the
**same environment**, `KEY` what to take from it.

| Reference | Value |
|---|---|
| `${{api.TOKEN}}` | the app `api`'s variable `TOKEN` (its own or from its groups) |
| `${{api.URL}}` | `https://` and the first domain of `api` (unless `api` has a variable `URL`) |
| `${{api.DOMAIN}}` | the first domain of `api` |
| `${{db.URL}}`, `${{db.DATABASE_URL}}` | the connection URL of the database `db` (the kind's variable name works too: `REDIS_URL`, `MONGODB_URL`, `LIBSQL_URL`) |
| `${{db.HOST}}`, `PORT`, `HOSTPORT`, `USER`, `PASSWORD`, `DATABASE` | parts of the connection |
| `${{olap.NATIVE_URL}}`, `NATIVE_HOSTPORT` | a ClickHouse service's native TCP protocol (`clickhouse://`, port 9000 inside) |
| `${{api.HOSTPORT}}`, `HOST`, `PORT`, `INTERNAL_URL` | the address of `api`'s first service with a port, inside the cluster (`INTERNAL_URL` is `http://host:port`) |
| `${{api.worker.HOSTPORT}}` | the same of the service `worker` of `api` |
| `${{api.web--smtp.HOSTPORT}}` | the same of the [extra port](/guide/edge#extra-ports) `smtp` of `api`'s service `web` |

```json
{"env": {
  "API_URL": "${{api.URL}}/v1",
  "API_TOKEN": "${{api.TOKEN}}",
  "DATABASE_URL": "${{db.URL}}",
  "PGHOST": "${{db.HOST}}",
  "BACKEND": "http://${{api.HOSTPORT}}/internal"
}}
```

- App references can sit inside a longer value (`${{api.URL}}/v1`) and may
  chain (a referenced value with references of its own); a loop is an
  error.
- A **database reference must be the whole value**: the database's address
  is known only on the node, so it works like a
  [database link](/guide/databases) of that variable (the app is listed as
  linked; the database cannot be deleted while referenced).
- A **service address** (`${{api.HOSTPORT}}`) is also known only on the
  node, where it comes from the Consul catalog: the first healthy instance
  of the service. It may sit inside a longer value
  (`http://${{api.HOSTPORT}}/v1`, up to 4 in one value); the text around
  it stays in the service's own variable, the job names only the service.
  An app talks to its sibling this way without going through the edge and
  public DNS. Notes:
  - `${{api.HOST}}` and the other keys are the address unless `api` has a
    variable of that name, which wins. With a service named
    (`${{api.web.PORT}}`) only these four keys exist.
  - The service needs a `port`; a worker without one has no address.
  - When the instance moves (a deploy, a restart on another node) the
    value changes and the referencing tasks restart, spread over 30
    seconds, like a [database link](/guide/databases). With no healthy
    instance (the app is starting, paused or asleep) the variable is left
    out until one is.
  - The address cannot pass through another app's variable: reference
    it in the app's own env (or its [config files](/guide/config-files)).
  - The app's own services work too: `${{myapp.worker.HOSTPORT}}` in
    `myapp`.
- References in a project-wide group resolve in the environment of the app
  taking it: one group with `DATABASE_URL=${{db.URL}}` gives staging the
  staging database and production the production one.
- A reference that does not resolve (no such app, database or variable) is
  refused when the app is saved (422). An app that is deleted later keeps
  the references of other apps running with the old values; their next
  deploy fails until the reference is fixed.
- When the referenced app's values or domains change, the apps referencing
  it are redeployed with the new values (a rollout with the reason
  "app api changed").

You don't have to know the names by heart. In the UI, **Insert reference**
next to env values (the app form, a service's env, the Settings tab's
inline edit, env groups) and config file contents opens a searchable list
of what the environment offers: each app's env keys, `URL`/`DOMAIN`, its
services' addresses, each database's parts and the project's secret stores.
The reference you pick goes in at the cursor. A reference typed by hand
that would not resolve is flagged under the field with the message the
save would give. The list comes from

```
GET /api/projects/{project}/references?environment=production
```

which returns names and keys only, never a value (viewer).

## External secrets

Secrets that already live in **HashiCorp Vault** (or OpenBao),
**1Password** (through a Connect server) or **Infisical** need not be
copied into flotila. Add the store to the project (project settings →
Secret stores, admin) and reference its secrets in env values or env
groups:

```
DB_PASSWORD=${{secret:vault:myapp/db#password}}
STRIPE_KEY=${{secret:op:Production/Stripe#credential}}
SENTRY_DSN=${{secret:infisical:/backend#SENTRY_DSN}}
```

The form is `${{secret:<store>:<path>#<key>}}`; a reference can be the
whole value or part of it (`postgres://app:${{secret:vault:myapp/db#password}}@db/app`).

| Store | `path` | `key` | Credentials |
|---|---|---|---|
| `vault` | the secret's path under the KV mount (`mount`, default `secret`; `kv_version` 2 or 1; `namespace` for Vault Enterprise/HCP) | a key of the secret | a token, or an AppRole (`role_id` + `secret_id`) |
| `onepassword` | `<vault>/<item>` (titles) | a field's label or ID | the Connect server's token |
| `infisical` | the folder (`/`, `/backend`) in `infisical_project` / `infisical_env` | the secret's name | a machine identity with universal auth (`client_id` + `client_secret`) |

- The values are fetched before every deploy (and for cron jobs, runs and
  the release command) into the same per-service variable as resolved
  references; flotila does not store them anywhere else, and the API and
  UI never show them. Credentials are write-only.
- An unknown store or a missing secret refuses the save (422), like an
  unknown reference. When the store is down, deploys of apps that use it
  fail; running apps keep their values.
- With **Check for changes every** (`refresh_minutes`, 5 or more) one
  replica re-reads the project's secrets on that interval and redeploys
  the apps whose values changed (a rollout with the reason "external
  secrets changed"). With 0 the values change only on the next deploy.
- **Test** signs in to the store and, given `path#key`, says whether the
  secret exists, without showing it.
- A store referenced by apps or env groups cannot be deleted.

Give flotila a read-only identity: in Vault a policy with `read` on the
paths apps use (`path "secret/data/myapp/*" { capabilities = ["read"] }`)
and `lookup-self` (part of the default policy).

## Per-service env

Every service of an app gets the app's variables. A service may also have
its own `env`, set over the app's env and its groups for that service only:
a worker's `QUEUE`, a different `WEB_CONCURRENCY` for the web service.

```json
PATCH /api/apps/shop--production--web
{"services": {"worker": {"env": {"QUEUE": "critical", "JOBS_DB": "${{jobs.URL}}"}}}}
```

- Values are write-only like the app's: `GET /api/apps/{id}` returns only
  `service_env_keys` (`{"worker": ["JOBS_DB", "QUEUE"]}`), never values,
  and the service objects come back without `env`.
- A `PUT` keeps a service's stored env when the service is sent without
  `env` (matched by name); `{}` removes it. A `PATCH` merges per key, `null`
  removes one.
- The order, last wins: env groups, the app's `env`, the service's `env`.
  A name a [database link](/guide/databases) sets cannot be in a service's
  env either.
- References and external secrets work as in the app's env:
  `${{api.URL}}`, `${{db.URL}}` (a link for that service only) and
  `${{secret:…}}`. Other apps' references see only the app's own env
  (`${{web.KEY}}` never reads a service's).
- Cron jobs, the release command and one-off runs use the app's env, not a
  service's; a sidecar with `inherit_env` gets its service's.
- Changing a service's env needs the `env` [token scope](/guide/sign-in#token-scopes)
  like the app's, and is a deploy of that app (approvals and freezes
  apply).

Where it shows up:

- **UI**: the app's Environment variables card lists each service's keys,
  each one changed or removed inline, **Add variable to …** and **Import
  .env** per service ([Change one variable](#change-one-variable)); the
  app form's service section has
  *Service env* (keep, replace or remove its variables).
- **CLI**: `flotila env set -a shop/production/web -s worker QUEUE=critical`,
  `flotila env unset … -s worker QUEUE`, `flotila env -a … -s worker` (keys),
  `flotila env import -s worker .env`.
- **[History](#history)** and [stale secrets](#stale-secrets): a service's
  keys appear as `worker:QUEUE`; restoring a version puts the services'
  env back too.
- **`flotila.yaml`**: export writes a service's keys with `null` values
  (keep the current one on apply); a service without `env` in the file has
  none. Terraform: `services.env` (sensitive) on `flotila_app`.
- Deploy history, environment compare and promote hash the values;
  promote with `env: keys|values` adds a service's missing keys too; app
  clone copies the keys (values for the source project's admin).

## Import a .env file

An app's variables or an env group can be set from a `.env` file in one
change (one [history](#history) version, one deploy):

- **UI**: the app's Settings tab → Environment variables → **Import .env**,
  or **Import .env** on an env group; paste the file or choose it, then
  **Preview** and **Import**.
- **CLI**: `flotila env import .env` (`-g project/name` for a group,
  `-s SERVICE` for a service's own env, `-dry-run` to only look,
  `-replace` to also remove what the file lacks).
- **API**: `POST /api/import/dotenv?app=ID` (or
  `?project=P&environment=E&group=G`) previews,
  `PATCH /api/apps/{id} {"env_import": {"dotenv": "…"}}` imports.

The preview lists each key with its line and whether it is new, changed
or unchanged against the stored value; values never come back. It needs
the deployer role in the project, because telling changed from unchanged
says whether a guess is the stored value. Variables the file does not set
are kept, unless you choose to remove them (`remove_missing`). A file with
errors is not imported: the preview names the lines.

The syntax:

```sh
# comments and blank lines are skipped
export PLAIN=value          # `export` is allowed; an unquoted value ends at " #"
EMPTY=
HASH=a#b                    # a # inside a value is kept
SINGLE='kept as written: $HOME \n'
DOUBLE="escapes: \n \t \" \\ \$"
CERT="-----BEGIN CERTIFICATE-----
MIIB...
-----END CERTIFICATE-----"
URL=${{db.DATABASE_URL}}    # references pass through as written
```

Names follow the usual rule (letters, digits and `_`, not starting with a
digit, at most 64 characters); a line with another name or without `=` is
an error. `$VAR` is not expanded. A key set twice takes the last value
(the preview warns). A byte order mark and Windows line ends are fine.

## Env matrix

The env matrix shows one app's variables across the project's
environments: a row per key (the app's own, each service's as
`service:KEY`, keys from [env groups](#env-groups) and from linked
databases), a column per environment with the app of that name. A cell
says whether the key is set there, missing, set to an empty value, given
by an env group (and whether the app's own value overrides it) or by a
database link. Equal values in a row get the same letter (A, B, …): the
server compares the stored values, and the values themselves never leave
it. Keys that look like secrets (the [stale secrets](#stale-secrets) key
patterns, or `${{secret:…}}` references) are marked.

- **UI**: project settings → Env & secrets → **Env matrix** (pick the
  app; *Only differences* hides rows that are the same everywhere), or
  *Compare across environments* on the app's Settings tab. Clicking a
  cell sets a new value (write-only), copies the value from another
  environment, or copies this one to others.
- **CLI**: `flotila env matrix [-p PROJECT] [APP]` prints the grid
  (`-json` the API's answer); the app defaults to the
  [linked](/guide/cli) one.
- **API**: `GET /api/projects/{project}/env-matrix?app=NAME`.

Copying a value from one environment to others happens on the server:

```sh
flotila env matrix copy -from staging -to production web STRIPE_KEY
flotila env matrix copy -from staging worker:QUEUE -dry-run   # every other environment
```

or `POST /api/projects/{project}/env-matrix/copy {"app","key","from","to"}`.
Each target gets the normal change of that app, made as you: it deploys,
waits for an [approval](/guide/approvals) in a protected environment, is
refused during a [deploy freeze](/guide/freezes), needs the `env` scope
on a token and lands in the env history. A target that already holds the
value is left alone. A value is copied out of a protected environment
only by the project's admin, and keys from env groups or database links
are not copied (change the group, or the link). Setting one cell is an
ordinary [change of one variable](#change-one-variable).

## History

Every change of an app's own variables is kept as a version (the last
30): who made it, when, which keys were added, changed or removed. The
values are kept too, so a version can be put back, but the API and the
UI show only key names.

- **UI**: the app's Settings tab → Environment variables → History, with
  **Restore** on each earlier version (it shows which keys come back or
  go away first).
- **CLI**: `flotila env history` and `flotila env rollback VERSION`.
- **API**: `GET /api/apps/{id}/env/history`, and
  `PATCH /api/apps/{id} {"env_restore": N}` to restore.

Restoring is a normal env change: it deploys the app, makes a new
version ("restored v2"), waits for an [approval](/guide/approvals) in a
protected environment and is refused during a [deploy freeze](/guide/freezes)
like any other change. Changes through
env groups, references and external secrets are not app env changes and
are not in this history; the history goes away with the app.

## Stale secrets

Keys like API keys, tokens and passwords should be rotated now and then.
A project's `secrets` policy says how long one may go unchanged:

```json
PUT /api/projects/shop
{"environments": ["production", "staging"],
 "secrets": {"max_age_days": 90, "patterns": ["*_KEY", "*_SECRET", "*_TOKEN", "*PASSWORD*"]}}
```

- `max_age_days` (1-3650): how many days a secret may go unchanged.
- `patterns`: globs of key names (`*` any run of characters, `?` one),
  case ignored; the four above when left out. Keys that match none are
  not secrets here (`PORT`, `SECRET_KEY_BASE`).

Only an admin of the project sets it; omitted in a PUT keeps it, `{}`
removes it. When each key last changed is kept per key next to the app's
[history](#history) (and in each env group's record), so it survives the
history's last-30 limit. A key set before flotila kept these times counts
from when the app's env (or the group) was created, and is shown as
estimated: at least that old.

A matching key older than the limit, in an app's own env or an env group
of the project, is **stale**:

- **UI**: the project's settings → Stale secrets lists them per app and
  group with their age; the app's Environment variables card shows every
  key's age and marks the stale ones.
- **API**: `GET /api/projects/{p}/stale-secrets` (`?all=true`: every
  secret key with its age), `GET /api/apps/{id}/env/ages` (every key of an
  app with when it changed).
- **CLI**: `flotila env stale -p shop` (or `-all`), `flotila env stale -a
  shop/production/web`.
- **Alert** `secret_stale` (a [built-in rule](/guide/notifications#alerts)):
  once when a key goes stale, and again each further `max_age_days` it
  stays unchanged; resolved when the key gets a new value.
- **Digest**: the project's [digest](/guide/notifications#digests) lists
  the stale keys, oldest first.

Only key names and times are returned, never values. Setting the same
value again does not count as a change; set the rotated one.

Keys matched by these patterns are also the ones whose values are
[masked](/guide/logs#masked-secrets) in the app's output, and so are keys
whose values [look like credentials](#credentials-in-env-values).

## Rotate a secret

A secret your app generated itself (a session secret, a signing key, an
API key other services send to it) is rotated by giving it a new random
value. flotila makes one of the same shape and deploys it like any env
change:

- **UI**: the app's Environment variables card and the project's Stale
  secrets list have **Rotate** on each key (and on an env group's keys).
  The dialog says which apps restart.
- **CLI**: `flotila env rotate API_KEY SESSION_SECRET` (`-s worker` for a
  service's own env, `-g shared` for an env group, `-format hex:64`,
  `-dry-run` to see what it would restart).
- **API**: `POST /api/apps/{id}/env/rotate {"keys": ["API_KEY"]}` and
  `POST /api/projects/{p}/env-groups/{g}/rotate?environment=e`.

The new value keeps the old one's length, its alphabet (`hex`, `HEX`,
`digits`, `alnum`, `base64`, `base64url`, `uuid`) and a prefix like
`sk_` or `myapp-`. When the shape cannot be told (symbols, a dot, fewer
than 8 characters), give a `format`: `alnum`, `hex:64`, `base64:44`
(the length counts the characters after the prefix; for base64 a
multiple of 4).

Refused, with the reason, are keys whose value is not a generated
secret here:

- a [reference](#references) (`${{db.URL}}`): it comes from elsewhere;
- an [external secret](#external-secrets): rotate it in the store;
- a [sealed value](#sealed-values): seal a new one;
- a private key or certificate (several lines);
- a credential a provider issued (a GitHub token, a Stripe key, see
  [below](#credentials-in-env-values)): rotate it there and set the new
  one; giving a `format` rotates it anyway.

A rotation is one env change: one [history](#history) version marked
"rotated" (and `rotated` in the API), the apps redeployed, an
[approval](/guide/approvals) in a protected environment (the value is
generated when it is approved, so the approval never holds it) and a
refusal during a [deploy freeze](/guide/freezes). The event log gets a
`secret_rotated` event with the key names. The new value is never shown
or logged, so rotate keys that only the apps of the cluster use (an
app's own secret, one shared through an env group or a
[reference](#references)): a client outside would need the new value,
which flotila does not hand out.

## Scheduled rotation

Generated secrets can also rotate on a schedule. A project's
`secrets.auto_rotate` rules name the keys and how often:

```json
PUT /api/projects/shop
{"environments": ["production", "staging"],
 "secrets": {"max_age_days": 90,
   "auto_rotate": [
     {"patterns": ["SESSION_*", "*_SIGNING_KEY"], "every_days": 30},
     {"patterns": ["INTERNAL_API_KEY"], "every_days": 90, "environments": ["production"], "format": "hex:64"}]}}
```

- `patterns`: globs of key names like the [secrets policy's](#stale-secrets);
  left out, the policy's patterns (or the four defaults).
- `every_days` (1-365): a key rotates once it has not changed for this
  many days. A change by hand counts, so a key you just set waits a full
  period.
- `environments`: only apps in these environments (left out: all).
- `format`: the new values' format as for [Rotate a secret](#rotate-a-secret);
  left out, each current value's shape.

The first rule that covers a key applies; up to 10 rules. `max_age_days`
may be left out (0) when the project only wants rotation. Rules cover the
keys of the project's apps, their own env and their services' (`worker:TOKEN`);
env groups are rotated by hand. Only an admin of the project sets them.

A loop under a lease checks every few minutes and sends the same request a
person would (`POST /api/apps/{id}/env/rotate`, one per app, service and
format) as `rotation:<project>`, a deployer of the project:

- in a [protected environment](/guide/approvals) it waits for an approval
  (the value is made when it is approved); a declined or expired one is
  asked again after the next period;
- a [deploy freeze](/guide/freezes), a [lockdown](/guide/hardening#lockdown)
  or an [archived project](/guide/pausing#archiving-a-project) holds it
  until it ends;
- any other failure is tried again hourly and raises
  `secret_rotation_failed` once (a [notification](/guide/notifications)
  sent by default).

Keys a new value cannot be generated for are skipped with the reason: a
[reference](#references), an [external secret](#external-secrets), a
[sealed value](#sealed-values), a key or certificate, a provider's
credential (unless the rule has a `format`) and keys in the app's
`not_secret_keys`. A rotation is an ordinary one: an env history version
marked "rotated", the app redeployed, and a `secret_rotated` event with
`"auto": true`.

- **UI**: project settings → Env → Scheduled rotation edits the rules and
  lists each key with its next rotation, what holds it or why it is
  skipped; the app's Environment variables card and the Stale secrets list
  show the next rotation per key.
- **API**: `GET /api/projects/{p}/secret-rotations` (the preview: each key,
  `next`, `due`, `skip`, `status`); `GET /api/apps/{id}/env/ages` and
  `GET /api/projects/{p}/stale-secrets?all=true` carry `next_rotation`.
- **CLI**: `flotila env rotate -schedule -p shop` (or `-a shop/production/web`).
- **Digest**: a line with the keys rotated in the period, the ones waiting
  and the ones failing.
- As code: `secrets` in [flotila.yaml](/guide/as-code) and Terraform's
  `flotila_project.secrets.auto_rotate`.

What the loop did per app and key is kept in
`flotila/secret-rotations/<project>` (times, status, the approval it
waits for); never a value.

## Credentials in env values

A value can be a credential under a key no pattern names: `GREETING`
set to a GitHub token, `UPSTREAM` to a URL with a password. Whenever an
app's env (its own or a service's), an env group or a
[.env import](#import-a-env-file) is saved, flotila checks the values of
the keys the secret patterns (the four defaults plus the project's
`secrets.patterns`) do not name against known credential formats:

- private keys (`-----BEGIN … PRIVATE KEY-----`), AWS access keys,
  GitHub, GitLab, Slack (tokens and webhook URLs), Stripe (keys and
  webhook secrets), Google API, Anthropic/OpenAI, npm and SendGrid keys;
- JWTs;
- URLs with a password (`postgres://app:pw@db/app`) and `password=…`,
  `token: …` pairs inside a value.

A value that only references a secret (`${{db.DATABASE_URL}}`,
`${{secret:vault:…}}`) or a [sealed value](#sealed-values) before it is
opened is never a credential.

Such a key is **treated as a secret**: its value is
[masked](/guide/logs#masked-secrets) in the app's output and it gets
[stale secret](#stale-secrets) reminders. The save answers a warning
naming the key and the kind of credential, never the value:

```json
{"app": "shop--production--web", "warnings": [
  "env: the value of GREETING looks like a GitHub token: it is treated as a secret (masked in output, stale secret reminders); name it in secret_keys to confirm, or in not_secret_keys if it is not one"]}
```

The app form says the same under the value as you type, with Confirm and
Not a secret buttons; the CLI prints it after `flotila env set` and
`flotila env import`, the .env preview marks the key (`credential` per
key), the app's Environment variables card lists such keys, and the
[security checklist](/guide/security-checklist) reports them until each
is confirmed or dismissed.

Per app, two lists override the patterns and the detection:

```yaml
apps:
  web:
    secret_keys: [PUBLIC_ID, worker:QUEUE_URL]  # always secrets
    not_secret_keys: [DEMO_TOKEN]               # never secrets
```

An entry is `KEY` (the app's env and every service's) or
`<service>:KEY` (one service's own env), at most 200 per list, never in
both. `not_secret_keys` wins over the patterns too, so such a key is
neither masked nor reminded (a password inside a URL value is still
masked). Both are in `flotila.yaml` export and apply, Terraform
`flotila_app` (`secret_keys`, `not_secret_keys`) and the app form
(Environment variables). An env group has no lists of its own: name its
keys in the project's patterns, or in `not_secret_keys` of the apps that
take it (masking follows the app's lists).

The detection reads values only inside the control plane, when a value
is saved or where it already reads them (masking, key ages, the
checklist); nothing scans the cluster in the background and nothing is
logged.

## Env schema

An app can say which env keys it needs and what their values look like,
so a missing or malformed value is found when it is saved, not when the
deploy crashes:

```yaml
apps:
  web:
    env_schema:
      STRIPE_KEY:
        required: true
        description: The Stripe secret key (Dashboard → Developers → API keys)
      PORT: {type: int}
      DEBUG: {type: bool}
      PUBLIC_URL: {type: url, required: true}
      SUPPORT_EMAIL: {type: email}
      LOG_LEVEL: {type: enum, enum: [debug, info, warn, error]}
      REGION: {type: regexp, pattern: '[a-z]{2}-[a-z]+-\d'}
```

Per key: `required`, `type` (`string`, the default; `int`; `bool`:
true/false, 1/0, yes/no, on/off; `url` with a scheme and a host;
`email` a bare address; `enum` one of `enum`; `regexp` the whole value
matches the RE2 `pattern`) and a `description`. At most 200 keys.

Every save of the app (PUT, PATCH, `flotila env set`, apply) checks the
schema against the keys the app will have: its own env, its services'
env, its [env groups](#env-groups) and the keys its database links
give. A key set anywhere counts as present; each value the control plane
knows is checked against the type; an env group's value the app's own
env replaces is not. A value that references something (`${{db.URL}}`,
`${{secret:…}}`, a [sealed value](#sealed-values)), a link's key and a
**secret** (a key the secret patterns or `secret_keys` name, or a value
that [looks like a credential](#credentials-in-env-values)) are checked
for presence only, so a pattern can never be used to guess a secret.

- An invalid value is a **warning** naming the key and the problem
  (where it is set when not the app's own env), never the value:
  `env_schema: PORT: not an integer (in service worker)`.
- A required key set to an empty value is a warning (`is required but
  empty`): a [clone](/guide/promote) without values or an environment
  copy starts with empty values to fill in.
- A save that leaves a **required** key missing is **refused** (422)
  when the key was not already missing before the save: add the key, or
  drop `required`. An app that already misses one (for example after a
  key left an env group) still saves, with a warning.

`enum` values are 1-500 characters without commas, each once; a
`pattern` is at most 500 characters. A PUT without `env_schema` keeps
the stored one (`{}` clears it); an API token changes it only with the
`env` scope, like the env itself.

The app page's Environment variables card lists missing and invalid keys
with their descriptions, the app form edits the schema (Environment
variables → Env schema), `flotila.yaml` export, plan and apply and
Terraform's `flotila_app` carry `env_schema`; a plan shows the problems
as the change's policy warnings.

## Sealed values

A [`flotila.yaml`](/guide/as-code) kept in git ([GitOps](/guide/gitops))
cannot hold secrets in the clear, and a server-side sync has no
environment for `${NAME}`. Seal them instead: encrypt a value with the
cluster's public key, commit the result, and only the control plane, which
keeps the private key, opens it when the file is planned and applied.

```sh
flotila seal -p shop DB_PASSWORD=-        # the value from stdin
sealed:v1:q0wX9…
flotila seal STRIPE_KEY=sk_live_… SMTP_PASSWORD=…   # several: KEY: value lines
```

```yaml
environments:
  production:
    env_groups:
      stripe: {env: {STRIPE_KEY: "sealed:v1:Hk3…"}}
    apps:
      shop:
        env:
          DB_PASSWORD: "sealed:v1:q0wX9…"
        services:
          - name: web
            env: {SESSION_SECRET: "sealed:v1:7Lp…"}
```

- **Where**: env values of apps, of services and of env groups (project-wide
  or per environment). Plan, apply and GitOps open them before anything
  else; the app gets the plain value as if the file had it.
- **Bound to a name**: a value opens only under the key it was sealed for
  (`DB_PASSWORD` above), and with `-p` only in that project's file, so a
  sealed value copied to another key or project is refused (422).
- **The plan** compares the opened value with the stored one: a value
  sealed again (every seal differs) is no change; a new value shows as
  `env.DB_PASSWORD`, never the value. A note says how many values were
  opened and with which key.
- **Sealing** needs nothing secret: `flotila seal` asks the server for the
  public key (`GET /api/seal/key`, any signed-in user) and encrypts on
  your machine; `flotila seal -print-key` prints the key and `-key` seals
  offline with it (in CI, for example). In the UI, a project's settings have
  a **Sealed values** card that seals a value on the server (sent over TLS,
  never stored or logged) and shows the key.
- **Rotation**: an admin of the whole cluster rotates the key (the card's
  **Rotate key**, `POST /api/seal/key/rotate`); new seals use the new key,
  values sealed with older keys still open. Seal them again, then delete the
  old key; after that a file with one of its values fails to plan.
- **Export** never writes values (they stay `null`), sealed or not.
- A plain value cannot start with `sealed:`; it would be taken for a sealed
  one.

The format is `sealed:v1:` and base64url of a NaCl sealed box (X25519 key
agreement with a new key per value, XSalsa20-Poly1305) over the key name,
the project and the value. The key pairs live in the control plane's
variable `flotila/seal-key`, which no task reads; the private keys are
never returned by the API. Back up the cluster's variables (see
[Disaster recovery](/guide/disaster-recovery)): a cluster restored without
them cannot open the files' sealed values.

## How it works

The control plane resolves the variables before every deploy: groups
merged under the app's env, references replaced. The result goes, as one
value, into each service's own Nomad variable (`nomad/jobs/<app>/<service>`,
readable only by that service's tasks); the app's own `nomad/jobs/<app>`
keeps the variables as written. A service with env of its own gets its
own resolved copy (the app's with the service's over it); the services'
env as written is kept in the control plane's variable
`flotila/service-env/<app>` (one item per service), which no task reads,
since every item of `nomad/jobs/<app>` becomes a variable of every
service. An app with service env is always resolved this way. Cron jobs and the release command get the
resolved variables as their copy. The job's meta carries a digest of the
result (`flotila.envref`), so a change makes a new job version and rolls
out like any other change; comparing that digest with the running job is
how flotila finds the apps to redeploy.

</div>
